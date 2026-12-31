package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CreateWorkspace is a request for a workspace of its own, before any
// context works in it. Originator is its creator ("" for the owner without
// one, with Owner set). The fields Name to Worktree are the request as
// given, its digest; Plan is the workspace the service resolved from them.
type CreateWorkspace struct {
	Originator string
	Owner      bool
	Key        string
	// Recent, when set, makes a request without a caller's key return an
	// identical request of the originator recorded within this window.
	Recent   time.Duration
	Name     string
	Branch   string
	Base     string
	Cwd      string
	Worktree *bool
	Plan     *WorkspacePlan
}

// creator reports whether the request names a creator: an originator, or
// the owner without one.
func (in CreateWorkspace) creator() bool {
	return short(in.Originator) || (in.Owner && in.Originator == "")
}

func (in CreateWorkspace) digest() string {
	return digest(struct {
		Name, Branch, Base, Cwd string
		Worktree                *bool
	}{in.Name, in.Branch, in.Base, in.Cwd, in.Worktree})
}

// ExistingWorkspace returns the workspace an earlier identical creation
// made: by key (other content is ErrConflict) or, with Recent set, within
// that window. No match is ErrNotFound. A retry finds it before anything
// is resolved again.
func (s *Store) ExistingWorkspace(ctx context.Context, in CreateWorkspace) (Workspace, error) {
	if !in.creator() || !short(in.Key) {
		return Workspace{}, ErrInvalid
	}
	id, err := existingWorkspace(ctx, s.db, in)
	if err == nil && id == "" {
		err = ErrNotFound
	}
	if err != nil {
		return Workspace{}, err
	}
	return scanWorkspace(s.db.QueryRowContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces w WHERE w.id=?`, id))
}

func existingWorkspace(ctx context.Context, q querier, in CreateWorkspace) (string, error) {
	var id, old string
	err := q.QueryRowContext(ctx, `SELECT id,request_digest FROM workspaces WHERE created_by=? AND request_key=?`, in.Originator, in.Key).Scan(&id, &old)
	switch {
	case err == nil && old != in.digest():
		return "", ErrConflict
	case err == nil:
		return id, nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", err
	case in.Recent <= 0:
		return "", nil
	}
	return recent(ctx, q, recentWorkspace, in.Originator, in.digest(), recentSince(in.Recent))
}

// CreateWorkspace records a workspace no context works in yet: a worktree
// pending until the first session in it starts, or a directory, ready. A
// repeat returns the original (ExistingWorkspace), and deduplicated says
// so. A taken name is ErrNameTaken: the service picks the next one.
func (s *Store) CreateWorkspace(ctx context.Context, in CreateWorkspace) (_ Workspace, deduplicated bool, _ error) {
	if !in.creator() || !short(in.Key) || in.Plan == nil || in.Recent < 0 {
		return Workspace{}, false, ErrInvalid
	}
	var out Workspace
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		id, err := existingWorkspace(ctx, tx, in)
		if err != nil {
			return err
		}
		if id == "" {
			if out, err = recordWorkspace(ctx, tx, *in.Plan, in.Originator); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE workspaces SET request_key=?,request_digest=? WHERE id=?`, in.Key, in.digest(), out.ID)
			return err
		}
		deduplicated = in.Recent > 0
		out, err = scanWorkspace(tx.QueryRowContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces w WHERE w.id=?`, id))
		return err
	})
	return out, deduplicated, err
}

// WorkspaceItem is a workspace in a list: Others holds the open contexts
// that use it, and Used how many contexts ever did.
type WorkspaceItem struct {
	Workspace
	Used int
}

// MaxWorkspaces bounds a workspace list.
const MaxWorkspaces = 200

// Workspaces lists, newest first, the workspaces an originator may use
// (mayJoin; the owner: every one): live ones, or with all every one, at
// most MaxWorkspaces.
func (s *Store) Workspaces(ctx context.Context, originator string, owner, all bool) ([]WorkspaceItem, error) {
	where := `w.` + live
	if all {
		where = `1`
	}
	if !owner {
		where += ` AND (EXISTS (SELECT 1 FROM contexts c WHERE c.workspace_id=w.id AND COALESCE(c.route,c.originator)=?1)
OR (w.created_by IN (?1,'') AND NOT EXISTS (SELECT 1 FROM contexts c WHERE c.workspace_id=w.id)))`
	}
	return s.workspaceItems(ctx, where+` ORDER BY w.rowid DESC LIMIT ?2`, originator, MaxWorkspaces)
}

// WorkspaceItem reads one workspace as a list shows it.
func (s *Store) WorkspaceItem(ctx context.Context, id string) (WorkspaceItem, error) {
	list, err := s.workspaceItems(ctx, `w.id=?`, id)
	if err == nil && len(list) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return WorkspaceItem{}, err
	}
	return list[0], nil
}

func (s *Store) workspaceItems(ctx context.Context, where string, args ...any) ([]WorkspaceItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+workspaceColumns+`,
COALESCE((SELECT group_concat(id) FROM (SELECT id FROM contexts WHERE workspace_id=w.id AND closed=0 ORDER BY sequence)),''),
(SELECT count(*) FROM contexts WHERE workspace_id=w.id)
FROM workspaces w WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkspaceItem{}
	for rows.Next() {
		var it WorkspaceItem
		var open string
		if it.Workspace, err = scanWorkspace(rows, &open, &it.Used); err != nil {
			return nil, err
		}
		if open != "" {
			it.Others = strings.Split(open, ",")
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// Errors of CloseWorkspace; each is a conflict.
var (
	ErrWorkspaceInUse = fmt.Errorf("a context that uses the workspace is open: %w", ErrConflict)
	ErrWorkspaceKept  = fmt.Errorf("the workspace was kept with work the base lacks: %w", ErrConflict)
	ErrNoWorktree     = fmt.Errorf("the kept workspace has no recorded worktree: %w", ErrConflict)
)

// CloseWorkspace is a request to close a workspace. Force (owner only)
// removes a kept worktree with the work it keeps.
type CloseWorkspace struct {
	ID         string
	Originator string
	Owner      bool
	Force      bool
}

// CloseWorkspace closes a workspace no open context uses. An
// empty one (no context ever used it) is closed at once: nothing was
// created for it. One that contexts used closes with its last context
// (closedUnused); a kept one stays kept unless the owner forces its
// removal, which the driver runs. It returns the workspace as it is now; a
// removed or closed one is returned unchanged.
func (s *Store) CloseWorkspace(ctx context.Context, in CloseWorkspace) (Workspace, error) {
	if !in.Owner && in.Force {
		return Workspace{}, ErrDenied
	}
	var out Workspace
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		w, err := scanWorkspace(tx.QueryRowContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces w WHERE w.id=?`, in.ID))
		if err != nil {
			return err
		}
		if ok, err := mayJoin(ctx, tx, w, in.Originator, in.Owner); err != nil {
			return err
		} else if !ok {
			return ErrNotFound
		}
		out = w
		if w.State == WorkspaceRemoved || w.State == WorkspaceClosed {
			return nil
		}
		var open, used int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE closed=0),count(*) FROM contexts WHERE workspace_id=?`, w.ID).Scan(&open, &used); err != nil {
			return err
		}
		if open > 0 {
			return ErrWorkspaceInUse
		}
		switch {
		case used == 0 && !in.Owner && w.CreatedBy != in.Originator:
			return ErrDenied // the owner's: only the owner closes it
		case used == 0:
			// Nothing was created for it: no session ever started in it.
			who := "its creator"
			if in.Owner {
				who = "the owner"
			}
			if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET state='closed',detail=?,updated_at=? WHERE id=?`,
				"closed by "+who+" before any agent worked in it", now(), w.ID); err != nil {
				return err
			}
		case w.State == WorkspaceKept && in.Force:
			if w.AdminDir == "" {
				return ErrNoWorktree
			}
			if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET force=1,updated_at=? WHERE id=?`, now(), w.ID); err != nil {
				return err
			}
			if err := workspaceEvent(ctx, tx, w.ID, "worktree.force", "the owner asked to remove the kept worktree with its work"); err != nil {
				return err
			}
		case w.State == WorkspaceKept:
			return ErrWorkspaceKept
		}
		out, err = scanWorkspace(tx.QueryRowContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces w WHERE w.id=?`, w.ID))
		return err
	})
	return out, err
}

// workspaceEvent adds an event to the latest task of each context that used
// the workspace.
func workspaceEvent(ctx context.Context, tx *sql.Tx, id, kind, detail string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM contexts WHERE workspace_id=? ORDER BY sequence`, id)
	if err != nil {
		return err
	}
	var contexts []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			rows.Close()
			return err
		}
		contexts = append(contexts, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range contexts {
		if err := contextEvent(ctx, tx, c, kind, detail); err != nil {
			return err
		}
	}
	return nil
}
