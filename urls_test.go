package gcs_test

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	gcs "github.com/reusserdesign/laravel-go-google-cloud-storage"
	"github.com/reusserdesign/laravel-go-google-cloud-storage/gcstest"
)

func TestURL(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		configure func(cfg *gcs.DiskConfig)
		path      string
		want      string
	}{
		{"default", nil, "folder/my_file.txt", "https://storage.googleapis.com/bucket/folder/my_file.txt"},
		{"path prefix", func(cfg *gcs.DiskConfig) { cfg.PathPrefix = "path-prefix" }, "folder/my_file.txt", "https://storage.googleapis.com/bucket/path-prefix/folder/my_file.txt"},
		{"storage api uri", func(cfg *gcs.DiskConfig) { cfg.StorageAPIURI = "https://cdn.example.com/" }, "folder/my_file.txt", "https://cdn.example.com/folder/my_file.txt"},
		{"storage api uri and prefix", func(cfg *gcs.DiskConfig) {
			cfg.StorageAPIURI = "http://your-custom-domain.com/bucket-name"
			cfg.PathPrefix = "path-prefix"
		}, "a.txt", "http://your-custom-domain.com/bucket-name/path-prefix/a.txt"},
		{"escaped", nil, "my files/report #1?.pdf", "https://storage.googleapis.com/bucket/my%20files/report%20%231%3F.pdf"},
	}
	for _, c := range cases {
		var configure []func(cfg *gcs.DiskConfig)
		if c.configure != nil {
			configure = append(configure, c.configure)
		}
		disk, _ := newDisk(t, configure...)
		if got, err := disk.URL(ctx, c.path); got != c.want || err != nil {
			t.Errorf("%s: URL = %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}

func TestTemporaryURL(t *testing.T) {
	disk, _ := newDisk(t, func(cfg *gcs.DiskConfig) { cfg.PathPrefix = "private" })
	ctx := context.Background()
	put(t, disk, "invoices/1.pdf", "invoice")

	link, err := disk.TemporaryURL(ctx, "invoices/1.pdf", 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Path != "/bucket/private/invoices/1.pdf" {
		t.Errorf("path = %s", parsed.Path)
	}
	query := parsed.Query()
	if query.Get("X-Goog-Algorithm") != "GOOG4-RSA-SHA256" {
		t.Errorf("X-Goog-Algorithm = %q", query.Get("X-Goog-Algorithm"))
	}
	if !strings.HasPrefix(query.Get("X-Goog-Credential"), gcstest.ServiceAccount+"/") {
		t.Errorf("X-Goog-Credential = %q", query.Get("X-Goog-Credential"))
	}
	if expires := query.Get("X-Goog-Expires"); expires != "1800" && expires != "1799" {
		t.Errorf("X-Goog-Expires = %q", expires)
	}
	verifySignature(t, http.MethodGet, parsed)

	// The fake serves the signed URL.
	res, err := http.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || string(body) != "invoice" {
		t.Errorf("GET = %d %q", res.StatusCode, body)
	}
}

func TestTemporaryURLsOnABucketBoundHostname(t *testing.T) {
	disk, _ := newDisk(t, func(cfg *gcs.DiskConfig) { cfg.StorageAPIURI = "https://files.example.com" })

	link, err := disk.TemporaryURL(context.Background(), "a b.txt", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(link)
	if parsed.Scheme != "https" || parsed.Host != "files.example.com" || parsed.Path != "/a b.txt" {
		t.Errorf("URL = %s", link)
	}
	verifySignature(t, http.MethodGet, parsed)
}

func TestTemporaryURLLifetimes(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	for _, lifetime := range []time.Duration{0, -time.Minute, 7*24*time.Hour + time.Second} {
		if _, err := disk.TemporaryURL(ctx, "a.txt", lifetime); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("TemporaryURL for %s = %v, want fs.ErrInvalid", lifetime, err)
		}
	}
	if _, err := disk.TemporaryURL(ctx, "a.txt", 7*24*time.Hour); err != nil {
		t.Errorf("TemporaryURL for seven days = %v", err)
	}
	if _, err := disk.TemporaryURL(ctx, "/a.txt", time.Hour); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("TemporaryURL of an invalid path = %v", err)
	}
}

func TestTemporaryUploadURL(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()

	upload, err := disk.TemporaryUploadURL(ctx, "incoming/video.mp4", 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if upload.Method != http.MethodPut || len(upload.Header) != 0 {
		t.Errorf("upload = %s %v", upload.Method, upload.Header)
	}
	parsed, _ := url.Parse(upload.URL)
	verifySignature(t, http.MethodPut, parsed)

	send(t, upload.Method, upload.URL, upload.Header, "video bytes")
	if contents, err := disk.Get(ctx, "incoming/video.mp4"); string(contents) != "video bytes" || err != nil {
		t.Errorf("uploaded file = %q, %v", contents, err)
	}
}

func TestPublicUploadURLsSendTheirACL(t *testing.T) {
	disk, _ := newDisk(t, func(cfg *gcs.DiskConfig) { cfg.Visibility = gcs.Public })

	upload, err := disk.TemporaryUploadURL(context.Background(), "incoming/photo.jpg", 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if upload.Header.Get("X-Goog-Acl") != "public-read" {
		t.Errorf("headers = %v", upload.Header)
	}
	parsed, _ := url.Parse(upload.URL)
	if signed := parsed.Query().Get("X-Goog-SignedHeaders"); signed != "host;x-goog-acl" {
		t.Errorf("X-Goog-SignedHeaders = %q", signed)
	}
	verifySignature(t, http.MethodPut, parsed, "x-goog-acl:public-read")

	uniform, _ := newDisk(t, func(cfg *gcs.DiskConfig) {
		cfg.Visibility = gcs.Public
		cfg.VisibilityHandler = gcs.UniformBucketLevelAccess
	})
	upload, err = uniform.TemporaryUploadURL(context.Background(), "incoming/photo.jpg", 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(upload.Header) != 0 {
		t.Errorf("a disk with uniform access sends %v", upload.Header)
	}
}

func send(t *testing.T, method, link string, header http.Header, body string) {
	t.Helper()
	req, err := http.NewRequest(method, link, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header = header.Clone()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		answer, _ := io.ReadAll(res.Body)
		t.Fatalf("%s = %d %s", method, res.StatusCode, answer)
	}
}

// verifySignature checks a V4 signed URL's signature with the test key, by
// building the canonical request GCS would.
func verifySignature(t *testing.T, method string, signed *url.URL, headers ...string) {
	t.Helper()
	query := signed.Query()
	signature, err := hex.DecodeString(query.Get("X-Goog-Signature"))
	if err != nil {
		t.Fatalf("X-Goog-Signature: %v", err)
	}
	query.Del("X-Goog-Signature")

	keys := slices.Sorted(func(yield func(string) bool) {
		for key := range query {
			if !yield(key) {
				return
			}
		}
	})
	var canonicalQuery []string
	for _, key := range keys {
		canonicalQuery = append(canonicalQuery, escape(key)+"="+escape(query.Get(key)))
	}
	// The client signs the host without a port, as GCS has none.
	canonicalHeaders := append([]string{"host:" + signed.Hostname()}, headers...)
	slices.Sort(canonicalHeaders)

	canonical := strings.Join([]string{
		method,
		signed.EscapedPath(),
		strings.Join(canonicalQuery, "&"),
		strings.Join(canonicalHeaders, "\n") + "\n",
		query.Get("X-Goog-SignedHeaders"),
		"UNSIGNED-PAYLOAD",
	}, "\n")
	hashed := sha256.Sum256([]byte(canonical))
	credential := query.Get("X-Goog-Credential")
	scope := credential[strings.Index(credential, "/")+1:]
	toSign := fmt.Sprintf("GOOG4-RSA-SHA256\n%s\n%s\n%x", query.Get("X-Goog-Date"), scope, hashed)
	digest := sha256.Sum256([]byte(toSign))

	block, _ := pem.Decode(gcstest.PrivateKey())
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := rsa.VerifyPKCS1v15(&key.(*rsa.PrivateKey).PublicKey, crypto.SHA256, digest[:], signature); err != nil {
		t.Errorf("the signature of %s doesn't verify: %v\ncanonical request:\n%s", signed, err, canonical)
	}
}

func escape(value string) string {
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}
