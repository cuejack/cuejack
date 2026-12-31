package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// BranchPrefix starts every worktree branch Cuejack creates.
const BranchPrefix = "cuejack/"

// MaxName is the longest workspace name.
const MaxName = 48

// ErrNameTaken: a workspace not removed already has the planned name or
// path. The service picks the next free name and tries again.
var ErrNameTaken = fmt.Errorf("workspace name or path taken: %w", ErrConflict)

// NormalizeName makes a workspace name of s: lowercase ASCII letters and
// digits, every other run of characters one hyphen, no hyphen at either
// end, at most MaxName characters (cut at a hyphen when there is one). It
// reports false when nothing is left.
func NormalizeName(s string) (string, bool) {
	var b strings.Builder
	hyphen := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			if hyphen && b.Len() > 0 {
				b.WriteByte('-')
			}
			hyphen = false
			b.WriteRune(r)
		case r == '\'' || r == '’':
			// "don't" is one word.
		default:
			hyphen = true
		}
	}
	return cut(b.String(), MaxName), b.Len() > 0
}

// cut shortens a name to at most n characters, at its last hyphen within
// them when there is one.
func cut(name string, n int) string {
	if len(name) <= n {
		return name
	}
	name = name[:n]
	if i := strings.LastIndexByte(name, '-'); i > 0 {
		name = name[:i]
	}
	return strings.TrimRight(name, "-")
}

// DeriveName names a workspace from the first words of a brief: at most
// five words and 32 characters, or "work" when the brief has no ASCII word.
func DeriveName(brief string) string {
	name, ok := NormalizeName(brief)
	if !ok {
		return "work"
	}
	if words := strings.Split(name, "-"); len(words) > 5 {
		name = strings.Join(words[:5], "-")
	}
	return cut(name, 32)
}

// Suffixed is the n-th candidate for a workspace name: the name itself, then
// name-2, name-3, …, the name cut so the result stays within MaxName.
func Suffixed(name string, n int) string {
	if n <= 1 {
		return name
	}
	suffix := "-" + strconv.Itoa(n)
	return cut(name, MaxName-len(suffix)) + suffix
}

// NewWorkspaceID is the id of a new workspace. The service picks it
// before the name, which falls back to it (FallbackName).
func NewWorkspaceID() string {
	id, err := identifier("wsp_")
	if err != nil {
		panic(err)
	}
	return id
}

// FallbackName names a workspace whose display name has no ASCII letters
// or digits: "ws-" and the first 8 hex of its id.
func FallbackName(id string) string {
	return "ws-" + strings.TrimPrefix(id, "wsp_")[:8]
}

// live selects a workspace neither removed nor closed: its name, and a
// worktree's path, are taken.
const live = `state NOT IN ('removed','closed')`

