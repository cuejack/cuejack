package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// An executor's current step is its journal's latest tool call title, one
// bounded line without control characters, in the status and the agents
// list while it works. A new step does not change the revision.
func TestExecutorCurrentStep(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	tk := delegate(t, svc, "pull:a", "k1")
	c, _ := store.Context(ctx, tk.ContextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	tool := func(seq int64, title string) task.Observation {
		o := mustEntry(task.ObsActivity, hostToolLine(t, title, "in_progress"), host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: "call", Title: title}})
		o.Seq, o.AttemptID = seq, a.ID
		return o
	}
	message := mustEntry(task.ObsActivity, "message: done", host.Entry{Kind: "message", Text: "done"})
	message.Seq, message.AttemptID = 3, a.ID
	long := "Read\tinternal/service/status.go\n\u0007and " + strings.Repeat("x", 200)
	obs := []task.Observation{{Seq: 1, Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}, tool(2, long), message}
	if err := store.Import(ctx, c.SessionID, 0, 3, obs); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var executor StatusAgent
	agents, _ := statusAgents(st)
	for _, ag := range agents {
		if ag.ContextID == tk.ContextID {
			executor = ag
		}
	}
	step, line := executor.Step, hostToolLine(t, long, "in_progress")
	if executor.Status != task.StatusWorking || !strings.HasPrefix(step, "Read internal/service/status.go and xx") ||
		!strings.HasPrefix(line, "tool: "+step) || !strings.HasSuffix(step, "…") || strings.ContainsAny(step, "\t\n\u0007") {
		t.Fatalf("%+v %q", executor, step)
	}
	list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range list.Agents {
		if v.Kind == task.KindExecutor && v.Step != step {
			t.Fatalf("the agents list has another step: %+v", v)
		}
	}
	if err := store.Import(ctx, c.SessionID, 3, 4, []task.Observation{tool(4, "Edit status.go")}); err != nil {
		t.Fatal(err)
	}
	next, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	agents, _ = statusAgents(next)
	if agents[executor.Handle].Step != "Edit status.go" || next.Revision != st.Revision {
		t.Fatalf("step %q, revision %s then %s", agents[executor.Handle].Step, st.Revision, next.Revision)
	}
}

// A session's step shows only while its trusted status is working; the
// step never makes it working.
func TestSessionStepOnlyWhileWorking(t *testing.T) {
	t.Parallel()
	push := pushFake{seen: map[string]harness.Observation{
		"t1": {Status: task.StatusWorking, Step: harness.Step{Line: "git status"}},
		"t2": {Status: task.StatusIdle, Step: harness.Step{Line: "git log"}},
		"t3": {Status: task.StatusUnverifiable, Step: harness.Step{Line: "make"}},
	}}
	svc, _ := openRoster(t, push)
	ctx := context.Background()
	for _, o := range []string{"push:t1", "push:t2", "push:t3"} {
		if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: o}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := svc.Agents(ctx, Agent, AgentsRequest{Scope: ScopeMachine})
	if err != nil {
		t.Fatal(err)
	}
	steps := map[string]string{}
	for _, v := range list.Agents {
		steps[v.Status] = v.Step
	}
	if steps[task.StatusWorking] != "git status" || steps[task.StatusIdle] != "" || steps[task.StatusUnverifiable] != "" {
		t.Fatal(steps)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	agents, _ := statusAgents(st)
	for _, a := range agents {
		if (a.Status == task.StatusWorking) != (a.Step == "git status") || (a.Status != task.StatusWorking && a.Step != "") {
			t.Fatalf("%+v", a)
		}
	}
}

// unlistedFake is pushFake whose enumeration of the home "down" fails, as
// a Codex home without a shared app-server does.
type unlistedFake struct{ pushFake }

func (p unlistedFake) Enumerate(ctx context.Context, pass *harness.Pass, address json.RawMessage, d harness.Daemon) ([]string, error) {
	if string(address) == `{"home":"down"}` {
		return nil, errors.New("no shared app-server")
	}
	return p.pushFake.Enumerate(ctx, pass, address, d)
}

func TestUnlistedHomeNamesItsUnknownSessions(t *testing.T) {
	t.Parallel()
	seen := map[string]harness.Observation{"t1": {Status: task.StatusIdle}, "t2": {Status: task.StatusUnverifiable, Dormant: true}}
	svc, _ := openRoster(t, unlistedFake{pushFake{seen: seen}})
	ctx := context.Background()
	for _, o := range []string{"push:t1", "push:t2"} {
		// Formatting differs: equal addresses are one home.
		if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: o, Address: json.RawMessage(`{ "home": "down" }`)}); err != nil {
			t.Fatal(err)
		}
	}
	text := `Cuejack cannot list the push sessions in down. no shared app-server`
	// A plain error has no short reason.
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(st.NotCovered) != 1 || st.NotCovered[0] != text || len(st.Unlisted) != 1 || st.Unlisted[0].Line != 0 || len(st.Unlisted[0].Handles) != 0 ||
		st.Unlisted[0].Harness != "push" || fmt.Sprint(st.Unlisted[0].Places) != "[down]" || st.Unlisted[0].Reason != "" {
		t.Fatalf("%q %+v", st.NotCovered, st.Unlisted)
	}
	list, err := svc.Agents(ctx, Agent, AgentsRequest{Scope: ScopeMachine})
	if err != nil || len(list.NotCovered) != 1 || list.NotCovered[0] != text {
		t.Fatal("agents read the text unchanged", list.NotCovered, err)
	}
	seen["t1"] = harness.Observation{Status: task.StatusUnverifiable, Why: "The app-server did not answer."}
	if st, err = svc.Status(ctx, Owner, StatusRequest{}); err != nil {
		t.Fatal(err)
	}
	agents, _ := statusAgents(st)
	var t1 string
	for h, a := range agents {
		if a.Status == task.StatusUnverifiable && !a.Dormant {
			t1 = h
		}
	}
	if t1 == "" || len(st.Unlisted) != 1 || strings.Join(st.Unlisted[0].Handles, ",") != t1 {
		t.Fatalf("%+v %+v", st.Unlisted, agents)
	}
	b, _ := json.Marshal(Status{})
	if strings.Contains(string(b), "unlisted") {
		t.Fatal("unlisted is optional", string(b))
	}
}

