package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// fakeLink is a load's daemon side: it records binds and reports.
type fakeLink struct {
	mu    sync.Mutex
	binds []string
	cwds  []string
	// deliveries are the push addresses the binds carried.
	deliveries []string
	reports    []report
	refuse     bool
}

func (l *fakeLink) Process() harness.LoadProcess {
	return harness.LoadProcess{Pid: 42, Start: "s", Host: 41, HostStart: "h", Cwd: "/child"}
}
func (l *fakeLink) OpenedAt() time.Time { return time.Unix(100, 0) }
func (l *fakeLink) Bind(_ context.Context, originator, cwd string, address, delivery json.RawMessage) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.refuse {
		return errors.New("refused")
	}
	l.binds = append(l.binds, originator+" "+string(address))
	l.cwds = append(l.cwds, cwd)
	l.deliveries = append(l.deliveries, string(delivery))
	return nil
}
func (l *fakeLink) Report(b json.RawMessage) {
	var r report
	if err := json.Unmarshal(b, &r); err != nil {
		panic(err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reports = append(l.reports, r)
}

func (l *fakeLink) last() report {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.reports) == 0 {
		return report{}
	}
	return l.reports[len(l.reports)-1]
}

func loadBinder(t *testing.T, link *fakeLink) *Binder {
	t.Helper()
	b, err := Plugin{}.Binder(harness.BindOptions{Home: "/h", Load: link})
	if err != nil {
		t.Fatal(err)
	}
	return b.(*Binder)
}

func meta(thread string, extra ...string) json.RawMessage {
	m := map[string]string{"threadId": thread}
	for i := 0; i+1 < len(extra); i += 2 {
		m[extra[i]] = extra[i+1]
	}
	b, _ := json.Marshal(m)
	return b
}

func TestTheFirstCallOfARootThreadBindsTheLoad(t *testing.T) {
	ctx := context.Background()
	link := &fakeLink{}
	b := loadBinder(t, link)
	b.ObserveHook(ctx, harness.Call{Meta: meta("child")}, harness.HookEvent{Event: harness.HookPromptSubmit, SessionID: "root"})
	if _, _, err := b.Bind(ctx, harness.Call{Meta: meta("child", "sessionId", "root")}); err != nil {
		t.Fatal(err)
	}
	if len(link.binds) != 0 {
		t.Fatal("a subagent bound the load", link.binds)
	}
	link.refuse = true
	b.ObserveHook(ctx, harness.Call{Meta: meta("t1")}, harness.HookEvent{Event: harness.HookStop, TurnID: "u1"})
	if len(link.reports) != 0 {
		t.Fatal("a refused bind reported", link.reports)
	}
	link.refuse = false
	// The race of the probe: SessionStart and UserPromptSubmit were lost;
	// the turn's Stop binds and gives idle.
	b.ObserveHook(ctx, harness.Call{Meta: meta("t1")}, harness.HookEvent{Event: harness.HookStop, TurnID: "u1"})
	if strings.Join(link.binds, ",") != `codex:t1 {"codexHome":"/h"}` || link.cwds[0] != "" {
		t.Fatalf("binds = %v %v", link.binds, link.cwds)
	}
	if r := link.last(); r.Thread != "t1" || r.State != stateIdle || r.Turn != "u1" || r.BoundBy != "hook" ||
		r.Process.Pid != 42 || r.LoadedAt == "" {
		t.Fatalf("%+v", r)
	}
	if _, _, err := b.Bind(ctx, harness.Call{Meta: meta("t2")}); err != nil {
		t.Fatal(err)
	}
	b.ObserveHook(ctx, harness.Call{Meta: meta("t2")}, harness.HookEvent{Event: harness.HookPromptSubmit, TurnID: "x"})
	if len(link.binds) != 1 || link.last().Thread != "t1" {
		t.Fatal("one child bound two threads", link.binds, link.last())
	}

	helper := &fakeLink{}
	h := loadBinder(t, helper)
	h.ObserveHook(ctx, harness.Call{Meta: meta("ttl")}, harness.HookEvent{Event: harness.HookSessionStart, SessionID: "ttl", NullTranscript: true})
	h.ObserveHook(ctx, harness.Call{Meta: meta("ttl")}, harness.HookEvent{Event: harness.HookStop, TurnID: "u"})
	if _, _, err := h.Bind(ctx, harness.Call{Meta: meta("ttl")}); err != nil {
		t.Fatal(err)
	}
	if len(helper.binds) != 0 {
		t.Fatal("a helper session bound its load", helper.binds)
	}

	tool := &fakeLink{}
	b = loadBinder(t, tool)
	if _, _, err := b.Bind(ctx, harness.Call{Meta: meta("t3", "sessionId", "t3")}); err != nil {
		t.Fatal(err)
	}
	if r := tool.last(); len(tool.binds) != 1 || r.BoundBy != "tool" || r.State != "" {
		t.Fatalf("%v %+v", tool.binds, r)
	}
}

func TestHooksGiveTheThreadsState(t *testing.T) {
	ctx := context.Background()
	link := &fakeLink{}
	b := loadBinder(t, link)
	call := harness.Call{Meta: meta("t1")}
	steps := []struct {
		h     harness.HookEvent
		state string
	}{
		{harness.HookEvent{Event: harness.HookSessionStart, SessionID: "t1", Cwd: "/w", Transcript: "/r.jsonl", Source: "resume"}, stateIdle},
		{harness.HookEvent{Event: harness.HookPromptSubmit, TurnID: "u1"}, stateWorking},
		{harness.HookEvent{Event: harness.HookPermission, TurnID: "u1", SessionID: "t1"}, stateWaiting},
		{harness.HookEvent{Event: harness.HookStop, TurnID: "u1", Handed: true}, stateWorking},
		{harness.HookEvent{Event: harness.HookStop, TurnID: "u1"}, stateIdle},
		{harness.HookEvent{Event: harness.HookPromptSubmit, TurnID: "u2"}, stateWorking},
		{harness.HookEvent{Event: harness.HookInterrupt, TurnID: "u2", SessionID: "t1"}, stateIdle},
	}
	for i, s := range steps {
		b.ObserveHook(ctx, call, s.h)
		if r := link.last(); r.State != s.state || r.Event != s.h.Event || r.Since == "" || r.HookSeq != uint64(i+1) {
			t.Fatalf("step %d: %+v", i, r)
		}
	}
	if link.cwds[0] != "/w" || link.last().Source != "resume" {
		t.Fatalf("cwd %v, %+v", link.cwds, link.last())
	}
	// Without a load nothing is observed, and a call binds as before.
	plain, _ := Plugin{}.Binder(harness.BindOptions{Home: "/h"})
	plain.(*Binder).ObserveHook(ctx, call, steps[1].h)
}

func TestObserveFromTheLoadsReport(t *testing.T) {
	ctx := context.Background()
	since := time.Date(2026, 10, 19, 15, 4, 0, 0, time.UTC).Format(time.RFC3339Nano)
	reported := func(home string, r report, silent bool) harness.Target {
		t := target(home, "thr-1")
		r.Thread = "thr-1"
		t.Report, _ = json.Marshal(r)
		t.Silent = silent
		return t
	}
	none := t.TempDir() // no shared app-server
	for _, tc := range []struct {
		r            report
		status, why  string
		lastActiveOK bool
	}{
		{report{State: stateIdle, Since: since}, task.StatusIdle, "", true},
		{report{State: stateWorking, Since: since}, task.StatusWorking, "Working since Oct 19 15:04 UTC.", true},
		{report{State: stateWaiting, Since: since}, task.StatusWaitingOnUser, "It may wait for an approval.", true},
		{report{BoundBy: "hook"}, task.StatusUnverifiable, "Codex runs this thread in its own process. Its state shows when its next turn starts or ends.", false},
		{report{BoundBy: "tool"}, task.StatusUnverifiable, "No Cuejack hook has run in this thread yet. If this stays, give your user this command: cuejack integrate codex; it installs the hooks and says if Codex trusts them.", false},
	} {
		o := Plugin{}.Observe(ctx, nil, []harness.Target{reported(none, tc.r, false)}, false)["thr-1"]
		if o.Status != tc.status || o.Why != tc.why || o.LastActive.IsZero() == tc.lastActiveOK || o.Ended {
			t.Fatalf("%+v: %+v", tc.r, o)
		}
	}
	// A report of another thread is no report.
	other := reported(none, report{State: stateIdle}, false)
	other.Report = json.RawMessage(`{"thread":"thr-9","state":"idle"}`)
	if o := (Plugin{}).Observe(ctx, nil, []harness.Target{other}, false)["thr-1"]; o.Why != "Cuejack has no link to this thread." {
		t.Fatalf("%+v", o)
	}

	// Silent: a child proven gone ends the thread; one that runs, or that
	// cannot be checked, leaves it unverifiable.
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	self := os.Getpid()
	start, err := harness.ProcessStart(ctx, self)
	if err != nil {
		t.Skip("ps cannot read a start time here:", err)
	}
	for _, tc := range []struct {
		pid   int
		start string
		ended bool
	}{{dead.Process.Pid, "Mon Jan 1 00:00:00 2001", true}, {self, start, false}, {self, "", false}} {
		r := report{State: stateIdle, Process: harness.LoadProcess{Pid: tc.pid, Start: tc.start}}
		o := Plugin{}.Observe(ctx, nil, []harness.Target{reported(none, r, true)}, false)["thr-1"]
		if o.Ended != tc.ended || o.Status != task.StatusUnverifiable {
			t.Fatalf("%+v: %+v", tc, o)
		}
		if !tc.ended && o.Why != "Cuejack lost its link to this thread's Codex process." {
			t.Fatalf("%+v", o)
		}
		if tc.ended && o.Why != "The Codex session closed this thread, or its process ended." {
			t.Fatalf("%+v", o)
		}
	}

	// The shared app-server is an extra source: a thread it has loaded
	// gets its status; one it has not, the load's.
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) { s.status = "active" })
	if o := (Plugin{}).Observe(ctx, nil, []harness.Target{reported(s.home, report{State: stateIdle}, false)}, false)["thr-1"]; o.Status != task.StatusWorking {
		t.Fatalf("the shared app-server's loaded thread: %+v", o)
	}
	s.set(func(s *appServer) { s.status = "notLoaded" })
	if o := (Plugin{}).Observe(ctx, nil, []harness.Target{reported(s.home, report{State: stateIdle}, false)}, false)["thr-1"]; o.Status != task.StatusIdle || o.Dormant {
		t.Fatalf("an embedded thread with a live load: %+v", o)
	}
}

