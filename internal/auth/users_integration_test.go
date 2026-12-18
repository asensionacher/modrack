package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresLocalUsers(t *testing.T) {
	dsn := os.Getenv("TFPLATFORM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TFPLATFORM_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("users_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := Postgres{Pool: pool}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	user := Identity{Username: "writer", Role: "publisher", Namespace: "team"}
	if err := store.CreateUser(ctx, user, "example-password"); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateUser(ctx, user, "different-password"); !errors.Is(err, ErrUserExists) {
		t.Fatalf("duplicate: %v", err)
	}
	if id, err := store.VerifyPassword(ctx, "writer", "example-password"); err != nil || id != user {
		t.Fatalf("login: %+v %v", id, err)
	}
	if _, err := store.VerifyPassword(ctx, "writer", "different-password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("duplicate changed password: %v", err)
	}
	users, err := store.ListUsers(ctx)
	if err != nil || len(users) != 1 || users[0] != user {
		t.Fatalf("list: %+v %v", users, err)
	}
	if !user.CanPublish("team") || user.CanPublish("other") {
		t.Fatal("publisher access was not limited to the assigned namespace")
	}
}
