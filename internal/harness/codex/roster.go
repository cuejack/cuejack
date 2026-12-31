package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Bounds of the roster's reads (phase-c probes, section 3): thread/loaded/list
// gives ids only, so each thread costs a thread/read. One roster request
// (an harness.Pass) makes at most maxCalls app-server calls per
// CODEX_HOME, enumeration, status, names and activity together, and reads
// each thread once.
const (
	maxCalls    = 40
	maxPages    = 10
	maxSteps    = 10
	maxStepText = 160
	maxText     = 4096
	maxItems    = 40
	// stepItems bounds the newest items read for a current step.
	stepItems = 5
)

// threadInfo is what the roster reads of a thread with thread/read, without
// its turns.
type threadInfo struct {
	ID        string `json:"id"`
	Cwd       string `json:"cwd"`
	Name      string `json:"name"`
	Preview   string `json:"preview"`
	Ephemeral bool   `json:"ephemeral"`
	// SessionID is the root thread's id; a subagent's differs from its own.
	SessionID string `json:"sessionId"`
	// Originator is the client that made the thread.
	Originator string `json:"originator"`
	Status     struct {
		Type        string   `json:"type"`
		ActiveFlags []string `json:"activeFlags"`
	} `json:"status"`
	// lastActive is when the thread's last turn started or ended
	// (thread/turns/list), read for an idle thread only.
	lastActive time.Time
	// reply is that turn's last answer (Codex's summary of the turn).
	reply harness.Reply
	err   error
	// dormant: the app-server has not loaded the thread; it also covers a
	// rejected read proving no loaded or stored thread.
	dormant bool
	// unreachable: no shared app-server answered for the home.
	unreachable bool
}

// reader is one roster request's reads of one CODEX_HOME: one app-server
// connection, opened when first needed, at most maxCalls calls, and each
// thread's read kept for the rest of the request.
type reader struct {
	mu     sync.Mutex
	home   string
	s      *session
	calls  int
	failed error
	reads  map[string]threadInfo
	// listed: this request listed every loaded thread and no read failed.
	listed bool
}

// hosts reports whether the app-server that answers is the process that
// hosts a load.
func (r *reader) hosts(p harness.LoadProcess) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.s != nil && r.s.c.peer != 0 && r.s.c.peer == p.Host
}

// readerFor is the request's reader of home.
func readerFor(pass *harness.Pass, home string) *reader {
	return pass.Get("codex\x00"+home, func() any { return &reader{home: home, reads: map[string]threadInfo{}} }).(*reader)
}

// Close ends the request's connection (harness.Pass.Close).
func (r *reader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.s != nil {
		r.s.Close()
		r.s = nil
	}
	return nil
}

// errBudget marks what one request did not read.
var errBudget = fmt.Errorf("Not read in this request (%d-call limit).", maxCalls)

// call makes one app-server call within the budget. The caller holds mu.
func (r *reader) call(ctx context.Context, method string, params, out any) error {
	if r.calls >= maxCalls {
		return errBudget
	}
	if r.s == nil && r.failed == nil {
		r.s, r.failed = open(ctx, r.home, "")
	}
	if r.failed != nil {
		return r.failed
	}
	r.calls++
	return r.s.c.Call(ctx, method, params, out)
}

func (r *reader) read(ctx context.Context, thread string) threadInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.reads[thread]; ok {
		return t
	}
	var v struct {
		Thread threadInfo `json:"thread"`
	}
	err := r.call(ctx, "thread/read", map[string]any{"threadId": thread, "includeTurns": false}, &v)
	switch {
	case errors.Is(err, errBudget):
		return threadInfo{err: err} // not kept: nothing was read
	case err != nil && err == r.failed:
		// Not kept: the read never reached a thread. No shared app-server is
		// no evidence; the thread's own load is.
		return threadInfo{err: errNoLink, unreachable: true}
	case missingThread(err, thread):
		v.Thread = threadInfo{err: errors.New("Codex has no record of this thread."), dormant: true}
	case err != nil:
		v.Thread = threadInfo{err: errors.New("Codex did not return this thread.")}
	case v.Thread.ID != thread:
		v.Thread = threadInfo{err: errors.New("Codex returned another thread.")}
	case v.Thread.Status.Type == "notLoaded":
		v.Thread.dormant = true
	case v.Thread.Status.Type == "idle":
		// History supplies display activity only, never the idle decision.
		if turn, ok := r.turnLocked(ctx, thread); ok {
			v.Thread.lastActive, v.Thread.reply = turn.when(), turn.reply()
		}
	}
	r.reads[thread] = v.Thread
	return v.Thread
}