// A paired machine's view is bounded here too: its step keeps the bound
// and shows only while that view says working.
func TestPeerStepIsBounded(t *testing.T) {
	t.Parallel()
	long := "Run\n" + strings.Repeat("y", 300)
	v := boundView(AgentView{Handle: "h@m", Status: task.StatusWorking, Step: long})
	if len(v.Step) > host.LineLimit-len("tool: ") || strings.Contains(v.Step, "\n") {
		t.Fatalf("%q", v.Step)
	}
	if v := boundView(AgentView{Handle: "h@m", Status: task.StatusIdle, Step: "Run"}); v.Step != "" {
		t.Fatalf("%q", v.Step)
	}
}

// A paired machine's working session keeps its step on the scope all
// list; a stale view is unverifiable here, so its step is gone too.
func TestRemoteStepOnScopeAll(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, pullFake{names: &sync.Map{}})
	ctx := context.Background()
	m := pairedB(t, store, true)
	a := bSession("claude-cli-aaaaaa", "worker")
	a.Status, a.Step = task.StatusWorking, "Read status.go"
	seeB(svc, m, a)
	got, err := svc.Agents(ctx, Agent, AgentsRequest{Scope: ScopeAll})
	if err != nil || len(got.Agents) != 1 || got.Agents[0].Status != task.StatusWorking || got.Agents[0].Step != "Read status.go" {
		t.Fatal(got, err)
	}
	svc.views.mu.Lock()
	svc.views.entries[m.PairingID].observed = time.Now().Add(-31 * time.Second)
	svc.views.mu.Unlock()
	got, err = svc.Agents(ctx, Agent, AgentsRequest{Scope: ScopeAll})
	if err != nil || len(got.Agents) != 1 || got.Agents[0].Status != task.StatusUnverifiable || got.Agents[0].Step != "" {
		t.Fatal(got, err)
	}
	// A peer from before steps sends none: no step, never a label.
	a.Step = ""
	seeB(svc, m, a)
	got, err = svc.Agents(ctx, Agent, AgentsRequest{Scope: ScopeAll})
	if err != nil || len(got.Agents) != 1 || got.Agents[0].Status != task.StatusWorking || got.Agents[0].Step != "" {
		t.Fatal(got, err)
	}
}

// hostToolLine is the timeline line the host makes of a tool call.
func hostToolLine(t *testing.T, title, status string) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"kind": "tool_call", "toolCall": map[string]any{"toolCallId": "call", "title": title, "status": status}})
	if err != nil {
		t.Fatal(err)
	}
	line, ok, err := host.TimelineLine(host.Record{Type: host.RecActivity, Data: data})
	if err != nil || !ok {
		t.Fatal(line, ok, err)
	}
	return line
}

