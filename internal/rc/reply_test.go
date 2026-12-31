package rc_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/service"
)

// The phone's view has each idle agent's last reply; in a view that is too
// large the words go before a task does, and when each reply was made stays.
func TestTheViewHasTheLastReplies(t *testing.T) {
	t.Parallel()
	f := &fixedStatus{}
	r := newRigWith(t, rigOptions{owner: func(o rc.Owner) rc.Owner { f.Owner = o; return f }})
	line := strings.Repeat("改", 119) + "…"
	seed := manyTasks(t, r, 1)
	p, _ := r.device("phone")
	fill := func(n int) (tasks, lines, times int) {
		t.Helper()
		w := seed.Repositories[0].Workspaces[0]
		one := w.Agents[0]
		w.Agents = nil
		for i := range n {
			a := one
			a.Handle = fmt.Sprintf("%s%04d", one.Handle, i)
			a.Status, a.Reply = "idle", &service.StatusReply{ID: "t1", At: "2026-12-24T09:00:00Z", Line: line}
			w.Agents = append(w.Agents, a)
		}
		f.st = seed
		f.st.Repositories = []service.StatusRepository{{Repository: seed.Repositories[0].Repository, Kind: seed.Repositories[0].Kind, Workspaces: []service.StatusWorkspace{w}}}
		var v rc.View
		if err := json.Unmarshal(p.call("status.read", ``).Body, &v); err != nil {
			t.Fatal(err)
		}
		for _, a := range v.Repos[0].Workspaces[0].Agents {
			tasks += len(a.Tasks)
			if a.Reply != nil && a.Reply.Line == line {
				lines++
			}
			if a.Reply != nil && a.Reply.At != "" && a.Reply.ID == "t1" {
				times++
			}
		}
		return tasks, lines, times
	}
	if tasks, lines, times := fill(120); tasks != 120 || lines != 120 || times != 120 {
		t.Fatalf("120 agents: %d tasks, %d lines, %d times", tasks, lines, times)
	}
	over := 0
	for n := 200; n < 2000 && over == 0; n += n / 5 {
		tasks, lines, times := fill(n)
		if lines != 0 && lines != n {
			t.Fatalf("%d agents: %d lines", n, lines)
		}
		if lines == 0 && tasks == n && times == n {
			over = n
		}
	}
	if over == 0 {
		t.Fatal("no size at which only the lines went")
	}
	t.Logf("%d agents: every task, no line", over)
}
