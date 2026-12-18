package gitsource

import (
	"encoding/pem"
	"errors"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCacheSynchronizesAndIsolatesPublishedCommit(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "--quiet", work)
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("parent secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", work, "add", ".")
	run("-C", work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "parent")
	parent := run("-C", work, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("published\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(work, "docs", "resources"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "docs", "index.md"), []byte("# Provider\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "docs", "resources", "widget.md"), []byte("# Widget\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "docs", "secret.txt"), []byte("not markdown\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(work, "website", "guides"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "website", "guides", "index.md"), []byte("# Custom documentation\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", work, "add", ".")
	run("-C", work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "published")
	published := run("-C", work, "rev-parse", "HEAD")
	run("-C", work, "tag", "v1.0.0")
	run("clone", "--quiet", "--bare", work, filepath.Join(dir, "upstream.git"))
	server := httptest.NewTLSServer(&cgi.Handler{
		Path: filepath.Join(run("--exec-path"), "git-http-backend"), Root: "/",
		Env: []string{"GIT_PROJECT_ROOT=" + dir, "GIT_HTTP_EXPORT_ALL=1"},
	})
	defer server.Close()
	certPath := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSL_CAINFO", certPath)
	host, _ := url.Parse(server.URL)
	resolver, err := New(host.Host, "")
	if err != nil {
		t.Fatal(err)
	}
	cache, err := NewCache(resolver, filepath.Join(dir, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	repository := server.URL + "/upstream.git"
	if err := cache.Sync(t.Context(), repository); err != nil {
		t.Fatalf("initial mirror: %v", err)
	}
	tags, err := cache.Tags(t.Context(), repository)
	if err != nil || len(tags) != 1 || tags[0].Commit != published {
		t.Fatalf("initial tags: %+v %v", tags, err)
	}
	if err := cache.EnsureSnapshot(t.Context(), repository, published); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if err := cache.EnsureSnapshot(t.Context(), repository, parent); err != nil {
		t.Fatalf("root commit snapshot: %v", err)
	}
	if _, err := cache.SnapshotPath(repository, parent); err != nil {
		t.Fatalf("root commit snapshot unavailable: %v", err)
	}
	snapshot, err := cache.SnapshotPath(repository, published)
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "--git-dir="+snapshot, "cat-file", "-e", parent).Run(); err == nil {
		t.Fatal("snapshot exposes the parent commit")
	}
	if refs := run("--git-dir="+snapshot, "for-each-ref", "--format=%(refname)"); refs != "refs/heads/published" {
		t.Fatalf("unexpected exposed refs: %s", refs)
	}
	run("-C", work, "tag", "-f", "v1.0.0", parent)
	run("-C", work, "tag", "v2.0.0", parent)
	run("-C", work, "push", "--quiet", "--force", filepath.Join(dir, "upstream.git"), "--tags")
	if err := cache.Sync(t.Context(), repository); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	tags, err = cache.Tags(t.Context(), repository)
	if err != nil || len(tags) != 2 || tags[1].Commit != parent {
		t.Fatalf("updated tags: %+v %v", tags, err)
	}
	server.Close()
	if err := cache.Sync(t.Context(), repository); err == nil {
		t.Fatal("offline synchronization unexpectedly succeeded")
	}
	files, err := cache.Files(t.Context(), repository, published, "")
	if err != nil || string(files["README.md"]) != "published\n" {
		t.Fatalf("offline cached files: %v %v", files, err)
	}
	docs, err := cache.ProviderDocs(t.Context(), repository, published, "docs")
	if err != nil || docs["docs/index.md"] != "# Provider\n" || docs["docs/resources/widget.md"] != "# Widget\n" || len(docs) != 3 {
		t.Fatalf("offline provider docs: %v %v", docs, err)
	}
	docs, err = cache.ProviderDocs(t.Context(), repository, published, "website/guides")
	if err != nil || docs["docs/index.md"] != "# Custom documentation\n" || len(docs) != 2 {
		t.Fatalf("custom provider docs: %v %v", docs, err)
	}
	docs, err = cache.ProviderDocs(t.Context(), repository, published, ".")
	if err != nil || docs["docs/website/guides/index.md"] != "# Custom documentation\n" {
		t.Fatalf("root provider docs: %v %v", docs, err)
	}
	if _, err := cache.ProviderDocs(t.Context(), repository, published, "../outside"); err == nil {
		t.Fatal("documentation path traversal accepted")
	}
	if _, err := cache.SnapshotPath(repository, published); err != nil {
		t.Fatalf("snapshot lost after refresh: %v", err)
	}
}

func TestSnapshotRejectsSubmodulesAndFilters(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", work)
	if err := os.WriteFile(filepath.Join(work, "file.dat"), []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", work, "add", ".")
	run("-C", work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "initial")
	base := run("-C", work, "rev-parse", "HEAD")
	run("-C", work, "update-index", "--add", "--cacheinfo", "160000,"+base+",module")
	run("-C", work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "submodule")
	submodule := run("-C", work, "rev-parse", "HEAD")
	run("-C", work, "rm", "--cached", "-q", "module")
	if err := os.WriteFile(filepath.Join(work, ".gitattributes"), []byte("*.dat filter=lfs\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", work, "add", ".gitattributes")
	run("-C", work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "filter")
	filtered := run("-C", work, "rev-parse", "HEAD")
	serverRoot := filepath.Join(dir, "server")
	if err := os.Mkdir(serverRoot, 0700); err != nil {
		t.Fatal(err)
	}
	run("clone", "--quiet", "--bare", work, filepath.Join(serverRoot, "repo.git"))
	server := httptest.NewTLSServer(&cgi.Handler{Path: filepath.Join(run("--exec-path"), "git-http-backend"), Root: "/",
		Env: []string{"GIT_PROJECT_ROOT=" + serverRoot, "GIT_HTTP_EXPORT_ALL=1"}})
	defer server.Close()
	certPath := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSL_CAINFO", certPath)
	host, _ := url.Parse(server.URL)
	resolver, err := New(host.Host, "")
	if err != nil {
		t.Fatal(err)
	}
	cache, err := NewCache(resolver, filepath.Join(dir, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	repository := server.URL + "/repo.git"
	if err := cache.Sync(t.Context(), repository); err != nil {
		t.Fatal(err)
	}
	for _, commit := range []string{submodule, filtered} {
		if err := cache.EnsureSnapshot(t.Context(), repository, commit); !errors.Is(err, ErrUnsupportedContent) {
			t.Errorf("commit %s: got %v, want unsupported content", commit, err)
		}
	}
}
