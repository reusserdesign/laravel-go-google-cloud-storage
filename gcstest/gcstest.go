// Package gcstest runs gcs disks against an in-process fake of Google Cloud
// Storage, so tests never touch a real bucket or need credentials.
//
// Fake the default disk when building a test's application, as
// laraveltest.FakeDisk fakes the storage package's disks:
//
//	client := tests.New(t, gcstest.FakeDisk())
//
// Each call starts a server of its own, so tests that run at the same time
// never share files. Temporary URLs are signed with a key made for the test
// process, and the fake serves them, so a test can download or upload
// through one.
package gcstest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"sync"
	"testing"

	"github.com/fsouza/fake-gcs-server/fakestorage"
	"google.golang.org/api/option"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"

	gcs "github.com/reusserdesign/laravel-go-google-cloud-storage"
)

// ServiceAccount is the client_email of the key that fake disks sign
// temporary URLs with.
const ServiceAccount = "gcstest@laravel-go.iam.gserviceaccount.com"

// Server is an in-process fake of Google Cloud Storage's JSON and XML APIs.
type Server struct {
	*fakestorage.Server
}

// NewServer starts a fake with the named buckets, and stops it when the test
// ends.
func NewServer(t testing.TB, buckets ...string) *Server {
	t.Helper()
	server, err := fakestorage.NewServerWithOptions(fakestorage.Options{
		Scheme: "http",
		Host:   "127.0.0.1",
		// Signed URLs are on the API's host, so the fake serves them there.
		PublicHost: "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("gcstest: starting the fake GCS server: %v", err)
	}
	t.Cleanup(server.Stop)
	for _, bucket := range buckets {
		server.CreateBucket(bucket)
	}

	return &Server{Server: server}
}

// Disk returns settings for a disk on bucket, which the server creates if it
// doesn't have it yet.
func (s *Server) Disk(bucket string) gcs.DiskConfig {
	s.CreateBucket(bucket)

	return gcs.DiskConfig{
		Bucket:      bucket,
		ProjectID:   "laravel-go",
		APIEndpoint: s.URL(),
		KeyFile:     KeyFile(),
		// The fake's own client takes precedence over the key file, which
		// then only signs URLs.
		ClientOptions: []option.ClientOption{option.WithHTTPClient(s.HTTPClient())},
	}
}

// Fake returns a configure function for gcs.New that points the named disks
// (or the default disk, when none are named) at buckets on a fake server of
// their own. A faked disk keeps its path prefix, visibility, visibility
// handler, and metadata; a disk that wasn't configured is added.
func Fake(t testing.TB, disks ...string) func(cfg *gcs.Config) {
	t.Helper()
	server := NewServer(t)

	return func(cfg *gcs.Config) {
		names := disks
		if len(names) == 0 {
			names = []string{cfg.Default}
			if cfg.Default == "" {
				names = []string{"gcs"}
			}
		}
		if cfg.Disks == nil {
			cfg.Disks = map[string]gcs.DiskConfig{}
		}
		for _, name := range names {
			faked := server.Disk(name)
			existing := cfg.Disks[name]
			faked.PathPrefix = existing.PathPrefix
			faked.StorageAPIURI = existing.StorageAPIURI
			faked.Visibility = existing.Visibility
			faked.VisibilityHandler = existing.VisibilityHandler
			faked.Metadata = existing.Metadata
			cfg.Disks[name] = faked
		}
	}
}

// FakeDisk is a laraveltest option that points the named gcs disks (or the
// default gcs disk, when none are named) at buckets on a fake server of their
// own, as [Fake] does, in the application the test builds. The application
// must install the package with gcs.New.
func FakeDisk(names ...string) laraveltest.Option {
	return laraveltest.OptionFunc(func(t testing.TB, options *laravel.Options) {
		t.Helper()
		found := false
		for i, pkg := range options.Packages {
			if installed, ok := pkg.(*gcs.Package); ok {
				options.Packages[i] = installed.With(Fake(t, names...))
				found = true
			}
		}
		if !found {
			t.Fatal("gcstest: the application doesn't install gcs.New() in Options.Packages, so there's no gcs disk to fake")
		}
	})
}

// KeyFile returns a service account key made for the test process, as a
// disk's key_file.
func KeyFile() map[string]string {
	return map[string]string{
		"type":         "service_account",
		"project_id":   "laravel-go",
		"client_email": ServiceAccount,
		"private_key":  string(PrivateKey()),
		"token_uri":    "http://127.0.0.1:1/token",
	}
}

// privateKey makes the process's key once, on first use.
var privateKey = sync.OnceValue(makeKey)

// PrivateKey returns the PEM key of [ServiceAccount], such as to check a
// signature.
func PrivateKey() []byte {
	return privateKey()
}

func makeKey() []byte {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		panic(err)
	}

	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}
