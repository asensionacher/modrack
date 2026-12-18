package catalog

import "testing"

func TestValidateModule(t *testing.T) {
	module := Module{Namespace: "platform", Name: "network", Provider: "aws", Repository: "https://github.com/acme/module.git"}
	if err := ValidateModule(module); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"http://github.com/acme/module.git", "ssh://git@github.com/acme/module.git", "https://user:password@github.com/acme/module.git", "https://github.com/acme/module.git?ref=main"} {
		module.Repository = repo
		if ValidateModule(module) == nil {
			t.Fatalf("accepted %q", repo)
		}
	}
}
