package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// Why a workspace can close as a whole (ClosableWorkspace.Case): CloseMerged,
// its branch has commits of its own and its base, or the repository's default
// branch, has every one;
// CloseNoChanges, it has no commit of its own; both with nothing uncommitted
// and no git operation in progress. CloseFolder, a directory workspace at
// rest for folderRest: a close removes nothing from it.
const (
	CloseMerged    = "merged"
	CloseNoChanges = "noChanges"
	CloseFolder    = "folder"
)

// Why it is not offered (CloseCheck.Reason), besides the reasons of a
// KeptContext.
const (
	KeptNotMerged   = "commitsNotMerged"
	KeptUncommitted = "uncommittedFiles"
	KeptOperation   = "gitOperation"
	KeptHeadUnknown = "headUnknown"
	KeptGitError    = "gitError"
	KeptRecent      = "folderNotAtRest"
	KeptMoreOpen    = "moreContexts"
	// KeptSessionOpen: a session is open in the worktree (openSessions); only
	// Finished says it.
	KeptSessionOpen = "sessionOpen"
	// KeptChanged: its open contexts changed while it closed.
	KeptChanged = "changed"
)

// folderRest is how long a directory workspace is at rest before it is
// offered; idleLeast the least count of idle workspaces a delegate's answer
// says, and idleWait the most time that count takes.
const (
	folderRest = 24 * time.Hour
	idleLeast  = 5
	idleWait   = 200 * time.Millisecond
)

