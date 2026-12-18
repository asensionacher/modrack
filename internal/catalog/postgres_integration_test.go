package catalog

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresVersionSelection(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("tfplatform_test_%d", time.Now().UnixNano())
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, "DROP SCHEMA "+identifier+" CASCADE")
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
	_, err = pool.Exec(ctx, `CREATE TABLE module_versions (
 namespace text NOT NULL, name text NOT NULL, provider text NOT NULL, version text NOT NULL,
 description text NOT NULL, repository text NOT NULL, commit_hash text NOT NULL,
 subdirectory text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (namespace,name,provider,version))`)
	if err != nil {
		t.Fatal(err)
	}
	commit := strings.Repeat("a", 40)
	_, err = pool.Exec(ctx, `INSERT INTO module_versions (namespace,name,provider,version,description,repository,commit_hash,subdirectory) VALUES ('team','network','aws','1.0.0','','https://github.com/acme/repo.git',$1,'')`, commit)
	if err != nil {
		t.Fatal(err)
	}
	store := Postgres{Pool: pool}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	module, err := store.Module(ctx, "team", "network", "aws")
	if err != nil {
		t.Fatal(err)
	}
	if versions, err := store.Versions(ctx, "team", "network", "aws"); err != nil || len(versions) != 1 {
		t.Fatalf("migration lost version: %v %v", versions, err)
	}
	if err := store.Select(ctx, module, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, "team", "network", "aws", "1.0.0"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled version: %v", err)
	}
	selected := []Selection{{Name: "v1.0.0", Version: "1.0.0", Commit: commit}}
	if err := store.Select(ctx, module, selected); err != nil {
		t.Fatal(err)
	}
	selected[0].Commit = strings.Repeat("b", 40)
	if err := store.Select(ctx, module, selected); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed commit accepted: %v", err)
	}
	if _, err := store.Get(ctx, "team", "network", "aws", "1.0.0"); err != nil {
		t.Fatalf("failed selection was not rolled back: %v", err)
	}

	selected[0].Commit = commit
	selected = append(selected, Selection{Name: "v2.0.0", Version: "2.0.0", Commit: strings.Repeat("c", 40)})
	if err := store.Select(ctx, module, selected); err != nil {
		t.Fatal(err)
	}
	versions, err := store.Versions(ctx, "team", "network", "aws")
	if err != nil || len(versions) != 2 || versions[0].Version != "2.0.0" {
		t.Fatalf("latest ordering: %v %v", versions, err)
	}
	const concurrent = 24
	var wg sync.WaitGroup
	errs := make(chan error, concurrent)
	for i := 0; i < concurrent; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.RecordDownload(ctx, "team", "network", "aws", "1.0.0")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.RecordDownload(ctx, "team", "network", "aws", "2.0.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO module_downloads(namespace,name,provider,version,requested_at) VALUES ('team','network','aws','2.0.0','2000-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	stats, err := store.DownloadStats(ctx, "team", "network", "aws", "")
	if err != nil || stats.Total != concurrent+2 || stats.Week != concurrent+1 || stats.Month != concurrent+1 || stats.Year != concurrent+1 {
		t.Fatalf("total statistics: %+v %v", stats, err)
	}
	stats, err = store.DownloadStats(ctx, "team", "network", "aws", "2.0.0")
	if err != nil || stats.Total != 2 || stats.Week != 1 {
		t.Fatalf("version statistics: %+v %v", stats, err)
	}
	if err := store.Select(ctx, module, selected[1:]); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordDownload(ctx, "team", "network", "aws", "1.0.0"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled download: %v", err)
	}
	stats, err = store.DownloadStats(ctx, "team", "network", "aws", "")
	if err != nil || stats.Total != concurrent+2 {
		t.Fatalf("disabled version history: %+v %v", stats, err)
	}
	modules, err := store.Modules(ctx)
	if err != nil || len(modules) != 1 || modules[0].Downloads != concurrent+2 {
		t.Fatalf("module total: %+v %v", modules, err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	if err := store.Delete(ctx, "team", "network", "aws"); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, "team", "network", "aws"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing module: %v", err)
	}
	if err := store.Select(ctx, module, selected); !errors.Is(err, ErrNotFound) {
		t.Fatalf("selection after deletion: %v", err)
	}
	stats, err = store.DownloadStats(ctx, "team", "network", "aws", "")
	if err != nil || stats.Total != 0 {
		t.Fatalf("deleted download history: %+v %v", stats, err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Module(ctx, "team", "network", "aws"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("module resurrected after migration: %v", err)
	}
	versions, err = store.Versions(ctx, "team", "network", "aws")
	if err != nil || len(versions) != 0 {
		t.Fatalf("deleted versions remain: %v %v", versions, err)
	}
}
