package registry

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/asensionacher/tfplatform/internal/auth"
)

const terraformTokenLifetime = 30 * 24 * time.Hour

type terraformAuthorization struct {
	redirectURI string
	challenge   string
	state       string
}

func parseTerraformAuthorization(raw string) (terraformAuthorization, error) {
	var result terraformAuthorization
	if len(raw) > 4096 {
		return result, errors.New("request too long")
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return result, err
	}
	for _, key := range []string{"client_id", "response_type", "redirect_uri", "state", "code_challenge", "code_challenge_method"} {
		if len(values[key]) != 1 {
			return result, errors.New("missing or duplicate parameter")
		}
	}
	result.redirectURI, result.challenge, result.state = values.Get("redirect_uri"), values.Get("code_challenge"), values.Get("state")
	redirect, err := url.Parse(result.redirectURI)
	if err != nil || redirect.Scheme != "http" || redirect.Hostname() != "localhost" ||
		redirect.User != nil || (redirect.Path != "/" && redirect.Path != "/login") || redirect.RawQuery != "" || redirect.Fragment != "" {
		return result, errors.New("invalid redirect")
	}
	port, err := strconv.Atoi(redirect.Port())
	if err != nil || port < 10000 || port > 10010 || redirect.Host != "localhost:"+strconv.Itoa(port) {
		return result, errors.New("invalid redirect port")
	}
	challenge, err := base64.RawURLEncoding.DecodeString(result.challenge)
	if err != nil || len(challenge) != sha256.Size || base64.RawURLEncoding.EncodeToString(challenge) != result.challenge ||
		values.Get("client_id") != "terraform-cli" || values.Get("response_type") != "code" ||
		values.Get("code_challenge_method") != "S256" || len(result.state) < 1 || len(result.state) > 1024 {
		return result, errors.New("invalid authorization request")
	}
	return result, nil
}

func terraformSecret() (string, [32]byte, error) {
	var bytes [32]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", [32]byte{}, err
	}
	secret := base64.RawURLEncoding.EncodeToString(bytes[:])
	return secret, sha256.Sum256([]byte(secret)), nil
}

func (s Server) terraformAuthorizePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if _, err := parseTerraformAuthorization(r.URL.RawQuery); err != nil {
		http.Error(w, "Invalid Terraform authorization request", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/?terraform_authorize=1&"+r.URL.RawQuery, http.StatusSeeOther)
}

func (s Server) terraformAuthorize(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.Sessions.SameOrigin(r) {
		writeError(w, http.StatusForbidden, "Invalid request origin")
		return
	}
	id, ok := s.Sessions.Authenticate(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var request struct {
		Query string `json:"query"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "Invalid request")
		return
	}
	authorization, err := parseTerraformAuthorization(request.Query)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid Terraform authorization request")
		return
	}
	code, hash, err := terraformSecret()
	if err != nil || s.TerraformAuth.CreateAuthorizationCode(r.Context(), hash, id.Username, authorization.redirectURI, authorization.challenge, time.Now().Add(5*time.Minute)) != nil {
		writeError(w, http.StatusInternalServerError, "Could not authorize Terraform")
		return
	}
	redirect, _ := url.Parse(authorization.redirectURI)
	query := redirect.Query()
	query.Set("code", code)
	query.Set("state", authorization.state)
	redirect.RawQuery = query.Encode()
	writeJSON(w, http.StatusOK, map[string]string{"redirect_uri": redirect.String()})
}

func (s Server) terraformToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if r.URL.RawQuery != "" || r.ParseForm() != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	for _, key := range []string{"grant_type", "code", "redirect_uri", "code_verifier"} {
		if len(r.PostForm[key]) != 1 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
			return
		}
	}
	client := r.PostForm.Get("client_id")
	if user, password, ok := r.BasicAuth(); ok {
		if client != "" || password != "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client"})
			return
		}
		client = user
	}
	verifier := r.PostForm.Get("code_verifier")
	if client != "terraform-cli" || r.PostForm.Get("grant_type") != "authorization_code" || len(verifier) < 43 || len(verifier) > 128 ||
		strings.Trim(verifier, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~") != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	code := r.PostForm.Get("code")
	if len(code) != 43 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	token, tokenHash, err := terraformSecret()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	verifierHash := sha256.Sum256([]byte(verifier))
	err = s.TerraformAuth.ExchangeAuthorizationCode(r.Context(), sha256.Sum256([]byte(code)), r.PostForm.Get("redirect_uri"),
		base64.RawURLEncoding.EncodeToString(verifierHash[:]), tokenHash, time.Now().Add(terraformTokenLifetime))
	if err != nil {
		if errors.Is(err, auth.ErrInvalidGrant) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		} else {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"access_token": token, "token_type": "Bearer", "expires_in": int(terraformTokenLifetime.Seconds())})
}

func (s Server) revokeTerraformTokens(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.Sessions.SameOrigin(r) {
		writeError(w, http.StatusForbidden, "Invalid request origin")
		return
	}
	id, ok := s.Sessions.Authenticate(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	if err := s.TerraformAuth.RevokeTerraformTokens(r.Context(), id.Username); err != nil {
		writeError(w, http.StatusInternalServerError, "Could not revoke Terraform access")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
