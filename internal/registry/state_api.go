package registry

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/asensionacher/tfplatform/internal/tfstate"
	"github.com/go-chi/chi/v5"
)

func (s Server) stateRoutes(r chi.Router) {
	r.Route("/tfe/v2", func(r chi.Router) {
		r.Use(s.authenticate(false))
		r.Get("/ping", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("TFP-API-Version", "2.0")
			w.WriteHeader(http.StatusNoContent)
		})
		r.Get("/organizations/{namespace}/entitlement-set", s.stateEntitlements)
		r.Get("/organizations/{namespace}/workspaces", s.stateWorkspaces)
		r.Post("/organizations/{namespace}/workspaces", s.stateCreateWorkspace)
		r.Get("/organizations/{namespace}/workspaces/{name}", s.stateWorkspace)
		r.Get("/workspaces/{id}", s.stateWorkspaceByID)
		r.Post("/workspaces/{id}/actions/{action}", s.stateLock)
		r.Get("/workspaces/{id}/current-state-version", s.stateCurrent)
		r.Post("/workspaces/{id}/state-versions", s.stateSave)
		r.Get("/workspaces/{id}/state/{version}", s.stateDownload)
	})
}

func stateJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/vnd.api+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func stateError(w http.ResponseWriter, status int, message string) {
	stateJSON(w, status, map[string]any{"errors": []any{map[string]string{"status": fmt.Sprint(status), "detail": message}}})
}

func stateObject(kind, id string, attributes any) map[string]any {
	return map[string]any{"type": kind, "id": id, "attributes": attributes}
}

func stateWorkspaceObject(w tfstate.Workspace) map[string]any {
	return stateObject("workspaces", w.ID, map[string]any{
		"name": w.Name, "execution-mode": "local", "operations": false,
		"terraform-version": "latest", "locked": w.Locked,
	})
}

func (s Server) stateList(w http.ResponseWriter, r *http.Request) {
	items, err := s.States.List(r.Context(), identity(r).Namespace)
	if err != nil {
		writeError(w, 500, "Could not load states")
		return
	}
	if identity(r).Role == "admin" || identity(r).Role == "publisher" {
		deleted, err := s.States.ListDeleted(r.Context(), identity(r).Namespace)
		if err != nil {
			writeError(w, 500, "Could not load states")
			return
		}
		items = append(items, deleted...)
	}
	writeJSON(w, 200, items)
}

func (s Server) stateEntitlements(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	if !tfstate.ValidName(ns) || !identity(r).CanRead(ns) {
		stateError(w, 404, "Organization not found")
		return
	}
	stateJSON(w, 200, map[string]any{"data": stateObject("entitlement-sets", ns, map[string]any{"operations": false})})
}

func (s Server) stateWorkspaces(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	if !tfstate.ValidName(ns) || !identity(r).CanRead(ns) {
		stateError(w, 404, "Organization not found")
		return
	}
	items, err := s.States.List(r.Context(), ns)
	if err != nil {
		stateError(w, 500, "Could not load workspaces")
		return
	}
	data := []any{}
	search := r.URL.Query().Get("search[name]")
	for _, item := range items {
		if strings.Contains(item.Name, search) {
			data = append(data, stateWorkspaceObject(item))
		}
	}
	stateJSON(w, 200, map[string]any{"data": data, "meta": map[string]any{"pagination": map[string]int{
		"current-page": 1, "total-pages": 1, "total-count": len(data), "page-size": len(data),
	}}})
}

