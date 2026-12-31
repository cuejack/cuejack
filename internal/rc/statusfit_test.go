package rc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// fixedStatus answers st to a first read and holds a long poll until it
// ends, as an owner with no change does.
type fixedStatus struct {
	rc.Owner
	st service.Status
}

func (f *fixedStatus) Status(ctx context.Context, in service.StatusRequest) (service.Status, error) {
	if in.Since != "" {
		select {
		case <-ctx.Done():
			return service.Status{}, ctx.Err()
		case <-time.After(in.Wait):
		}
	}
	return f.st, nil
}

// manyTasks is the owner status of n open tasks, each in its own worktree
// with a title of 160 four-byte characters (task.MaxTitle), cloned from
// one task the rig delegated; each seventh waits for an approval.
func manyTasks(t *testing.T, r *rig, n int) service.Status {
	t.Helper()
	ctx := context.Background()
	repo := t.TempDir()
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=f", "-c", "user.email=f@invalid", "-c", "commit.gpgsign=false"}, a...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	r.svc.SetWorktreeRoot(t.TempDir())
	title := func(i int) string {
		p := fmt.Sprintf("%04d ", i)
		return p + strings.Repeat("𝄞", task.MaxTitle-len(p))
	}
	if _, err := r.svc.Delegate(ctx, service.Agent, service.DelegateRequest{Originator: "me", Key: "k", Profile: "fake", Brief: "b", Title: title(0), Cwd: repo}); err != nil {
		t.Fatal(err)
	}
	st, err := r.svc.Status(ctx, service.Owner, service.StatusRequest{})
	if err != nil || len(st.Repositories) != 1 || len(st.Repositories[0].Workspaces) != 1 {
		t.Fatal(st, err)
	}
	one := st.Repositories[0].Workspaces[0]
	base := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	var ws []service.StatusWorkspace
	for i := range n {
		id := fmt.Sprintf("%04d", i)
		w := one
		w.ID, w.Name, w.Title, w.Seq, w.Path, w.Branch = w.ID+id, w.Name+id, title(i), int64(i+1), w.Path+id, w.Branch+id
		a := w.Agents[0]
		a.Handle, a.ContextID, a.Cwd = a.Handle+id, a.ContextID+id, w.Path
		tk := a.Tasks[0]
		tk.TaskID, tk.Title = tk.TaskID+id, w.Title
		tk.CreatedAt = base.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
		if i%7 == 0 {
			tk.State, tk.Reason, tk.Wait = task.InputRequired, "approval", service.WaitApproval
		}
		a.Tasks = []service.StatusTask{tk}
		w.Agents, w.UsedBy, w.Chain = []service.StatusAgent{a}, []string{a.Handle}, nil
		for _, l := range one.Chain {
			l.TaskID, l.ContextID, l.Title, l.State = tk.TaskID, a.ContextID, tk.Title, tk.State
			w.Chain = append(w.Chain, l)
		}
		ws = append(ws, w)
	}
	st.Repositories[0].Workspaces = ws
	return st
}

// phoneCounts checks that body, a phone status view, shows and counts
// the n tasks of want by state, and every executor and workspace.
func phoneCounts(t *testing.T, body []byte, want service.Status, n int) string {
	t.Helper()
	var v rc.View
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatal(err)
	}
	states := map[string]int{}
	agents, workspaces := 0, 0
	for _, r := range v.Repos {
		for _, w := range r.Workspaces {
			workspaces++
			for _, a := range w.Agents {
				agents++
				// The phone's rows carry display words.
				for _, tk := range a.Tasks {
					state := task.Submitted
					if strings.HasPrefix(tk.State, "pending") {
						state = task.InputRequired
					}
					states[state]++
				}
			}
		}
	}
	ns := v.NotShown
	if ns == nil {
		t.Fatal("no notShown")
	}
	waiting := (n + 6) / 7
	if states[task.InputRequired]+ns.Tasks[task.InputRequired] != waiting || states[task.Submitted]+ns.Tasks[task.Submitted] != n-waiting ||
		agents+ns.Agents != n || workspaces+ns.Workspaces != n {
		t.Fatalf("shown %v, %d agents, %d workspaces; not shown %+v", states, agents, workspaces, *ns)
	}
	if ns.Tasks[task.InputRequired] > 0 && states[task.Submitted] > 0 {
		t.Fatalf("an open task is shown while one that waits for the owner is not: %v %+v", states, *ns)
	}
	if v.AgentCount != fmt.Sprintf("%d agents", n) {
		t.Fatalf("agent count %q", v.AgentCount)
	}
	return fmt.Sprintf("%d B: shown %v, not shown %+v", len(body), states, *ns)
}

// 500 and 2,000 open tasks with the largest titles.
func TestStatusTasksFitThePhone(t *testing.T) {
	t.Parallel()
	for _, n := range []int{500, 2000} {
		f := &fixedStatus{}
		r := newRigWith(t, rigOptions{owner: func(o rc.Owner) rc.Owner { f.Owner = o; return f }})
		f.st = manyTasks(t, r, n)
		p, _ := r.device("phone")
		reply := p.call("status.read", ``)
		if reply.Status != http.StatusOK || len(reply.Body) > relay.MaxMessage {
			t.Fatalf("%d tasks: status.read %d, %d B", n, reply.Status, len(reply.Body))
		}
		t.Logf("%d tasks, status.read %s", n, phoneCounts(t, reply.Body, f.st, n))
		p.send(relay.Sub{Stream: relay.StreamStatus})
		se := p.event(relay.StreamStatus)
		p.send(relay.Ack{Stream: relay.StreamStatus, Seq: se.Seq})
		p.send(relay.Unsub{Stream: relay.StreamStatus})
		if se.Status != http.StatusOK || len(se.Body) > relay.MaxMessage {
			t.Fatalf("%d tasks: status event %d, %d B", n, se.Status, len(se.Body))
		}
		t.Logf("%d tasks, status event %s", n, phoneCounts(t, se.Body, f.st, n))
	}
}
