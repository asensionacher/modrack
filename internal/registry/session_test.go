package registry

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/asensionacher/tfplatform/internal/auth"
)

type fakeIdentityStore struct{ sessions map[[32]byte]auth.Identity }

func (f *fakeIdentityStore) VerifyPassword(_ context.Context, username, password string) (auth.Identity, error) {
	if username != "alice" || password != "correct-password" {
		return auth.Identity{}, auth.ErrInvalidCredentials
	}
	return auth.Identity{Username: username, Role: "publisher", Namespace: "team"}, nil
}
func (f *fakeIdentityStore) CreateSession(_ context.Context, hash [32]byte, id auth.Identity, _ time.Time) error {
	f.sessions[hash] = id
	return nil
}
func (f *fakeIdentityStore) FindSession(_ context.Context, hash [32]byte) (auth.Identity, error) {
	id, ok := f.sessions[hash]
	if !ok {
		return auth.Identity{}, errors.New("not found")
	}
	return id, nil
}
func (f *fakeIdentityStore) DeleteSession(_ context.Context, hash [32]byte) error {
	delete(f.sessions, hash)
	return nil
}

func TestWebSessionAndCSRF(t *testing.T) {
	store := &fakeIdentityStore{sessions: make(map[[32]byte]auth.Identity)}
	sessions, err := auth.NewSessions(store, store, "https://registry.example.com")
	if err != nil {
		t.Fatal(err)
	}

	token, err := auth.New(`[{"token":"` + strings.Repeat("a", 32) + `","role":"reader","namespace":"team"}]`)
	if err != nil {
		t.Fatal(err)
	}
	router := Server{Store: &memoryStore{}, Auth: token, Sessions: sessions, ModuleRegistryHost: "tf.registry.lan"}.Routes()
	call := func(method, path, origin, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:12345"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	payload := `{"username":"alice","password":"correct-password"}`
	if w := call("POST", "/api/v1/session", "https://evil.example.com", payload, nil); w.Code != 403 {
		t.Fatalf("cross-origin login = %d", w.Code)
	}
	if w := call("POST", "/api/v1/session", "https://registry.example.com", `{"username":"alice","password":"wrong"}`, nil); w.Code != 401 {
		t.Fatalf("wrong password = %d", w.Code)
	}
	w := call("POST", "/api/v1/session", "https://registry.example.com", payload, nil)
	if w.Code != 200 {
		t.Fatalf("login = %d: %s", w.Code, w.Body)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("unsafe cookie: %+v", cookies)
	}
	cookie := cookies[0]
	if w := call("GET", "/api/v1/me", "", "", cookie); w.Code != 200 || !strings.Contains(w.Body.String(), `"username":"alice"`) || !strings.Contains(w.Body.String(), `"module_registry_host":"tf.registry.lan"`) {
		t.Fatalf("session = %d: %s", w.Code, w.Body)
	}
	if w := call("POST", "/api/v1/modules", "https://evil.example.com", `{}`, cookie); w.Code != 403 {
		t.Fatalf("cross-origin publish = %d", w.Code)
	}
	if w := call("POST", "/api/v1/modules", "", `{}`, cookie); w.Code != 403 {
		t.Fatalf("missing origin = %d", w.Code)
	}
	if w := call("DELETE", "/api/v1/modules/team/network/aws", "https://evil.example.com", "", cookie); w.Code != 403 {
		t.Fatalf("cross-origin delete = %d", w.Code)
	}
	if w := call("GET", "/v1/modules/team/network/aws/versions", "", "", cookie); w.Code != 401 {
		t.Fatalf("session on terraform endpoint = %d", w.Code)
	}
	if w := call("DELETE", "/api/v1/session", "https://evil.example.com", "", cookie); w.Code != 403 {
		t.Fatalf("cross-origin logout = %d", w.Code)
	}
	if w := call("DELETE", "/api/v1/session", "https://registry.example.com", "", cookie); w.Code != 200 {
		t.Fatalf("logout = %d", w.Code)
	}
	if w := call("GET", "/api/v1/me", "", "", cookie); w.Code != 401 {
		t.Fatalf("revoked session = %d", w.Code)
	}
}

func TestLoginRateLimit(t *testing.T) {
	store := &fakeIdentityStore{sessions: make(map[[32]byte]auth.Identity)}
	sessions, err := auth.NewSessions(store, store, "http://localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := auth.New(`[{"token":"` + strings.Repeat("a", 32) + `","role":"reader","namespace":"team"}]`)
	if err != nil {
		t.Fatal(err)
	}
	router := Server{Store: &memoryStore{}, Auth: tokens, Sessions: sessions}.Routes()
	for i := 0; i < 11; i++ {
		r := httptest.NewRequest("POST", "/api/v1/session", strings.NewReader(`{"username":"alice","password":"wrong"}`))
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Origin", "http://localhost:8080")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if i < 10 && w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i+1, w.Code)
		}
		if i == 10 && w.Code != http.StatusTooManyRequests {
			t.Fatalf("attempt %d = %d, want 429", i+1, w.Code)
		}
	}
}
