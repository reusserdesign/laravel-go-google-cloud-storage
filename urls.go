package gcs

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"time"

	gcs "cloud.google.com/go/storage"

	"go.laravel.com/storage"
)

// defaultAPIURI is where public URLs start without a storage_api_uri, as the
// PHP client's Rest::DEFAULT_API_ENDPOINT.
const defaultAPIURI = "https://storage.googleapis.com"

// maxLifetime is the longest a V4 signed URL may last.
const maxLifetime = 7 * 24 * time.Hour

// URL returns the public URL of the file at path:
// https://storage.googleapis.com/{bucket}/{path prefix}/{path}, or the
// storage_api_uri followed by the path prefix and path, such as a CNAME
// pointing at storage.googleapis.com. Only a public file, or one in a bucket
// whose IAM policy lets allUsers read, downloads from it; use
// [Disk.TemporaryURL] for private files.
func (d *Disk) URL(ctx context.Context, path string) (string, error) {
	d = d.in(ctx)
	path, err := clean("url", path, false)
	if err != nil {
		return "", err
	}
	base := d.bucket.cfg.StorageAPIURI
	if base == "" {
		base = defaultAPIURI + "/" + url.PathEscape(d.bucket.cfg.Bucket)
	}

	return base + "/" + escapePath(d.bucket.key(path)), nil
}

// TemporaryURL returns a V4 signed URL that downloads the file at path until
// lifetime elapses, up to seven days. With a storage_api_uri, the URL is on
// that bucket-bound hostname.
//
// Signing needs a service account: the key file's, or on Google Cloud
// without a key file, the attached account, which signs through the IAM
// Credentials API and so needs the Service Account Token Creator role on
// itself.
func (d *Disk) TemporaryURL(ctx context.Context, path string, lifetime time.Duration) (string, error) {
	request, err := d.sign(ctx, path, lifetime, false)

	return request.URL, err
}

// TemporaryUploadURL returns a V4 signed request that lets a browser upload a
// file to path with PUT until lifetime elapses, up to seven days, which keeps
// large files such as videos from passing through the application. Pass the
// returned URL, method, and headers to the client unchanged: on a public disk
// that uses ACLs, the headers make the upload public.
func (d *Disk) TemporaryUploadURL(ctx context.Context, path string, lifetime time.Duration) (storage.SignedRequest, error) {
	return d.sign(ctx, path, lifetime, true)
}

func (d *Disk) sign(ctx context.Context, path string, lifetime time.Duration, upload bool) (storage.SignedRequest, error) {
	d = d.in(ctx)
	path, err := clean("url", path, false)
	if err != nil {
		return storage.SignedRequest{}, err
	}
	if lifetime <= 0 || lifetime > maxLifetime {
		return storage.SignedRequest{}, &fs.PathError{Op: "url", Path: path, Err: fmt.Errorf("%w: a temporary URL lasts more than no time and up to seven days, not %s", fs.ErrInvalid, lifetime)}
	}
	handle, err := d.bucket.handle()
	if err != nil {
		return storage.SignedRequest{}, err
	}

	request := storage.SignedRequest{Method: http.MethodGet, Header: http.Header{}}
	opts := &gcs.SignedURLOptions{
		Scheme:         gcs.SigningSchemeV4,
		Method:         http.MethodGet,
		Expires:        time.Now().Add(lifetime),
		Insecure:       d.bucket.insecure,
		GoogleAccessID: d.bucket.signer.accessID,
		PrivateKey:     d.bucket.signer.privateKey,
	}
	if upload {
		request.Method, opts.Method = http.MethodPut, http.MethodPut
		if acl := d.bucket.predefinedACL(d.bucket.cfg.Visibility); acl == "publicRead" {
			request.Header.Set("X-Goog-Acl", "public-read")
			opts.Headers = []string{"x-goog-acl:public-read"}
		}
	}
	if uri := d.bucket.cfg.StorageAPIURI; uri != "" {
		parsed, _ := url.Parse(uri)
		opts.Style = gcs.BucketBoundHostname(parsed.Host)
		opts.Insecure = parsed.Scheme == "http"
	}

	request.URL, err = handle.SignedURL(d.bucket.key(path), opts)
	if err != nil {
		return storage.SignedRequest{}, fmt.Errorf("gcs: signing a URL for %s: %w", path, err)
	}

	return request, nil
}
