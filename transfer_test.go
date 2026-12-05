package gcs_test

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"testing"

	"go.laravel.com/config"
	"go.laravel.com/storage"

	gcs "github.com/reusserdesign/laravel-go-google-cloud-storage"
)

func localDisk(t *testing.T) *storage.Disk {
	t.Helper()
	disk, err := storage.New(config.Filesystems{
		Default: "local",
		Disks:   map[string]config.Disk{"local": config.LocalDisk{Root: t.TempDir()}},
	}, t.TempDir(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}

	return disk
}

func TestCopyAndMove(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	put(t, disk, "reports/annual.pdf", "pdf")

	if err := disk.Copy(ctx, "reports/annual.pdf", "archive/annual.pdf"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"reports/annual.pdf", "archive/annual.pdf"} {
		if contents, err := disk.Get(ctx, path); string(contents) != "pdf" || err != nil {
			t.Errorf("Get(%s) = %q, %v", path, contents, err)
		}
	}

	if err := disk.Move(ctx, "reports/annual.pdf", "moved/annual.pdf"); err != nil {
		t.Fatal(err)
	}
	if exists, _ := disk.Exists(ctx, "reports/annual.pdf"); exists {
		t.Error("Move left the original")
	}
	if contents, _ := disk.Get(ctx, "moved/annual.pdf"); string(contents) != "pdf" {
		t.Errorf("moved file = %q", contents)
	}

	if err := disk.Copy(ctx, "missing.pdf", "copy.pdf"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Copy of a missing file = %v", err)
	}
	if err := disk.Move(ctx, "moved/annual.pdf", "./moved//annual.pdf"); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("Move onto itself = %v", err)
	}
	if exists, _ := disk.Exists(ctx, "moved/annual.pdf"); !exists {
		t.Error("moving a file onto itself deleted it")
	}
	if err := disk.Copy(ctx, "moved/annual.pdf", "../escape"); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("Copy to an invalid path = %v", err)
	}
}

func TestCopiesKeepVisibility(t *testing.T) {
	disk, server := newDisk(t)
	ctx := context.Background()
	if err := disk.PutWith(ctx, "public.png", []byte("x"), gcs.WithVisibility(gcs.Public)); err != nil {
		t.Fatal(err)
	}
	put(t, disk, "private.png", "x")

	if err := disk.Copy(ctx, "public.png", "copies/public.png"); err != nil {
		t.Fatal(err)
	}
	if err := disk.Copy(ctx, "private.png", "copies/private.png"); err != nil {
		t.Fatal(err)
	}
	if v, _ := disk.Visibility(ctx, "copies/public.png"); v != gcs.Public {
		t.Errorf("copy of a public file is %s (%v)", v, aclOf(t, server, "bucket", "copies/public.png"))
	}
	if v, _ := disk.Visibility(ctx, "copies/private.png"); v != gcs.Private {
		t.Errorf("copy of a private file is %s", v)
	}
}

func TestCopyBetweenGCSDisks(t *testing.T) {
	server := newServer(t)
	ctx := context.Background()
	from := server.Disk("from")
	from.PathPrefix = "a"
	source, err := gcs.NewDisk(from)
	if err != nil {
		t.Fatal(err)
	}
	put(t, source, "file.txt", "contents")

	// Disks with the same client options share an account, so GCS copies
	// between them; disks without one stream the file.
	shared := server.Disk("to")
	shared.ClientOptions = from.ClientOptions
	shared.PathPrefix = "b"
	separate := server.Disk("to")
	separate.PathPrefix = "c"

	for name, cfg := range map[string]gcs.DiskConfig{"shared": shared, "separate": separate} {
		target, err := gcs.NewDisk(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := source.CopyToDisk(ctx, "file.txt", target, "copied.txt"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if contents, err := target.Get(ctx, "copied.txt"); string(contents) != "contents" || err != nil {
			t.Errorf("%s: copied file = %q, %v", name, contents, err)
		}
	}
	if got := strings.Join(objects(t, server, "to"), ","); got != "b/copied.txt,c/copied.txt" {
		t.Errorf("objects = %q", got)
	}

	target, _ := gcs.NewDisk(separate)
	if err := source.MoveToDisk(ctx, "file.txt", target, ""); err != nil {
		t.Fatal(err)
	}
	if exists, _ := source.Exists(ctx, "file.txt"); exists {
		t.Error("MoveToDisk left the original")
	}
	if exists, _ := target.Exists(ctx, "file.txt"); !exists {
		t.Error("MoveToDisk didn't keep the path")
	}
}

func TestCopyOntoTheSameObjectFromAnotherDisk(t *testing.T) {
	server := newServer(t)
	cfg := server.Disk("bucket")
	root, _ := gcs.NewDisk(cfg)
	cfg.PathPrefix = "nested"
	nested, _ := gcs.NewDisk(cfg)
	put(t, root, "nested/file.txt", "x")

	if err := nested.MoveToDisk(context.Background(), "file.txt", root, "nested/file.txt"); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("MoveToDisk onto the same object = %v", err)
	}
	if exists, _ := root.Exists(context.Background(), "nested/file.txt"); !exists {
		t.Error("the file was deleted")
	}
}

func TestCopyToAndFromStorageDisks(t *testing.T) {
	disk, _ := newDisk(t)
	local := localDisk(t)
	ctx := context.Background()
	put(t, disk, "exports/orders.csv", "id\n1\n")

	if err := disk.CopyToDisk(ctx, "exports/orders.csv", local, ""); err != nil {
		t.Fatal(err)
	}
	if contents, err := local.Get(ctx, "exports/orders.csv"); string(contents) != "id\n1\n" || err != nil {
		t.Errorf("local copy = %q, %v", contents, err)
	}
	if err := disk.MoveToDisk(ctx, "exports/orders.csv", local, "moved.csv"); err != nil {
		t.Fatal(err)
	}
	if exists, _ := disk.Exists(ctx, "exports/orders.csv"); exists {
		t.Error("MoveToDisk left the original")
	}

	if err := disk.CopyFromDisk(ctx, local, "moved.csv", "imports/orders.csv"); err != nil {
		t.Fatal(err)
	}
	if contents, _ := disk.Get(ctx, "imports/orders.csv"); string(contents) != "id\n1\n" {
		t.Errorf("imported file = %q", contents)
	}
	if err := disk.MoveFromDisk(ctx, local, "moved.csv", ""); err != nil {
		t.Fatal(err)
	}
	if exists, _ := local.Exists(ctx, "moved.csv"); exists {
		t.Error("MoveFromDisk left the original")
	}
	if exists, _ := disk.Exists(ctx, "moved.csv"); !exists {
		t.Error("MoveFromDisk didn't keep the path")
	}
	if err := disk.CopyFromDisk(ctx, local, "missing.csv", ""); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("CopyFromDisk of a missing file = %v", err)
	}
}
