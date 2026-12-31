package task

import "context"

// MaxWorktreeRecords bounds the worktree records one leftover read takes.
const MaxWorktreeRecords = 5000

// WorktreeRecord is a worktree workspace's repository (its main
// checkout), root and path, as recorded.
type WorktreeRecord struct {
	Repo string
	Root string
	Path string
}

// WorktreeRecords lists every worktree workspace record, in any state, newest
// first, at most MaxWorktreeRecords; more says older ones were left out.
func (s *Store) WorktreeRecords(ctx context.Context) (_ []WorktreeRecord, more bool, _ error) {
	rows, err := s.db.QueryContext(ctx, `SELECT repo, root, path FROM workspaces WHERE kind='worktree' ORDER BY rowid DESC LIMIT ?`, MaxWorktreeRecords+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []WorktreeRecord
	for rows.Next() {
		var r WorktreeRecord
		if err := rows.Scan(&r.Repo, &r.Root, &r.Path); err != nil {
			return nil, false, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > MaxWorktreeRecords {
		return out[:MaxWorktreeRecords], true, nil
	}
	return out, false, nil
}
