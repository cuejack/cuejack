package mcp

import (
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
)

// The branches view's text starts with the closable note, and the
// summary's fields follow it in the same object.
func TestBranchesTextStartsWithClosable(t *testing.T) {
	t.Parallel()
	c := &service.Closable{CloseTaskIDs: []string{"task_a"}, Workspaces: []service.ClosableWorkspace{{WorkspaceID: "ws_a", Name: "a", Case: service.CloseNoChanges, CloseTaskIDs: []string{"task_a"}}},
		Kept: []service.ClosableWorkspace{{WorkspaceID: "ws_b", Name: "b", Reason: service.KeptOverBound, Next: "x"}}}
	r := structured(branchesView{Closable: closableNote(c), Branches: []service.Branch{}})
	want := `{"closable":{"note":"1 finished workspace can close. Accept only closable.closeTaskIds with close: true, unless you keep a context for a follow-up. Closing can delete agent conversations. Removing a worktree deletes its ignored files. 1 more workspace does not fit. Read branches again after you accept.","closeTaskIds":["task_a"],`
	if !strings.HasPrefix(r.Text, want) {
		t.Fatalf("text = %s", r.Text)
	}
	if r := structured(branchesView{Closable: closableNote(nil), Branches: []service.Branch{}}); r.Text != `{"branches":[]}` {
		t.Fatalf("none = %s", r.Text)
	}
}

// The delegate's answer has the count's line, and none without a count.
func TestDelegateSaysHowManyAreIdle(t *testing.T) {
	t.Parallel()
	if d := delegation(service.Task{ID: "t", IdleWorkspaces: 7}); d.IdleWorkspaces !=
		"You have no open task in 7 workspaces. Read tasks with view branches." {
		t.Fatal(d.IdleWorkspaces)
	}
	if r := structured(delegation(service.Task{ID: "t"})); strings.Contains(r.Text, "idleWorkspaces") {
		t.Fatal(r.Text)
	}
}
