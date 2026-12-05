package gcs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	gcs "cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// bucket is an opened disk: its settings, and the client it builds on first
// use.
type bucket struct {
	cfg      DiskConfig
	endpoint string
	insecure bool

	once   sync.Once
	client *gcs.Client
	signer signer
	err    error
}

// signer is the service account a key file names, which signs URLs. Without
// one, the client finds the account and signs through the IAM Credentials API.
type signer struct {
	accessID   string
	privateKey []byte
}

func newBucket(cfg DiskConfig) (*bucket, error) {
	cfg, err := cfg.normalize()
	if err != nil {
		return nil, err
	}
	opened := &bucket{cfg: cfg}
	if cfg.APIEndpoint != "" {
		endpoint, err := url.Parse(cfg.APIEndpoint)
		if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
			return nil, fmt.Errorf("the api_endpoint %q isn't an http or https URL", cfg.APIEndpoint)
		}
		if endpoint.Path == "" || endpoint.Path == "/" {
			endpoint.Path = "/storage/v1/"
		}
		if !strings.HasSuffix(endpoint.Path, "/") {
			endpoint.Path += "/"
		}
		opened.endpoint = endpoint.String()
		opened.insecure = endpoint.Scheme == "http"
	}
	if cfg.StorageAPIURI != "" {
		uri, err := url.Parse(cfg.StorageAPIURI)
		if err != nil || uri.Host == "" || (uri.Scheme != "http" && uri.Scheme != "https") {
			return nil, fmt.Errorf("the storage_api_uri %q isn't an http or https URL", cfg.StorageAPIURI)
		}
	}

	return opened, nil
}

// open returns the bucket's client, building it on first use.
func (b *bucket) open() (*gcs.Client, error) {
	b.once.Do(func() {
		b.client, b.signer, b.err = b.newClient()
	})

	return b.client, b.err
}

func (b *bucket) newClient() (*gcs.Client, signer, error) {
	var opts []option.ClientOption
	if b.endpoint != "" {
		opts = append(opts, option.WithEndpoint(b.endpoint))
	}

	credentials, err := b.credentials()
	if err != nil {
		return nil, signer{}, err
	}
	var sign signer
	if credentials != nil {
		var key struct {
			Type        string `json:"type"`
			ClientEmail string `json:"client_email"`
			PrivateKey  string `json:"private_key"`
		}
		if err := json.Unmarshal(credentials, &key); err != nil {
			return nil, signer{}, fmt.Errorf("gcs: the key file isn't JSON: %w", err)
		}
		kind, ok := map[string]option.CredentialsType{
			"service_account":              option.ServiceAccount,
			"authorized_user":              option.AuthorizedUser,
			"impersonated_service_account": option.ImpersonatedServiceAccount,
			"external_account":             option.ExternalAccount,
		}[key.Type]
		if !ok {
			return nil, signer{}, fmt.Errorf("gcs: the key file's type is %q, which isn't a kind of Google credentials", key.Type)
		}
		opts = append(opts, option.WithAuthCredentialsJSON(kind, credentials))
		if key.ClientEmail != "" && key.PrivateKey != "" {
			sign = signer{accessID: key.ClientEmail, privateKey: []byte(key.PrivateKey)}
		}
	}
	opts = append(opts, b.cfg.ClientOptions...)

	client, err := gcs.NewClient(context.Background(), opts...)
	if err != nil {
		return nil, signer{}, fmt.Errorf("gcs: building the client for bucket %s: %w", b.cfg.Bucket, err)
	}

	return client, sign, nil
}

// credentials returns the disk's key file, or nil for Application Default
// Credentials.
func (b *bucket) credentials() ([]byte, error) {
	switch {
	case len(b.cfg.KeyFile) > 0:
		return json.Marshal(b.cfg.KeyFile)
	case b.cfg.KeyFilePath != "":
		contents, err := os.ReadFile(b.cfg.KeyFilePath)
		if err != nil {
			return nil, fmt.Errorf("gcs: reading the key file: %w", err)
		}

		return contents, nil
	}

	return nil, nil
}

// handle returns the bucket's handle on its client.
func (b *bucket) handle() (*gcs.BucketHandle, error) {
	client, err := b.open()
	if err != nil {
		return nil, err
	}

	return client.Bucket(b.cfg.Bucket), nil
}

// key returns the object name for path, below the disk's path prefix.
func (b *bucket) key(path string) string {
	if b.cfg.PathPrefix == "" {
		return path
	}
	if path == "" {
		return b.cfg.PathPrefix
	}

	return b.cfg.PathPrefix + "/" + path
}

// relative returns the disk path of an object name.
func (b *bucket) relative(name string) string {
	if b.cfg.PathPrefix == "" {
		return name
	}

	return strings.TrimPrefix(name, b.cfg.PathPrefix+"/")
}

// predefinedACL returns the ACL that a file of visibility is written with,
// or "" on a bucket with uniform bucket-level access.
func (b *bucket) predefinedACL(visibility Visibility) string {
	if b.cfg.VisibilityHandler == UniformBucketLevelAccess {
		return ""
	}
	if visibility == Public {
		return "publicRead"
	}

	return "projectPrivate"
}

// sameAccount reports whether b and other reach GCS the same way, so that
// other's client may copy b's objects server-side.
func (b *bucket) sameAccount(other *bucket) bool {
	return b.endpoint == other.endpoint && b.cfg.KeyFilePath == other.cfg.KeyFilePath &&
		maps.Equal(b.cfg.KeyFile, other.cfg.KeyFile) && sameOptions(b.cfg.ClientOptions, other.cfg.ClientOptions)
}

// sameOptions reports whether a and b are the same client options: both
// none, or the same slice, as when one Config sets both disks' options.
func sameOptions(a, b []option.ClientOption) bool {
	if len(a) != len(b) {
		return false
	}

	return len(a) == 0 || &a[0] == &b[0]
}

// close closes the client if the bucket built one.
func (b *bucket) close() error {
	var client *gcs.Client
	b.once.Do(func() { b.err = errors.New("gcs: the disk is closed") })
	client = b.client
	if client == nil {
		return nil
	}

	return client.Close()
}

// missing returns an error matching fs.ErrNotExist for a missing object, and
// err otherwise.
func missing(op, path string, err error) error {
	if errors.Is(err, gcs.ErrObjectNotExist) {
		return &fs.PathError{Op: op, Path: path, Err: fs.ErrNotExist}
	}

	return err
}

// notFound returns the error for a 404 from an object's ACL, which GCS gives
// both for a missing object and a missing ACL entry: an error matching
// fs.ErrNotExist when the object is missing, nil when only the entry is, and
// err for anything else.
func (b *bucket) notFound(ctx context.Context, object *gcs.ObjectHandle, path string, err error) error {
	if answered, ok := errors.AsType[*googleapi.Error](err); !ok || answered.Code != http.StatusNotFound {
		return err
	}
	if _, err := object.Attrs(ctx); err != nil {
		return missing("visibility", path, err)
	}

	return nil
}
