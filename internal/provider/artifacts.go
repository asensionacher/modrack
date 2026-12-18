package provider

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

type Artifacts struct{ root string }

func NewArtifacts(root string) (*Artifacts, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("provider artifact directory must be absolute")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("provider artifact directory must be private")
	}
	return &Artifacts{root: root}, nil
}

// Save validates a bounded stream and stores it under its immutable digest.
func (a *Artifacts) Save(ctx context.Context, input io.Reader, name, version, osName string) (string, error) {
	temp, err := os.CreateTemp(a.root, ".upload-")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	size, err := io.Copy(temp, io.LimitReader(&contextReader{ctx: ctx, reader: input}, MaxArchiveSize+1))
	if err != nil {
		return "", err
	}
	if size > MaxArchiveSize {
		return "", ErrInvalidArchive
	}
	digest, err := ArchiveChecksum(temp, size, name, version, osName)
	if err != nil {
		return "", err
	}
	if err := temp.Sync(); err != nil {
		return "", err
	}
	if err := os.Link(temp.Name(), filepath.Join(a.root, digest)); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	return digest, nil
}

func (a *Artifacts) Open(digest string) (*os.File, error) {
	if !hash.MatchString(digest) {
		return nil, ErrInvalid
	}
	file, err := os.Open(filepath.Join(a.root, digest))
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, errors.New("invalid provider artifact")
	}
	return file, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
