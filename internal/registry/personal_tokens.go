package registry

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/asensionacher/tfplatform/internal/auth"
	"github.com/go-chi/chi/v5"
)

func (s Server) personalTokenSession(w http.ResponseWriter, r *http.Request) (auth.Identity, bool) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	if r.Method != http.MethodGet && !s.Sessions.SameOrigin(r) {
		writeError(w, http.StatusForbidden, "Invalid request origin")
		return auth.Identity{}, false
	}
	if r.Header.Get("Authorization") != "" {
		writeError(w, http.StatusUnauthorized, "A browser session is required")
		return auth.Identity{}, false
	}
	id, ok := s.Sessions.Authenticate(r)
	if !ok || id.Username == "" {
		writeError(w, http.StatusUnauthorized, "A browser session is required")
		return auth.Identity{}, false
	}
	return id, true
}

func (s Server) listPersonalTokens(w http.ResponseWriter, r *http.Request) {
	id, ok := s.personalTokenSession(w, r)
	if !ok {
		return
	}
	tokens, err := s.PersonalTokens.ListPersonalTokens(r.Context(), id.Username)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not load tokens")
		return
	}
	writeJSON(w, http.StatusOK, tokens)
}

func (s Server) createPersonalToken(w http.ResponseWriter, r *http.Request) {
	id, ok := s.personalTokenSession(w, r)
	if !ok {
		return
	}
	var input struct {
		Name string `json:"name"`
		Days *int   `json:"expires_in_days"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeError(w, http.StatusBadRequest, "Invalid token request")
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	days := 30
	if input.Days != nil {
		days = *input.Days
	}
	if len(input.Name) == 0 || len(input.Name) > 64 || strings.ContainsFunc(input.Name, unicode.IsControl) || days < 1 || days > 365 {
		writeError(w, http.StatusBadRequest, "Provide a token name and an expiration between 1 and 365 days")
		return
	}
	secret, hash, err := terraformSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not create token")
		return
	}
	tokenID, _, err := terraformSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not create token")
		return
	}
	token, err := s.PersonalTokens.CreatePersonalToken(r.Context(), tokenID, hash, id.Username, input.Name, time.Now().Add(time.Duration(days)*24*time.Hour))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not create token")
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		auth.PersonalToken
		Token string `json:"token"`
	}{token, secret})
}

func (s Server) revokePersonalToken(w http.ResponseWriter, r *http.Request) {
	id, ok := s.personalTokenSession(w, r)
	if !ok {
		return
	}
	err := s.PersonalTokens.RevokePersonalToken(r.Context(), id.Username, chi.URLParam(r, "id"))
	switch {
	case errors.Is(err, auth.ErrTokenNotFound):
		writeError(w, http.StatusNotFound, "Token not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "Could not revoke token")
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}
