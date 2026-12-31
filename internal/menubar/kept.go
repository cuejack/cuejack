package menubar

import (
	"context"
	"errors"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/worktree"
)

// keptTimeout bounds the owner read of a kept worktree: the cleanup's own
// git checks (worktree.Preview) run in it.
var keptTimeout = 10 * time.Second

// KeptView is a kept worktree's detail, from one owner read when the owner
// opens it: the reasons as the cleanup's checks give them now, and whether
// the owner's forced close would remove it. Failed: the read did not answer;
// the detail says so and offers no removal.
type KeptView struct {
	WorkspaceID string         `json:"workspaceId"`
	Kept        *worktree.Kept `json:"kept,omitempty"`
	Removable   bool           `json:"removable,omitempty"`
	// Advice says what to do about the sessions that are open in it.
	Advice string `json:"advice,omitempty"`
	Failed bool   `json:"failed,omitempty"`
}

// readKept is the owner read of workspace id: its kept reasons now.
func (c *Controller) readKept(ctx context.Context, id string) (service.Workspace, *service.Cleanup, error) {
	ctx, cancel := context.WithTimeout(ctx, keptTimeout)
	defer cancel()
	w, err := c.Client.Workspace(ctx, id, service.OriginatorRequest{})
	if err != nil {
		return w, nil, err
	}
	if w.State != "kept" || w.CleanupNow == nil {
		return w, nil, errors.New("this workspace is no longer kept; refresh the list")
	}
	return w, w.CleanupNow, nil
}

// openKept reads the kept worktree the owner opened. A failed read is a
// state of the detail, not an error of the action.
func (c *Controller) openKept(ctx context.Context, id string) {
	c.recheckKept(ctx, id)
}

// recheckKept reads the kept worktree again and replaces its detail with what
// that read says, a failure included, so no older Remove offer stays.
func (c *Controller) recheckKept(ctx context.Context, id string) (service.Workspace, *service.Cleanup, bool) {
	w, now, err := c.readKept(ctx, id)
	v := &KeptView{WorkspaceID: id, Failed: err != nil}
	if err == nil {
		v.Kept, v.Removable, v.Advice = now.Kept, now.OwnerForce, worktree.SessionAdvice(now.Sessions)
	}
	c.Model.Kept = v
	return w, now, err == nil
}

// removeKept is the owner's Remove worktree…: a fresh read, the
// question with what is lost now, then the forced close.
func (c *Controller) removeKept(ctx context.Context, id string, ui UI) error {
	// The detail shows this recheck's outcome; a failed read or one that
	// no longer offers the removal ends here without a question.
	w, now, ok := c.recheckKept(ctx, id)
	if !ok || !now.OwnerForce {
		return nil
	}
	name := w.Title
	if name == "" {
		name = w.Name
	}
	if !ask(ui, removeSheet(name, w.Branch, now.Kept)) {
		return nil
	}
	if _, err := c.Client.CloseWorkspace(ctx, id, service.WorkspaceCloseRequest{Force: true}); err != nil {
		return err
	}
	c.Model.Kept = nil
	return nil
}

func strayCommits(k *worktree.Kept) string {
	return ownerview.Plural(k.StrayCommits, "commit") + " on no branch and not in the base"
}
