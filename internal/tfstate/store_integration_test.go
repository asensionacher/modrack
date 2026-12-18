package tfstate

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestStoreLockingAndVersionIntegrity(t *testing.T) {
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
	schema := fmt.Sprintf("state_store_test_%d", time.Now().UnixNano())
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
	store := Store{Pool: pool}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	w, err := store.Create(ctx, "team", "example")
	if err != nil {
		t.Fatal(err)
	}
	again, err := store.Create(ctx, "team", "example")
	if err != nil || again.ID != w.ID {
		t.Fatalf("concurrent-safe creation: %+v %v", again, err)
	}
	if w.CreatedBy != "" {
		t.Fatalf("empty workspace has a creator: %q", w.CreatedBy)
	}
	owner, other := [32]byte{1}, [32]byte{2}
	var wg sync.WaitGroup
	results := make(chan error, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.Lock(ctx, w.ID, owner)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		} else if !errors.Is(err, ErrLocked) {
			t.Fatal(err)
		}
	}
	if success != 1 {
		t.Fatalf("successful concurrent locks: %d", success)
	}
	makeVersion := func(lineage string, serial int64) Version {
		contents := []byte(fmt.Sprintf(`{"version":4,"lineage":%q,"serial":%d,"resources":[]}`, lineage, serial))
		sum := md5.Sum(contents)
		return Version{Lineage: lineage, Serial: serial, MD5: hex.EncodeToString(sum[:]), Contents: contents}
	}
	v1 := makeVersion("abc", 1)
	if _, err := store.Save(ctx, w.ID, other, v1, true, "mallory"); !errors.Is(err, ErrLocked) {
		t.Fatalf("wrong owner wrote state: %v", err)
	}
	first, err := store.Save(ctx, w.ID, owner, v1, false, "alice")
	if err != nil {
		t.Fatal(err)
	}
	retry, err := store.Save(ctx, w.ID, owner, v1, false, "bob")
	if err != nil || retry.ID != first.ID {
		t.Fatalf("idempotent retry: %+v %v", retry, err)
	}
	for _, invalid := range []Version{makeVersion("abc", 0), makeVersion("different", 2)} {
		if _, err := store.Save(ctx, w.ID, owner, invalid, false, "bob"); !errors.Is(err, ErrConflict) {
			t.Fatalf("conflicting state accepted: %v", err)
		}
	}
	corrupt := makeVersion("abc", 2)
	corrupt.MD5 = strings.Repeat("0", 32)
	if _, err := store.Save(ctx, w.ID, owner, corrupt, false, "bob"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("incorrect checksum accepted: %v", err)
	}
	second, err := store.Save(ctx, w.ID, owner, makeVersion("abc", 2), false, "bob")
	if err != nil || second.ID == first.ID {
		t.Fatalf("new version: %+v %v", second, err)
	}
	created, err := store.Get(ctx, "team", "example")
	if err != nil || created.CreatedBy != "alice" {
		t.Fatalf("first writer was not preserved: %+v %v", created, err)
	}
	old, err := store.Version(ctx, w.ID, first.ID)
	if err != nil || old.Serial != 1 {
		t.Fatalf("old version missing: %+v %v", old, err)
	}
	if _, err := store.Unlock(ctx, w.ID, other, false); !errors.Is(err, ErrLocked) {
		t.Fatalf("wrong owner unlocked: %v", err)
	}
	if _, err := store.Unlock(ctx, w.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(ctx, w.ID, owner, makeVersion("abc", 3), false, "bob"); !errors.Is(err, ErrLocked) {
		t.Fatalf("unlocked write accepted: %v", err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	current, err := store.Current(ctx, w.ID)
	if err != nil || current.ID != second.ID {
		t.Fatalf("state did not persist across migration: %+v %v", current, err)
	}
	if err := store.SetDeleted(ctx, w.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeleted(ctx, w.ID, false); err != nil {
		t.Fatal(err)
	}
	created, err = store.Get(ctx, "team", "example")
	if err != nil || created.CreatedBy != "alice" {
		t.Fatalf("restoring changed creator: %+v %v", created, err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE state_workspaces DROP COLUMN created_by`); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	created, err = store.Get(ctx, "team", "example")
	if err != nil || created.CreatedBy != "" {
		t.Fatalf("legacy state should have unknown creator: %+v %v", created, err)
	}
	if _, err := store.Lock(ctx, w.ID, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(ctx, w.ID, owner, makeVersion("abc", 3), false, "bob"); err != nil {
		t.Fatal(err)
	}
	created, err = store.Get(ctx, "team", "example")
	if err != nil || created.CreatedBy != "" {
		t.Fatalf("later writer incorrectly claimed legacy state: %+v %v", created, err)
	}
	unknown, err := store.Create(ctx, "team", "anonymous")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Lock(ctx, unknown.ID, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(ctx, unknown.ID, owner, makeVersion("anonymous", 1), false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(ctx, unknown.ID, owner, makeVersion("anonymous", 2), false, "bob"); err != nil {
		t.Fatal(err)
	}
	unknown, err = store.Get(ctx, "team", "anonymous")
	if err != nil || unknown.CreatedBy != "" {
		t.Fatalf("later writer incorrectly claimed anonymous state: %+v %v", unknown, err)
	}
}
