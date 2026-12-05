package gcs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	pathpkg "path"
	"time"

	gcs "cloud.google.com/go/storage"

	"go.laravel.com/storage"
)

// File is an open stored file supporting streaming reads and seeking, as the
// storage package's File. Seeking repositions without downloading the
// skipped bytes, so [net/http.ServeContent] can answer range requests without
// reading the whole file. Every read is of the generation that was opened, so
// a file replaced while it's read fails rather than mixing two versions.
//
// A File reads the bytes GCS stores, so a file written with a
// Content-Encoding of gzip reads compressed, matching its Size.
type File struct {
	storage.Metadata

	path   string
	ctx    context.Context
	object *gcs.ObjectHandle
	offset int64
	body   *gcs.Reader
	bodyAt int64
}

func openFile(ctx context.Context, object *gcs.ObjectHandle, path string) (*File, error) {
	body, err := object.ReadCompressed(true).NewReader(ctx)
	if err != nil {
		return nil, missing("open", path, err)
	}
	attrs := body.Attrs

	return &File{
		Metadata: storage.Metadata{Size: attrs.Size, ContentType: attrs.ContentType, LastModified: attrs.LastModified},
		path:     path,
		ctx:      ctx,
		object:   object.Generation(attrs.Generation).ReadCompressed(true),
		body:     body,
	}, nil
}

// Read reads up to len(p) bytes from the file into p.
func (f *File) Read(p []byte) (int, error) {
	if f.offset >= f.Size {
		return 0, io.EOF
	}
	if f.body != nil && f.bodyAt != f.offset {
		f.body.Close()
		f.body = nil
	}
	if f.body == nil {
		body, err := f.object.NewRangeReader(f.ctx, f.offset, -1)
		if err != nil {
			return 0, fmt.Errorf("gcs: reading %s from byte %d: %w", f.path, f.offset, err)
		}
		f.body, f.bodyAt = body, f.offset
	}

	n, err := f.body.Read(p)
	f.offset += int64(n)
	f.bodyAt += int64(n)
	if errors.Is(err, io.EOF) && f.offset < f.Size {
		err = io.ErrUnexpectedEOF
	}

	return n, err
}

// Seek sets the offset for the next Read, following [io.Seeker].
func (f *File) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += f.offset
	case io.SeekEnd:
		offset += f.Size
	default:
		return 0, fmt.Errorf("gcs: seek whence %d isn't io.SeekStart, io.SeekCurrent, or io.SeekEnd", whence)
	}
	if offset < 0 {
		return 0, errors.New("gcs: seek before the start of the file")
	}
	f.offset = offset

	return offset, nil
}

// Close closes the HTTP stream.
func (f *File) Close() error {
	if f.body == nil {
		return nil
	}
	err := f.body.Close()
	f.body = nil

	return err
}

// Stat returns an [fs.FileInfo] describing f, implementing [fs.File].
func (f *File) Stat() (fs.FileInfo, error) {
	return fileInfo{name: pathpkg.Base(f.path), metadata: f.Metadata}, nil
}

type fileInfo struct {
	name     string
	metadata storage.Metadata
}

func (info fileInfo) Name() string       { return info.name }
func (info fileInfo) Size() int64        { return info.metadata.Size }
func (info fileInfo) Mode() fs.FileMode  { return 0o444 }
func (info fileInfo) ModTime() time.Time { return info.metadata.LastModified }
func (info fileInfo) IsDir() bool        { return false }
func (info fileInfo) Sys() any           { return nil }

// Open implements [fs.FS], so a [*Disk] works with [fs.ReadFile], mail
// attachments, and other standard library helpers. Open opens regular files
// only, not directories, and reads without a context deadline; in handlers,
// prefer [Disk.ReadStream] so reads respect the request context. Open returns
// an error on a lazy disk from [Use].
func (d *Disk) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) || name == "." {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if d.bucket == nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: errors.New("gcs: a disk from gcs.Use finds its disk in each call's context, so Open needs a disk from gcs.From(ctx)")}
	}
	file, err := d.ReadStream(context.Background(), name)
	if err != nil {
		return nil, err
	}

	return file, nil
}