// recordWorkspace records a new workspace, in its creation's or
// delegation's transaction: a worktree pending until the driver creates it,
// a directory ready at once. A name, or a worktree's path, that a live
// workspace has is ErrNameTaken.
func recordWorkspace(ctx context.Context, tx *sql.Tx, p WorkspacePlan, creator string) (Workspace, error) {
	if p.Kind == "" {
		p.Kind = WorktreeKind
	}
	if name, ok := NormalizeName(p.Name); !ok || name != p.Name || (p.Title != "" && !CheckTitle(p.Title)) || len(creator) > 256 ||
		!filepath.IsAbs(p.Repo) || (p.ID != "" && !strings.HasPrefix(p.ID, "wsp_")) {
		return Workspace{}, ErrInvalid
	}
	w := Workspace{ID: p.ID, Kind: p.Kind, Name: p.Name, Title: p.Title, Repo: p.Repo, Subdir: p.Subdir, Base: p.Base, BaseRef: p.BaseRef,
		Commit: p.Commit, Branch: p.Branch(), Root: p.Root, Path: p.Path(), State: WorkspacePending, CreatedBy: creator, CreatedAt: now()}
	switch p.Kind {
	case WorktreeKind:
		if !filepath.IsAbs(p.Root) || !short(p.Base) || len(p.Commit) < 40 || (p.Subdir != "" && !filepath.IsLocal(p.Subdir)) ||
			!filepath.IsLocal(p.Dir) || strings.ContainsRune(p.Dir, filepath.Separator) || !CheckBranch(w.Branch) {
			return Workspace{}, ErrInvalid
		}
	case DirectoryKind:
		if !cleanAbs(p.Directory) || p.Base != "" || p.BaseRef != "" || p.Commit != "" || p.Subdir != "" || p.GivenBranch != "" {
			return Workspace{}, ErrInvalid
		}
		w.Root, w.State = p.Directory, WorkspaceReady
	default:
		return Workspace{}, ErrInvalid
	}
	w.UpdatedAt = w.CreatedAt
	var taken int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM workspaces WHERE `+live+` AND (name=? OR (kind='worktree' AND path=? AND ?='worktree'))`,
		w.Name, w.Path, w.Kind).Scan(&taken); err != nil {
		return w, err
	}
	if taken > 0 {
		return w, ErrNameTaken
	}
	var err error
	if w.ID == "" {
		if w.ID, err = identifier("wsp_"); err != nil {
			return w, err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO workspaces(id,kind,name,title,repo,subdir,base,base_ref,base_commit,branch,root,path,state,created_by,
created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, w.ID, w.Kind, w.Name, w.Title, w.Repo, w.Subdir, w.Base, w.BaseRef, w.Commit,
		w.Branch, w.Root, w.Path, w.State, w.CreatedBy, w.CreatedAt, w.UpdatedAt)
	return w, err
}

// CheckBranch reports whether a branch name is one Cuejack creates: ASCII
// letters, digits and "/._-", at most 200 bytes, in the shape git accepts
// (no leading "-" or "/", no "..", "//", "/." or trailing "/", ".lock" or
// "."). The service also asks git (worktree.CheckBranch).
func CheckBranch(b string) bool {
	if b == "" || len(b) > 200 || b[0] == '-' || b[0] == '/' || b[0] == '.' || strings.HasSuffix(b, "/") || strings.HasSuffix(b, ".") ||
		strings.HasSuffix(b, ".lock") || strings.Contains(b, "..") || strings.Contains(b, "//") || strings.Contains(b, "/.") {
		return false
	}
	for _, r := range b {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '/', r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// joinWorkspace lets a new context work in an existing workspace:
// pending (its first session creates it), ready, or a kept worktree with its
// identity recorded, which makes it ready again. The caller must be allowed
// to join it (mayJoin), unless it is the owner.
func joinWorkspace(ctx context.Context, tx *sql.Tx, in Delegate) (Workspace, error) {
	w, err := scanWorkspace(tx.QueryRowContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces w WHERE w.id=?`, in.Join))
	if err != nil {
		return w, err
	}
	if ok, err := mayJoin(ctx, tx, w, in.Originator, in.Owner); err != nil {
		return w, err
	} else if !ok {
		return w, ErrNotFound
	}
	switch {
	case w.State == WorkspaceReady, w.State == WorkspacePending:
	case w.State == WorkspaceKept && w.AdminDir != "":
		if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET state='ready',detail='',force=0,updated_at=? WHERE id=?`, now(), w.ID); err != nil {
			return w, err
		}
		w.State, w.Detail, w.Force = WorkspaceReady, "", false
	default:
		return w, ErrConflict
	}
	return w, nil
}

// mayJoin reports whether an originator may use a workspace: it currently
// holds (as its role holder) a context, open or closed, that used it, or no
// context has used it yet and it created it, or the owner did (created_by
// "": the owner hands it to any agent). The owner may use any. A former
// holder after a claim is not one.
func mayJoin(ctx context.Context, q querier, w Workspace, originator string, owner bool) (bool, error) {
	if owner {
		return true, nil
	}
	var held, used int
	err := q.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE COALESCE(route,originator)=?),count(*) FROM contexts WHERE workspace_id=?`,
		originator, w.ID).Scan(&held, &used)
	return held > 0 || (used == 0 && (w.CreatedBy == "" || w.CreatedBy == originator)), err
}

// ErrAmbiguous: a display name that more than one workspace has.
var ErrAmbiguous = fmt.Errorf("more than one workspace has this name: %w", ErrInvalid)

// FindWorkspace returns the workspace ref names when the originator may use
// it (mayJoin): an id, the name of a live workspace, or the display name of
// exactly one live workspace it may use (else ErrAmbiguous). Any other is
// ErrNotFound.
func (s *Store) FindWorkspace(ctx context.Context, ref, originator string, owner bool) (Workspace, error) {
	return findWorkspace(ctx, s.db, ref, originator, owner)
}

