package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/asensionacher/tfplatform/internal/auth"
	"github.com/asensionacher/tfplatform/internal/catalog"
)

type memoryStore struct {
	modules   []catalog.Module
	items     []catalog.Version
	tags      []catalog.Tag
	downloads []catalog.Version
}

func (m *memoryStore) Modules(context.Context) ([]catalog.Module, error) {
	result := append([]catalog.Module{}, m.modules...)
	for i := range result {
		result[i].Versions, _ = m.Versions(context.Background(), result[i].Namespace, result[i].Name, result[i].Provider)
		stats, _ := m.DownloadStats(context.Background(), result[i].Namespace, result[i].Name, result[i].Provider, "")
		result[i].Downloads = stats.Total
	}
	return result, nil
}
func (m *memoryStore) Register(_ context.Context, module catalog.Module) error {
	if _, err := m.Module(context.Background(), module.Namespace, module.Name, module.Provider); err == nil {
		return catalog.ErrConflict
	}
	m.modules = append(m.modules, module)
	return nil
}
func (m *memoryStore) Delete(ctx context.Context, ns, name, provider string) error {
	if _, err := m.Module(ctx, ns, name, provider); err != nil {
		return err
	}
	modules := m.modules[:0]
	for _, module := range m.modules {
		if module.Namespace != ns || module.Name != name || module.Provider != provider {
			modules = append(modules, module)
		}
	}
	m.modules = modules
	items := m.items[:0]
	for _, v := range m.items {
		if v.Namespace != ns || v.Name != name || v.Provider != provider {
			items = append(items, v)
		}
	}
	m.items = items
	downloads := m.downloads[:0]
	for _, v := range m.downloads {
		if v.Namespace != ns || v.Name != name || v.Provider != provider {
			downloads = append(downloads, v)
		}
	}
	m.downloads = downloads
	return nil
}
func (m *memoryStore) Module(_ context.Context, ns, name, provider string) (catalog.Module, error) {
	for _, module := range m.modules {
		if module.Namespace == ns && module.Name == name && module.Provider == provider {
			return module, nil
		}
	}
	return catalog.Module{}, catalog.ErrNotFound
}
func (m *memoryStore) Selections(_ context.Context, _, _, _ string) ([]catalog.Tag, error) {
	return m.tags, nil
}
func (m *memoryStore) Select(_ context.Context, module catalog.Module, selected []catalog.Selection) error {
	m.items = nil
	m.tags = nil
	for _, item := range selected {
		m.items = append(m.items, catalog.Version{Namespace: module.Namespace, Name: module.Name, Provider: module.Provider, Version: item.Version, Repository: module.Repository, Commit: item.Commit})
		m.tags = append(m.tags, catalog.Tag{Name: item.Name, Version: item.Version, Commit: item.Commit, Enabled: true})
	}
	return nil
}
func (m *memoryStore) Versions(_ context.Context, ns, name, provider string) ([]catalog.Version, error) {
	var out []catalog.Version
	for _, v := range m.items {
		if v.Namespace == ns && v.Name == name && v.Provider == provider {
			out = append(out, v)
		}
	}
	return out, nil
}
func (m *memoryStore) Get(_ context.Context, ns, name, provider, version string) (catalog.Version, error) {
	for _, v := range m.items {
		if v.Namespace == ns && v.Name == name && v.Provider == provider && v.Version == version {
			return v, nil
		}
	}
	return catalog.Version{}, catalog.ErrNotFound
}
func (m *memoryStore) RecordDownload(ctx context.Context, ns, name, provider, version string) (catalog.Version, error) {
	v, err := m.Get(ctx, ns, name, provider, version)
	if err == nil {
		m.downloads = append(m.downloads, v)
	}
	return v, err
}
func (m *memoryStore) DownloadStats(_ context.Context, ns, name, provider, version string) (catalog.DownloadStats, error) {
	var stats catalog.DownloadStats
	for _, v := range m.downloads {
		if v.Namespace == ns && v.Name == name && v.Provider == provider && (version == "" || v.Version == version) {
			stats.Total++
		}
	}
	stats.Week, stats.Month, stats.Year = stats.Total, stats.Total, stats.Total
	return stats, nil
}

type fakeGit struct{}

func (fakeGit) Tags(context.Context, string) ([]catalog.Tag, error) {
	return []catalog.Tag{{Name: "v0.0.1", Version: "0.0.1", Commit: strings.Repeat("a", 40)}, {Name: "v0.0.2", Version: "0.0.2", Commit: strings.Repeat("b", 40)}}, nil
}

