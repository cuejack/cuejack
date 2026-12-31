package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

func TestObserveLoadedIdleThread(t *testing.T) {
	for _, name := range []string{"no-turns", "recent-turn", "history-error", "history-budget"} {
		t.Run(name, func(t *testing.T) {
			s := newAppServer(t, "thr-1")
			s.set(func(s *appServer) {
				s.cwd = "/repo"
				if name == "recent-turn" {
					s.turn = map[string]any{"id": "turn-1", "status": "completed", "completedAt": time.Now().Unix()}
				}
				s.turnsError = name == "history-error"
			})
			pass := harness.NewPass()
			defer pass.Close()
			if name == "history-budget" {
				readerFor(pass, s.home).calls = maxCalls - 1
			}
			o := (Plugin{}).Observe(context.Background(), pass, []harness.Target{target(s.home, "thr-1")}, false)["thr-1"]
			if o.Status != task.StatusIdle || o.Dormant || o.Why != "" || o.Cwd != "/repo" {
				t.Fatalf("a loaded idle thread is reachable without history evidence: %+v", o)
			}
		})
	}
}

func TestObserveUnverifiableThreads(t *testing.T) {
	for _, tc := range []struct{ name, status, why string }{
		{"not-loaded", "notLoaded", "Codex has not loaded this thread."},
		{"failed-read", "notLoaded", "Codex did not return this thread."},
		{"unknown-status", "unexpected", "Unknown Codex status \"unexpected\"."},
		{"read-budget", "notLoaded", "Not read in this request (40-call limit)."},
		{"wrong-thread", "notLoaded", "Codex returned another thread."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newAppServer(t, "thr-1")
			s.set(func(s *appServer) {
				s.status, s.readError = tc.status, tc.name == "failed-read"
				if tc.name == "wrong-thread" {
					s.thread = "other-thread"
				}
			})
			pass := harness.NewPass()
			defer pass.Close()
			if tc.name == "read-budget" {
				readerFor(pass, s.home).calls = maxCalls
			}
			o := (Plugin{}).Observe(context.Background(), pass, []harness.Target{target(s.home, "thr-1")}, false)["thr-1"]
			if o.Status != task.StatusUnverifiable || o.Why != tc.why || o.Dormant != (tc.name == "not-loaded") {
				t.Fatalf("got %+v; want unverifiable, %q", o, tc.why)
			}
		})
	}
}

func TestObserveMissingThread(t *testing.T) {
	const thread = "019cc000-0000-7000-8000-000000000001"
	const missing = "thread not loaded: " + thread
	for _, tc := range []struct {
		name, message string
		code          int
		disconnect    bool
		dormant       bool
	}{
		{"not-loaded-rejection", missing, -32600, false, true},
		{"method-rejection", missing, -32601, false, true},
		{"params-rejection", missing, -32602, false, true},
		{"other-rejection", "invalid thread id", -32600, false, false},
		{"wrong-id", "thread not loaded: another-thread", -32600, false, false},
		{"id-prefix", missing + "0", -32600, false, false},
		{"extra-text", missing + " (try again)", -32600, false, false},
		{"extra-space", " " + missing, -32600, false, false},
		{"other-method-message", "thread not found: " + thread, -32600, false, false},
		{"store-message", "no rollout found for thread id " + thread, -32600, false, false},
		{"internal-error", missing, -32603, false, false},
		{"server-error", missing, -32000, false, false},
		{"transport-error", missing, -32600, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newAppServer(t, thread)
			s.set(func(s *appServer) {
				s.readFailure = map[string]any{"code": tc.code, "message": tc.message}
				s.readDisconnect = tc.disconnect
			})
			pass := harness.NewPass()
			defer pass.Close()
			targets := []harness.Target{target(s.home, thread)}
			for range 2 {
				o := (Plugin{}).Observe(context.Background(), pass, targets, true)[thread]
				why := "Codex did not return this thread."
				if tc.dormant {
					why = "Codex has no record of this thread."
				}
				if o.Status != task.StatusUnverifiable || o.Dormant != tc.dormant || o.Why != why || o.Activity != nil {
					t.Fatalf("got %+v; want unverifiable, dormant=%v, %q", o, tc.dormant, why)
				}
			}
			s.mu.Lock()
			reads, turns := s.calls["thread/read"], s.calls["thread/turns/list"]
			s.mu.Unlock()
			if reads != 1 || turns != 0 {
				t.Fatalf("failed read was not cached or fetched activity: reads=%d turns=%d", reads, turns)
			}
			// Each new roster request observes the fact again.
			s.set(func(s *appServer) { s.readFailure, s.readDisconnect = nil, false })
			o := (Plugin{}).Observe(context.Background(), nil, targets, false)[thread]
			if o.Status != task.StatusIdle || o.Dormant || o.Why != "" {
				t.Fatalf("a loaded thread must return without the dormant fact: %+v", o)
			}
		})
	}
}

