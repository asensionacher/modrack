package provider

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"

	"github.com/asensionacher/tfplatform/internal/catalog"
)

const (
	MaxArchiveSize      = 512 << 20
	maxUncompressedSize = 1 << 30
	maxArchiveEntries   = 256
)

var (
	ErrInvalidArchive = errors.New("invalid provider archive")
	packageName       = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9_-]*[a-z0-9])?$`)
	versionSuffix     = regexp.MustCompile(`^_x[0-9]+$`)
)

// ArchiveChecksum validates a release ZIP without extracting or executing it.
func ArchiveChecksum(input io.ReaderAt, size int64, name, version, osName string) (string, error) {
	if size <= 0 || size > MaxArchiveSize || !packageName.MatchString(name) ||
		len(name) > 64 || !catalog.ValidVersion(version) || !packageName.MatchString(osName) {
		return "", ErrInvalidArchive
	}
	if !boundedDirectory(input, size) {
		return "", ErrInvalidArchive
	}
	zr, err := zip.NewReader(input, size)
	if err != nil || len(zr.File) == 0 || len(zr.File) > maxArchiveEntries {
		return "", ErrInvalidArchive
	}

	expected := "terraform-provider-" + name + "_v" + version
	if osName == "windows" {
		expected += ".exe"
	}
	var total uint64
	found := 0
	seen := make(map[string]bool, len(zr.File))
	for _, file := range zr.File {
		filename := file.Name
		clean := strings.TrimSuffix(filename, "/")
		if clean == "" || len(filename) > 240 || strings.ContainsAny(filename, ":\\\x00") ||
			strings.HasPrefix(filename, "/") || path.Clean(clean) != clean ||
			clean == ".." || strings.HasPrefix(clean, "../") || seen[strings.ToLower(clean)] {
			return "", ErrInvalidArchive
		}
		seen[strings.ToLower(clean)] = true
		if file.FileInfo().IsDir() {
			continue
		}
		if !file.Mode().IsRegular() || file.UncompressedSize64 > maxUncompressedSize ||
			total > maxUncompressedSize-file.UncompressedSize64 {
			return "", ErrInvalidArchive
		}
		total += file.UncompressedSize64
		if !strings.Contains(filename, "/") {
			if filename == expected {
				found++
			} else if osName != "windows" && strings.HasPrefix(filename, expected) &&
				versionSuffix.MatchString(strings.TrimPrefix(filename, expected)) {
				found++
			} else if osName == "windows" && strings.HasSuffix(filename, ".exe") {
				base := strings.TrimSuffix(expected, ".exe")
				candidate := strings.TrimSuffix(filename, ".exe")
				if strings.HasPrefix(candidate, base) && versionSuffix.MatchString(strings.TrimPrefix(candidate, base)) {
					found++
				}
			}
		}
		reader, err := file.Open()
		if err != nil {
			return "", ErrInvalidArchive
		}
		n, readErr := io.Copy(io.Discard, io.LimitReader(reader, int64(file.UncompressedSize64)+1))
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil || n != int64(file.UncompressedSize64) {
			return "", ErrInvalidArchive
		}
	}
	if found != 1 {
		return "", fmt.Errorf("%w: archive must contain exactly one matching provider executable", ErrInvalidArchive)
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, io.NewSectionReader(input, 0, size)); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Bound the central directory before archive/zip allocates its file list.
func boundedDirectory(input io.ReaderAt, size int64) bool {
	const maxTrailer = 22 + 65535
	length := size
	if length > maxTrailer {
		length = maxTrailer
	}
	tail := make([]byte, int(length))
	if _, err := input.ReadAt(tail, size-length); err != nil {
		return false
	}
	for i := len(tail) - 22; i >= 0; i-- {
		if binary.LittleEndian.Uint32(tail[i:]) != 0x06054b50 {
			continue
		}
		end := tail[i:]
		if int(binary.LittleEndian.Uint16(end[20:])) != len(end)-22 {
			continue
		}
		count := binary.LittleEndian.Uint16(end[10:])
		directorySize := binary.LittleEndian.Uint32(end[12:])
		offset := binary.LittleEndian.Uint32(end[16:])
		return binary.LittleEndian.Uint16(end[4:]) == 0 &&
			binary.LittleEndian.Uint16(end[6:]) == 0 &&
			binary.LittleEndian.Uint16(end[8:]) == count &&
			count > 0 && count <= maxArchiveEntries &&
			directorySize <= 1<<20 &&
			uint64(offset)+uint64(directorySize) <= uint64(size-length+int64(i))
	}
	return false
}
