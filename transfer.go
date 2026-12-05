package gcs

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"io/fs"

	"go.laravel.com/storage"
)

// Destination is a disk that files can be copied to: a [*Disk], or a
// *storage.Disk such as the application's local or S3 disks.
type Destination interface {
	WriteStream(ctx context.Context, path string, r io.Reader) error
}

// Copy copies the file at path to destination on the same disk, replacing any
// existing file at destination. GCS copies it without the bytes passing
// through the application, and the copy keeps the original's visibility. It
// returns an error matching [fs.ErrInvalid] if path and destination are the
// same file.
func (d *Disk) Copy(ctx context.Context, path, destination string) error {
	d = d.in(ctx)

	return d.transfer(ctx, path, d, destination, false)
}

// Move moves the file at path to destination on the same disk, replacing any
// existing file at destination: GCS copies it, then the original is deleted.
// It returns an error matching [fs.ErrInvalid] if path and destination are the
// same file.
func (d *Disk) Move(ctx context.Context, path, destination string) error {
	d = d.in(ctx)

	return d.transfer(ctx, path, d, destination, true)
}

// CopyToDisk copies the file at path to the disk to, storing it at as (or at
// path when as is empty). to may be another gcs disk, which GCS copies to
// without the bytes passing through the application when both disks use the
// same credentials, or a *storage.Disk:
//
//	err := gcs.From(r).CopyToDisk(r, "reports/annual.pdf", storage.Use("local"), "")
func (d *Disk) CopyToDisk(ctx context.Context, path string, to Destination, as string) error {
	d = d.in(ctx)

	return d.transfer(ctx, path, to, cmp.Or(as, path), false)
}

// MoveToDisk moves the file at path to the disk to, storing it at as (or at
// path when as is empty). It copies the file first and deletes the original
// only after the copy succeeds.
func (d *Disk) MoveToDisk(ctx context.Context, path string, to Destination, as string) error {
	d = d.in(ctx)

	return d.transfer(ctx, path, to, cmp.Or(as, path), true)
}

// CopyFromDisk copies the file at path on the storage package's disk from to
// this disk, storing it at as (or at path when as is empty):
//
//	err := gcs.From(r).CopyFromDisk(r, storage.Use("local"), "exports/orders.csv", "")
func (d *Disk) CopyFromDisk(ctx context.Context, from *storage.Disk, path, as string) error {
	file, err := from.ReadStream(ctx, path)
	if err != nil {
		return err
	}
	defer file.Close()

	return d.WriteStream(ctx, cmp.Or(as, path), file)
}

// MoveFromDisk moves the file at path on the storage package's disk from to
// this disk, storing it at as (or at path when as is empty). It deletes the
// original only after the copy succeeds.
func (d *Disk) MoveFromDisk(ctx context.Context, from *storage.Disk, path, as string) error {
	if err := d.CopyFromDisk(ctx, from, path, as); err != nil {
		return err
	}

	return from.Delete(ctx, path)
}

func (d *Disk) transfer(ctx context.Context, path string, to Destination, destination string, move bool) error {
	path, err := clean("copy", path, false)
	if err != nil {
		return err
	}
	destination, err = clean("copy", destination, false)
	if err != nil {
		return err
	}

	target, ok := to.(*Disk)
	if ok {
		target = target.in(ctx)
		if d.bucket.cfg.Bucket == target.bucket.cfg.Bucket && d.bucket.endpoint == target.bucket.endpoint &&
			d.bucket.key(path) == target.bucket.key(destination) {
			return &fs.PathError{Op: "copy", Path: destination, Err: fmt.Errorf("%w: a file can't be copied or moved onto itself", fs.ErrInvalid)}
		}
	}

	switch {
	case ok && (target.bucket == d.bucket || d.bucket.sameAccount(target.bucket)):
		err = d.copyInside(ctx, path, target, destination)
	case ok:
		err = d.stream(ctx, path, func(file *File, visibility Visibility) error {
			var opts []WriteOption
			if visibility == Public || visibility == Private {
				opts = append(opts, WithVisibility(visibility))
			}

			return target.WriteStreamWith(ctx, destination, file, opts...)
		})
	default:
		err = d.stream(ctx, path, func(file *File, _ Visibility) error {
			return to.WriteStream(ctx, destination, file)
		})
	}
	if err != nil {
		return err
	}
	if move {
		return d.Delete(ctx, path)
	}

	return nil
}

// sourceVisibility returns the visibility a copy of the file at path keeps:
// the file's own, as Flysystem's retain_visibility, or "" when the disk
// doesn't use ACLs.
func (d *Disk) sourceVisibility(ctx context.Context, path string) (Visibility, error) {
	if d.bucket.cfg.VisibilityHandler != ACLVisibility {
		return "", nil
	}

	return d.bucket.visibility(ctx, path)
}

// copyInside copies the file at path to destination on target, inside GCS.
func (d *Disk) copyInside(ctx context.Context, path string, target *Disk, destination string) error {
	visibility, err := d.sourceVisibility(ctx, path)
	if err != nil {
		return err
	}
	client, err := target.bucket.open()
	if err != nil {
		return err
	}
	source := client.Bucket(d.bucket.cfg.Bucket).Object(d.bucket.key(path))
	copier := client.Bucket(target.bucket.cfg.Bucket).Object(target.bucket.key(destination)).CopierFrom(source)
	copier.PredefinedACL = target.bucket.predefinedACL(cmp.Or(visibility, target.bucket.cfg.Visibility))
	if _, err := copier.Run(ctx); err != nil {
		return missing("copy", path, err)
	}

	return nil
}

// stream opens the file at path and hands it to write with its visibility.
func (d *Disk) stream(ctx context.Context, path string, write func(file *File, visibility Visibility) error) error {
	handle, err := d.bucket.handle()
	if err != nil {
		return err
	}
	file, err := openFile(ctx, handle.Object(d.bucket.key(path)), path)
	if err != nil {
		return err
	}
	defer file.Close()
	visibility, err := d.sourceVisibility(ctx, path)
	if err != nil {
		return err
	}

	return write(file, visibility)
}

var (
	_ Destination = (*storage.Disk)(nil)
	_ Destination = (*Disk)(nil)
)
