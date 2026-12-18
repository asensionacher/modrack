package registry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/asensionacher/tfplatform/internal/catalog"
	"github.com/asensionacher/tfplatform/internal/gitsource"
	"github.com/asensionacher/tfplatform/internal/provider"
	"github.com/go-chi/chi/v5"
)

func providerVersionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, gitsource.ErrHost):
		writeError(w, 400, "Git host is not allowed. Contact an administrator.")
	case errors.Is(err, gitsource.ErrAmbiguous):
		writeError(w, 409, "Multiple repository entries correspond to the same version.")
	default:
		writeError(w, 502, "Could not read repository versions. Check repository access and credentials.")
	}
}

func (s Server) providerDocumentation(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	if !identity(r).CanRead(ns) {
		writeError(w, 404, "Provider not found")
		return
	}
	item, err := s.Providers.Get(r.Context(), chi.URLParam(r, "host"), ns, chi.URLParam(r, "name"))
	if err != nil {
		writeError(w, 404, "Provider not found")
		return
	}
	versions, err := s.Providers.Versions(r.Context(), item.Host, item.Namespace, item.Name)
	if err != nil {
		writeError(w, 500, "Could not load versions")
		return
	}
	version := chi.URLParam(r, "version")
	commit := ""
	for _, v := range versions {
		if v.Version == version {
			commit = v.Commit
			break
		}
	}
	if commit == "" && identity(r).CanPublish(ns) && s.Git != nil {
		tags, err := s.Git.Tags(r.Context(), item.Repository)
		if err != nil {
			providerVersionError(w, err)
			return
		}
		for _, tag := range tags {
			if tag.Version == version {
				commit = tag.Commit
				break
			}
		}
	}
	if commit == "" {
		writeError(w, 404, "Version not found")
		return
	}
	reader, ok := s.GitCache.(interface {
		ProviderDocs(context.Context, string, string, string) (map[string]string, error)
	})
	if !ok {
		writeError(w, 503, "Provider documentation is unavailable")
		return
	}
	docs, err := reader.ProviderDocs(r.Context(), item.Repository, commit, item.DocumentationDir)
	if err != nil {
		writeError(w, 502, "Could not read provider documentation from the local Git mirror")
		return
	}
	writeJSON(w, 200, docs)
}

func (s Server) providerList(w http.ResponseWriter, r *http.Request) {
	items, err := s.Providers.List(r.Context())
	if err != nil {
		writeError(w, 500, "Could not load providers")
		return
	}
	visible := make([]provider.Provider, 0)
	for _, item := range items {
		if identity(r).CanRead(item.Namespace) && (len(item.Versions) > 0 || identity(r).CanPublish(item.Namespace)) {
			visible = append(visible, item)
		}
	}
	writeJSON(w, 200, visible)
}

