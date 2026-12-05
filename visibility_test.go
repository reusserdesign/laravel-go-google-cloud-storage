package gcs_test

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"testing"

	gcs "github.com/reusserdesign/laravel-go-google-cloud-storage"
)

func TestFilesArePrivateByDefault(t *testing.T) {
	disk, server := newDisk(t)
	ctx := context.Background()
	put(t, disk, "invoice.pdf", "x")

	if v, err := disk.Visibility(ctx, "invoice.pdf"); v != gcs.Private || err != nil {
		t.Errorf("Visibility = %q, %v", v, err)
	}
	if slices.Contains(aclOf(t, server, "bucket", "invoice.pdf"), "allUsers:READER") {
		t.Error("a private file is readable by allUsers")
	}
}

func TestPublicDisks(t *testing.T) {
	disk, server := newDisk(t, func(cfg *gcs.DiskConfig) { cfg.Visibility = gcs.Public })
	ctx := context.Background()
	put(t, disk, "avatar.png", "x")
	if err := disk.MakeDirectory(ctx, "folder"); err != nil {
		t.Fatal(err)
	}

	if v, err := disk.Visibility(ctx, "avatar.png"); v != gcs.Public || err != nil {
		t.Errorf("Visibility = %q, %v", v, err)
	}
	if !slices.Contains(aclOf(t, server, "bucket", "folder/"), "allUsers:READER") {
		t.Error("a public disk's directory isn't public")
	}
	if err := disk.PutWith(ctx, "secret.txt", []byte("x"), gcs.WithVisibility(gcs.Private)); err != nil {
		t.Fatal(err)
	}
	if v, _ := disk.Visibility(ctx, "secret.txt"); v != gcs.Private {
		t.Errorf("a file written private on a public disk is %s", v)
	}
}

func TestSetVisibility(t *testing.T) {
	disk, server := newDisk(t)
	ctx := context.Background()
	put(t, disk, "folder/my_file.txt", "x")

	if err := disk.SetVisibility(ctx, "folder/my_file.txt", gcs.Public); err != nil {
		t.Fatal(err)
	}
	if v, _ := disk.Visibility(ctx, "folder/my_file.txt"); v != gcs.Public {
		t.Errorf("after making it public, Visibility = %s (%v)", v, aclOf(t, server, "bucket", "folder/my_file.txt"))
	}
	if err := disk.SetVisibility(ctx, "folder/my_file.txt", gcs.Private); err != nil {
		t.Fatal(err)
	}
	if v, _ := disk.Visibility(ctx, "folder/my_file.txt"); v != gcs.Private {
		t.Errorf("after making it private, Visibility = %s", v)
	}
	// Making a private file private again is fine.
	if err := disk.SetVisibility(ctx, "folder/my_file.txt", gcs.Private); err != nil {
		t.Errorf("making a private file private = %v", err)
	}

	if err := disk.SetVisibility(ctx, "missing.txt", gcs.Public); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("SetVisibility(public) of a missing file = %v", err)
	}
	if err := disk.SetVisibility(ctx, "missing.txt", gcs.Private); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("SetVisibility(private) of a missing file = %v", err)
	}
	if _, err := disk.Visibility(ctx, "missing.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Visibility of a missing file = %v", err)
	}
	if err := disk.SetVisibility(ctx, "folder/my_file.txt", "world"); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("SetVisibility(world) = %v", err)
	}
}

func TestUniformBucketLevelAccess(t *testing.T) {
	for _, handler := range []gcs.VisibilityHandler{
		gcs.UniformBucketLevelAccess,
		`\League\Flysystem\GoogleCloudStorage\UniformBucketLevelAccessVisibility`,
	} {
		disk, server := newDisk(t, func(cfg *gcs.DiskConfig) {
			cfg.Visibility = gcs.Public
			cfg.VisibilityHandler = handler
		})
		ctx := context.Background()
		put(t, disk, "file.txt", "x")
		if err := disk.MakeDirectory(ctx, "folder"); err != nil {
			t.Fatal(err)
		}

		if acl := aclOf(t, server, "bucket", "file.txt"); slices.Contains(acl, "allUsers:READER") {
			t.Errorf("%s: wrote an ACL: %v", handler, acl)
		}
		if v, err := disk.Visibility(ctx, "file.txt"); v != gcs.NoPredefinedVisibility || err != nil {
			t.Errorf("%s: Visibility = %q, %v", handler, v, err)
		}
		if err := disk.SetVisibility(ctx, "file.txt", gcs.Public); err != nil {
			t.Errorf("%s: SetVisibility = %v", handler, err)
		}
		if acl := aclOf(t, server, "bucket", "file.txt"); slices.Contains(acl, "allUsers:READER") {
			t.Errorf("%s: SetVisibility wrote an ACL: %v", handler, acl)
		}
		if _, err := disk.Visibility(ctx, "missing.txt"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: Visibility of a missing file = %v", handler, err)
		}
		if err := disk.Copy(ctx, "file.txt", "copy.txt"); err != nil {
			t.Errorf("%s: Copy = %v", handler, err)
		}
	}
}
