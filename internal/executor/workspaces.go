package executor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// plan is the workspace's recorded worktree.
func plan(w task.Workspace) worktree.Plan {
	return worktree.Plan{Root: w.Root, Repo: w.Repo, Path: w.Path, Branch: w.Branch, BaseRef: w.BaseRef, Commit: w.Commit, Mark: w.ID,
		Identity: worktree.Identity{AdminDir: w.AdminDir, AdminInode: w.AdminInode, AdminMark: w.AdminMark}}
}

// ensureWorktree creates the context's recorded worktree, or finds it, and
// records its identity. Its path and branch are recorded with the workspace,
// so a repeat after a crash finds the same worktree instead of a second one.
// Several contexts may share a pending workspace: one creates it at a time,
// and the others read the identity it recorded, so they only verify it. A
// worktree it creates runs its setup script before it returns, so the first
// turn starts after it. A directory workspace is used as it is. A failure
// shows on the context.
func (d *driver) ensureWorktree(ctx context.Context, contextID string, w task.Workspace) error {
	if w.Kind == task.DirectoryKind {
		return nil
	}
	m, _ := d.creating.LoadOrStore(w.ID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	if now, err := d.store.Workspace(ctx, contextID); err != nil {
		return err
	} else if now != nil {
		w = *now
	}
	// A setup still running, left by a previous daemon: no turn starts in
	// the worktree before its outcome.
	if w.Setup.State == task.SetupRunning {
		if err := d.awaitSetup(ctx, w); err != nil {
			return err
		}
	}
	p := plan(w)
	id, created, err := worktree.Ensure(ctx, p)
	if err != nil {
		if terr := d.store.WorkspaceTrouble(ctx, contextID, err.Error()); terr != nil {
			return errors.Join(err, terr)
		}
		return err
	}
	if created == nil {
		// Found, not created: its setup ran (or not) when it was created.
		return d.store.WorkspaceReady(ctx, contextID, id.AdminDir, id.AdminInode, id.AdminMark, "", task.Setup{})
	}
	// The script is read once, here; the supervisor gets these bytes.
	setup := task.Setup{State: task.SetupNone}
	script, from, why := worktree.ReadSetup(ctx, p.Repo, p.Commit)
	source := map[string]string{worktree.SetupFromCommit: task.SetupFromCommit, worktree.SetupFromMainCheckout: task.SetupFromMainCheckout}[from]
	switch {
	case why != "":
		setup = task.Setup{State: task.SetupFailed, Detail: why, Source: source}
	case script != "":
		setup = task.Setup{State: task.SetupRunning, Log: d.setupLog(w.ID), Source: source}
	}
	if err := d.store.WorkspaceReady(ctx, contextID, id.AdminDir, id.AdminInode, id.AdminMark, created.Include, setup); err != nil {
		return err
	}
	if setup.State != task.SetupRunning {
		return nil
	}
	switch err := d.startSetup(ctx, w, script); {
	case err == nil:
	case ctx.Err() != nil:
		// The daemon stops before the supervisor said ready: the setup stays
		// running, and the next driver's check settles it.
		return ctx.Err()
	default:
		// It did not start: a failed setup; the first turn still runs.
		s := task.Setup{State: task.SetupFailed, Detail: err.Error(), Log: setup.Log}
		if se, ok := errors.AsType[*worktree.StartError](err); ok {
			s.Tail = se.Tail
		}
		return d.store.WorkspaceSetupDone(ctx, w.ID, s)
	}
	return d.awaitSetup(ctx, w)
}

// errSetupHeld: the setup's supervisor is gone without an outcome while
// the script's process group still runs. The turn waits; it does not fail.
var errSetupHeld = errors.New("the worktree setup's process group may still run")

// setupDir is a workspace's setup directory, outside its worktree: an
// untracked file there would keep the worktree at cleanup.
func (d *driver) setupDir(workspaceID string) string {
	return filepath.Join(d.opt.Root, "workspaces", workspaceID)
}

func (d *driver) setupLog(workspaceID string) string {
	return filepath.Join(d.setupDir(workspaceID), worktree.SetupLogFile)
}

// startSetup starts the workspace's setup supervisor with the executors'
// environment and the script read from the commit.
func (d *driver) startSetup(ctx context.Context, w task.Workspace, script string) error {
	source, err := worktree.MainCheckout(ctx, w.Repo)
	if err != nil || source == "" {
		source = w.Repo
	}
	env := d.opt.HostEnv
	if env == nil {
		env = os.Environ()
	}
	dir := d.setupDir(w.ID)
	return worktree.StartSetup(ctx, dir, []string{d.opt.Binary, "__setup", "--dir", dir}, env,
		worktree.SetupSpec{Script: script, Dir: w.Path, Source: source, Branch: w.Branch, TimeoutMillis: d.opt.setupTimeout.Milliseconds()}, d.opt.setupStartWait)
}

// setupCanceled is the detail of a setup stopped because no task of
// its workspace wants it any longer.
const setupCanceled = "no task of the workspace wants it any longer (canceled)"

// awaitSetup waits, with the workspace's lock held, until the setup
// recorded running has an outcome, and records it. The supervisor runs it
// whatever happens to this daemon; this only reads its directory. It asks
// the supervisor to stop when no task of the workspace
// wants the setup any longer. A supervisor gone with the script's group
// alive holds the setup, with the reason on the workspace: errSetupHeld.
// A daemon stop returns its error and leaves the supervisor running.
func (d *driver) awaitSetup(ctx context.Context, w task.Workspace) error {
	dir := d.setupDir(w.ID)
	asked := false
	for {
		st, err := worktree.CheckSetup(dir)
		switch {
		case err != nil:
			return err
		case st.Outcome != nil:
			s := task.Setup{State: st.Outcome.State, Detail: st.Outcome.Detail, Millis: st.Outcome.Millis, Log: d.setupLog(w.ID), Tail: st.Outcome.Tail}
			if s.State == task.SetupStopped && asked {
				s.Detail = setupCanceled
			}
			if err := d.store.WorkspaceSetupDone(context.WithoutCancel(ctx), w.ID, s); err != nil {
				return err
			}
			// A stop during the wait still fences the launch: no host
			// starts after it.
			return ctx.Err()
		case st.Held:
			reason := fmt.Sprintf("its supervisor was stopped, and the script's process group %d still runs; stop that group (or cancel the task) and the turn starts", st.Group)
			return errors.Join(fmt.Errorf("%w: %s", errSetupHeld, reason), d.store.WorkspaceSetupHeld(ctx, w.ID, reason))
		case !asked:
			if wanted, err := d.store.SetupWanted(ctx, w.ID); err == nil && !wanted {
				if asked, err = worktree.StopSupervisor(dir); err != nil && ctx.Err() == nil {
					d.report("worktrees", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d.opt.Interval):
		}
	}
}

// setupText is the line a context's first turn gets about its worktree's
// setup script: one line when it succeeded; else what happened, its log's
// last lines and that the executor can run it itself.
func setupText(s *task.Setup) string {
	if s == nil {
		return ""
	}
	took := (time.Duration(s.Millis) * time.Millisecond).Round(time.Second / 10).String()
	// The script is the commit's (the worktree has it), or the main
	// checkout's ignored copy, which the worktree lacks.
	script := worktree.SetupFile
	switch s.Source {
	case task.SetupFromCommit:
		script = "the committed " + worktree.SetupFile
	case task.SetupFromMainCheckout:
		script = "the main checkout's " + worktree.SetupFile
	}
	out := "\nWorktree setup: " + script + " "
	switch s.State {
	case task.SetupOK:
		return out + "ran before this turn and succeeded in " + took + "."
	case task.SetupRunning:
		out += "did not finish."
	case task.SetupTimedOut:
		out += "was stopped at its time limit after " + took + "."
	case task.SetupInterrupted, task.SetupStopped:
		out += "was stopped: " + s.Detail + "."
	case task.SetupFailed:
		if s.Log == "" {
			out += "did not run: " + s.Detail + "."
		} else {
			out += "failed (" + s.Detail + ") after " + took + "."
		}
	}
	if s.Tail != "" {
		out += "\n" + fenced("Last lines of its log "+s.Log, s.Tail)
	}
	return out + "\nWhat it sets up (for example, dependencies) can be missing. If your work needs it, run " + script + " yourself in the worktree root."
}

// resumeSetups waits, at the driver's start, for each setup recorded
// running: a previous daemon left it to its supervisor, which may still run
// it. Each waits under its workspace's lock, so a session that launches
// there waits too.
func (d *driver) resumeSetups(ctx context.Context, wg *sync.WaitGroup) {
	list, err := d.store.RunningSetups(ctx)
	if err != nil && ctx.Err() == nil {
		d.report("worktrees", err)
	}
	for _, w := range list {
		m, _ := d.creating.LoadOrStore(w.ID, &sync.Mutex{})
		mu := m.(*sync.Mutex)
		mu.Lock()
		d.spawn(wg, "setup", w.ID, func() {
			defer mu.Unlock()
			if err := d.awaitSetup(ctx, w); err != nil && ctx.Err() == nil && !errors.Is(err, errSetupHeld) {
				d.report("worktrees", err)
			}
		})
	}
}

// checkWorktree returns why a new turn cannot run in the context's worktree:
// its directory is missing (nothing recreates it) or it is no longer the one
// created for the context. The reason also shows on the context. It returns ""
// for a context without a worktree, or with a usable one.
func (d *driver) checkWorktree(ctx context.Context, contextID string) (string, error) {
	w, err := d.store.Workspace(ctx, contextID)
	if err != nil || w == nil || w.State != task.WorkspaceReady || w.Kind == task.DirectoryKind {
		return "", err
	}
	if err := worktree.Check(ctx, plan(*w)); err != nil {
		reason := "the worktree cannot be used: " + err.Error()
		return reason, d.store.WorkspaceTrouble(ctx, contextID, err.Error())
	}
	if w.Detail != "" {
		return "", d.store.WorkspaceTrouble(ctx, contextID, "")
	}
	return "", nil
}

// vanished records as removed the kept workspaces whose directory and
// branch were removed outside Cuejack; it removes nothing.
func (d *driver) vanished(ctx context.Context) {
	gone := func(w task.Workspace) bool { return worktree.Vanished(w.Repo, w.AdminDir, w.Path, w.Branch) }
	if _, err := d.store.RecordVanished(ctx, gone); err != nil && ctx.Err() == nil {
		d.report("worktrees", err)
	}
}

// cleanups starts a cleanup for each workspace whose contexts all closed,
// one at a time per workspace. pending reports that the listing failed or
// listed a workspace, which a later pass lists again until its cleanup is
// recorded (a host of one of its sessions may still be stopping).
func (d *driver) cleanups(ctx context.Context, wg *sync.WaitGroup) (pending bool) {
	list, err := d.store.WorkspaceCleanups(ctx)
	if err != nil {
		if ctx.Err() == nil {
			d.report("worktrees", err)
		}
		return true
	}
	if len(list) > 0 {
		// A cleanup pass also meets the kept workspaces.
		d.vanished(ctx)
	}
	for _, w := range list {
		key := "workspace " + w.ID
		d.mu.Lock()
		if d.busy[key] {
			d.mu.Unlock()
			continue
		}
		d.busy[key] = true
		d.mu.Unlock()
		d.spawn(wg, "workspace cleanup", w.ID, func() {
			err := d.cleanup(ctx, w)
			if ctx.Err() == nil {
				d.report(key, err)
			}
			d.mu.Lock()
			delete(d.busy, key)
			d.mu.Unlock()
		})
	}
	return len(list) > 0
}

// cleanup removes the worktree of a workspace whose contexts all closed (with
// the owner's force, whatever work it keeps), or closes a directory
// workspace, removing nothing, once
// none of their hosts runs, or keeps it and records why: uncommitted files or
// commits on no branch that the base lacks are never discarded, and an open
// session keeps its directory, the force or not (Options.Sessions). After a
// removal the workspace's branch is deleted when the base contains it;
// nothing is pushed. The workspace is claimed first, so no context can join
// it; the claim returns the sessions of every context that used it, and
// nothing is touched while a host of one still runs: the claim stays, and a
// later pass checks again.
func (d *driver) cleanup(ctx context.Context, listed task.Workspace) error {
	if f := d.opt.beforeClaim; f != nil {
		f(listed)
	}
	// Only the workspace as the claim committed it decides what runs: the
	// listed one may be stale (a late join clears the owner's force and
	// may record the identity).
	claimed, sessions, err := d.store.WorkspaceCleaning(ctx, listed.ID)
	if err != nil || claimed == nil {
		return err
	}
	w := *claimed
	for _, id := range sessions {
		dir, err := host.Dir(d.opt.Root, id)
		if err != nil {
			return err
		}
		running, err := host.Running(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// No host ever ran for this session.
		case err != nil:
			return err
		case running:
			return nil // a closing host is still stopping its adapter
		}
	}
	if w.Kind == task.DirectoryKind {
		return d.store.WorkspaceCleaned(ctx, w.ID, task.WorkspaceClosed, "closed; Cuejack never removes a directory workspace's directory", task.KeptBranch{})
	}
	clean := worktree.Clean
	if w.Force {
		clean = worktree.Remove // the owner's forced removal
	}
	// A branch the repository's default base contains is merged too, as
	// the close's preview said.
	p := plan(w)
	p.Sessions = d.opt.Sessions
	repository := worktree.Repository(ctx, w.Repo)
	if p.DefaultBase, err = d.defaultBase(ctx, repository, w.Repo); err != nil {
		return err
	}
	out, err := clean(ctx, p)
	if err != nil {
		return err
	}
	state, kept := task.WorkspaceKept, task.KeptBranch{}
	if out.Removed {
		state = task.WorkspaceRemoved
		if b := out.Branch; b.Tip != "" {
			// The repository Clean acted in, as it saw it under its lock.
			kept = task.KeptBranch{Tip: b.Tip, Repository: b.Repository, RepositoryInode: b.RepositoryInode}
		}
	}
	if err := d.store.WorkspaceCleaned(ctx, w.ID, state, out.Detail, kept); err != nil {
		return err
	}
	// A close in the repository looks again at the branches its earlier
	// cleanups kept; the one just kept waits for the next.
	d.lookAgain(ctx, repository, w.ID)
	return nil
}

// defaultBase is the branch that proves a merge besides a workspace's own base,
// as the close's preview reads it.
func (d *driver) defaultBase(ctx context.Context, repository, repo string) (string, error) {
	switch def, err := d.store.RepoBase(ctx, repository); {
	case err == nil:
		return def.Ref, nil
	case !errors.Is(err, task.ErrNotFound):
		return "", err
	}
	return worktree.DefaultBranch(ctx, repo), nil
}

// lookAgain looks again at the branches that cleanups kept for commits the
// base lacked: of the repository with that key, or of every repository
// when it is "" (at the driver's start), the newest task.MaxBranchLooks,
// except the workspace skip. Looks run one at a time, so two never settle
// one branch.
func (d *driver) lookAgain(ctx context.Context, repository, skip string) {
	d.looking.Lock()
	defer d.looking.Unlock()
	if f := d.opt.lookedAgain; f != nil {
		defer f(repository)
	}
	list, err := d.store.BranchLooks(ctx, repository)
	if err != nil {
		if ctx.Err() == nil {
			d.report("branch looks", err)
		}
		return
	}
	for _, w := range list {
		if w.ID == skip || ctx.Err() != nil {
			continue
		}
		p := plan(w)
		if p.DefaultBase, err = d.defaultBase(ctx, w.Kept.Repository, w.Repo); err != nil {
			d.report("branch looks", err)
			return
		}
		look := worktree.LookAgain(ctx, p, worktree.KeptBranch{Tip: w.Kept.Tip, Repository: w.Kept.Repository, RepositoryInode: w.Kept.RepositoryInode})
		if look.Again {
			continue
		}
		if err := d.store.BranchLooked(ctx, w.ID, w.Kept.Tip, look.Deleted, look.Detail); err != nil && ctx.Err() == nil {
			d.report("branch looks", err)
		}
	}
}
