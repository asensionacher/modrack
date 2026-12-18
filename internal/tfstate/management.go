package tfstate

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

func (s Store) GetManaged(ctx context.Context, id string) (Workspace, error) {
	return scanWorkspace(s.Pool.QueryRow(ctx, `SELECT `+workspaceFields+` FROM state_workspaces WHERE id=$1`, id))
}

func (s Store) ListDeleted(ctx context.Context, namespace string) ([]Workspace, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+workspaceFields+` FROM state_workspaces WHERE ($1='*' OR namespace=$1) AND deleted_at IS NOT NULL ORDER BY namespace,name`, namespace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Workspace{}
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, w)
	}
	return items, rows.Err()
}

func (s Store) SetDeleted(ctx context.Context, id string, deleted bool) error {
	var found string
	err := s.Pool.QueryRow(ctx, `UPDATE state_workspaces SET
 deleted_at=CASE WHEN $2 THEN now() ELSE NULL END,updated_at=now()
 WHERE id=$1 AND lock_owner IS NULL AND (deleted_at IS NOT NULL) <> $2 RETURNING id`, id, deleted).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		w, e := s.GetManaged(ctx, id)
		if e != nil {
			return e
		}
		if w.Locked {
			return ErrLocked
		}
		return ErrConflict
	}
	return err
}

func (s Store) Purge(ctx context.Context, id string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var deleted, locked bool
	err = tx.QueryRow(ctx, `SELECT deleted_at IS NOT NULL,lock_owner IS NOT NULL
 FROM state_workspaces WHERE id=$1 FOR UPDATE`, id).Scan(&deleted, &locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if locked {
		return ErrLocked
	}
	if !deleted {
		return ErrConflict
	}
	if _, err := tx.Exec(ctx, `DELETE FROM state_versions WHERE workspace_id=$1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM state_workspaces WHERE id=$1`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// PutManaged checks the source version and lock atomically with the write.
func (s Store) PutManaged(ctx context.Context, id, expected string, contents []byte) (Workspace, error) {
	var header struct {
		Version int    `json:"version"`
		Lineage string `json:"lineage"`
		Serial  *int64 `json:"serial"`
	}
	if len(contents) == 0 || len(contents) > MaxStateBytes || json.Unmarshal(contents, &header) != nil ||
		header.Version != 4 || header.Serial == nil || *header.Serial < 0 || header.Lineage == "" || len(header.Lineage) > 128 {
		return Workspace{}, ErrInvalid
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return Workspace{}, err
	}
	defer tx.Rollback(ctx)
	var current *string
	var locked bool
	err = tx.QueryRow(ctx, `SELECT current_version,lock_owner IS NOT NULL FROM state_workspaces
 WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, id).Scan(&current, &locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return Workspace{}, ErrNotFound
	}
	if err != nil {
		return Workspace{}, err
	}
	if locked {
		return Workspace{}, ErrLocked
	}
	if current == nil || *current != expected {
		return Workspace{}, ErrConflict
	}
	var lineage string
	var serial int64
	if err := tx.QueryRow(ctx, `SELECT lineage,serial FROM state_versions WHERE id=$1 AND workspace_id=$2`, *current, id).Scan(&lineage, &serial); err != nil {
		return Workspace{}, err
	}
	if lineage != header.Lineage || *header.Serial <= serial {
		return Workspace{}, ErrConflict
	}
	versionID, err := newID("sv-")
	if err != nil {
		return Workspace{}, err
	}
	sum := md5.Sum(contents)
	_, err = tx.Exec(ctx, `INSERT INTO state_versions(id,workspace_id,lineage,serial,md5,contents,client)
 VALUES($1,$2,$3,$4,$5,$6,'unknown')`, versionID, id, header.Lineage, *header.Serial, hex.EncodeToString(sum[:]), contents)
	if err != nil {
		return Workspace{}, err
	}
	w, err := scanWorkspace(tx.QueryRow(ctx, `UPDATE state_workspaces SET current_version=$2,updated_at=now() WHERE id=$1 RETURNING `+workspaceFields, id, versionID))
	if err != nil {
		return Workspace{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Workspace{}, err
	}
	return w, nil
}