// A thread's last reply comes with the reads the status makes anyway: on the
// shared app-server its last turn's summary; in a process of its own only that
// a turn ended.
func TestObserveReply(t *testing.T) {
	ctx := context.Background()
	ended := time.Now().Add(-time.Minute).Truncate(time.Second)
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) {
		s.turn = map[string]any{"id": "turn-1", "status": "completed", "completedAt": ended.Unix(), "itemsView": "summary", "items": []any{
			map[string]any{"type": "userMessage", "content": []any{map[string]any{"type": "text", "text": "fix it"}}},
			map[string]any{"type": "agentMessage", "text": "It is fixed."}}}
	})
	pass := harness.NewPass()
	defer pass.Close()
	if o := (Plugin{}).Observe(ctx, pass, []harness.Target{target(s.home, "thr-1")}, false)["thr-1"]; !o.Reply.At.Equal(ended) || o.Reply.ID != "turn-1" || o.Reply.Text != "It is fixed." {
		t.Fatalf("%+v", o)
	}
	if n := readerFor(pass, s.home).calls; n != 2 {
		t.Fatalf("%d app-server calls, want the 2 of the status", n)
	}
	// An interrupted turn: the page has the same turn, ended, with the message in it.
	s.set(func(s *appServer) {
		s.turn = map[string]any{"id": "turn-2", "status": "interrupted", "completedAt": ended.Unix(), "items": []any{agentItem("a", "Checking.")}}
		s.stored = []map[string]any{storedItem("turn-2", agentItem("a", "Checking.")), storedItem("turn-2", map[string]any{"type": "commandExecution", "id": "c", "status": "failed", "command": "check"})}
	})
	o := (Plugin{}).Observe(ctx, nil, []harness.Target{target(s.home, "thr-1")}, false)["thr-1"]
	page, err := (Plugin{}).Tail(ctx, target(s.home, "thr-1"), harness.ConversationQuery{Limit: 60})
	if err != nil || page.Turn == nil || page.Turn.ID != o.Reply.ID || o.Reply.ID != "turn-2" || page.Turn.Running || len(page.Items) != 2 || page.Items[0].Text != o.Reply.Text {
		t.Fatalf("%v %+v %+v", err, o, page)
	}
	for _, tc := range []struct {
		event string
		want  harness.Reply
	}{{harness.HookStop, harness.Reply{ID: "turn-1", At: ended.UTC()}}, {harness.HookInterrupt, harness.Reply{}}, {harness.HookSessionStart, harness.Reply{}}} {
		load := target(t.TempDir(), "thr-1")
		load.Report, _ = json.Marshal(report{Thread: "thr-1", State: stateIdle, Turn: "turn-1", Event: tc.event, Since: ended.UTC().Format(time.RFC3339Nano)})
		if o := (Plugin{}).Observe(ctx, nil, []harness.Target{load}, false)["thr-1"]; o.Reply != tc.want {
			t.Fatalf("%s: %+v", tc.event, o)
		}
	}
}

