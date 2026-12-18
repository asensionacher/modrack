package auth

import (
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestTokenAndNamespacePolicy(t *testing.T) {
	token := strings.Repeat("a", 32)
	a, err := New(`[{"token":"` + token + `","role":"publisher","namespace":"team"}]`)
	if err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRequest("GET", "/", nil)
	if _, ok := a.Authenticate(r); ok {
		t.Fatal("missing token accepted")
	}
	r.Header.Set("Authorization", "Bearer "+token)
	id, ok := a.Authenticate(r)
	if !ok || !id.CanRead("team") || !id.CanPublish("team") || id.CanRead("other") || id.CanPublish("other") {
		t.Fatal("incorrect namespace authorization")
	}
	reader := Identity{Role: "reader", Namespace: "*"}
	if !reader.CanRead("team") || reader.CanPublish("team") {
		t.Fatal("incorrect reader policy")
	}
}

func TestSessionOriginValidation(t *testing.T) {
	for _, origin := range []string{"http://example.com", "https://example.com/path", "https://user@example.com", ""} {
		if _, err := NewSessions(nil, nil, origin); err == nil {
			t.Fatalf("accepted invalid origin %q", origin)
		}
	}
	for _, origin := range []string{"http://localhost:8080", "http://127.0.0.1:8080", "https://registry.example.com"} {
		if _, err := NewSessions(nil, nil, origin); err != nil {
			t.Fatalf("rejected %q: %v", origin, err)
		}
	}
	if _, err := bcrypt.Cost([]byte(dummyHash)); err != nil {
		t.Fatalf("invalid dummy password hash: %v", err)
	}
}

func TestRejectInvalidTokenConfiguration(t *testing.T) {
	for _, raw := range []string{"", "[]", `[{"token":"short","role":"admin","namespace":"*"}]`, `[{"token":"` + strings.Repeat("a", 32) + `","role":"unknown","namespace":"*"}]`} {
		if _, err := New(raw); err == nil {
			t.Fatalf("accepted invalid configuration: %s", raw)
		}
	}
}