func findWorkspace(ctx context.Context, q querier, ref, originator string, owner bool) (Workspace, error) {
	if ref == "" {
		return Workspace{}, ErrNotFound
	}
	var query string
	switch {
	case strings.HasPrefix(ref, "wsp_"):
		query = `SELECT ` + workspaceColumns + ` FROM workspaces w WHERE w.id=?`
	default:
		query = `SELECT ` + workspaceColumns + ` FROM workspaces w WHERE w.` + live + ` AND (w.name=?1 OR w.title=?1)
ORDER BY w.name=?1 DESC, w.rowid`
	}
	rows, err := q.QueryContext(ctx, query, ref)
	if err != nil {
		return Workspace{}, err
	}
	var found []Workspace
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			rows.Close()
			return Workspace{}, err
		}
		found = append(found, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Workspace{}, err
	}
	var mine []Workspace
	for _, w := range found {
		ok, err := mayJoin(ctx, q, w, originator, owner)
		if err != nil {
			return Workspace{}, err
		}
		if ok {
			if w.Name == ref || w.ID == ref {
				return w, nil
			}
			mine = append(mine, w)
		}
	}
	switch len(mine) {
	case 0:
		return Workspace{}, ErrNotFound
	case 1:
		return mine[0], nil
	}
	return Workspace{}, ErrAmbiguous
}

// WorkspaceTaken reports whether a live workspace has the name, or a live
// worktree the path.
func (s *Store) WorkspaceTaken(ctx context.Context, name, path string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM workspaces WHERE `+live+` AND (name=? OR (kind='worktree' AND path=?))`, name, path).Scan(&n)
	return n > 0, err
}

const workspaceColumns = `w.id,w.kind,w.name,w.title,w.repo,w.subdir,w.base,w.base_ref,w.base_commit,w.branch,w.root,w.path,w.state,w.detail,w.include,
w.admin_dir,w.admin_inode,w.created_by,w.force,w.created_at,w.updated_at,w.setup,w.setup_detail,w.setup_millis,w.setup_log,w.setup_tail,w.setup_source,
w.branch_tip,w.branch_repository,w.branch_repository_inode,w.admin_mark`

// scanWorkspace reads a row of workspaceColumns. An inode is stored as its
// 64 bits in SQLite's signed INTEGER (inodeArg).
func scanWorkspace(row scanner, more ...any) (Workspace, error) {
	var w Workspace
	var admin, repository int64
	err := row.Scan(append([]any{&w.ID, &w.Kind, &w.Name, &w.Title, &w.Repo, &w.Subdir, &w.Base, &w.BaseRef, &w.Commit, &w.Branch, &w.Root,
		&w.Path, &w.State, &w.Detail, &w.Include, &w.AdminDir, &admin, &w.CreatedBy, &w.Force, &w.CreatedAt, &w.UpdatedAt,
		&w.Setup.State, &w.Setup.Detail, &w.Setup.Millis, &w.Setup.Log, &w.Setup.Tail, &w.Setup.Source,
		&w.Kept.Tip, &w.Kept.Repository, &repository, &w.AdminMark}, more...)...)
	w.AdminInode, w.Kept.RepositoryInode = uint64(admin), uint64(repository)
	return w, notFound(err)
}

// inodeArg is an inode as SQLite stores it: its 64 bits as a signed
// INTEGER, so an inode above 1<<63 keeps every bit (scanWorkspace reads it
// back).
func inodeArg(ino uint64) int64 { return int64(ino) }

// workspaceOf returns a context's workspace, or nil when it has none.
func workspaceOf(ctx context.Context, q querier, contextID string) (*Workspace, error) {
	w, err := scanWorkspace(q.QueryRowContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces w JOIN contexts c ON c.workspace_id=w.id
WHERE c.id=?`, contextID))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

// withOthers adds the other open contexts that use a context's workspace
// and the task whose turn has not ended there (Workspace.TurnOf, TurnNote).
func withOthers(ctx context.Context, q querier, w *Workspace, contextID string) error {
	if w == nil {
		return nil
	}
	var err error
	if w.TurnOf, w.TurnNote, err = openTurn(ctx, q, w.ID); err != nil {
		return err
	}
	rows, err := q.QueryContext(ctx, `SELECT id FROM contexts WHERE workspace_id=? AND id<>? AND closed=0 AND `+notMemberContext+` ORDER BY sequence`, w.ID, contextID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		w.Others = append(w.Others, id)
	}
	return rows.Err()
}

// ContextTasks is an open context's tasks, as a workspace's cleanup names
// them.
type ContextTasks struct {
	ID string
	// Foreign: another originator holds the context or a task in it (the
	// holder after a claim: route, else originator, as contextByID), so
	// the caller's accept with close does not close it (CloseIfSettled).
	// Its tasks are not listed.
	Foreign bool
	// Tasks are the newest tasks, at most the limit; More counts the
	// others. Waiting counts the tasks of all in state TaskWaits;
	// Unaccepted are the ids of all in state TaskUnaccepted, oldest
	// first: an accept with close that names them closes the context
	// when Waiting is 0 (CloseIfSettled).
	Tasks      []ContextTask
	More       int
	Waiting    int
	Unaccepted []string
}

