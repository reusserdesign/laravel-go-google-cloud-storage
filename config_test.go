package gcs_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gcs "github.com/reusserdesign/laravel-go-google-cloud-storage"
	"github.com/reusserdesign/laravel-go-google-cloud-storage/gcstest"
)

func TestDiskConfigErrors(t *testing.T) {
	cases := []struct {
		name string
		cfg  gcs.DiskConfig
		want string
	}{
		{"no bucket", gcs.DiskConfig{}, "needs a bucket"},
		{"both key files", gcs.DiskConfig{Bucket: "b", KeyFilePath: "key.json", KeyFile: map[string]string{"type": "service_account"}}, "not both"},
		{"visibility handler", gcs.DiskConfig{Bucket: "b", VisibilityHandler: "portable"}, "visibility handler"},
		{"api endpoint", gcs.DiskConfig{Bucket: "b", APIEndpoint: "localhost:4443"}, "api_endpoint"},
		{"storage api uri", gcs.DiskConfig{Bucket: "b", StorageAPIURI: "cdn.example.com"}, "storage_api_uri"},
		{"path prefix", gcs.DiskConfig{Bucket: "b", PathPrefix: "a/../../b"}, "climb"},
	}
	for _, c := range cases {
		_, err := gcs.NewDisk(c.cfg)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: NewDisk = %v, want an error with %q", c.name, err, c.want)
		}
	}
}

func TestDiskConfigDefaults(t *testing.T) {
	disk, err := gcs.NewDisk(gcs.DiskConfig{
		Bucket:        "b",
		PathPrefix:    "/a/b/",
		StorageAPIURI: "https://cdn.example.com/",
		Visibility:    "world",
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := disk.Config(context.Background())
	if cfg.PathPrefix != "a/b" || cfg.StorageAPIURI != "https://cdn.example.com" {
		t.Errorf("prefix and URI = %q, %q", cfg.PathPrefix, cfg.StorageAPIURI)
	}
	// The PHP package treats anything but public as private.
	if cfg.Visibility != gcs.Private || cfg.VisibilityHandler != gcs.ACLVisibility {
		t.Errorf("visibility = %q, %q", cfg.Visibility, cfg.VisibilityHandler)
	}
}

func TestAPIEndpointGetsTheAPIPath(t *testing.T) {
	server := newServer(t)
	for _, endpoint := range []string{server.URL(), server.URL() + "/", server.URL() + "/storage/v1"} {
		cfg := server.Disk("bucket")
		cfg.APIEndpoint = endpoint
		disk, err := gcs.NewDisk(cfg)
		if err != nil {
			t.Fatal(err)
		}
		put(t, disk, "file.txt", endpoint)
		if contents, err := disk.Get(context.Background(), "file.txt"); string(contents) != endpoint || err != nil {
			t.Errorf("with %s: Get = %q, %v", endpoint, contents, err)
		}
	}
}

func TestKeyFilePath(t *testing.T) {
	server := newServer(t)
	contents, err := json.Marshal(gcstest.KeyFile())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "service-account.json")
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := server.Disk("bucket")
	cfg.KeyFile = nil
	cfg.KeyFilePath = path
	disk, err := gcs.NewDisk(cfg)
	if err != nil {
		t.Fatal(err)
	}

	put(t, disk, "file.txt", "x")
	link, err := disk.TemporaryURL(context.Background(), "file.txt", time.Minute)
	if err != nil || !strings.Contains(link, "X-Goog-Credential=gcstest%40") {
		t.Errorf("TemporaryURL = %q, %v", link, err)
	}
}

func TestCredentialErrors(t *testing.T) {
	ctx := context.Background()
	missing, err := gcs.NewDisk(gcs.DiskConfig{Bucket: "b", KeyFilePath: filepath.Join(t.TempDir(), "missing.json")})
	if err != nil {
		t.Fatal(err)
	}
	if err := missing.Put(ctx, "a.txt", nil); err == nil || !strings.Contains(err.Error(), "reading the key file") {
		t.Errorf("Put with a missing key file = %v", err)
	}
	if _, err := missing.Client(ctx); err == nil {
		t.Error("Client with a missing key file succeeded")
	}
	for path, err := range missing.Files(ctx, "") {
		if path != "" || err == nil {
			t.Errorf("Files with a missing key file = %q, %v", path, err)
		}
	}

	unknown, _ := gcs.NewDisk(gcs.DiskConfig{Bucket: "b", KeyFile: map[string]string{"type": "api_key"}})
	if _, err := unknown.Stat(ctx, "a.txt"); err == nil || !strings.Contains(err.Error(), "api_key") {
		t.Errorf("Stat with an unknown key type = %v", err)
	}
	if _, err := unknown.TemporaryURL(ctx, "a.txt", time.Minute); err == nil {
		t.Error("TemporaryURL with an unknown key type succeeded")
	}
}

func TestClientAndObject(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	put(t, disk, "file.txt", "x")

	client, err := disk.Client(ctx)
	if err != nil {
		t.Fatal(err)
	}
	attrs, err := client.Bucket("bucket").Object("file.txt").Attrs(ctx)
	if err != nil || attrs.Size != 1 {
		t.Errorf("Attrs = %v, %v", attrs, err)
	}
	object, err := disk.Object(ctx, "file.txt")
	if err != nil {
		t.Fatal(err)
	}
	if object.BucketName() != "bucket" || object.ObjectName() != "file.txt" {
		t.Errorf("Object = %s/%s", object.BucketName(), object.ObjectName())
	}
	if _, err := disk.Object(ctx, "../x"); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("Object of an invalid path = %v", err)
	}
}

func TestNewDisks(t *testing.T) {
	server := newServer(t)
	disks, err := gcs.NewDisks(gcs.Config{Disks: map[string]gcs.DiskConfig{
		"gcs":   server.Disk("main"),
		"media": server.Disk("media"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { disks.Close() })

	if got := strings.Join(disks.Names(), ","); got != "gcs,media" {
		t.Errorf("Names = %q", got)
	}
	put(t, disks.Default(), "a.txt", "main")
	media := disks.Default().Disk("media")
	if media.Name() != "media" {
		t.Errorf("Name = %q", media.Name())
	}
	put(t, media, "a.txt", "media")
	if contents, _ := disks.Disk("gcs").Get(context.Background(), "a.txt"); string(contents) != "main" {
		t.Errorf("the gcs disk has %q", contents)
	}

	defer func() {
		if recover() == nil {
			t.Error("Disk of a missing disk didn't panic")
		}
	}()
	disks.Disk("nope")
}

func TestNewDisksReportsEveryBadDisk(t *testing.T) {
	_, err := gcs.NewDisks(gcs.Config{Disks: map[string]gcs.DiskConfig{"one": {}, "two": {}}})
	if err == nil || !strings.Contains(err.Error(), "the one disk") || !strings.Contains(err.Error(), "the two disk") {
		t.Errorf("NewDisks = %v", err)
	}
}