// missingThread matches thread/read's no-loaded-or-stored-record rejection
// (Codex rust-v0.162.1, thread_processor.rs:2908-2910). Other methods' not-found
// messages and errors with an unknown outcome do not prove this fact.
func missingThread(err error, thread string) bool {
	var failure *callError
	return errors.Is(err, harness.ErrRejected) && errors.As(err, &failure) &&
		failure.method == "thread/read" && failure.message == "thread not loaded: "+thread
}

// turnInfo is one turn of thread/turns/list. Its times are Unix seconds.
type turnInfo struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	StartedAt   int64  `json:"startedAt"`
	CompletedAt int64  `json:"completedAt"`
	// Items are the turn's first user message and last agent message: Codex's
	// default view of a listed turn ("summary").
	Items []json.RawMessage `json:"items"`
}

// reply is the ended turn's last agent message; zero without one.
func (t turnInfo) reply() harness.Reply {
	var out harness.Reply
	for _, raw := range t.Items {
		if kind, text := item(raw); t.CompletedAt > 0 && kind == "agentMessage" {
			out = harness.Reply{ID: t.ID, At: t.when(), Text: text}
		}
	}
	return out
}

// when is the turn's end, or its start while it runs.
func (t turnInfo) when() time.Time {
	switch {
	case t.CompletedAt > 0:
		return time.Unix(t.CompletedAt, 0)
	case t.StartedAt > 0:
		return time.Unix(t.StartedAt, 0)
	}
	return time.Time{}
}

// turnLocked reads the thread's last turn with thread/turns/list
// (descending). The caller holds mu.
func (r *reader) turnLocked(ctx context.Context, thread string) (turnInfo, bool) {
	var turns struct {
		Data []turnInfo `json:"data"`
	}
	if r.call(ctx, "thread/turns/list", map[string]any{"threadId": thread, "limit": 1, "sortDirection": "desc"}, &turns) != nil || len(turns.Data) == 0 {
		return turnInfo{}, false
	}
	return turns.Data[0], true
}

// Observe gives each thread's status. A thread whose load is live (its MCP
// child's report) has the state its own hooks gave; one whose load went
// silent ended when its child's process is gone on proof, else it is
// unverifiable. The shared app-server of the address's CODEX_HOME is an extra
// source: a thread it has loaded gets its exact status (thread/read: active
// is working, or waiting-on-user with active flags; a loaded idle is idle,
// reachable for notice push, not watched). Without a load, a thread the
// app-server cannot read (notLoaded, no app-server, an unknown home, past the
// read budget) is unverifiable; only end evidence ends a thread. With
// activity, the last turn comes from thread/turns/list and thread/items/list,
// bounded.
func (Plugin) Observe(ctx context.Context, pass *harness.Pass, targets []harness.Target, activity bool) map[string]harness.Observation {
	if pass == nil {
		pass = harness.NewPass()
		defer pass.Close()
	}
	out := map[string]harness.Observation{}
	for _, t := range targets {
		rep, reported := loadReport(t)
		var r *reader
		if a, err := address(t.Address); err == nil {
			r = readerFor(pass, a.CodexHome)
		}
		var info threadInfo
		if r != nil {
			info = r.read(ctx, t.Native)
		}
		loaded := r != nil && info.err == nil && info.Status.Type != "notLoaded"
		// One child serves several threads of the shared app-server, so it can
		// outlive its thread.
		if reported && !loaded && (info.dormant && r.hosts(rep.Process) ||
			t.Silent && harness.CheckProcess(ctx, rep.Process.Pid, rep.Process.Start) == harness.ProcessGone) {
			out[t.Native] = harness.Observation{Status: task.StatusUnverifiable, Ended: true, Why: "The Codex session closed this thread, or its process ended."}
			continue
		}
		switch {
		case loaded || (!reported && r != nil):
			o := observation(info)
			if activity && loaded {
				o.Activity = r.lastTurn(ctx, t.Native)
			}
			out[t.Native] = o
		case !reported:
			out[t.Native] = unverifiable("Cuejack does not know this thread's CODEX_HOME.")
		case t.Silent:
			out[t.Native] = unverifiable("Cuejack lost its link to this thread's Codex process.")
		default:
			o := rep.observation()
			if activity {
				o.Activity = rep.activity()
			}
			out[t.Native] = o
		}
		o := out[t.Native]
		if !o.Ended && r != nil {
			o.InputTimings = []string{"queue"}
			if loaded {
				o.InputTimings = []string{"queue", "steer", "interrupt"}
			}
			out[t.Native] = o
		}
	}
	return out
}