// Observe reads each thread's status and cwd with one thread/read (without
// turns). A loaded idle thread is reachable even without a client window. A
// thread the app-server has not loaded, a missing app-server and an unknown
// home are unverifiable too, never gone. Activity comes from
// thread/turns/list and thread/items/list.
func TestObserveReadsThreads(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) { s.cwd, s.status, s.flags = "/repo/sub", "active", []string{"waitingOnApproval"} })
	ctx := context.Background()
	p := Plugin{}
	read := func(activity bool, targets ...harness.Target) map[string]harness.Observation {
		t.Helper()
		pass := harness.NewPass()
		defer pass.Close()
		return p.Observe(ctx, pass, targets, activity)
	}
	o := read(false, target(s.home, "thr-1"))["thr-1"]
	if o.Status != task.StatusWaitingOnUser || o.Why != "waitingOnApproval" || o.Cwd != "/repo/sub" || o.Activity != nil {
		t.Fatalf("%+v", o)
	}
	completed := time.Now().Add(-30 * time.Second).Unix()
	s.set(func(s *appServer) {
		s.status, s.flags = "idle", nil
		s.turn = map[string]any{"id": "turn-8", "status": "completed", "startedAt": completed - 7, "completedAt": completed}
	})
	o = read(false, target(s.home, "thr-1"))["thr-1"]
	if o.Status != task.StatusIdle || o.Why != "" || !o.LastActive.Equal(time.Unix(completed, 0)) {
		t.Fatalf("a loaded idle thread is reachable; its last turn's end is shown: %+v", o)
	}
	s.set(func(s *appServer) {
		s.status = "active"
		s.turn = map[string]any{"id": "turn-9", "status": "inProgress", "startedAt": 1791348110, "completedAt": nil}
		// thread/items/list answers newest first.
		s.items = []any{
			map[string]any{"type": "agentMessage", "text": "running the checks"},
			map[string]any{"type": "mcpToolCall", "server": "cuejack", "tool": "tasks"},
			map[string]any{"type": "commandExecution", "command": []any{"make", "check"}},
			map[string]any{"type": "reasoning"},
			map[string]any{"type": "userMessage", "content": []any{map[string]any{"type": "text", "text": "fix the build"}}},
		}
	})
	o = read(true, target(s.home, "thr-1"))["thr-1"]
	a := o.Activity
	if o.Status != task.StatusWorking || a == nil || !a.Running || a.TurnID != "turn-9" || a.At != "2026-10-07T04:41:50Z" || !o.LastActive.IsZero() || a.Prompt != "fix the build" || a.Text != "running the checks" ||
		strings.Join(a.Steps, "|") != "commandExecution make check|mcpToolCall cuejack.tasks" {
		t.Fatalf("%+v %+v", o, a)
	}
	s.set(func(s *appServer) { s.status = "notLoaded" })
	if o := read(true, target(s.home, "thr-1"))["thr-1"]; o.Status != task.StatusUnverifiable || !strings.Contains(o.Why, "not loaded") || o.Activity != nil {
		t.Fatalf("%+v", o)
	}
	s.mu.Lock()
	hydrated := s.calls["thread/read"]
	s.mu.Unlock()
	if hydrated == 0 {
		t.Fatal("no thread/read")
	}
	missing := target(t.TempDir(), "thr-2")
	unknown := harness.Target{Originator: "codex:thr-3", Native: "thr-3", Address: json.RawMessage(`{}`)}
	got := read(false, missing, unknown)
	if got["thr-2"].Status != task.StatusUnverifiable || got["thr-2"].Why != "Cuejack has no link to this thread." ||
		got["thr-3"].Status != task.StatusUnverifiable || got["thr-2"].Dormant || got["thr-3"].Dormant {
		t.Fatalf("%+v", got)
	}
	// The name is the thread's (the user's or the TUI's own title, which
	// the API does not tell apart: auto), else its first prompt's preview,
	// else none.
	if name, err := p.SessionName(ctx, nil, target(s.home, "thr-1")); err != nil || name != (harness.Name{}) {
		t.Fatal(name, err)
	}
	s.set(func(s *appServer) { s.preview = "fix the login bug" })
	if name, err := p.SessionName(ctx, nil, target(s.home, "thr-1")); err != nil || name != (harness.Name{Text: "fix the login bug", Source: harness.NamePreview}) {
		t.Fatal(name, err)
	}
	// The name Cuejack gave a hosted terminal's thread is not the agent's.
	s.set(func(s *appServer) { s.name = harness.OpenedNamePrefix + "repo" })
	if name, err := p.SessionName(ctx, nil, target(s.home, "thr-1")); err != nil || name != (harness.Name{Text: "fix the login bug", Source: harness.NamePreview}) {
		t.Fatal(name, err)
	}
	// A rename in the TUI is read again.
	s.set(func(s *appServer) { s.name = "api work" })
	if name, err := p.SessionName(ctx, nil, target(s.home, "thr-1")); err != nil || name != (harness.Name{Text: "api work", Source: harness.NameAuto}) {
		t.Fatal(name, err)
	}
}

