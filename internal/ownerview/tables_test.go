package ownerview

import (
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview/ownerviewtest"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
)

func tablesRepos() []RepositoryPresentation {
	agent := func(handle, kind, status string) AgentPresentation {
		return AgentPresentation{StatusAgent: service.StatusAgent{Handle: handle, Kind: kind, Status: status}, Label: handle + " label"}
	}
	return []RepositoryPresentation{{Workspaces: []WorkspacePresentation{{Agents: []AgentPresentation{
		agent("orch", "session", "working"), agent("other", "session", "idle"), agent("exec", "executor", "idle"), agent("gone", "session", "unverifiable"),
		agent("ended", "session", "stopped"),
	}}}}}
}

func TestPresentTables(t *testing.T) {
	now := time.Now()
	got := presentTables(ownerviewtest.Tables(now), tablesRepos(), now)
	if len(got) != 2 {
		t.Fatalf("tables %+v", got)
	}
	a, b := got[0], got[1]
	if !a.Host || a.Agents != 4 || a.HostName != "Robin" || a.Working != 2 || a.Left != "7d" || a.Offline || a.Hot || a.Newest != "alex-coder → orchestrator: PR #12 ready for review" {
		t.Fatalf("hosted %+v", a)
	}
	if len(a.People) != 3 || a.People[0].Initial != "R" || !a.People[0].Connected || a.People[2].Initial != "M" || a.People[2].Connected {
		t.Fatalf("people %+v", a.People)
	}
	if len(a.Seatable) != 1 || a.Seatable[0].Handle != "other" || a.Seatable[0].Label != "other label" {
		t.Fatalf("seatable %+v", a.Seatable)
	}
	if b.Host || b.Agents != 2 || b.HostName != "Jun" || !b.Offline || b.Left != "1h" || !b.Hot || b.Newest != "" || len(b.Seatable) != 2 {
		t.Fatalf("joined %+v", b)
	}
	// A line without names (an older Mac) shows the handles.
	unnamed := ownerviewtest.Tables(now)
	unnamed.Tables[0].Messages = []table.MessageLine{{From: "alex-coder@tbl_a", To: "orch", Text: "hi"}}
	if n := presentTables(unnamed, tablesRepos(), now)[0].Newest; n != "alex-coder@tbl_a → orch: hi" {
		t.Fatalf("unnamed newest %q", n)
	}
	missingLink := ownerviewtest.Tables(now)
	missingLink.Tables[0].Link = nil
	if !presentTables(missingLink, tablesRepos(), now)[0].Offline {
		t.Fatal("a missing link observation must not imply connected")
	}
	if got := presentTables(nil, nil, now); got == nil || len(got) != 0 {
		t.Fatalf("no tables %+v", got)
	}
	for _, c := range []struct {
		in    time.Duration
		left  string
		short bool
	}{{30 * time.Second, "<1m", true}, {45*time.Minute + time.Second, "45m", true}, {3*time.Hour + time.Second, "3h", false}, {48*time.Hour + time.Second, "2d", false}, {7*24*time.Hour - time.Hour, "7d", false}, {36*time.Hour - time.Minute, "1d", false}} {
		if left, short := TimeLeft(now.Add(c.in).UTC().Format(time.RFC3339Nano), now); left != c.left || short != c.short {
			t.Fatalf("%v: %q %v", c.in, left, short)
		}
	}
	if left, _ := TimeLeft("", now); left != "" {
		t.Fatal("a durable table has no end")
	}
}