// Closable says that an accept with close of CloseIDs closes the context:
// the caller holds it and every task in it, it has a task, and no task
// waits. The close and the views that offer it decide by this one rule.
func (c ContextTasks) Closable() bool {
	return !c.Foreign && len(c.Tasks) > 0 && c.Waiting == 0
}

// CloseIDs are the task ids an accept with close names to close a
// Closable context: its reports not accepted, else its newest task.
func (c ContextTasks) CloseIDs() []string {
	if len(c.Unaccepted) > 0 {
		return c.Unaccepted
	}
	return []string{c.Tasks[0].ID}
}

// OpenContexts reads the ids of a workspace's open contexts, the newest
// limit in context order; more counts the others.
func (s *Store) OpenContexts(ctx context.Context, workspaceID string, limit int) (_ []string, more int, _ error) {
	return openContexts(ctx, s.db, workspaceID, limit)
}

func openContexts(ctx context.Context, q querier, workspaceID string, limit int) (_ []string, more int, _ error) {
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM contexts WHERE workspace_id=? AND closed=0 AND `+notMemberContext, workspaceID).Scan(&more); err != nil {
		return nil, 0, err
	}
	rows, err := q.QueryContext(ctx, `SELECT id FROM contexts WHERE workspace_id=? AND closed=0 AND `+notMemberContext+` ORDER BY sequence DESC LIMIT ?`, workspaceID, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	slices.Reverse(ids)
	return ids, more - len(ids), nil
}

// ContextTask is a task of a ContextTasks with its state for a close.
type ContextTask struct {
	ID    string
	State string
}

// The states of a ContextTask: TaskWaits, not ended or with a question,
// approval or owner wait that an accept cannot settle; TaskUnaccepted,
// ended with a report not accepted, which an accept settles;
// TaskSettled, ended and settled.
const (
	TaskWaits      = "waits"
	TaskUnaccepted = "unaccepted"
	TaskSettled    = "settled"
)

// ContextTasks reads the tasks of the contexts ids, in the order of ids,
// for originator ("" is the owner, who holds every context): per context
// the newest limit tasks with their states, and counts.
func (s *Store) ContextTasks(ctx context.Context, originator string, ids []string, limit int) ([]ContextTasks, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, ?2<>'' AND COALESCE(c.route,c.originator)<>?2, COALESCE(t.route,t.originator)<>COALESCE(c.route,c.originator), t.id, `+openTask+`,
`+taskWaits+`
FROM contexts c JOIN tasks t ON t.context_id=c.id WHERE c.id IN (SELECT value FROM json_each(?1)) ORDER BY t.sequence DESC`, jsonList(ids), originator)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[string]*ContextTasks{}
	for rows.Next() {
		var id, taskID string
		var notMine, foreignTask, open, waits bool
		if err := rows.Scan(&id, &notMine, &foreignTask, &taskID, &open, &waits); err != nil {
			return nil, err
		}
		c := byID[id]
		if c == nil {
			c = &ContextTasks{ID: id}
			byID[id] = c
		}
		c.Foreign = c.Foreign || notMine || foreignTask
		state := TaskSettled
		switch {
		case waits:
			state = TaskWaits
			c.Waiting++
		case open:
			state = TaskUnaccepted
			c.Unaccepted = append([]string{taskID}, c.Unaccepted...)
		}
		if len(c.Tasks) < limit {
			c.Tasks = append(c.Tasks, ContextTask{ID: taskID, State: state})
		} else {
			c.More++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ContextTasks, 0, len(ids))
	for _, id := range ids {
		c := byID[id]
		if c == nil {
			c = &ContextTasks{ID: id}
		}
		if c.Foreign {
			c.Tasks, c.More, c.Waiting, c.Unaccepted = nil, 0, 0, nil
		}
		out = append(out, *c)
	}
	return out, nil
}

// Workspace reads a context's workspace, or nil when it has none.
func (s *Store) Workspace(ctx context.Context, contextID string) (*Workspace, error) {
	return workspaceOf(ctx, s.db, contextID)
}

