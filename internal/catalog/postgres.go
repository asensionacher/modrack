package catalog

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/mod/semver"
)

type Postgres struct{ Pool *pgxpool.Pool }

const schema = `
CREATE TABLE IF NOT EXISTS module_versions (
 namespace text NOT NULL, name text NOT NULL, provider text NOT NULL, version text NOT NULL,
 description text NOT NULL, repository text NOT NULL, commit_hash text NOT NULL,
 subdirectory text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (namespace, name, provider, version)
);
ALTER TABLE module_versions ADD COLUMN IF NOT EXISTS enabled boolean NOT NULL DEFAULT true;
ALTER TABLE module_versions ADD COLUMN IF NOT EXISTS tag_name text NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS module_downloads (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 namespace text NOT NULL, name text NOT NULL, provider text NOT NULL, version text NOT NULL,
 requested_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY (namespace,name,provider,version) REFERENCES module_versions(namespace,name,provider,version) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS module_downloads_module_time ON module_downloads(namespace,name,provider,requested_at);
CREATE INDEX IF NOT EXISTS module_downloads_version_time ON module_downloads(namespace,name,provider,version,requested_at);
CREATE TABLE IF NOT EXISTS modules (
 namespace text NOT NULL, name text NOT NULL, provider text NOT NULL, repository text NOT NULL,
 PRIMARY KEY (namespace,name,provider)
);
INSERT INTO modules (namespace,name,provider,repository)
 SELECT DISTINCT ON (namespace,name,provider) namespace,name,provider,repository
 FROM module_versions ORDER BY namespace,name,provider,created_at DESC
 ON CONFLICT DO NOTHING;`

func (p Postgres) Migrate(ctx context.Context) error {
	_, err := p.Pool.Exec(ctx, schema)
	return err
}

func scan(rows pgx.Rows) ([]Version, error) {
	defer rows.Close()
	result := []Version{}
	for rows.Next() {
		var v Version
		var created time.Time
		if err := rows.Scan(&v.Namespace, &v.Name, &v.Provider, &v.Version, &v.Description, &v.Repository, &v.Commit, &v.Subdirectory, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = created.UTC().Format(time.RFC3339)
		result = append(result, v)
	}
	return result, rows.Err()
}

const columns = `namespace, name, provider, version, description, repository, commit_hash, subdirectory, created_at`

func (p Postgres) Modules(ctx context.Context) ([]Module, error) {
	rows, err := p.Pool.Query(ctx, `SELECT m.namespace,m.name,m.provider,m.repository,
		(SELECT count(*) FROM module_downloads d WHERE d.namespace=m.namespace AND d.name=m.name AND d.provider=m.provider)
		FROM modules m ORDER BY m.namespace,m.name,m.provider`)
	if err != nil {
		return nil, err
	}
	modules := []Module{}
	for rows.Next() {
		var m Module
		if err := rows.Scan(&m.Namespace, &m.Name, &m.Provider, &m.Repository, &m.Downloads); err != nil {
			rows.Close()
			return nil, err
		}
		modules = append(modules, m)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range modules {
		modules[i].Versions, err = p.Versions(ctx, modules[i].Namespace, modules[i].Name, modules[i].Provider)
		if err != nil {
			return nil, err
		}
	}
	return modules, nil
}

func (p Postgres) Register(ctx context.Context, m Module) error {
	_, err := p.Pool.Exec(ctx, `INSERT INTO modules (namespace,name,provider,repository) VALUES ($1,$2,$3,$4)`, m.Namespace, m.Name, m.Provider, m.Repository)
	var pgerr *pgconn.PgError
	if errors.As(err, &pgerr) && pgerr.Code == "23505" {
		return ErrConflict
	}
	return err
}

func (p Postgres) Module(ctx context.Context, ns, name, provider string) (Module, error) {
	var m Module
	err := p.Pool.QueryRow(ctx, `SELECT namespace,name,provider,repository FROM modules WHERE namespace=$1 AND name=$2 AND provider=$3`, ns, name, provider).Scan(&m.Namespace, &m.Name, &m.Provider, &m.Repository)
	if errors.Is(err, pgx.ErrNoRows) {
		return Module{}, ErrNotFound
	}
	return m, err
}

func (p Postgres) Delete(ctx context.Context, ns, name, provider string) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var exists int
	err = tx.QueryRow(ctx, `SELECT 1 FROM modules WHERE namespace=$1 AND name=$2 AND provider=$3 FOR UPDATE`, ns, name, provider).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM module_versions WHERE namespace=$1 AND name=$2 AND provider=$3`, ns, name, provider); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM modules WHERE namespace=$1 AND name=$2 AND provider=$3`, ns, name, provider); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p Postgres) Selections(ctx context.Context, ns, name, provider string) ([]Tag, error) {
	rows, err := p.Pool.Query(ctx, `SELECT tag_name,version,commit_hash,enabled FROM module_versions WHERE namespace=$1 AND name=$2 AND provider=$3`, ns, name, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Tag
	for rows.Next() {
		var tag Tag
		if err := rows.Scan(&tag.Name, &tag.Version, &tag.Commit, &tag.Enabled); err != nil {
			return nil, err
		}
		if tag.Name == "" {
			tag.Name = "legacy:" + tag.Version
		}
		tag.Missing = true
		result = append(result, tag)
	}
	return result, rows.Err()
}

func (p Postgres) Select(ctx context.Context, m Module, selected []Selection) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var repo string
	if err := tx.QueryRow(ctx, `SELECT repository FROM modules WHERE namespace=$1 AND name=$2 AND provider=$3 FOR UPDATE`, m.Namespace, m.Name, m.Provider).Scan(&repo); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if repo != m.Repository {
		return ErrConflict
	}
	if _, err := tx.Exec(ctx, `UPDATE module_versions SET enabled=false WHERE namespace=$1 AND name=$2 AND provider=$3`, m.Namespace, m.Name, m.Provider); err != nil {
		return err
	}
	for _, s := range selected {
		result, err := tx.Exec(ctx, `INSERT INTO module_versions (namespace,name,provider,version,description,repository,commit_hash,subdirectory,enabled,tag_name)
		 VALUES ($1,$2,$3,$4,'',$5,$6,'',true,$7)
		 ON CONFLICT (namespace,name,provider,version) DO UPDATE SET enabled=true
		 WHERE module_versions.commit_hash=EXCLUDED.commit_hash AND module_versions.repository=EXCLUDED.repository`,
			m.Namespace, m.Name, m.Provider, s.Version, m.Repository, s.Commit, s.Name)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return ErrConflict
		}
	}
	return tx.Commit(ctx)
}