// A step never shows more of a tool title than the activity lines another
// originator reads: a CJK title whose marker sits past the
// line's byte bound, and a title with a control character before the
// marker, show the marker in neither.
func TestStepShowsNoMoreThanTheActivityLine(t *testing.T) {
	t.Parallel()
	for name, title := range map[string]string{
		// 55 CJK runes are 165 bytes: past the line's bound.
		"cjk": strings.Repeat("中", 55) + "SYNTHETIC_MARKER",
		// The host makes each control a space, so the line is cut before
		// the marker; deleting the controls first would leave it in.
		"control": strings.Repeat("a\a", 80) + "SYNTHETIC_MARKER",
	} {
		t.Run(name, func(t *testing.T) {
			svc, store := openRoster(t, pullFake{names: &sync.Map{}})
			ctx := context.Background()
			tk := delegate(t, svc, "pull:owner", "k1")
			c, _ := store.Context(ctx, tk.ContextID)
			store.SetIncarnation(ctx, c.SessionID, "inc_test")
			a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
			if err != nil || a == nil {
				t.Fatal(err)
			}
			tool := mustEntry(task.ObsActivity, hostToolLine(t, title, "in_progress"), host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: "call", Title: title}})
			tool.Seq, tool.AttemptID = 2, a.ID
			if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Seq: 1, Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}, tool}); err != nil {
				t.Fatal(err)
			}
			other := AgentsRequest{Originator: "pull:other", Scope: ScopeMachine}
			list, err := svc.Agents(ctx, Agent, other)
			if err != nil {
				t.Fatal(err)
			}
			var v AgentView
			for _, x := range list.Agents {
				if x.Kind == task.KindExecutor {
					v = x
				}
			}
			d, err := svc.Agent(ctx, Agent, AgentRequest{AgentsRequest: other, Agent: v.Handle})
			if err != nil || d.Activity == nil || len(d.Activity.Lines) == 0 {
				t.Fatal(d, err)
			}
			line := d.Activity.Lines[len(d.Activity.Lines)-1].Text
			if v.Step == "" || d.Step != v.Step || strings.Contains(v.Step, "SYNTHETIC") || strings.Contains(line, "SYNTHETIC") || !strings.HasPrefix(line, "tool: "+v.Step) {
				t.Fatalf("step %q, line %q", v.Step, line)
			}
		})
	}
}

// For any title, an executor's step with its label is a prefix of (or
// equal to) the timeline line the host makes of it, and a title that
// leaves no text after the label is no step (no "tool:").
// The same holds for any session step line, label and ends.
func TestStepIsAPrefixOfItsLine(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(187, 2))
	pieces := []string{"a", "x", " ", "  ", "\t", "\n", "\a", "\u200b", "\u202e", "\u2028", "中", "é", "(", ")", " (completed)", " (pending)",
		": ", " (error)", "…", "tool: ", "SECRET", strings.Repeat("y", 40), strings.Repeat("字", 30)}
	random := func() string {
		var b strings.Builder
		for n := r.IntN(12); n > 0; n-- {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		return b.String()
	}
	statuses := []string{"", "pending", "in_progress", "completed", "failed"}
	for i := 0; i < 3000; i++ {
		title := random()
		line := hostToolLine(t, title, statuses[r.IntN(len(statuses))])
		o := harness.Observation{Status: task.StatusWorking, Step: executorStep}
		o.Step.Line = line
		step := currentStep(o)
		if step != "" && !strings.HasPrefix(line, "tool: "+step) {
			t.Fatalf("title %q: step %q is not in line %q", title, step, line)
		}
		if strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return -1
			}
			return r
		}, title)) == "" && step != "" {
			t.Fatalf("blank title %q gave step %q", title, step)
		}
		session := harness.Step{Line: random(), Label: random(), Ends: []string{" (error)", ": "}}
		shown := activityStep(session.Line)
		if got := currentStep(harness.Observation{Status: task.StatusWorking, Step: session}); got != "" && !strings.HasPrefix(shown, session.Label+got) {
			t.Fatalf("session step %q is not in its line %q (label %q)", got, shown, session.Label)
		}
	}
	empties := []harness.Step{{}, executorStep}
	for _, line := range []string{"tool:", "tool: ", "tool: (pending)", "tool:  (completed)"} {
		e := executorStep
		e.Line = line
		empties = append(empties, e)
	}
	for _, empty := range empties {
		if got := currentStep(harness.Observation{Status: task.StatusWorking, Step: empty}); got != "" {
			t.Fatalf("%+v gave %q", empty, got)
		}
	}
}