// Enumerate lists the conversation threads loaded on the shared app-server
// and leaves out the ephemeral helper thread each TUI loads. A listing's
// reads are bounded and cached: a thread read for the enumeration is not
// read again for its status within the cache's life.
func TestEnumerateListsLoadedThreads(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.status = "active"
		s.loaded = []string{"thr-1", "thr-helper", "thr-sub", "thr-2"}
		s.others = map[string]map[string]any{
			"thr-sub":    {"id": "thr-sub", "sessionId": "thr-1", "status": map[string]any{"type": "active"}},
			"thr-helper": {"id": "thr-helper", "ephemeral": true, "status": map[string]any{"type": "active"}},
			"thr-2":      {"id": "thr-2", "cwd": "/w2", "name": "two", "status": map[string]any{"type": "active"}},
		}
	})
	addr, _ := json.Marshal(Address{CodexHome: s.home})
	ctx := context.Background()
	calls := func() (reads, total int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for method, n := range s.calls {
			if method != "initialize" {
				total += n
			}
		}
		return s.calls["thread/read"], total
	}
	// One request: enumeration, status and names share one set of reads.
	pass := harness.NewPass()
	got, err := Plugin{}.Enumerate(ctx, pass, addr, harness.Daemon{})
	if err != nil || strings.Join(got, ",") != "thr-1,thr-2" {
		t.Fatal(got, err)
	}
	targets := []harness.Target{target(s.home, "thr-1"), target(s.home, "thr-2")}
	seen := Plugin{}.Observe(ctx, pass, targets, false)
	name, _ := Plugin{}.SessionName(ctx, pass, targets[1])
	pass.Close()
	if reads, _ := calls(); reads != 4 || seen["thr-1"].Status != task.StatusWorking || seen["thr-2"].Cwd != "/w2" || name.Text != "two" {
		t.Fatal(reads, seen, name)
	}
	// Past the budget, threads wait for a later request, and the error says
	// so; names and statuses in the same request add no calls beyond it.
	s.set(func(s *appServer) { s.calls = nil })
	many := []string{}
	others := map[string]map[string]any{}
	for i := 0; i < maxCalls+20; i++ {
		id := "thr-x" + strings.Repeat("y", i)
		many = append(many, id)
		others[id] = map[string]any{"id": id, "status": map[string]any{"type": "idle"}}
	}
	s.set(func(s *appServer) { s.loaded, s.others = many, others })
	pass = harness.NewPass()
	got, err = Plugin{}.Enumerate(ctx, pass, addr, harness.Daemon{})
	if len(got) == 0 || len(got) >= len(many) || err == nil || !strings.Contains(err.Error(), "did not read") {
		t.Fatal(len(got), err)
	}
	var all []harness.Target
	for _, id := range many {
		all = append(all, target(s.home, id))
		Plugin{}.SessionName(ctx, pass, target(s.home, id))
	}
	seen = Plugin{}.Observe(ctx, pass, all, false)
	pass.Close()
	if _, total := calls(); total > maxCalls {
		t.Fatalf("%d app-server calls in one request, above %d", total, maxCalls)
	}
	if o := seen[many[len(many)-1]]; o.Status != task.StatusUnverifiable || o.Why != errBudget.Error() {
		t.Fatal(o)
	}
	if _, err := (Plugin{}).Enumerate(ctx, nil, json.RawMessage(`{"codexHome":"`+t.TempDir()+`"}`), harness.Daemon{}); err == nil {
		t.Fatal("enumerated without an app-server")
	}
}

