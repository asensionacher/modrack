package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

type Grant struct {
	Token     string `json:"token"`
	Role      string `json:"role"`
	Namespace string `json:"namespace"`
}

type principal struct {
	hash      [32]byte
	role      string
	namespace string
}

type Authenticator struct{ principals []principal }

func New(raw string) (*Authenticator, error) {
	var grants []Grant
	if err := json.Unmarshal([]byte(raw), &grants); err != nil || len(grants) == 0 {
		return nil, errors.New("REGISTRY_TOKENS must be a non-empty JSON array")
	}
	a := &Authenticator{}
	seen := map[[32]byte]bool{}
	for _, g := range grants {
		if len(g.Token) < 32 || strings.ContainsAny(g.Token, " \t\r\n") ||
			(g.Role != "reader" && g.Role != "publisher" && g.Role != "admin") || g.Namespace == "" {
			return nil, errors.New("each token needs at least 32 characters, a valid role, and a namespace")
		}
		hash := sha256.Sum256([]byte(g.Token))
		if seen[hash] {
			return nil, errors.New("duplicate tokens are not permitted")
		}
		seen[hash] = true
		a.principals = append(a.principals, principal{hash, g.Role, g.Namespace})
	}
	return a, nil
}

type Identity struct {
	Username  string `json:"username,omitempty"`
	Role      string `json:"role"`
	Namespace string `json:"namespace"`
}

func (a *Authenticator) Authenticate(r *http.Request) (Identity, bool) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		return Identity{}, false
	}
	token := strings.TrimPrefix(header, "Bearer ")
	hash := sha256.Sum256([]byte(token))
	return a.AuthenticateHash(hash)
}

func (a *Authenticator) AuthenticateHash(hash [32]byte) (Identity, bool) {
	for _, p := range a.principals {
		if subtle.ConstantTimeCompare(hash[:], p.hash[:]) == 1 {
			return Identity{Role: p.role, Namespace: p.namespace}, true
		}
	}
	return Identity{}, false
}

func (i Identity) CanRead(namespace string) bool {
	return i.Namespace == "*" || i.Namespace == namespace
}
func (i Identity) CanPublish(namespace string) bool {
	return i.CanRead(namespace) && (i.Role == "publisher" || i.Role == "admin")
}
