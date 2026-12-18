package registry

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/asensionacher/tfplatform/internal/auth"
	"github.com/asensionacher/tfplatform/internal/catalog"
)

type fakeCode struct {
	username, redirect, challenge string
	expiry                        time.Time
}

type fakeTerraformStore struct {
	codes  map[[32]byte]fakeCode
	tokens map[[32]byte]string
}

func (s *fakeTerraformStore) CreateAuthorizationCode(_ context.Context, hash [32]byte, username, redirect, challenge string, expiry time.Time) error {
	s.codes[hash] = fakeCode{username, redirect, challenge, expiry}
	return nil
}

func (s *fakeTerraformStore) ExchangeAuthorizationCode(_ context.Context, code [32]byte, redirect, challenge string, token [32]byte, _ time.Time) error {
	stored, ok := s.codes[code]
	if !ok || stored.redirect != redirect || stored.challenge != challenge || time.Now().After(stored.expiry) {
		return auth.ErrInvalidGrant
	}
	delete(s.codes, code)
	s.tokens[token] = stored.username
	return nil
}

func (s *fakeTerraformStore) FindTerraformToken(_ context.Context, hash [32]byte) (auth.Identity, error) {
	if username, ok := s.tokens[hash]; ok {
		return auth.Identity{Username: username, Role: "publisher", Namespace: "team"}, nil
	}
	return auth.Identity{}, auth.ErrInvalidGrant
}

func (s *fakeTerraformStore) RevokeTerraformTokens(_ context.Context, username string) error {
	for hash, code := range s.codes {
		if code.username == username {
			delete(s.codes, hash)
		}
	}
	for hash, owner := range s.tokens {
		if owner == username {
			delete(s.tokens, hash)
		}
	}
	return nil
}

