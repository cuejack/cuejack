package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// workspaceSpec is a new workspace as asked for, by its creator or by a
// delegation that creates one: a display name in any language (title) and the
// source of its slug, an explicit branch, a base, and a worktree (on by
// default) or the directory cwd itself.
type workspaceSpec struct {
	title    string
	slug     string // what the slug comes from when not the title
	slugFrom string // the brief when no name is given: its first words
	branch   string
	base     string
	// setDefault: base becomes the repository's default.
	setDefault bool
	cwd        string
	worktree   *bool
}

// NotInGit is why a new workspace is a directory when worktree was not given.
const NotInGit = "cwd is not inside a git repository"

// Where a new worktree's base came from.
const (
	BaseGiven       = "given"
	BaseRepoDefault = "repository default"
	BaseSetDefault  = "repository default, set by this call"
	BaseCurrent     = "current branch"
)

// newWorkspace resolves a new workspace: delegate's and workspace create's
// one code path. A worktree is branched from the given base, the repository's
// default base or the current branch of the repository at cwd, at the commit
// resolved now. worktree false is cwd itself; so is a cwd outside a
// repository when worktree, base and branch were not given, and the plan says
// why. Else a cwd outside a repository is an explicit error. The slug is the
// title's, else the brief's first words, else ws-<id>; freeName picks the
// first free one from it. root is the configuration's worktreeRoot, empty for
// the daemon's.
func (s *Service) newWorkspace(ctx context.Context, in workspaceSpec, root string) (*task.WorkspacePlan, error) {
	off := in.worktree != nil && !*in.worktree
	if off && (in.base != "" || in.branch != "") {
		var causes []task.Cause
		if in.base != "" {
			causes = append(causes, task.Cause{Field: "base", Rule: task.RuleNotWith, Given: in.base, With: "worktree false"})
		}
		if in.branch != "" {
			causes = append(causes, task.Cause{Field: "branch", Rule: task.RuleNotWith, Given: in.branch, With: "worktree false"})
		}
		return nil, refused(causes)
	}
	switch {
	case in.title != "" && !task.CheckTitle(in.title):
		return nil, badTitle(in.title)
	}
	p := &task.WorkspacePlan{ID: task.NewWorkspaceID(), Title: in.title}
	if in.slug == "" {
		in.slug = in.title
	}
	slug, ok := task.NormalizeName(in.slug)
	if _, words := task.NormalizeName(in.slugFrom); in.slug == "" && words {
		slug, ok = task.DeriveName(in.slugFrom), true
	}
	if !ok {
		slug = task.FallbackName(p.ID)
	}
	p.Name = slug
	if off {
		return directoryPlan(ctx, p, in.cwd)
	}
	// The base: the given one, else the repository's default, else the
	// current branch.
	base, source := in.base, BaseGiven
	if in.setDefault {
		source = BaseSetDefault
	}
	if base == "" {
		switch d, err := s.store.RepoBase(ctx, worktree.Repository(ctx, in.cwd)); {
		case err == nil:
			base, source = d.Ref, BaseRepoDefault
		case errors.Is(err, task.ErrNotFound):
			source = BaseCurrent
		default:
			return nil, translate(err, messages{})
		}
	}
	b, err := worktree.Resolve(ctx, in.cwd, base)
	switch {
	case errors.Is(err, worktree.ErrNotRepo) && in.worktree == nil && in.base == "" && in.branch == "" && !in.setDefault:
		p.DirectoryWhy = NotInGit
		return directoryPlan(ctx, p, in.cwd)
	case errors.Is(err, worktree.ErrNotRepo) && in.worktree != nil:
		return nil, fail(InvalidArgument, NotInGit+"; omit worktree, or give worktree false, to work in cwd itself")
	case errors.Is(err, worktree.ErrNotRepo):
		return nil, fail(InvalidArgument, NotInGit+": base, branch and defaultBase need one")
	case errors.Is(err, worktree.ErrCheck):
		// Unknown is not outside git: no directory fallback.
		return nil, fail(InvalidArgument, clean(gitText(err), 400)+"; fix the repository, then call again")
	case errors.Is(err, worktree.ErrBase) && source == BaseRepoDefault:
		return nil, fail(InvalidArgument, "the repository default base: "+err.Error()+
			"; give base, or give base with defaultBase true to change the default")
	case errors.Is(err, worktree.ErrBase):
		return nil, fail(InvalidArgument, err.Error())
	case err != nil:
		return nil, translate(err, messages{})
	}
	if root == "" {
		root = s.worktreeRoot
	}
	if root == "" {
		return nil, fail(Unavailable, "this daemon has no worktree root; give worktree false")
	}
	p.BaseSource = source
	if in.branch != "" {
		if !task.CheckBranch(in.branch) || !worktree.CheckBranch(ctx, b.Repo, in.branch) {
			return nil, fail(InvalidArgument, "branch must be a new git branch name of ASCII letters, digits and / . _ -")
		}
		if worktree.BranchExists(ctx, b.Repo, in.branch) {
			return nil, fail(Conflict, "branch "+quote(in.branch)+" exists; give another branch, or omit branch")
		}
	}
	dir, ok := task.NormalizeName(worktree.RepoName(ctx, b.Repo))
	if !ok {
		dir = "repo"
	}
	p.Kind, p.Root, p.Dir, p.GivenBranch = task.WorktreeKind, root, dir, in.branch
	p.Repo, p.Subdir, p.Base, p.BaseRef, p.Commit = b.Repo, b.Subdir, b.Name, b.Ref, b.Commit
	return p, nil
}

