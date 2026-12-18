package registry

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/asensionacher/tfplatform/internal/provider"
	"github.com/go-chi/chi/v5"
)

type providerGrant struct {
	Host      string `json:"h"`
	Namespace string `json:"n"`
	Name      string `json:"p"`
	Version   string `json:"v"`
	Filename  string `json:"f"`
	TokenHash string `json:"t"`
	Expires   int64  `json:"e"`
	GrantID   int64  `json:"i"`
}

func (s Server) grantURL(r *http.Request, item provider.Provider, v provider.Version, filename string) string {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	tokenHash := sha256.Sum256([]byte(token))
	grant := providerGrant{Host: item.Host, Namespace: item.Namespace, Name: item.Name, Version: v.Version,
		Filename: filename, TokenHash: hex.EncodeToString(tokenHash[:]), Expires: time.Now().Add(5 * time.Minute).Unix(), GrantID: v.GrantID}
	encoded, _ := json.Marshal(grant)
	payload := base64.RawURLEncoding.EncodeToString(encoded)
	mac := hmac.New(sha256.New, s.ProviderGrantKey[:])
	mac.Write([]byte(payload))
	signed := payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	address := url.URL{Scheme: "https", Host: s.ModuleRegistryHost, Path: "/provider-artifacts/" + signed + "/" + filename}
	return address.String()
}

