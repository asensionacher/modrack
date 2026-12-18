package gitsource

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/asensionacher/tfplatform/internal/catalog"
)

var ErrUnsupportedContent = errors.New("Git submodules and content filters are not supported")
var ErrNotCached = errors.New("repository is not available locally")

// Cache keeps private upstream mirrors separate from the shallow repositories
// exposed to clients for individual published commits.
type Cache struct {
	resolver *Resolver
	root     string
	locks    sync.Map
}

func NewCache(resolver *Resolver, root string) (*Cache, error) {
	if resolver == nil || root == "" || !filepath.IsAbs(root) {
		return nil, errors.New("an absolute Git cache directory is required")
	}
	if err := os.MkdirAll(filepath.Join(root, "mirrors"), 0700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(root, "snapshots"), 0700); err != nil {
		return nil, err
	}
	return &Cache{resolver: resolver, root: root}, nil
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (c *Cache) lock(ctx context.Context, repository string) (func(), error) {
	item, _ := c.locks.LoadOrStore(digest(repository), make(chan struct{}, 1))
	slot := item.(chan struct{})
	select {
	case slot <- struct{}{}:
		return func() { <-slot }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *Cache) mirror(repository string) string {
	return filepath.Join(c.root, "mirrors", digest(repository)+".git")
}

func (c *Cache) snapshot(repository, commit string) string {
	return filepath.Join(c.root, "snapshots", digest(repository+"\x00"+commit)+".git")
}

func runGit(ctx context.Context, env []string, input []byte, args ...string) ([]byte, error) {
	prefix := []string{"-c", "protocol.allow=never", "-c", "protocol.https.allow=always",
		"-c", "protocol.file.allow=always", "-c", "http.followRedirects=false", "-c", "credential.helper=", "-c", "gc.auto=0"}
	cmd := exec.CommandContext(ctx, "git", append(prefix, args...)...)
	cmd.Env = env
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	var output boundedBuffer
	cmd.Stdout, cmd.Stderr = &output, io.Discard
	if err := cmd.Run(); err != nil {
		return nil, ErrFetch
	}
	return output.Bytes(), nil
}

func (c *Cache) Sync(ctx context.Context, repository string) error {
	unlock, err := c.lock(ctx, repository)
	if err != nil {
		return err
	}
	defer unlock()
	dir, env, err := c.resolver.environment(repository)
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	mirror := c.mirror(repository)
	if _, err := os.Stat(mirror); err == nil {
		_, err = runGit(ctx, env, nil, "--git-dir="+mirror, "fetch", "--atomic", "--prune", "--no-recurse-submodules", "origin")
		return err
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrFetch
	}
	work, err := os.MkdirTemp(filepath.Join(c.root, "mirrors"), ".clone-")
	if err != nil {
		return ErrFetch
	}
	defer os.RemoveAll(work)
	template := filepath.Join(work, "template")
	if err := os.Mkdir(template, 0700); err != nil {
		return ErrFetch
	}
	clone := filepath.Join(work, "repo.git")
	if _, err := runGit(ctx, env, nil, "clone", "--mirror", "--template="+template, "--", repository, clone); err != nil {
		return err
	}
	return os.Rename(clone, mirror)
}

func (c *Cache) Tags(ctx context.Context, repository string) ([]catalog.Tag, error) {
	unlock, err := c.lock(ctx, repository)
	if err != nil {
		return nil, err
	}
	defer unlock()
	dir, env, err := c.resolver.environment(repository)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if _, err := os.Stat(c.mirror(repository)); err != nil {
		return nil, ErrNotCached
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	output, err := runGit(ctx, env, nil, "--git-dir="+c.mirror(repository), "for-each-ref",
		"--format=%(objectname)%09%(refname)%0a%(*objectname)%09%(refname)^{}", "refs/tags/")
	if err != nil {
		return nil, err
	}
	return parseTags(string(output))
}

func (c *Cache) Files(ctx context.Context, repository, commit, subdirectory string) (map[string][]byte, error) {
	if !sha.MatchString(commit) || !validSubdirectory(subdirectory) {
		return nil, ErrFetch
	}
	unlock, err := c.lock(ctx, repository)
	if err != nil {
		return nil, err
	}
	defer unlock()
	dir, env, err := c.resolver.environment(repository)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	repo := c.mirror(repository)
	if snapshot, err := c.SnapshotPath(repository, commit); err == nil {
		repo = snapshot
	}
	if _, err := os.Stat(repo); err != nil {
		return nil, ErrNotCached
	}
	ctx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	run := func(args ...string) ([]byte, error) { return runGit(ctx, env, nil, args...) }
	return readFiles(repo, commit, subdirectory, run)
}

func (c *Cache) SnapshotPath(repository, commit string) (string, error) {
	if !sha.MatchString(commit) {
		return "", ErrFetch
	}
	repo := c.snapshot(repository, commit)
	if _, err := os.Stat(filepath.Join(repo, "shallow")); err != nil {
		return "", ErrNotCached
	}
	return repo, nil
}

func (c *Cache) EnsureSnapshot(ctx context.Context, repository, commit string) error {
	if !sha.MatchString(commit) {
		return ErrFetch
	}
	unlock, err := c.lock(ctx, repository)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := c.SnapshotPath(repository, commit); err == nil {
		return nil
	}
	dir, env, err := c.resolver.environment(repository)
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	mirror := c.mirror(repository)
	if _, err := os.Stat(mirror); err != nil {
		return ErrNotCached
	}
	work, err := os.MkdirTemp(filepath.Join(c.root, "snapshots"), ".snapshot-")
	if err != nil {
		return ErrFetch
	}
	defer os.RemoveAll(work)
	template := filepath.Join(work, "template")
	if err := os.Mkdir(template, 0700); err != nil {
		return ErrFetch
	}
	repo := filepath.Join(work, "repo.git")
	if _, err := runGit(ctx, env, nil, "init", "--bare", "--template="+template, repo); err != nil {
		return err
	}
	source := (&url.URL{Scheme: "file", Path: mirror}).String()
	if _, err := runGit(ctx, env, nil, "--git-dir="+repo, "fetch", "--depth=1", "--no-tags", "--no-recurse-submodules",
		"--", source, commit+":refs/heads/published"); err != nil {
		return err
	}
	if _, err := runGit(ctx, env, nil, "--git-dir="+repo, "symbolic-ref", "HEAD", "refs/heads/published"); err != nil {
		return err
	}
	if err := verifySnapshot(ctx, env, repo, commit, work); err != nil {
		return err
	}
	return os.Rename(repo, c.snapshot(repository, commit))
}

func verifySnapshot(ctx context.Context, env []string, repo, commit, work string) error {
	tree, err := runGit(ctx, env, nil, "--git-dir="+repo, "ls-tree", "-r", "-z", commit)
	if err != nil {
		return err
	}
	for _, entry := range bytes.Split(tree, []byte{0}) {
		if bytes.HasPrefix(entry, []byte("160000 ")) {
			return ErrUnsupportedContent
		}
	}
	env = append(env, "GIT_INDEX_FILE="+filepath.Join(work, "index"))
	if _, err := runGit(ctx, env, nil, "--git-dir="+repo, "read-tree", commit); err != nil {
		return err
	}
	files, err := runGit(ctx, env, nil, "--git-dir="+repo, "ls-files", "-z")
	if err != nil {
		return err
	}
	attributes, err := runGit(ctx, env, files, "--git-dir="+repo, "check-attr", "--cached", "-z", "--stdin", "filter")
	if err != nil {
		return err
	}
	parts := bytes.Split(attributes, []byte{0})
	for i := 2; i < len(parts); i += 3 {
		value := string(parts[i])
		if value != "" && value != "unspecified" && value != "unset" {
			return ErrUnsupportedContent
		}
	}
	return nil
}
