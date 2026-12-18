package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

var ErrInvalidCredentials = errors.New("invalid credentials")

// PasswordProvider authenticates local credentials; external identity providers
// can establish sessions independently without implementing a password flow.
type PasswordProvider interface {
	VerifyPassword(context.Context, string, string) (Identity, error)
}

type SessionStore interface {
	CreateSession(context.Context, [32]byte, Identity, time.Time) error
	FindSession(context.Context, [32]byte) (Identity, error)
	DeleteSession(context.Context, [32]byte) error
}

type Sessions struct {
	Passwords PasswordProvider
	Store     SessionStore
	Origin    string
	Secure    bool
	limiter   *loginLimiter
}

func NewSessions(passwords PasswordProvider, store SessionStore, origin string) (*Sessions, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("PUBLIC_ORIGIN must be an HTTP(S) origin without a path")
	}
	if u.Scheme == "http" && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" {
		return nil, errors.New("HTTP PUBLIC_ORIGIN is permitted only on loopback; use HTTPS")
	}
	return &Sessions{Passwords: passwords, Store: store, Origin: origin, Secure: u.Scheme == "https", limiter: &loginLimiter{attempts: make(map[string]attempt)}}, nil
}

func (s *Sessions) SameOrigin(r *http.Request) bool { return r.Header.Get("Origin") == s.Origin }

const cookieName = "tfp_session"
const sessionLifetime = 12 * time.Hour

func (s *Sessions) Login(w http.ResponseWriter, r *http.Request, username, password string) error {
	if !s.limiter.allow(r.RemoteAddr) {
		return ErrRateLimited
	}
	id, err := s.Passwords.VerifyPassword(r.Context(), username, password)
	if err != nil {
		return err
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	token := base64.RawURLEncoding.EncodeToString(random)
	expires := time.Now().Add(sessionLifetime)
	if err := s.Store.CreateSession(r.Context(), sha256.Sum256([]byte(token)), id, expires); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, Secure: s.Secure,
		SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: int(sessionLifetime.Seconds())})
	return nil
}

func (s *Sessions) Authenticate(r *http.Request) (Identity, bool) {
	cookie, err := r.Cookie(cookieName)
	if err != nil || len(cookie.Value) != 43 {
		return Identity{}, false
	}
	id, err := s.Store.FindSession(r.Context(), sha256.Sum256([]byte(cookie.Value)))
	return id, err == nil
}

func (s *Sessions) Logout(w http.ResponseWriter, r *http.Request) error {
	cookie, err := r.Cookie(cookieName)
	if err == nil && len(cookie.Value) == 43 {
		if err := s.Store.DeleteSession(r.Context(), sha256.Sum256([]byte(cookie.Value))); err != nil {
			return err
		}
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", HttpOnly: true, Secure: s.Secure,
		SameSite: http.SameSiteStrictMode, MaxAge: -1})
	return nil
}

var ErrRateLimited = errors.New("too many attempts")

type attempt struct {
	count int
	since time.Time
}
type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string]attempt
}

func (l *loginLimiter) allow(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	host = strings.ToLower(host)
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, value := range l.attempts {
		if now.Sub(value.since) >= time.Minute {
			delete(l.attempts, key)
		}
	}
	a, exists := l.attempts[host]
	if !exists {
		if len(l.attempts) >= 10000 {
			return false
		}
		a.since = now
	}
	if a.count >= 10 {
		return false
	}
	a.count++
	l.attempts[host] = a
	return true
}
