package gcstest_test

import (
	"context"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"

	gcs "github.com/reusserdesign/laravel-go-google-cloud-storage"
	"github.com/reusserdesign/laravel-go-google-cloud-storage/gcstest"
)

func TestFakeAddsTheDefaultDisk(t *testing.T) {
	cfg := gcs.Config{}
	gcstest.Fake(t)(&cfg)
	disk, ok := cfg.Disks["gcs"]
	if !ok || disk.Bucket != "gcs" || disk.APIEndpoint == "" {
		t.Fatalf("Disks = %v", cfg.Disks)
	}

	opened, err := gcs.NewDisk(disk)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := opened.Put(ctx, "a.txt", []byte("faked")); err != nil {
		t.Fatal(err)
	}
	if contents, err := opened.Get(ctx, "a.txt"); string(contents) != "faked" || err != nil {
		t.Errorf("Get = %q, %v", contents, err)
	}
}

func TestFakeKeepsADisksSettings(t *testing.T) {
	cfg := gcs.Config{Default: "media", Disks: map[string]gcs.DiskConfig{
		"media": {
			Bucket:            "real-bucket",
			KeyFilePath:       "/secrets/key.json",
			PathPrefix:        "uploads",
			StorageAPIURI:     "https://cdn.example.com",
			Visibility:        gcs.Public,
			VisibilityHandler: gcs.UniformBucketLevelAccess,
			Metadata:          gcs.ObjectMetadata{CacheControl: "no-cache"},
		},
	}}
	gcstest.Fake(t)(&cfg)

	faked := cfg.Disks["media"]
	if faked.Bucket != "media" || faked.KeyFilePath != "" {
		t.Errorf("the fake kept the real bucket or key: %q, %q", faked.Bucket, faked.KeyFilePath)
	}
	if faked.PathPrefix != "uploads" || faked.StorageAPIURI != "https://cdn.example.com" || faked.Visibility != gcs.Public ||
		faked.VisibilityHandler != gcs.UniformBucketLevelAccess || faked.Metadata.CacheControl != "no-cache" {
		t.Errorf("the fake dropped settings: %+v", faked)
	}
}

func TestFakesDontShareFiles(t *testing.T) {
	ctx := context.Background()
	first, _ := gcs.NewDisk(gcstest.NewServer(t).Disk("bucket"))
	second, _ := gcs.NewDisk(gcstest.NewServer(t).Disk("bucket"))
	if err := first.Put(ctx, "a.txt", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if exists, _ := second.Exists(ctx, "a.txt"); exists {
		t.Error("two fakes share a bucket")
	}
}

func TestKeyFile(t *testing.T) {
	key := gcstest.KeyFile()
	if key["type"] != "service_account" || key["client_email"] != gcstest.ServiceAccount || key["private_key"] != string(gcstest.PrivateKey()) {
		t.Errorf("KeyFile = %v", key["client_email"])
	}
}

func TestFakeDiskOption(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{gcs.New(func(cfg *gcs.Config) {
			cfg.Disks["gcs"] = gcs.DiskConfig{Bucket: "production-bucket", PathPrefix: "app"}
		})},
	}, gcstest.FakeDisk())
	ctx := client.Context()

	disk := gcs.From(ctx)
	if err := disk.Put(ctx, "a.txt", []byte("faked")); err != nil {
		t.Fatal(err)
	}
	cfg := disk.Config(ctx)
	if cfg.Bucket != "gcs" || cfg.PathPrefix != "app" {
		t.Errorf("faked disk = %q, %q", cfg.Bucket, cfg.PathPrefix)
	}
}

func TestFakeDiskNeedsThePackage(t *testing.T) {
	recorder := &fatalRecorder{TB: t}
	func() {
		defer func() { recover() }()
		gcstest.FakeDisk().Install(recorder, &laravel.Options{})
	}()
	if !recorder.failed {
		t.Error("FakeDisk without the package didn't fail the test")
	}
}

type fatalRecorder struct {
	testing.TB
	failed bool
}

func (r *fatalRecorder) Helper() {}

func (r *fatalRecorder) Fatal(...any) {
	r.failed = true
	panic("fatal")
}
