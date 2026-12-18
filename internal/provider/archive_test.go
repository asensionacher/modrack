package provider

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"testing"
)

type zipEntry struct {
	name string
	mode fs.FileMode
}

func TestOfficialArchiveCompatibility(t *testing.T) {
	filename := os.Getenv("TFPLATFORM_TEST_PROVIDER_ZIP")
	if filename == "" {
		t.Skip("TFPLATFORM_TEST_PROVIDER_ZIP is not set")
	}
	file, err := os.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ArchiveChecksum(file, info.Size(), "random", "3.6.3", "linux"); err != nil {
		t.Fatalf("official provider package rejected: %v", err)
	}
}

func TestArchiveRejectsTooManyEntries(t *testing.T) {
	entries := make([]zipEntry, maxArchiveEntries+1)
	for i := range entries {
		entries[i] = zipEntry{fmt.Sprintf("file%d", i), 0644}
	}
	data := testZIP(t, entries...)
	if _, err := ArchiveChecksum(bytes.NewReader(data), int64(len(data)), "random", "1.2.3", "linux"); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("expected invalid archive, got %v", err)
	}
}

func testZIP(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		header.SetMode(entry.mode)
		file, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte("test content")); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestArchiveChecksum(t *testing.T) {
	valid := testZIP(t, zipEntry{"terraform-provider-random_v1.2.3", 0755}, zipEntry{"LICENSE.txt", 0644})
	checksum, err := ArchiveChecksum(bytes.NewReader(valid), int64(len(valid)), "random", "1.2.3", "linux")
	expected := sha256.Sum256(valid)
	if err != nil || checksum != hex.EncodeToString(expected[:]) {
		t.Fatalf("unexpected checksum %q: %v", checksum, err)
	}
	windows := testZIP(t, zipEntry{"terraform-provider-random_v1.2.3_x5.exe", 0644})
	if _, err := ArchiveChecksum(bytes.NewReader(windows), int64(len(windows)), "random", "1.2.3", "windows"); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveRejectsUnsafeContent(t *testing.T) {
	binary := zipEntry{"terraform-provider-random_v1.2.3", 0755}
	tests := map[string][]zipEntry{
		"traversal":     {binary, {"../outside", 0644}},
		"absolute path": {binary, {"/outside", 0644}},
		"windows path":  {binary, {`C:\outside`, 0644}},
		"symlink":       {binary, {"link", fs.ModeSymlink | 0777}},
		"duplicates":    {binary, {"LICENSE", 0644}, {"license", 0644}},
		"no binary":     {{"LICENSE", 0644}},
		"nested binary": {{"bin/terraform-provider-random_v1.2.3", 0755}},
		"two binaries":  {binary, {"terraform-provider-random_v1.2.3_x5", 0755}},
	}
	for name, entries := range tests {
		t.Run(name, func(t *testing.T) {
			data := testZIP(t, entries...)
			_, err := ArchiveChecksum(bytes.NewReader(data), int64(len(data)), "random", "1.2.3", "linux")
			if !errors.Is(err, ErrInvalidArchive) {
				t.Fatalf("expected invalid archive, got %v", err)
			}
		})
	}
}
