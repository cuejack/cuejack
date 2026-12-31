package menubar

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// A task that reported and that a follow-up may not accept (the ledger's owner
// wait) needs the owner on Home: its row, its gold card and its branch's count.
// So does one whose request the owner's selection takes because its caller
// cannot answer now, though a follow-up accepts it. The fixtures cover each owner
// wait and a control for each: uncertain after a report, a pending question
// that outlives its turn and the same question completed, an escalated
// approval, an approval without a one-time reject or allow, one with both
// (also beside a persistent choice) and a plain report. Synthetic journals; no host or harness runs.
func TestHomeNeedsYouAgreesWithFollowUp(t *testing.T) {
	ctx := context.Background()
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg, err := harness.NewRegistry(pullSessions{})
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(store, host.ProfilesConfig(plugins, []host.Profile{{Name: "fake", Purpose: "fixture", Permissions: host.PermissionsRelay,
		Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}}),
		reg)

	type run struct {
		session, attempt string
		seq              int64
	}
	observe := func(r *run, obs ...task.Observation) {
		t.Helper()
		if err := store.Import(ctx, r.session, r.seq, r.seq+int64(len(obs)), obs); err != nil {
			t.Fatal(err)
		}
		r.seq += int64(len(obs))
	}
	start := func(key string) (service.Task, *run) {
		t.Helper()
		tk, err := svc.Delegate(ctx, service.Agent, service.DelegateRequest{Originator: "me", Key: key, Profile: "fake", Brief: key,
			Cwd: t.TempDir(), Worktree: new(bool)})
		if err != nil {
			t.Fatal(err)
		}
		c, err := store.Context(ctx, tk.ContextID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.SetIncarnation(ctx, c.SessionID, "inc_test"); err != nil {
			t.Fatal(err)
		}
		a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return key })
		if err != nil || a == nil {
			t.Fatal(a, err)
		}
		r := &run{session: c.SessionID, attempt: a.ID}
		observe(r, task.Observation{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1})
		return tk, r
	}
	report := func(r *run) {
		observe(r, task.Observation{Kind: task.ObsReport, AttemptID: r.attempt, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}})
	}
	end := func(r *run) { observe(r, task.Observation{Kind: task.ObsTurnEnd, Turn: 1, StopReason: "end_turn"}) }
	approval := func(r *run, kinds ...string) string {
		var options []map[string]string
		for i, k := range kinds {
			options = append(options, map[string]string{"optionId": fmt.Sprint("o", i), "kind": k})
		}
		raw, _ := json.Marshal(options)
		observe(r, task.Observation{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "ap_" + r.attempt,
			Options: raw}})
		aps, _, err := store.Approvals(ctx, "me", 0, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range aps {
			if a.AttemptID == r.attempt {
				return a.ID
			}
		}
		t.Fatal("no approval")
		return ""
	}
	question := func(r *run) {
		observe(r, task.Observation{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "q_" + r.attempt, Mode: "form",
			Message: "Which?", OutsideTurn: true}})
	}

	want := map[string]bool{} // task id -> it needs the owner; a follow-up leaves it unaccepted
	plain, r := start("plain")
	report(r)
	end(r)
	want[plain.ID] = false

	uncertain, r := start("uncertain")
	report(r)
	observe(r, task.Observation{Kind: task.ObsRecovery, Turn: 1, Verdict: task.PhaseUncertain})
	want[uncertain.ID] = true

	asks, r := start("question")
	question(r)
	report(r)
	end(r)
	want[asks.ID] = false // its caller can still answer

	asked, r := start("question-completed")
	question(r)
	report(r)
	end(r)
	observe(r, task.Observation{Kind: task.ObsQuestionCompleted, Turn: 1, Question: &task.ObservedQuestion{HostID: "q_" + r.attempt}})
	want[asked.ID] = false

	escalated, r := start("approval-escalated")
	id := approval(r, "allow_once")
	if _, err := store.Decide(ctx, task.Decision{Originator: "me", ID: id, Escalate: true, Reason: "owner decides"}); err != nil {
		t.Fatal(err)
	}
	report(r)
	want[escalated.ID] = true

	always, r := start("approval-always")
	approval(r, "allow_always")
	report(r)
	want[always.ID] = true

	// Only a request an agent can answer either way once is the agent's:
	// a one-time allow alone needs the owner to reject it.
	allowOnly, r := start("approval-allow-only")
	approval(r, "allow_once")
	report(r)
	want[allowOnly.ID] = true

	once, r := start("approval-once")
	approval(r, "allow_once", "reject_once")
	report(r)
	want[once.ID] = false

	// A persistent choice beside both one-time choices is the agent's to
	// leave to the owner (by escalation).
	beside, r := start("approval-always-beside")
	approval(r, "allow_always", "allow_once", "reject_once")
	report(r)
	want[beside.ID] = false

	st, err := svc.Status(ctx, service.Owner, service.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// The caller has no live session, so the two requests it could answer
	// are the owner's too; once it answers, they are the caller's.
	byCaller := map[string]bool{once.ID: true, beside.ID: true}
	kinds := map[string]string{uncertain.ID: ownerview.FaceUncertain}
	var refs []string
	for _, answers := range []bool{false, true} {
		for i := range st.Approvals {
			st.Approvals[i].AgentAnswers = answers
		}
		seen, needs, count := 0, 0, 0
		m := shapeAt(plugins, st, time.Now())
		for _, rp := range m.Presentation.Repositories {
			for _, w := range rp.Workspaces {
				if w.Card == nil {
					continue
				}
				count += w.Card.Needs
				for _, row := range w.Card.Rows {
					need := want[row.TaskID] || byCaller[row.TaskID] && !answers
					face := ownerview.FaceOK
					if need {
						needs++
						face = cmp.Or(kinds[row.TaskID], ownerview.FaceApproval)
					} else if row.TaskID == asks.ID {
						face = ownerview.FaceQuery
					} else if byCaller[row.TaskID] {
						face = ownerview.FaceAsk
					}
					line, action := "Report ready", ""
					if w, ok := map[string][2]string{ownerview.FaceApproval: {"Needs approval", "Review"}, ownerview.FaceAsk: {"Needs approval", "Review"}, ownerview.FaceQuery: {"Asks a question", "Answer"}, ownerview.FaceUncertain: {"Status unknown", "Resolve"}}[face]; ok {
						line, action = w[0], w[1]
					}
					if n := row.Need; row.Line != line || (n != nil) != (action != "") || n != nil && (n.Action != action || n.ID == "" || n.Card.Face != face || n.Card.Result != "") {
						t.Errorf("answers %t, Home row of %s: %q, need %+v, want %q, %q", answers, row.TaskID, row.Line, n, line, action)
					}
					if row.NeedsOwner() != need || row.Card.Face != face || row.Card.Result != "Succeeded" {
						t.Errorf("answers %t, Home row of %s: NeedsOwner %t, card %+v; want %t, %s", answers, row.TaskID, row.NeedsOwner(), row.Card, need, face)
					}
					seen++
				}
			}
		}
		if seen != len(want) || count != needs {
			t.Fatalf("answers %t: %d rows of %d, badges count %d of %d needs", answers, seen, len(want), count, needs)
		}
		if !slices.ContainsFunc(m.Needs, func(n ownerview.Need) bool { return n.Kind == "resolve" && n.TaskID == uncertain.ID }) {
			t.Errorf("answers %t: the unresolved task has no Needs-you card", answers)
		}
		// Every task of a Needs-you card is one of these rows.
		for _, n := range m.Needs {
			if n.TaskID != "" && !want[n.TaskID] && (answers || !byCaller[n.TaskID]) {
				t.Errorf("answers %t: a Needs-you card of %s without its row", answers, n.TaskID)
			}
		}
	}
	for id, needs := range want {
		if tk, err := store.Get(ctx, id); err != nil || tk.State != task.Completed || tk.Result == nil {
			t.Fatalf("fixture %s is not a completed report: %+v %v", id, tk, err)
		}
		refs = append(refs, id)
		// Its own page shows the report, and the need beside it.
		detail, err := svc.Task(ctx, service.Owner, id, service.TaskQuery{})
		if err != nil {
			t.Fatal(err)
		}
		page := TaskPage{TaskDetail: detail, RawState: detail.State}
		page.decide(plugins)
		if page.Card.Face != ownerview.FaceOK || (page.Need != nil) != (needs || byCaller[id] || id == asks.ID) || page.Need != nil && (page.Need.For == service.WaitCaller) != (id == asks.ID) {
			t.Errorf("the page of %s: %+v, need %+v, waits %+v", id, page.Card, page.Need, detail.Page.Waits)
		}
	}
	next, err := svc.Delegate(ctx, service.Agent, service.DelegateRequest{Originator: "me", Key: "next", Profile: "fake", Brief: "next",
		Cwd: t.TempDir(), Worktree: new(bool), ReferenceTaskIDs: refs})
	if err != nil {
		t.Fatal(err)
	}
	for id, needs := range want {
		if slices.Contains(next.Accepted, id) == (needs || id == asks.ID) {
			t.Fatalf("%s: a follow-up accepted=%t (%v)", id, needs, next.Accepted)
		}
	}

	// The popover resolves the reported task: from its button, through the
	// confirmation, to the host's answer in the ledger.
	c, err := store.Context(ctx, uncertain.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	var posts atomic.Int64
	popover := Controller{Plugins: plugins, Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost {
			d, err := svc.Task(r.Context(), service.Owner, uncertain.ID, service.TaskQuery{})
			if err != nil {
				t.Error(err)
			}
			json.NewEncoder(w).Encode(d)
			return
		}
		posts.Add(1)
		var in service.ResolveRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		done := make(chan struct{})
		go func() { // the host: it confirms what the ledger asks it
			defer close(done)
			for r.Context().Err() == nil {
				if asked, err := store.Controls(ctx, c.SessionID); err == nil && asked.Resolve != nil {
					if err := store.Import(ctx, c.SessionID, 3, 4, []task.Observation{{Kind: task.ObsResolved, Turn: 1, Basis: "verified"}}); err != nil {
						t.Error(err)
					}
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
		}()
		out, err := svc.Resolve(r.Context(), service.Owner, uncertain.ID, in)
		<-done
		if err != nil {
			t.Error(err)
		}
		json.NewEncoder(w).Encode(out)
	})}
	ui := &fakeUI{}
	ask := func(generation int64) error {
		return popover.Handle(ctx, fmt.Appendf(nil, `{"action":"resolve","id":%q,"generation":%d,"reason":"the process ended"}`, uncertain.ID, generation), ui)
	}
	generation := func() int64 {
		tk, err := store.Get(ctx, uncertain.ID)
		if err != nil {
			t.Fatal(err)
		}
		return tk.Generation
	}()
	if err := ask(generation); err != nil || posts.Load() != 0 || !strings.Contains(ui.body, "the process ended") {
		t.Fatal("not confirmed", err, posts.Load(), ui.body)
	}
	ui.confirmed = true
	if err := ask(generation + 1); err == nil || posts.Load() != 0 {
		t.Fatal("another generation", err, posts.Load())
	}
	if err := ask(generation); err != nil || posts.Load() != 1 {
		t.Fatal(err, posts.Load())
	}
	if done, refused, err := store.ResolutionOutcome(ctx, uncertain.ID, generation); err != nil || !done || refused != "" {
		t.Fatal(done, refused, err)
	}
	d, err := svc.Task(ctx, service.Owner, uncertain.ID, service.TaskQuery{})
	if v := ownerview.PageOf(plugins, d); err != nil || v.Need != nil || v.Card.Face != ownerview.FaceOK {
		t.Fatalf("after the resolution: %+v, need %+v, %v", v.Card, v.Need, err)
	}
	if err := ask(generation); err == nil || posts.Load() != 1 {
		t.Fatal("a resolved task", err, posts.Load())
	}
}

// fresh is a migrated ledger, built once per test process by task.Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

// freshPath puts a copy of a fresh ledger, with its own machine identity,
// at path and returns path.
func freshPath(t testing.TB, path string) string {
	t.Helper()
	fresh.CopyLedger(t, path)
	return path
}