func (s Server) providerArtifact(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	raw := chi.URLParam(r, "grant")
	parts := strings.Split(raw, ".")
	if len(parts) != 2 || len(raw) > 2048 {
		http.NotFound(w, r)
		return
	}
	mac := hmac.New(sha256.New, s.ProviderGrantKey[:])
	mac.Write([]byte(parts[0]))
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		http.NotFound(w, r)
		return
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[0])
	var grant providerGrant
	if err != nil || json.Unmarshal(data, &grant) != nil || grant.Expires <= time.Now().Unix() ||
		grant.Filename != chi.URLParam(r, "filename") {
		http.NotFound(w, r)
		return
	}
	hashBytes, err := hex.DecodeString(grant.TokenHash)
	if err != nil || len(hashBytes) != sha256.Size {
		http.NotFound(w, r)
		return
	}
	var hash [32]byte
	copy(hash[:], hashBytes)
	id, ok := s.Auth.AuthenticateHash(hash)
	if !ok && s.TerraformAuth != nil {
		id, err = s.TerraformAuth.FindTerraformToken(r.Context(), hash)
		ok = err == nil
	}
	if !ok || !id.CanRead(grant.Namespace) {
		http.NotFound(w, r)
		return
	}
	versions, err := s.Providers.Versions(r.Context(), grant.Host, grant.Namespace, grant.Name)
	if err != nil {
		http.Error(w, "Could not load provider", 500)
		return
	}
	for _, v := range versions {
		if v.Version != grant.Version || grant.GrantID == 0 || v.GrantID != grant.GrantID {
			continue
		}
		if grant.Filename == "SHA256SUMS" || grant.Filename == "SHA256SUMS.sig" {
			checksums := checksumFile(v)
			if grant.Filename == "SHA256SUMS.sig" {
				checksums, err = s.ProviderSigningKey.Sign(checksums)
				if err != nil {
					http.Error(w, "Could not sign checksums", 500)
					return
				}
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(checksums)
			return
		}
		for _, pkg := range v.Platforms {
			if pkg.Filename != grant.Filename {
				continue
			}
			file, err := s.ProviderArtifacts.Open(pkg.SHA256)
			if err != nil {
				http.Error(w, "Provider package is unavailable", 503)
				return
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil {
				http.Error(w, "Provider package is unavailable", 503)
				return
			}
			w.Header().Set("Content-Type", "application/zip")
			http.ServeContent(w, r, pkg.Filename, info.ModTime(), file)
			return
		}
	}
	http.NotFound(w, r)
}

func checksumFile(v provider.Version) []byte {
	packages := append([]provider.Package(nil), v.Platforms...)
	sort.Slice(packages, func(i, j int) bool { return packages[i].Filename < packages[j].Filename })
	var output strings.Builder
	for _, pkg := range packages {
		fmt.Fprintf(&output, "%s  %s\n", pkg.SHA256, pkg.Filename)
	}
	return []byte(output.String())
}

func (s Server) providerProtocolVersions(w http.ResponseWriter, r *http.Request, host string) (provider.Provider, []provider.Version, bool) {
	ns, name := chi.URLParam(r, "namespace"), chi.URLParam(r, "name")
	if !identity(r).CanRead(ns) {
		http.NotFound(w, r)
		return provider.Provider{}, nil, false
	}
	item, err := s.Providers.Get(r.Context(), host, ns, name)
	if err != nil {
		http.NotFound(w, r)
		return provider.Provider{}, nil, false
	}
	versions, err := s.Providers.Versions(r.Context(), host, ns, name)
	if err != nil {
		http.Error(w, "Could not load provider", 500)
		return provider.Provider{}, nil, false
	}
	if len(versions) == 0 {
		http.NotFound(w, r)
		return provider.Provider{}, nil, false
	}
	return item, versions, true
}

func (s Server) providerVersions(w http.ResponseWriter, r *http.Request) {
	_, versions, ok := s.providerProtocolVersions(w, r, s.ModuleRegistryHost)
	if !ok {
		return
	}
	result := make([]any, 0, len(versions))
	for _, v := range versions {
		platforms := make([]any, 0, len(v.Platforms))
		for _, p := range v.Platforms {
			platforms = append(platforms, map[string]string{"os": p.OS, "arch": p.Arch})
		}
		result = append(result, map[string]any{"version": v.Version, "protocols": v.Protocols, "platforms": platforms})
	}
	writeJSON(w, 200, map[string]any{"versions": result})
}

func (s Server) providerDownload(w http.ResponseWriter, r *http.Request) {
	item, versions, ok := s.providerProtocolVersions(w, r, s.ModuleRegistryHost)
	if !ok {
		return
	}
	for _, v := range versions {
		if v.Version != chi.URLParam(r, "version") {
			continue
		}
		for _, pkg := range v.Platforms {
			if pkg.OS != chi.URLParam(r, "os") || pkg.Arch != chi.URLParam(r, "arch") {
				continue
			}
			public, err := s.ProviderSigningKey.PublicKey()
			if err != nil {
				http.Error(w, "Could not load signing key", 500)
				return
			}
			fingerprint := s.ProviderSigningKey.Fingerprint()
			writeJSON(w, 200, map[string]any{
				"protocols": v.Protocols, "os": pkg.OS, "arch": pkg.Arch, "filename": pkg.Filename,
				"download_url": s.grantURL(r, item, v, pkg.Filename), "shasum": pkg.SHA256,
				"shasums_url":           s.grantURL(r, item, v, "SHA256SUMS"),
				"shasums_signature_url": s.grantURL(r, item, v, "SHA256SUMS.sig"),
				"signing_keys": map[string]any{"gpg_public_keys": []any{map[string]string{
					"key_id": fingerprint[len(fingerprint)-16:], "ascii_armor": public,
				}}},
			})
			return
		}
	}
	http.NotFound(w, r)
}

func (s Server) providerMirrorIndex(w http.ResponseWriter, r *http.Request) {
	_, versions, ok := s.providerProtocolVersions(w, r, chi.URLParam(r, "host"))
	if !ok {
		return
	}
	items := make(map[string]any, len(versions))
	for _, v := range versions {
		items[v.Version] = map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"versions": items})
}

func (s Server) providerMirrorVersion(w http.ResponseWriter, r *http.Request) {
	filename := chi.URLParam(r, "filename")
	if !strings.HasSuffix(filename, ".json") {
		http.NotFound(w, r)
		return
	}
	version := strings.TrimSuffix(filename, ".json")
	item, versions, ok := s.providerProtocolVersions(w, r, chi.URLParam(r, "host"))
	if !ok {
		return
	}
	for _, v := range versions {
		if v.Version != version {
			continue
		}
		archives := make(map[string]any, len(v.Platforms))
		for _, pkg := range v.Platforms {
			archives[pkg.OS+"_"+pkg.Arch] = map[string]any{
				"url": s.grantURL(r, item, v, pkg.Filename), "hashes": []string{"zh:" + pkg.SHA256},
			}
		}
		writeJSON(w, 200, map[string]any{"archives": archives})
		return
	}
	http.NotFound(w, r)
}
