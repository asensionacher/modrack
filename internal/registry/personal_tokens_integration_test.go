package registry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/asensionacher/tfplatform/internal/auth"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPersonalTokenLifecycle(t *testing.T) {
	dsn := os.Getenv("TFPLATFORM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TFPLATFORM_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("personal_token_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := auth.Postgres{Pool: pool}
	for i := 0; i < 2; i++ {
		if err := store.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, username := range []string{"alice", "bob"} {
		if err := store.CreateUser(ctx, auth.Identity{Username: username, Role: "publisher", Namespace: "team"}, "test-password-123"); err != nil {
			t.Fatal(err)
		}
	}
	sessions, err := auth.NewSessions(store, store, "https://registry.example.com")
	if err != nil {
		t.Fatal(err)
	}
	static := strings.Repeat("a", 40)
	tokens, err := auth.New(`[{"token":"` + static + `","role":"admin","namespace":"*"}]`)
	if err != nil {
		t.Fatal(err)
	}
	router := Server{Store: &memoryStore{}, Auth: tokens, Sessions: sessions, PersonalTokens: store, GitCache: &fakeGitCache{}}.Routes()
	call := func(method, path, body, origin, bearer string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	origin := "https://registry.example.com"
	login := func(username string) *http.Cookie {
		t.Helper()
		w := call("POST", "/api/v1/session", fmt.Sprintf(`{"username":%q,"password":"test-password-123"}`, username), origin, "", nil)
		if w.Code != http.StatusOK || len(w.Result().Cookies()) != 1 {
			t.Fatalf("login for %s: %d", username, w.Code)
		}
		return w.Result().Cookies()[0]
	}
	alice, bob := login("alice"), login("bob")
	const path = "/api/v1/personal-tokens"
	for _, test := range []struct {
		name, method, body, origin, bearer string
		cookie                             *http.Cookie
		want                               int
	}{
		{"unauthenticated", "GET", "", "", "", nil, 401},
		{"bearer only", "POST", `{"name":"CI"}`, origin, static, nil, 401},
		{"bearer and session", "POST", `{"name":"CI"}`, origin, static, alice, 401},
		{"cross origin", "POST", `{"name":"CI"}`, "https://evil.example.com", "", alice, 403},
		{"missing origin", "POST", `{"name":"CI"}`, "", "", alice, 403},
		{"empty name", "POST", `{"name":" "}`, origin, "", alice, 400},
		{"zero days", "POST", `{"name":"CI","expires_in_days":0}`, origin, "", alice, 400},
		{"too many days", "POST", `{"name":"CI","expires_in_days":366}`, origin, "", alice, 400},
		{"unknown field", "POST", `{"name":"CI","other":true}`, origin, "", alice, 400},
		{"extra JSON", "POST", `{"name":"CI"} {}`, origin, "", alice, 400},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := call(test.method, path, test.body, test.origin, test.bearer, test.cookie)
			if w.Code != test.want || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status = %d, cache-control = %q", w.Code, w.Header().Get("Cache-Control"))
			}
		})
	}
	create := func(body string) (auth.PersonalToken, string) {
		t.Helper()
		w := call("POST", path, body, origin, "", alice)
		if w.Code != 201 {
			t.Fatalf("create status = %d", w.Code)
		}
		var result struct {
			auth.PersonalToken
			Token string `json:"token"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Token) != 43 || result.ID == "" {
			t.Fatalf("invalid create response: %v", err)
		}
		return result.PersonalToken, result.Token
	}
	first, secret := create(`{"name":"CI"}`)
	second, secondSecret := create(`{"name":"release","expires_in_days":1}`)
	if lifetime := first.ExpiresAt.Sub(first.CreatedAt); lifetime < 29*24*time.Hour || lifetime > 31*24*time.Hour {
		t.Fatalf("default lifetime = %s", lifetime)
	}
	if lifetime := second.ExpiresAt.Sub(second.CreatedAt); lifetime < 23*time.Hour || lifetime > 25*time.Hour {
		t.Fatalf("one-day lifetime = %s", lifetime)
	}
	var hash []byte
	if err := pool.QueryRow(ctx, `SELECT token_hash FROM personal_access_tokens WHERE id=$1`, first.ID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	expectedHash := sha256.Sum256([]byte(secret))
	if !bytes.Equal(hash, expectedHash[:]) || bytes.Contains(hash, []byte(secret)) {
		t.Fatal("secret was not stored as a hash")
	}
	w := call("GET", path, "", "", "", alice)
	if w.Code != 200 || strings.Contains(w.Body.String(), secret) || strings.Contains(w.Body.String(), secondSecret) || !strings.Contains(w.Body.String(), first.ID) {
		t.Fatal("list must contain metadata but not secrets")
	}
	w = call("GET", path, "", "", "", bob)
	if w.Code != 200 || strings.Contains(w.Body.String(), first.ID) {
		t.Fatal("tokens visible to another user")
	}
	if w := call("DELETE", path+"/"+first.ID, "", origin, "", bob); w.Code != 404 {
		t.Fatalf("other user revoke = %d", w.Code)
	}
	if w := call("DELETE", path+"/"+first.ID, "", "https://evil.example.com", "", alice); w.Code != 403 {
		t.Fatalf("cross-origin revoke = %d", w.Code)
	}
	if w := call("GET", "/api/v1/me", "", "", secret, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"username":"alice"`) {
		t.Fatalf("personal token authentication = %d", w.Code)
	}
	if _, err := pool.Exec(ctx, `UPDATE registry_users SET role='reader', namespace='other' WHERE username='alice'`); err != nil {
		t.Fatal(err)
	}
	w = call("GET", "/api/v1/me", "", "", secret, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"role":"reader"`) || !strings.Contains(w.Body.String(), `"namespace":"other"`) {
		t.Fatalf("updated identity not reflected: %d %s", w.Code, w.Body)
	}
	if _, err := pool.Exec(ctx, `UPDATE personal_access_tokens SET expires_at=now()-interval '1 second' WHERE id=$1`, first.ID); err != nil {
		t.Fatal(err)
	}
	if w := call("GET", "/api/v1/me", "", "", secret, nil); w.Code != 401 {
		t.Fatalf("expired token = %d", w.Code)
	}
	if w := call("GET", "/api/v1/me", "", "", secondSecret, nil); w.Code != 200 {
		t.Fatalf("independent token = %d", w.Code)
	}
	if w := call("DELETE", path+"/"+second.ID, "", origin, "", alice); w.Code != 200 {
		t.Fatalf("revoke = %d", w.Code)
	}
	if w := call("GET", "/api/v1/me", "", "", secondSecret, nil); w.Code != 401 {
		t.Fatalf("revoked token = %d", w.Code)
	}
}
