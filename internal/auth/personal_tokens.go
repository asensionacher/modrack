package auth

import (
	"context"
	"errors"
	"time"
)

var ErrTokenNotFound = errors.New("token not found")

type PersonalToken struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type PersonalTokenStore interface {
	CreatePersonalToken(context.Context, string, [32]byte, string, string, time.Time) (PersonalToken, error)
	ListPersonalTokens(context.Context, string) ([]PersonalToken, error)
	RevokePersonalToken(context.Context, string, string) error
	FindPersonalToken(context.Context, [32]byte) (Identity, error)
}

func (p Postgres) CreatePersonalToken(ctx context.Context, id string, hash [32]byte, username, name string, expires time.Time) (PersonalToken, error) {
	var token PersonalToken
	err := p.Pool.QueryRow(ctx, `INSERT INTO personal_access_tokens(id,token_hash,username,name,expires_at)
 VALUES($1,$2,$3,$4,$5) RETURNING id,name,created_at,expires_at`,
		id, hash[:], username, name, expires).Scan(&token.ID, &token.Name, &token.CreatedAt, &token.ExpiresAt)
	return token, err
}

func (p Postgres) ListPersonalTokens(ctx context.Context, username string) ([]PersonalToken, error) {
	rows, err := p.Pool.Query(ctx, `SELECT id,name,created_at,expires_at FROM personal_access_tokens
 WHERE username=$1 ORDER BY created_at DESC,id`, username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tokens := []PersonalToken{}
	for rows.Next() {
		var token PersonalToken
		if err := rows.Scan(&token.ID, &token.Name, &token.CreatedAt, &token.ExpiresAt); err != nil {
			return nil, err
		}
		tokens = append(tokens, token)
	}
	return tokens, rows.Err()
}

func (p Postgres) RevokePersonalToken(ctx context.Context, username, id string) error {
	result, err := p.Pool.Exec(ctx, `DELETE FROM personal_access_tokens WHERE username=$1 AND id=$2`, username, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrTokenNotFound
	}
	return nil
}

func (p Postgres) FindPersonalToken(ctx context.Context, hash [32]byte) (Identity, error) {
	var id Identity
	err := p.Pool.QueryRow(ctx, `SELECT u.username,u.role,u.namespace
 FROM personal_access_tokens t JOIN registry_users u ON u.username=t.username
 WHERE t.token_hash=$1 AND t.expires_at > now()`, hash[:]).Scan(&id.Username, &id.Role, &id.Namespace)
	return id, err
}
