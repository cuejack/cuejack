package service

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// Worktree tasks with titles of 160 four-byte characters (the largest a title
// encodes) and their first attempts committed, so the executor's task name that
// NextAttempt records is a copy too. A copy over 80 characters shows at any
// number of tasks, so a few tasks do.
func TestBoundedReadersCutEveryTitleCopy(t *testing.T) {
	t.Parallel()
	const n = 4
	ctx := context.Background()
	view := func(title string) ([]byte, Status) {
		svc, store := openRoster(t, pullFake{names: &sync.Map{}})
		work := gitRepo(t)
		for i := range n {
			tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:a", Key: fmt.Sprint("k", i), Profile: "fake", Brief: "b", Title: title, Cwd: work})
			if err != nil {
				t.Fatal(i, err)
			}
			c, err := store.Context(ctx, tk.ContextID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.SetIncarnation(ctx, c.SessionID, "synthetic-host"); err != nil {
				t.Fatal(err)
			}
			if a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "synthetic prompt" }); err != nil || a == nil {
				t.Fatal(a, err)
			}
		}
		v, err := svc.LinkView(ctx, MachineGrant{ID: "g", Scopes: federation.Scopes{View: true}}, "", 0)
		if err != nil {
			t.Fatalf("federation view: %v", err)
		}
		owner, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return v.Status, owner
	}
	title := strings.Repeat("𝄞", task.MaxTitle)
	long, owner := view(title)
	if bytes.Contains(long, []byte(strings.Repeat("𝄞", shortTitle))) {
		t.Fatal("a title copy over 80 characters reached the view")
	}
	if cuts := bytes.Count(long, []byte(strings.Repeat("𝄞", shortTitle-1)+"…")); cuts != 4*n {
		t.Fatalf("%d cut title copies in the view, want 4 of each of %d tasks (its title, its workspace's, its chain link's, its executor's name)", cuts, n)
	}
	if short, _ := view(strings.Repeat("𝄞", shortTitle)); len(long) > len(short) {
		t.Fatalf("view with %d-character titles %d B, with %d %d B", task.MaxTitle, len(long), shortTitle, len(short))
	}
	titles, names := 0, 0
	for _, r := range owner.Repositories {
		for _, w := range r.Workspaces {
			if w.Title != "" {
				titles++
				if w.Title != title {
					t.Fatalf("owner workspace title %q", w.Title)
				}
			}
			for _, a := range w.Agents {
				for _, tk := range a.Tasks {
					titles++
					if tk.Title != title {
						t.Fatalf("owner task title %q", tk.Title)
					}
				}
			}
		}
	}
	agents, _ := statusAgents(owner)
	for _, a := range agents {
		if a.RecordedName.Source == task.NameTask && a.RecordedName.Name == task.AgentName(title) {
			names++
		}
	}
	if titles != 2*n || names != n {
		t.Fatalf("whole in the owner status: %d of %d titles, %d of %d task names", titles, 2*n, names, n)
	}
	t.Logf("federation view %d B of %d", len(long), viewBytes)
}
