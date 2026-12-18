package auth

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrInvalidGrant = errors.New("invalid authorization grant")

type TerraformStore interface {
	CreateAuthorizationCode(context.Context, [32]byte, string, string, string, time.Time) error
	ExchangeAuthorizationCode(context.Context, [32]byte, string, string, [32]byte, time.Time) error
	FindTerraformToken(context.Context, [32]byte) (Identity, error)
	RevokeTerraformTokens(context.Context, string) error
}

func (p Postgres) CreateAuthorizationCode(ctx context.Context, hash [32]byte, username, redirectURI, challenge string, expiry time.Time) error {
	if _, err := p.Pool.Exec(ctx, `DELETE FROM terraform_authorization_codes WHERE expires_at <= now()`); err != nil {
		return err
	}
	_, err := p.Pool.Exec(ctx, `INSERT INTO terraform_authorization_codes (code_hash,username,redirect_uri,code_challenge,expires_at) VALUES ($1,$2,$3,$4,$5)`, hash[:], username, redirectURI, challenge, expiry)
	return err
}

func (p Postgres) ExchangeAuthorizationCode(ctx context.Context, codeHash [32]byte, redirectURI, challenge string, tokenHash [32]byte, expiry time.Time) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var username string
	err = tx.QueryRow(ctx, `DELETE FROM terraform_authorization_codes
WHERE code_hash=$1 AND redirect_uri=$2 AND code_challenge=$3 AND expires_at > now()
RETURNING username`, codeHash[:], redirectURI, challenge).Scan(&username)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidGrant
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM terraform_tokens WHERE expires_at <= now()`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO terraform_tokens (token_hash,username,expires_at) VALUES ($1,$2,$3)`, tokenHash[:], username, expiry); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p Postgres) FindTerraformToken(ctx context.Context, hash [32]byte) (Identity, error) {
	var id Identity
	err := p.Pool.QueryRow(ctx, `SELECT u.username,u.role,u.namespace
FROM terraform_tokens t JOIN registry_users u ON u.username=t.username
WHERE t.token_hash=$1 AND t.expires_at > now()`, hash[:]).Scan(&id.Username, &id.Role, &id.Namespace)
	return id, err
}

func (p Postgres) RevokeTerraformTokens(ctx context.Context, username string) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM terraform_authorization_codes WHERE username=$1`, username); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM terraform_tokens WHERE username=$1`, username); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