func TestLastTurnFromTheLoadsReport(t *testing.T) {
	ctx := context.Background()
	since := time.Date(2026, 10, 19, 15, 4, 5, 123, time.UTC).Format(time.RFC3339Nano)
	at := "2026-10-19T15:04:05Z"
	none := t.TempDir()
	for _, tc := range []struct {
		r    report
		want *harness.Activity
	}{
		{report{State: stateWorking, Turn: "u1", Event: harness.HookPromptSubmit, Since: since}, &harness.Activity{TurnID: "u1", Running: true, At: at}},
		{report{State: stateWaiting, Turn: "u1", Event: harness.HookPermission, Since: since}, &harness.Activity{TurnID: "u1", Running: true, At: at}},
		{report{State: stateWorking, Turn: "u1", Event: harness.HookStop, Since: since}, &harness.Activity{TurnID: "u1", Running: true, At: at}},
		{report{State: stateIdle, Turn: "u1", Event: harness.HookStop, Since: since}, &harness.Activity{TurnID: "u1", Ended: "completed", At: at}},
		{report{State: stateIdle, Turn: "u2", Event: harness.HookInterrupt, Since: since}, &harness.Activity{TurnID: "u2", Ended: "interrupted", At: at}},
		{report{State: stateIdle, Event: harness.HookSessionStart, Since: since}, nil},
		{report{BoundBy: "hook"}, nil},
	} {
		tg := target(none, "thr-1")
		tc.r.Thread = "thr-1"
		tg.Report, _ = json.Marshal(tc.r)
		got := Plugin{}.Observe(ctx, nil, []harness.Target{tg}, true)["thr-1"].Activity
		if (got == nil) != (tc.want == nil) || got != nil && !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%+v: activity %+v, want %+v", tc.r, got, tc.want)
		}
		if o := (Plugin{}).Observe(ctx, nil, []harness.Target{tg}, false)["thr-1"]; o.Activity != nil {
			t.Fatalf("%+v: activity without asking: %+v", tc.r, o.Activity)
		}
	}
}

