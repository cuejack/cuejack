package task

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"
)

// RepoBase is a repository's default base: the ref a new worktree in the
// repository starts from when its delegation names no base. Repository is the
// repository key; SetBy is the originator whose delegation set it.
type RepoBase struct {
	Repository string `json:"repository"`
	Ref        string `json:"ref"`
	SetBy      string `json:"setBy"`
	SetAt      string `json:"setAt"`
}

// validRef is a default base's form; the service checks it names a commit.
func validRef(ref string) bool {
	return ref != "" && len(ref) <= 256 && !strings.HasPrefix(ref, "-") && !strings.ContainsFunc(ref, unicode.IsControl)
}

// RepoBase reads a repository's default base; none is ErrNotFound.
func (s *Store) RepoBase(ctx context.Context, repository string) (RepoBase, error) {
	b := RepoBase{Repository: repository}
	err := s.db.QueryRowContext(ctx, `SELECT ref,set_by,set_at FROM repo_bases WHERE repository=?`, repository).Scan(&b.Ref, &b.SetBy, &b.SetAt)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	return b, err
}

// RepoBases lists every repository's default base, by repository.
func (s *Store) RepoBases(ctx context.Context) ([]RepoBase, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT repository,ref,set_by,set_at FROM repo_bases ORDER BY repository`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RepoBase{}
	for rows.Next() {
		var b RepoBase
		if err := rows.Scan(&b.Repository, &b.Ref, &b.SetBy, &b.SetAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ClearRepoBase removes a repository's default base and returns it; none
// is ErrNotFound.
func (s *Store) ClearRepoBase(ctx context.Context, repository string) (RepoBase, error) {
	var out RepoBase
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		out = RepoBase{Repository: repository}
		err := tx.QueryRowContext(ctx, `DELETE FROM repo_bases WHERE repository=? RETURNING ref,set_by,set_at`, repository).Scan(&out.Ref, &out.SetBy, &out.SetAt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return out, err
}

// setRepoBase makes ref the repository's default base in a delegation's
// transaction, set by its originator now.
func setRepoBase(ctx context.Context, tx *sql.Tx, repository, ref, originator string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO repo_bases(repository,ref,set_by,set_at) VALUES(?,?,?,?)
ON CONFLICT(repository) DO UPDATE SET ref=excluded.ref,set_by=excluded.set_by,set_at=excluded.set_at`, repository, ref, originator, now())
	return err
}
