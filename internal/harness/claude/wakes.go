package claude

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// The session's own background work, from claude-agent-acp 0.86.0 and
// SDK 0.3.287. The
// adapter forwards raw SDK messages only when session/new or session/load
// asks for them, as the extension notification `_claude/sdkMessage`, also
// between turns. Tool calls come as session updates whose
// `_meta.claudeCode` names the tool and carries its response.

// rawFilter is the SDK messages the reader needs. task_updated is asked
// for so the adapter's stream keeps the CLI's real order; the reader does
// not use it (the background set is the level).
var rawFilter = []map[string]string{
	{"type": "system", "subtype": "background_tasks_changed"},
	{"type": "system", "subtype": "task_started"},
	{"type": "system", "subtype": "task_notification"},
	{"type": "system", "subtype": "task_updated"},
	{"type": "system", "subtype": "session_state_changed"},
}

// SessionMeta asks for the raw SDK messages and carries the launch's
// leave-out list (leaveout.go), Remote Control off, auto mode's refusal of
// a call it cannot check and the bridge (bridge.go) as Claude Code
// options, at session/new, session/resume and session/load alike.
func (Plugin) SessionMeta(l harness.Launch, be *harness.BridgeEnv) json.RawMessage {
	settings := leaveOutSettings(l.LeaveOut)
	// The flag tier wins over the owner's user setting and Anthropic's rollout
	// default; only a managed policy setting wins over it.
	settings["remoteControlAtStartup"] = false
	// The adapter's default asks the client about such a call, on the
	// assumption that a person answers; the host can answer by policy.
	o := map[string]any{"settings": settings, "askWhenAutoModeCannotCheck": false}
	if s := bridgeServers(be); s != nil {
		o["mcpServers"] = s
	}
	b, _ := json.Marshal(map[string]any{"claudeCode": map[string]any{"emitRawSDKMessages": rawFilter, "options": o}})
	return b
}

func (Plugin) WakeReader() harness.WakeReader { return newWakeReader() }

// AnnouncesSelfStarts is true: Claude starts a turn by itself only for its
// background work, a Monitor or a ScheduleWakeup, each a wake first.
func (Plugin) AnnouncesSelfStarts() bool { return true }

// ComesBackAfterBackground is yes: a background Bash, Monitor or Agent that
// ends after the turn starts a cycle, each a wake of this reader first.
func (Plugin) ComesBackAfterBackground() (bool, string) {
	return true, "the wakes probe of 2026-10-14 (testdata/wakes-probe.json): a task_notification, then a self-started turn"
}

// Declared ends, as the deployed runtime clamps them (sdk-tools.d.ts):
// Bash run_in_background `timeout` and Monitor `timeout_ms`.
const (
	bashTimeoutDefault    = 30 * time.Minute
	bashTimeoutMax        = 2 * time.Hour
	monitorTimeoutDefault = 5 * time.Minute
	monitorTimeoutMax     = 30 * time.Minute
)

// maxJoins bounds the tool calls and task joins the reader keeps; the
// oldest go first. A task whose join is gone keeps the kind of its type.
const maxJoins = 256

// tool is what the reader keeps of a tool call that can start background
// work: its name and declared timeout.
type tool struct {
	name string
	// timeout is the declared end; zero when none (a persistent Monitor,
	// an Agent).
	timeout time.Duration
	// responded: the tool's response came, whose deadline wins over the
	// input's.
	responded bool
}

// bgTask is one background task the CLI listed, or whose notification came.
type bgTask struct {
	typ, label string
	since      time.Time
	inSet      bool // listed by the last background set
	notified   bool // its task_notification came
	idleAfter  bool // an idle came after that notification
}

type wakeReader struct {
	tools     map[string]*tool  // by tool call id
	toolOrder []string          // insertion order, for the bound
	joins     map[string]string // task id -> tool call id
	joinOrder []string
	tasks     map[string]*bgTask
	wakeup    *harness.Wake     // the pending ScheduleWakeup, if any
	reasons   map[string]string // ScheduleWakeup call id -> reason, until its response
	cycle     string
	cycleAt   time.Time
	last      harness.Wakes
}

func newWakeReader() *wakeReader {
	return &wakeReader{tools: map[string]*tool{}, joins: map[string]string{}, tasks: map[string]*bgTask{}, reasons: map[string]string{}}
}

func (r *wakeReader) Wakes() harness.Wakes { return r.last }

func (r *wakeReader) Notify(method string, params json.RawMessage, now time.Time) bool {
	// Every stored time is UTC, so a record always encodes, whatever the
	// local zone.
	now = now.UTC()
	switch method {
	case "_claude/sdkMessage":
		var p struct {
			Message sdkMessage `json:"message"`
		}
		if json.Unmarshal(params, &p) != nil || p.Message.Type != "system" {
			return false
		}
		r.sdk(p.Message, now)
	case "session/update":
		var p struct {
			Update toolUpdate `json:"update"`
		}
		if json.Unmarshal(params, &p) != nil {
			return false
		}
		u := p.Update
		if (u.SessionUpdate != "tool_call" && u.SessionUpdate != "tool_call_update") || u.ToolCallID == "" {
			return false
		}
		r.toolCall(u, now)
	default:
		return false
	}
	w := r.derive()
	if reflect.DeepEqual(w, r.last) {
		return false
	}
	r.last = w
	return true
}

