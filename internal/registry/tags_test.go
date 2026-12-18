package registry

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/asensionacher/tfplatform/internal/auth"
	"github.com/asensionacher/tfplatform/internal/catalog"
)

type documentationGit struct{ commit string }

func (*documentationGit) Tags(context.Context, string) ([]catalog.Tag, error) {
	return []catalog.Tag{{Name: "v0.0.1", Version: "0.0.1", Commit: strings.Repeat("a", 40)}, {Name: "v0.0.2", Version: "0.0.2", Commit: strings.Repeat("b", 40)}}, nil
}

func (g *documentationGit) Files(_ context.Context, _, commit, _ string) (map[string][]byte, error) {
	g.commit = commit
	return map[string][]byte{"README.md": []byte("# Real readme"), "variables.tf": []byte(`variable "region" { type = string }`)}, nil
}

func TestDocumentationAuthorizationAndCommit(t *testing.T) {
	reader, publisher := strings.Repeat("r", 32), strings.Repeat("p", 32)
	authenticator, err := auth.New(`[{"token":"` + reader + `","role":"reader","namespace":"team"},{"token":"` + publisher + `","role":"publisher","namespace":"team"}]`)
	if err != nil {
		t.Fatal(err)
	}
	original := strings.Repeat("c", 40)
	store := &memoryStore{
		modules: []catalog.Module{{Namespace: "team", Name: "network", Provider: "aws", Repository: "https://github.com/acme/repo.git"}},
		items:   []catalog.Version{{Namespace: "team", Name: "network", Provider: "aws", Version: "0.0.1", Repository: "https://github.com/acme/repo.git", Commit: original}},
		tags:    []catalog.Tag{{Name: "v0.0.1", Version: "0.0.1", Commit: original, Enabled: true}},
	}
	git := &documentationGit{}
	router := Server{Store: store, Auth: authenticator, Git: git}.Routes()
	call := func(path, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	path := "/api/v1/modules/team/network/aws/"
	if w := call(path+"0.0.1/documentation", ""); w.Code != 401 {
		t.Fatalf("anonymous: %d", w.Code)
	}
	if w := call("/api/v1/modules/other/network/aws/0.0.1/documentation", reader); w.Code != 404 {
		t.Fatalf("wrong namespace: %d", w.Code)
	}
	if w := call(path+"0.0.2/documentation", reader); w.Code != 404 {
		t.Fatalf("unpublished reader: %d", w.Code)
	}
	if w := call(path+"downloads?version=0.0.2", reader); w.Code != 404 {
		t.Fatalf("unpublished statistics reader: %d", w.Code)
	}
	if w := call(path+"downloads?version=0.0.2", publisher); w.Code != 200 {
		t.Fatalf("unpublished statistics publisher: %d", w.Code)
	}
	w := call(path+"0.0.1/documentation", reader)
	var document struct {
		Readme string `json:"readme"`
		Inputs []struct {
			Name string `json:"name"`
		} `json:"inputs"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &document) != nil || document.Readme != "# Real readme" || len(document.Inputs) != 1 || git.commit != original {
		t.Fatalf("published docs: %d %s, commit %s", w.Code, w.Body, git.commit)
	}
	if w := call(path+"0.0.2/documentation", publisher); w.Code != 200 || git.commit != strings.Repeat("b", 40) {
		t.Fatalf("unpublished publisher docs: %d %s, commit %s", w.Code, w.Body, git.commit)
	}
	if len(store.downloads) != 0 {
		t.Fatal("documentation requests counted as downloads")
	}
}

func TestMovedTagKeepsOriginalCommit(t *testing.T) {
	token := strings.Repeat("p", 32)
	authenticator, err := auth.New(`[{"token":"` + token + `","role":"publisher","namespace":"team"}]`)
	if err != nil {
		t.Fatal(err)
	}
	original := strings.Repeat("c", 40)
	store := &memoryStore{
		modules: []catalog.Module{{Namespace: "team", Name: "network", Provider: "aws", Repository: "https://github.com/acme/repo.git"}},
		tags:    []catalog.Tag{{Name: "v0.0.1", Version: "0.0.1", Commit: original, Enabled: true}},
	}
	router := Server{Store: store, Auth: authenticator, Git: fakeGit{}}.Routes()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	path := "/api/v1/modules/team/network/aws/tags"
	w := call("GET", path, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"moved":true`) {
		t.Fatalf("moved tag: %d %s", w.Code, w.Body)
	}
	w = call("PUT", path, `{"tags":["v0.0.1"]}`)
	if w.Code != 200 || len(store.items) != 1 || store.items[0].Commit != original {
		t.Fatalf("original commit not preserved: %d %#v", w.Code, store.items)
	}
}
