package gcs

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"google.golang.org/api/option"

	"go.laravel.com/config"
)

// Visibility is who may read a file: [Public] or [Private], as Laravel's
// filesystem visibilities, or [NoPredefinedVisibility] on a bucket with
// uniform bucket-level access.
type Visibility string

const (
	// Public files are readable by anyone (the allUsers READER ACL).
	Public Visibility = "public"
	// Private files are readable by the project only.
	Private Visibility = "private"
	// NoPredefinedVisibility is what a bucket with uniform bucket-level
	// access reports for every file, since its IAM policy, not the file,
	// says who may read it.
	NoPredefinedVisibility Visibility = "noPredefinedVisibility"
)

// VisibilityHandler is how a disk applies visibility to files, as the
// visibility_handler option of the PHP package.
type VisibilityHandler string

const (
	// ACLVisibility applies visibility with object ACLs: publicRead or
	// projectPrivate when writing, and the allUsers entity afterwards. It's
	// the default, as Flysystem's PortableVisibilityHandler.
	ACLVisibility VisibilityHandler = "acl"
	// UniformBucketLevelAccess sends no ACLs, for buckets with uniform
	// bucket-level access, which refuse them with "Cannot insert legacy ACL
	// for an object when uniform bucket-level access is enabled". It's
	// Flysystem's UniformBucketLevelAccessVisibility.
	UniformBucketLevelAccess VisibilityHandler = "uniform"
)

// flysystemUniform is the PHP class name the PHP package's README sets
// visibility_handler to, accepted as [UniformBucketLevelAccess].
const flysystemUniform = `League\Flysystem\GoogleCloudStorage\UniformBucketLevelAccessVisibility`

// Config is the package's settings. Register reads them from the environment,
// then hands them to each function given to [New]:
//
//	gcs.New(func(cfg *gcs.Config) {
//		cfg.Disks["media"] = gcs.DiskConfig{Bucket: "acme-media", Visibility: gcs.Public}
//	})
type Config struct {
	// Default is the disk [From] returns: gcs unless changed.
	Default string
	// Disks are the configured disks by name. Setting
	// GOOGLE_CLOUD_STORAGE_BUCKET adds the gcs disk from the GOOGLE_CLOUD_*
	// variables.
	Disks map[string]DiskConfig
}

// DiskConfig is one disk: a bucket, and optionally a folder inside it. Its
// fields are the PHP package's disk options.
type DiskConfig struct {
	// KeyFilePath is a JSON credentials file, such as a service account key
	// (key_file_path, GOOGLE_CLOUD_KEY_FILE). With neither it nor KeyFile,
	// the client finds Application Default Credentials:
	// GOOGLE_APPLICATION_CREDENTIALS, gcloud's well-known file, or the
	// metadata server on Google Cloud.
	KeyFilePath string
	// KeyFile is the contents of a credentials file, in place of KeyFilePath
	// (key_file), such as type, private_key and client_email.
	KeyFile map[string]string
	// ProjectID is the Google Cloud project (project_id,
	// GOOGLE_CLOUD_PROJECT_ID). It's kept for parity with the PHP package:
	// object operations don't need it, since bucket names are global and a
	// key file names its own project.
	ProjectID string
	// Bucket is the bucket's name (bucket, GOOGLE_CLOUD_STORAGE_BUCKET).
	Bucket string
	// PathPrefix is a folder inside the bucket that the disk's paths are
	// relative to (path_prefix, GOOGLE_CLOUD_STORAGE_PATH_PREFIX).
	PathPrefix string
	// StorageAPIURI is the start of public URLs, such as a CNAME pointing at
	// storage.googleapis.com, and the bucket-bound hostname of temporary
	// URLs (storage_api_uri, GOOGLE_CLOUD_STORAGE_API_URI). Without it, URLs
	// are https://storage.googleapis.com/{bucket}/{path}.
	StorageAPIURI string
	// APIEndpoint is another JSON API endpoint for the client, such as an
	// emulator's (api_endpoint, GOOGLE_CLOUD_STORAGE_API_ENDPOINT). An
	// endpoint without a path gets the API's /storage/v1/.
	APIEndpoint string
	// Visibility is given to written files: Private unless set (visibility).
	Visibility Visibility
	// VisibilityHandler is how visibility is applied: ACLVisibility unless
	// set (visibility_handler).
	VisibilityHandler VisibilityHandler
	// Metadata is given to every written file, such as a Cache-Control
	// (metadata).
	Metadata ObjectMetadata
	// ClientOptions are added after those the disk builds its client with,
	// such as option.WithUserAgent. Give credentials either here or in
	// KeyFile or KeyFilePath, not both. option.WithHTTPClient takes
	// precedence over credentials, which then only sign URLs.
	ClientOptions []option.ClientOption
}

