# Google Cloud Storage for Laravel for Go

A Google Cloud Storage disk for [Laravel for Go](https://go.laravel.com), after [spatie/laravel-google-cloud-storage](https://github.com/spatie/laravel-google-cloud-storage): streaming reads and writes, metadata, copies and moves, directories, visibility through object ACLs or uniform bucket-level access, public URLs, and V4 signed temporary download and upload URLs. It uses Google's [`cloud.google.com/go/storage`](https://pkg.go.dev/cloud.google.com/go/storage) client.

## Install

```shell
go get github.com/reusserdesign/laravel-go-google-cloud-storage
```

In `bootstrap/app.go`, install the package:

```go
import gcs "github.com/reusserdesign/laravel-go-google-cloud-storage"

Packages: []laravel.Package{
	gcs.New(),
},
```

Set `GOOGLE_CLOUD_STORAGE_BUCKET`, and the `gcs` disk is ready. A gcs disk has the methods of the storage package's disks, taking a context first:

```go
disk := gcs.From(r) // the default gcs disk; gcs.Use("media") for another

err := disk.Put(r, "avatars/1", contents)
exists, err := disk.Exists(r, "file.jpg")
modified, err := disk.LastModified(r, "file1.jpg")
err = disk.Copy(r, "old/file1.jpg", "new/file1.jpg")
err = disk.Move(r, "old/file1.jpg", "new/file1.jpg")
link, err := disk.URL(r, "folder/my_file.txt")
link, err = disk.TemporaryURL(r, "folder/my_file.txt", 30*time.Minute)
err = disk.SetVisibility(r, "folder/my_file.txt", gcs.Public)
```

Also `Get`, `GetWithLimit`, `JSON[T]`, `ReadStream` (an `io.ReadSeekCloser` that seeks with range requests), `WriteStream`, `Stat`, `Size`, `MimeType`, `Missing`, `Delete`, `Files`, `AllFiles`, `Directories`, `AllDirectories`, `MakeDirectory`, `DirectoryExists`, `DeleteDirectory`, `Visibility`, and `TemporaryUploadURL`. Paths and errors follow the storage package: a missing file's error matches `fs.ErrNotExist`, an invalid path's matches `fs.ErrInvalid`, and `Get` refuses files over 8 MiB with `storage.ErrTooLarge`. A disk is an `fs.FS` too.

`PutWith` and `WriteStreamWith` take options, as the options of Laravel's `put`:

```go
err := disk.PutWith(r, "avatars/1.png", avatar,
	gcs.WithVisibility(gcs.Public),
	gcs.WithContentType("image/png"),
	gcs.WithMetadata(gcs.ObjectMetadata{CacheControl: "no-cache"}))
```

`CopyToDisk` and `MoveToDisk` take another gcs disk, which GCS copies to without the bytes passing through the application when both disks use the same credentials, or a `*storage.Disk`. `CopyFromDisk` and `MoveFromDisk` bring a file over from a `*storage.Disk`:

```go
err := gcs.From(r).CopyToDisk(r, "reports/annual.pdf", storage.Use("local"), "")
err = gcs.From(r).MoveFromDisk(r, storage.Use("local"), "exports/orders.csv", "")
```

For anything else, `Client`, `Object` and `Attributes` return the Google client, an object's handle below the disk's prefix, and all of an object's attributes.

## Configuration

| Variable | Disk option | |
| --- | --- | --- |
| `GOOGLE_CLOUD_STORAGE_BUCKET` | `bucket` | Adds the `gcs` disk on this bucket |
| `GOOGLE_CLOUD_KEY_FILE` | `key_file_path` | A JSON credentials file, such as a service account key |
| `GOOGLE_CLOUD_PROJECT_ID` | `project_id` | Kept for parity: object operations don't need it |
| `GOOGLE_CLOUD_STORAGE_PATH_PREFIX` | `path_prefix` | A folder in the bucket that the disk's paths are relative to |
| `GOOGLE_CLOUD_STORAGE_API_URI` | `storage_api_uri` | The start of public URLs, and the bucket-bound host of temporary URLs (see below) |
| `GOOGLE_CLOUD_STORAGE_API_ENDPOINT` | `api_endpoint` | Another JSON API endpoint, such as an emulator's. `/storage/v1/` is added to one without a path. |

Set the other options, and add disks, in code. The fields of `gcs.DiskConfig` are the PHP package's disk options:

```go
gcs.New(func(cfg *gcs.Config) {
	cfg.Disks["media"] = gcs.DiskConfig{
		Bucket:            "acme-media",
		KeyFile:           map[string]string{"type": "service_account", "client_email": "...", "private_key": "..."}, // key_file
		Visibility:        gcs.Public,                       // visibility: public or private (the default)
		VisibilityHandler: gcs.UniformBucketLevelAccess,     // visibility_handler
		Metadata:          gcs.ObjectMetadata{CacheControl: "public,max-age=86400"}, // metadata
	}
	cfg.Default = "media" // the disk gcs.From returns: gcs unless changed
})
```

### Authentication

Without `key_file_path` or `key_file`, the client finds [Application Default Credentials](https://cloud.google.com/docs/authentication/application-default-credentials), as the PHP client does: `GOOGLE_APPLICATION_CREDENTIALS`, then gcloud's `application_default_credentials.json`, then the service account attached to App Engine, Compute Engine, Cloud Run or GKE. The client is built on the disk's first use, so the application starts without credentials until it touches the bucket.

### Public URLs

`URL` returns `https://storage.googleapis.com/{bucket}/{path prefix}/{path}`, or, with `GOOGLE_CLOUD_STORAGE_API_URI`, that URI followed by the path prefix and path. For a custom domain, [point a CNAME](https://cloud.google.com/storage/docs/request-endpoints#cname) at `storage.googleapis.com`. Only a public file, or one in a bucket whose IAM policy lets `allUsers` read, downloads from it.

### Temporary URLs

`TemporaryURL` returns a V4 signed URL lasting up to seven days. `TemporaryUploadURL` returns a `storage.SignedRequest`, a signed `PUT` the browser sends with the returned headers; on a public disk that uses ACLs, the headers include `x-goog-acl: public-read`. With `GOOGLE_CLOUD_STORAGE_API_URI`, both are on that bucket-bound host.

Signing needs a service account: the key file's, or, on Google Cloud without a key file, the attached account, which then signs through the IAM Credentials API and needs the Service Account Token Creator role on itself.

### Uniform bucket-level access

A bucket with uniform bucket-level access refuses ACLs, with "Cannot insert legacy ACL for an object when uniform bucket-level access is enabled". Set `VisibilityHandler: gcs.UniformBucketLevelAccess` (the PHP class name `League\Flysystem\GoogleCloudStorage\UniformBucketLevelAccessVisibility` works too), and the disk sends no ACLs. `Visibility` then reports `gcs.NoPredefinedVisibility` and `SetVisibility` does nothing, as in Flysystem, since the bucket's IAM policy decides who reads its files.

### Directories

GCS has no directories, only names with slashes. As in Flysystem, each prefix up to a slash is a directory, and `MakeDirectory` writes an empty object named `path/` so an empty directory exists too. Listings leave those objects out of files.

## Testing an application

Package `gcstest` runs disks against an in-process fake of Google Cloud Storage ([fake-gcs-server](https://github.com/fsouza/fake-gcs-server)), so tests need no bucket or credentials. Pass `gcstest.FakeDisk` the gcs disks to fake when you build a test's client, as `laraveltest.FakeDisk` fakes the storage package's disks. Without names, it fakes the default gcs disk. A faked disk keeps its path prefix, visibility and metadata:

```go
import "github.com/reusserdesign/laravel-go-google-cloud-storage/gcstest"

client := tests.New(t, gcstest.FakeDisk())

client.Get("/export").AssertOK()

exists, err := gcs.From(client.Context()).Exists(client.Context(), "exports/orders.csv")
```

`gcstest.Fake(t)` is the same as a configure function, for `gcs.New(gcstest.Fake(t))`. Each fake is a server of its own, so tests that run at the same time never share files. Temporary URLs are signed with a key made for the test process, and the fake serves them, so a test can download or upload through one. `gcstest.NewServer(t).Disk("bucket")` gives a `gcs.DiskConfig` for `gcs.NewDisk`, for code outside an application.

## Differences from the PHP package

- The storage package's disks are a closed set, so a gcs disk is a `*gcs.Disk`, found with `gcs.From` and `gcs.Use`, rather than a `*storage.Disk` selected by `FILESYSTEM_DISK`. It has the same methods, so code moves between them by changing how it gets the disk. `web.DiskDownload` takes only a `*storage.Disk`: for a gcs file, redirect to a `TemporaryURL`, or stream `ReadStream` with `web.Attachment`.
- `TemporaryUploadURL` returns a V4 signed `PUT`, matching the storage package, rather than the PHP client's resumable upload session URI.
- `key_file` is a map of strings, the fields of a credentials file.
- `project_id` isn't needed by the Go client and is only kept in the settings.
- The Laravel `root` and `prefix` disk options are folded into `path_prefix`.
- Public URLs escape each path segment.

## Testing this package

```shell
go test ./...
```

The tests run against an in-process fake GCS server, never a real bucket.

## License

MIT. Ported from [spatie/laravel-google-cloud-storage](https://github.com/spatie/laravel-google-cloud-storage), MIT, Copyright (c) Spatie.
