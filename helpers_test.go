package gcs_test

import (
	"context"
	"iter"
	"slices"
	"testing"

	"github.com/fsouza/fake-gcs-server/fakestorage"

	gcs "github.com/reusserdesign/laravel-go-google-cloud-storage"
	"github.com/reusserdesign/laravel-go-google-cloud-storage/gcstest"
)

// newDisk opens a disk on a fresh fake server's bucket, changed by each
// configure function.
func newDisk(t *testing.T, configure ...func(cfg *gcs.DiskConfig)) (*gcs.Disk, *gcstest.Server) {
	t.Helper()
	server := newServer(t)
	cfg := server.Disk("bucket")
	for _, change := range configure {
		change(&cfg)
	}
	disk, err := gcs.NewDisk(cfg)
	if err != nil {
		t.Fatal(err)
	}

	return disk, server
}

func put(t *testing.T, disk *gcs.Disk, path, contents string) {
	t.Helper()
	if err := disk.Put(context.Background(), path, []byte(contents)); err != nil {
		t.Fatalf("put %s: %v", path, err)
	}
}

func collect(t *testing.T, paths iter.Seq2[string, error]) []string {
	t.Helper()
	var all []string
	for path, err := range paths {
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, path)
	}
	slices.Sort(all)

	return all
}

// objects returns the names of the objects in the server's bucket.
func objects(t *testing.T, server *gcstest.Server, bucket string) []string {
	t.Helper()
	found, _, err := server.ListObjectsWithOptions(bucket, fakestorage.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, object := range found {
		names = append(names, object.Name)
	}
	slices.Sort(names)

	return names
}

// aclOf returns the ACL the server keeps for an object, as entity:role.
func aclOf(t *testing.T, server *gcstest.Server, bucket, name string) []string {
	t.Helper()
	object, err := server.GetObject(bucket, name)
	if err != nil {
		t.Fatal(err)
	}
	var rules []string
	for _, rule := range object.ACL {
		rules = append(rules, string(rule.Entity)+":"+string(rule.Role))
	}
	slices.Sort(rules)

	return rules
}

func newServer(t *testing.T) *gcstest.Server {
	t.Helper()

	return gcstest.NewServer(t)
}
