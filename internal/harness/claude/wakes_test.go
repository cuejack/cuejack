package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// probeEvent is one frame of testdata/wakes-probe.json: the raw SDK
// messages and tool call updates of the authorized probe
// without session ids, prompts or paths. Case 1 is a background Bash, case
// 2 a background Bash and a Monitor, case 3 a ScheduleWakeup of 60 s that
// fired and then a stop in the woken cycle. dt is seconds from the
// probe's start.
type probeEvent struct {
	Case   int             `json:"case"`
	DT     float64         `json:"dt"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// probeStart is when the probe started (its log's first line).
var probeStart = time.Date(2026, 10, 14, 10, 49, 42, 14e6, time.UTC)

func at(dt float64) time.Time {
	return probeStart.Add(time.Duration(dt * float64(time.Second))).Round(time.Millisecond)
}

func probeEvents(t *testing.T) []probeEvent {
	t.Helper()
	b, err := os.ReadFile("testdata/wakes-probe.json")
	if err != nil {
		t.Fatal(err)
	}
	var out []probeEvent
	if err := json.Unmarshal(b, &out); err != nil || len(out) == 0 {
		t.Fatalf("fixture: %v, %d events", err, len(out))
	}
	return out
}

// snapshots plays events in order and returns the wakes after each. now
// gives each event's time.
func snapshots(events []probeEvent, now func(i int) time.Time) []harness.Wakes {
	r := newWakeReader()
	out := make([]harness.Wakes, len(events))
	for i, e := range events {
		before := r.Wakes()
		changed := r.Notify(e.Method, e.Params, now(i))
		if changed == reflect.DeepEqual(before, r.Wakes()) {
			panic(fmt.Sprintf("event %d: Notify said changed=%v", i, changed))
		}
		out[i] = r.Wakes()
	}
	return out
}

// after is the snapshot after the last event at or before dt.
func after(events []probeEvent, snaps []harness.Wakes, dt float64) harness.Wakes {
	var w harness.Wakes
	for i, e := range events {
		if e.DT <= dt {
			w = snaps[i]
		}
	}
	return w
}

func wake(kind, label string, since float64, due time.Duration, ended bool) harness.Wake {
	w := harness.Wake{Kind: kind, Label: label, Since: at(since), Ended: ended}
	if due > 0 {
		w.Due = w.Since.Add(due)
	}
	return w
}

func TestWakesFromTheProbe(t *testing.T) {
	events := probeEvents(t)
	snaps := snapshots(events, func(i int) time.Time { return at(events[i].DT) })
	const (
		bash1   = "Run sleep 20 then echo done in background"
		bash2   = "Sleep 15 seconds then create flag file"
		monitor = "Watch for flag file in current directory"
		reason  = "Requested shortest wakeup delay of 60 seconds."
	)
	wakeup := harness.Wake{Kind: harness.WakeWakeup, Label: reason, Since: at(148.71), Due: time.UnixMilli(1791975240000).UTC()}
	for _, c := range []struct {
		dt    float64
		cycle string
		wakes []harness.Wake
	}{
		// Case 1: the task is a wake from the set on; its end leaves it
		// owed until its notification and the idle after it.
		{3.76, "running", []harness.Wake{wake("shell", bash1, 3.75, 30*time.Minute, false)}},
		{5.56, "idle", []harness.Wake{wake("shell", bash1, 3.75, 30*time.Minute, false)}},
		{23.76, "idle", []harness.Wake{wake("shell", bash1, 3.75, 0, true)}},
		{23.86, "running", []harness.Wake{wake("shell", bash1, 3.75, 0, true)}},
		{25.05, "idle", nil},
		// Case 2: a Monitor's task type is local_bash; its kind and due
		// come from its tool call (timeoutMs of the response). Its
		// notification comes after running.
		{70.60, "running", []harness.Wake{wake("shell", bash2, 68.84, 30*time.Minute, false), wake("monitor", monitor, 70.59, 2*time.Minute, false)}},
		{72.12, "idle", []harness.Wake{wake("shell", bash2, 68.84, 30*time.Minute, false), wake("monitor", monitor, 70.59, 2*time.Minute, false)}},
		{84.01, "running", []harness.Wake{wake("shell", bash2, 68.84, 0, true), wake("monitor", monitor, 70.59, 2*time.Minute, false)}},
		{84.10, "running", []harness.Wake{wake("shell", bash2, 68.84, 0, true), wake("monitor", monitor, 70.59, 0, true)}},
		{86.85, "idle", nil},
		// Case 3: due is the response's scheduledFor (18:54:00 local),
		// not the call time plus 60 s; the cycle at due fires it, and the
		// stop in that cycle changes nothing more.
		{148.72, "running", []harness.Wake{wakeup}},
		{149.89, "idle", []harness.Wake{wakeup}},
		{258.86, "running", nil},
		{263.81, "idle", nil},
	} {
		got := after(events, snaps, c.dt)
		want := harness.Wakes{Wakes: c.wakes, Cycle: c.cycle}
		got.CycleAt = time.Time{}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("at %.2f s:\n got  %+v\n want %+v", c.dt, got, want)
		}
	}
	if d := time.UnixMilli(1791975240000).Sub(at(148.71)); d < 100*time.Second {
		t.Fatalf("the fixture's wakeup is due %v after its call; the case needs a due other than call time plus 60 s", d)
	}
}

// TestWakesIndependentOfOrder plays each burst of messages about one
// change (a task's start or end and the running that follows) in every
// order; the wakes after the burst and at the end are the same.
func TestWakesIndependentOfOrder(t *testing.T) {
	events := probeEvents(t)
	bursts := [][2]float64{{3.75, 3.76}, {23.76, 23.86}, {68.84, 68.85}, {70.59, 70.60}, {83.99, 84.01}, {84.10, 84.10}, {258.86, 261.72}}
	for _, b := range bursts {
		var idx []int
		for i, e := range events {
			if e.DT >= b[0] && e.DT <= b[1] {
				idx = append(idx, i)
			}
		}
		if len(idx) < 2 || idx[len(idx)-1]-idx[0] != len(idx)-1 {
			t.Fatalf("burst %v: events %v are not a contiguous group", b, idx)
		}
		// One time for the burst, so an order cannot change a since.
		now := func(evs []probeEvent) func(int) time.Time {
			return func(i int) time.Time {
				if evs[i].DT >= b[0] && evs[i].DT <= b[1] {
					return at(b[0])
				}
				return at(evs[i].DT)
			}
		}
		ref := snapshots(events, now(events))
		last := idx[len(idx)-1]
		n := 0
		permute(idx, func(order []int) {
			n++
			evs := append([]probeEvent{}, events[:idx[0]]...)
			for _, i := range order {
				evs = append(evs, events[i])
			}
			evs = append(evs, events[last+1:]...)
			got := snapshots(evs, now(evs))
			if !sameWakes(got[last], ref[last]) || !sameWakes(got[len(got)-1], ref[len(ref)-1]) {
				t.Errorf("burst %v in order %v:\n after %+v\n want  %+v", b, order, got[last], ref[last])
			}
		})
		if n < 2 {
			t.Fatalf("burst %v: %d orders", b, n)
		}
	}
}

// sameWakes compares wakes; a cycle edge's time depends on where in the
// burst the edge came.
func sameWakes(a, b harness.Wakes) bool {
	a.CycleAt, b.CycleAt = time.Time{}, time.Time{}
	return reflect.DeepEqual(a, b)
}

func permute(s []int, f func([]int)) {
	var rec func(k int)
	p := append([]int{}, s...)
	rec = func(k int) {
		if k == len(p) {
			f(p)
			return
		}
		for i := k; i < len(p); i++ {
			p[k], p[i] = p[i], p[k]
			rec(k + 1)
			p[k], p[i] = p[i], p[k]
		}
	}
	rec(0)
}

func sdkFrame(t *testing.T, msg map[string]any) json.RawMessage {
	t.Helper()
	msg["type"] = "system"
	b, err := json.Marshal(map[string]any{"sessionId": "s", "message": msg})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func wakeupFrame(t *testing.T, id string, response map[string]any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(map[string]any{"sessionId": "s", "update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id,
		"_meta": map[string]any{"claudeCode": map[string]any{"toolName": "ScheduleWakeup", "toolResponse": response}}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestWakeupStopClears(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	r := newWakeReader()
	due := now.Add(2 * time.Minute)
	if !r.Notify("session/update", wakeupFrame(t, "w1", map[string]any{"scheduledFor": due.UnixMilli()}), now) {
		t.Fatal("a scheduled wakeup changed nothing")
	}
	if w := r.Wakes().Wakes; len(w) != 1 || w[0].Kind != harness.WakeWakeup || !w[0].Due.Equal(due) {
		t.Fatalf("wakes %+v", w)
	}
	// A new call replaces the pending wakeup: the session has one.
	later := now.Add(5 * time.Minute)
	r.Notify("session/update", wakeupFrame(t, "w2", map[string]any{"scheduledFor": later.UnixMilli()}), now)
	if w := r.Wakes().Wakes; len(w) != 1 || !w[0].Due.Equal(later) {
		t.Fatalf("wakes %+v", w)
	}
	// A running before it is due is another cycle: the wakeup stays.
	r.Notify("_claude/sdkMessage", sdkFrame(t, map[string]any{"subtype": "session_state_changed", "state": "running"}), now.Add(time.Minute))
	if len(r.Wakes().Wakes) != 1 {
		t.Fatalf("a running before due cleared the wakeup: %+v", r.Wakes())
	}
	if !r.Notify("session/update", wakeupFrame(t, "w3", map[string]any{"scheduledFor": 0, "stopped": true, "cancelledWakeups": 1}), now) {
		t.Fatal("stop changed nothing")
	}
	if w := r.Wakes().Wakes; len(w) != 0 {
		t.Fatalf("stop left %+v", w)
	}
}

// TestBackgroundSetIsALevel: each set replaces the membership, also when
// a task's bookends never came.
func TestBackgroundSetIsALevel(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	r := newWakeReader()
	set := func(ids ...string) bool {
		var tasks []any
		for _, id := range ids {
			tasks = append(tasks, map[string]any{"task_id": id, "task_type": "local_agent", "description": "work " + id})
		}
		if tasks == nil {
			tasks = []any{}
		}
		return r.Notify("_claude/sdkMessage", sdkFrame(t, map[string]any{"subtype": "background_tasks_changed", "tasks": tasks}), now)
	}
	state := func() string {
		s := ""
		for _, w := range r.Wakes().Wakes {
			s += fmt.Sprintf("%s:%s:%v ", w.Kind, w.Label, w.Ended)
		}
		return s
	}
	set("a", "b")
	if got := state(); got != "agent:work a:false agent:work b:false " {
		t.Fatalf("after set a b: %q", got)
	}
	if !set("b") || state() != "agent:work a:true agent:work b:false " {
		t.Fatalf("after set b: %q", state())
	}
	if set("b") {
		t.Fatal("the same set again reported a change")
	}
	idle := func() {
		r.Notify("_claude/sdkMessage", sdkFrame(t, map[string]any{"subtype": "session_state_changed", "state": "idle"}), now)
	}
	idle()
	if got := state(); got != "agent:work a:true agent:work b:false " {
		t.Fatalf("an idle without a's notification dropped it: %q", got)
	}
	r.Notify("_claude/sdkMessage", sdkFrame(t, map[string]any{"subtype": "task_notification", "task_id": "a", "status": "completed"}), now)
	idle()
	if got := state(); got != "agent:work b:false " {
		t.Fatalf("after a's notification and idle: %q", got)
	}
}

func TestSessionMetaAsksForRawMessages(t *testing.T) {
	var m struct {
		ClaudeCode struct {
			Emit []struct{ Type, Subtype string } `json:"emitRawSDKMessages"`
		} `json:"claudeCode"`
	}
	if err := json.Unmarshal(Plugin{}.SessionMeta(harness.Launch{}, nil), &m); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range m.ClaudeCode.Emit {
		got = append(got, f.Type+"/"+f.Subtype)
	}
	want := []string{"system/background_tasks_changed", "system/task_started", "system/task_notification", "system/task_updated", "system/session_state_changed"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filter %v", got)
	}
	var _ harness.Waker = Plugin{} // compile check
}

// TestMissingSetKeepsMembership: only a whole valid background set
// replaces the membership; an absent, null or invalid one is no evidence.
func TestMissingSetKeepsMembership(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	r := newWakeReader()
	r.Notify("_claude/sdkMessage", sdkFrame(t, map[string]any{"subtype": "background_tasks_changed",
		"tasks": []any{map[string]any{"task_id": "a", "task_type": "local_bash", "description": "job"}}}), now)
	want := r.Wakes()
	for _, msg := range []map[string]any{
		{"subtype": "background_tasks_changed"},
		{"subtype": "background_tasks_changed", "tasks": nil},
		{"subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_type": "local_bash"}}},
		{"subtype": "background_tasks_changed", "tasks": "none"},
	} {
		if r.Notify("_claude/sdkMessage", sdkFrame(t, msg), now) || !reflect.DeepEqual(r.Wakes(), want) {
			t.Fatalf("%v changed the wakes: %+v", msg, r.Wakes())
		}
	}
	if w := r.Wakes().Wakes; len(w) != 1 || w[0].Ended {
		t.Fatalf("wakes %+v", w)
	}
}

// TestIncompleteWakeupResponseKeepsTheWakeup: only a stop or an explicit
// scheduledFor 0 clears the pending wakeup.
func TestIncompleteWakeupResponseKeepsTheWakeup(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	due := now.Add(2 * time.Minute)
	for _, resp := range []any{nil, map[string]any{}, map[string]any{"error": "failed"}, map[string]any{"stopped": false},
		map[string]any{"scheduledFor": nil}, map[string]any{"scheduledFor": -5}} {
		r := newWakeReader()
		r.Notify("session/update", wakeupFrame(t, "w1", map[string]any{"scheduledFor": due.UnixMilli()}), now)
		var raw any = resp
		if resp == nil {
			raw = json.RawMessage("null")
		}
		r.Notify("session/update", wakeupFrame(t, "w2", map[string]any{"x": 1}), now) // no response key: ignored
		b, _ := json.Marshal(map[string]any{"update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "w2",
			"_meta": map[string]any{"claudeCode": map[string]any{"toolName": "ScheduleWakeup", "toolResponse": raw}}}})
		r.Notify("session/update", b, now)
		if w := r.Wakes().Wakes; len(w) != 1 || !w[0].Due.Equal(due) {
			t.Fatalf("response %v: wakes %+v", resp, w)
		}
	}
	r := newWakeReader()
	r.Notify("session/update", wakeupFrame(t, "w1", map[string]any{"scheduledFor": due.UnixMilli()}), now)
	if !r.Notify("session/update", wakeupFrame(t, "w2", map[string]any{"scheduledFor": 0}), now) || len(r.Wakes().Wakes) != 0 {
		t.Fatalf("an explicit scheduledFor 0 kept %+v", r.Wakes())
	}
}

// TestHugeTimeoutGetsTheMaximum: a declared timeout beyond the runtime's
// maximum gives the maximum, never an overflow without due.
func TestHugeTimeoutGetsTheMaximum(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		tool  string
		input map[string]any
		resp  map[string]any
		max   time.Duration
	}{
		{"Bash", map[string]any{"run_in_background": true, "timeout": 1e13}, map[string]any{"backgroundTaskId": "t"}, bashTimeoutMax},
		{"Monitor", map[string]any{"timeout_ms": 1e19}, nil, monitorTimeoutMax},
		{"Monitor", map[string]any{"timeout_ms": 1000}, map[string]any{"timeoutMs": 1e19}, monitorTimeoutMax},
	} {
		r := newWakeReader()
		for _, u := range []map[string]any{
			{"sessionUpdate": "tool_call_update", "toolCallId": "c", "rawInput": c.input, "_meta": map[string]any{"claudeCode": map[string]any{"toolName": c.tool}}},
			{"sessionUpdate": "tool_call_update", "toolCallId": "c", "_meta": map[string]any{"claudeCode": map[string]any{"toolName": c.tool, "toolResponse": c.resp}}},
		} {
			b, _ := json.Marshal(map[string]any{"update": u})
			r.Notify("session/update", b, now)
		}
		r.Notify("_claude/sdkMessage", sdkFrame(t, map[string]any{"subtype": "background_tasks_changed", "tasks": []any{map[string]any{"task_id": "t", "task_type": "local_bash"}}}), now)
		r.Notify("_claude/sdkMessage", sdkFrame(t, map[string]any{"subtype": "task_started", "task_id": "t", "tool_use_id": "c"}), now)
		if w := r.Wakes().Wakes; len(w) != 1 || !w[0].Due.Equal(now.Add(c.max)) {
			t.Fatalf("%s %v %v: wakes %+v", c.tool, c.input, c.resp, w)
		}
	}
}

// TestWakeupOutsideTheWindowKeepsTheWakeup: a scheduledFor outside the
// runtime's window (now minus a small skew to now plus 3600 s and its
// rounding) is no evidence; the pending wakeup stays and fires at its due.
func TestWakeupOutsideTheWindowKeepsTheWakeup(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	due := now.Add(2 * time.Minute)
	for _, c := range []struct {
		name string
		at   int64
		ok   bool
	}{
		{"next day", now.Add(24 * time.Hour).UnixMilli(), false},
		{"year 9999", 253402300799999, false},
		{"past the window", now.Add(wakeupLimit + time.Second).UnixMilli(), false},
		{"before the skew", now.Add(-wakeupSkew - time.Second).UnixMilli(), false},
		{"at the window's end", now.Add(wakeupLimit).UnixMilli(), true},
		{"within the skew", now.Add(-3 * time.Second).UnixMilli(), true},
	} {
		r := newWakeReader()
		r.Notify("session/update", wakeupFrame(t, "w1", map[string]any{"scheduledFor": due.UnixMilli()}), now)
		r.Notify("session/update", wakeupFrame(t, "w2", map[string]any{"scheduledFor": c.at}), now)
		w := r.Wakes().Wakes
		if len(w) != 1 || w[0].Due.Equal(time.UnixMilli(c.at)) != c.ok || w[0].Due.Equal(due) == c.ok {
			t.Fatalf("%s: wakes %+v", c.name, w)
		}
		if !c.ok {
			r.Notify("_claude/sdkMessage", sdkFrame(t, map[string]any{"subtype": "session_state_changed", "state": "running"}), due)
			if len(r.Wakes().Wakes) != 0 {
				t.Fatalf("%s: the kept wakeup did not fire at its due: %+v", c.name, r.Wakes())
			}
		}
	}
}

// TestWakesEncodeInAnyZone: with a clock in a zone east of UTC, every
// time the reader stores is UTC and the wakes always encode. A time read
// from milliseconds is in time.Local, which is never time.UTC; the test
// does not replace time.Local.
func TestWakesEncodeInAnyZone(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	for _, at := range []int64{253402300799999, now.Add(2 * time.Minute).UnixMilli()} {
		r := newWakeReader()
		r.Notify("session/update", wakeupFrame(t, "w1", map[string]any{"scheduledFor": at}), now)
		r.Notify("_claude/sdkMessage", sdkFrame(t, map[string]any{"subtype": "session_state_changed", "state": "idle"}), now)
		w := r.Wakes()
		if _, err := json.Marshal(w); err != nil {
			t.Fatalf("scheduledFor %d: %v", at, err)
		}
		if w.CycleAt.Location() != time.UTC {
			t.Fatalf("cycleAt in %v", w.CycleAt.Location())
		}
		for _, k := range w.Wakes {
			if k.Since.Location() != time.UTC || k.Due.Location() != time.UTC {
				t.Fatalf("wake %+v not in UTC", k)
			}
		}
	}
}
