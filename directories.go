package gcs

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"strings"

	gcs "cloud.google.com/go/storage"
	"google.golang.org/api/iterator"
)

// GCS has no directories, only object names with slashes in them. As
// Flysystem's adapter, a disk treats each prefix up to a slash as a
// directory, and MakeDirectory writes an empty object whose name ends in a
// slash so an empty directory exists too. Listings leave those objects out of
// files.

// Files returns an iterator over the files directly inside directory. Pass ""
// to list the disk's root.
func (d *Disk) Files(ctx context.Context, directory string) iter.Seq2[string, error] {
	return d.list(ctx, directory, false, false)
}

// AllFiles returns an iterator over all files inside directory and its
// subdirectories. Pass "" to list the entire disk.
func (d *Disk) AllFiles(ctx context.Context, directory string) iter.Seq2[string, error] {
	return d.list(ctx, directory, true, false)
}

// Directories returns an iterator over the subdirectories directly inside
// directory. Pass "" to list the disk's root.
func (d *Disk) Directories(ctx context.Context, directory string) iter.Seq2[string, error] {
	return d.list(ctx, directory, false, true)
}

// AllDirectories returns an iterator over all subdirectories inside directory
// recursively. Pass "" to list the entire disk.
func (d *Disk) AllDirectories(ctx context.Context, directory string) iter.Seq2[string, error] {
	return d.list(ctx, directory, true, true)
}

func (d *Disk) list(ctx context.Context, directory string, recursive, directories bool) iter.Seq2[string, error] {
	d = d.in(ctx)
	directory, err := clean("list", directory, true)
	if err != nil {
		return func(yield func(string, error) bool) { yield("", err) }
	}

	return d.bucket.list(ctx, d.bucket.prefix(directory), recursive, directories)
}

// prefix returns the object-name prefix of everything inside directory.
func (b *bucket) prefix(directory string) string {
	if key := b.key(directory); key != "" {
		return key + "/"
	}

	return ""
}

func (b *bucket) list(ctx context.Context, prefix string, recursive, directories bool) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		handle, err := b.handle()
		if err != nil {
			yield("", err)
			return
		}
		query := &gcs.Query{Prefix: prefix}
		if !recursive || directories {
			query.Delimiter = "/"
		}
		if err := query.SetAttrSelection([]string{"Name"}); err != nil {
			yield("", err)
			return
		}

		objects := handle.Objects(ctx, query)
		for {
			attrs, err := objects.Next()
			if errors.Is(err, iterator.Done) {
				return
			}
			if err != nil {
				yield("", fmt.Errorf("gcs: listing %s: %w", prefix, err))
				return
			}

			if directories {
				if attrs.Prefix == "" {
					continue
				}
				if !yield(strings.TrimSuffix(b.relative(attrs.Prefix), "/"), nil) {
					return
				}
				if recursive {
					for nested, err := range b.list(ctx, attrs.Prefix, true, true) {
						if !yield(nested, err) || err != nil {
							return
						}
					}
				}
			} else if attrs.Prefix == "" && !strings.HasSuffix(attrs.Name, "/") {
				if !yield(b.relative(attrs.Name), nil) {
					return
				}
			}
		}
	}
}

// MakeDirectory creates the directory at path, as an empty object named
// path/ with the disk's visibility.
func (d *Disk) MakeDirectory(ctx context.Context, path string) error {
	d = d.in(ctx)
	path, err := clean("mkdir", path, false)
	if err != nil {
		return err
	}
	handle, err := d.bucket.handle()
	if err != nil {
		return err
	}
	w := handle.Object(d.bucket.key(path) + "/").NewWriter(ctx)
	w.PredefinedACL = d.bucket.predefinedACL(d.bucket.cfg.Visibility)
	if err := w.Close(); err != nil {
		return fmt.Errorf("gcs: making directory %s: %w", path, err)
	}

	return nil
}

// DirectoryExists reports whether a directory exists at path: whether any
// object's name starts with path/.
func (d *Disk) DirectoryExists(ctx context.Context, path string) (bool, error) {
	d = d.in(ctx)
	path, err := clean("stat", path, false)
	if err != nil {
		return false, err
	}
	handle, err := d.bucket.handle()
	if err != nil {
		return false, err
	}
	query := &gcs.Query{Prefix: d.bucket.key(path) + "/"}
	if err := query.SetAttrSelection([]string{"Name"}); err != nil {
		return false, err
	}
	objects := handle.Objects(ctx, query)
	objects.PageInfo().MaxSize = 1
	_, err = objects.Next()
	if errors.Is(err, iterator.Done) {
		return false, nil
	}

	return err == nil, err
}

// DeleteDirectory removes the directory at path and everything inside it.
// Deleting a directory that does not exist succeeds without error.
func (d *Disk) DeleteDirectory(ctx context.Context, path string) error {
	d = d.in(ctx)
	path, err := clean("delete", path, false)
	if err != nil {
		return err
	}
	handle, err := d.bucket.handle()
	if err != nil {
		return err
	}
	query := &gcs.Query{Prefix: d.bucket.key(path) + "/"}
	if err := query.SetAttrSelection([]string{"Name"}); err != nil {
		return err
	}
	objects := handle.Objects(ctx, query)
	for {
		attrs, err := objects.Next()
		if errors.Is(err, iterator.Done) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("gcs: listing %s: %w", path, err)
		}
		if err := d.bucket.delete(ctx, attrs.Name); err != nil {
			return err
		}
	}
}
