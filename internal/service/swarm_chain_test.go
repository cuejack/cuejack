package service

import (
	"context"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
)

// A swarm counts once in its workspace's chain, by its parent: its
// members' tasks are in no link, cut count, cut verdict or round, before
// its publication, with a member's verdict, and after the owner's
// acceptance closed the members' contexts. The parent's link carries its
// public report: the published verdict counts as its round, it stays open
// until the owner accepts the publication (the finalizer's own acceptance
// is not the parent's), and a member's private verdict counts nowhere.
func TestStatusChainCountsTheSwarmOnce(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	repo := gitRepo(t)
	plan := &task.WorkspacePlan{Root: t.TempDir(), Dir: "work", Name: "level-1", Repo: repo, Base: "main", BaseRef: "refs/heads/main",
		Commit: strings.Repeat("a", 40)}
	in := swarmRequest(t, "s1")
	in.Cwd = repo
	in.Members = MemberList{Set: true, Members: []MemberRequest{{Name: Of("port"), Profile: Of("fake"), Count: Of(32)}}}
	in.Finalizer = Of("port-1")
	p := recordSwarm(t, s, in, plan)
	chain := func() StatusWorkspace {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range st.Repositories {
			for _, w := range r.Workspaces {
				if w.ID == p.Workspace.ID {
					return w
				}
			}
		}
		t.Fatal("no swarm workspace")
		return StatusWorkspace{}
	}
	once := func(when, verdict string, rounds int, reported, accepted, atRest bool) {
		t.Helper()
		w := chain()
		if len(w.Chain) != 1 || w.Chain[0].TaskID != p.ID || w.ChainMore != 0 || w.ChainVerdicts != 0 || w.Rounds != rounds {
			t.Fatalf("%s: chain %d links (first %+v), more %d, before %d, rounds %d", when, len(w.Chain), w.Chain, w.ChainMore, w.ChainVerdicts, w.Rounds)
		}
		l := w.Chain[0]
		for _, sw := range w.Swarms {
			if sw.Verdict != verdict || sw.Report != reported {
				t.Fatalf("%s: the swarm's verdict %q, report %v", when, sw.Verdict, sw.Report)
			}
		}
		if l.Verdict != verdict || l.Reported != reported || l.Accepted != accepted || w.AtRest != atRest {
			t.Fatalf("%s: verdict %q reported %v accepted %v atRest %v", when, l.Verdict, l.Reported, l.Accepted, w.AtRest)
		}
	}
	once("recorded", "", 0, false, false, false)
	j := newJournal(t, s)
	m := p.Swarm.Members
	j.report(Task{ID: m[1].TaskID, ContextID: m[1].ContextID}, outputs.Typed{Verdict: outputs.NOGO, Head: strings.Repeat("b", 40)})
	once("a member's verdict", "", 0, false, false, false)
	j.report(Task{ID: m[0].TaskID, ContextID: m[0].ContextID}, outputs.Typed{Verdict: outputs.GO, Head: strings.Repeat("c", 40)})
	once("published", outputs.GO, 1, true, false, false)
	// The finalizer's own task accepted alone: the parent's publication is
	// still pending, so its link is not accepted and the workspace not at rest.
	if _, err := svc.Accept(ctx, Owner, m[0].TaskID, OriginatorRequest{}); err != nil {
		t.Fatal(err)
	}
	once("the finalizer accepted alone", outputs.GO, 1, true, false, false)
	if _, err := svc.Accept(ctx, Owner, p.ID, OriginatorRequest{}); err != nil {
		t.Fatal(err)
	}
	once("accepted", outputs.GO, 1, true, true, true)
}
