package gcs_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"
	"time"

	"go.laravel.com/storage"

	gcs "github.com/reusserdesign/laravel-go-google-cloud-storage"
)

func TestPutAndGet(t *testing.T) {
	disk, server := newDisk(t)
	ctx := context.Background()

	put(t, disk, "reports/monthly.csv", "name,total\nTaylor,42\n")
	contents, err := disk.Get(ctx, "reports/monthly.csv")
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "name,total\nTaylor,42\n" {
		t.Errorf("Get = %q", contents)
	}

	put(t, disk, "reports/monthly.csv", "replaced")
	if contents, _ := disk.Get(ctx, "reports/monthly.csv"); string(contents) != "replaced" {
		t.Errorf("Get after replacing = %q", contents)
	}
	if got := objects(t, server, "bucket"); strings.Join(got, ",") != "reports/monthly.csv" {
		t.Errorf("objects = %v", got)
	}
}

func TestPathsAreCleaned(t *testing.T) {
	disk, server := newDisk(t)
	put(t, disk, "./a//b/./c.txt", "x")
	if got := objects(t, server, "bucket"); strings.Join(got, ",") != "a/b/c.txt" {
		t.Errorf("objects = %v", got)
	}
}

func TestInvalidPathsAreRefused(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	for _, path := range []string{"", ".", "/etc/passwd", "../secrets", "a/../../b", `a\b`, "a\x00b"} {
		if err := disk.Put(ctx, path, []byte("x")); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("Put(%q) = %v, want fs.ErrInvalid", path, err)
		}
		if _, err := disk.Get(ctx, path); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("Get(%q) = %v, want fs.ErrInvalid", path, err)
		}
		if _, err := disk.URL(ctx, path); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("URL(%q) = %v, want fs.ErrInvalid", path, err)
		}
	}
	for path, err := range disk.Files(ctx, "../up") {
		if path != "" || !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("Files(../up) = %q, %v", path, err)
		}
	}
}

func TestMissingFiles(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()

	if _, err := disk.Get(ctx, "nope.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Get = %v, want fs.ErrNotExist", err)
	}
	if _, err := disk.ReadStream(ctx, "nope.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadStream = %v, want fs.ErrNotExist", err)
	}
	if _, err := disk.Stat(ctx, "nope.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat = %v, want fs.ErrNotExist", err)
	}
	if exists, err := disk.Exists(ctx, "nope.txt"); exists || err != nil {
		t.Errorf("Exists = %v, %v", exists, err)
	}
	if missing, err := disk.Missing(ctx, "nope.txt"); !missing || err != nil {
		t.Errorf("Missing = %v, %v", missing, err)
	}

	put(t, disk, "yes.txt", "here")
	if exists, err := disk.Exists(ctx, "yes.txt"); !exists || err != nil {
		t.Errorf("Exists = %v, %v", exists, err)
	}
}

func TestStreams(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()

	// Larger than the client's 16 MiB chunk, so the upload is resumable.
	large := bytes.Repeat([]byte("0123456789abcdef"), (17<<20)/16)
	if err := disk.WriteStream(ctx, "exports/large.bin", bytes.NewReader(large)); err != nil {
		t.Fatal(err)
	}

	file, err := disk.ReadStream(ctx, "exports/large.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if file.Size != int64(len(large)) {
		t.Errorf("Size = %d, want %d", file.Size, len(large))
	}
	read, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(read, large) {
		t.Error("ReadStream read other bytes than were written")
	}
}

func TestSeeking(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	put(t, disk, "alphabet.txt", "abcdefghijklmnopqrstuvwxyz")

	file, err := disk.ReadStream(ctx, "alphabet.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	first := make([]byte, 3)
	if _, err := io.ReadFull(file, first); err != nil || string(first) != "abc" {
		t.Fatalf("first read = %q, %v", first, err)
	}
	if offset, err := file.Seek(10, io.SeekStart); offset != 10 || err != nil {
		t.Fatalf("Seek = %d, %v", offset, err)
	}
	middle := make([]byte, 5)
	if _, err := io.ReadFull(file, middle); err != nil || string(middle) != "klmno" {
		t.Errorf("read after seeking = %q, %v", middle, err)
	}
	if offset, _ := file.Seek(-2, io.SeekCurrent); offset != 13 {
		t.Errorf("Seek(-2, current) = %d, want 13", offset)
	}
	if offset, _ := file.Seek(-3, io.SeekEnd); offset != 23 {
		t.Errorf("Seek(-3, end) = %d, want 23", offset)
	}
	rest, err := io.ReadAll(file)
	if err != nil || string(rest) != "xyz" {
		t.Errorf("read to the end = %q, %v", rest, err)
	}
	if n, err := file.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Errorf("read past the end = %d, %v", n, err)
	}
	if _, err := file.Seek(-1, io.SeekStart); err == nil {
		t.Error("seeking before the start succeeded")
	}
	info, err := file.Stat()
	if err != nil || info.Name() != "alphabet.txt" || info.Size() != 26 || info.IsDir() {
		t.Errorf("Stat = %v, %v", info, err)
	}
}

