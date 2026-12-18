package registry

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/asensionacher/tfplatform/internal/auth"
	"github.com/asensionacher/tfplatform/internal/catalog"
	moduledocs "github.com/asensionacher/tfplatform/internal/documentation"
	"github.com/asensionacher/tfplatform/internal/gitsource"
	"github.com/asensionacher/tfplatform/internal/provider"
	"github.com/asensionacher/tfplatform/internal/tfstate"
	"github.com/go-chi/chi/v5"
	"golang.org/x/mod/semver"
)

type Server struct {
	Store          catalog.Store
	Auth           *auth.Authenticator
	Sessions       *auth.Sessions
	Users          auth.UserStore
	TerraformAuth  auth.TerraformStore
	PersonalTokens auth.PersonalTokenStore
	GitCache       GitCache
	Git            interface {
		Tags(context.Context, string) ([]catalog.Tag, error)
	}
	StaticDir          string
	ModuleRegistryHost string
	GitBackend         string
	Providers          *provider.Postgres
	ProviderArtifacts  *provider.Artifacts
	ProviderSigningKey *provider.SigningKey
	ProviderGrantKey   [32]byte
	States             *tfstate.Store
}

func (s Server) Routes() http.Handler {
	r := chi.NewRouter()
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	r.Get("/.well-known/terraform.json", func(w http.ResponseWriter, _ *http.Request) {
		document := map[string]any{"modules.v1": "/v1/modules/"}
		if s.States != nil {
			document["tfe.v2.1"] = "/tfe/v2/"
			document["state.v2"] = "/tfe/v2/"
		}
		if s.Providers != nil && s.ProviderArtifacts != nil && s.ProviderSigningKey != nil {
			document["providers.v1"] = "/v1/providers/"
		}
		if s.Sessions != nil && s.TerraformAuth != nil {
			document["login.v1"] = map[string]any{
				"client": "terraform-cli", "grant_types": []string{"authz_code"},
				"authz": s.Sessions.Origin + "/oauth/authorize", "token": "/oauth/token",
				"ports": []int{10000, 10010},
			}
		}
		writeJSON(w, http.StatusOK, document)
	})
	if s.Sessions != nil {
		r.Post("/api/v1/session", s.login)
		r.Delete("/api/v1/session", s.logout)
		if s.PersonalTokens != nil {
			r.Get("/api/v1/personal-tokens", s.listPersonalTokens)
			r.Post("/api/v1/personal-tokens", s.createPersonalToken)
			r.Delete("/api/v1/personal-tokens/{id}", s.revokePersonalToken)
		}
		if s.TerraformAuth != nil {
			r.Get("/oauth/authorize", s.terraformAuthorizePage)
			r.Post("/api/v1/terraform/authorize", s.terraformAuthorize)
			r.Delete("/api/v1/terraform/tokens", s.revokeTerraformTokens)
			r.Post("/oauth/token", s.terraformToken)
		}
	}
	r.Group(func(r chi.Router) {
		r.Use(s.authenticate(true))
		r.Get("/api/v1/me", s.me)
		if s.Users != nil {
			r.Get("/api/v1/users", s.listUsers)
			r.Post("/api/v1/users", s.createUser)
		}
		r.Get("/api/v1/modules", s.list)
		if s.States != nil {
			r.Get("/api/v1/states", s.stateList)
			r.Get("/api/v1/states/{id}/content", s.managedStateDownload)
			r.Put("/api/v1/states/{id}/content", s.managedStateUpdate)
			r.Delete("/api/v1/states/{id}", s.managedStateDelete)
			r.Delete("/api/v1/states/{id}/purge", s.managedStatePurge)
			r.Post("/api/v1/states/{id}/restore", s.managedStateRestore)
		}
		r.Post("/api/v1/modules", s.publish)
		r.Delete("/api/v1/modules/{namespace}/{name}/{provider}", s.deleteModule)
		r.Get("/api/v1/modules/{namespace}/{name}/{provider}/tags", s.tags)
		r.Put("/api/v1/modules/{namespace}/{name}/{provider}/tags", s.selectTags)
		r.Get("/api/v1/modules/{namespace}/{name}/{provider}/downloads", s.downloadStats)
		r.Get("/api/v1/modules/{namespace}/{name}/{provider}/{version}/documentation", s.documentation)
		if s.Providers != nil && s.ProviderArtifacts != nil && s.ProviderSigningKey != nil {
			r.Get("/api/v1/providers", s.providerList)
			r.Post("/api/v1/providers", s.providerRegister)
			r.Delete("/api/v1/providers/{host}/{namespace}/{name}", s.deleteProvider)
			r.Get("/api/v1/providers/{host}/{namespace}/{name}/tags", s.providerTags)
			r.Post("/api/v1/providers/{host}/{namespace}/{name}/versions", s.providerPublish)
			r.Get("/api/v1/providers/{host}/{namespace}/{name}/{version}/documentation", s.providerDocumentation)
		}
	})
	if s.GitCache != nil {
		r.Handle("/git/*", http.HandlerFunc(s.gitHTTP))
	}
	r.Group(func(r chi.Router) {
		r.Use(s.authenticate(false))
		r.Get("/v1/modules/{namespace}/{name}/{provider}/versions", s.versions)
		r.Get("/v1/modules/{namespace}/{name}/{provider}/{version}/download", s.download)
		if s.Providers != nil && s.ProviderArtifacts != nil && s.ProviderSigningKey != nil {
			r.Get("/v1/providers/{namespace}/{name}/versions", s.providerVersions)
			r.Get("/v1/providers/{namespace}/{name}/{version}/download/{os}/{arch}", s.providerDownload)
			r.Get("/v1/mirror/{host}/{namespace}/{name}/index.json", s.providerMirrorIndex)
			r.Get("/v1/mirror/{host}/{namespace}/{name}/{filename}", s.providerMirrorVersion)
		}
	})
	if s.States != nil {
		s.stateRoutes(r)
	}
	if s.Providers != nil && s.ProviderArtifacts != nil && s.ProviderSigningKey != nil {
		r.Get("/provider-artifacts/{grant}/{filename}", s.providerArtifact)
	}
	if s.StaticDir != "" {
		r.Handle("/*", http.FileServer(http.Dir(s.StaticDir)))
	}
	return r
}

