package auth

import (
	"context"
	"errors"
	"regexp"
)

var (
	ErrInvalidUser = errors.New("invalid user")
	ErrUserExists  = errors.New("user already exists")
	namespaceName  = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9_-]{0,62}[a-z0-9])?$`)
	userName       = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._@-]{0,127}$`)
)

type UserStore interface {
	ListUsers(context.Context) ([]Identity, error)
	CreateUser(context.Context, Identity, string) error
}

func ValidateUser(id Identity, password string) error {
	if !userName.MatchString(id.Username) || len(password) < 12 || len(password) > 72 ||
		(id.Role != "reader" && id.Role != "publisher" && id.Role != "admin") ||
		(id.Namespace != "*" && !namespaceName.MatchString(id.Namespace)) {
		return ErrInvalidUser
	}
	return nil
}