func (s Server) providerRegister(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var item provider.Provider
	if err := decoder.Decode(&item); err != nil {
		writeError(w, 400, "Invalid provider")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF || provider.ValidateProvider(item) != nil {
		writeError(w, 400, "Enter a valid source hostname, namespace, provider name, HTTPS Git URL, and relative documentation folder")
		return
	}
	if !identity(r).CanPublish(item.Namespace) {
		writeError(w, 403, "You cannot publish to this namespace")
		return
	}
	if s.GitCache == nil {
		writeError(w, 503, "Git mirror is unavailable")
		return
	}
	if _, err := s.Providers.Get(r.Context(), item.Host, item.Namespace, item.Name); err == nil {
		writeError(w, 409, "This provider already exists")
		return
	} else if !errors.Is(err, provider.ErrNotFound) {
		writeError(w, 500, "Could not register provider")
		return
	}
	if err := s.GitCache.Sync(r.Context(), item.Repository); err != nil {
		providerVersionError(w, err)
		return
	}
	if err := s.Providers.Register(r.Context(), item); err != nil {
		if errors.Is(err, provider.ErrConflict) {
			writeError(w, 409, "This provider already exists")
		} else {
			writeError(w, 500, "Could not register provider")
		}
		return
	}
	if item.DocumentationDir == "" {
		item.DocumentationDir = "docs"
	}
	item.Versions = []provider.Version{}
	writeJSON(w, 201, item)
}

func (s Server) deleteProvider(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	if !identity(r).CanPublish(ns) {
		writeError(w, 403, "You cannot delete providers in this namespace")
		return
	}
	err := s.Providers.Delete(r.Context(), chi.URLParam(r, "host"), ns, chi.URLParam(r, "name"))
	if errors.Is(err, provider.ErrNotFound) {
		writeError(w, 404, "Provider not found")
	} else if err != nil {
		writeError(w, 500, "Could not delete provider")
	} else {
		writeJSON(w, 200, map[string]bool{"ok": true})
	}
}

func (s Server) providerForPublisher(w http.ResponseWriter, r *http.Request) (provider.Provider, bool) {
	ns := chi.URLParam(r, "namespace")
	if !identity(r).CanPublish(ns) {
		writeError(w, 403, "You cannot manage versions in this namespace")
		return provider.Provider{}, false
	}
	item, err := s.Providers.Get(r.Context(), chi.URLParam(r, "host"), ns, chi.URLParam(r, "name"))
	if errors.Is(err, provider.ErrNotFound) {
		writeError(w, 404, "Provider not found")
		return provider.Provider{}, false
	}
	if err != nil {
		writeError(w, 500, "Could not load provider")
		return provider.Provider{}, false
	}
	return item, true
}

func (s Server) providerTags(w http.ResponseWriter, r *http.Request) {
	item, ok := s.providerForPublisher(w, r)
	if !ok {
		return
	}
	if s.Git == nil {
		writeError(w, 503, "Git mirror is unavailable")
		return
	}
	tags, err := s.Git.Tags(r.Context(), item.Repository)
	if err != nil {
		providerVersionError(w, err)
		return
	}
	published, err := s.Providers.Versions(r.Context(), item.Host, item.Namespace, item.Name)
	if err != nil {
		writeError(w, 500, "Could not load versions")
		return
	}
	byVersion := make(map[string]provider.Version)
	for _, v := range published {
		byVersion[v.Version] = v
	}
	seen := map[string]bool{}
	for i := range tags {
		seen[tags[i].Version] = true
		if v, ok := byVersion[tags[i].Version]; ok {
			tags[i].Enabled = true
			tags[i].Moved = tags[i].Commit != v.Commit
			tags[i].Commit = v.Commit
		}
	}
	for _, v := range published {
		if !seen[v.Version] {
			tags = append(tags, catalog.Tag{Name: v.Tag, Version: v.Version, Commit: v.Commit, Enabled: true, Missing: true})
		}
	}
	if tags == nil {
		tags = []catalog.Tag{}
	}
	writeJSON(w, 200, tags)
}

func (s Server) providerPublish(w http.ResponseWriter, r *http.Request) {
	item, ok := s.providerForPublisher(w, r)
	if !ok {
		return
	}
	if s.Git == nil || s.GitCache == nil {
		writeError(w, 503, "Git mirror is unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2<<30)
	multipart, err := r.MultipartReader()
	if err != nil {
		writeError(w, 400, "Expected a multipart upload")
		return
	}
	part, err := multipart.NextPart()
	if err != nil || part.FormName() != "metadata" || part.FileName() != "" {
		writeError(w, 400, "Version metadata must be the first part")
		return
	}
	data, err := io.ReadAll(io.LimitReader(part, 8193))
	part.Close()
	if err != nil || len(data) > 8192 {
		writeError(w, 400, "Invalid version metadata")
		return
	}
	var input struct {
		Tag       string   `json:"tag"`
		Protocols []string `json:"protocols"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeError(w, 400, "Invalid version metadata")
		return
	}
	tags, err := s.Git.Tags(r.Context(), item.Repository)
	if err != nil {
		providerVersionError(w, err)
		return
	}
	var selected catalog.Tag
	for _, tag := range tags {
		if tag.Name == input.Tag {
			selected = tag
			break
		}
	}
	if selected.Name == "" {
		writeError(w, 400, "Version is unavailable; refresh and try again")
		return
	}
	versions, err := s.Providers.Versions(r.Context(), item.Host, item.Namespace, item.Name)
	if err != nil {
		writeError(w, 500, "Could not load versions")
		return
	}
	for _, existing := range versions {
		if existing.Version == selected.Version {
			writeError(w, 409, "Published versions cannot be replaced")
			return
		}
	}
	v := provider.Version{Version: selected.Version, Tag: selected.Name, Commit: selected.Commit, Protocols: input.Protocols}
	if err := s.GitCache.EnsureSnapshot(r.Context(), item.Repository, v.Commit); err != nil {
		writeError(w, 502, "Could not prepare the selected version")
		return
	}
	seen := map[string]bool{}
	for {
		part, err := multipart.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil || part.FormName() != "files" || part.FileName() == "" || len(v.Platforms) >= 32 {
			writeError(w, 400, "Invalid provider package upload")
			return
		}
		filename := part.FileName()
		prefix := "terraform-provider-" + item.Name + "_" + v.Version + "_"
		if !strings.HasPrefix(filename, prefix) || !strings.HasSuffix(filename, ".zip") {
			part.Close()
			writeError(w, 400, "Package filename does not match the provider and version")
			return
		}
		platform := strings.Split(strings.TrimSuffix(strings.TrimPrefix(filename, prefix), ".zip"), "_")
		if len(platform) != 2 || seen[platform[0]+"/"+platform[1]] {
			part.Close()
			writeError(w, 400, "Each package needs a unique operating system and architecture")
			return
		}
		pkg := provider.Package{OS: platform[0], Arch: platform[1], Filename: filename, SHA256: strings.Repeat("0", 64)}
		probe := v
		probe.Platforms = []provider.Package{pkg}
		if provider.ValidateVersion(item.Name, probe) != nil {
			part.Close()
			writeError(w, 400, "Invalid provider protocol or platform")
			return
		}
		pkg.SHA256, err = s.ProviderArtifacts.Save(r.Context(), part, item.Name, v.Version, pkg.OS)
		part.Close()
		if err != nil {
			writeError(w, 400, "Invalid or oversized provider ZIP")
			return
		}
		seen[pkg.OS+"/"+pkg.Arch] = true
		v.Platforms = append(v.Platforms, pkg)
	}
	if provider.ValidateVersion(item.Name, v) != nil {
		writeError(w, 400, "Choose at least one ZIP and valid protocol versions")
		return
	}
	if err := s.Providers.Publish(r.Context(), item, v); err != nil {
		if errors.Is(err, provider.ErrConflict) {
			writeError(w, 409, "Published versions cannot be replaced")
		} else if errors.Is(err, provider.ErrNotFound) {
			writeError(w, 404, "Provider not found")
		} else {
			writeError(w, 500, "Could not publish provider version")
		}
		return
	}
	writeJSON(w, 201, v)
}
