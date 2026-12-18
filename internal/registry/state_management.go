package registry

import (
	"errors"
	"io"
	"net/http"

	"github.com/asensionacher/tfplatform/internal/tfstate"
	"github.com/go-chi/chi/v5"
)

func (s Server) managedState(w http.ResponseWriter, r *http.Request) (tfstate.Workspace, bool) {
	item, err := s.States.GetManaged(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, tfstate.ErrNotFound) || (err == nil && !identity(r).CanPublish(item.Namespace)) {
		writeError(w, http.StatusNotFound, "Workspace not found")
		return tfstate.Workspace{}, false
	}
	if err != nil {
		writeError(w, 500, "State operation failed")
		return tfstate.Workspace{}, false
	}
	return item, true
}

func managedStateError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, tfstate.ErrNotFound):
		writeError(w, 404, "Workspace or state not found")
	case errors.Is(err, tfstate.ErrLocked):
		writeError(w, 409, "Workspace is locked; wait for the current operation to finish")
	case errors.Is(err, tfstate.ErrConflict):
		writeError(w, 409, "State changed, destination already exists, or lineage/serial is invalid. Refresh and try again.")
	case errors.Is(err, tfstate.ErrInvalid):
		writeError(w, 422, "Invalid state or workspace name")
	default:
		writeError(w, 500, "State operation failed")
	}
}

func (s Server) managedStateDownload(w http.ResponseWriter, r *http.Request) {
	item, ok := s.managedState(w, r)
	if !ok {
		return
	}
	v, err := s.States.Current(r.Context(), item.ID)
	if err != nil {
		managedStateError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="`+item.Name+`.tfstate"`)
	w.Header().Set("X-State-Version", v.ID)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(v.Contents)
}

func (s Server) managedStateUpdate(w http.ResponseWriter, r *http.Request) {
	item, ok := s.managedState(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, tfstate.MaxStateBytes)
	content, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, 413, "State exceeds the size limit")
		return
	}
	updated, err := s.States.PutManaged(r.Context(), item.ID, r.Header.Get("X-State-Version"), content)
	if err != nil {
		managedStateError(w, err)
		return
	}
	writeJSON(w, 200, updated)
}

func (s Server) managedStateDelete(w http.ResponseWriter, r *http.Request) {
	s.managedStateSetDeleted(w, r, true)
}

func (s Server) managedStateRestore(w http.ResponseWriter, r *http.Request) {
	s.managedStateSetDeleted(w, r, false)
}

func (s Server) managedStatePurge(w http.ResponseWriter, r *http.Request) {
	item, ok := s.managedState(w, r)
	if !ok {
		return
	}
	if err := s.States.Purge(r.Context(), item.ID); err != nil {
		if errors.Is(err, tfstate.ErrConflict) {
			writeError(w, 409, "Only deleted workspaces can be permanently deleted")
			return
		}
		managedStateError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"purged": true})
}

func (s Server) managedStateSetDeleted(w http.ResponseWriter, r *http.Request, deleted bool) {
	item, ok := s.managedState(w, r)
	if !ok {
		return
	}
	if err := s.States.SetDeleted(r.Context(), item.ID, deleted); err != nil {
		managedStateError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"deleted": deleted})
}