func (s Server) stateCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	if !tfstate.ValidName(ns) || !identity(r).CanPublish(ns) {
		stateError(w, 404, "Organization not found")
		return
	}
	var body struct {
		Data struct {
			Type       string `json:"type"`
			Attributes struct {
				Name string `json:"name"`
			} `json:"attributes"`
		} `json:"data"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Data.Type != "workspaces" || !tfstate.ValidName(body.Data.Attributes.Name) {
		stateError(w, 400, "Invalid workspace name")
		return
	}
	item, err := s.States.Create(r.Context(), ns, body.Data.Attributes.Name)
	if err != nil {
		if errors.Is(err, tfstate.ErrNotFound) {
			stateError(w, 409, "A deleted workspace with this name must be restored first")
			return
		}
		stateError(w, 500, "Could not create workspace")
		return
	}
	stateJSON(w, 201, map[string]any{"data": stateWorkspaceObject(item)})
}

func (s Server) stateWorkspace(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	if !identity(r).CanRead(ns) {
		stateError(w, 404, "Workspace not found")
		return
	}
	item, err := s.States.Get(r.Context(), ns, chi.URLParam(r, "name"))
	if err != nil {
		s.stateStoreError(w, err)
		return
	}
	stateJSON(w, 200, map[string]any{"data": stateWorkspaceObject(item)})
}

func (s Server) stateAuthorizedWorkspace(w http.ResponseWriter, r *http.Request, write bool) (tfstate.Workspace, bool) {
	item, err := s.States.GetID(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		s.stateStoreError(w, err)
		return tfstate.Workspace{}, false
	}
	if !identity(r).CanRead(item.Namespace) || (write && !identity(r).CanPublish(item.Namespace)) {
		stateError(w, 404, "Workspace not found")
		return tfstate.Workspace{}, false
	}
	return item, true
}

func (s Server) stateWorkspaceByID(w http.ResponseWriter, r *http.Request) {
	item, ok := s.stateAuthorizedWorkspace(w, r, false)
	if ok {
		stateJSON(w, 200, map[string]any{"data": stateWorkspaceObject(item)})
	}
}

func (s Server) stateStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, tfstate.ErrNotFound):
		stateError(w, 404, "Workspace or state not found")
	case errors.Is(err, tfstate.ErrLocked):
		stateError(w, 409, "Workspace is locked or the lock is not owned by this token")
	case errors.Is(err, tfstate.ErrConflict):
		stateError(w, 409, "State lineage or serial conflicts with the current state")
	case errors.Is(err, tfstate.ErrInvalid):
		stateError(w, 422, "Invalid state")
	default:
		stateError(w, 500, "State operation failed")
	}
}

func stateTokenHash(r *http.Request) [32]byte {
	return sha256.Sum256([]byte(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
}

func (s Server) stateLock(w http.ResponseWriter, r *http.Request) {
	item, ok := s.stateAuthorizedWorkspace(w, r, true)
	if !ok {
		return
	}
	var err error
	switch chi.URLParam(r, "action") {
	case "lock":
		item, err = s.States.Lock(r.Context(), item.ID, stateTokenHash(r))
	case "unlock":
		item, err = s.States.Unlock(r.Context(), item.ID, stateTokenHash(r), false)
	case "force-unlock":
		item, err = s.States.Unlock(r.Context(), item.ID, stateTokenHash(r), true)
	default:
		stateError(w, 404, "Action not found")
		return
	}
	if err != nil {
		s.stateStoreError(w, err)
		return
	}
	stateJSON(w, 200, map[string]any{"data": stateWorkspaceObject(item)})
}

func (s Server) stateCurrent(w http.ResponseWriter, r *http.Request) {
	item, ok := s.stateAuthorizedWorkspace(w, r, false)
	if !ok {
		return
	}
	v, err := s.States.Current(r.Context(), item.ID)
	if err != nil {
		s.stateStoreError(w, err)
		return
	}
	address := url.URL{Scheme: "https", Host: s.ModuleRegistryHost, Path: "/tfe/v2/workspaces/" + item.ID + "/state/" + v.ID}
	stateJSON(w, 200, map[string]any{"data": stateObject("state-versions", v.ID, map[string]any{
		"serial": v.Serial, "status": "finalized", "hosted-state-download-url": address.String(),
	})})
}

func (s Server) stateDownload(w http.ResponseWriter, r *http.Request) {
	item, ok := s.stateAuthorizedWorkspace(w, r, false)
	if !ok {
		return
	}
	v, err := s.States.Version(r.Context(), item.ID, chi.URLParam(r, "version"))
	if err != nil {
		s.stateStoreError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(v.Contents)
}

func (s Server) stateSave(w http.ResponseWriter, r *http.Request) {
	item, ok := s.stateAuthorizedWorkspace(w, r, true)
	if !ok {
		return
	}
	var input struct {
		Data struct {
			Type       string `json:"type"`
			Attributes struct {
				Lineage string `json:"lineage"`
				Serial  *int64 `json:"serial"`
				MD5     string `json:"md5"`
				State   string `json:"state"`
				Force   bool   `json:"force"`
			} `json:"attributes"`
		} `json:"data"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 24<<20)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&input); err != nil || decoder.Decode(&struct{}{}) != io.EOF || input.Data.Type != "state-versions" {
		stateError(w, 400, "Invalid state request")
		return
	}
	a := input.Data.Attributes
	if a.State == "" {
		stateError(w, 422, "param is missing or the value is empty: state")
		return
	}
	content, err := base64.StdEncoding.DecodeString(a.State)
	if err != nil || a.Serial == nil {
		stateError(w, 422, "Invalid state")
		return
	}
	client := "unknown"
	if strings.HasPrefix(r.UserAgent(), "OpenTofu/") {
		client = "opentofu"
	} else if r.UserAgent() == "go-tfe" {
		client = "terraform-compatible"
	}
	v, err := s.States.Save(r.Context(), item.ID, stateTokenHash(r), tfstate.Version{
		Lineage: a.Lineage, Serial: *a.Serial, MD5: a.MD5, Contents: content, Client: client,
	}, a.Force, identity(r).Username)
	if err != nil {
		s.stateStoreError(w, err)
		return
	}
	stateJSON(w, 201, map[string]any{"data": stateObject("state-versions", v.ID, map[string]any{"serial": v.Serial, "status": "finalized"})})
}