// ObjectMetadata is metadata written with files, as the metadata disk option
// of the PHP package (['cacheControl' => 'public,max-age=86400']).
type ObjectMetadata struct {
	// CacheControl is the Cache-Control GCS serves the file with.
	CacheControl string
	// ContentDisposition is the Content-Disposition it's served with.
	ContentDisposition string
	// ContentEncoding is its Content-Encoding, such as gzip.
	ContentEncoding string
	// ContentLanguage is its Content-Language.
	ContentLanguage string
	// ContentType is the Content-Type of every file, in place of one from
	// the file's extension.
	ContentType string
	// Custom are custom metadata, served as x-goog-meta-* headers.
	Custom map[string]string
}

func configFromEnv(env *config.Env) Config {
	cfg := Config{Default: "gcs", Disks: map[string]DiskConfig{}}
	if bucket := env.String("GOOGLE_CLOUD_STORAGE_BUCKET", ""); bucket != "" {
		cfg.Disks["gcs"] = DiskConfig{
			KeyFilePath:   env.String("GOOGLE_CLOUD_KEY_FILE", ""),
			ProjectID:     env.String("GOOGLE_CLOUD_PROJECT_ID", ""),
			Bucket:        bucket,
			PathPrefix:    env.String("GOOGLE_CLOUD_STORAGE_PATH_PREFIX", ""),
			StorageAPIURI: env.String("GOOGLE_CLOUD_STORAGE_API_URI", ""),
			APIEndpoint:   env.String("GOOGLE_CLOUD_STORAGE_API_ENDPOINT", ""),
		}
	}

	return cfg
}

// normalize returns cfg with defaults filled in, or an error for a setting
// that can't work.
func (cfg DiskConfig) normalize() (DiskConfig, error) {
	if cfg.Bucket == "" {
		return cfg, fmt.Errorf("a gcs disk needs a bucket")
	}
	if cfg.KeyFilePath != "" && len(cfg.KeyFile) > 0 {
		return cfg, fmt.Errorf("give a gcs disk key_file or key_file_path, not both")
	}
	cfg.PathPrefix = strings.Trim(cfg.PathPrefix, "/")
	if cfg.PathPrefix != "" {
		prefix, err := clean("prefix", cfg.PathPrefix, false)
		if err != nil {
			return cfg, err
		}
		cfg.PathPrefix = prefix
	}
	cfg.StorageAPIURI = strings.TrimRight(cfg.StorageAPIURI, "/")

	switch cfg.Visibility {
	case "":
		cfg.Visibility = Private
	case Public, Private:
	default:
		// The PHP package treats anything else as private too.
		cfg.Visibility = Private
	}

	switch strings.TrimPrefix(string(cfg.VisibilityHandler), `\`) {
	case "", string(ACLVisibility):
		cfg.VisibilityHandler = ACLVisibility
	case string(UniformBucketLevelAccess), flysystemUniform:
		cfg.VisibilityHandler = UniformBucketLevelAccess
	default:
		return cfg, fmt.Errorf("a gcs disk's visibility handler is %q: use %q or %q", cfg.VisibilityHandler, ACLVisibility, UniformBucketLevelAccess)
	}

	return cfg, nil
}

func (c Config) names() []string {
	return slices.Sorted(maps.Keys(c.Disks))
}

func (c Config) defaultName() string {
	return cmp.Or(c.Default, "gcs")
}
