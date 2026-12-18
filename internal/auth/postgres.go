package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

type Postgres struct{ Pool *pgxpool.Pool }

func (p Postgres) Migrate(ctx context.Context) error {
	_, err := p.Pool.Exec(ctx, `
CREATE TABLE IF NOT EXISTS registry_users (
 username text PRIMARY KEY, role text NOT NULL, namespace text NOT NULL
);
CREATE TABLE IF NOT EXISTS local_credentials (
 username text PRIMARY KEY REFERENCES registry_users(username) ON DELETE CASCADE,
 password_hash text NOT NULL
);
CREATE TABLE IF NOT EXISTS web_sessions (
 token_hash bytea PRIMARY KEY, username text NOT NULL REFERENCES registry_users(username) ON DELETE CASCADE,
 expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS web_sessions_expiry ON web_sessions(expires_at);
CREATE TABLE IF NOT EXISTS terraform_authorization_codes (
 code_hash bytea PRIMARY KEY, username text NOT NULL REFERENCES registry_users(username) ON DELETE CASCADE,
 redirect_uri text NOT NULL, code_challenge text NOT NULL, expires_at timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS terraform_tokens (
 token_hash bytea PRIMARY KEY, username text NOT NULL REFERENCES registry_users(username) ON DELETE CASCADE,
 expires_at timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS personal_access_tokens (
 id text PRIMARY KEY, token_hash bytea NOT NULL UNIQUE,
 username text NOT NULL REFERENCES registry_users(username) ON DELETE CASCADE,
 name text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS personal_access_tokens_user ON personal_access_tokens(username,created_at DESC);
`)
	return err
}

// Bootstrap creates exactly one initial administrator, never replacing an existing account.
func (p Postgres) Bootstrap(ctx context.Context, username, password string) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(734981027)`); err != nil {
		return err
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM registry_users)`).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if strings.TrimSpace(username) != username || len(username) < 1 || len(username) > 128 ||
			len(password) < 12 || len(password) > 72 {
			return errors.New("set BOOTSTRAP_ADMIN_USERNAME and a BOOTSTRAP_ADMIN_PASSWORD of 12 to 72 bytes")
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO registry_users (username,role,namespace) VALUES ($1,'admin','*')`, username); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO local_credentials (username,password_hash) VALUES ($1,$2)`, username, string(hash)); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// A fixed dummy hash keeps nonexistent-user checks on the same bcrypt path.
const dummyHash = "$2a$10$7EqJtq98hPqEX7fNZaFWoO5Y7y3S4t9UeJ8NqLUN/FejR6qQhz2yO"

func (p Postgres) VerifyPassword(ctx context.Context, username, password string) (Identity, error) {
	var hash string
	var id Identity
	err := p.Pool.QueryRow(ctx, `SELECT u.username,c.password_hash,u.role,u.namespace FROM registry_users u JOIN local_credentials c ON c.username=u.username WHERE u.username=$1`, username).Scan(&id.Username, &hash, &id.Role, &id.Namespace)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(password))
		return Identity{}, ErrInvalidCredentials
	}
	if err != nil {
		return Identity{}, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return Identity{}, ErrInvalidCredentials
	}
	return id, nil
}

func (p Postgres) CreateSession(ctx context.Context, hash [32]byte, id Identity, expiry time.Time) error {
	if _, err := p.Pool.Exec(ctx, `DELETE FROM web_sessions WHERE expires_at<=now()`); err != nil {
		return err
	}
	_, err := p.Pool.Exec(ctx, `INSERT INTO web_sessions (token_hash,username,expires_at) VALUES ($1,$2,$3)`, hash[:], id.Username, expiry)
	return err
}

func (p Postgres) FindSession(ctx context.Context, hash [32]byte) (Identity, error) {
	var id Identity
	err := p.Pool.QueryRow(ctx, `SELECT u.username,u.role,u.namespace FROM web_sessions s JOIN registry_users u ON u.username=s.username WHERE s.token_hash=$1 AND s.expires_at>now()`, hash[:]).Scan(&id.Username, &id.Role, &id.Namespace)
	return id, err
}

func (p Postgres) DeleteSession(ctx context.Context, hash [32]byte) error {
	_, err := p.Pool.Exec(ctx, `DELETE FROM web_sessions WHERE token_hash=$1`, hash[:])
	return err
}

func (p Postgres) ListUsers(ctx context.Context) ([]Identity, error) {
	rows, err := p.Pool.Query(ctx, `SELECT username,role,namespace FROM registry_users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := make([]Identity, 0)
	for rows.Next() {
		var user Identity
		if err := rows.Scan(&user.Username, &user.Role, &user.Namespace); err != nil {
			return nil, err
		}
		users = append(users, user)
	}
	return users, rows.Err()
}

func (p Postgres) CreateUser(ctx context.Context, user Identity, password string) error {
	if err := ValidateUser(user, password); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO registry_users (username,role,namespace) VALUES ($1,$2,$3)`, user.Username, user.Role, user.Namespace); err != nil {
		var pgerr *pgconn.PgError
		if errors.As(err, &pgerr) && pgerr.Code == "23505" {
			return ErrUserExists
		}
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO local_credentials (username,password_hash) VALUES ($1,$2)`, user.Username, string(hash)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
