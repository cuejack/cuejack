package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

var _ harness.Loader = Plugin{}
var _ harness.InputQueuer = Plugin{}

// UnboundLoad is the row of a Codex MCP child whose thread is not known yet:
// Codex names no thread before the first call of a turn, also for a resumed
// thread.
func (Plugin) UnboundLoad() (name, why string) {
	return "Codex session", "Codex has not told Cuejack which conversation this is, so it cannot receive messages yet. " +
		"Say one word in it, and Cuejack shows its name."
}

// LoadAddress is the address of the threads of a CODEX_HOME.
func (Plugin) LoadAddress(home string) json.RawMessage {
	if home == "" {
		return nil
	}
	b, _ := json.Marshal(Address{CodexHome: home})
	return b
}

// ListsLoad: the child's host is the shared app-server that listed its loaded
// threads in this request.
func (Plugin) ListsLoad(pass *harness.Pass, raw json.RawMessage, p harness.LoadProcess) bool {
	a, err := address(raw)
	if err != nil {
		return false
	}
	r := readerFor(pass, a.CodexHome)
	return r.listed && r.hosts(p)
}

// The states a report gives.
const (
	stateIdle    = "idle"
	stateWorking = "working"
	stateWaiting = "waiting"
)

// report is what a Codex child's binder records of its thread under the load's
// waiter: the state the thread's own hooks gave, in arrival order, and the
// child's process for end evidence.
type report struct {
	Thread string `json:"thread"`
	// State is idle, working or waiting; "" before any hook.
	State string `json:"state,omitempty"`
	Turn  string `json:"turn,omitempty"`
	// Since is when the state began.
	Since string `json:"since,omitempty"`
	// Event is the hook that gave the state; Source SessionStart's source.
	Event string `json:"event,omitempty"`
	// Tool is the tool of the turn's latest PostToolUse hook, "" before
	// one in this turn.
	Tool   string `json:"tool,omitempty"`
	Source string `json:"source,omitempty"`
	// HookSeq changes for every hook, including another permission request
	// or Stop handoff in the same state. A report retry keeps it.
	HookSeq uint64 `json:"hookSeq,omitempty"`
	// BoundBy is what bound the load: "hook" or "tool".
	BoundBy  string              `json:"boundBy"`
	Process  harness.LoadProcess `json:"process"`
	LoadedAt string              `json:"loadedAt"`
}

// loadState is a binder's view of its load: the thread it bound and the
// thread's state.
type loadState struct {
	link harness.LoadLink
	home string

	mu sync.Mutex
	// helper: the child's session has no transcript (a helper); it never
	// binds.
	helper bool
	r      report
}

// bind binds the load to thread at a call of a root, persisted thread, once; by
// says what called. It reports whether the load is bound to thread. The caller
// holds mu.
func (l *loadState) bindLocked(ctx context.Context, thread, cwd, by string) bool {
	switch {
	case l.helper:
		return false
	case l.r.Thread == thread:
		return true
	case l.r.Thread != "":
		// One child binds one thread.
		return false
	}
	// The thread's address is also its push delivery address, recorded under
	// the bind's registration. A bind that fails, also in its address write,
	// binds nothing here: the next call binds again, and the daemon repeats
	// only what is missing.
	var address json.RawMessage
	if l.home != "" {
		address, _ = json.Marshal(Address{CodexHome: l.home})
	}
	if err := l.link.Bind(ctx, Name+":"+thread, cwd, address, address); err != nil {
		return false
	}
	l.r = report{Thread: thread, BoundBy: by, Process: l.link.Process(), LoadedAt: l.link.OpenedAt().UTC().Format(time.RFC3339Nano)}
	l.sendLocked()
	return true
}

func (l *loadState) sendLocked() {
	b, err := json.Marshal(l.r)
	if err != nil {
		panic(fmt.Sprintf("codex: a load report does not encode: %v", err))
	}
	l.link.Report(b)
}

type loadBindOutcome uint8

const (
	loadBindNone loadBindOutcome = iota // No load for this call, including non-root calls.
	loadBindBound
	loadBindRefused
)

// toolCall binds the load at a tool call of a root thread: _meta.sessionId,
// when given, names the root, and a subagent's differs from its threadId.
// A refused or failed root bind must not use the legacy registration path.
func (l *loadState) toolCall(ctx context.Context, thread, session string) loadBindOutcome {
	if l == nil || (session != "" && session != thread) {
		return loadBindNone
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.bindLocked(ctx, thread, "", "tool") {
		return loadBindBound
	}
	return loadBindRefused
}

// hook binds the load at a hook of a root, persisted thread and records the
// state its event gives. Codex runs one turn of a thread at a time and calls
// its hooks in order, so each event applies as it comes: SessionStart and a
// Stop that handed nothing or an Interrupt are idle, a turn start and a Stop
// that handed a digest (the turn goes on) are working, and a permission request
// may wait for an approval. A failed turn calls no hook: its working state
// stays, with its start time.
func (l *loadState) hook(ctx context.Context, thread string, h harness.HookEvent) {
	if h.SessionID != "" && h.SessionID != thread {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if h.Event == harness.HookSessionStart && h.NullTranscript && l.r.Thread == "" {
		// A thread without a transcript is a helper: it leaves no record.
		l.helper = true
	}
	if !l.bindLocked(ctx, thread, h.Cwd, "hook") {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	set := func(state string) {
		if state != l.r.State || h.TurnID != l.r.Turn {
			l.r.Since = now
		}
		if state == stateIdle || h.TurnID != l.r.Turn {
			l.r.Tool = ""
		}
		l.r.State, l.r.Turn = state, h.TurnID
	}
	switch h.Event {
	case harness.HookSessionStart:
		set(stateIdle)
		l.r.Source = h.Source
	case harness.HookPromptSubmit:
		set(stateWorking)
	case harness.HookStop:
		if h.Handed {
			set(stateWorking)
		} else {
			set(stateIdle)
		}
	case harness.HookInterrupt:
		set(stateIdle)
	case harness.HookPermission:
		set(stateWaiting)
	case harness.HookPostToolUse:
		// A finished tool call: the turn runs, with this step.
		set(stateWorking)
		l.r.Tool = bound(oneLineTool(h.ToolName), maxStepText)
	default:
		return
	}
	l.r.Event = h.Event
	l.r.HookSeq++
	l.sendLocked()
}

// oneLineTool is a tool name as one line.
func oneLineTool(name string) string {
	return strings.Join(strings.Fields(name), " ")
}

// ObserveHook observes one of the thread's own hooks (harness.HookObserver);
// without a load it does nothing.
func (c *Binder) ObserveHook(ctx context.Context, call harness.Call, h harness.HookEvent) {
	if c.load == nil {
		return
	}
	var m struct {
		ThreadID string `json:"threadId"`
	}
	if json.Unmarshal(call.Meta, &m) != nil || m.ThreadID == "" {
		return
	}
	c.load.hook(ctx, m.ThreadID, h)
}
