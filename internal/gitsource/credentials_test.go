//go:build linux

package gitsource

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCredentialsUsedOnlyForAllowedHost(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
test "$(stat -c %a "$GIT_CONFIG_GLOBAL")" = 600 || exit 1
grep -q 'Authorization: Basic dXNlcjp0ZXN0LXBhc3N3b3Jk' "$GIT_CONFIG_GLOBAL" || exit 1
test "$GIT_TERMINAL_PROMPT" = 0 || exit 1
printf 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\trefs/tags/v1.0.0\n'
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r, err := New("github.com", `{"github.com":{"username":"user","password":"test-password"}}`)
	if err != nil {
		t.Fatal(err)
	}
	tags, err := r.Tags(t.Context(), "https://github.com/acme/private.git")
	if err != nil || len(tags) != 1 || tags[0].Version != "1.0.0" {
		t.Fatalf("tags=%v err=%v", tags, err)
	}
	if strings.Contains(tags[0].Name, "password") {
		t.Fatal("credentials leaked")
	}
}