func TestDeleteModuleAuthorization(t *testing.T) {
	reader, publisher, admin := strings.Repeat("r", 32), strings.Repeat("p", 32), strings.Repeat("a", 32)
	authenticator, err := auth.New(`[{"token":"` + reader + `","role":"reader","namespace":"team"},{"token":"` + publisher + `","role":"publisher","namespace":"team"},{"token":"` + admin + `","role":"admin","namespace":"*"}]`)
	if err != nil {
		t.Fatal(err)
	}
	store := &memoryStore{modules: []catalog.Module{{Namespace: "team", Name: "network", Provider: "aws"}, {Namespace: "other", Name: "network", Provider: "aws"}}, items: []catalog.Version{{Namespace: "team", Name: "network", Provider: "aws", Version: "1.0.0"}}}
	router := Server{Store: store, Auth: authenticator}.Routes()
	call := func(path, token string) int {
		req := httptest.NewRequest("DELETE", path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		result := httptest.NewRecorder()
		router.ServeHTTP(result, req)
		return result.Code
	}
	path := "/api/v1/modules/team/network/aws"
	for _, test := range []struct {
		path, token string
		want        int
	}{
		{path, "", 401}, {path, reader, 403}, {"/api/v1/modules/other/network/aws", publisher, 403},
		{path, publisher, 200}, {path, publisher, 404}, {"/api/v1/modules/other/network/aws", admin, 200},
	} {
		if got := call(test.path, test.token); got != test.want {
			t.Fatalf("delete %s = %d, want %d", test.path, got, test.want)
		}
	}
	if len(store.items) != 0 || len(store.modules) != 0 {
		t.Fatal("module deletion left catalog records")
	}
}

func TestRegistryAuthorizationAndProtocol(t *testing.T) {
	reader := strings.Repeat("r", 32)
	publisher := strings.Repeat("p", 32)
	a, err := auth.New(`[{"token":"` + reader + `","role":"reader","namespace":"team"},{"token":"` + publisher + `","role":"publisher","namespace":"team"}]`)
	if err != nil {
		t.Fatal(err)
	}
	s := Server{Store: &memoryStore{}, Auth: a, Git: fakeGit{}}.Routes()
	call := func(method, path, token string, body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", "/.well-known/terraform.json", "", nil); w.Code != 200 {
		t.Fatal("discovery unavailable")
	}
	module := catalog.Module{Namespace: "team", Name: "network", Provider: "aws", Repository: "https://github.com/acme/repo.git"}
	body, _ := json.Marshal(module)
	if w := call("POST", "/api/v1/modules", "", body); w.Code != 401 {
		t.Fatalf("anonymous publish: %d", w.Code)
	}
	if w := call("POST", "/api/v1/modules", reader, body); w.Code != 403 {
		t.Fatalf("reader publish: %d", w.Code)
	}
	if w := call("POST", "/api/v1/modules", publisher, body); w.Code != 201 {
		t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	if w := call("POST", "/api/v1/modules", publisher, body); w.Code != 409 {
		t.Fatalf("duplicate: %d", w.Code)
	}
	tagsPath := "/api/v1/modules/team/network/aws/tags"
	if w := call("GET", tagsPath, reader, nil); w.Code != 403 {
		t.Fatalf("reader tags: %d", w.Code)
	}
	if w := call("GET", tagsPath, publisher, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"version":"0.0.1"`) {
		t.Fatalf("tags: %d %s", w.Code, w.Body)
	}
	if w := call("PUT", tagsPath, publisher, []byte(`{"tags":["v0.0.1"]}`)); w.Code != 200 {
		t.Fatalf("select tags: %d %s", w.Code, w.Body)
	}
	path := "/v1/modules/team/network/aws/versions"
	if w := call("GET", path, "", nil); w.Code != 401 {
		t.Fatalf("anonymous list: %d", w.Code)
	}
	if w := call("GET", path, reader, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"version":"0.0.1"`) || strings.Contains(w.Body.String(), `"0.0.2"`) {
		t.Fatalf("versions: %d %s", w.Code, w.Body)
	}
	if w := call("GET", "/v1/modules/other/network/aws/versions", reader, nil); w.Code != 404 {
		t.Fatalf("namespace leak: %d", w.Code)
	}
	w := call("GET", "/v1/modules/team/network/aws/0.0.1/download", reader, nil)
	if w.Code != 204 || !strings.Contains(w.Header().Get("X-Terraform-Get"), strings.Repeat("a", 40)) {
		t.Fatalf("download: %d %s", w.Code, w.Header().Get("X-Terraform-Get"))
	}
	downloadPath := "/v1/modules/team/network/aws/0.0.1/download"
	if w := call("GET", downloadPath, "", nil); w.Code != 401 {
		t.Fatalf("anonymous download: %d", w.Code)
	}
	if w := call("GET", "/v1/modules/other/network/aws/0.0.1/download", reader, nil); w.Code != 404 {
		t.Fatalf("unauthorized namespace: %d", w.Code)
	}
	if w := call("GET", "/v1/modules/team/network/aws/0.0.2/download", reader, nil); w.Code != 404 {
		t.Fatalf("unpublished download: %d", w.Code)
	}
	statsPath := "/api/v1/modules/team/network/aws/downloads"
	if w := call("GET", statsPath, "", nil); w.Code != 401 {
		t.Fatalf("anonymous stats: %d", w.Code)
	}
	if w := call("GET", statsPath+"?version=0.0.1", reader, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"total":1`) {
		t.Fatalf("version stats: %d %s", w.Code, w.Body)
	}
	if w := call("GET", statsPath+"?version=0.0.2", reader, nil); w.Code != 404 {
		t.Fatalf("unpublished stats: %d", w.Code)
	}
	if w := call("GET", "/api/v1/modules/other/network/aws/downloads", reader, nil); w.Code != 404 {
		t.Fatalf("namespace stats leak: %d", w.Code)
	}
	if w := call("GET", "/api/v1/modules/team/missing/aws/downloads", reader, nil); w.Code != 404 {
		t.Fatalf("missing module stats: %d", w.Code)
	}
	if w := call("PUT", tagsPath, publisher, []byte(`{"tags":[]}`)); w.Code != 200 {
		t.Fatalf("disable: %d", w.Code)
	}
	if w := call("GET", path, reader, nil); w.Code != 404 {
		t.Fatalf("disabled version: %d", w.Code)
	}
	if w := call("GET", downloadPath, reader, nil); w.Code != 404 {
		t.Fatalf("disabled download: %d", w.Code)
	}
	if w := call("GET", statsPath, publisher, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"total":1`) {
		t.Fatalf("historical total: %d %s", w.Code, w.Body)
	}
	if w := call("GET", statsPath, reader, nil); w.Code != 404 {
		t.Fatalf("unpublished module stats: %d", w.Code)
	}
}