// CloseCheck says why a workspace without an open task is not offered to
// close as a whole.
type CloseCheck struct {
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// closeCheck is the one decision whether workspace w can close as a whole:
// closeCase says why it can, or the CloseCheck why it is not offered. b has w's
// open contexts as the closing session's accept judges them (openContexts)
// and its branch now; at and atErr are its worktree's ReadStanding. It is a
// proposal: only the cleanup protects work (worktree.Clean). Missing evidence never
// makes a case; git bounds the git reads. An error is the ledger's.
func (s *Service) closeCheck(ctx, git context.Context, w *task.Workspace, b *Branch, at worktree.Standing, atErr error) (closeCase string, _ *CloseCheck, _ error) {
	no := func(reason, detail string) (string, *CloseCheck, error) {
		return "", &CloseCheck{Reason: reason, Detail: detail}, nil
	}
	failed := func(err error) (string, *CloseCheck, error) {
		return no(KeptGitError, oneLine(clean(gitText(err), 300)))
	}
	switch {
	case slices.ContainsFunc(b.contexts, func(c task.ContextTasks) bool { return c.Foreign }):
		return no(KeptOtherHolder, "")
	case len(b.contexts) == 0 || slices.ContainsFunc(b.contexts, func(c task.ContextTasks) bool { return !c.Closable() || len(c.Unaccepted) > 0 }):
		return no(KeptOpenTask, "")
	case b.MoreContexts > 0:
		return no(KeptMoreOpen, "")
	}
	if w.Kind == task.DirectoryKind {
		since, turn, err := s.store.WorkspaceRest(ctx, w.ID)
		if err != nil {
			return "", nil, err
		}
		b.since = since
		if turn || s.now().Sub(since) < folderRest {
			return no(KeptRecent, "")
		}
		return CloseFolder, nil, nil
	}
	own := b.Head != w.Commit
	switch {
	case b.Head == "":
		return no(KeptHeadUnknown, b.HeadUnknown)
	case b.MergedUnknown != "":
		return no(KeptGitError, b.MergedUnknown)
	case own && !b.Merged:
		return no(KeptNotMerged, "")
	case atErr != nil:
		return failed(atErr)
	case at.Operation != "":
		return no(KeptOperation, at.Operation)
	case !at.Clean:
		return no(KeptUncommitted, "")
	}
	// The worktree can have another commit checked out than its branch's: on
	// a branch, a base must have it; detached, as a reviewer leaves it, any
	// branch may hold it.
	if at.Head != b.Head && at.Head != w.Commit {
		var held bool
		var err error
		if at.Branch == "" {
			held, err = worktree.OnBranch(git, w.Repo, at.Head)
		} else {
			held, err = s.hasMerged(git, w, at.Branch, at.Head)
		}
		if err != nil {
			return failed(err)
		}
		if !held {
			return no(KeptNotMerged, "")
		}
	}
	if own {
		return CloseMerged, nil, nil
	}
	return CloseNoChanges, nil, nil
}

// Closable sums up the entries an accept with close can close as a whole
// (closeCheck). Workspaces name each with its CloseTaskIDs; CloseTaskIDs is
// all of them together, within one accept's ids. Kept names the entries whose
// ids do not fit with the ones before them (KeptOverBound); the idle read's
// bound (branchIdle) bounds them.
type Closable struct {
	CloseTaskIDs []string            `json:"closeTaskIds"`
	Workspaces   []ClosableWorkspace `json:"workspaces"`
	Kept         []ClosableWorkspace `json:"kept,omitempty"`
}

// ClosableWorkspace is one entry of Closable: why it can close (Case) and its
// CloseTaskIDs, or for a kept one its Reason and Next, as KeptContext gives
// them.
type ClosableWorkspace struct {
	WorkspaceID  string   `json:"workspaceId"`
	Name         string   `json:"name,omitempty"`
	Branch       string   `json:"branch,omitempty"`
	Case         string   `json:"case"`
	CloseTaskIDs []string `json:"closeTaskIds,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Next         string   `json:"next,omitempty"`
}

// closableOf is the Closable of the entries, in their order, nil when none
// is closable. An entry's ids go in whole or not at all; the first always
// fits, as an entry offers at most one accept's ids.
func closableOf(list []Branch) *Closable {
	var c Closable
	for _, b := range list {
		if b.closeCase == "" {
			continue
		}
		w := ClosableWorkspace{WorkspaceID: b.WorkspaceID, Name: b.Name, Branch: b.Branch, Case: b.closeCase}
		if len(c.CloseTaskIDs)+len(b.CloseTaskIDs) > acceptIDs {
			w.Reason, w.Next = KeptOverBound, nextAfterThis
			c.Kept = append(c.Kept, w)
			continue
		}
		w.CloseTaskIDs = b.CloseTaskIDs
		c.CloseTaskIDs = append(c.CloseTaskIDs, b.CloseTaskIDs...)
		c.Workspaces = append(c.Workspaces, w)
	}
	if len(c.Workspaces) == 0 {
		return nil
	}
	return &c
}

// What a close can delete, in words, for an agent and for the owner.
const (
	ClosingDeletes  = "Closing can delete agent conversations."
	RemovingDeletes = "Removing a worktree deletes its ignored files."
)

// FinishedRequest names finished workspaces (StatusWorkspace.Finished), 1 to
// task.MaxRoster.
type FinishedRequest struct {
	WorkspaceIDs []string `json:"workspaceIds"`
}

// FinishedWorkspace says why a workspace can close (Case) or why it stays
// (Kept), and since when nothing went on in it. Closed: no open context uses
// it now.
type FinishedWorkspace struct {
	WorkspaceID string      `json:"workspaceId"`
	Case        string      `json:"case,omitempty"`
	Kept        *CloseCheck `json:"kept,omitempty"`
	Since       string      `json:"since,omitempty"`
	Closed      bool        `json:"closed,omitempty"`
}

// FinishedList is the answer, in the request's order.
type FinishedList struct {
	Workspaces []FinishedWorkspace `json:"workspaces"`
}

// Finished says for the owner which workspaces can close (closeCheck). A
// worktree that its cleanup would keep for an open session is not offered.
func (s *Service) Finished(ctx context.Context, role Role, in FinishedRequest) (FinishedList, error) {
	if err := require(role, Owner, "reading finished workspaces"); err != nil {
		return FinishedList{}, err
	}
	n := len(in.WorkspaceIDs)
	if n == 0 || n > task.MaxRoster {
		return FinishedList{}, fail(InvalidArgument, fmt.Sprintf("name 1 to %d workspaces", task.MaxRoster))
	}
	git, cancel := context.WithTimeout(ctx, branchGit)
	defer cancel()
	out := make([]FinishedWorkspace, n)
	err := atOnce(n, func(i int) (err error) {
		if out[i], _, _, err = s.finished(ctx, git, in.WorkspaceIDs[i]); err != nil || out[i].Case == "" || out[i].Case == CloseFolder {
			return err
		}
		w, err := s.store.WorkspaceItem(ctx, in.WorkspaceIDs[i])
		if err != nil {
			return err
		}
		open, err := s.openSessions(ctx, w.Path)
		if len(open) > 0 {
			out[i].Case, out[i].Kept = "", &CloseCheck{Reason: KeptSessionOpen, Detail: worktree.Handles(open)}
		}
		return err
	})
	return FinishedList{Workspaces: out}, translate(err, workspaceGone)
}

var workspaceGone = messages{notFound: "workspace not found"}

// CloseFinished closes one workspace for the owner when it can close now: all
// the contexts that closeCheck saw, together, or none (task.CloseIfUnchanged).
func (s *Service) CloseFinished(ctx context.Context, role Role, id string) (FinishedWorkspace, error) {
	if err := require(role, Owner, "closing a finished workspace"); err != nil {
		return FinishedWorkspace{}, err
	}
	git, cancel := context.WithTimeout(ctx, branchGit)
	defer cancel()
	f, holder, seen, err := s.finished(ctx, git, id)
	if err != nil || f.Case == "" {
		return f, translate(err, workspaceGone)
	}
	if f.Closed, err = s.store.CloseIfUnchanged(ctx, holder, id, seen); err != nil || f.Closed {
		return f, translate(err, workspaceGone)
	}
	// Something came since the check: the same check says what.
	if f, _, _, err = s.finished(ctx, git, id); f.Case != "" {
		f.Case, f.Kept = "", &CloseCheck{Reason: KeptChanged}
	}
	return f, translate(err, workspaceGone)
}

// finished judges workspace id for the holder of its newest open context, and
// gives the open contexts it saw.
func (s *Service) finished(ctx, git context.Context, id string) (f FinishedWorkspace, holder string, seen []string, _ error) {
	f.WorkspaceID = id
	w, err := s.store.WorkspaceItem(ctx, id)
	if err != nil {
		return f, "", nil, err
	}
	if f.Closed = len(w.Others) == 0; f.Closed {
		return f, "", nil, nil
	}
	c, err := s.store.Context(ctx, w.Others[len(w.Others)-1])
	if err != nil {
		return f, "", nil, err
	}
	b, err := s.standing(ctx, git, c.Originator, &w.Workspace, true)
	if err != nil {
		return f, "", nil, err
	}
	if b.since.IsZero() {
		if b.since, _, err = s.store.WorkspaceRest(ctx, id); err != nil {
			return f, "", nil, err
		}
	}
	for _, c := range b.contexts {
		seen = append(seen, c.ID)
	}
	f.Case, f.Kept, f.Since = b.closeCase, b.CloseCheck, b.since.UTC().Format(time.RFC3339)
	return f, c.Originator, seen, nil
}
