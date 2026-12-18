package catalog

import (
	"strings"
	"testing"
)

func TestValidateAndGitSource(t *testing.T) {
	valid := Version{Namespace: "platform", Name: "network", Provider: "aws", Version: "1.2.3", Repository: "https://github.com/acme/modules.git", Commit: strings.Repeat("a", 40), Subdirectory: "modules/network"}
	if err := Validate(valid); err != nil {
		t.Fatalf("valid version rejected: %v", err)
	}

	withMetadata := valid
	withMetadata.Version = "1.2.3+build.4"
	if err := Validate(withMetadata); err != nil {
		t.Fatalf("valid version with build metadata rejected: %v", err)
	}
	want := "git::https://github.com/acme/modules.git//modules/network?ref=" + valid.Commit
	if got := GitSource(valid); got != want {
		t.Fatalf("source = %q; want %q", got, want)
	}
	tests := map[string]func(*Version){
		"credentials":      func(v *Version) { v.Repository = "https://user:secret@example.com/repo.git" },
		"ref query":        func(v *Version) { v.Repository += "?ref=main" },
		"path traversal":   func(v *Version) { v.Subdirectory = "../secrets" },
		"branch":           func(v *Version) { v.Commit = "main" },
		"version":          func(v *Version) { v.Version = "latest" },
		"short version":    func(v *Version) { v.Version = "1.2" },
		"namespace":        func(v *Version) { v.Namespace = "Other Org" },
		"header injection": func(v *Version) { v.Repository += "\r\nInjected: true" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			v := valid
			mutate(&v)
			if Validate(v) == nil {
				t.Fatal("expected invalid module")
			}
		})
	}
}
