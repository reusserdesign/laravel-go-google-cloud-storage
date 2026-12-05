package gcs_test

import (
	"context"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	gcs "github.com/reusserdesign/laravel-go-google-cloud-storage"
	"github.com/reusserdesign/laravel-go-google-cloud-storage/gcstest"
)

func newApp(t *testing.T, env map[string]string, pkg *gcs.Package) *laraveltest.Client {
	t.Helper()

	return laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{pkg},
		Routes: laravel.Routes{
			Bare: func(route *routing.Router, _ *config.Config) {
				route.Get("/avatars/{name}", func(r *web.Request) *web.Response {
					if err := gcs.From(r).Put(r, "avatars/"+r.PathValue("name"), []byte("avatar")); err != nil {
						return web.Fail(err)
					}
					link, err := gcs.Use("gcs").URL(r, "avatars/"+r.PathValue("name"))
					if err != nil {
						return web.Fail(err)
					}

					return web.Text(link)
				})
			},
		},
	}, laraveltest.Env(env))
}

func TestTheEnvironmentConfiguresTheGCSDisk(t *testing.T) {
	var disk gcs.DiskConfig
	var defaultName string
	newApp(t, map[string]string{
		"GOOGLE_CLOUD_PROJECT_ID":           "acme-project",
		"GOOGLE_CLOUD_KEY_FILE":             "/secrets/service-account.json",
		"GOOGLE_CLOUD_STORAGE_BUCKET":       "acme-uploads",
		"GOOGLE_CLOUD_STORAGE_PATH_PREFIX":  "production",
		"GOOGLE_CLOUD_STORAGE_API_URI":      "https://files.acme.com",
		"GOOGLE_CLOUD_STORAGE_API_ENDPOINT": "https://storage.acme.com",
	}, gcs.New(func(cfg *gcs.Config) { disk, defaultName = cfg.Disks["gcs"], cfg.Default }, gcstest.Fake(t)))

	want := gcs.DiskConfig{
		KeyFilePath:   "/secrets/service-account.json",
		ProjectID:     "acme-project",
		Bucket:        "acme-uploads",
		PathPrefix:    "production",
		StorageAPIURI: "https://files.acme.com",
		APIEndpoint:   "https://storage.acme.com",
	}
	if disk.KeyFilePath != want.KeyFilePath || disk.ProjectID != want.ProjectID || disk.Bucket != want.Bucket ||
		disk.PathPrefix != want.PathPrefix || disk.StorageAPIURI != want.StorageAPIURI || disk.APIEndpoint != want.APIEndpoint {
		t.Errorf("gcs disk = %+v, want %+v", disk, want)
	}
	if defaultName != "gcs" {
		t.Errorf("Default = %q", defaultName)
	}
}

func TestWithoutABucketThereIsNoDisk(t *testing.T) {
	var read gcs.Config
	client := newApp(t, nil, gcs.New(func(cfg *gcs.Config) { read = *cfg }))
	if len(read.Disks) != 0 {
		t.Errorf("Disks = %v", read.Disks)
	}

	defer func() {
		if message := recover(); message == nil || !strings.Contains(message.(string), "GOOGLE_CLOUD_STORAGE_BUCKET") {
			t.Errorf("From panicked with %v", message)
		}
	}()
	gcs.From(client.Context())
}

func TestDisksInAnApplication(t *testing.T) {
	client := newApp(t, map[string]string{
		"GOOGLE_CLOUD_STORAGE_BUCKET":      "acme-uploads",
		"GOOGLE_CLOUD_STORAGE_PATH_PREFIX": "production",
	}, gcs.New(gcstest.Fake(t)))

	res := client.Get("/avatars/1.png").AssertOK()
	if res.Body != "https://storage.googleapis.com/gcs/production/avatars/1.png" {
		t.Errorf("URL = %q", res.Body)
	}

	ctx := client.Context()
	contents, err := gcs.Use("gcs").Get(ctx, "avatars/1.png")
	if err != nil || string(contents) != "avatar" {
		t.Errorf("Get = %q, %v", contents, err)
	}
	if gcs.From(ctx).Config(ctx).PathPrefix != "production" {
		t.Error("the fake dropped the path prefix")
	}
	if name := gcs.From(ctx).Name(); name != "gcs" {
		t.Errorf("Name = %q", name)
	}
	if lazy := gcs.Use("gcs").Disk("gcs"); lazy.Name() != "gcs" {
		t.Errorf("Disk of a lazy disk = %q", lazy.Name())
	}
}

func TestPackageDisksAndTheDefault(t *testing.T) {
	client := newApp(t, nil, gcs.New(func(cfg *gcs.Config) {
		cfg.Default = "media"
		cfg.Disks["media"] = gcs.DiskConfig{Bucket: "acme-media", Visibility: gcs.Public}
		cfg.Disks["documents"] = gcs.DiskConfig{Bucket: "acme-documents"}
	}, gcstest.Fake(t, "media", "documents")))
	ctx := client.Context()

	if err := gcs.From(ctx).Put(ctx, "banner.png", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if v, _ := gcs.Use("media").Visibility(ctx, "banner.png"); v != gcs.Public {
		t.Errorf("the faked disk lost its visibility: %s", v)
	}
	if exists, _ := gcs.Use("documents").Exists(ctx, "banner.png"); exists {
		t.Error("the disks share a bucket")
	}
	if err := gcs.From(ctx).CopyToDisk(ctx, "banner.png", gcs.Use("documents"), ""); err != nil {
		t.Fatal(err)
	}
	if exists, _ := gcs.Use("documents").Exists(ctx, "banner.png"); !exists {
		t.Error("CopyToDisk to a lazy disk didn't copy")
	}
}

func TestBadDisksStopTheApplication(t *testing.T) {
	_, err := laravel.New(laravel.Options{
		Env:      config.NewEnv(map[string]string{}),
		Packages: []laravel.Package{gcs.New(func(cfg *gcs.Config) { cfg.Disks["broken"] = gcs.DiskConfig{} })},
	})
	if err == nil || !strings.Contains(err.Error(), "the broken disk") {
		t.Errorf("New = %v", err)
	}
}

func TestLazyDisksNeedTheApplication(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a lazy disk without an application didn't panic")
		}
	}()
	gcs.Use("gcs").Exists(context.Background(), "a.txt")
}