type sdkMessage struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	State     string `json:"state"`
	TaskID    string `json:"task_id"`
	ToolUseID string `json:"tool_use_id"`
	TaskType  string `json:"task_type"`
	// Description is the task's label in task_started.
	Description string `json:"description"`
	// Tasks is nil when the field is absent or null: no level.
	Tasks *[]struct {
		TaskID      string `json:"task_id"`
		TaskType    string `json:"task_type"`
		Description string `json:"description"`
	} `json:"tasks"`
}

type toolUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	ToolCallID    string          `json:"toolCallId"`
	RawInput      json.RawMessage `json:"rawInput"`
	Meta          struct {
		ClaudeCode struct {
			ToolName     string          `json:"toolName"`
			ToolResponse json.RawMessage `json:"toolResponse"`
		} `json:"claudeCode"`
	} `json:"_meta"`
}

func (r *wakeReader) sdk(m sdkMessage, now time.Time) {
	switch m.Subtype {
	case "background_tasks_changed":
		// The set is the level: it replaces the membership, whatever
		// came before it. Only a whole valid set does: an absent or null
		// list, or an entry without an id, is no evidence, and the
		// membership stays.
		if m.Tasks == nil {
			return
		}
		for _, e := range *m.Tasks {
			if e.TaskID == "" {
				return
			}
		}
		listed := map[string]bool{}
		for _, e := range *m.Tasks {
			listed[e.TaskID] = true
			t := r.task(e.TaskID, now)
			t.inSet = true
			t.typ = e.TaskType
			if e.Description != "" {
				t.label = e.Description
			}
		}
		for id, t := range r.tasks {
			if !listed[id] {
				t.inSet = false
			}
		}
	case "task_started":
		if m.TaskID != "" && m.ToolUseID != "" {
			r.join(m.TaskID, m.ToolUseID)
		}
		if t := r.tasks[m.TaskID]; t != nil && t.label == "" {
			t.label = m.Description
		}
	case "task_notification":
		if m.TaskID == "" {
			return
		}
		if m.ToolUseID != "" {
			r.join(m.TaskID, m.ToolUseID)
		}
		t := r.task(m.TaskID, now)
		t.notified, t.idleAfter = true, false
	case "session_state_changed":
		switch m.State {
		case harness.CycleRunning:
			// A wakeup due by now has fired: this is its cycle.
			if r.wakeup != nil && !r.wakeup.Due.After(now) {
				r.wakeup = nil
			}
		case harness.CycleIdle:
			for _, t := range r.tasks {
				if t.notified {
					t.idleAfter = true
				}
			}
		default:
			return // requires_action is part of a running cycle
		}
		if m.State != r.cycle {
			r.cycle, r.cycleAt = m.State, now
		}
	}
	r.prune()
}

// task returns the task with this id, first seen now when new.
func (r *wakeReader) task(id string, now time.Time) *bgTask {
	t := r.tasks[id]
	if t == nil {
		t = &bgTask{since: now}
		r.tasks[id] = t
	}
	return t
}

// prune drops the tasks that are no wake any more: out of the set, and
// their notification and the idle after it came.
func (r *wakeReader) prune() {
	for id, t := range r.tasks {
		if !t.inSet && t.notified && t.idleAfter {
			delete(r.tasks, id)
		}
	}
}

func (r *wakeReader) join(taskID, toolID string) {
	if _, ok := r.joins[taskID]; !ok {
		r.joinOrder = append(r.joinOrder, taskID)
		if len(r.joinOrder) > maxJoins {
			delete(r.joins, r.joinOrder[0])
			r.joinOrder = r.joinOrder[1:]
		}
	}
	r.joins[taskID] = toolID
}

func (r *wakeReader) toolCall(u toolUpdate, now time.Time) {
	name := u.Meta.ClaudeCode.ToolName
	if name == "ScheduleWakeup" {
		r.scheduleWakeup(u, now)
		return
	}
	t := r.tools[u.ToolCallID]
	if t == nil {
		if name != "Bash" && name != "Monitor" && name != "Agent" && name != "Task" {
			return
		}
		t = &tool{name: name}
		r.tools[u.ToolCallID] = t
		r.toolOrder = append(r.toolOrder, u.ToolCallID)
		if len(r.toolOrder) > maxJoins {
			delete(r.tools, r.toolOrder[0])
			r.toolOrder = r.toolOrder[1:]
		}
	}
	var in struct {
		Timeout   *float64 `json:"timeout"`
		TimeoutMS *float64 `json:"timeout_ms"`
	}
	_ = json.Unmarshal(u.RawInput, &in)
	var out struct {
		TimeoutMS  *float64 `json:"timeoutMs"`
		Persistent bool     `json:"persistent"`
	}
	_ = json.Unmarshal(u.Meta.ClaudeCode.ToolResponse, &out)
	switch {
	case t.responded:
	case t.name == "Bash" && len(u.RawInput) > 0:
		t.timeout = clamp(in.Timeout, bashTimeoutDefault, bashTimeoutMax)
	case t.name == "Monitor" && (out.Persistent || out.TimeoutMS != nil):
		// The response states the deadline the runtime applied (0 when
		// persistent).
		t.timeout, t.responded = 0, true
		if !out.Persistent && *out.TimeoutMS > 0 {
			t.timeout = clamp(out.TimeoutMS, 0, monitorTimeoutMax)
		}
	case t.name == "Monitor" && len(u.RawInput) > 0:
		t.timeout = clamp(in.TimeoutMS, monitorTimeoutDefault, monitorTimeoutMax)
	}
}