type contextKey struct{}

func (s Server) authenticate(allowSession bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			id, ok := s.authenticateBearer(r, !allowSession)
			if !ok && allowSession && s.Sessions != nil && r.Header.Get("Authorization") == "" {
				id, ok = s.Sessions.Authenticate(r)
				if ok && r.Method != http.MethodGet && r.Method != http.MethodHead && !s.Sessions.SameOrigin(r) {
					writeError(w, http.StatusForbidden, "Invalid request origin")
					return
				}
			}
			if !ok {
				w.Header().Set("WWW-Authenticate", `Bearer`)
				writeError(w, http.StatusUnauthorized, "Authentication required")
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), contextKey{}, id)))
		})
	}
}

func (s Server) authenticateBearer(r *http.Request, allowTerraformToken bool) (auth.Identity, bool) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		return auth.Identity{}, false
	}
	token := strings.TrimPrefix(header, "Bearer ")
	hash := sha256.Sum256([]byte(token))
	id, ok := s.Auth.AuthenticateHash(hash)
	if !ok && len(token) == 43 {
		return s.authenticateUserTokenHash(r.Context(), hash, allowTerraformToken)
	}
	return id, ok
}

func (s Server) authenticateUserTokenHash(ctx context.Context, hash [32]byte, allowTerraformToken bool) (auth.Identity, bool) {
	if s.PersonalTokens != nil {
		if id, err := s.PersonalTokens.FindPersonalToken(ctx, hash); err == nil {
			return id, true
		}
	}
	if allowTerraformToken && s.TerraformAuth != nil {
		if id, err := s.TerraformAuth.FindTerraformToken(ctx, hash); err == nil {
			return id, true
		}
	}
	return auth.Identity{}, false
}

func (s Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.Sessions.SameOrigin(r) {
		writeError(w, 403, "Invalid request origin")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var credentials struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&credentials); err != nil {
		writeError(w, 400, "Invalid request")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(w, 400, "Invalid request")
		return
	}
	if len(credentials.Username) > 128 || len(credentials.Password) > 72 {
		writeError(w, 401, "Invalid username or password")
		return
	}
	err := s.Sessions.Login(w, r, credentials.Username, credentials.Password)
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeError(w, 401, "Invalid username or password")
	case errors.Is(err, auth.ErrRateLimited):
		writeError(w, 429, "Too many sign-in attempts. Try again later.")
	case err != nil:
		writeError(w, 500, "Could not sign in")
	default:
		writeJSON(w, 200, map[string]bool{"ok": true})
	}
}