// contextEvent records a context fact (worktree, adjustment) on the context's
// latest task, so the task's event log shows it.
func contextEvent(ctx context.Context, tx *sql.Tx, contextID, kind, detail string) error {
	var taskID string
	err := tx.QueryRowContext(ctx, `SELECT id FROM tasks WHERE context_id=? ORDER BY sequence DESC LIMIT 1`, contextID).Scan(&taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return event(ctx, tx, taskID, "", kind, detail)
}

// WorkspaceReady records the identity (admin directory, its inode and mark)
// of the context's worktree that the driver created or found, and that it is
// ready, with what its .worktreeinclude copied and skipped (included, also in
// the event) and its setup as it starts: none, running, failed
// with why it cannot run, or "" for a worktree found instead of created. A
// ready worktree's identity never changes: nothing recreates one.
func (s *Store) WorkspaceReady(ctx context.Context, contextID, adminDir string, adminInode uint64, adminMark, included string, setup Setup) error {
	if adminDir == "" || adminInode == 0 {
		return ErrInvalid
	}
	switch setup.State {
	case "", SetupNone, SetupRunning, SetupFailed:
	default:
		return ErrInvalid
	}
	switch setup.Source {
	case "", SetupFromCommit, SetupFromMainCheckout:
	default:
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		w, err := workspaceOf(ctx, tx, contextID)
		switch {
		case err != nil || w == nil:
			return err
		case w.State == WorkspaceReady && w.AdminDir == adminDir && w.AdminInode == adminInode && w.AdminMark == adminMark:
			return nil
		case w.State != WorkspacePending:
			return ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET state='ready',admin_dir=?,admin_inode=?,admin_mark=?,detail='',include=?,
setup=?,setup_detail=?,setup_millis=0,setup_log=?,setup_tail=?,setup_source=?,updated_at=? WHERE id=?`,
			adminDir, inodeArg(adminInode), adminMark, included, setup.State, bound(setup.Detail, SetupDetailMax), setup.Log, bound(setup.Tail, SetupTailMax), setup.Source, now(), w.ID); err != nil {
			return err
		}
		detail := w.Path
		if included != "" {
			detail += "; " + included
		}
		if setup.State != "" && setup.State != SetupNone {
			detail += "; setup " + setup.Summary()
		}
		return contextEvent(ctx, tx, contextID, "worktree.created", detail)
	})
}

// Bounds of a setup's detail and tail in characters, within their
// columns' checks.
const (
	SetupDetailMax = 1024
	SetupTailMax   = 4096
)

// bound cuts s to at most max characters on a rune boundary, its last one
// an ellipsis when cut.
func bound(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max-1]) + "…"
}

// WorkspaceSetupDone records how a running setup ended, once:
// only a setup still running moves, with a worktree.setup event on the
// latest task of each context that uses the workspace.
func (s *Store) WorkspaceSetupDone(ctx context.Context, workspaceID string, setup Setup) error {
	switch setup.State {
	case SetupOK, SetupFailed, SetupTimedOut, SetupStopped, SetupInterrupted:
	default:
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		// The source stays as Ready recorded it.
		err := tx.QueryRowContext(ctx, `UPDATE workspaces SET setup=?,setup_detail=?,setup_millis=?,setup_log=?,setup_tail=?,updated_at=?
WHERE id=? AND setup='running' RETURNING setup_source`, setup.State, bound(setup.Detail, SetupDetailMax), setup.Millis, setup.Log, bound(setup.Tail, SetupTailMax), now(), workspaceID).Scan(&setup.Source)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		return workspaceEvent(ctx, tx, workspaceID, "worktree.setup", setup.Summary())
	})
}

// WorkspaceSetupHeld shows why a setup recorded running cannot be settled
// (its supervisor is gone, its script's group runs) as its detail, with a
// worktree.setup.held event when it changes.
func (s *Store) WorkspaceSetupHeld(ctx context.Context, workspaceID, reason string) error {
	reason = bound(reason, SetupDetailMax)
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE workspaces SET setup_detail=?,updated_at=? WHERE id=? AND setup='running' AND setup_detail<>?`,
			reason, now(), workspaceID, reason)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil
		}
		return workspaceEvent(ctx, tx, workspaceID, "worktree.setup.held", reason)
	})
}

// RunningSetups lists the workspaces whose setup is recorded running, for
// the driver's start: their supervisors may still run them.
func (s *Store) RunningSetups(ctx context.Context) ([]Workspace, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces w WHERE w.setup='running' ORDER BY w.rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workspace
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// SetupWanted reports whether a task of a context of the workspace still
// wants a turn: one that has not ended and whose cancel was not requested.
// A setup no task wants is stopped.
func (s *Store) SetupWanted(ctx context.Context, workspaceID string) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks t JOIN contexts c ON c.id=t.context_id
WHERE c.workspace_id=? AND t.cancel_requested=0 AND t.state NOT IN (?,?,?,?))`, workspaceID, Completed, Failed, Canceled, Rejected).Scan(&ok)
	return ok, err
}

// WorkspaceTrouble shows why a context's ready worktree cannot be used (its
// directory is missing, or it is no longer the one created), as its detail,
// with an event on the context when it changes; an empty detail clears it.
func (s *Store) WorkspaceTrouble(ctx context.Context, contextID, detail string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE workspaces SET detail=?,updated_at=?
WHERE id=(SELECT workspace_id FROM contexts WHERE id=?) AND state='ready' AND detail<>?`, detail, now(), contextID, detail)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 1 && detail != "" {
			return contextEvent(ctx, tx, contextID, "worktree.unusable", detail)
		}
		return nil
	})
}

