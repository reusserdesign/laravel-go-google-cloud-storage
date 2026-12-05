package gcs

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"mime"
	pathpkg "path"
	"time"

	gcs "cloud.google.com/go/storage"

	"go.laravel.com/storage"
)

// Disk is a bucket, or a folder inside one, with the methods of the storage
// package's disks. Paths are relative to the disk's root and use forward
// slashes. Reading a missing file returns an error matching [fs.ErrNotExist],
// and an invalid path (such as one starting with a slash or containing a ..
// segment) returns an error matching [fs.ErrInvalid]. All methods are safe for
// concurrent use.
type Disk struct {
	name   string
	bucket *bucket
	disks  *Disks
}

// NewDisk opens a disk from cfg without an application, such as for a
// command-line tool or a test. Its client is built on first use.
func NewDisk(cfg DiskConfig) (*Disk, error) {
	opened, err := newBucket(cfg)
	if err != nil {
		return nil, fmt.Errorf("gcs: %w", err)
	}

	return &Disk{bucket: opened}, nil
}

// in returns d, or for a disk from [Use], the disk it names in the
// application that ctx carries.
func (d *Disk) in(ctx context.Context) *Disk {
	if d.bucket != nil {
		return d
	}

	return lookup(ctx).Disk(d.name)
}

// Name returns the disk's configured name, or "" for one from [NewDisk].
func (d *Disk) Name() string {
	return d.name
}

// Disk returns the disk named name from the same application. It panics if
// there's no such disk.
func (d *Disk) Disk(name string) *Disk {
	if d.disks == nil {
		return Use(name)
	}

	return d.disks.Disk(name)
}

// Config returns the disk's settings, with defaults filled in. A disk from
// [Use] finds its settings in ctx.
func (d *Disk) Config(ctx context.Context) DiskConfig {
	return d.in(ctx).bucket.cfg
}

// Client returns the disk's Google Cloud Storage client, building it on
// first use, for what the disk doesn't do itself.
func (d *Disk) Client(ctx context.Context) (*gcs.Client, error) {
	return d.in(ctx).bucket.open()
}

// Object returns the handle of the object at path, below the disk's path
// prefix, for what the disk doesn't do itself.
func (d *Disk) Object(ctx context.Context, path string) (*gcs.ObjectHandle, error) {
	d = d.in(ctx)
	path, err := clean("object", path, false)
	if err != nil {
		return nil, err
	}
	handle, err := d.bucket.handle()
	if err != nil {
		return nil, err
	}

	return handle.Object(d.bucket.key(path)), nil
}

// WriteOption changes how one write stores its file.
type WriteOption func(o *writeOptions)

type writeOptions struct {
	visibility  Visibility
	contentType string
	metadata    *ObjectMetadata
}

// WithVisibility writes the file as public or private, in place of the disk's
// visibility.
func WithVisibility(visibility Visibility) WriteOption {
	return func(o *writeOptions) { o.visibility = visibility }
}

// WithContentType writes the file with a Content-Type, in place of one from
// its extension.
func WithContentType(contentType string) WriteOption {
	return func(o *writeOptions) { o.contentType = contentType }
}

// WithMetadata writes the file with metadata, whose set fields replace the
// disk's metadata and whose custom metadata are added to it.
func WithMetadata(metadata ObjectMetadata) WriteOption {
	return func(o *writeOptions) { o.metadata = &metadata }
}

// ReadStream opens the file at path for streaming reads, regardless of file
// size. Close the returned [*File] when done. It returns an error matching
// [fs.ErrNotExist] if the file does not exist.
func (d *Disk) ReadStream(ctx context.Context, path string) (*File, error) {
	d = d.in(ctx)
	path, err := clean("open", path, false)
	if err != nil {
		return nil, err
	}
	handle, err := d.bucket.handle()
	if err != nil {
		return nil, err
	}

	return openFile(ctx, handle.Object(d.bucket.key(path)), path)
}

// WriteStream writes all bytes from r to path, replacing any existing file.
// GCS makes the file visible only once r reaches EOF, so readers never see a
// partial file, and a failed read from r leaves any previous file in place.
// The file gets the disk's visibility and metadata.
func (d *Disk) WriteStream(ctx context.Context, path string, r io.Reader) error {
	return d.WriteStreamWith(ctx, path, r)
}

// WriteStreamWith writes r to path as [Disk.WriteStream] does, with opts
// changing its visibility, content type, or metadata:
//
//	err := disk.WriteStreamWith(ctx, "videos/intro.mp4", body, gcs.WithVisibility(gcs.Public))
func (d *Disk) WriteStreamWith(ctx context.Context, path string, r io.Reader, opts ...WriteOption) error {
	d = d.in(ctx)
	path, err := clean("write", path, false)
	if err != nil {
		return err
	}
	var o writeOptions
	for _, opt := range opts {
		opt(&o)
	}

	return d.bucket.write(ctx, path, r, o)
}

