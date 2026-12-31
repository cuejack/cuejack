package service

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/outputs"
	planview "github.com/cuejack/cuejack/internal/plan"
	"github.com/cuejack/cuejack/internal/task"
)

// The largest valid notices make a page the other machine can read: every
// field at many times its bound, in the byte JSON escapes at its worst,
// still gives items below ItemBytes, and a page of them below
// federation.MaxBody; it holds at least its first notice.
func TestNoticePageOfLargestItemsDecodes(t *testing.T) {
	t.Parallel()
	huge := func(n int) string { return strings.Repeat("\x01", n) }
	many := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = huge(1 << 10)
		}
		return out
	}
	big := 1 << 20
	r := &Report{AttemptID: huge(big), Source: huge(big), Outcome: huge(big), Summary: huge(big), Branch: huge(big), Commits: many(200),
		Checks: many(200), Questions: many(50), CreatedAt: huge(big), AcceptedAt: huge(big),
		Typed: outputs.Typed{Verdict: huge(big), Head: huge(big), Run: many(100)}}
	d := TaskDetail{Task: Task{ID: huge(big), ContextID: huge(big), Key: huge(big), Profile: huge(big), Provider: huge(big), Cwd: huge(big),
		Brief: huge(big), Title: huge(big), State: huge(big), Reason: huge(big), AttemptID: huge(big), ApprovalID: huge(big), QuestionID: huge(big), Report: r,
		CreatedAt: huge(big), UpdatedAt: huge(big)},
		Messages: []Message{{Text: huge(big)}}, Activity: many(500), Attempts: []Attempt{{ID: huge(big), Report: r}}}
	items := make([]planview.Item, 50)
	for i := range items {
		items[i] = planview.Item{Content: huge(300), Status: "in_progress", Priority: "medium"}
	}
	p := planview.Bound(items)
	d.LatestPlan = &p
	var exports []task.Export
	for i := range 40 {
		exports = append(exports, task.Export{Sequence: int64(i + 1), NoticeID: huge(big), Kind: task.NoticeUpdate, TaskID: strings.Repeat("t", i+1),
			AttemptID: "att" + huge(big), ApprovalID: huge(big), QuestionID: huge(big), Detail: huge(big), CreatedAt: huge(big)})
	}
	read := func(id string) (snapshotted, error) {
		raw, err := json.Marshal(snapshot(d))
		// A report's files at their largest: 8, each name 128 bytes and
		// a type of 128 (file_uses' bounds), every byte escaped.
		var fs []federation.NoticeFile
		for range 8 {
			fs = append(fs, federation.NoticeFile{Name: huge(128), SHA256: strings.Repeat("a", 64), Size: 8 << 20, Media: huge(128), Ended: task.EndedRestored})
		}
		return snapshotted{Task: federation.Task{TaskID: id, ContextID: "ctx", Version: 1, Detail: raw}, Key: clip(huge(big)),
			reports: map[string]*Report{"att" + huge(big): r}, files: map[string][]federation.NoticeFile{"att" + huge(big): fs}}, err
	}
	page, err := buildPage(task.ExportPage{Epoch: "hep_x", Exports: exports}, read)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Notices) == 0 || page.Notices[0].Sequence != 1 || len(page.Notices) == len(exports) {
		t.Fatalf("page holds %d notices", len(page.Notices))
	}
	for i, n := range page.Notices {
		if len(n.Report) == 0 || len(n.Files) != 8 {
			t.Fatalf("item %d has no report or not its files", i)
		}
		a, _ := json.Marshal(n)
		b, _ := json.Marshal(page.Tasks[i])
		if len(a)+len(b) > ItemBytes {
			t.Fatalf("item %d is %d bytes", i, len(a)+len(b))
		}
	}
	raw, err := json.Marshal(page)
	if err != nil || len(raw) > pageBytes+ItemBytes || pageBytes+ItemBytes >= federation.MaxBody {
		t.Fatalf("page is %d bytes: %v", len(raw), err)
	}
	var back federation.NoticePage
	if err := federation.Decode(bytes.NewReader(raw), &back); err != nil || len(back.Notices) != len(page.Notices) {
		t.Fatalf("decode: %v", err)
	}
	var s TaskDetail
	if err := json.Unmarshal(page.Tasks[0].Detail, &s); err != nil || s.Report == nil || !s.Report.Partial || s.Brief != "" || len(s.Messages) != 0 || s.LatestPlan == nil || s.LatestPlan.Total != 50 {
		t.Fatalf("snapshot: %+v %v", s, err)
	}
}

// Attempt 1's late report while attempt 2 works, and with attempt 2's
// report committed too.
func TestLateAttemptNoticeKeepsItsReport(t *testing.T) {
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
			late := &task.ObservedReport{Outcome: "succeeded", Summary: "late but complete", Late: true}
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
				delete(want, n.AttemptID)
			}
			if len(want) != 0 {
				t.Fatalf("no notice with the report of %v: %+v", want, ns)
			}
		})
	}
}