func TestTerraformLogin(t *testing.T) {
	identities := &fakeIdentityStore{sessions: make(map[[32]byte]auth.Identity)}
	sessions, err := auth.NewSessions(identities, identities, "https://registry.example.com")
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := auth.New(`[{"token":"` + strings.Repeat("a", 32) + `","role":"reader","namespace":"team"}]`)
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeTerraformStore{codes: make(map[[32]byte]fakeCode), tokens: make(map[[32]byte]string)}
	router := Server{Store: &memoryStore{items: []catalog.Version{{Namespace: "team", Name: "network", Provider: "aws", Version: "1.0.0"}}}, Auth: tokens, Sessions: sessions, TerraformAuth: store}.Routes()
	call := func(method, path, body, origin, bearer string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if path == "/oauth/token" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	discovery := call("GET", "/.well-known/terraform.json", "", "", "", nil)
	if discovery.Code != 200 || !strings.Contains(discovery.Body.String(), `"login.v1"`) || !strings.Contains(discovery.Body.String(), `https://registry.example.com/oauth/authorize`) {
		t.Fatalf("discovery: %d %s", discovery.Code, discovery.Body)
	}
	login := call("POST", "/api/v1/session", `{"username":"alice","password":"correct-password"}`, sessions.Origin, "", nil)
	if login.Code != 200 {
		t.Fatalf("login: %d %s", login.Code, login.Body)
	}
	cookie := login.Result().Cookies()[0]
	verifier := strings.Repeat("v", 64)
	digest := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"client_id": {"terraform-cli"}, "response_type": {"code"}, "state": {"example-state"},
		"redirect_uri": {"http://localhost:10000/login"}, "code_challenge_method": {"S256"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])},
	}
	page := call("GET", "/oauth/authorize?"+query.Encode(), "", "", "", nil)
	if page.Code != http.StatusSeeOther || !strings.HasPrefix(page.Header().Get("Location"), "/?terraform_authorize=1&") {
		t.Fatalf("authorization page: %d %s", page.Code, page.Header().Get("Location"))
	}
	body, _ := json.Marshal(map[string]string{"query": query.Encode()})
	if w := call("POST", "/api/v1/terraform/authorize", string(body), "https://evil.example.com", "", cookie); w.Code != 403 {
		t.Fatalf("cross-origin authorize: %d", w.Code)
	}
	if w := call("POST", "/api/v1/terraform/authorize", string(body), sessions.Origin, "", nil); w.Code != 401 {
		t.Fatalf("anonymous authorize: %d", w.Code)
	}
	w := call("POST", "/api/v1/terraform/authorize", string(body), sessions.Origin, "", cookie)
	var response struct {
		RedirectURI string `json:"redirect_uri"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil {
		t.Fatalf("authorize: %d %s", w.Code, w.Body)
	}
	redirect, err := url.Parse(response.RedirectURI)
	if err != nil || redirect.Query().Get("state") != "example-state" {
		t.Fatalf("invalid redirect: %s", response.RedirectURI)
	}
	tokenForm := url.Values{"client_id": {"terraform-cli"}, "grant_type": {"authorization_code"},
		"redirect_uri": {query.Get("redirect_uri")}, "code": {redirect.Query().Get("code")}, "code_verifier": {strings.Repeat("x", 64)}}
	if w := call("POST", "/oauth/token", tokenForm.Encode(), "", "", nil); w.Code != 400 {
		t.Fatalf("wrong verifier: %d", w.Code)
	}
	tokenForm.Set("code_verifier", verifier)
	w = call("POST", "/oauth/token", tokenForm.Encode(), "", "", nil)
	var result struct {
		AccessToken string `json:"access_token"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.AccessToken == "" {
		t.Fatalf("token exchange: %d %s", w.Code, w.Body)
	}
	if w := call("POST", "/oauth/token", tokenForm.Encode(), "", "", nil); w.Code != 400 {
		t.Fatalf("replayed code: %d", w.Code)
	}
	if w := call("GET", "/v1/modules/team/network/aws/versions", "", "", result.AccessToken, nil); w.Code != 200 {
		t.Fatalf("terraform token: %d %s", w.Code, w.Body)
	}
	if w := call("GET", "/v1/modules/other/network/aws/versions", "", "", result.AccessToken, nil); w.Code != 404 {
		t.Fatalf("cross-namespace token: %d", w.Code)
	}
	if w := call("GET", "/api/v1/me", "", "", result.AccessToken, nil); w.Code != 401 {
		t.Fatalf("terraform token on web API: %d", w.Code)
	}
	if w := call("DELETE", "/api/v1/terraform/tokens", "", "https://evil.example.com", "", cookie); w.Code != 403 {
		t.Fatalf("cross-origin revoke: %d", w.Code)
	}
	if w := call("DELETE", "/api/v1/terraform/tokens", "", sessions.Origin, "", cookie); w.Code != 200 {
		t.Fatalf("revoke: %d", w.Code)
	}
	if w := call("GET", "/v1/modules/team/network/aws/versions", "", "", result.AccessToken, nil); w.Code != 401 {
		t.Fatalf("revoked terraform token: %d", w.Code)
	}
}

func TestTerraformAuthorizationRejectsUnsafeRequests(t *testing.T) {
	digest := sha256.Sum256([]byte(strings.Repeat("v", 64)))
	values := url.Values{"client_id": {"terraform-cli"}, "response_type": {"code"}, "state": {"state"},
		"redirect_uri": {"http://localhost:10000/"}, "code_challenge_method": {"S256"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])}}
	if _, err := parseTerraformAuthorization(values.Encode()); err != nil {
		t.Fatal(err)
	}
	for _, redirect := range []string{"http://evil.example:10000/", "http://localhost:9999/", "http://localhost:10000/evil", "http://localhost:10000/?x=y", "https://localhost:10000/", "http://localhost@evil.example:10000/"} {
		values.Set("redirect_uri", redirect)
		if _, err := parseTerraformAuthorization(values.Encode()); err == nil {
			t.Errorf("accepted redirect %q", redirect)
		}
	}
	values.Set("redirect_uri", "http://localhost:10000/")
	values.Add("state", "second")
	if _, err := parseTerraformAuthorization(values.Encode()); err == nil {
		t.Error("accepted duplicate state")
	}
	values.Del("state")
	values.Set("state", "state")
	values.Set("code_challenge_method", "plain")
	if _, err := parseTerraformAuthorization(values.Encode()); err == nil {
		t.Error("accepted non-S256 challenge")
	}
}
