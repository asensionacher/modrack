package gitsource

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFilesFromPrivateGitAtPinnedCommit(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("# First version\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "variables.tf"), []byte(`variable "region" { type = string }`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(work, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "nested", "outputs.tf"), []byte(`output "id" { value = "x" }`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(work, "link.tf")); err != nil {
		t.Fatal(err)
	}
	run("-C", work, "add", ".")
	run("-C", work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--quiet", "-m", "first")
	first := run("-C", work, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("# Second version\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "large.tf"), bytes.Repeat([]byte("x"), (1<<20)+1), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", work, "add", "README.md", "large.tf")
	run("-C", work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--quiet", "-m", "second")
	second := run("-C", work, "rev-parse", "HEAD")
	run("clone", "--quiet", "--bare", work, filepath.Join(dir, "repo.git"))
	execPath := run("--exec-path")
	backend := &cgi.Handler{Path: filepath.Join(execPath, "git-http-backend"), Root: "/", Dir: dir, Env: []string{"GIT_PROJECT_ROOT=" + dir, "GIT_HTTP_EXPORT_ALL=1"}, InheritEnv: []string{"PATH"}}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "git-user" || password != "test-pat" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	defer server.Close()
	certPath := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSL_CAINFO", certPath)
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]Credential{u.Host: {Username: "git-user", Password: "test-pat"}})
	resolver, err := New(u.Host, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	files, err := resolver.Files(t.Context(), server.URL+"/repo.git", first, "")
	if err != nil {
		t.Fatalf("fetch files: %v", err)
	}
	if string(files["README.md"]) != "# First version\n" || !strings.Contains(string(files["variables.tf"]), "region") || len(files) != 2 {
		t.Fatalf("unexpected root files: %v", files)
	}
	files, err = resolver.Files(t.Context(), server.URL+"/repo.git", first, "nested")
	if err != nil || len(files) != 1 || !strings.Contains(string(files["outputs.tf"]), "output") {
		t.Fatalf("subdirectory files: %v %v", files, err)
	}
	if _, err := resolver.Files(t.Context(), "https://not-allowed.example/repo.git", first, ""); err != ErrHost {
		t.Fatalf("host restriction: %v", err)
	}
	if _, err := resolver.Files(t.Context(), server.URL+"/repo.git", first, "../escape"); err != ErrFetch {
		t.Fatalf("subdirectory restriction: %v", err)
	}
	if _, err := resolver.Files(t.Context(), server.URL+"/repo.git", second, ""); err != ErrFetch {
		t.Fatalf("oversized file restriction: %v", err)
	}
	withoutCredentials, err := New(u.Host, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := withoutCredentials.Files(t.Context(), server.URL+"/repo.git", first, ""); err != ErrFetch {
		t.Fatalf("private repository without credentials: %v", err)
	}
}
