// Package gcs is a Google Cloud Storage disk for Laravel for Go, after
// spatie/laravel-google-cloud-storage: streaming reads and writes, metadata,
// copies and moves, directories, visibility through object ACLs or uniform
// bucket-level access, public URLs, and V4 signed temporary download and
// upload URLs.
//
// Install it in bootstrap/app.go, set GOOGLE_CLOUD_STORAGE_BUCKET, and use the
// gcs disk the way you would a disk from the storage package:
//
//	Packages: []laravel.Package{gcs.New()},
//
//	err := gcs.From(r).Put(r, "avatars/1.png", contents)
//	link, err := gcs.Use("gcs").TemporaryURL(r, "invoices/1.pdf", 30*time.Minute)
//
// The storage package's disks are a closed set, so a gcs disk is a [*Disk] of
// this package with the same methods, rather than a *storage.Disk.
package gcs

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	laravel "go.laravel.com"
)

// Package is the package. Install it with [New].
type Package struct {
	configure []func(cfg *Config)
}

// New returns the package. Each configure function changes the settings read
// from the environment, such as to add disks or set a disk's visibility.
func New(configure ...func(cfg *Config)) *Package {
	return &Package{configure: configure}
}

// With returns a copy of p that runs configure after p's own configure
// functions, such as for a test to change an application's disks.
func (p *Package) With(configure ...func(cfg *Config)) *Package {
	return &Package{configure: append(slices.Clone(p.configure), configure...)}
}

// Register installs the package's disks. It returns an error for a disk that
// can't work, such as one without a bucket. Clients are built on each disk's
// first use, so an application starts without Google credentials until it
// touches a bucket.
func (p *Package) Register(app *laravel.Registrar) error {
	cfg := configFromEnv(app.Env())
	for _, change := range p.configure {
		change(&cfg)
	}

	disks, err := newDisks(cfg)
	if err != nil {
		return err
	}
	app.Services(disks)

	return nil
}

// Disks are an application's gcs disks, which [From] and [Use] find in a
// context.
type Disks struct {
	defaultName string
	named       map[string]*bucket
}

// NewDisks opens the disks in cfg without an application, such as for a
// command-line tool. Each disk's client is built on its first use.
func NewDisks(cfg Config) (*Disks, error) {
	return newDisks(cfg)
}

func newDisks(cfg Config) (*Disks, error) {
	disks := &Disks{defaultName: cfg.defaultName(), named: map[string]*bucket{}}
	var problems []error
	for _, name := range cfg.names() {
		opened, err := newBucket(cfg.Disks[name])
		if err != nil {
			problems = append(problems, fmt.Errorf("gcs: the %s disk: %w", name, err))
			continue
		}
		disks.named[name] = opened
	}
	if err := errors.Join(problems...); err != nil {
		return nil, err
	}

	return disks, nil
}

// Default returns the default disk, gcs unless [Config.Default] names another.
// It panics if there's no such disk.
func (s *Disks) Default() *Disk {
	return s.Disk(s.defaultName)
}

// Disk returns the disk named name. It panics if there's no such disk.
func (s *Disks) Disk(name string) *Disk {
	opened, ok := s.named[name]
	if !ok {
		hint := ""
		if name == "gcs" {
			hint = ": set GOOGLE_CLOUD_STORAGE_BUCKET to add it"
		}
		panic(fmt.Sprintf("gcs: there's no gcs disk named %s%s", name, hint))
	}

	return &Disk{name: name, bucket: opened, disks: s}
}

// Names returns the names of the configured disks, sorted.
func (s *Disks) Names() []string {
	return slices.Sorted(maps.Keys(s.named))
}

// Close closes the clients that the disks have built.
func (s *Disks) Close() error {
	var errs []error
	for _, opened := range s.named {
		errs = append(errs, opened.close())
	}

	return errors.Join(errs...)
}

// From returns the default gcs disk of the application in ctx. It panics if
// ctx carries no application with the package installed, or if there's no
// default disk.
func From(ctx context.Context) *Disk {
	return lookup(ctx).Default()
}

// lookup returns the disks of the application in ctx.
func lookup(ctx context.Context) *Disks {
	return laravel.ServicesOf[*Disks](ctx)
}

// Use returns a lazy reference to the disk named name, which finds the disk in
// the context passed to each method, so callers pass ctx only once:
//
//	err := gcs.Use("media").Put(r, "banners/hero.png", contents)
//
// A method panics if its context carries no application with the package
// installed, or if there's no disk named name.
func Use(name string) *Disk {
	return &Disk{name: name}
}