// Each request keeps its budget, and the next request of the same
// CODEX_HOME starts reading where the previous one stopped: repeated
// listings of 65 active threads cover all of them within ceil(65/budget)
// requests.
func TestEnumerationCoversEveryThreadInTurn(t *testing.T) {
	s := newAppServer(t, "thr-1")
	ids := []string{}
	others := map[string]map[string]any{}
	for i := 0; i < 65; i++ {
		id := fmt.Sprintf("thr-%02d", i)
		ids = append(ids, id)
		others[id] = map[string]any{"id": id, "status": map[string]any{"type": "active"}}
	}
	s.set(func(s *appServer) { s.loaded, s.others = ids, others })
	addr, _ := json.Marshal(Address{CodexHome: s.home})
	seen := map[string]bool{}
	requests := (len(ids) + maxCalls - 1) / maxCalls
	for i := 0; i < requests; i++ {
		s.set(func(s *appServer) { s.calls = nil })
		pass := harness.NewPass()
		got, _ := Plugin{}.Enumerate(context.Background(), pass, addr, harness.Daemon{})
		pass.Close()
		s.mu.Lock()
		total := 0
		for method, n := range s.calls {
			if method != "initialize" {
				total += n
			}
		}
		s.mu.Unlock()
		if total > maxCalls {
			t.Fatalf("request %d made %d calls", i, total)
		}
		for _, id := range got {
			seen[id] = true
		}
	}
	if len(seen) != len(ids) {
		t.Fatalf("%d requests covered %d of %d threads", requests, len(seen), len(ids))
	}
}