// errNameNotRead: the name's first read has not ended; nothing is recorded.
var errNameNotRead = errors.New("Codex has not given this thread's name yet.")

// errNoLink: no load, and no shared app-server answered.
var errNoLink = errors.New("Cuejack has no link to this thread.")

// loadReport is the report of the thread's load, when the target has one
// for this thread.
func loadReport(t harness.Target) (report, bool) {
	var r report
	if len(t.Report) == 0 || json.Unmarshal(t.Report, &r) != nil || r.Thread != t.Native {
		return report{}, false
	}
	return r, true
}

// observation is the status a live load's report gives.
func (r report) observation() harness.Observation {
	since, _ := time.Parse(time.RFC3339Nano, r.Since)
	switch r.State {
	case stateIdle:
		o := harness.Observation{Status: task.StatusIdle, LastActive: since}
		if r.Event == harness.HookStop {
			// The Stop hook's input has no reply text.
			o.Reply = harness.Reply{ID: r.Turn, At: since}
		}
		return o
	case stateWorking:
		o := harness.Observation{Status: task.StatusWorking, LastActive: since, Step: r.step()}
		if !since.IsZero() {
			// A failed turn calls no hook: the claim is as old as this.
			o.Why = "Working since " + since.UTC().Format("Jan 2 15:04 UTC") + "."
		}
		return o
	case stateWaiting:
		return harness.Observation{Status: task.StatusWaitingOnUser, LastActive: since, Why: "It may wait for an approval."}
	}
	if r.BoundBy == "tool" {
		return unverifiable("No Cuejack hook has run in this thread yet. If this stays, give your user this command: cuejack integrate codex; it installs the hooks and says if Codex trusts them.")
	}
	return unverifiable("Codex runs this thread in its own process. Its state shows when its next turn starts or ends.")
}

// hookStep is the label of a step from a PostToolUse hook.
const hookStep = "tool"

// step is the running turn's latest tool call from its PostToolUse hook, as
// activity's step line shows it; zero without one.
func (r report) step() harness.Step {
	if r.Tool == "" || r.State != stateWorking {
		return harness.Step{}
	}
	return harness.Step{Line: stepLine(hookStep, r.Tool), Label: hookStep + " "}
}

// activity is the last turn as the thread's own hooks gave it: its id,
// whether it runs, how it ended (completed after Stop, interrupted after an
// interrupt) and since when, and while it runs its latest tool call; no
// prompt or reply, which only the shared app-server gives. Nil before a
// turn's hook.
func (r report) activity() *harness.Activity {
	if r.Turn == "" {
		return nil
	}
	a := &harness.Activity{TurnID: r.Turn}
	switch {
	case r.State == stateWorking || r.State == stateWaiting:
		a.Running = true
		if s := r.step(); s.Line != "" {
			a.Steps = []string{s.Line}
		}
	case r.Event == harness.HookStop:
		a.Ended = "completed"
	case r.Event == harness.HookInterrupt:
		a.Ended = "interrupted"
	default:
		return nil
	}
	if at, err := time.Parse(time.RFC3339Nano, r.Since); err == nil {
		a.At = at.UTC().Format(time.RFC3339)
	}
	return a
}