// closedUnused selects workspaces to clean up: not yet cleaned (or kept,
// with the owner's forced removal), used by at least one context (an empty
// one is closed only explicitly, CloseWorkspace), every context that uses
// it closed with its session closed. Close requires every task
// to have ended.
const closedUnused = `(w.state IN ('pending','ready','cleaning') OR (w.state='kept' AND w.force=1))
AND EXISTS (SELECT 1 FROM contexts c WHERE c.workspace_id=w.id)
AND NOT EXISTS (SELECT 1 FROM contexts c LEFT JOIN sessions s ON s.context_id=c.id
WHERE c.workspace_id=w.id AND (c.closed=0 OR COALESCE(s.state,'closed')<>'closed'))`

// WorkspaceCleanups lists the workspaces to clean up (closedUnused).
func (s *Store) WorkspaceCleanups(ctx context.Context) ([]Workspace, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces w WHERE `+closedUnused+` ORDER BY w.updated_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workspace
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// WorkspaceCleaning claims a workspace for cleanup and returns it as the
// claim left it, with the sessions of every context that ever used it,
// both read in the claim's transaction: the cleanup decides from them
// alone (its kind, identity and the owner's force), never from a read
// before the claim, which a late join may have made stale. It claims
// nothing, and returns nil, when a context that uses it is open (one joined
// it) or a session of one is not closed. A claimed workspace cannot be
// joined until its cleanup is recorded, so the sessions returned are all
// there will be; a claim stays until then, and claiming again is a no-op
// that returns them again.
func (s *Store) WorkspaceCleaning(ctx context.Context, id string) (*Workspace, []string, error) {
	var claimed *Workspace
	var sessions []string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE workspaces AS w SET state='cleaning',updated_at=? WHERE w.id=? AND `+closedUnused, now(), id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return err
		}
		w, err := scanWorkspace(tx.QueryRowContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces w WHERE w.id=?`, id))
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT s.id FROM sessions s JOIN contexts c ON c.id=s.context_id WHERE c.workspace_id=? ORDER BY s.created_at`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sid string
			if err := rows.Scan(&sid); err != nil {
				return err
			}
			sessions = append(sessions, sid)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		claimed = &w
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return claimed, sessions, nil
}

// WorkspaceCleaned records a claimed workspace's cleanup: removed, kept
// with the reason, or closed (a directory workspace, which nothing
// removes), with an event on the latest task of each context that used
// it. It applies once, and ends a forced removal's request. kept, on a
// removal, is the branch the cleanup kept for a later look.
func (s *Store) WorkspaceCleaned(ctx context.Context, id, state, detail string, kept KeptBranch) error {
	switch state {
	case WorkspaceRemoved, WorkspaceKept, WorkspaceClosed:
	default:
		return ErrInvalid
	}
	if kept != (KeptBranch{}) && (state != WorkspaceRemoved || kept.Tip == "" || kept.Repository == "" || kept.RepositoryInode == 0) {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET force=0 WHERE id=? AND state=?`, id, WorkspaceCleaning); err != nil {
			return err
		}
		var now string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM workspaces WHERE id=?`, id).Scan(&now); err != nil {
			return notFoundOK(err) // no such workspace: nothing to record
		}
		if now != WorkspaceCleaning {
			return nil // recorded before: it applies once
		}
		if err := moveWorkspace(ctx, tx, id, WorkspaceCleaning, state, detail); err != nil || kept == (KeptBranch{}) {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE workspaces SET branch_tip=?,branch_repository=?,branch_repository_inode=? WHERE id=?`,
			kept.Tip, kept.Repository, inodeArg(kept.RepositoryInode), id)
		return err
	})
}

// KeptBranch is a removed workspace's branch that its cleanup kept because
// the base did not hold every commit of it then: its tip then, the
// repository's key (worktree.Repository), whose default base the later look
// reads, and its identity (the common directory's inode), so the look acts
// only in that repository. Zero when nothing waits for a look.
type KeptBranch struct {
	Tip             string
	Repository      string
	RepositoryInode uint64
}

// MaxBranchLooks bounds the kept branches one look reads.
const MaxBranchLooks = 64

