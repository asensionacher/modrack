package gitsource

import (
	"errors"
	"strings"
	"testing"
)

func TestParseTags(t *testing.T) {
	raw := strings.Join([]string{
		strings.Repeat("a", 40) + "\trefs/tags/v0.0.1",
		strings.Repeat("b", 40) + "\trefs/tags/v0.0.2",
		strings.Repeat("c", 40) + "\trefs/tags/v0.0.2^{}",
		strings.Repeat("d", 40) + "\trefs/tags/v0.0.3",
		strings.Repeat("e", 40) + "\trefs/tags/v0.0.4",
		strings.Repeat("f", 40) + "\trefs/tags/not-a-version",
	}, "\n")
	tags, err := parseTags(raw)
	if err != nil || len(tags) != 4 {
		t.Fatalf("got %v, %v", tags, err)
	}

	if tags[0].Version != "0.0.4" || tags[2].Version != "0.0.2" || tags[2].Commit != strings.Repeat("c", 40) {
		t.Fatalf("unexpected tags: %v", tags)
	}
	_, err = parseTags(raw + "\n" + strings.Repeat("a", 40) + "\trefs/tags/0.0.1")
	if !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("expected duplicate version error, got %v", err)
	}
}

func TestGitConfigValidation(t *testing.T) {
	if _, err := New("github.com", `{"evil.example":{"username":"x","password":"y"}}`); err == nil {
		t.Fatal("credentials for unapproved host accepted")
	}
	if _, err := New("github.com\n[evil]", ""); err == nil {
		t.Fatal("invalid host accepted")
	}
	r, err := New("github.com", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Tags(t.Context(), "https://other.example/repo.git"); !errors.Is(err, ErrHost) {
		t.Fatalf("expected blocked host, got %v", err)
	}
}