// Steps reads each working thread's current step, two calls each, with what
// is left of the request's budget (harness.Stepper). The daemon asks only
// after every status read of the request; a thread past the budget has none.
func (Plugin) Steps(ctx context.Context, pass *harness.Pass, targets []harness.Target) map[string]harness.Step {
	if pass == nil {
		pass = harness.NewPass()
		defer pass.Close()
	}
	out := map[string]harness.Step{}
	for _, t := range targets {
		a, err := address(t.Address)
		if err != nil {
			continue
		}
		if step, ok := readerFor(pass, a.CodexHome).step(ctx, t.Native); ok {
			out[t.Native] = step
		}
	}
	return out
}

func unverifiable(why string) harness.Observation {
	return harness.Observation{Status: task.StatusUnverifiable, Why: why}
}

func observation(t threadInfo) harness.Observation {
	if t.err != nil {
		o := unverifiable(t.err.Error())
		o.Dormant = t.dormant
		return o
	}
	o := harness.Observation{LastActive: t.lastActive, Reply: t.reply}
	if filepath.IsAbs(t.Cwd) {
		o.Cwd = filepath.Clean(t.Cwd)
	}
	switch status := t.Status; {
	case status.Type == "notLoaded":
		o = unverifiable("Codex has not loaded this thread.")
		o.Dormant = true
		return o
	case status.Type == "active" && len(status.ActiveFlags) > 0:
		o.Status, o.Why = task.StatusWaitingOnUser, strings.Join(status.ActiveFlags, ", ")
	case status.Type == "active":
		o.Status = task.StatusWorking
	case status.Type == "idle":
		o.Status = task.StatusIdle
	default:
		return unverifiable(fmt.Sprintf("Unknown Codex status %q.", status.Type))
	}
	return o
}

// lastTurn reads the thread's last turn and its latest items with the
// paginated thread/turns/list and thread/items/list, never with the full
// hydration of thread/read with turns.
func (r *reader) lastTurn(ctx context.Context, thread string) *harness.Activity {
	r.mu.Lock()
	defer r.mu.Unlock()
	turn, ok := r.turnLocked(ctx, thread)
	if !ok {
		return nil
	}
	a := &harness.Activity{TurnID: turn.ID, Running: turn.Status == "inProgress"}
	if !a.Running {
		a.Ended = turn.Status
	}
	if at := turn.when(); !at.IsZero() {
		a.At = at.UTC().Format(time.RFC3339)
	}
	// Each entry wraps its item with the turn id and item times.
	var items struct {
		Data []struct {
			Item json.RawMessage `json:"item"`
		} `json:"data"`
	}
	if r.call(ctx, "thread/items/list", map[string]any{"threadId": thread, "turnId": turn.ID, "limit": maxItems, "sortDirection": "desc"}, &items) != nil {
		return a
	}
	// The items come newest first; read them oldest first.
	for i := len(items.Data) - 1; i >= 0; i-- {
		kind, text := item(items.Data[i].Item)
		switch kind {
		case "userMessage":
			a.Prompt = bound(text, maxText)
		case "agentMessage":
			a.Text = bound(text, maxText)
		case "":
		default:
			a.Steps = append(a.Steps, stepLine(kind, text))
		}
	}
	if len(a.Steps) > maxSteps {
		a.Steps = a.Steps[len(a.Steps)-maxSteps:]
	}
	return a
}

// stepLine is an item's activity step: its type, then its text, bounded.
func stepLine(kind, text string) string {
	return bound(strings.TrimSpace(kind+" "+text), maxStepText)
}

// step is the latest tool item of the thread's running turn as its
// activity step shows it, the step its text after the type; false when no
// turn runs or none is read.
func (r *reader) step(ctx context.Context, thread string) (harness.Step, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	turn, ok := r.turnLocked(ctx, thread)
	if !ok || turn.Status != "inProgress" {
		return harness.Step{}, false
	}
	var items struct {
		Data []struct {
			Item json.RawMessage `json:"item"`
		} `json:"data"`
	}
	if r.call(ctx, "thread/items/list", map[string]any{"threadId": thread, "turnId": turn.ID, "limit": stepItems, "sortDirection": "desc"}, &items) != nil {
		return harness.Step{}, false
	}
	for _, it := range items.Data {
		switch kind, text := item(it.Item); kind {
		case "", "userMessage", "agentMessage":
		default:
			return harness.Step{Line: stepLine(kind, text), Label: kind + " "}, true
		}
	}
	return harness.Step{}, false
}