// BranchLooks reads the removed workspaces whose branch waits for a later
// look, newest first, at most MaxBranchLooks: of the repository with that
// key, or of every repository when it is "".
func (s *Store) BranchLooks(ctx context.Context, repository string) ([]Workspace, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces w
WHERE w.branch_tip<>'' AND (?1='' OR w.branch_repository=?1) ORDER BY w.rowid DESC LIMIT ?2`, repository, MaxBranchLooks)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workspace
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// BranchLooked ends the wait of a kept branch that a look settled: only
// while it still waits at tip. A deleted branch adds note to the
// workspace's detail and the event worktree.branch.deleted on the latest
// task of each context that used it; any other end (gone, moved, symbolic,
// checked out) only ends the wait.
func (s *Store) BranchLooked(ctx context.Context, id, tip string, deleted bool, note string) error {
	if tip == "" {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		q := `UPDATE workspaces SET branch_tip='',branch_repository='',branch_repository_inode=0 WHERE id=? AND branch_tip=?`
		args := []any{id, tip}
		if deleted {
			q = `UPDATE workspaces SET branch_tip='',branch_repository='',branch_repository_inode=0,detail=detail||'; then '||?,updated_at=? WHERE id=? AND branch_tip=?`
			args = []any{note, now(), id, tip}
		}
		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 || !deleted {
			return nil
		}
		return workspaceEvent(ctx, tx, id, "worktree.branch.deleted", note)
	})
}

// VanishedDetail is the detail of a kept workspace that was removed
// outside Cuejack.
const VanishedDetail = "removed outside Cuejack: its directory and branch no longer exist"

// RecordVanished records as removed each kept workspace for which gone
// reports that its directory and branch no longer exist (worktree.Vanished),
// with an event on the latest task of each context that used it. It
// removes nothing; a workspace joined meanwhile (no longer kept) is left as
// it is. It returns how many it recorded.
func (s *Store) RecordVanished(ctx context.Context, gone func(Workspace) bool) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces w WHERE w.state='kept' ORDER BY w.rowid`)
	if err != nil {
		return 0, err
	}
	var kept []Workspace
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		kept = append(kept, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, w := range kept {
		if !gone(w) {
			continue
		}
		if err := s.inTx(ctx, func(tx *sql.Tx) error {
			return moveWorkspace(ctx, tx, w.ID, WorkspaceKept, WorkspaceRemoved, VanishedDetail)
		}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// moveWorkspace moves a workspace from one state to another with its
// detail, and adds the event to each context that used it; it does nothing
// when the workspace is no longer in the from state.
func moveWorkspace(ctx context.Context, tx *sql.Tx, id, from, state, detail string) error {
	res, err := tx.ExecContext(ctx, `UPDATE workspaces SET state=?,detail=?,updated_at=? WHERE id=? AND state=?`,
		state, detail, now(), id, from)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	return workspaceEvent(ctx, tx, id, "worktree."+state, detail)
}

// waiting says why a task that starts once its workspace is idle
// (StartWorkspaceIdle) cannot start now, or "" when nothing in
// its workspace holds it or it does not wait so: a task of the workspace
// that waits so and was delegated before it, then a task it references in
// another context of the workspace that has neither ended nor a report of
// its current attempt (a no-report idle does not let it start), then, by
// the ledger's own evidence only, an attempt of a session in the workspace
// that has not settled (pending, running, waiting on an approval,
// uncertain). NextAttempt reads it in its transaction.
func waiting(ctx context.Context, q querier, t Task) (string, error) {
	w, err := waitFor(ctx, q, t)
	return w.Text, err
}

// Kinds of a workspace wait (WorkspaceWait.Kind).
const (
	WaitQueue      = "queue"      // an earlier task waits for the workspace too
	WaitReport     = "report"     // a referenced task has not reported
	WaitTurn       = "turn"       // a turn runs in the workspace
	WaitBackground = "background" // a task there waits for its own background work
)

// WorkspaceWait is why a task waits for its workspace: the sentence
// waiting gives, its kind and the task that holds it.
type WorkspaceWait struct {
	Text, Kind, On string
}

// waitFor is waiting's answer with its kind and holder.
func waitFor(ctx context.Context, q querier, t Task) (WorkspaceWait, error) {
	if t.Start != StartWorkspaceIdle || t.State != Submitted || t.AttemptID != "" || t.CancelRequested {
		return WorkspaceWait{}, nil
	}
	var id, name, other string
	err := q.QueryRowContext(ctx, `SELECT w.id,w.name FROM workspaces w JOIN contexts c ON c.workspace_id=w.id WHERE c.id=?`, t.ContextID).Scan(&id, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkspaceWait{}, nil
	}
	if err != nil {
		return WorkspaceWait{}, err
	}
	err = q.QueryRowContext(ctx, `SELECT t.id FROM tasks t JOIN contexts c ON c.id=t.context_id WHERE c.workspace_id=? AND t.start=?
AND t.state=? AND t.cancel_requested=0 AND t.sequence<? ORDER BY t.sequence LIMIT 1`, id, StartWorkspaceIdle, Submitted, t.Sequence).Scan(&other)
	switch {
	case err == nil:
		return WorkspaceWait{fmt.Sprintf("Waits for task %s, which also waits for workspace %s and was delegated first.", other, name), WaitQueue, other}, nil
	case !errors.Is(err, sql.ErrNoRows):
		return WorkspaceWait{}, err
	}
	err = q.QueryRowContext(ctx, `SELECT r.reference_id FROM task_references r JOIN tasks t ON t.id=r.reference_id JOIN contexts c ON c.id=t.context_id
WHERE r.task_id=? AND c.workspace_id=? AND t.context_id!=? AND t.state NOT IN (?,?,?,?)
AND NOT EXISTS (SELECT 1 FROM results WHERE attempt_id=t.current_attempt) ORDER BY r.position LIMIT 1`,
		t.ID, id, t.ContextID, Completed, Failed, Canceled, Rejected).Scan(&other)
	switch {
	case err == nil:
		return WorkspaceWait{fmt.Sprintf("Waits for a report of task %s, which it references and which works in workspace %s.", other, name), WaitReport, other}, nil
	case !errors.Is(err, sql.ErrNoRows):
		return WorkspaceWait{}, err
	}
	other, note, err := openTurn(ctx, q, id)
	switch {
	case err != nil:
		return WorkspaceWait{}, err
	case other != "":
		return WorkspaceWait{fmt.Sprintf("Waits until no turn runs in workspace %s. %s", name, turnWait(other, note)), WaitTurn, other}, nil
	}
	// Its executor can still wake and work in the workspace.
	err = q.QueryRowContext(ctx, `SELECT `+publicTask+` FROM tasks t JOIN attempts a ON a.id=t.current_attempt JOIN sessions s ON s.id=a.session_id
JOIN contexts c ON c.id=t.context_id WHERE c.workspace_id=? AND `+heldSQL+` ORDER BY t.sequence LIMIT 1`, id).Scan(&other)
	if errors.Is(err, sql.ErrNoRows) {
		// A swarm member's running cycle holds the workspace whatever its
		// task's state (swarm-end.md).
		err = q.QueryRowContext(ctx, `SELECT m.parent_task FROM sessions s JOIN swarm_members m ON m.context_id=s.context_id
JOIN contexts c ON c.id=s.context_id WHERE c.workspace_id=? AND `+memberCycle+` ORDER BY m.position LIMIT 1`, id).Scan(&other)
	}
	switch {
	case err == nil:
		return WorkspaceWait{fmt.Sprintf("Waits until no turn runs in workspace %s. Task %s waits for its own background work.", name, other), WaitBackground, other}, nil
	case !errors.Is(err, sql.ErrNoRows):
		return WorkspaceWait{}, err
	}
	return WorkspaceWait{}, nil
}

// NewerOpen is what a new task that starts once its workspace is idle and
// references tasks learns in its delegation's transaction: the newest open
// task (submitted, working, input-required) its originator holds in another
// context of the workspace, and the newest of its references, each with its
// ledger sequence (arrival order). The service decides from them whether the
// references are older than work still open there.
type NewerOpen struct {
	TaskID, State   string
	Sequence        int64
	NewestReference int64
}

// newerOpen reads t's NewerOpen in tx, or nil when no such open task exists
// or t has no workspace.
func newerOpen(ctx context.Context, q querier, t Task, originator string) (*NewerOpen, error) {
	var n NewerOpen
	err := q.QueryRowContext(ctx, `SELECT t.id,t.state,t.sequence FROM tasks t JOIN contexts c ON c.id=t.context_id
WHERE c.workspace_id=(SELECT workspace_id FROM contexts WHERE id=?) AND t.context_id!=? AND COALESCE(t.route,t.originator)=?
AND t.state IN (?,?,?) ORDER BY t.sequence DESC LIMIT 1`, t.ContextID, t.ContextID, originator, Submitted, Working, InputRequired).Scan(&n.TaskID, &n.State, &n.Sequence)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(t.sequence),0) FROM task_references r JOIN tasks t ON t.id=r.reference_id WHERE r.task_id=?`,
		t.ID).Scan(&n.NewestReference); err != nil {
		return nil, err
	}
	return &n, nil
}
