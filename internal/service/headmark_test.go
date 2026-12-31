package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
)

func TestRemoteNoticeKeepsTheHeadMark(t *testing.T) {
	t.Parallel()
	for _, second := range []bool{false, true} {
		t.Run(map[bool]string{false: "attempt 2 works", true: "both reported"}[second], func(t *testing.T) {
			ctx := context.Background()
			svc, b := open(t)
			a := openFresh(t)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			at := time.Now()
			if _, err := b.CreateInvitation(ctx, "mini", task.TokenHash("secret"), task.Scopes{Projects: []string{root}}, at, at.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			g, _, err := b.Pair(ctx, task.PairRequest{SecretHash: task.TokenHash("secret"), PairingID: "pai_aaa1", MachineID: "mch_" + strings.Repeat("a", 32),
				Fingerprint: task.TokenHash("key")}, at)
			if err != nil {
				t.Fatal(err)
			}
			h, err := svc.FederationHealth(ctx)
			if err != nil {
				t.Fatal(err)
			}
			m, _, err := a.AddMachine(ctx, task.Machine{PairingID: "pai_bbb1", Name: "b", MachineID: h.MachineID, Address: "127.0.0.1:1",
				Pin: strings.Repeat("1", 64), Fingerprint: strings.Repeat("2", 64)}, strings.Repeat("3", 64))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.MachinePaired(ctx, m.PairingID, g.ID, h.Epoch, task.Scopes{}); err != nil {
				t.Fatal(err)
			}
			fw, _, err := a.CreateForward(ctx, m.PairingID, "o", "forward-key", "delegate", strings.Repeat("d", 64), time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			no := false
			rec, err := svc.LinkDelegate(ctx, wireMachineGrant(g), h.Epoch, federation.Delegate{Key: fw.ID, Profile: "fake", Cwd: root, Brief: "one", Worktree: &no})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.CommitControl(ctx, fw.ID, confirmed(*rec.Task, h.Epoch), nil); err != nil {
				t.Fatal(err)
			}
			c, err := b.Context(ctx, rec.Task.ContextID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.SetIncarnation(ctx, c.SessionID, "inc_review"); err != nil {
				t.Fatal(err)
			}
			compose := func(task.Framing) string { return "b" }
			one, err := b.NextAttempt(ctx, c.SessionID, compose)
			if err != nil || one == nil {
				t.Fatal(err)
			}
			if err := b.Import(ctx, c.SessionID, 0, 3, []task.Observation{{Kind: task.ObsPrompt, AttemptID: one.ID, Turn: 1}, {Kind: task.ObsTurnEnd, Turn: 1},
				{Kind: task.ObsIdle, AttemptID: one.ID}}); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Message(ctx, Agent, rec.Task.TaskID, MessageRequest{Originator: task.LinkOriginator(g.ID), Text: "continue", Key: "continue"}); err != nil {
				t.Fatal(err)
			}
			two, err := b.NextAttempt(ctx, c.SessionID, compose)
			if err != nil || two == nil {
				t.Fatal(err)
			}
			late := &task.ObservedReport{Outcome: "succeeded", Summary: "late but complete", Late: true, Outputs: outputs.Typed{Verdict: outputs.GO, Head: strings.Repeat("a", 40), HeadUnverified: "the host did not check it"}}
			if err := b.Import(ctx, c.SessionID, 3, 5, []task.Observation{{Kind: task.ObsPrompt, AttemptID: two.ID, Turn: 2},
				{Kind: task.ObsReport, AttemptID: one.ID, Report: late}}); err != nil {
				t.Fatal(err)
			}
			if second {
				if err := b.Import(ctx, c.SessionID, 5, 6, []task.Observation{{Kind: task.ObsReport, AttemptID: two.ID,
					Report: &task.ObservedReport{Outcome: "failed", Summary: "current report"}}}); err != nil {
					t.Fatal(err)
				}
			}
			page, err := svc.LinkNotices(ctx, wireMachineGrant(g), h.Epoch, federation.Pull{})
			if err != nil {
				t.Fatal(err)
			}
			items, err := imported(page)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.ImportNotices(ctx, m.PairingID, h.MachineID, h.Epoch, items); err != nil {
				t.Fatal(err)
			}
			ns, err := a.Notices(ctx, "o", nil)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{one.ID: "late but complete"}
			if second {
				want[two.ID] = "current report"
			}
			for _, n := range ns {
				if n.Kind != task.NoticeResult && n.Kind != task.NoticeUpdate {
					continue
				}
				if s, ok := want[n.AttemptID]; !ok || n.Summary != s || n.Outcome == "" {
					t.Fatalf("notice of %s: outcome %q summary %q", n.AttemptID, n.Outcome, n.Summary)
				}
				if n.AttemptID == one.ID && (n.Head == "" || n.HeadUnverified != "the host did not check it") {
					t.Errorf("remote notice head=%q headUnverified=%q", n.Head, n.HeadUnverified)
				}
				delete(want, n.AttemptID)
			}
			if len(want) != 0 {
				t.Fatalf("no notice with the report of %v: %+v", want, ns)
			}
		})
	}
}

// An annotated tag object's sha is not a commit of the branch, though
// git peels it to one.
func TestTagObjectIsNotABranchCommit(t *testing.T) {
	t.Parallel()
	repo := gitRepo(t)
	git(t, repo, "tag", "-a", "release", "-m", "tag")
	tag := revParse(t, repo, "refs/tags/release")
	head := revParse(t, repo, "HEAD")
	why := notOnBranch(context.Background(), &task.Workspace{Kind: task.DirectoryKind, Path: repo}, Branch{Head: head}, tag)
	t.Logf("branch head=%s annotated tag object=%s reason=%q", head, tag, why)
	if why == "" {
		t.Fatal("approved head is a tag object, not any commit in branch history")
	}
}

// The branch check across workspace kinds: a directory workspace in git,
// a detached HEAD, no workspace and an unknown head.
func TestNotOnBranchWorkspaceKinds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := gitRepo(t)
	head := revParse(t, repo, "HEAD")
	if why := notOnBranch(ctx, &task.Workspace{Kind: task.DirectoryKind, Path: repo}, Branch{Head: head}, head); why != "" {
		t.Fatal(why)
	}
	git(t, repo, "checkout", "--detach", head)
	branch, tip, unknown, _ := headNow(ctx, &task.Workspace{Kind: task.DirectoryKind, Path: repo})
	if branch != "" || tip != head || unknown != "" {
		t.Fatal(branch, tip, unknown)
	}
	if why := notOnBranch(ctx, &task.Workspace{Kind: task.DirectoryKind, Path: repo}, Branch{Head: tip}, head); why != "" {
		t.Fatal(why)
	}
	if why := notOnBranch(ctx, nil, Branch{}, head); why != "no branch to check it against" {
		t.Fatal(why)
	}
	if why := notOnBranch(ctx, &task.Workspace{Kind: task.DirectoryKind, Path: repo}, Branch{HeadUnknown: "unknown"}, head); why != "the branch head is unknown" {
		t.Fatal(why)
	}
}
