package registry

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/asensionacher/tfplatform/internal/auth"
)

func canManageUsers(r *http.Request) bool {
	id := identity(r)
	return id.Role == "admin" && id.Namespace == "*"
}

func (s Server) listUsers(w http.ResponseWriter, r *http.Request) {
	if !canManageUsers(r) {
		writeError(w, http.StatusForbidden, "Only global administrators can manage users")
		return
	}
	users, err := s.Users.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not load users")
		return
	}
	writeJSON(w, http.StatusOK, users)
}

func (s Server) createUser(w http.ResponseWriter, r *http.Request) {
	if !canManageUsers(r) {
		writeError(w, http.StatusForbidden, "Only global administrators can manage users")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var input struct {
		Username  string `json:"username"`
		Password  string `json:"password"`
		Role      string `json:"role"`
		Namespace string `json:"namespace"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "Invalid request")
		return
	}
	user := auth.Identity{Username: input.Username, Role: input.Role, Namespace: input.Namespace}
	if err := auth.ValidateUser(user, input.Password); err != nil {
		writeError(w, http.StatusBadRequest, "Enter a valid username, role, namespace, and a password of 12 to 72 bytes")
		return
	}
	switch err := s.Users.CreateUser(r.Context(), user, input.Password); {
	case errors.Is(err, auth.ErrUserExists):
		writeError(w, http.StatusConflict, "This username already exists")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "Could not create user")
	default:
		writeJSON(w, http.StatusCreated, user)
	}
}