// directoryPlan makes p a directory workspace: cwd itself.
func directoryPlan(ctx context.Context, p *task.WorkspacePlan, cwd string) (*task.WorkspacePlan, error) {
	p.Kind, p.Directory, p.Repo = task.DirectoryKind, cwd, worktree.Repository(ctx, cwd)
	if !strings.HasPrefix(p.Repo, "/") {
		return nil, notDirectory(cwd)
	}
	return p, nil
}

// freeName gives a new workspace the first of name, name-2, …, name-100,
// ws-<id>
// that no live workspace in the ledger has and, for a worktree, whose
// branch the repository does not have and whose directory does not exist:
// a new workspace never takes over a branch or a directory. A branch the
// creator named is checked when the workspace is resolved, and again by
// the driver when it creates the worktree.
func (s *Service) freeName(ctx context.Context, p *task.WorkspacePlan, name string) error {
	for n := 1; n <= 100; n++ {
		p.Name = task.Suffixed(name, n)
		taken, err := s.store.WorkspaceTaken(ctx, p.Name, p.Path())
		if err != nil {
			return translate(err, messages{})
		}
		if taken {
			continue
		}
		if p.Kind == task.DirectoryKind {
			return nil
		}
		if p.GivenBranch == "" && worktree.BranchExists(ctx, p.Repo, p.Branch()) {
			continue
		}
		if _, err := os.Lstat(p.Path()); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	// Past name-100, the id's name, which no other workspace has.
	if p.Name = task.FallbackName(p.ID); p.Kind == task.DirectoryKind {
		return nil
	}
	if taken, err := s.store.WorkspaceTaken(ctx, p.Name, p.Path()); err != nil {
		return translate(err, messages{})
	} else if !taken && (p.GivenBranch != "" || !worktree.BranchExists(ctx, p.Repo, p.Branch())) {
		if _, err := os.Lstat(p.Path()); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	return fail(Unavailable, "no free workspace name from "+quote(name)+"; give another name")
}

// workspacePlan resolves a new context's workspace: an existing one to join
// (in.Workspace, joinable), or a new one (newWorkspace) named by the
// delegation's name, else its title, else from its brief. Continuing a
// context resolves nothing: the context keeps its workspace. A new
// workspace's name is the stem freeName picks from.
func (s *Service) workspacePlan(ctx context.Context, role Role, in DelegateRequest, root string) (*task.WorkspacePlan, string, error) {
	off := in.Worktree != nil && !*in.Worktree
	if in.Workspace != "" && (in.Base != "" || off) {
		var causes []task.Cause
		if in.Base != "" {
			causes = append(causes, task.Cause{Field: "base", Rule: task.RuleNotWith, Given: in.Base, With: "workspace"})
		}
		if off {
			causes = append(causes, task.Cause{Field: "worktree false", Rule: task.RuleNotWith, With: "workspace"})
		}
		return nil, "", refused(causes)
	}
	// Requests the ledger refuses anyway get its error, not a git probe.
	if in.ContextID != "" || in.Cwd == "" || strings.TrimSpace(in.Brief) == "" {
		return nil, "", nil
	}
	if in.Workspace != "" {
		id, err := s.joinable(ctx, role, in.Workspace, in.Originator, in.Cwd)
		return nil, id, err
	}
	// The workspace is named after the agent: its title, else its name, and
	// its slug comes from the name when there is one.
	title := in.Title
	if title == "" {
		title = in.Name
	}
	p, err := s.newWorkspace(ctx, workspaceSpec{title: title, slug: in.Name, slugFrom: in.Brief, branch: in.Branch, base: in.Base,
		setDefault: in.DefaultBase, cwd: in.Cwd, worktree: in.Worktree}, root)
	return p, "", err
}

// joinable returns the id of the workspace a new context joins: one the
// caller may use (any for the owner), pending, ready, or a kept worktree that
// was created, whose directory is still the one created for it, in cwd's
// repository (a directory workspace: cwd's repository or directory).
func (s *Service) joinable(ctx context.Context, role Role, ref, originator, cwd string) (string, error) {
	w, err := s.findWorkspace(ctx, role, ref, originator)
	if err != nil {
		return "", err
	}
	q := quote(ref)
	switch {
	case w.State == task.WorkspaceCleaning:
		return "", fail(Conflict, "workspace "+q+" is being cleaned up: its contexts closed")
	case w.State == task.WorkspaceRemoved, w.State == task.WorkspaceClosed:
		return "", fail(Conflict, "workspace "+q+" is "+w.State+": "+w.Detail)
	case w.State == task.WorkspaceKept && w.AdminDir == "":
		return "", fail(Conflict, "workspace "+q+" has no worktree to join: "+w.State+" ("+w.Detail+")")
	}
	where := w.Path
	switch {
	case w.Kind == task.DirectoryKind:
		if st, err := os.Stat(w.Path); err != nil || !st.IsDir() {
			return "", fail(Conflict, "workspace "+q+" cannot be used: its directory is missing")
		}
	case w.State == task.WorkspacePending:
		where = w.Repo // not created yet: its first session creates it
	default:
		if err := worktree.Check(ctx, plan(w)); err != nil {
			return "", fail(Conflict, "workspace "+q+" cannot be used: "+err.Error())
		}
	}
	if worktree.Repository(ctx, cwd) != worktree.Repository(ctx, where) {
		return "", fail(InvalidArgument, "workspace "+q+" is in another repository than cwd")
	}
	return w.ID, nil
}

// findWorkspace resolves a workspace reference for the caller.
func (s *Service) findWorkspace(ctx context.Context, role Role, ref, originator string) (task.Workspace, error) {
	w, err := s.store.FindWorkspace(ctx, ref, originator, role == Owner)
	switch {
	case errors.Is(err, task.ErrAmbiguous):
		return w, fail(InvalidArgument, "More than one workspace has the name "+quote(ref)+". Give its id.")
	case errors.Is(err, task.ErrNotFound):
		return w, fail(NotFound, "workspace "+quote(ref)+" names no workspace that you created or that a context you hold uses")
	case err != nil:
		return w, translate(err, messages{})
	}
	return w, nil
}

// CreateWorkspace creates a workspace before any agent works in it: delegate
// agents into it with workspace. Its creator is the caller; while no context
// has used it, only its creator and the owner may use or close it. Without a
// key, an identical request of the originator within KeylessWindow returns
// the original, marked deduplicated.
func (s *Service) CreateWorkspace(ctx context.Context, role Role, in WorkspaceCreateRequest) (CreatedWorkspace, error) {
	if err := require(role, Agent, "workspace create"); err != nil {
		return CreatedWorkspace{}, err
	}
	who, err := originator(role, in.Originator)
	if err != nil {
		return CreatedWorkspace{}, err
	}
	var recent time.Duration
	if in.Key == "" {
		in.Key, recent = task.NewKey(), KeylessWindow
	}
	req := task.CreateWorkspace{Originator: who, Owner: role == Owner, Key: in.Key, Recent: recent, Name: in.Name, Branch: in.Branch,
		Base: in.Base, Cwd: in.Cwd, Worktree: in.Worktree}
	if len(in.Key) > 256 {
		return CreatedWorkspace{}, fail(InvalidArgument, "key must be at most 256 bytes")
	}
	switch w, err := s.store.ExistingWorkspace(ctx, req); {
	case err == nil:
		return CreatedWorkspace{Workspace: *wireWorkspace(&w, role), Key: in.Key, Deduplicated: recent > 0}, nil
	case errors.Is(err, task.ErrConflict):
		return CreatedWorkspace{}, fail(Conflict, "the key was already used for a different workspace; reuse every field, or choose a new key")
	case !errors.Is(err, task.ErrNotFound):
		return CreatedWorkspace{}, translate(err, messages{})
	}
	if strings.TrimSpace(in.Name) == "" {
		return CreatedWorkspace{}, fail(InvalidArgument, "name is required: the workspace's display name, in any language")
	}
	if !strings.HasPrefix(in.Cwd, "/") {
		return CreatedWorkspace{}, fail(InvalidArgument, "cwd must be an absolute directory: the repository to branch from, or the directory itself (with worktree false, or outside git)")
	}
	if st, err := os.Stat(in.Cwd); err != nil || !st.IsDir() {
		return CreatedWorkspace{}, notDirectory(in.Cwd)
	}
	plan, err := s.newWorkspace(ctx, workspaceSpec{title: in.Name, branch: in.Branch, base: in.Base, cwd: in.Cwd, worktree: in.Worktree}, "")
	if err != nil {
		return CreatedWorkspace{}, err
	}
	req.Plan = plan
	stem := plan.Name
	var out task.Workspace
	var dedup bool
	for try := 0; ; try++ {
		if err := s.freeName(ctx, plan, stem); err != nil {
			return CreatedWorkspace{}, err
		}
		out, dedup, err = s.store.CreateWorkspace(ctx, req)
		if !errors.Is(err, task.ErrNameTaken) || try == 3 {
			break
		}
	}
	if err != nil {
		return CreatedWorkspace{}, translate(err, messages{invalid: "The workspace is not valid. Give a title of one line, at most " + strconv.Itoa(task.MaxTitle) + " characters.",
			conflict: "the key was already used for a different workspace, or the name or path is taken; choose a new key or another name"})
	}
	w := *wireWorkspace(&out, role)
	if !dedup {
		w.BaseSource, w.DirectoryWhy = plan.BaseSource, plan.DirectoryWhy
	}
	return CreatedWorkspace{Workspace: w, Key: in.Key, Deduplicated: dedup}, nil
}

// Workspaces lists the workspaces the caller may use: those it created that
// no context used yet and those of contexts it holds (the owner: all), newest
// first; all adds those removed or closed.
func (s *Service) Workspaces(ctx context.Context, role Role, in WorkspacesQuery) (WorkspaceList, error) {
	if err := require(role, Agent, "workspace list"); err != nil {
		return WorkspaceList{}, err
	}
	who, err := originator(role, in.Originator)
	if err != nil {
		return WorkspaceList{}, err
	}
	list, err := s.store.Workspaces(ctx, who, role == Owner && who == "", in.All)
	if err != nil {
		return WorkspaceList{}, translate(err, messages{})
	}
	out := WorkspaceList{Workspaces: []Workspace{}}
	for _, it := range list {
		out.Workspaces = append(out.Workspaces, wireItem(it, role))
	}
	if role == Owner {
		if out.Untracked, out.UntrackedCut, err = s.untracked(ctx); err != nil {
			return WorkspaceList{}, translate(err, messages{})
		}
	}
	return out, nil
}

// Workspace reads one workspace the caller may use.
func (s *Service) Workspace(ctx context.Context, role Role, ref string, in OriginatorRequest) (Workspace, error) {
	if err := require(role, Agent, "workspace show"); err != nil {
		return Workspace{}, err
	}
	who, err := originator(role, in.Originator)
	if err != nil {
		return Workspace{}, err
	}
	w, err := s.findWorkspace(ctx, role, ref, who)
	if err != nil {
		return Workspace{}, err
	}
	it, err := s.store.WorkspaceItem(ctx, w.ID)
	if err != nil {
		return Workspace{}, translate(err, messages{})
	}
	out := wireItem(it, role)
	// The owner reads a kept worktree's reasons as the cleanup's own checks
	// give them now, never from the recorded text.
	if role == Owner && w.State == task.WorkspaceKept && w.Kind != task.DirectoryKind {
		out.CleanupNow, _ = s.cleanupNow(ctx, who, "", &w, s.newCleanupWait())
	}
	return out, nil
}

// CloseWorkspace closes a workspace no open context uses. An empty one closes
// at once; one that contexts used closes with its last context, and a kept
// one stays kept unless the owner gives force. Only the owner forces.
func (s *Service) CloseWorkspace(ctx context.Context, role Role, ref string, in WorkspaceCloseRequest) (Workspace, error) {
	if err := require(role, Agent, "workspace close"); err != nil {
		return Workspace{}, err
	}
	if role != Owner && in.Force {
		return Workspace{}, fail(PermissionDenied, "only the owner forces a removal; ask the owner")
	}
	who, err := originator(role, in.Originator)
	if err != nil {
		return Workspace{}, err
	}
	w, err := s.findWorkspace(ctx, role, ref, who)
	if err != nil {
		return Workspace{}, err
	}
	// What keeps a kept worktree now, for the answer; the cleanup decides.
	var now *Cleanup
	if w.State == task.WorkspaceKept && w.Kind != task.DirectoryKind {
		now = s.checkCleanup(ctx, who, &w)
	}
	if now != nil && len(now.Sessions) > 0 {
		return Workspace{}, fail(Conflict, "A session is open in the worktree. Close again with force after it ended. "+worktree.SessionAdvice(now.Sessions))
	}
	out, err := s.store.CloseWorkspace(ctx, task.CloseWorkspace{ID: w.ID, Originator: who, Owner: role == Owner, Force: in.Force})
	switch {
	case errors.Is(err, task.ErrWorkspaceInUse):
		return Workspace{}, fail(Conflict, "An open context uses the workspace. Close its contexts first; it then closes by itself.")
	case errors.Is(err, task.ErrWorkspaceKept) && now != nil && now.Kept != nil && now.Kept.Refusal != "":
		return Workspace{}, fail(Conflict, "The workspace was kept: "+strings.TrimPrefix(w.Detail, "kept: ")+". Force does not remove it.")
	case errors.Is(err, task.ErrWorkspaceKept):
		return Workspace{}, fail(Conflict, "The workspace was kept: "+strings.TrimPrefix(w.Detail, "kept: ")+". To remove it and lose that work, close again with force.")
	case errors.Is(err, task.ErrNoWorktree):
		return Workspace{}, fail(Conflict, "The kept workspace has no recorded worktree, so Cuejack removes nothing; remove it by hand.")
	case err != nil:
		return Workspace{}, translate(err, messages{denied: "The owner created this workspace; only the owner closes it."})
	}
	it, err := s.store.WorkspaceItem(ctx, out.ID)
	if err != nil {
		return Workspace{}, translate(err, messages{})
	}
	return wireItem(it, role), nil
}

// cleanupNow is checkCleanup's answer for w, the workspace of context id
// ("" for none), when no cleanup began during its checks. The driver records
// a workspace as cleaning before it touches anything, so the same row and
// users after the checks prove that. Otherwise the new state answers, once,
// a cleanup that runs after a wait for its outcome (left): a kept worktree
// with the recorded detail. When it changed again, cannot be read, or still
// runs: nil. It also returns the workspace as it last read it, for afterTurn.
func (s *Service) cleanupNow(ctx context.Context, who, id string, w *task.Workspace, left *time.Duration) (*Cleanup, *task.Workspace) {
	for pass := range 2 {
		out := s.checkCleanup(ctx, who, w)
		if w == nil || w.Kind == task.DirectoryKind || len(w.Others) > 0 || w.State != task.WorkspaceReady && w.State != task.WorkspaceKept {
			return out, w // no files were read
		}
		now, err := s.workspaceNow(ctx, id, w.ID)
		if err == nil && now != nil && now.State == task.WorkspaceCleaning && *left > 0 {
			start := time.Now()
			now, err = task.Await(ctx, s.store, task.Wait{Key: task.WakeCommit, Gap: cleanupGap, Until: start.Add(*left)}, func(*task.Look) (*task.Workspace, bool, error) {
				now, err := s.workspaceNow(ctx, id, w.ID)
				return now, now == nil || now.State != task.WorkspaceCleaning, err
			})
			*left -= time.Since(start)
		}
		if err != nil || now == nil {
			return nil, w
		}
		if now.State == w.State && now.UpdatedAt == w.UpdatedAt && len(now.Others) == 0 {
			if pass > 0 && out.Detail == "" {
				out.Detail = w.Detail
			}
			return out, now
		}
		w = now
	}
	return nil, w
}

// cleanupGap is the least time between two looks of cleanupNow.
const cleanupGap = 50 * time.Millisecond

// newCleanupWait is how long one call waits, in all, for the outcomes of
// cleanups that began during its checks.
func (s *Service) newCleanupWait() *time.Duration {
	left := s.cleanupWait
	return &left
}

// SetCleanupWait changes that bound, 2 s; tests use it.
func (s *Service) SetCleanupWait(d time.Duration) { s.cleanupWait = d }

// workspaceNow reads workspace ws with the open contexts that use it, other
// than context id.
func (s *Service) workspaceNow(ctx context.Context, id, ws string) (*task.Workspace, error) {
	if id != "" {
		c, err := s.store.Context(ctx, id)
		return c.Workspace, err
	}
	it, err := s.store.WorkspaceItem(ctx, ws)
	return &it.Workspace, err
}

// checkCleanup says what closing the last context that uses w would do to it
// now: for a worktree, the cleanup's own checks run read-only
// (worktree.Preview). A kept worktree's recorded detail says why it was kept;
// the same checks say whether only the owner's forced close would remove it
// now (its directory is still the recorded worktree, not locked, and git can
// check it). A removed worktree gives the branch that its cleanup recorded
// as kept (task.KeptBranch). It is nil while the cleanup runs and once the
// workspace is closed, or removed with nothing recorded. Work done after it can change the outcome. The
// repository's default base counts as the cleanup counts it.
func (s *Service) checkCleanup(ctx context.Context, who string, w *task.Workspace) *Cleanup {
	switch {
	case w == nil:
		return nil
	case len(w.Others) > 0:
		return &Cleanup{Detail: s.usedBy(ctx, who, w.Others)}
	case w.State == task.WorkspaceKept && w.Kind != task.DirectoryKind:
		p := plan(*w)
		p.Sessions = s.openSessions
		out, err := worktree.Preview(ctx, p)
		if err != nil {
			return &Cleanup{Kept: &worktree.Kept{Refusal: worktree.RefusedUnchecked}}
		}
		return &Cleanup{OwnerForce: out.AtRisk() || out.Removed, Kept: out.Kept, Sessions: out.Sessions}
	case w.State == task.WorkspaceRemoved && w.Kept.Tip != "":
		return &Cleanup{Removed: true, Detail: w.Detail, BranchKept: fmt.Sprintf("kept at %.12s until its base has its commits", w.Kept.Tip)}
	case w.State != task.WorkspacePending && w.State != task.WorkspaceReady:
		return nil
	case w.Kind == task.DirectoryKind:
		return &Cleanup{Detail: "closed; nothing is removed from a directory workspace"}
	case w.State == task.WorkspacePending:
		return &Cleanup{Removed: true, Detail: "nothing to remove: the worktree is not created yet"}
	}
	p := plan(*w)
	p.Sessions = s.openSessions
	var err error
	if p.DefaultBase, err = s.defaultBase(ctx, w.Repo); err != nil {
		return &Cleanup{Detail: "unknown: could not check: " + err.Error()}
	}
	out, err := worktree.Preview(ctx, p)
	if err != nil {
		return &Cleanup{Detail: "unknown: could not check: " + err.Error()}
	}
	return &Cleanup{Removed: out.Removed, Detail: out.Detail, OwnerForce: out.AtRisk(), BranchKept: out.BranchKept, Kept: out.Kept, Sessions: out.Sessions}
}

// taskWords are a ContextTask state's words in the cleanup's detail.
var taskWords = map[string]string{task.TaskWaits: "open", task.TaskUnaccepted: "report not accepted", task.TaskSettled: "done"}

// usedBy says that the other open contexts ids keep the workspace: per
// context, for the caller who holds it, its newest tasks, each open (not
// ended, or a request waits), report not accepted, or done, and how many
// more. Then one accept with close that closes every context the caller can
// settle by accepting: each with no task that waits (ContextTasks.Waiting),
// named by its reports not accepted, else by its newest task. At most 5
// contexts are named with their tasks; the accept names every such context. A
// failed read names the contexts only.
func (s *Service) usedBy(ctx context.Context, who string, ids []string) string {
	const maxContexts, maxTasks = 5, 3
	out := "kept while other open contexts use it: "
	list, err := s.store.ContextTasks(ctx, who, ids, maxTasks)
	if err != nil {
		return out + strings.Join(ids, ", ")
	}
	var parts, need, closable []string
	for i, c := range list {
		if c.Closable() {
			closable = append(closable, c.ID)
			need = append(need, c.CloseIDs()...)
		}
		if i >= maxContexts {
			continue
		}
		var tasks []string
		for _, t := range c.Tasks {
			tasks = append(tasks, t.ID+" "+taskWords[t.State])
		}
		switch {
		case c.Foreign:
			tasks = []string{"another session holds it"}
		case len(c.Tasks) == 0:
			tasks = []string{"no tasks"}
		case c.More > 0:
			tasks = append(tasks, fmt.Sprintf("%d more", c.More))
		}
		parts = append(parts, c.ID+" ("+strings.Join(tasks, ", ")+")")
	}
	out += strings.Join(parts, ", ")
	if n := len(ids) - min(len(ids), maxContexts); n > 0 {
		out += fmt.Sprintf(", and %d more contexts", n)
	}
	// An accept takes at most 100 ids.
	need = need[:min(len(need), 100)]
	switch len(closable) {
	case 0:
	case 1:
		out += ". All tasks of " + closable[0] + " ended. To close it: accept with close taskIds [" + strings.Join(need, ", ") + "]"
	default:
		out += ". All tasks of " + strings.Join(closable, ", ") + " ended. To close them: accept with close taskIds [" + strings.Join(need, ", ") + "]"
	}
	return out
}

// afterTurn says first, for the closed context's workspace w that no other
// open context uses, that the cleanup c waits for the turn that has not ended
// there, with the read model's note of that turn.
func afterTurn(c *Cleanup, w *task.Workspace) *Cleanup {
	if c == nil || w.TurnOf == "" || len(w.Others) > 0 {
		return c
	}
	wait := "cleanup waits for the turn of task " + w.TurnOf + " to end"
	if w.TurnNote != "" {
		wait += " (" + w.TurnNote + ")"
	}
	if c.Detail != "" {
		wait += "; then: " + c.Detail
	}
	c.Detail = wait
	return c
}

// defaultBase is the branch that proves a merge besides a workspace's own base:
// the repository's recorded default base, else its default branch, "" for none.
func (s *Service) defaultBase(ctx context.Context, repo string) (string, error) {
	switch d, err := s.store.RepoBase(ctx, worktree.Repository(ctx, repo)); {
	case err == nil:
		return d.Ref, nil
	case !errors.Is(err, task.ErrNotFound):
		return "", err
	}
	return worktree.DefaultBranch(ctx, repo), nil
}

// plan is the workspace's recorded worktree.
func plan(w task.Workspace) worktree.Plan {
	return worktree.Plan{Root: w.Root, Repo: w.Repo, Path: w.Path, Branch: w.Branch, BaseRef: w.BaseRef, Commit: w.Commit, Mark: w.ID,
		Identity: worktree.Identity{AdminDir: w.AdminDir, AdminInode: w.AdminInode, AdminMark: w.AdminMark}}
}

// wireWorkspace is a workspace's view. The creator is an originator binding,
// so only the owner sees it.
func wireWorkspace(w *task.Workspace, role Role) *Workspace {
	if w == nil {
		return nil
	}
	out := &Workspace{ID: w.ID, Kind: w.Kind, Name: w.Name, Title: w.Title, Repo: w.Repo, Path: w.Path, Subdir: w.Subdir, Branch: w.Branch,
		Base: w.Base, BaseCommit: w.Commit, State: w.State, Detail: w.Detail, Include: w.Include, Setup: w.Setup.Summary(), Others: w.Others, Force: w.Force, CreatedAt: w.CreatedAt}
	if role == Owner {
		out.CreatedBy = w.CreatedBy
	}
	return out
}

func wireItem(it task.WorkspaceItem, role Role) Workspace {
	w := *wireWorkspace(&it.Workspace, role)
	w.Contexts = it.Used
	return w
}

// RepoBase is a repository's default base.
type RepoBase = task.RepoBase

// RepoBaseList is every repository's default base.
type RepoBaseList struct {
	RepoBases []RepoBase `json:"repoBases"`
}

// RepoBaseClearRequest names the repository by any path in it, or by its
// key.
type RepoBaseClearRequest struct {
	Path string `json:"path"`
}

// RepoBases lists the repositories' default bases, with who set each and
// when. Agents set them through delegate; only the owner reads the list.
func (s *Service) RepoBases(ctx context.Context, role Role) (RepoBaseList, error) {
	if err := require(role, Owner, "listing repository default bases"); err != nil {
		return RepoBaseList{}, err
	}
	list, err := s.store.RepoBases(ctx)
	return RepoBaseList{RepoBases: list}, translate(err, messages{})
}

// ClearRepoBase removes the default base of the repository holding a path
// (its key), or of the key given, which may name a repository that is gone.
// Only the owner clears one.
func (s *Service) ClearRepoBase(ctx context.Context, role Role, in RepoBaseClearRequest) (RepoBase, error) {
	if err := require(role, Owner, "clearing a repository default base"); err != nil {
		return RepoBase{}, err
	}
	if !filepath.IsAbs(in.Path) {
		return RepoBase{}, fail(InvalidArgument, "path must be an absolute path in the repository, or its key as the list shows it")
	}
	out, err := s.store.ClearRepoBase(ctx, filepath.Clean(in.Path))
	if errors.Is(err, task.ErrNotFound) {
		out, err = s.store.ClearRepoBase(ctx, worktree.Repository(ctx, in.Path))
	}
	return out, translate(err, messages{notFound: "the repository of " + quote(in.Path) + " has no default base"})
}
