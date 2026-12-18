package registry

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/asensionacher/tfplatform/internal/auth"
	"github.com/asensionacher/tfplatform/internal/gitsource"
)

type fakeGitCache struct {
	syncError     error
	snapshotError error
	syncCalls     int
}

func (c *fakeGitCache) Sync(context.Context, string) error {
	c.syncCalls++
	return c.syncError
}
func (c *fakeGitCache) EnsureSnapshot(context.Context, string, string) error {
	return c.snapshotError
}
func (c *fakeGitCache) SnapshotPath(string, string) (string, error) {
	return "", c.snapshotError
}
func (c *fakeGitCache) ProviderDocs(_ context.Context, _, _, directory string) (map[string]string, error) {
	return map[string]string{"docs/index.md": directory}, nil
}

func TestRegistrationAndPublicationRequireCachedGit(t *testing.T) {
	token := strings.Repeat("a", 32)
	authenticator, err := auth.New(`[{"token":"` + token + `","role":"admin","namespace":"*"}]`)
	if err != nil {
		t.Fatal(err)
	}
	store := &memoryStore{}
	cache := &fakeGitCache{syncError: gitsource.ErrFetch}
	router := Server{Store: store, Auth: authenticator, Git: fakeGit{}, GitCache: cache}.Routes()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		result := httptest.NewRecorder()
		router.ServeHTTP(result, req)
		return result
	}
	module := `{"namespace":"team","name":"network","provider":"aws","repository":"https://github.com/acme/repo.git"}`
	if w := call("POST", "/api/v1/modules", module); w.Code != 502 || len(store.modules) != 0 {
		t.Fatalf("failed clone registered module: %d %s", w.Code, w.Body)
	}
	cache.syncError = nil
	if w := call("POST", "/api/v1/modules", module); w.Code != 201 || len(store.modules) != 1 {
		t.Fatalf("successful clone not registered: %d %s", w.Code, w.Body)
	}
	if w := call("POST", "/api/v1/modules", module); w.Code != 409 || cache.syncCalls != 2 {
		t.Fatalf("duplicate unexpectedly synchronized: %d, calls %d", w.Code, cache.syncCalls)
	}
	cache.snapshotError = gitsource.ErrUnsupportedContent
	path := "/api/v1/modules/team/network/aws/tags"
	if w := call("PUT", path, `{"tags":["v0.0.1"]}`); w.Code != 400 || len(store.items) != 0 {
		t.Fatalf("unsupported snapshot published: %d %s", w.Code, w.Body)
	}
	cache.snapshotError = errors.New("unavailable")
	if w := call("PUT", path, `{"tags":["v0.0.1"]}`); w.Code != 502 || len(store.items) != 0 {
		t.Fatalf("missing snapshot published: %d %s", w.Code, w.Body)
	}
	cache.snapshotError = nil
	if w := call("PUT", path, `{"tags":["v0.0.1"]}`); w.Code != 200 || len(store.items) != 1 {
		t.Fatalf("snapshot publication failed: %d %s", w.Code, w.Body)
	}
}
