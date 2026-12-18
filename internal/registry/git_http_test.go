package registry

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asensionacher/tfplatform/internal/auth"
	"github.com/asensionacher/tfplatform/internal/catalog"
	"github.com/asensionacher/tfplatform/internal/gitsource"
)

func TestPublishedGitDownload(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(work, "main.tf"), []byte("# parent\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", work, "add", ".")
	run("-C", work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "parent")
	parent := run("-C", work, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(work, "main.tf"), []byte("# published\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", work, "add", ".")
	run("-C", work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "published")
	published := run("-C", work, "rev-parse", "HEAD")
	run("-C", work, "tag", "v1.0.0")
	if err := os.WriteFile(filepath.Join(work, "main.tf"), []byte("# unpublished\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", work, "add", ".")
	run("-C", work, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "unpublished")
	unpublished := run("-C", work, "rev-parse", "HEAD")
	run("-C", work, "tag", "v2.0.0")
	run("clone", "--bare", "-q", work, filepath.Join(dir, "upstream.git"))
	backend := filepath.Join(run("--exec-path"), "git-http-backend")
	upstream := httptest.NewTLSServer(&cgi.Handler{Path: backend, Root: "/",
		Env: []string{"GIT_PROJECT_ROOT=" + dir, "GIT_HTTP_EXPORT_ALL=1"}})
	defer upstream.Close()
	upstreamCA := filepath.Join(dir, "upstream.pem")
	if err := os.WriteFile(upstreamCA, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSL_CAINFO", upstreamCA)
	host, _ := url.Parse(upstream.URL)
	resolver, err := gitsource.New(host.Host, "")
	if err != nil {
		t.Fatal(err)
	}
	cache, err := gitsource.NewCache(resolver, filepath.Join(dir, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	repository := upstream.URL + "/upstream.git"
	if err := cache.Sync(t.Context(), repository); err != nil {
		t.Fatal(err)
	}
	if err := cache.EnsureSnapshot(t.Context(), repository, published); err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("r", 32)
	authenticator, err := auth.New(`[{"token":"` + token + `","role":"reader","namespace":"team"}]`)
	if err != nil {
		t.Fatal(err)
	}
	oauthToken := strings.Repeat("x", 43)
	oauth := &fakeTerraformStore{codes: make(map[[32]byte]fakeCode), tokens: map[[32]byte]string{sha256.Sum256([]byte(oauthToken)): "alice"}}
	version := catalog.Version{Namespace: "team", Name: "network", Provider: "aws", Version: "1.0.0", Repository: repository, Commit: published}
	store := &memoryStore{items: []catalog.Version{version}}
	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = Server{Store: store, Auth: authenticator, TerraformAuth: oauth, GitCache: cache,
		GitBackend: backend, ModuleRegistryHost: server.Listener.Addr().String()}.Routes()
	server.StartTLS()
	defer server.Close()
	client := server.Client()
	get := func(path, user, password string) *http.Response {
		t.Helper()
		req, err := http.NewRequest("GET", server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if user != "" {
			req.SetBasicAuth(user, password)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	path := "/git/team/network/aws/1.0.0.git/info/refs?service=git-upload-pack"
	for _, test := range []struct {
		path, user, password string
		status               int
	}{
		{path, "", "", 401},
		{path, "token", "incorrect", 401},
		{path, "wrong", token, 401},
		{"/git/other/network/aws/1.0.0.git/info/refs?service=git-upload-pack", "token", token, 404},
		{"/git/team/network/aws/2.0.0.git/info/refs?service=git-upload-pack", "token", token, 404},
		{"/git/team/network/aws/1.0.0.git/info/refs?service=git-receive-pack", "token", token, 404},
		{path, "token", token, 200},
		{path, "token", oauthToken, 200},
	} {
		res := get(test.path, test.user, test.password)
		if res.StatusCode != test.status {
			body, _ := io.ReadAll(res.Body)
			t.Fatalf("%s status %d, want %d: %s", test.path, res.StatusCode, test.status, body)
		}
		res.Body.Close()
	}
	req, _ := http.NewRequest("GET", server.URL+"/v1/modules/team/network/aws/1.0.0/download", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	want := "git::" + server.URL + "/git/team/network/aws/1.0.0.git?ref=" + published
	if res.StatusCode != 204 || res.Header.Get("X-Terraform-Get") != want {
		t.Fatalf("download: %d %q", res.StatusCode, res.Header.Get("X-Terraform-Get"))
	}
	registryCA := filepath.Join(dir, "registry.pem")
	if err := os.WriteFile(registryCA, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	header := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("token:"+token))
	clone := filepath.Join(dir, "clone")
	run("-c", "http.sslCAInfo="+registryCA, "-c", "http.extraHeader="+header,
		"clone", "-q", server.URL+"/git/team/network/aws/1.0.0.git", clone)
	if head := run("-C", clone, "rev-parse", "HEAD"); head != published {
		t.Fatalf("unexpected cloned commit %s", head)
	}
	for _, hidden := range []string{parent, unpublished} {
		if err := exec.Command("git", "-C", clone, "cat-file", "-e", hidden).Run(); err == nil {
			t.Fatalf("clone contains hidden commit %s", hidden)
		}
	}
}