func (p Postgres) Versions(ctx context.Context, namespace, name, provider string) ([]Version, error) {
	rows, err := p.Pool.Query(ctx, `SELECT `+columns+` FROM module_versions WHERE namespace=$1 AND name=$2 AND provider=$3 AND enabled ORDER BY created_at DESC`, namespace, name, provider)
	if err != nil {
		return nil, err
	}
	versions, err := scan(rows)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(versions, func(i, j int) bool {
		return semver.Compare("v"+versions[i].Version, "v"+versions[j].Version) > 0
	})
	return versions, nil
}

func (p Postgres) Get(ctx context.Context, namespace, name, provider, version string) (Version, error) {
	var v Version
	var created time.Time
	err := p.Pool.QueryRow(ctx, `SELECT `+columns+` FROM module_versions WHERE namespace=$1 AND name=$2 AND provider=$3 AND version=$4 AND enabled`, namespace, name, provider, version).Scan(
		&v.Namespace, &v.Name, &v.Provider, &v.Version, &v.Description, &v.Repository, &v.Commit, &v.Subdirectory, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNotFound
	}
	if err != nil {
		return Version{}, err
	}
	v.CreatedAt = created.UTC().Format(time.RFC3339)
	return v, nil
}

func (p Postgres) RecordDownload(ctx context.Context, namespace, name, provider, version string) (Version, error) {
	var v Version
	var created time.Time
	err := p.Pool.QueryRow(ctx, `WITH chosen AS (
	 SELECT `+columns+` FROM module_versions WHERE namespace=$1 AND name=$2 AND provider=$3 AND version=$4 AND enabled FOR UPDATE
	), recorded AS (
	 INSERT INTO module_downloads(namespace,name,provider,version)
	 SELECT namespace,name,provider,version FROM chosen RETURNING 1
	)
	SELECT `+columns+` FROM chosen CROSS JOIN recorded`, namespace, name, provider, version).Scan(
		&v.Namespace, &v.Name, &v.Provider, &v.Version, &v.Description, &v.Repository, &v.Commit, &v.Subdirectory, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNotFound
	}
	if err != nil {
		return Version{}, err
	}
	v.CreatedAt = created.UTC().Format(time.RFC3339)
	return v, nil
}

func (p Postgres) DownloadStats(ctx context.Context, namespace, name, provider, version string) (DownloadStats, error) {
	var stats DownloadStats
	err := p.Pool.QueryRow(ctx, `SELECT
	 count(*) FILTER (WHERE requested_at >= date_trunc('week', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
	 count(*) FILTER (WHERE requested_at >= date_trunc('month', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
	 count(*) FILTER (WHERE requested_at >= date_trunc('year', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
	 count(*)
	 FROM module_downloads WHERE namespace=$1 AND name=$2 AND provider=$3 AND ($4='' OR version=$4)`,
		namespace, name, provider, version).Scan(&stats.Week, &stats.Month, &stats.Year, &stats.Total)
	return stats, err
}