func (b *bucket) write(ctx context.Context, path string, r io.Reader, o writeOptions) error {
	handle, err := b.handle()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	metadata := b.cfg.Metadata
	if o.metadata != nil {
		metadata = merge(metadata, *o.metadata)
	}
	w := handle.Object(b.key(path)).NewWriter(ctx)
	w.ContentType = cmp.Or(o.contentType, metadata.ContentType, mime.TypeByExtension(pathpkg.Ext(path)))
	w.CacheControl = metadata.CacheControl
	w.ContentDisposition = metadata.ContentDisposition
	w.ContentEncoding = metadata.ContentEncoding
	w.ContentLanguage = metadata.ContentLanguage
	w.Metadata = metadata.Custom
	w.PredefinedACL = b.predefinedACL(cmp.Or(o.visibility, b.cfg.Visibility))

	if _, err := io.Copy(w, r); err != nil {
		// Abandon the upload, so the bucket keeps whatever was at path,
		// and wait for it to stop. Canceling the context alone aborts it
		// in the background, racing a Close that would finish it.
		w.CloseWithError(err) //nolint:staticcheck // the only abort that can be waited for
		w.Close()
		cancel()

		return fmt.Errorf("gcs: writing %s: %w", path, err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("gcs: writing %s: %w", path, err)
	}

	return nil
}

// merge returns base with override's set fields in place of its own, and
// both's custom metadata.
func merge(base, override ObjectMetadata) ObjectMetadata {
	custom := maps.Clone(base.Custom)
	if len(override.Custom) > 0 {
		if custom == nil {
			custom = map[string]string{}
		}
		maps.Copy(custom, override.Custom)
	}

	return ObjectMetadata{
		CacheControl:       cmp.Or(override.CacheControl, base.CacheControl),
		ContentDisposition: cmp.Or(override.ContentDisposition, base.ContentDisposition),
		ContentEncoding:    cmp.Or(override.ContentEncoding, base.ContentEncoding),
		ContentLanguage:    cmp.Or(override.ContentLanguage, base.ContentLanguage),
		ContentType:        cmp.Or(override.ContentType, base.ContentType),
		Custom:             custom,
	}
}

// Put writes contents to path, replacing any existing file at that location.
func (d *Disk) Put(ctx context.Context, path string, contents []byte) error {
	return d.WriteStream(ctx, path, bytes.NewReader(contents))
}

// PutWith writes contents to path as [Disk.Put] does, with opts changing its
// visibility, content type, or metadata, as the options of Laravel's put:
//
//	err := disk.PutWith(ctx, "avatars/1.png", avatar, gcs.WithVisibility(gcs.Public))
func (d *Disk) PutWith(ctx context.Context, path string, contents []byte, opts ...WriteOption) error {
	return d.WriteStreamWith(ctx, path, bytes.NewReader(contents), opts...)
}

// Get reads the file at path into memory, up to [storage.MaxGet] bytes. It
// returns an error matching [storage.ErrTooLarge] if the file is larger. For
// larger files, use [Disk.GetWithLimit] or [Disk.ReadStream].
func (d *Disk) Get(ctx context.Context, path string) ([]byte, error) {
	return d.GetWithLimit(ctx, path, storage.MaxGet)
}

// GetWithLimit reads the file at path into memory, up to limit bytes. It
// returns an error matching [storage.ErrTooLarge] if the file is larger than
// limit.
func (d *Disk) GetWithLimit(ctx context.Context, path string, limit int64) ([]byte, error) {
	file, err := d.ReadStream(ctx, path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	if file.Size > limit {
		return nil, fmt.Errorf("%w: %s is %d bytes, over the limit of %d", storage.ErrTooLarge, path, file.Size, limit)
	}
	contents, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(contents)) > limit {
		return nil, fmt.Errorf("%w: %s grew past the limit of %d bytes", storage.ErrTooLarge, path, limit)
	}

	return contents, nil
}

// JSON reads the file at path (up to [storage.MaxGet] bytes) and decodes its
// JSON contents as T:
//
//	settings, err := disk.JSON[Settings](ctx, "settings.json")
func (d *Disk) JSON[T any](ctx context.Context, path string) (T, error) {
	var value T
	contents, err := d.Get(ctx, path)
	if err != nil {
		return value, err
	}
	err = json.Unmarshal(contents, &value)

	return value, err
}

// Stat returns the size, content type, and last-modified time of the file at
// path. It returns an error matching [fs.ErrNotExist] if the file does not
// exist.
func (d *Disk) Stat(ctx context.Context, path string) (storage.Metadata, error) {
	attrs, err := d.attrs(ctx, "stat", path)
	if err != nil {
		return storage.Metadata{}, err
	}

	return metadataOf(attrs), nil
}

func (d *Disk) attrs(ctx context.Context, op, path string) (*gcs.ObjectAttrs, error) {
	d = d.in(ctx)
	path, err := clean(op, path, false)
	if err != nil {
		return nil, err
	}
	handle, err := d.bucket.handle()
	if err != nil {
		return nil, err
	}
	attrs, err := handle.Object(d.bucket.key(path)).Attrs(ctx)
	if err != nil {
		return nil, missing(op, path, err)
	}

	return attrs, nil
}

func metadataOf(attrs *gcs.ObjectAttrs) storage.Metadata {
	return storage.Metadata{Size: attrs.Size, ContentType: attrs.ContentType, LastModified: attrs.Updated}
}

// Attributes returns everything GCS keeps about the file at path, such as its
// metadata, checksums, and generation. It returns an error matching
// [fs.ErrNotExist] if the file does not exist.
func (d *Disk) Attributes(ctx context.Context, path string) (*gcs.ObjectAttrs, error) {
	return d.attrs(ctx, "stat", path)
}

// Exists reports whether a file exists at path.
func (d *Disk) Exists(ctx context.Context, path string) (bool, error) {
	_, err := d.Stat(ctx, path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	return err == nil, err
}

// Missing reports whether no file exists at path.
func (d *Disk) Missing(ctx context.Context, path string) (bool, error) {
	exists, err := d.Exists(ctx, path)

	return !exists, err
}

// Size returns the size in bytes of the file at path.
func (d *Disk) Size(ctx context.Context, path string) (int64, error) {
	metadata, err := d.Stat(ctx, path)

	return metadata.Size, err
}

// LastModified returns the last modification time of the file at path.
func (d *Disk) LastModified(ctx context.Context, path string) (time.Time, error) {
	metadata, err := d.Stat(ctx, path)

	return metadata.LastModified, err
}

// MimeType returns the content type GCS keeps for the file at path, which
// came from its extension or the writer rather than its contents. It returns
// an empty string if the file has none.
func (d *Disk) MimeType(ctx context.Context, path string) (string, error) {
	metadata, err := d.Stat(ctx, path)

	return metadata.ContentType, err
}

// Delete removes the file at path. Deleting a file that does not exist
// succeeds without error.
func (d *Disk) Delete(ctx context.Context, path string) error {
	d = d.in(ctx)
	path, err := clean("delete", path, false)
	if err != nil {
		return err
	}

	return d.bucket.delete(ctx, d.bucket.key(path))
}

func (b *bucket) delete(ctx context.Context, key string) error {
	handle, err := b.handle()
	if err != nil {
		return err
	}
	if err := handle.Object(key).Delete(ctx); err != nil && !errors.Is(err, gcs.ErrObjectNotExist) {
		return fmt.Errorf("gcs: deleting %s: %w", key, err)
	}

	return nil
}

// Visibility returns whether the file at path is [Public] or [Private], from
// whether its ACL lets allUsers read it. On a disk with uniform bucket-level
// access, it returns [NoPredefinedVisibility]. It returns an error matching
// [fs.ErrNotExist] if the file does not exist.
func (d *Disk) Visibility(ctx context.Context, path string) (Visibility, error) {
	d = d.in(ctx)
	path, err := clean("visibility", path, false)
	if err != nil {
		return "", err
	}
	if d.bucket.cfg.VisibilityHandler == UniformBucketLevelAccess {
		if _, err := d.attrs(ctx, "visibility", path); err != nil {
			return "", err
		}

		return NoPredefinedVisibility, nil
	}

	return d.bucket.visibility(ctx, path)
}

func (b *bucket) visibility(ctx context.Context, path string) (Visibility, error) {
	handle, err := b.handle()
	if err != nil {
		return "", err
	}
	object := handle.Object(b.key(path))
	rules, err := object.ACL().List(ctx)
	if err != nil {
		if err := b.notFound(ctx, object, path, err); err != nil {
			return "", err
		}

		return Private, nil
	}
	for _, rule := range rules {
		if rule.Entity == gcs.AllUsers && rule.Role == gcs.RoleReader {
			return Public, nil
		}
	}

	return Private, nil
}

// SetVisibility makes the file at path public or private, by adding or
// removing the allUsers READER ACL. On a disk with uniform bucket-level
// access, where the bucket's IAM policy decides who reads its files, it does
// nothing, as Flysystem does. It returns an error matching [fs.ErrNotExist] if
// the file does not exist.
func (d *Disk) SetVisibility(ctx context.Context, path string, visibility Visibility) error {
	d = d.in(ctx)
	path, err := clean("visibility", path, false)
	if err != nil {
		return err
	}
	if visibility != Public && visibility != Private {
		return &fs.PathError{Op: "visibility", Path: path, Err: fmt.Errorf("%w: the visibility %q isn't public or private", fs.ErrInvalid, visibility)}
	}
	if d.bucket.cfg.VisibilityHandler == UniformBucketLevelAccess {
		return nil
	}
	handle, err := d.bucket.handle()
	if err != nil {
		return err
	}
	object := handle.Object(d.bucket.key(path))
	if visibility == Public {
		err = object.ACL().Set(ctx, gcs.AllUsers, gcs.RoleReader)
	} else {
		// A 404 here is allUsers having no ACL, so the file is already
		// private, or the file being missing.
		err = object.ACL().Delete(ctx, gcs.AllUsers)
	}
	if err != nil {
		return d.bucket.notFound(ctx, object, path, err)
	}

	return nil
}