func TestReadsStayOnTheOpenedGeneration(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	put(t, disk, "file.txt", "first version")

	file, err := disk.ReadStream(ctx, "file.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	put(t, disk, "file.txt", "second version, longer")

	if _, err := file.Seek(6, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if rest, err := io.ReadAll(file); err == nil && string(rest) != "version" {
		t.Errorf("read a replaced file as %q", rest)
	}
}

func TestGetLimits(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	put(t, disk, "big.txt", strings.Repeat("x", 100))

	if _, err := disk.GetWithLimit(ctx, "big.txt", 99); !errors.Is(err, storage.ErrTooLarge) {
		t.Errorf("GetWithLimit = %v, want storage.ErrTooLarge", err)
	}
	if contents, err := disk.GetWithLimit(ctx, "big.txt", 100); err != nil || len(contents) != 100 {
		t.Errorf("GetWithLimit at the limit = %d bytes, %v", len(contents), err)
	}
}

func TestJSON(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	put(t, disk, "settings.json", `{"theme":"dark","notifications":true}`)

	type Settings struct {
		Theme         string `json:"theme"`
		Notifications bool   `json:"notifications"`
	}
	settings, err := disk.JSON[Settings](ctx, "settings.json")
	if err != nil {
		t.Fatal(err)
	}
	if settings.Theme != "dark" || !settings.Notifications {
		t.Errorf("JSON = %+v", settings)
	}
	if _, err := disk.JSON[Settings](ctx, "missing.json"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("JSON of a missing file = %v", err)
	}
}

func TestMetadata(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	before := time.Now().Add(-time.Minute)
	put(t, disk, "data/report.json", `{"ok":true}`)

	metadata, err := disk.Stat(ctx, "data/report.json")
	if err != nil {
		t.Fatal(err)
	}
	if metadata.Size != 11 {
		t.Errorf("Size = %d", metadata.Size)
	}
	if metadata.ContentType != "application/json" {
		t.Errorf("ContentType = %q", metadata.ContentType)
	}
	if metadata.LastModified.Before(before) || metadata.LastModified.After(time.Now().Add(time.Minute)) {
		t.Errorf("LastModified = %v", metadata.LastModified)
	}

	if size, err := disk.Size(ctx, "data/report.json"); size != 11 || err != nil {
		t.Errorf("Size = %d, %v", size, err)
	}
	if mime, err := disk.MimeType(ctx, "data/report.json"); mime != "application/json" || err != nil {
		t.Errorf("MimeType = %q, %v", mime, err)
	}
	if modified, err := disk.LastModified(ctx, "data/report.json"); !modified.Equal(metadata.LastModified) || err != nil {
		t.Errorf("LastModified = %v, %v", modified, err)
	}

	file, err := disk.ReadStream(ctx, "data/report.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if file.ContentType != "application/json" || file.Size != 11 || file.LastModified.IsZero() {
		t.Errorf("ReadStream metadata = %+v", file.Metadata)
	}
}

func TestWrittenMetadata(t *testing.T) {
	disk, _ := newDisk(t, func(cfg *gcs.DiskConfig) {
		cfg.Metadata = gcs.ObjectMetadata{CacheControl: "public,max-age=86400", Custom: map[string]string{"app": "laravel"}}
	})
	ctx := context.Background()

	put(t, disk, "plain.txt", "x")
	attrs, err := disk.Attributes(ctx, "plain.txt")
	if err != nil {
		t.Fatal(err)
	}
	if attrs.CacheControl != "public,max-age=86400" || attrs.Metadata["app"] != "laravel" {
		t.Errorf("disk metadata = %q, %v", attrs.CacheControl, attrs.Metadata)
	}

	err = disk.PutWith(ctx, "custom.bin", []byte("x"),
		gcs.WithContentType("application/x-custom"),
		gcs.WithMetadata(gcs.ObjectMetadata{ContentDisposition: "attachment", Custom: map[string]string{"user": "1"}}))
	if err != nil {
		t.Fatal(err)
	}
	attrs, err = disk.Attributes(ctx, "custom.bin")
	if err != nil {
		t.Fatal(err)
	}
	if attrs.ContentType != "application/x-custom" {
		t.Errorf("ContentType = %q", attrs.ContentType)
	}
	if attrs.ContentDisposition != "attachment" || attrs.CacheControl != "public,max-age=86400" {
		t.Errorf("merged metadata = %q, %q", attrs.ContentDisposition, attrs.CacheControl)
	}
	if attrs.Metadata["app"] != "laravel" || attrs.Metadata["user"] != "1" {
		t.Errorf("custom metadata = %v", attrs.Metadata)
	}
}

func TestDelete(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	put(t, disk, "gone.txt", "x")

	if err := disk.Delete(ctx, "gone.txt"); err != nil {
		t.Fatal(err)
	}
	if exists, _ := disk.Exists(ctx, "gone.txt"); exists {
		t.Error("the file is still there")
	}
	if err := disk.Delete(ctx, "gone.txt"); err != nil {
		t.Errorf("deleting a missing file = %v", err)
	}
}

func TestFailedWritesKeepThePreviousFile(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	put(t, disk, "keep.txt", "previous")

	broken := io.MultiReader(strings.NewReader("partial"), errReader{})
	if err := disk.WriteStream(ctx, "keep.txt", broken); err == nil {
		t.Fatal("a write from a failing reader succeeded")
	}
	if contents, _ := disk.Get(ctx, "keep.txt"); string(contents) != "previous" {
		t.Errorf("after a failed write, the file is %q", contents)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("the connection dropped") }

func TestDiskIsAnFS(t *testing.T) {
	disk, _ := newDisk(t)
	put(t, disk, "docs/readme.txt", "hello")

	contents, err := fs.ReadFile(disk, "docs/readme.txt")
	if err != nil || string(contents) != "hello" {
		t.Errorf("fs.ReadFile = %q, %v", contents, err)
	}
	if _, err := disk.Open("/docs/readme.txt"); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("Open of an absolute path = %v", err)
	}
	if _, err := disk.Open("docs/missing.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Open of a missing file = %v", err)
	}
	if _, err := gcs.Use("gcs").Open("docs/readme.txt"); err == nil {
		t.Error("Open on a lazy disk succeeded")
	}
}