func (s Server) logout(w http.ResponseWriter, r *http.Request) {
	if !s.Sessions.SameOrigin(r) {
		writeError(w, 403, "Invalid request origin")
		return
	}
	if err := s.Sessions.Logout(w, r); err != nil {
		writeError(w, 500, "Could not sign out")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func identity(r *http.Request) auth.Identity { return r.Context().Value(contextKey{}).(auth.Identity) }
func (s Server) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, struct {
		auth.Identity
		ModuleRegistryHost string `json:"module_registry_host,omitempty"`
	}{identity(r), s.ModuleRegistryHost})
}

func (s Server) list(w http.ResponseWriter, r *http.Request) {
	modules, err := s.Store.Modules(r.Context())
	if err != nil {
		writeError(w, 500, "Could not load modules")
		return
	}
	visible := make([]catalog.Module, 0)
	for _, m := range modules {
		if identity(r).CanRead(m.Namespace) && (len(m.Versions) > 0 || identity(r).CanPublish(m.Namespace)) {
			visible = append(visible, m)
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

func (s Server) publish(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var m catalog.Module
	if err := decoder.Decode(&m); err != nil {
		writeError(w, 400, "Invalid request")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(w, 400, "Invalid request")
		return
	}
	if !identity(r).CanPublish(m.Namespace) {
		writeError(w, 403, "You cannot publish to this namespace")
		return
	}
	if catalog.ValidateModule(m) != nil || len(m.Versions) != 0 || m.Downloads != 0 {
		writeError(w, 400, "Enter a valid namespace, module name, provider, and HTTPS Git URL")
		return
	}
	if s.GitCache != nil {
		_, err := s.Store.Module(r.Context(), m.Namespace, m.Name, m.Provider)
		if err == nil {
			writeError(w, 409, "This module already exists")
			return
		}
		if !errors.Is(err, catalog.ErrNotFound) {
			writeError(w, 500, "Could not register module")
			return
		}
		if err := s.GitCache.Sync(r.Context(), m.Repository); err != nil {
			tagError(w, err)
			return
		}
	}
	if err := s.Store.Register(r.Context(), m); err != nil {
		if errors.Is(err, catalog.ErrConflict) {
			writeError(w, 409, "This module already exists")
			return
		}
		writeError(w, 500, "Could not publish module")
		return
	}
	m.Versions = []catalog.Version{}
	writeJSON(w, 201, m)
}

func (s Server) deleteModule(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	if !identity(r).CanPublish(ns) {
		writeError(w, 403, "You cannot delete modules in this namespace")
		return
	}
	err := s.Store.Delete(r.Context(), ns, chi.URLParam(r, "name"), chi.URLParam(r, "provider"))
	if errors.Is(err, catalog.ErrNotFound) {
		writeError(w, 404, "Module not found")
	} else if err != nil {
		writeError(w, 500, "Could not delete module")
	} else {
		writeJSON(w, 200, map[string]bool{"ok": true})
	}
}

func (s Server) availableTags(r *http.Request) (catalog.Module, []catalog.Tag, error) {
	ns := chi.URLParam(r, "namespace")
	m, err := s.Store.Module(r.Context(), ns, chi.URLParam(r, "name"), chi.URLParam(r, "provider"))
	if err != nil {
		return catalog.Module{}, nil, err
	}
	if s.Git == nil {
		return m, nil, gitsource.ErrFetch
	}
	tags, err := s.Git.Tags(r.Context(), m.Repository)
	if err != nil {
		return m, nil, err
	}
	published, err := s.Store.Selections(r.Context(), m.Namespace, m.Name, m.Provider)
	if err != nil {
		return m, nil, err
	}
	byVersion := make(map[string]catalog.Tag)
	for _, p := range published {
		byVersion[p.Version] = p
	}
	seen := map[string]bool{}
	for i := range tags {
		seen[tags[i].Version] = true
		if previous, ok := byVersion[tags[i].Version]; ok {
			tags[i].Enabled = previous.Enabled
			tags[i].Moved = tags[i].Commit != previous.Commit
			tags[i].Commit = previous.Commit
		}
	}
	for _, p := range published {
		if !seen[p.Version] {
			tags = append(tags, p)
		}
	}
	sort.SliceStable(tags, func(i, j int) bool { return semver.Compare("v"+tags[i].Version, "v"+tags[j].Version) > 0 })
	return m, tags, nil
}

func (s Server) tagAccess(w http.ResponseWriter, r *http.Request) bool {
	if !identity(r).CanPublish(chi.URLParam(r, "namespace")) {
		writeError(w, 403, "You cannot manage versions in this namespace")
		return false
	}
	return true
}

func tagError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, catalog.ErrNotFound):
		writeError(w, 404, "Module not found")
	case errors.Is(err, gitsource.ErrHost):
		writeError(w, 400, "Git host is not allowed. Contact an administrator.")
	case errors.Is(err, gitsource.ErrAmbiguous):
		writeError(w, 409, "Multiple tags map to the same version.")
	default:
		writeError(w, 502, "Could not read Git tags. Check repository access and credentials.")
	}
}

