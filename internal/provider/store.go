package provider

import (
	"context"
	"errors"
	"net"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/asensionacher/tfplatform/internal/catalog"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/mod/semver"
)

var (
	ErrNotFound = errors.New("provider not found")
	ErrConflict = errors.New("provider or version already exists")
	ErrInvalid  = errors.New("invalid provider metadata")
	hostPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$`)
	platform    = regexp.MustCompile(`^[a-z0-9]{1,32}$`)
	protocol    = regexp.MustCompile(`^[1-9][0-9]{0,2}\.[0-9]{1,3}$`)
	hash        = regexp.MustCompile(`^[a-f0-9]{64}$`)
	commit      = regexp.MustCompile(`^[a-f0-9]{40}$`)
)

type Provider struct {
	Host             string    `json:"host"`
	Namespace        string    `json:"namespace"`
	Name             string    `json:"name"`
	Repository       string    `json:"repository"`
	DocumentationDir string    `json:"documentation_dir"`
	Versions         []Version `json:"versions"`
}

type Version struct {
	Version   string    `json:"version"`
	Tag       string    `json:"tag"`
	Commit    string    `json:"commit"`
	Protocols []string  `json:"protocols"`
	Platforms []Package `json:"platforms"`
	CreatedAt string    `json:"created_at,omitempty"`
	GrantID   int64     `json:"-"`
}

type Package struct {
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Filename string `json:"filename"`
	SHA256   string `json:"sha256"`
}

type Postgres struct{ Pool *pgxpool.Pool }

const schema = `
CREATE TABLE IF NOT EXISTS providers (
 host text NOT NULL, namespace text NOT NULL, name text NOT NULL, repository text NOT NULL,
 PRIMARY KEY(host,namespace,name)
);
ALTER TABLE providers ADD COLUMN IF NOT EXISTS documentation_dir text NOT NULL DEFAULT 'docs';
CREATE TABLE IF NOT EXISTS provider_versions (
 host text NOT NULL, namespace text NOT NULL, name text NOT NULL, version text NOT NULL,
 tag_name text NOT NULL, commit_hash text NOT NULL, protocols text[] NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(host,namespace,name,version),
 FOREIGN KEY(host,namespace,name) REFERENCES providers(host,namespace,name)
);
ALTER TABLE provider_versions ADD COLUMN IF NOT EXISTS grant_id bigint GENERATED ALWAYS AS IDENTITY;
CREATE TABLE IF NOT EXISTS provider_packages (
 host text NOT NULL, namespace text NOT NULL, name text NOT NULL, version text NOT NULL,
 os text NOT NULL, arch text NOT NULL, filename text NOT NULL, sha256 text NOT NULL,
 PRIMARY KEY(host,namespace,name,version,os,arch),
 FOREIGN KEY(host,namespace,name,version) REFERENCES provider_versions(host,namespace,name,version)
);`

func (p Postgres) Migrate(ctx context.Context) error {
	_, err := p.Pool.Exec(ctx, schema)
	return err
}

func ValidHost(host string) bool {
	if host == "" || len(host) > 253 || host != strings.ToLower(host) {
		return false
	}
	name := host
	if strings.Contains(host, ":") {
		var port string
		var err error
		name, port, err = net.SplitHostPort(host)
		n, parseErr := strconv.Atoi(port)
		if err != nil || parseErr != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return false
		}
	}
	if !hostPattern.MatchString(name) || strings.Contains(name, "..") {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
	}
	return true
}

func ValidateProvider(p Provider) error {
	if !ValidHost(p.Host) || catalog.ValidateModule(catalog.Module{
		Namespace: p.Namespace, Name: p.Name, Provider: "provider", Repository: p.Repository,
	}) != nil || len(p.Versions) != 0 || !ValidDocumentationDir(p.DocumentationDir) {
		return ErrInvalid
	}
	return nil
}

func ValidDocumentationDir(dir string) bool {
	return dir == "" || (len(dir) <= 200 && !strings.HasPrefix(dir, "/") &&
		path.Clean(dir) == dir && dir != ".." && !strings.HasPrefix(dir, "../") &&
		!strings.ContainsAny(dir, "\\\x00\r\n\t"))
}

func ValidateVersion(name string, v Version) error {
	if !packageName.MatchString(name) || !catalog.ValidVersion(v.Version) ||
		v.Tag == "" || len(v.Tag) > 255 || strings.ContainsAny(v.Tag, "\x00\r\n") ||
		!commit.MatchString(v.Commit) || len(v.Protocols) == 0 || len(v.Protocols) > 8 ||
		len(v.Platforms) == 0 || len(v.Platforms) > 32 {
		return ErrInvalid
	}
	seen := map[string]bool{}
	for _, item := range v.Protocols {
		if !protocol.MatchString(item) || seen[item] {
			return ErrInvalid
		}
		seen[item] = true
	}
	seen = map[string]bool{}
	for _, item := range v.Platforms {
		expected := "terraform-provider-" + name + "_" + v.Version + "_" + item.OS + "_" + item.Arch + ".zip"
		key := item.OS + "/" + item.Arch
		if !platform.MatchString(item.OS) || !platform.MatchString(item.Arch) ||
			item.Filename != expected || !hash.MatchString(item.SHA256) || seen[key] {
			return ErrInvalid
		}
		seen[key] = true
	}
	return nil
}

func conflict(err error) error {
	var pgerr *pgconn.PgError
	if errors.As(err, &pgerr) && pgerr.Code == "23505" {
		return ErrConflict
	}
	return err
}

func (p Postgres) Register(ctx context.Context, item Provider) error {
	if err := ValidateProvider(item); err != nil {
		return err
	}
	if item.DocumentationDir == "" {
		item.DocumentationDir = "docs"
	}
	_, err := p.Pool.Exec(ctx, `INSERT INTO providers(host,namespace,name,repository,documentation_dir) VALUES($1,$2,$3,$4,$5)`,
		item.Host, item.Namespace, item.Name, item.Repository, item.DocumentationDir)
	return conflict(err)
}

func (p Postgres) Get(ctx context.Context, host, namespace, name string) (Provider, error) {
	var item Provider
	err := p.Pool.QueryRow(ctx, `SELECT host,namespace,name,repository,documentation_dir FROM providers WHERE host=$1 AND namespace=$2 AND name=$3`,
		host, namespace, name).Scan(&item.Host, &item.Namespace, &item.Name, &item.Repository, &item.DocumentationDir)
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	return item, err
}

func (p Postgres) Delete(ctx context.Context, host, namespace, name string) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var exists int
	err = tx.QueryRow(ctx, `SELECT 1 FROM providers WHERE host=$1 AND namespace=$2 AND name=$3 FOR UPDATE`, host, namespace, name).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	for _, table := range []string{"provider_packages", "provider_versions", "providers"} {
		if _, err = tx.Exec(ctx, `DELETE FROM `+table+` WHERE host=$1 AND namespace=$2 AND name=$3`, host, namespace, name); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (p Postgres) List(ctx context.Context) ([]Provider, error) {
	rows, err := p.Pool.Query(ctx, `SELECT host,namespace,name,repository,documentation_dir FROM providers ORDER BY host,namespace,name`)
	if err != nil {
		return nil, err
	}
	items := []Provider{}
	for rows.Next() {
		var item Provider
		if err := rows.Scan(&item.Host, &item.Namespace, &item.Name, &item.Repository, &item.DocumentationDir); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].Versions, err = p.Versions(ctx, items[i].Host, items[i].Namespace, items[i].Name)
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

func (p Postgres) Publish(ctx context.Context, item Provider, v Version) error {
	if ValidateProvider(item) != nil || ValidateVersion(item.Name, v) != nil {
		return ErrInvalid
	}
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var repo string
	if err := tx.QueryRow(ctx, `SELECT repository FROM providers WHERE host=$1 AND namespace=$2 AND name=$3 FOR UPDATE`,
		item.Host, item.Namespace, item.Name).Scan(&repo); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if repo != item.Repository {
		return ErrConflict
	}
	_, err = tx.Exec(ctx, `INSERT INTO provider_versions(host,namespace,name,version,tag_name,commit_hash,protocols)
 VALUES($1,$2,$3,$4,$5,$6,$7)`, item.Host, item.Namespace, item.Name, v.Version, v.Tag, v.Commit, v.Protocols)
	if err != nil {
		return conflict(err)
	}
	for _, pkg := range v.Platforms {
		_, err = tx.Exec(ctx, `INSERT INTO provider_packages(host,namespace,name,version,os,arch,filename,sha256)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, item.Host, item.Namespace, item.Name, v.Version, pkg.OS, pkg.Arch, pkg.Filename, pkg.SHA256)
		if err != nil {
			return conflict(err)
		}
	}
	return tx.Commit(ctx)
}

