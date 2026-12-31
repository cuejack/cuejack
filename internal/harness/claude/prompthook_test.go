package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

var _ harness.PromptHook = Plugin{}

// fakeLink is the daemon side of a hook: it records the opened prompt and
// gives the choice the test sets.
type fakeLink struct {
	mu     sync.Mutex
	opened []harness.Prompt
	closed []string
	// outcomes are the Close outcomes, in order.
	outcomes []string
	choice   *harness.PromptChoice
	openErr  error
	waitErr  error
	waits    int
	onWait   func(n int)
	// role is what Open answers; used names every Wait's and Close's
	// originator.
	role string
	used []string
}

func (l *fakeLink) Open(_ context.Context, session string, p harness.Prompt) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if session != "claude:sess-1" {
		return "", errors.New("wrong session " + session)
	}
	l.opened = append(l.opened, p)
	if l.role == "" {
		return session, l.openErr
	}
	return l.role, l.openErr
}

func (l *fakeLink) Wait(_ context.Context, originator, id string, wait time.Duration) (harness.PromptChoice, bool, error) {
	l.mu.Lock()
	l.used = append(l.used, originator)
	l.waits++
	n, hook := l.waits, l.onWait
	l.mu.Unlock()
	if hook != nil {
		hook(n)
	}
	time.Sleep(min(wait, 5*time.Millisecond))
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.waitErr != nil {
		return harness.PromptChoice{}, false, l.waitErr
	}
	if l.choice != nil {
		return *l.choice, true, nil
	}
	return harness.PromptChoice{}, false, nil
}

func (l *fakeLink) Close(_ context.Context, originator, id, outcome string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.used = append(l.used, originator)
	l.closed = append(l.closed, id)
	l.outcomes = append(l.outcomes, outcome)
	return nil
}

// hookEnv is a synthetic Claude Code config dir with the session's record.
type hookEnv struct {
	t      *testing.T
	config string
	pid    int
}

func newHookEnv(t *testing.T) *hookEnv {
	t.Helper()
	if !recordsOS {
		t.Skip("session records are checked on macOS only")
	}
	old := []time.Duration{recordWait, settleEvery, waitChunk, stopGrace}
	recordWait, settleEvery, waitChunk, stopGrace = 200*time.Millisecond, 10*time.Millisecond, 10*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { recordWait, settleEvery, waitChunk, stopGrace = old[0], old[1], old[2], old[3] })
	e := &hookEnv{t: t, config: t.TempDir(), pid: 4242}
	if err := os.MkdirAll(recordsDir(e.config), 0o755); err != nil {
		t.Fatal(err)
	}
	e.record("waiting")
	return e
}

func (e *hookEnv) recordOf(session, status string) { e.recordFull(session, status, 1000) }

