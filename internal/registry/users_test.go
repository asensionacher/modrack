package registry

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/asensionacher/tfplatform/internal/auth"
)

type fakeUsers struct{ users []auth.Identity }

func (f *fakeUsers) ListUsers(context.Context) ([]auth.Identity, error) { return f.users, nil }
func (f *fakeUsers) CreateUser(_ context.Context, user auth.Identity, _ string) error {
	for _, existing := range f.users {
		if existing.Username == user.Username {
			return auth.ErrUserExists
		}
	}
	f.users = append(f.users, user)
	return nil
}

func TestUserAdministration(t *testing.T) {
	admin := strings.Repeat("a", 32)
	scopedAdmin := strings.Repeat("b", 32)
	publisher := strings.Repeat("c", 32)
	reader := strings.Repeat("d", 32)
	tokens, err := auth.New(`[{"token":"` + admin + `","role":"admin","namespace":"*"},{"token":"` + scopedAdmin + `","role":"admin","namespace":"team"},{"token":"` + publisher + `","role":"publisher","namespace":"team"},{"token":"` + reader + `","role":"reader","namespace":"team"}]`)
	if err != nil {
		t.Fatal(err)
	}

	users := &fakeUsers{}
	router := Server{Auth: tokens, Users: users}.Routes()
	call := func(method, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/users", strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}
	valid := `{"username":"alice","password":"correct-horse-battery","role":"publisher","namespace":"team"}`
	for _, token := range []string{scopedAdmin, publisher, reader} {
		for _, method := range []string{"GET", "POST"} {
			if res := call(method, token, valid); res.Code != http.StatusForbidden {
				t.Fatalf("%s unauthorized user: %d", method, res.Code)
			}
		}
	}
	if res := call("POST", "", valid); res.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous user: %d", res.Code)
	}
	for _, body := range []string{
		`{"username":"alice","password":"short","role":"publisher","namespace":"team"}`,
		`{"username":"alice","password":"correct-horse-battery","role":"admin","namespace":"../team"}`,
		`{"username":"alice","password":"correct-horse-battery","role":"unknown","namespace":"team"}`,
		valid + `{}`,
	} {
		if res := call("POST", admin, body); res.Code != http.StatusBadRequest {
			t.Fatalf("invalid input %s: %d", body, res.Code)
		}
	}
	if res := call("POST", admin, valid); res.Code != http.StatusCreated || strings.Contains(res.Body.String(), "correct-horse-battery") {
		t.Fatalf("create: %d %s", res.Code, res.Body)
	}
	if res := call("POST", admin, valid); res.Code != http.StatusConflict {
		t.Fatalf("duplicate: %d", res.Code)
	}
	if res := call("GET", admin, ""); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"role":"publisher"`) {
		t.Fatalf("list: %d %s", res.Code, res.Body)
	}
}

func TestUserAdministrationSessionOrigin(t *testing.T) {
	sessionValue := strings.Repeat("s", 43)
	store := &fakeIdentityStore{sessions: map[[32]byte]auth.Identity{
		sha256.Sum256([]byte(sessionValue)): {Username: "admin", Role: "admin", Namespace: "*"},
	}}
	sessions, err := auth.NewSessions(store, store, "https://registry.example.com")
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := auth.New(`[{"token":"` + strings.Repeat("a", 32) + `","role":"reader","namespace":"team"}]`)
	if err != nil {
		t.Fatal(err)
	}
	users := &fakeUsers{}
	router := Server{Auth: tokens, Sessions: sessions, Users: users}.Routes()
	for _, origin := range []string{"", "https://evil.example.com", "https://registry.example.com"} {
		req := httptest.NewRequest("POST", "/api/v1/users", strings.NewReader(`{"username":"bob","password":"correct-password","role":"reader","namespace":"team"}`))
		req.Header.Set("Origin", origin)
		req.AddCookie(&http.Cookie{Name: "tfp_session", Value: sessionValue})
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		want := http.StatusForbidden
		if origin == "https://registry.example.com" {
			want = http.StatusCreated
		}
		if res.Code != want {
			t.Fatalf("origin %q: got %d want %d", origin, res.Code, want)
		}
	}
}