func TestStepsOfWorkingThreads(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.status = "active"
		s.turn = map[string]any{"id": "turn-9", "status": "inProgress", "startedAt": 1791348110, "completedAt": nil}
		s.items = []any{
			map[string]any{"type": "agentMessage", "text": "running the checks"},
			map[string]any{"type": "reasoning"},
			map[string]any{"type": "commandExecution", "command": []any{"make", "check"}},
			map[string]any{"type": "mcpToolCall", "server": "cuejack", "tool": "tasks"},
		}
	})
	ctx := context.Background()
	items := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.calls["thread/items/list"]
	}
	targets := []harness.Target{target(s.home, "thr-1")}
	if o := (Plugin{}).Observe(ctx, nil, targets, false)["thr-1"]; o.Status != task.StatusWorking || o.Step.Line != "" || items() != 0 {
		t.Fatalf("Observe reads no step: %+v, %d item reads", o, items())
	}
	if got := (Plugin{}).Steps(ctx, nil, targets)["thr-1"]; got.Line != "commandExecution make check" || got.Label != "commandExecution " {
		t.Fatalf("%q", got)
	}
	s.set(func(s *appServer) {
		s.turn = map[string]any{"id": "turn-9", "status": "completed", "startedAt": 1791348110, "completedAt": 1791348120}
	})
	before := items()
	if got := (Plugin{}).Steps(ctx, nil, targets); len(got) != 0 || items() != before {
		t.Fatalf("an ended turn has no step: %q, %d item reads", got, items()-before)
	}
}

