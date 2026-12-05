package gcs_test

import (
	"context"
	"strings"
	"testing"

	gcs "github.com/reusserdesign/laravel-go-google-cloud-storage"
)

func seed(t *testing.T, disk *gcs.Disk) {
	t.Helper()
	for _, path := range []string{
		"top.txt",
		"reports/2025/annual.pdf",
		"reports/2025/q4/summary.pdf",
		"reports/2026/january.csv",
		"reports/index.txt",
		"avatars/1.png",
	} {
		put(t, disk, path, "x")
	}
}

func TestListing(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	seed(t, disk)

	cases := []struct {
		name string
		got  []string
		want string
	}{
		{"Files of the root", collect(t, disk.Files(ctx, "")), "top.txt"},
		{"Files", collect(t, disk.Files(ctx, "reports")), "reports/index.txt"},
		{"AllFiles", collect(t, disk.AllFiles(ctx, "reports")), "reports/2025/annual.pdf,reports/2025/q4/summary.pdf,reports/2026/january.csv,reports/index.txt"},
		{"AllFiles of the root", collect(t, disk.AllFiles(ctx, "")), "avatars/1.png,reports/2025/annual.pdf,reports/2025/q4/summary.pdf,reports/2026/january.csv,reports/index.txt,top.txt"},
		{"Directories of the root", collect(t, disk.Directories(ctx, "")), "avatars,reports"},
		{"Directories", collect(t, disk.Directories(ctx, "reports")), "reports/2025,reports/2026"},
		{"AllDirectories", collect(t, disk.AllDirectories(ctx, "")), "avatars,reports,reports/2025,reports/2025/q4,reports/2026"},
		{"Files of a missing directory", collect(t, disk.Files(ctx, "nowhere")), ""},
		{"Files with a trailing slash", collect(t, disk.Files(ctx, "reports/")), "reports/index.txt"},
	}
	for _, c := range cases {
		if got := strings.Join(c.got, ","); got != c.want {
			t.Errorf("%s = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestListingStopsEarly(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	seed(t, disk)

	count := 0
	for range disk.AllFiles(ctx, "") {
		count++
		if count == 2 {
			break
		}
	}
	if count != 2 {
		t.Errorf("listed %d files", count)
	}
	count = 0
	for range disk.AllDirectories(ctx, "") {
		count++
		if count == 3 {
			break
		}
	}
	if count != 3 {
		t.Errorf("listed %d directories", count)
	}
}

func TestMakeDirectory(t *testing.T) {
	disk, server := newDisk(t)
	ctx := context.Background()

	if exists, err := disk.DirectoryExists(ctx, "uploads/2026"); exists || err != nil {
		t.Fatalf("DirectoryExists before = %v, %v", exists, err)
	}
	if err := disk.MakeDirectory(ctx, "uploads/2026"); err != nil {
		t.Fatal(err)
	}
	if got := objects(t, server, "bucket"); strings.Join(got, ",") != "uploads/2026/" {
		t.Errorf("objects = %v", got)
	}
	for _, path := range []string{"uploads", "uploads/2026"} {
		if exists, err := disk.DirectoryExists(ctx, path); !exists || err != nil {
			t.Errorf("DirectoryExists(%s) = %v, %v", path, exists, err)
		}
	}
	if got := strings.Join(collect(t, disk.AllDirectories(ctx, "")), ","); got != "uploads,uploads/2026" {
		t.Errorf("AllDirectories = %q", got)
	}
	// The directory's own object isn't a file.
	if got := collect(t, disk.AllFiles(ctx, "")); len(got) != 0 {
		t.Errorf("AllFiles = %v", got)
	}
	if got := collect(t, disk.Files(ctx, "uploads/2026")); len(got) != 0 {
		t.Errorf("Files = %v", got)
	}
}

func TestDirectoryExistsNeedsASlash(t *testing.T) {
	disk, _ := newDisk(t)
	ctx := context.Background()
	put(t, disk, "reportsheet.txt", "x")

	if exists, _ := disk.DirectoryExists(ctx, "reports"); exists {
		t.Error("a file whose name starts with reports made a reports directory")
	}
}

func TestDeleteDirectory(t *testing.T) {
	disk, server := newDisk(t)
	ctx := context.Background()
	seed(t, disk)
	put(t, disk, "reportsheet.txt", "x")
	if err := disk.MakeDirectory(ctx, "reports/empty"); err != nil {
		t.Fatal(err)
	}

	if err := disk.DeleteDirectory(ctx, "reports"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(objects(t, server, "bucket"), ","); got != "avatars/1.png,reportsheet.txt,top.txt" {
		t.Errorf("objects = %q", got)
	}
	if exists, _ := disk.DirectoryExists(ctx, "reports"); exists {
		t.Error("the directory is still there")
	}
	if err := disk.DeleteDirectory(ctx, "reports"); err != nil {
		t.Errorf("deleting a missing directory = %v", err)
	}
}

func TestPathPrefix(t *testing.T) {
	disk, server := newDisk(t, func(cfg *gcs.DiskConfig) { cfg.PathPrefix = "/tenants/acme/" })
	ctx := context.Background()
	seed(t, disk)
	if err := disk.MakeDirectory(ctx, "empty"); err != nil {
		t.Fatal(err)
	}

	stored := objects(t, server, "bucket")
	for _, name := range stored {
		if !strings.HasPrefix(name, "tenants/acme/") {
			t.Errorf("%s isn't below the prefix", name)
		}
	}
	if got := strings.Join(collect(t, disk.Directories(ctx, "")), ","); got != "avatars,empty,reports" {
		t.Errorf("Directories = %q", got)
	}
	if got := strings.Join(collect(t, disk.Files(ctx, "")), ","); got != "top.txt" {
		t.Errorf("Files = %q", got)
	}
	if got := strings.Join(collect(t, disk.AllDirectories(ctx, "reports")), ","); got != "reports/2025,reports/2025/q4,reports/2026" {
		t.Errorf("AllDirectories = %q", got)
	}
	if contents, err := disk.Get(ctx, "reports/index.txt"); string(contents) != "x" || err != nil {
		t.Errorf("Get = %q, %v", contents, err)
	}
	if exists, _ := disk.DirectoryExists(ctx, "reports"); !exists {
		t.Error("DirectoryExists = false")
	}
	if err := disk.DeleteDirectory(ctx, "reports"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(collect(t, disk.AllFiles(ctx, "")), ","); got != "avatars/1.png,top.txt" {
		t.Errorf("AllFiles after deleting = %q", got)
	}
}

func TestPrefixesDontLeakIntoOtherFolders(t *testing.T) {
	server := newServer(t)
	other, err := gcs.NewDisk(server.Disk("bucket"))
	if err != nil {
		t.Fatal(err)
	}
	put(t, other, "tenants/acme-old/secret.txt", "x")
	cfg := server.Disk("bucket")
	cfg.PathPrefix = "tenants/acme"
	disk, err := gcs.NewDisk(cfg)
	if err != nil {
		t.Fatal(err)
	}

	if got := collect(t, disk.AllFiles(context.Background(), "")); len(got) != 0 {
		t.Errorf("AllFiles = %v", got)
	}
}