// item reads a thread item's type and its main text: a user message's text
// input, an agent message, a command, a tool or a search.
func item(raw json.RawMessage) (kind, text string) {
	var it struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Command any    `json:"command"`
		Server  string `json:"server"`
		Tool    string `json:"tool"`
		Query   string `json:"query"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &it) != nil {
		return "", ""
	}
	switch it.Type {
	case "userMessage":
		var parts []string
		for _, c := range it.Content {
			if c.Type == "text" {
				parts = append(parts, c.Text)
			}
		}
		return it.Type, strings.Join(parts, "\n")
	case "agentMessage":
		return it.Type, it.Text
	case "commandExecution":
		switch c := it.Command.(type) {
		case string:
			return it.Type, c
		case []any:
			var words []string
			for _, w := range c {
				words = append(words, fmt.Sprint(w))
			}
			return it.Type, strings.Join(words, " ")
		}
	case "mcpToolCall":
		return it.Type, it.Server + "." + it.Tool
	case "webSearch":
		return it.Type, it.Query
	case "reasoning":
		return "", ""
	}
	return it.Type, ""
}

func bound(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// resume is where the next enumeration of each CODEX_HOME starts reading
// the loaded threads: a round-robin cursor, in memory only, so requests
// that each keep the budget cover every thread in turn.
var resume = struct {
	sync.Mutex
	at map[string]int
}{at: map[string]int{}}

// Enumerate lists the conversation threads loaded on the shared app-server of
// the address's CODEX_HOME. thread/loaded/list gives ids only; each id is
// read (within the request's budget) to leave out the ephemeral helper thread
// that every TUI loads. Reading starts where the previous request of that
// home stopped, so threads past the budget are read first by the next
// request, and the error says so. Threads hosted embedded in their own codex
// process are not listed: nothing can see them. Each returned id has a
// matching successful read at this home, proving its delivery address; the
// service resolves cross-home ambiguity before registering the address.
// Without a shared app-server, daemon decides whether the home is a gap, and
// a gap is a *Gap with its typed reasons.
func (p Plugin) Enumerate(ctx context.Context, pass *harness.Pass, raw json.RawMessage, daemon harness.Daemon) ([]string, error) {
	if pass == nil {
		pass = harness.NewPass()
		defer pass.Close()
	}
	a, err := address(raw)
	if err != nil {
		return nil, err
	}
	r := readerFor(pass, a.CodexHome)
	var ids []string
	cursor, complete := "", false
	for page := 0; page < maxPages; page++ {
		var list struct {
			Data       []string `json:"data"`
			NextCursor string   `json:"nextCursor"`
		}
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		r.mu.Lock()
		err := r.call(ctx, "thread/loaded/list", params, &list)
		r.mu.Unlock()
		if err == nil && list.Data == nil {
			err = errors.New("the app-server gave no list")
		}
		if err != nil && len(ids) == 0 {
			return nil, unlisted(a.CodexHome, daemon, err)
		}
		if err != nil {
			break
		}
		ids = append(ids, list.Data...)
		if list.NextCursor == "" {
			complete = true
			break
		}
		cursor = list.NextCursor
	}
	var out []string
	skipped, start, next := 0, startAt(a.CodexHome, len(ids)), -1
	for i := range ids {
		at := (start + i) % len(ids)
		switch t := r.read(ctx, ids[at]); {
		case errors.Is(t.err, errBudget):
			if next < 0 {
				next = at
			}
			skipped++
		case t.dormant: // unloaded since the list; read again for the rows as they are then
			delete(r.reads, ids[at])
		case t.err != nil:
			skipped++
			complete = false
		case !t.Ephemeral && (t.SessionID == "" || t.SessionID == t.ID):
			out = append(out, ids[at])
		}
	}
	r.listed = complete
	resume.Lock()
	if len(resume.at) >= 256 {
		resume.at = map[string]int{}
	}
	resume.at[a.CodexHome] = max(next, 0)
	resume.Unlock()
	if skipped > 0 {
		return out, fmt.Errorf("Cuejack did not read %d of the %d threads loaded on its shared Codex app-server. The next listing reads them first", skipped, len(ids))
	}
	return out, nil
}

// Place is the CODEX_HOME of an address, the path a person reads; the address
// as written when it is not a Codex address.
func (Plugin) Place(raw json.RawMessage) string {
	if a, err := address(raw); err == nil {
		return a.CodexHome
	}
	return string(raw)
}

// startAt is where an enumeration of n loaded threads of home starts.
func startAt(home string, n int) int {
	resume.Lock()
	defer resume.Unlock()
	if n == 0 {
		return 0
	}
	return resume.at[home] % n
}

// SessionName is the thread's name from thread/read, else its preview (the
// first prompt); it reuses the listing's cached read. The Codex TUI fills
// the name with a title of its own, and a user's rename sets the same
// field, so a name is reported as auto: the API cannot tell the two apart.
// The name Cuejack gave a hosted terminal's thread (harness.OpenedNamePrefix)
// is not the agent's: the preview stands in for it.
func (p Plugin) SessionName(ctx context.Context, pass *harness.Pass, t harness.Target) (harness.Name, error) {
	if pass == nil {
		pass = harness.NewPass()
		defer pass.Close()
	}
	a, err := address(t.Address)
	if err != nil {
		return harness.Name{}, err
	}
	info := readerFor(pass, a.CodexHome).read(ctx, t.Native)
	_, reported := loadReport(t)
	switch {
	case info.unreachable && reported && !t.Silent && p.names != nil:
		// No shared app-server: a live load's thread is named from Cuejack's
		// private one, rarely and in the background.
		if info, ok := p.names.get(a.CodexHome, t.Native, t.Current); ok {
			return nameOf(info), nil
		}
		return harness.Name{}, errNameNotRead
	case info.err != nil:
		return harness.Name{}, info.err
	}
	return nameOf(info), nil
}

// Originators Codex records for the clients that make threads.
const (
	originatorTUI     = "codex-tui"
	originatorDesktop = "Codex Desktop"
)

// errNoOriginator: the stored thread names no client that made it (a
// thread from before Codex recorded it); nothing is recorded.
var errNoOriginator = errors.New("Codex recorded no originator for this thread.")

var _ harness.MadeInReader = Plugin{}

// MadeIn reads where the thread was made: its stored originator. "Codex
// Desktop" is the desktop surface; "codex-tui" and any other value are the
// CLI, with the raw value kept so a wrong mapping shows. It reuses the
// request's thread/read on the shared app-server; without one, for a live
// load's thread, Cuejack's private app-server reads the stored thread in the
// background with its name, at most once per nameEvery (no load, so it works
// while another app-server holds the thread).
func (p Plugin) MadeIn(ctx context.Context, pass *harness.Pass, t harness.Target) (harness.MadeIn, error) {
	if pass == nil {
		pass = harness.NewPass()
		defer pass.Close()
	}
	a, err := address(t.Address)
	if err != nil {
		return harness.MadeIn{}, err
	}
	info := readerFor(pass, a.CodexHome).read(ctx, t.Native)
	_, reported := loadReport(t)
	switch {
	case info.unreachable && reported && !t.Silent && p.names != nil:
		// The name's read gives it, under the same guard.
		got, ok := p.names.get(a.CodexHome, t.Native, t.Current)
		if !ok {
			return harness.MadeIn{}, errNameNotRead
		}
		info = got
	case info.err != nil:
		return harness.MadeIn{}, info.err
	}
	return madeIn(info.Originator)
}

// madeIn maps a thread's originator to its surface.
func madeIn(originator string) (harness.MadeIn, error) {
	switch originator {
	case "":
		return harness.MadeIn{}, errNoOriginator
	case originatorDesktop:
		return harness.MadeIn{Surface: "desktop", Raw: originator}, nil
	}
	return harness.MadeIn{Surface: "cli", Raw: originator}, nil
}
