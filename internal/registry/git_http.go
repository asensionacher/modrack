package registry

import (
	"context"
	"errors"
	"net/http"
	"net/http/cgi"
	"path/filepath"
	"strings"

	"github.com/asensionacher/tfplatform/internal/catalog"
)

type GitCache interface {
	Sync(context.Context, string) error
	EnsureSnapshot(context.Context, string, string) error
	SnapshotPath(string, string) (string, error)
}

func (s Server) gitHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	username, token, ok := r.BasicAuth()
	if !ok || username != "token" || len(token) > 1024 {
		w.Header().Set("WWW-Authenticate", `Basic realm="TF Platform Git", charset="UTF-8"`)
		http.Error(w, "Git authentication required", http.StatusUnauthorized)
		return
	}
	request := r.Clone(r.Context())
	request.Header.Set("Authorization", "Bearer "+token)
	id, ok := s.authenticateBearer(request, true)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="TF Platform Git", charset="UTF-8"`)
		http.Error(w, "Git authentication required", http.StatusUnauthorized)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/git/"), "/")
	if len(parts) < 5 || !strings.HasSuffix(parts[3], ".git") {
		http.NotFound(w, r)
		return
	}
	version := strings.TrimSuffix(parts[3], ".git")
	service := ""
	switch {
	case r.Method == http.MethodGet && len(parts) == 6 && parts[4] == "info" && parts[5] == "refs" &&
		len(r.URL.Query()) == 1 && len(r.URL.Query()["service"]) == 1 && r.URL.Query().Get("service") == "git-upload-pack":
		service = "/info/refs"
	case r.Method == http.MethodPost && len(parts) == 5 && parts[4] == "git-upload-pack" && r.URL.RawQuery == "":
		service = "/git-upload-pack"
	default:
		http.NotFound(w, r)
		return
	}
	if !id.CanRead(parts[0]) {
		http.NotFound(w, r)
		return
	}
	v, err := s.Store.Get(r.Context(), parts[0], parts[1], parts[2], version)
	if errors.Is(err, catalog.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "Could not load module", http.StatusInternalServerError)
		return
	}
	snapshot, err := s.GitCache.SnapshotPath(v.Repository, v.Commit)
	if err != nil {
		http.Error(w, "Published version is not available in the local Git mirror", http.StatusServiceUnavailable)
		return
	}
	request.Header = make(http.Header)
	for _, name := range []string{"Content-Type", "Git-Protocol"} {
		if value := r.Header.Get(name); value != "" {
			request.Header.Set(name, value)
		}
	}
	request.URL.Path = "/" + filepath.Base(snapshot) + service
	request.URL.RawPath = ""
	request.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	backend := cgi.Handler{
		Path: s.GitBackend, Root: "/",
		Env: []string{"GIT_PROJECT_ROOT=" + filepath.Dir(snapshot), "GIT_HTTP_EXPORT_ALL=1",
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"},
	}
	backend.ServeHTTP(w, request)
}