func TestEnumerateWithoutASharedAppServer(t *testing.T) {
	ctx := context.Background()
	home, err := os.MkdirTemp("/tmp", "cj-loads-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	mine := entry(home)
	mine.Preapprove = true
	daemon := harness.Daemon{StateDir: mine.StateDir, Binary: mine.Command}
	p := Plugin{}
	enumerate := func(d harness.Daemon) error {
		addr, _ := json.Marshal(Address{CodexHome: home})
		got, err := p.Enumerate(ctx, nil, addr, d)
		if len(got) != 0 {
			t.Fatal(got)
		}
		return err
	}
	gap := func(name string, d harness.Daemon, want ...Reason) *Gap {
		t.Helper()
		var g *Gap
		if err := enumerate(d); !errors.As(err, &g) || !slices.Equal(g.Reasons, want) || g.Home != home {
			t.Fatalf("%s: %v", name, err)
		}
		return g
	}
	text := func(name string, g *Gap, want string) {
		t.Helper()
		if g.Error() != want {
			t.Fatalf("%s:\n%s\nwant\n%s", name, g.Error(), want)
		}
	}
	install := func(text string) {
		t.Helper()
		if err := os.WriteFile(ConfigPath(home), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const noServer = ", and no shared Codex app-server runs there, so Codex runs each session in its own process (the owner can start a shared one: codex app-server daemon start)."
	const after = ". Then each Codex session that starts there after that is listed from its first hook or Cuejack tool call."
	text("no integration", gap("no integration", daemon, NoAppServer, NoEntry),
		"Its config.toml has no Cuejack entry"+noServer+" Give your user this command: cuejack integrate codex"+after)
	if _, err := Install(mine); err != nil {
		t.Fatal(err)
	}
	if err := enumerate(daemon); err != nil {
		t.Fatalf("current entry: %v", err)
	}
	// Pre-approval is the owner's choice, and the token hook's fit to the
	// installed Codex is integrate status's to report: any pre-approval,
	// and the block with or without the token hook group, is current for
	// the roster; an owner's tail does not matter either.
	install(Entry{Command: mine.Command, StateDir: mine.StateDir, CodexHome: home}.Block() + "\n[hooks.state]\nx = 1\n")
	if err := enumerate(daemon); err != nil {
		t.Fatalf("no pre-approval and a tail: %v", err)
	}
	hooked := mine
	hooked.TokenHook = true
	install(hooked.Block())
	if err := enumerate(daemon); err != nil {
		t.Fatalf("token hook group: %v", err)
	}
	// A changed token hook group is not one integrate writes.
	install(strings.Replace(hooked.Block(), "__usage-hook", "__other-hook", 1))
	text("changed token hook", gap("changed token hook", daemon, NoAppServer, EntryNotCurrent),
		"The Cuejack entry in its config.toml is not current for this daemon (other hooks)"+noServer+" To update it, give your user this command: cuejack integrate codex"+after)
	install(mine.Block())
	text("unknown daemon", gap("unknown daemon", harness.Daemon{}, NoAppServer, DaemonUnknown),
		"This daemon does not know its binary or state directory, so it cannot check the Cuejack entry"+noServer)
	// Another daemon's entry: its threads bind their loads there.
	text("another state directory", gap("another state directory", harness.Daemon{StateDir: "/Users/me/.cuejack-b", Binary: mine.Command}, NoAppServer, EntryNotCurrent),
		"The Cuejack entry in its config.toml is not current for this daemon (another state directory)"+noServer+" To update it, give your user this command: cuejack integrate codex"+after)
	gap("another binary", harness.Daemon{StateDir: mine.StateDir, Binary: "/usr/local/bin/cuejack"}, NoAppServer, EntryNotCurrent)
	// An entry the CLI wrote through a link is current for the daemon run
	// from the link's target.
	link, target := linkedBinary(t)
	install(Entry{Command: link, StateDir: mine.StateDir, CodexHome: home, Preapprove: true}.Block())
	if err := enumerate(harness.Daemon{StateDir: mine.StateDir, Binary: target}); err != nil {
		t.Fatalf("a linked binary: %v", err)
	}
	// Hook groups whose handlers were emptied or changed, and a block from
	// before the session hooks.
	block := mine.Block()
	handler := regexp.MustCompile(`(?m)^hooks = \[.*\]$`)
	if len(handler.FindAllString(block, -1)) != len(HookEvents) {
		t.Fatal(block)
	}
	install(handler.ReplaceAllString(block, "hooks = []"))
	gap("emptied handlers", daemon, NoAppServer, EntryNotCurrent)
	install(strings.Replace(block, `tool = "`+HookTool+`"`, `tool = "other"`, 1))
	gap("altered handler", daemon, NoAppServer, EntryNotCurrent)
	install(block[:strings.Index(block, "[[hooks."+harness.HookSessionStart+"]]")] + endMarker + "\n")
	gap("old block", daemon, NoAppServer, EntryNotCurrent)
	install("[mcp_servers.cuejack]\ncommand = \"/x\"\n")
	text("foreign", gap("foreign", daemon, NoAppServer, ForeignEntry),
		"Its config.toml has a cuejack MCP server that the Cuejack integration did not write"+noServer+" The owner removes that server; then give your user this command: cuejack integrate codex.")
	install("[x\n")
	if g := gap("unreadable", daemon, NoAppServer, ConfigUnreadable); !strings.HasPrefix(g.Error(), "Cuejack cannot read its config.toml (") || strings.Contains(g.Error(), "integrate") {
		t.Fatal(g)
	}
	// A socket that refuses: the shared app-server's data is missing, also
	// with a current entry.
	install(block)
	if err := os.MkdirAll(filepath.Dir(SocketPath(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := testenv.RefusedSocket(SocketPath(home)); err != nil {
		t.Fatal(err)
	}
	if g := gap("refused", daemon, AppServerUnreachable); !strings.HasPrefix(g.Error(), "The shared Codex app-server did not answer, so Cuejack cannot list the sessions on it. Socket: "+SocketPath(home)+". Error: ") {
		t.Fatal(g)
	}
}

func TestCodexPlaceIsThePath(t *testing.T) {
	if got := (Plugin{}).Place(json.RawMessage(`{"codexHome":"/Users/me/.codex"}`)); got != "/Users/me/.codex" {
		t.Fatal(got)
	}
}

func TestOwnerInputTimingsFollowControlReach(t *testing.T) {
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.others = map[string]map[string]any{"thr-2": {"id": "thr-2", "status": map[string]string{"type": "notLoaded"}}}
	})
	out := (Plugin{}).Observe(context.Background(), nil, []harness.Target{target(s.home, "thr-1"), target(s.home, "thr-2")}, false)
	if strings.Join(out["thr-1"].InputTimings, ",") != "queue,steer,interrupt" || strings.Join(out["thr-2"].InputTimings, ",") != "queue" {
		t.Fatal(out)
	}
}