func (p Postgres) Versions(ctx context.Context, host, namespace, name string) ([]Version, error) {
	rows, err := p.Pool.Query(ctx, `SELECT version,tag_name,commit_hash,protocols,to_char(created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),grant_id
 FROM provider_versions WHERE host=$1 AND namespace=$2 AND name=$3`, host, namespace, name)
	if err != nil {
		return nil, err
	}
	items := []Version{}
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.Version, &v.Tag, &v.Commit, &v.Protocols, &v.CreatedAt, &v.GrantID); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, v)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range items {
		rows, err := p.Pool.Query(ctx, `SELECT os,arch,filename,sha256 FROM provider_packages
 WHERE host=$1 AND namespace=$2 AND name=$3 AND version=$4 ORDER BY os,arch`, host, namespace, name, items[i].Version)
		if err != nil {
			return nil, err
		}
		items[i].Platforms = []Package{}
		for rows.Next() {
			var pkg Package
			if err := rows.Scan(&pkg.OS, &pkg.Arch, &pkg.Filename, &pkg.SHA256); err != nil {
				rows.Close()
				return nil, err
			}
			items[i].Platforms = append(items[i].Platforms, pkg)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(items, func(i, j int) bool { return semver.Compare("v"+items[i].Version, "v"+items[j].Version) > 0 })
	return items, nil
}