func (s Server) tags(w http.ResponseWriter, r *http.Request) {
	if !s.tagAccess(w, r) {
		return
	}
	_, tags, err := s.availableTags(r)
	if err != nil {
		tagError(w, err)
		return
	}
	if tags == nil {
		tags = []catalog.Tag{}
	}
	writeJSON(w, 200, tags)
}

func (s Server) selectTags(w http.ResponseWriter, r *http.Request) {
	if !s.tagAccess(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var input struct {
		Tags []string `json:"tags"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || input.Tags == nil {
		writeError(w, 400, "Invalid tag selection")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(w, 400, "Invalid tag selection")
		return
	}
	m, tags, err := s.availableTags(r)
	if err != nil {
		tagError(w, err)
		return
	}
	byName := map[string]catalog.Tag{}
	for _, tag := range tags {
		byName[tag.Name] = tag
	}
	selected := make([]catalog.Selection, 0, len(input.Tags))
	seen := map[string]bool{}
	for _, name := range input.Tags {
		tag, ok := byName[name]
		if !ok || seen[name] {
			writeError(w, 400, "Tag selection is invalid or has changed; refresh and try again")
			return
		}
		seen[name] = true
		selected = append(selected, catalog.Selection{Name: tag.Name, Version: tag.Version, Commit: tag.Commit})
	}
	if s.GitCache != nil {
		for _, selection := range selected {
			if err := s.GitCache.EnsureSnapshot(r.Context(), m.Repository, selection.Commit); err != nil {
				if errors.Is(err, gitsource.ErrUnsupportedContent) {
					writeError(w, 400, "Git submodules and content filters such as Git LFS are not supported")
				} else {
					writeError(w, 502, "Could not prepare the published version from the local Git mirror")
				}
				return
			}
		}
	}
	if err := s.Store.Select(r.Context(), m, selected); err != nil {
		if errors.Is(err, catalog.ErrConflict) {
			writeError(w, 409, "A published version points to a different commit")
			return
		}
		if errors.Is(err, catalog.ErrNotFound) {
			writeError(w, 404, "Module not found")
			return
		}
		writeError(w, 500, "Could not update versions")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s Server) versions(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	if !identity(r).CanRead(ns) {
		writeError(w, 404, "Module not found")
		return
	}
	versions, err := s.Store.Versions(r.Context(), ns, chi.URLParam(r, "name"), chi.URLParam(r, "provider"))
	if err != nil {
		writeError(w, 500, "Could not load module versions")
		return
	}
	if len(versions) == 0 {
		writeError(w, 404, "Module not found")
		return
	}
	type version struct {
		Version string `json:"version"`
	}
	items := make([]version, 0, len(versions))
	for _, v := range versions {
		items = append(items, version{v.Version})
	}
	writeJSON(w, 200, map[string]any{"modules": []any{map[string]any{"versions": items}}})
}

func (s Server) download(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	if !identity(r).CanRead(ns) {
		writeError(w, 404, "Module not found")
		return
	}
	if s.GitCache != nil {
		version, err := s.Store.Get(r.Context(), ns, chi.URLParam(r, "name"), chi.URLParam(r, "provider"), chi.URLParam(r, "version"))
		if errors.Is(err, catalog.ErrNotFound) {
			writeError(w, 404, "Module not found")
			return
		}
		if err != nil {
			writeError(w, 500, "Could not load module")
			return
		}
		if _, err := s.GitCache.SnapshotPath(version.Repository, version.Commit); err != nil {
			writeError(w, 503, "Published version is not available in the local Git mirror")
			return
		}
	}
	v, err := s.Store.RecordDownload(r.Context(), ns, chi.URLParam(r, "name"), chi.URLParam(r, "provider"), chi.URLParam(r, "version"))
	if errors.Is(err, catalog.ErrNotFound) {
		writeError(w, 404, "Module not found")
		return
	}
	if err != nil {
		writeError(w, 500, "Could not load module")
		return
	}
	source := catalog.GitSource(v)
	if s.GitCache != nil {
		address := &url.URL{Scheme: "https", Host: s.ModuleRegistryHost, Path: "/git/" + v.Namespace + "/" + v.Name + "/" + v.Provider + "/" + v.Version + ".git"}
		source = "git::" + address.String()
		if v.Subdirectory != "" {
			source += "//" + v.Subdirectory
		}
		source += "?ref=" + v.Commit
	}
	w.Header().Set("X-Terraform-Get", source)
	w.WriteHeader(http.StatusNoContent)
}

func (s Server) downloadStats(w http.ResponseWriter, r *http.Request) {
	ns, name, provider := chi.URLParam(r, "namespace"), chi.URLParam(r, "name"), chi.URLParam(r, "provider")
	if !identity(r).CanRead(ns) {
		writeError(w, 404, "Module not found")
		return
	}
	_, err := s.Store.Module(r.Context(), ns, name, provider)
	if errors.Is(err, catalog.ErrNotFound) {
		writeError(w, 404, "Module not found")
		return
	}
	if err != nil {
		writeError(w, 500, "Could not load module")
		return
	}
	versions, err := s.Store.Versions(r.Context(), ns, name, provider)
	if err != nil {
		writeError(w, 500, "Could not load module versions")
		return
	}
	if len(versions) == 0 && !identity(r).CanPublish(ns) {
		writeError(w, 404, "Module not found")
		return
	}
	version := r.URL.Query().Get("version")
	if version != "" {
		found := false
		for _, v := range versions {
			if v.Version == version {
				found = true
				break
			}
		}
		if !found && identity(r).CanPublish(ns) {
			_, tags, tagErr := s.availableTags(r)
			if tagErr != nil {
				tagError(w, tagErr)
				return
			}
			for _, tag := range tags {
				if tag.Version == version {
					found = true
					break
				}
			}
		}
		if !found {
			writeError(w, 404, "Version not found")
			return
		}
	}
	stats, err := s.Store.DownloadStats(r.Context(), ns, name, provider, version)
	if err != nil {
		writeError(w, 500, "Could not load download statistics")
		return
	}
	writeJSON(w, 200, stats)
}

func (s Server) documentation(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 24*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	ns, name, provider, version := chi.URLParam(r, "namespace"), chi.URLParam(r, "name"), chi.URLParam(r, "provider"), chi.URLParam(r, "version")
	if !identity(r).CanRead(ns) || !catalog.ValidVersion(version) {
		writeError(w, 404, "Version not found")
		return
	}
	v, err := s.Store.Get(r.Context(), ns, name, provider, version)
	if errors.Is(err, catalog.ErrNotFound) && identity(r).CanPublish(ns) {
		module, tags, tagErr := s.availableTags(r)
		if tagErr != nil {
			tagError(w, tagErr)
			return
		}
		for _, tag := range tags {
			if tag.Version == version {
				v = catalog.Version{Repository: module.Repository, Commit: tag.Commit}
				err = nil
				break
			}
		}
	}
	if errors.Is(err, catalog.ErrNotFound) {
		writeError(w, 404, "Version not found")
		return
	}
	if err != nil {
		writeError(w, 500, "Could not load module")
		return
	}
	files, ok := s.Git.(interface {
		Files(context.Context, string, string, string) (map[string][]byte, error)
	})
	if !ok {
		writeError(w, 502, "Module documentation is unavailable")
		return
	}
	content, err := files.Files(r.Context(), v.Repository, v.Commit, v.Subdirectory)
	if err != nil {
		writeError(w, 502, "Could not read module documentation. Check repository access and the pinned commit.")
		return
	}
	writeJSON(w, 200, moduledocs.Parse(content))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