func (e *hookEnv) recordFull(session, status string, at int64) {
	b, _ := json.Marshal(map[string]any{"pid": e.pid, "sessionId": session, "version": "2.1.311", "pidDomain": "darwin", "status": status,
		"waitingFor": "permission prompt", "statusUpdatedAt": at})
	if err := os.WriteFile(recordPath(e.config, e.pid), b, 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *hookEnv) record(status string) { e.recordOf("sess-1", status) }

// input is the hook's stdin of one dialog, as Claude Code 2.1.311 gives it:
// suggestions are there, and no call id.
func (e *hookEnv) input(tool string, input any) []byte {
	b, _ := json.Marshal(map[string]any{"session_id": "sess-1", "transcript_path": "/nowhere.jsonl", "hook_event_name": "PermissionRequest",
		"tool_name": tool, "tool_input": input, "permission_mode": "default",
		"permission_suggestions": []any{map[string]any{"type": "setMode", "mode": "acceptEdits", "destination": "session"}}})
	return b
}

func (e *hookEnv) runCtx(ctx context.Context, link harness.PromptLink, env map[string]string, tool string, input any) (string, error) {
	vars := map[string]string{"CLAUDE_CONFIG_DIR": e.config, "CLAUDE_PID": "4242"}
	for k, v := range env {
		vars[k] = v
	}
	var out bytes.Buffer
	err := Plugin{}.RunPromptHook(ctx, harness.HookIO{In: bytes.NewReader(e.input(tool, input)), Out: &out,
		Getenv: func(k string) string { return vars[k] }}, link)
	return out.String(), err
}

func (e *hookEnv) run(link harness.PromptLink, env map[string]string, tool string, input any) (string, error) {
	return e.runCtx(context.Background(), link, env, tool, input)
}

func decoded(t *testing.T, out string) map[string]any {
	t.Helper()
	var v struct {
		H struct {
			Event    string         `json:"hookEventName"`
			Decision map[string]any `json:"decision"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.H.Event != "PermissionRequest" {
		t.Fatalf("output %q: %v", out, err)
	}
	return v.H.Decision
}

var bash = map[string]any{"command": "touch a.txt", "description": "Create a.txt"}

func TestPromptHookPrintsTheChoice(t *testing.T) {
	for _, c := range []struct {
		option string
		check  func(map[string]any) bool
	}{
		{"allow", func(d map[string]any) bool { return d["behavior"] == "allow" && d["updatedPermissions"] == nil }},
		{"deny", func(d map[string]any) bool { return d["behavior"] == "deny" && d["message"] == denyMessage }},
	} {
		e := newHookEnv(t)
		link := &fakeLink{choice: &harness.PromptChoice{Option: c.option}}
		out, err := e.run(link, nil, "Bash", bash)
		if err != nil || !c.check(decoded(t, out)) {
			t.Fatalf("%s: %q %v", c.option, out, err)
		}
		if len(link.outcomes) != 1 || link.outcomes[0] != harness.HookEmitted {
			t.Fatalf("%s: reported %v", c.option, link.outcomes)
		}
		p := link.opened[0]
		if !strings.HasPrefix(p.ID, "cjp_") || p.Kind != harness.PermissionPrompt || p.Title != "Bash: touch a.txt" || !p.Answerable() ||
			len(p.Options) != 2 || p.Options[0].ID != "allow" || p.Options[1].ID != "deny" {
			t.Fatalf("prompt = %+v", p)
		}
	}
	e := newHookEnv(t)
	link := &fakeLink{choice: &harness.PromptChoice{Option: "allow"}, role: "claude:first"}
	if _, err := e.run(link, nil, "Bash", bash); err != nil || len(link.used) < 2 || slices.ContainsFunc(link.used, func(o string) bool { return o != "claude:first" }) {
		t.Fatalf("used %v: %v", link.used, err)
	}
	// A suggestion's option is not offered, so it is not taken either.
	e = newHookEnv(t)
	if out, _ := e.run(&fakeLink{choice: &harness.PromptChoice{Option: "always-0"}}, nil, "Bash", bash); out != "" {
		t.Fatalf("a suggestion was printed: %q", out)
	}
}

func TestPromptHookIdenticalCallsAreTwoPrompts(t *testing.T) {
	e := newHookEnv(t)
	a, b := &fakeLink{choice: &harness.PromptChoice{Option: "allow"}}, &fakeLink{choice: &harness.PromptChoice{Option: "deny"}}
	outA, _ := e.run(a, nil, "Bash", bash)
	outB, _ := e.run(b, nil, "Bash", bash)
	if decoded(t, outA)["behavior"] != "allow" || decoded(t, outB)["behavior"] != "deny" || a.opened[0].ID == b.opened[0].ID ||
		!a.opened[0].Answerable() || !b.opened[0].Answerable() {
		t.Fatalf("prompts %+v %+v", a.opened, b.opened)
	}
}

func TestPromptHookAnswersAQuestion(t *testing.T) {
	e := newHookEnv(t)
	input := map[string]any{"questions": []any{
		map[string]any{"question": "Which color?", "header": "Color", "options": []any{map[string]any{"label": "Red"}, map[string]any{"label": "Blue"}}},
		map[string]any{"question": "Which tools?", "header": "Tools", "multiSelect": true,
			"options": []any{map[string]any{"label": "Hammer"}, map[string]any{"label": "Drill"}}},
	}}
	link := &fakeLink{choice: &harness.PromptChoice{Answers: []harness.PromptAnswer{{Text: "Green"}, {Labels: []string{"Hammer", "Drill"}}}}}
	out, err := e.run(link, nil, "AskUserQuestion", input)
	d := decoded(t, out)
	in, _ := d["updatedInput"].(map[string]any)
	answers, _ := in["answers"].(map[string]any)
	if err != nil || d["behavior"] != "allow" || answers["Which color?"] != "Green" || answers["Which tools?"] != "Hammer, Drill" || in["questions"] == nil {
		t.Fatalf("decision = %v %v", d, err)
	}
	p := link.opened[0]
	if p.Kind != harness.QuestionPrompt || p.Title != "Which color?" || len(p.Questions) != 2 || !p.Questions[0].Other || !p.Questions[1].Multi ||
		len(p.Options) != 0 || !p.Answerable() {
		t.Fatalf("prompt = %+v", p)
	}
}

func TestPromptHookStopsWhenTheTerminalAnswers(t *testing.T) {
	for _, by := range []string{"record", "record gone", "another session", "a new waiting write"} {
		e := newHookEnv(t)
		link := &fakeLink{}
		link.onWait = func(n int) {
			if n != 3 {
				return
			}
			switch by {
			case "record":
				e.record("busy")
			case "record gone":
				os.Remove(recordPath(e.config, e.pid))
			case "another session":
				e.recordOf("sess-2", "waiting")
			case "a new waiting write":
				e.recordFull("sess-1", "waiting", 2001) // another dialog's write, the busy interval missed
			}
		}
		out, err := e.run(link, nil, "Bash", bash)
		if out != "" || err != nil || len(link.outcomes) != 1 || link.outcomes[0] != harness.HookSettled {
			t.Fatalf("%s: out %q err %v outcomes %v", by, out, err, link.outcomes)
		}
	}
	// A record of another session at the start is no dialog of this one.
	e := newHookEnv(t)
	e.recordOf("sess-2", "waiting")
	link := &fakeLink{choice: &harness.PromptChoice{Option: "allow"}}
	if out, _ := e.run(link, nil, "Bash", bash); out != "" || len(link.opened) != 0 {
		t.Fatalf("another session's record: %q %v", out, link.opened)
	}
}

func TestPromptHookStopAndLossAreReleased(t *testing.T) {
	for _, terminal := range []bool{true, false} {
		e := newHookEnv(t)
		ctx, cancel := context.WithCancel(context.Background())
		link := &fakeLink{}
		link.onWait = func(n int) {
			if n == 3 {
				if terminal {
					go func() { time.Sleep(20 * time.Millisecond); e.record("idle") }()
				}
				cancel()
			}
		}
		out, _ := e.runCtx(ctx, link, nil, "Bash", bash)
		want := harness.HookReleased
		if terminal {
			want = harness.HookSettled
		}
		if out != "" || len(link.outcomes) != 1 || link.outcomes[0] != want {
			t.Fatalf("stop, terminal %v: out %q outcomes %v", terminal, out, link.outcomes)
		}
	}
	e := newHookEnv(t)
	link := &fakeLink{waitErr: errors.New("daemon gone")}
	if out, _ := e.run(link, nil, "Bash", bash); out != "" || len(link.outcomes) != 1 || link.outcomes[0] != harness.HookReleased {
		t.Fatalf("lost connection: %q %v", out, link.outcomes)
	}
}

func TestPromptHookFailsSafe(t *testing.T) {
	e := newHookEnv(t)
	link := &fakeLink{choice: &harness.PromptChoice{Option: "allow"}}
	if out, _ := e.run(link, map[string]string{"CUEJACK_ROLE": "executor"}, "Bash", bash); out != "" || len(link.opened) != 0 {
		t.Fatalf("executor: %q %v", out, link.opened)
	}
	if out, _ := e.run(link, map[string]string{"CLAUDE_PID": ""}, "Bash", bash); out != "" || len(link.opened) != 0 {
		t.Fatalf("no pid: %q", out)
	}
	e.record("busy")
	if out, _ := e.run(link, nil, "Bash", bash); out != "" || len(link.opened) != 0 {
		t.Fatalf("no dialog: %q", out)
	}
	e.record("waiting")
	var out bytes.Buffer
	if err := (Plugin{}).RunPromptHook(context.Background(), harness.HookIO{In: strings.NewReader("{"), Out: &out, Getenv: func(string) string { return "" }}, link); err == nil || out.Len() != 0 {
		t.Fatalf("bad input: %v %q", err, out.String())
	}
	for _, l := range []*fakeLink{
		{openErr: errors.New("socket gone"), choice: &harness.PromptChoice{Option: "allow"}},
		{waitErr: errors.New("daemon gone")},
		{choice: &harness.PromptChoice{Option: "always-7"}},
	} {
		if out, _ := e.run(l, nil, "Bash", bash); out != "" {
			t.Fatalf("link %+v: %q", l, out)
		}
	}
}

func TestPromptHookPlanIsTerminalOnly(t *testing.T) {
	e := newHookEnv(t)
	plan := map[string]any{"plan": "1. Do it"}
	link := &fakeLink{choice: &harness.PromptChoice{Option: "allow"}}
	link.onWait = func(n int) {
		if n == 2 {
			e.record("busy")
		}
	}
	if out, _ := e.run(link, nil, "ExitPlanMode", plan); out != "" || link.opened[0].Answerable() || link.opened[0].Note != harness.InTerminal {
		t.Fatalf("plan: %q %+v", out, link.opened)
	}
}

// A defect seen in an e2e probe: the terminal approved, and the owner's choice
// comes 157 ms later, before the hook's next periodic check.
func TestPromptHookRechecksBeforeOutput(t *testing.T) {
	e := newHookEnv(t)
	old := settleEvery
	settleEvery = time.Hour // only the recheck before the output can see it
	defer func() { settleEvery = old }()
	link := &fakeLink{}
	link.onWait = func(n int) {
		if n == 2 {
			e.record("busy") // the terminal's Enter
			time.Sleep(157 * time.Millisecond)
			link.mu.Lock()
			link.choice = &harness.PromptChoice{Option: "deny"}
			link.mu.Unlock()
		}
	}
	out, err := e.run(link, nil, "Bash", bash)
	if out != "" || err != nil || len(link.outcomes) != 1 || link.outcomes[0] != harness.HookSettled {
		t.Fatalf("out %q err %v outcomes %v", out, err, link.outcomes)
	}
}