// clamp is a declared timeout in milliseconds with the runtime's default
// and maximum. It compares in milliseconds before converting, so no
// declaration overflows a Duration.
func clamp(ms *float64, def, max time.Duration) time.Duration {
	if ms == nil || *ms <= 0 {
		return def
	}
	if *ms >= float64(max.Milliseconds()) {
		return max
	}
	return time.Duration(*ms * float64(time.Millisecond))
}

// The window a ScheduleWakeup's scheduledFor must fall in, from when its
// response is observed: the runtime clamps the delay to 60-3600 s and
// rounds the time up to its own minute steps (the probe's 60 s fired
// after 109 s), and the CLI's clock may run a little behind the host's.
const (
	wakeupSkew  = 5 * time.Second
	wakeupLimit = 3600*time.Second + 2*time.Minute
)

// scheduleWakeup reads a ScheduleWakeup call's response: the time the
// runtime scheduled (scheduledFor, Unix milliseconds, rounded to its own
// minute steps), or a stop. The session has one pending wakeup; a new one
// replaces it.
func (r *wakeReader) scheduleWakeup(u toolUpdate, now time.Time) {
	var in struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal(u.RawInput, &in) == nil && in.Reason != "" && (len(r.reasons) < maxJoins || r.reasons[u.ToolCallID] != "") {
		r.reasons[u.ToolCallID] = in.Reason
	}
	if len(u.Meta.ClaudeCode.ToolResponse) == 0 {
		return
	}
	// ScheduledFor is nil when absent or null (a failed or incomplete
	// response): no evidence, and the pending wakeup stays. Only a stop
	// or an explicit 0 clears it.
	var out struct {
		ScheduledFor *float64 `json:"scheduledFor"`
		Stopped      bool     `json:"stopped"`
	}
	if json.Unmarshal(u.Meta.ClaudeCode.ToolResponse, &out) != nil {
		return
	}
	defer delete(r.reasons, u.ToolCallID)
	switch sf := out.ScheduledFor; {
	case out.Stopped || sf != nil && *sf == 0:
		r.wakeup = nil
	case sf != nil && *sf >= float64(now.Add(-wakeupSkew).UnixMilli()) && *sf <= float64(now.Add(wakeupLimit).UnixMilli()):
		// Inside the runtime's window; outside it, no evidence.
		r.wakeup = &harness.Wake{Kind: harness.WakeWakeup, Label: r.reasons[u.ToolCallID], Since: now, Due: time.UnixMilli(int64(*sf)).UTC()}
	}
}

func (r *wakeReader) derive() harness.Wakes {
	w := harness.Wakes{Cycle: r.cycle, CycleAt: r.cycleAt}
	for id, t := range r.tasks {
		k := harness.Wake{Kind: kindOf(t.typ), Label: t.label, Since: t.since, Ended: !t.inSet}
		if id, ok := r.joins[id]; ok {
			if tl := r.tools[id]; tl != nil {
				k.Kind = toolKind(tl.name, k.Kind)
				if t.inSet && tl.timeout > 0 {
					k.Due = t.since.Add(tl.timeout)
				}
			}
		}
		w.Wakes = append(w.Wakes, k)
	}
	if r.wakeup != nil {
		w.Wakes = append(w.Wakes, *r.wakeup)
	}
	slices.SortFunc(w.Wakes, func(a, b harness.Wake) int {
		if c := a.Since.Compare(b.Since); c != 0 {
			return c
		}
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := strings.Compare(a.Label, b.Label); c != 0 {
			return c
		}
		if c := a.Due.Compare(b.Due); c != 0 {
			return c
		}
		return cmpBool(a.Ended, b.Ended)
	})
	return w
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// kindOf is a task's kind from its SDK task type. A Monitor's type is
// local_bash (probe, 2026-10-14), so the joined tool call decides first.
func kindOf(typ string) string {
	switch typ {
	case "local_bash":
		return harness.WakeShell
	case "local_agent", "remote_agent":
		return harness.WakeAgent
	case "local_workflow":
		return harness.WakeWorkflow
	}
	return harness.WakeTask
}

func toolKind(name, fallback string) string {
	switch name {
	case "Bash":
		return harness.WakeShell
	case "Monitor":
		return harness.WakeMonitor
	case "Agent", "Task":
		return harness.WakeAgent
	}
	return fallback
}