func TestNamesWithoutASharedAppServer(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var reads []string
	release := make(chan struct{})
	p := Plugin{names: newNames(func(_ context.Context, home, thread string) (threadInfo, error) {
		mu.Lock()
		reads = append(reads, thread)
		mu.Unlock()
		<-release
		return threadInfo{ID: thread, Preview: "first prompt"}, nil
	})}
	live := func(thread string) harness.Target {
		tg := target("/h", thread)
		tg.Report = json.RawMessage(`{"thread":"` + thread + `","state":"idle"}`)
		tg.Current = func() bool { return true }
		return tg
	}
	tg := live("thr-1")
	if _, err := p.SessionName(ctx, nil, tg); err == nil {
		t.Fatal("a name before the first read")
	}
	// A burst while the one read runs: no queue, and the cache stays
	// within its cap.
	for i := 0; i < maxNames+50; i++ {
		if _, err := p.SessionName(ctx, nil, live(fmt.Sprintf("burst-%d", i))); err == nil {
			t.Fatal("a name without a read")
		}
	}
	p.names.mu.Lock()
	held := len(p.names.m)
	p.names.mu.Unlock()
	if held > maxNames {
		t.Fatalf("%d names kept, cap %d", held, maxNames)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		name, err := p.SessionName(ctx, nil, tg)
		if err == nil {
			if name != (harness.Name{Text: "first prompt", Source: harness.NamePreview}) {
				t.Fatal(name)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never named")
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	if len(reads) != 1 || reads[0] != "thr-1" {
		t.Fatalf("reads = %v: a busy slot queued them", reads)
	}
	mu.Unlock()
	// A read for an open that ended never spawns.
	ended := live("thr-ended")
	ended.Current = func() bool { return false }
	if _, err := p.SessionName(ctx, nil, ended); err == nil {
		t.Fatal("named an ended open")
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	for _, r := range reads {
		if r == "thr-ended" {
			t.Fatal("a read for an ended open spawned")
		}
	}
	// Fail closed: a target without a guard (no open
	// holds the snapshot's registration: a close after the snapshot, a
	// daemon restart before any relay returns) starts no read.
	unguarded := live("thr-unguarded")
	unguarded.Current = nil
	if _, err := p.SessionName(ctx, nil, unguarded); err == nil {
		t.Fatal("named an unguarded thread")
	}
	time.Sleep(50 * time.Millisecond)
	for _, r := range reads {
		if r == "thr-unguarded" {
			t.Fatal("a read without a guard spawned")
		}
	}
	// A thread without a live load is not read.
	silent := live("thr-2")
	silent.Silent = true
	if _, err := p.SessionName(ctx, nil, silent); err == nil {
		t.Fatal("a silent thread was named")
	}
}

func TestAHookBindRegistersThePushAddress(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var registered []string
	link := &fakeLink{refuse: true}
	b, err := Plugin{}.Binder(harness.BindOptions{Home: "/h", Load: link,
		Register: func(_ context.Context, id string, address json.RawMessage) error {
			mu.Lock()
			defer mu.Unlock()
			registered = append(registered, id)
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	call := harness.Call{Meta: meta("t1")}
	b.(*Binder).ObserveHook(ctx, call, harness.HookEvent{Event: harness.HookSessionStart, SessionID: "t1", Transcript: "/r"})
	if len(link.binds) != 0 {
		t.Fatal("a refused bind bound", link.binds)
	}
	link.refuse = false
	b.(*Binder).ObserveHook(ctx, call, harness.HookEvent{Event: harness.HookPromptSubmit, TurnID: "u"})
	if _, _, err := b.Bind(ctx, harness.Call{Meta: meta("t1")}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(link.deliveries, ",") != `{"codexHome":"/h"}` || link.last().State != stateWorking {
		t.Fatalf("deliveries = %v, %+v", link.deliveries, link.last())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(registered) != 0 {
		t.Fatal("an unfenced registration for a load-bound thread", registered)
	}
}

func TestARefusedToolBindRetriesWithoutLegacyWrites(t *testing.T) {
	for _, hook := range []bool{false, true} {
		t.Run(fmt.Sprintf("retry-by-hook=%v", hook), func(t *testing.T) {
			ctx := context.Background()
			link := &fakeLink{refuse: true}
			b := loadBinder(t, link)
			var joined, registered int
			b.Join = func(context.Context, string, json.RawMessage) error { joined++; return nil }
			b.Register = func(context.Context, string, json.RawMessage) error { registered++; return nil }
			call := harness.Call{Meta: meta("root", "sessionId", "root")}
			if _, _, err := b.Bind(ctx, call); err != nil {
				t.Fatal(err)
			}
			if joined != 0 || registered != 0 || len(link.binds) != 0 {
				t.Fatalf("refused bind: joined=%d registered=%d binds=%v", joined, registered, link.binds)
			}
			link.refuse = false
			if hook {
				b.ObserveHook(ctx, call, harness.HookEvent{Event: harness.HookPromptSubmit})
			} else if _, _, err := b.Bind(ctx, call); err != nil {
				t.Fatal(err)
			}
			if len(link.binds) != 1 || joined != 0 || registered != 0 {
				t.Fatalf("retry: binds=%v joined=%d registered=%d", link.binds, joined, registered)
			}
			for range 2 {
				if _, _, err := b.Bind(ctx, harness.Call{Meta: meta("child", "sessionId", "root")}); err != nil {
					t.Fatal(err)
				}
			}
			if joined != 1 || registered != 1 || len(link.binds) != 1 {
				t.Fatalf("non-root call: joined=%d registered=%d binds=%v", joined, registered, link.binds)
			}
		})
	}
}

func TestMadeInFromTheStoredOriginator(t *testing.T) {
	ctx := context.Background()
	originators := map[string]string{"thr-app": "Codex Desktop", "thr-tui": "codex-tui", "thr-new": "codex-vscode", "thr-old": ""}
	p := Plugin{names: newNames(func(_ context.Context, home, thread string) (threadInfo, error) {
		return threadInfo{ID: thread, Originator: originators[thread]}, nil
	})}
	live := func(thread string) harness.Target {
		tg := target("/h", thread)
		tg.Report = json.RawMessage(`{"thread":"` + thread + `","state":"idle"}`)
		tg.Current = func() bool { return true }
		return tg
	}
	want := map[string]harness.MadeIn{"thr-app": {Surface: "desktop", Raw: "Codex Desktop"},
		"thr-tui": {Surface: "cli", Raw: "codex-tui"}, "thr-new": {Surface: "cli", Raw: "codex-vscode"}}
	for thread := range originators {
		deadline := time.Now().Add(5 * time.Second)
		for {
			m, err := p.MadeIn(ctx, nil, live(thread))
			if err == nil {
				if m != want[thread] {
					t.Fatalf("%s: %+v", thread, m)
				}
				break
			}
			if thread == "thr-old" && errors.Is(err, errNoOriginator) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %v", thread, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	silent := live("thr-silent")
	silent.Silent = true
	if _, err := p.MadeIn(ctx, nil, silent); err == nil {
		t.Fatal("a thread without a live load was read")
	}
	// On a shared app-server the roster's own thread/read gives it.
	s := newAppServer(t, "thr-1")
	s.set(func(s *appServer) { s.originator = "Codex Desktop" })
	if m, err := (Plugin{}).MadeIn(ctx, nil, target(s.home, "thr-1")); err != nil || m != (harness.MadeIn{Surface: "desktop", Raw: "Codex Desktop"}) {
		t.Fatal(m, err)
	}
}

func TestPostToolUseGivesTheStep(t *testing.T) {
	ctx := context.Background()
	link := &fakeLink{}
	b := loadBinder(t, link)
	call := harness.Call{Meta: meta("t1")}
	b.ObserveHook(ctx, call, harness.HookEvent{Event: harness.HookSessionStart, SessionID: "t1", Cwd: "/w", Transcript: "/r.jsonl"})
	b.ObserveHook(ctx, call, harness.HookEvent{Event: harness.HookPromptSubmit, TurnID: "u1"})
	b.ObserveHook(ctx, call, harness.HookEvent{Event: harness.HookPostToolUse, TurnID: "u1", SessionID: "t1", ToolName: "exec_command"})
	r := link.last()
	if r.State != stateWorking || r.Tool != "exec_command" || r.Event != harness.HookPostToolUse || r.Turn != "u1" {
		t.Fatalf("after a tool call: %+v", r)
	}
	b.ObserveHook(ctx, call, harness.HookEvent{Event: harness.HookPostToolUse, TurnID: "u1", SessionID: "sub", ToolName: "other"})
	if got := link.last(); got.Tool != "exec_command" || got.HookSeq != r.HookSeq {
		t.Fatalf("a subagent's hook changed the report: %+v", got)
	}
	tg := target(t.TempDir(), "t1")
	tg.Report, _ = json.Marshal(r)
	o := Plugin{}.Observe(ctx, nil, []harness.Target{tg}, true)["t1"]
	if o.Status != task.StatusWorking || o.Step.Line != "tool exec_command" || o.Step.Label != "tool " ||
		o.Activity == nil || len(o.Activity.Steps) != 1 || o.Activity.Steps[0] != o.Step.Line {
		t.Fatalf("observation: %+v %+v", o, o.Activity)
	}
	b.ObserveHook(ctx, call, harness.HookEvent{Event: harness.HookPromptSubmit, TurnID: "u2"})
	if got := link.last(); got.Tool != "" {
		t.Fatalf("a new turn kept the step: %+v", got)
	}
	b.ObserveHook(ctx, call, harness.HookEvent{Event: harness.HookPostToolUse, TurnID: "u2", ToolName: "apply_patch"})
	b.ObserveHook(ctx, call, harness.HookEvent{Event: harness.HookStop, TurnID: "u2"})
	if got := link.last(); got.Tool != "" || got.State != stateIdle {
		t.Fatalf("idle kept the step: %+v", got)
	}
}
