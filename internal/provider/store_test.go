package provider

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestMetadataValidation(t *testing.T) {
	for _, host := range []string{"registry.terraform.io", "tf.registry.lan", "tf.registry.lan:8443"} {
		if !ValidHost(host) {
			t.Errorf("valid host rejected: %s", host)
		}
	}
	for _, host := range []string{"", "REGISTRY.io", "a..com", "a.com:0", "a.com:443/path", "-a.com"} {
		if ValidHost(host) {
			t.Errorf("invalid host accepted: %s", host)
		}
	}
	item := Provider{Host: "tf.registry.lan", Namespace: "team", Name: "random", Repository: "https://github.com/team/random"}
	if err := ValidateProvider(item); err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{"docs", ".", "website/provider docs", "a/b"} {
		item.DocumentationDir = directory
		if err := ValidateProvider(item); err != nil {
			t.Errorf("valid documentation directory %q rejected", directory)
		}
	}
	for _, directory := range []string{"/docs", "../docs", "a/../docs", "a\\b", "a\nb"} {
		item.DocumentationDir = directory
		if !errors.Is(ValidateProvider(item), ErrInvalid) {
			t.Errorf("invalid documentation directory %q accepted", directory)
		}
	}
	item.DocumentationDir = "docs"
	v := Version{Version: "1.2.3", Tag: "v1.2.3", Commit: "0123456789012345678901234567890123456789",
		Protocols: []string{"5.0", "6.0"},
		Platforms: []Package{{OS: "linux", Arch: "amd64", Filename: "terraform-provider-random_1.2.3_linux_amd64.zip",
			SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}}}
	if err := ValidateVersion(item.Name, v); err != nil {
		t.Fatal(err)
	}
	v.Platforms = append(v.Platforms, v.Platforms[0])
	if !errors.Is(ValidateVersion(item.Name, v), ErrInvalid) {
		t.Fatal("duplicate platform accepted")
	}
}

func TestArtifactsArePrivateAndContentAddressed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "artifacts")
	store, err := NewArtifacts(dir)
	if err != nil {
		t.Fatal(err)
	}
	data := testZIP(t, zipEntry{"terraform-provider-random_v1.2.3", 0755})
	digest, err := store.Save(context.Background(), bytes.NewReader(data), "random", "1.2.3", "linux")
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := store.Save(context.Background(), bytes.NewReader(data), "random", "1.2.3", "linux")
	if err != nil || repeated != digest {
		t.Fatalf("repeated upload: %s %v", repeated, err)
	}
	file, err := store.Open(digest)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	result, err := io.ReadAll(file)
	if err != nil || !bytes.Equal(result, data) {
		t.Fatal("stored content does not match")
	}
	info, err := os.Stat(filepath.Join(dir, digest))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("stored artifact is not private")
	}
	if _, err := store.Open("../invalid"); !errors.Is(err, ErrInvalid) {
		t.Fatal("invalid digest accepted")
	}
	if _, err := store.Save(context.Background(), bytes.NewReader([]byte("not a zip")), "random", "1.2.3", "linux"); !errors.Is(err, ErrInvalidArchive) {
		t.Fatal("invalid archive accepted")
	}
}
