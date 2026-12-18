package tfstate

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("state workspace not found")
	ErrLocked   = errors.New("workspace is locked")
	ErrConflict = errors.New("state conflicts with the current version")
	ErrInvalid  = errors.New("invalid state")
	namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,89}$`)
)

const MaxStateBytes = 16 << 20

type Store struct{ Pool *pgxpool.Pool }

type Workspace struct {
	ID        string    `json:"id"`
	Namespace string    `json:"namespace"`
	Name      string    `json:"name"`
	Locked    bool      `json:"locked"`
	UpdatedAt time.Time `json:"updated_at"`
	HasState  bool      `json:"has_state"`
	Deleted   bool      `json:"deleted"`
	Client    string    `json:"client"`
	VersionID string    `json:"version_id,omitempty"`
	CreatedBy string    `json:"created_by,omitempty"`
}

type Version struct {
	ID       string
	Lineage  string
	Serial   int64
	MD5      string
	Contents []byte
	Client   string
}

func ValidName(name string) bool { return namePattern.MatchString(name) }

func (s Store) Migrate(ctx context.Context) error {
	_, err := s.Pool.Exec(ctx, `
CREATE TABLE IF NOT EXISTS state_workspaces (
 id text PRIMARY KEY, namespace text NOT NULL, name text NOT NULL,
 lock_owner bytea, locked_at timestamptz, current_version text,
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(namespace,name)
);
CREATE TABLE IF NOT EXISTS state_versions (
 id text PRIMARY KEY, workspace_id text NOT NULL REFERENCES state_workspaces(id),
 lineage text NOT NULL, serial bigint NOT NULL, md5 text NOT NULL, contents bytea NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS state_versions_workspace ON state_versions(workspace_id,created_at DESC);
ALTER TABLE state_workspaces ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
ALTER TABLE state_workspaces ADD COLUMN IF NOT EXISTS created_by text;
ALTER TABLE state_versions ADD COLUMN IF NOT EXISTS client text NOT NULL DEFAULT 'unknown';
`)
	return err
}

func newID(prefix string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

func scanWorkspace(row pgx.Row) (Workspace, error) {
	var w Workspace
	err := row.Scan(&w.ID, &w.Namespace, &w.Name, &w.Locked, &w.UpdatedAt, &w.HasState, &w.Deleted, &w.Client, &w.VersionID, &w.CreatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return Workspace{}, ErrNotFound
	}
	return w, err
}

const workspaceFields = `id,namespace,name,lock_owner IS NOT NULL,updated_at,current_version IS NOT NULL,
 deleted_at IS NOT NULL,COALESCE((SELECT client FROM state_versions WHERE id=state_workspaces.current_version),'unknown'),
 COALESCE(current_version,''),COALESCE(created_by,'')`

func (s Store) Create(ctx context.Context, namespace, name string) (Workspace, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return Workspace{}, ErrInvalid
	}
	id, err := newID("ws-")
	if err != nil {
		return Workspace{}, err
	}
	return scanWorkspace(s.Pool.QueryRow(ctx, `INSERT INTO state_workspaces(id,namespace,name) VALUES($1,$2,$3)
 ON CONFLICT(namespace,name) DO UPDATE SET name=EXCLUDED.name WHERE state_workspaces.deleted_at IS NULL RETURNING `+workspaceFields, id, namespace, name))
}

func (s Store) Get(ctx context.Context, namespace, name string) (Workspace, error) {
	return scanWorkspace(s.Pool.QueryRow(ctx, `SELECT `+workspaceFields+` FROM state_workspaces WHERE namespace=$1 AND name=$2 AND deleted_at IS NULL`, namespace, name))
}

func (s Store) GetID(ctx context.Context, id string) (Workspace, error) {
	return scanWorkspace(s.Pool.QueryRow(ctx, `SELECT `+workspaceFields+` FROM state_workspaces WHERE id=$1 AND deleted_at IS NULL`, id))
}

func (s Store) List(ctx context.Context, namespace string) ([]Workspace, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+workspaceFields+` FROM state_workspaces WHERE ($1='*' OR namespace=$1) AND deleted_at IS NULL ORDER BY namespace,name`, namespace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Workspace{}
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, w)
	}
	return result, rows.Err()
}

func (s Store) Lock(ctx context.Context, id string, owner [32]byte) (Workspace, error) {
	w, err := scanWorkspace(s.Pool.QueryRow(ctx, `UPDATE state_workspaces SET lock_owner=$2,locked_at=now()
 WHERE id=$1 AND lock_owner IS NULL AND deleted_at IS NULL RETURNING `+workspaceFields, id, owner[:]))
	if errors.Is(err, ErrNotFound) {
		if _, e := s.GetID(ctx, id); e == nil {
			return Workspace{}, ErrLocked
		} else {
			return Workspace{}, e
		}
	}
	return w, err
}

func (s Store) Unlock(ctx context.Context, id string, owner [32]byte, force bool) (Workspace, error) {
	w, err := scanWorkspace(s.Pool.QueryRow(ctx, `UPDATE state_workspaces SET lock_owner=NULL,locked_at=NULL
 WHERE id=$1 AND lock_owner IS NOT NULL AND deleted_at IS NULL AND ($3 OR lock_owner=$2) RETURNING `+workspaceFields, id, owner[:], force))
	if errors.Is(err, ErrNotFound) {
		if _, e := s.GetID(ctx, id); e == nil {
			return Workspace{}, ErrLocked
		} else {
			return Workspace{}, e
		}
	}
	return w, err
}

func (s Store) Current(ctx context.Context, workspaceID string) (Version, error) {
	var v Version
	err := s.Pool.QueryRow(ctx, `SELECT v.id,v.lineage,v.serial,v.md5,v.contents,v.client FROM state_workspaces w
 JOIN state_versions v ON v.id=w.current_version AND v.workspace_id=w.id WHERE w.id=$1 AND w.deleted_at IS NULL`, workspaceID).
		Scan(&v.ID, &v.Lineage, &v.Serial, &v.MD5, &v.Contents, &v.Client)
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNotFound
	}
	return v, err
}

func (s Store) Version(ctx context.Context, workspaceID, versionID string) (Version, error) {
	var v Version
	err := s.Pool.QueryRow(ctx, `SELECT v.id,v.lineage,v.serial,v.md5,v.contents,v.client FROM state_versions v
 JOIN state_workspaces w ON w.id=v.workspace_id WHERE v.workspace_id=$1 AND v.id=$2 AND w.deleted_at IS NULL`, workspaceID, versionID).
		Scan(&v.ID, &v.Lineage, &v.Serial, &v.MD5, &v.Contents, &v.Client)
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNotFound
	}
	return v, err
}

func (s Store) Save(ctx context.Context, workspaceID string, owner [32]byte, v Version, force bool, creator string) (Version, error) {
	var header struct {
		Lineage string `json:"lineage"`
		Serial  *int64 `json:"serial"`
	}
	sum := md5.Sum(v.Contents)
	if len(v.Contents) == 0 || len(v.Contents) > MaxStateBytes || json.Unmarshal(v.Contents, &header) != nil ||
		header.Serial == nil || *header.Serial < 0 || header.Lineage == "" || len(header.Lineage) > 128 ||
		header.Lineage != v.Lineage || *header.Serial != v.Serial || hex.EncodeToString(sum[:]) != v.MD5 {
		return Version{}, ErrInvalid
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return Version{}, err
	}
	defer tx.Rollback(ctx)
	var lockOwner []byte
	var current *string
	err = tx.QueryRow(ctx, `SELECT lock_owner,current_version FROM state_workspaces WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, workspaceID).Scan(&lockOwner, &current)
	if errors.Is(err, pgx.ErrNoRows) {
		return Version{}, ErrNotFound
	}
	if err != nil {
		return Version{}, err
	}
	if subtle.ConstantTimeCompare(lockOwner, owner[:]) != 1 {
		return Version{}, ErrLocked
	}
	if current != nil {
		var lineage, digest string
		var serial int64
		var contents []byte
		if err := tx.QueryRow(ctx, `SELECT lineage,serial,md5,contents FROM state_versions WHERE id=$1 AND workspace_id=$2`, *current, workspaceID).Scan(&lineage, &serial, &digest, &contents); err != nil {
			return Version{}, err
		}
		if lineage == v.Lineage && serial == v.Serial && digest == v.MD5 && bytes.Equal(contents, v.Contents) {
			v.ID = *current
			return v, nil
		}
		if !force && (lineage != v.Lineage || serial >= v.Serial) {
			return Version{}, ErrConflict
		}
	}
	v.ID, err = newID("sv-")
	if err != nil {
		return Version{}, err
	}
	if v.Client != "terraform" && v.Client != "terraform-compatible" && v.Client != "opentofu" {
		v.Client = "unknown"
	}
	if _, err := tx.Exec(ctx, `INSERT INTO state_versions(id,workspace_id,lineage,serial,md5,contents,client) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		v.ID, workspaceID, v.Lineage, v.Serial, v.MD5, v.Contents, v.Client); err != nil {
		return Version{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE state_workspaces SET
 created_by=CASE WHEN current_version IS NULL THEN NULLIF($3,'') ELSE created_by END,
 current_version=$2,updated_at=now() WHERE id=$1`, workspaceID, v.ID, creator); err != nil {
		return Version{}, err
	}
	return v, tx.Commit(ctx)
}
