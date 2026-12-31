package push

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// activityFixture is the file of Live Activity content states that the
// iOS kit's tests decode.
const activityFixture = "../../apps/ios/CuejackKit/Tests/CuejackKitTests/Fixtures/activity-contents.json"

// twoMacs is the fixture status of this Mac with two paired machines:
// one that this Mac sees, with a working executor and an escalated
// approval, and one that it does not see.
func twoMacs() service.Status {
	st := fixture()
	peer := service.Status{
		Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: []service.StatusAgent{
			{Handle: "codex-review-000069", RecordedName: named("search index backend review", task.NameTask), TaskTitled: true, Kind: task.KindExecutor, Status: task.StatusWorking,
				Tasks: []service.StatusTask{{TaskID: "task_peer", State: task.Working, Title: private, CreatedAt: stamp(-30 * time.Minute), UpdatedAt: stamp(-time.Second)}}},
			{Handle: "claude-cli-000017", RecordedName: named("billing-orchestrator", task.NameUser), Kind: task.KindSession, Status: task.StatusIdle},
		}}}}},
		Approvals: []service.StatusApproval{
			{ID: "apr_peer", TaskID: "task_peer", Agent: "codex-review-000069", Summary: private, Escalated: true, OwnerOnly: true, CreatedAt: stamp(-10 * time.Minute)},
			// Still in its grace at fixtureAt.
			{ID: "apr_new", TaskID: "task_peer", Agent: "codex-review-000069", Summary: private, Escalated: true, OwnerOnly: true, CreatedAt: stamp(-5 * time.Second)},
		},
	}
	st.Machines = []service.MachineView{
		{Name: "mbp", MachineID: "peer-1", Reachable: true, View: &peer},
		{Name: "studio", MachineID: "peer-2", Reachable: false, View: &peer},
		{Name: "air", MachineID: "peer-3", Reachable: true},
	}
	return st
}

func contentOf(st service.Status, now time.Time) (service.ActivityContent, time.Time) {
	own, _ := gracedNeeds(st, nil, now, Grace)
	return buildActivity(st, own, testMachine, now, Grace)
}

// The twoMacs fixture: this Mac, a machine it sees and one it does not.
func TestActivityContent(t *testing.T) {
	t.Parallel()
	c, next := contentOf(twoMacs(), fixtureAt)
	// This Mac: 4 agents work and 9 needs wait; the seen machine adds one
	// of each (its second approval is in its grace).
	if c.V != 1 || c.At != fixtureAt.Unix() || c.Working != 5 || c.Needs != 10 || c.Ended || c.Card != attention.FaceApproval {
		t.Fatalf("counts: %+v", c)
	}
	if !next.Equal(fixtureAt.Add(-5 * time.Second).Add(Grace)) {
		t.Fatalf("the next grace of another machine's need ends at %v", next)
	}
	peerName := task.Nickname("codex-review-000069") + " · search index backend review"
	want := service.ActivityNeed{Word: "Approval waits", Name: peerName, Since: fixtureAt.Add(-10 * time.Minute).Unix(),
		Machine: "peer-1", Kind: "approval", ID: "apr_peer", Handle: "codex-review-000069"}
	if c.Need == nil || *c.Need != want {
		t.Fatalf("the need that waits longest: %+v, want %+v", c.Need, want)
	}
	// The peer's task started 30 minutes ago; this Mac's tasks ended one
	// minute ago, which is newer.
	if c.Last == nil || c.Last.State != "failed" || c.Last.At != fixtureAt.Add(-time.Minute).Unix() || strings.Contains(c.Last.Name, private) {
		t.Fatalf("the newest change: %+v", c.Last)
	}
	if len(c.Rows) != 3 || c.Rows[0].State != service.ActivityNeeds || c.Rows[0].Name != want.Name || c.Rows[0].Since != want.Since {
		t.Fatalf("rows: %+v", c.Rows)
	}
	if strings.Join(c.NotCounted, ",") != "air,studio" {
		t.Fatalf("machines not counted: %v", c.NotCounted)
	}
	raw, _ := json.Marshal(c)
	for _, bad := range []string{private, hBrief, hGeneral2, "/Users/"} {
		if strings.Contains(strings.ReplaceAll(string(raw), `"handle":"codex-review-000069"`, ""), bad) {
			t.Fatalf("the content carries %q: %s", bad, raw)
		}
	}
	// The same status gives the same content, and the digest does not
	// see the build time.
	again, _ := contentOf(twoMacs(), fixtureAt.Add(time.Second))
	again.Need, c.Need = nil, nil // the grace of apr_new has not ended: only At differs
	if activityDigest(again) != activityDigest(c) {
		t.Fatalf("a later build of the same status has another digest:\n%+v\n%+v", again, c)
	}

	// Nothing works and nothing waits: no need, no rows, and still a
	// document.
	quiet, _ := contentOf(service.Status{}, fixtureAt)
	if raw, _ := json.Marshal(quiet); string(raw) != fmt.Sprintf(`{"v":1,"at":%d,"working":0,"needs":0,"rows":[]}`, fixtureAt.Unix()) {
		t.Fatalf("the quiet content: %s", raw)
	}
}

// One agent's start is not in the status.
func TestActivityRowsOrder(t *testing.T) {
	t.Parallel()
	agent := func(handle, name string, started time.Duration) service.StatusAgent {
		a := service.StatusAgent{Handle: handle, RecordedName: named(name, task.NameUser), Kind: task.KindExecutor, Status: task.StatusWorking}
		if started != 0 {
			a.Tasks = []service.StatusTask{{TaskID: "t-" + handle, State: task.Working, CreatedAt: stamp(started), UpdatedAt: stamp(0)}}
		}
		return a
	}
	st := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: []service.StatusAgent{
		agent("claude-cli-000001", "session", 0), agent("claude-impl-000002", "young", -time.Minute), agent("claude-impl-000003", "old", -time.Hour), agent("claude-impl-000004", "middle", -10*time.Minute),
	}}}}}}
	c, _ := contentOf(st, fixtureAt)
	var got []string
	for _, r := range c.Rows {
		got = append(got, r.Name)
	}
	if c.Working != 4 || strings.Join(got, ",") != "old,middle,young" || c.Last == nil || c.Last.Name != "young" || c.Last.State != "started" {
		t.Fatalf("rows %v, last %+v, working %d", got, c.Last, c.Working)
	}
}

// activityBench adds a device with a Live Activity to a bench.
func (b *bench) activity(name, activity string, alert bool) task.ActivityDevice {
	b.t.Helper()
	ctx := context.Background()
	b.devices++
	code := task.TokenHash(fmt.Sprintf("code-%d", b.devices))
	if _, err := b.store.EnrollDevice(ctx, name, code, time.Now().Add(time.Minute)); err != nil {
		b.t.Fatal(err)
	}
	d, _, err := b.store.PairDevice(ctx, code, "", fmt.Sprintf("%064x", b.devices))
	if err != nil {
		b.t.Fatal(err)
	}
	if alert {
		if _, err := b.store.RegisterPush(ctx, d.ID, deviceToken(byte(b.devices)), task.PushProduction, pushSeqs.Add(1)); err != nil {
			b.t.Fatal(err)
		}
	}
	a, err := b.store.RegisterActivity(ctx, d.ID, activity, deviceToken(byte(b.devices+8)), task.PushProduction, pushSeqs.Add(1))
	if err != nil {
		b.t.Fatal(err)
	}
	return a.Activity
}

// activitySent is one Live Activity request as the phone's system reads it.
type activitySent struct {
	sent
	APS struct {
		Timestamp int64                   `json:"timestamp"`
		Event     string                  `json:"event"`
		Stale     int64                   `json:"stale-date"`
		Dismissal int64                   `json:"dismissal-date"`
		Content   service.ActivityContent `json:"content-state"`
		Alert     json.RawMessage         `json:"alert"`
		Sound     json.RawMessage         `json:"sound"`
	} `json:"aps"`
}

// activityRequests are the Live Activity requests the fake Apple took
// for d's update token.
func (b *bench) activityRequests(d task.ActivityDevice) []activitySent {
	b.t.Helper()
	var out []activitySent
	for _, r := range b.apns.requests() {
		if r.Token != d.Token.Reveal() {
			continue
		}
		a := activitySent{sent: r}
		if err := json.Unmarshal(r.Payload, &a); err != nil {
			b.t.Fatalf("%v: %s", err, r.Payload)
		}
		out = append(out, a)
	}
	return out
}

// stepAt runs one step of w over st at now.
func (b *bench) stepAt(w *Worker, st service.Status, now time.Time) {
	b.t.Helper()
	b.setClock(now)
	if !w.step(context.Background(), st) {
		b.t.Fatalf("a step failed; log:\n%s", b.log)
	}
}

func workingStatus(revision string, agents int) service.Status {
	var list []service.StatusAgent
	for i := 0; i < agents; i++ {
		list = append(list, service.StatusAgent{Handle: fmt.Sprintf("claude-impl-%06d", i), RecordedName: named(fmt.Sprintf("agent %d", i), task.NameUser), Kind: task.KindExecutor, Status: task.StatusWorking})
	}
	return service.Status{Revision: revision, Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: list}}}}}
}

// The device has a Live Activity and no alert token.
func TestActivityUpdateRequest(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	w := b.worker()
	d := b.activity("phone", "act-1", false)
	b.stepAt(w, twoMacs(), fixtureAt)
	got := b.activityRequests(d)
	if len(got) != 1 {
		t.Fatalf("%d requests, want 1; log:\n%s", len(got), b.log)
	}
	r := got[0]
	if r.Proto != 2 || r.Header.Get("apns-push-type") != "liveactivity" || r.Header.Get("apns-topic") != "dev.cuejack.ios.push-type.liveactivity" ||
		r.Header.Get("apns-priority") != "5" || r.Header.Get("apns-collapse-id") != "" || r.Header.Get("apns-expiration") != fmt.Sprint(fixtureAt.Add(ActivityStale).Unix()) {
		t.Fatalf("headers: %v", r.Header)
	}
	if r.APS.Event != "update" || r.APS.Timestamp != fixtureAt.Unix() || r.APS.Stale != fixtureAt.Add(ActivityStale).Unix() || r.APS.Dismissal != 0 || r.APS.Alert != nil || r.APS.Sound != nil {
		t.Fatalf("aps: %s", r.Payload)
	}
	if r.APS.Content.Working != 5 || r.APS.Content.Needs != 10 || len(r.APS.Content.Rows) != 3 || strings.Contains(string(r.Payload), private) {
		t.Fatalf("content: %s", r.Payload)
	}
	for _, key := range []string{`"alert"`, `"sound"`, `"badge"`, `"cj"`} {
		if strings.Contains(string(r.Payload), key) {
			t.Fatalf("an activity update has %s: %s", key, r.Payload)
		}
	}
	if rows, err := b.store.Pushes(context.Background(), d.ID); err != nil || len(rows) != 0 {
		t.Fatalf("an update wrote rows: %v %v", rows, err)
	}
	if h := w.Health(); h.Activities != 1 || h.Devices != 0 && h.LastSentAt == "" {
		t.Fatalf("health: %+v", h)
	}
}

// Names of the longest kind, in three-byte characters.
func TestActivityPayloadBound(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("长", 200)
	var agents []service.StatusAgent
	for i := 0; i < 12; i++ {
		agents = append(agents, service.StatusAgent{Handle: fmt.Sprintf("claude-impl-%06d", i), RecordedName: named(fmt.Sprintf("%d%s", i, long), task.NameUser), Kind: task.KindExecutor, Status: task.StatusWorking,
			Tasks: []service.StatusTask{{TaskID: fmt.Sprint("t", i), State: task.Working, CreatedAt: stamp(-time.Hour), UpdatedAt: stamp(0)}}})
	}
	st := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: agents}}}}}
	for i := 0; i < 8; i++ {
		st.Machines = append(st.Machines, service.MachineView{Name: long, MachineID: fmt.Sprint("m", i)})
		st.Approvals = append(st.Approvals, service.StatusApproval{ID: fmt.Sprint("apr_", i), Agent: agents[i].Handle, Escalated: true, OwnerOnly: true, CreatedAt: stamp(-time.Hour)})
	}
	c, _ := contentOf(st, fixtureAt)
	req, err := encodeActivity(c, activityUpdate, deviceToken(1), task.PushProduction, fixtureAt, false)
	if err != nil || len(req.Payload) > MaxPayload || len(req.Payload) < 600 {
		t.Fatalf("payload of %d bytes: %v", len(req.Payload), err)
	}
	if len(c.Rows) != 3 || len(c.NotCounted) != maxNotCounted || len([]rune(c.Rows[0].Name)) != maxActivityName || len([]rune(c.NotCounted[0])) != 32 {
		t.Fatalf("bounds: %d rows, %d machines, name of %d", len(c.Rows), len(c.NotCounted), len([]rune(c.Rows[0].Name)))
	}
	// A content over the bound goes without its rows; one that is still
	// over is refused before any request.
	c.Rows = append(c.Rows, service.ActivityRow{Name: strings.Repeat("x", MaxPayload)})
	if req, err = encodeActivity(c, activityUpdate, deviceToken(1), task.PushProduction, fixtureAt, false); err != nil || bytes.Contains(req.Payload, []byte("xxxx")) {
		t.Fatalf("a content over the bound kept its rows: %v", err)
	}
	c.Need.Name = strings.Repeat("x", MaxPayload)
	if _, err = encodeActivity(c, activityUpdate, deviceToken(1), task.PushProduction, fixtureAt, false); err == nil {
		t.Fatal("a payload over Apple's bound was encoded")
	}
}

func TestActivityCoalesceRefreshAndPriority(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	w := b.worker()
	d := b.activity("phone", "act-1", false)
	at := fixtureAt
	priorities := func() string {
		var out []string
		for _, r := range b.activityRequests(d) {
			out = append(out, fmt.Sprintf("%s%d/%d", r.Header.Get("apns-priority"), r.APS.Content.Working, r.APS.Content.Needs))
		}
		return strings.Join(out, " ")
	}
	b.stepAt(w, workingStatus("r1", 2), at)
	// A change 5 s later waits; the worker wakes when the 15 s end.
	b.stepAt(w, workingStatus("r2", 3), at.Add(5*time.Second))
	if got := priorities(); got != "52/0" {
		t.Fatalf("after a change inside the window: %s", got)
	}
	if wait := b.waitAt(w, at.Add(5*time.Second)); wait != 10*time.Second {
		t.Fatalf("the worker waits %v for the window's end, want 10s", wait)
	}
	// Another change in the window: one update has the newest state.
	b.stepAt(w, workingStatus("r3", 4), at.Add(15*time.Second))
	if got := priorities(); got != "52/0 54/0" {
		t.Fatalf("after the window: %s", got)
	}
	// The same content again: nothing, then one refresh after 10 minutes.
	at = at.Add(15 * time.Second)
	b.stepAt(w, workingStatus("r4", 4), at.Add(ActivityRefresh-20*time.Second))
	if got := priorities(); got != "52/0 54/0" {
		t.Fatalf("the same content was sent again: %s", got)
	}
	if wait := b.waitAt(w, at.Add(ActivityRefresh-20*time.Second)); wait != 20*time.Second {
		t.Fatalf("the worker waits %v for the refresh, want 20s", wait)
	}
	b.stepAt(w, workingStatus("r4", 4), at.Add(ActivityRefresh))
	if got := priorities(); got != "52/0 54/0 54/0" {
		t.Fatalf("the refresh: %s", got)
	}
	// A need that has passed its grace raises the count: priority 10. A
	// need in its grace does not count.
	at = at.Add(ActivityRefresh + time.Minute)
	need := workingStatus("r5", 4)
	need.Approvals = oneApproval("apr_1", at).Approvals
	b.stepAt(w, need, at.Add(5*time.Second))
	if got := priorities(); got != "52/0 54/0 54/0" {
		t.Fatalf("a need in its grace changed the activity: %s", got)
	}
	b.stepAt(w, need, at.Add(Grace))
	// A second need, then one fewer: the rise is urgent, the fall is not.
	two := workingStatus("r6", 4)
	two.Approvals = append(oneApproval("apr_1", at).Approvals, oneApproval("apr_2", at).Approvals...)
	b.stepAt(w, two, at.Add(Grace+ActivityCoalesce))
	b.stepAt(w, need, at.Add(Grace+2*ActivityCoalesce))
	if got := priorities(); got != "52/0 54/0 54/0 104/1 104/2 54/1" {
		t.Fatalf("priorities: %s", got)
	}
}

// A quiet end, a life's end, and the same activity registered again.
func TestActivityEnds(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	w := b.worker()
	ctx := context.Background()
	d := b.activity("phone", "act-1", false)
	started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
	at := started.Add(time.Minute)
	b.stepAt(w, workingStatus("r1", 1), at)
	b.stepAt(w, workingStatus("r2", 0), at.Add(time.Minute))
	// Work comes back inside the 5 minutes: the idle time starts again.
	b.stepAt(w, workingStatus("r3", 1), at.Add(4*time.Minute))
	b.stepAt(w, workingStatus("r4", 0), at.Add(5*time.Minute))
	b.stepAt(w, workingStatus("r4", 0), at.Add(10*time.Minute-20*time.Second))
	if got := b.activityRequests(d); len(got) != 4 || got[3].APS.Event != "update" {
		t.Fatalf("%d requests before the idle end", len(got))
	}
	if wait := b.waitAt(w, at.Add(10*time.Minute-20*time.Second)); wait != 20*time.Second {
		t.Fatalf("the worker waits %v for the idle end, want 20s", wait)
	}
	end := at.Add(5*time.Minute + ActivityIdleEnd)
	b.stepAt(w, workingStatus("r4", 0), end)
	got := b.activityRequests(d)
	last := got[len(got)-1]
	if len(got) != 5 || last.APS.Event != "end" || !last.APS.Content.Ended || last.APS.Content.Card != service.ActivityCardBack || last.APS.Dismissal != end.Add(ActivityDismiss).Unix() || last.APS.Stale != 0 || last.Header.Get("apns-priority") != "5" || last.APS.Alert != nil {
		t.Fatalf("the idle end: %s", last.Payload)
	}
	if a, err := b.store.ActivityOf(ctx, d.ID); err != nil || !a.Token.Empty() || a.Activity != "act-1" || a.StartedAt != d.StartedAt {
		t.Fatalf("after the end: %+v %v", a, err)
	}
	b.stepAt(w, workingStatus("r5", 2), end.Add(time.Minute))
	if n := len(b.activityRequests(d)); n != 5 {
		t.Fatalf("an ended activity got update %d", n)
	}

	// The phone did not get the end and registers the same activity
	// again: its start stays, and at 4 hours the Mac ends it as it is.
	rec, err := b.store.RegisterActivity(ctx, d.ID, "act-1", deviceToken(15), task.PushProduction, pushSeqs.Add(1))
	again := rec.Activity
	if err != nil || again.StartedAt != d.StartedAt {
		t.Fatal(again, err)
	}
	b.stepAt(w, workingStatus("r6", 2), started.Add(service.ActivityLife-time.Second))
	b.stepAt(w, workingStatus("r7", 3), started.Add(service.ActivityLife))
	got = b.activityRequests(again)
	if len(got) != 2 || got[0].APS.Event != "update" || got[1].APS.Event != "end" || got[1].APS.Content.Ended || got[1].APS.Content.Working != 3 {
		t.Fatalf("the 4 hour end: %d requests", len(got))
	}
	if a, err := b.store.ActivityOf(ctx, d.ID); err != nil || !a.Token.Empty() {
		t.Fatalf("after the 4 hour end: %+v %v", a, err)
	}
	if h := w.Health(); h.Activities != 0 {
		b.stepAt(w, workingStatus("r7", 3), started.Add(service.ActivityLife+time.Second))
		if h = w.Health(); h.Activities != 0 {
			t.Fatalf("health counts an ended activity: %+v", h)
		}
	}
}

// An ended token, an activity replaced before the send, sends that do
// not pass, and an alert due at the same time.
func TestActivitySendSeesTheActivityAsItIsNow(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	w := b.worker()
	ctx := context.Background()
	d := b.activity("phone", "act-1", true)
	st := workingStatus("r1", 2)

	// Apple does not answer well: the update is tried again after 1 s,
	// then 2 s.
	b.apns.answers(func(int, sent) (int, string) { return http.StatusServiceUnavailable, "ServiceUnavailable" })
	b.stepAt(w, st, fixtureAt)
	b.stepAt(w, st, fixtureAt.Add(500*time.Millisecond))
	if n := len(b.activityRequests(d)); n != 1 {
		t.Fatalf("%d tries inside the first wait", n)
	}
	b.stepAt(w, st, fixtureAt.Add(time.Second))
	b.stepAt(w, st, fixtureAt.Add(2*time.Second))
	if n := len(b.activityRequests(d)); n != 2 {
		t.Fatalf("%d tries inside the second wait", n)
	}
	// With an alert due too, the two kinds take turns.
	b.apns.answers(nil)
	both := oneApproval("apr_1", fixtureAt.Add(-time.Minute))
	both.Repositories = st.Repositories
	b.stepAt(w, both, fixtureAt.Add(10*time.Second))
	b.stepAt(w, both, fixtureAt.Add(10*time.Second))
	push, _ := b.store.PushOf(ctx, d.ID)
	if n, alerts := len(b.activityRequests(d)), b.sentTo(push); n != 3 || alerts != "approval:apr_1" {
		t.Fatalf("after two steps with both due: %d activity requests, alerts %q", n, alerts)
	}

	// The phone replaces the activity between the plan and the send: the
	// old token gets nothing more.
	rec, err := b.store.RegisterActivity(ctx, d.ID, "act-2", deviceToken(14), task.PushProduction, pushSeqs.Add(1))
	if err != nil {
		t.Fatal(err)
	}
	next := rec.Activity
	unit, ok := w.planActivities(ctx, workingStatus("r2", 5), nil, testMachine)
	if !ok || unit == nil || unit.device.Activity != "act-2" {
		t.Fatalf("the plan after a replacement: %+v", unit)
	}
	if _, err := b.store.EndActivity(ctx, d.ID, "act-2", pushSeqs.Add(1)); err != nil {
		t.Fatal(err)
	}
	if !w.sendActivity(ctx, *unit) || len(b.activityRequests(next)) != 0 {
		t.Fatal("an activity that the phone ended got an update")
	}

	// Apple says the token ended: it is removed, the activity's identity
	// stays.
	if rec, err = b.store.RegisterActivity(ctx, d.ID, "act-3", deviceToken(13), task.PushProduction, pushSeqs.Add(1)); err != nil {
		t.Fatal(err)
	}
	gone := rec.Activity
	b.apns.answers(func(int, sent) (int, string) { return http.StatusGone, "Unregistered" })
	b.stepAt(w, workingStatus("r3", 1), fixtureAt.Add(time.Minute))
	if a, err := b.store.ActivityOf(ctx, d.ID); err != nil || !a.Token.Empty() || a.Activity != "act-3" || len(b.activityRequests(gone)) != 1 {
		t.Fatalf("after Apple ended the token: %+v %v", a, err)
	}
	if push, err := b.store.PushOf(ctx, d.ID); err != nil || push.Token.Empty() {
		t.Fatalf("the alert token went with the activity's: %+v %v", push, err)
	}
	for _, secret := range []string{d.Token.Reveal(), next.Token.Reveal(), gone.Token.Reveal()} {
		if strings.Contains(b.log.String(), secret) || strings.Contains(fmt.Sprintf("%+v", w.Health()), secret) {
			t.Fatal("an update token is in the log or the health")
		}
	}
}

func TestActivityRead(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	w := b.worker()
	b.setClock(fixtureAt)
	b.src.set(twoMacs())
	c, err := w.Activity(context.Background())
	want, _ := contentOf(twoMacs(), fixtureAt)
	if err != nil || activityDigest(c) != activityDigest(want) || c.At != fixtureAt.Unix() {
		t.Fatalf("the read: %+v %v", c, err)
	}
}

// An update with a need, a quiet update and the end, byte for byte.
// CUEJACK_PUSH_FIXTURE=write rewrites the committed file.
func TestActivityFixture(t *testing.T) {
	busy, _ := contentOf(twoMacs(), fixtureAt)
	calm, _ := contentOf(workingStatus("r", 2), fixtureAt)
	ended, _ := contentOf(service.Status{}, fixtureAt)
	ended.Ended, ended.Card = true, service.ActivityCardBack
	var doc bytes.Buffer
	doc.WriteString("{\n")
	for i, c := range []struct {
		name, event string
		content     service.ActivityContent
	}{{"busy", activityUpdate, busy}, {"calm", activityUpdate, calm}, {"ended", activityEnd, ended}} {
		req, err := encodeActivity(c.content, c.event, deviceToken(1), task.PushProduction, fixtureAt, false)
		if err != nil {
			t.Fatal(c.name, err)
		}
		fmt.Fprintf(&doc, "%q: %s", c.name, req.Payload)
		if i < 2 {
			doc.WriteString(",")
		}
		doc.WriteString("\n")
	}
	doc.WriteString("}\n")
	if !json.Valid(doc.Bytes()) {
		t.Fatal("the fixture is not one JSON document")
	}
	testenv.PhoneApp(t, activityFixture)
	if testenv.FixtureOption(t, "CUEJACK_PUSH_FIXTURE") == "write" {
		if err := os.MkdirAll(filepath.Dir(activityFixture), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(activityFixture, doc.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	committed, err := os.ReadFile(activityFixture)
	if err != nil || !bytes.Equal(committed, doc.Bytes()) {
		t.Fatalf("%s is not what the sender writes now (%v). Write it again: CUEJACK_PUSH_FIXTURE=write make test PKGS=./internal/push RUN=TestActivityFixture GATE_FRESH=1; then run the checks of the phone app.", activityFixture, err)
	}
}

// Refusals for good of a life's end, a quiet end and an update.
func TestActivityRefusedEndIsNotSentAgain(t *testing.T) {
	t.Parallel()
	for _, quiet := range []bool{false, true} {
		b := newBench(t, true)
		w := b.worker()
		ctx := context.Background()
		d := b.activity("phone", "act-1", false)
		started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
		b.apns.answers(func(int, sent) (int, string) { return http.StatusBadRequest, "BadPriority" })
		at, st := started.Add(service.ActivityLife), workingStatus("r1", 1)
		if quiet {
			// Nothing works: the first step starts the quiet time and
			// sends an update, which Apple refuses too.
			st = workingStatus("r1", 0)
			b.stepAt(w, st, started.Add(time.Minute))
			if got, _ := b.store.ActivityOf(ctx, d.ID); got.Token.Empty() {
				t.Fatal("a refused update removed the token")
			}
			b.stepAt(w, st, started.Add(time.Minute))
			if n := len(b.activityRequests(d)); n != 1 {
				t.Fatalf("a refused update was sent %d times at one time", n)
			}
			at = started.Add(time.Minute + ActivityIdleEnd)
		}
		before := len(b.activityRequests(d))
		b.stepAt(w, st, at)
		b.stepAt(w, st, at)
		b.stepAt(w, st, at.Add(time.Minute))
		got := b.activityRequests(d)
		if len(got) != before+1 || got[len(got)-1].APS.Event != "end" {
			t.Fatalf("quiet %v: a refused end was sent %d times", quiet, len(got)-before)
		}
		a, err := b.store.ActivityOf(ctx, d.ID)
		if err != nil || !a.Token.Empty() || a.Activity != "act-1" || a.StartedAt != d.StartedAt {
			t.Fatalf("quiet %v: after a refused end: %+v %v", quiet, a, err)
		}
		if wait := b.waitAt(w, at.Add(time.Minute)); wait < 10*time.Second {
			t.Fatalf("quiet %v: the worker waits %v after a refused end", quiet, wait)
		}
		if h := w.Health(); h.Activities != 0 || !strings.Contains(h.LastError, "BadPriority") {
			t.Fatalf("quiet %v: health %+v", quiet, h)
		}
	}
}

// Each answer of Apple, with and without a usable key, before the
// deadline and at it.
func TestActivityDeadlineHoldsForEveryOutcome(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	answers := map[int]string{503: "ServiceUnavailable", 403: "InvalidProviderToken", 429: "TooManyRequests"}
	for code, reason := range answers {
		b := newBench(t, true)
		w := b.worker()
		d := b.activity("phone", "act-1", false)
		started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
		b.apns.answers(func(int, sent) (int, string) { return code, reason })
		st := workingStatus("r1", 1)
		// The end is due and does not pass: the token stays for a later try.
		b.stepAt(w, st, started.Add(service.ActivityLife))
		if a, err := b.store.ActivityOf(ctx, d.ID); err != nil || a.Token.Empty() || len(b.activityRequests(d)) != 1 {
			t.Fatalf("%d: the end's first try: %+v %v", code, a, err)
		}
		deadline := started.Add(service.ActivityLife + Lifetime)
		// The worker wakes for the deadline, also while the key is held.
		if wait := b.waitAt(w, deadline.Add(-10*time.Second)); wait > 10*time.Second {
			t.Fatalf("%d: the worker waits %v, past the deadline", code, wait)
		}
		b.stepAt(w, st, deadline.Add(-time.Second))
		if a, _ := b.store.ActivityOf(ctx, d.ID); a.Token.Empty() {
			t.Fatalf("%d: the token went before the deadline", code)
		}
		tries := len(b.activityRequests(d))
		b.stepAt(w, st, deadline)
		a, err := b.store.ActivityOf(ctx, d.ID)
		if err != nil || !a.Token.Empty() || a.Activity != "act-1" || a.StartedAt != d.StartedAt {
			t.Fatalf("%d: the token is kept at the deadline: %+v %v", code, a, err)
		}
		if n := len(b.activityRequests(d)); n != tries {
			t.Fatalf("%d: a request was made at the deadline", code)
		}
		if h := w.Health(); h.Activities != 0 {
			t.Fatalf("%d: health counts an activity past its deadline: %+v", code, h)
		}
	}

	// Without a key the loop makes no step: the same rule removes the
	// token where the loop lists the activities.
	b := newBench(t, false)
	w := b.worker()
	d := b.activity("phone", "act-1", false)
	started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
	b.setClock(started.Add(service.ActivityLife + Lifetime - time.Second))
	if live, bound, err := w.liveActivities(ctx); err != nil || len(live) != 1 || !bound.Equal(started.Add(service.ActivityLife+Lifetime)) {
		t.Fatalf("before the deadline without a key: %v %v", live, err)
	}
	b.setClock(started.Add(service.ActivityLife + Lifetime))
	live, _, err := w.liveActivities(ctx)
	a, _ := b.store.ActivityOf(ctx, d.ID)
	if err != nil || len(live) != 0 || !a.Token.Empty() || a.Activity != "act-1" || a.StartedAt != d.StartedAt || len(b.apns.requests()) != 0 {
		t.Fatalf("at the deadline without a key: %v %+v %v", live, a, err)
	}
}

// apnsAnswer is one way Apple answers, for the tables of outcomes.
type apnsAnswer struct {
	name   string
	status int
	reason string
	// timeout: Apple gives no answer within the sender's bound.
	timeout bool
}

var (
	answerTaken   = apnsAnswer{name: "200", status: 200}
	answerRefused = apnsAnswer{name: "400", status: 400, reason: "BadPriority"}
	answerKey     = apnsAnswer{name: "403", status: 403, reason: "InvalidProviderToken"}
	answerGone    = apnsAnswer{name: "410", status: 410, reason: "Unregistered"}
	answerLater   = []apnsAnswer{answerKey, {name: "429", status: 429, reason: "TooManyRequests"}, {name: "500", status: 500, reason: "InternalServerError"},
		{name: "503", status: 503, reason: "ServiceUnavailable"}, {name: "timeout", timeout: true}}
	answersAll = append([]apnsAnswer{answerTaken, answerRefused, answerGone}, answerLater...)
)

// answer makes the fake Apple answer a from now on.
func (b *bench) answer(w *Worker, a apnsAnswer) {
	b.apns.mu.Lock()
	b.apns.hold = nil
	if a.timeout {
		b.apns.hold = make(chan struct{})
	}
	b.apns.mu.Unlock()
	w.sender.client.Timeout = 0
	if a.timeout {
		w.sender.client.Timeout = 200 * time.Millisecond
	}
	b.apns.answers(func(int, sent) (int, string) { return a.status, a.reason })
}

// events are the activity events the fake Apple got for d, in order.
func (b *bench) events(d task.ActivityDevice) string {
	var out []string
	for _, r := range b.activityRequests(d) {
		out = append(out, r.APS.Event)
	}
	return strings.Join(out, " ")
}

// Plans made just before the deadline and at it.
func TestActivitySendDecidesAtItsOwnTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, refreshed := range []bool{false, true} {
		b := newBench(t, true)
		w := b.worker()
		d := b.activity("phone", "act", false)
		started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
		deadline := started.Add(service.ActivityLife + Lifetime)
		b.setClock(deadline.Add(-time.Second))
		unit, ok := w.planActivities(ctx, workingStatus("r1", 1), nil, testMachine)
		if !ok || unit == nil {
			t.Fatal("no end is due just before the deadline")
		}
		if refreshed {
			b.stepAt(w, workingStatus("r1", 1), deadline)
		} else {
			b.setClock(deadline)
			if !w.sendActivity(ctx, *unit) {
				t.Fatal("the send failed")
			}
		}
		a, err := b.store.ActivityOf(ctx, d.ID)
		if err != nil || len(b.activityRequests(d)) != 0 || !a.Token.Empty() || a.Activity != "act" || a.StartedAt != d.StartedAt {
			t.Fatalf("refreshed %v: at the deadline: %q sent, %+v %v", refreshed, b.events(d), a, err)
		}
	}
	// The same read sees a life that ended between the plan and the
	// send: the plan was for an update, the send is the end.
	b := newBench(t, true)
	w := b.worker()
	d := b.activity("phone", "act", false)
	started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
	b.setClock(started.Add(service.ActivityLife - time.Second))
	unit, ok := w.planActivities(ctx, workingStatus("r1", 1), nil, testMachine)
	if !ok || unit == nil {
		t.Fatal("no first update is due")
	}
	b.setClock(started.Add(service.ActivityLife))
	if !w.sendActivity(ctx, *unit) || b.events(d) != "end" {
		t.Fatalf("a send at the life's end: %q", b.events(d))
	}
}

// The key is refused one second before the deadline.
func TestActivityBoundWakeIgnoresTheKeyHold(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, held := range []bool{true, false} {
		b := newBench(t, true)
		w := b.worker()
		d := b.activity("phone", "act", false)
		started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
		deadline := started.Add(service.ActivityLife + Lifetime)
		at := deadline.Add(-time.Second)
		if held {
			b.answer(w, answerKey)
		}
		b.stepAt(w, workingStatus("r1", 1), at)
		if held != w.holdUntil.After(deadline) {
			t.Fatalf("held %v: the key hold ends at %v", held, w.holdUntil)
		}
		if !held {
			// The end passed: nothing is left to wake for.
			if a, _ := b.store.ActivityOf(ctx, d.ID); !a.Token.Empty() || b.events(d) != "end" {
				t.Fatalf("an end that Apple took: %q", b.events(d))
			}
			continue
		}
		if wait := b.waitAt(w, at); wait > time.Second {
			t.Fatalf("the deadline is in 1 s and the worker waits %v", wait)
		}
		b.stepAt(w, workingStatus("r1", 1), deadline)
		if a, _ := b.store.ActivityOf(ctx, d.ID); !a.Token.Empty() || b.events(d) != "end" {
			t.Fatalf("at the deadline under a held key: %q sent, token kept %v", b.events(d), !a.Token.Empty())
		}
		// Nothing of the activity wakes the worker any more.
		if wait := b.waitAt(w, deadline); wait != service.MaxStatusWait {
			t.Fatalf("after the finish the worker waits %v", wait)
		}
	}
	// The quiet end and the life's end wake the same way under a hold.
	b := newBench(t, true)
	w := b.worker()
	d := b.activity("phone", "act", false)
	started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
	b.stepAt(w, workingStatus("r1", 0), started.Add(time.Minute))
	w.holdUntil = started.Add(10 * time.Hour)
	b.stepAt(w, workingStatus("r1", 0), started.Add(2*time.Minute))
	if wait := b.waitAt(w, started.Add(6*time.Minute-5*time.Second)); wait != 5*time.Second {
		t.Fatalf("the worker waits %v for the quiet end under a held key", wait)
	}
	b.stepAt(w, workingStatus("r2", 1), started.Add(3*time.Minute))
	if wait := b.waitAt(w, started.Add(service.ActivityLife-5*time.Second)); wait != 5*time.Second {
		t.Fatalf("the worker waits %v for the life's end under a held key", wait)
	}
	if b.events(d) != "update" {
		t.Fatalf("a held key let a send pass: %q", b.events(d))
	}
}

// A quiet end that Apple did not take (403, 429, 5xx, no answer), with
// and without work coming back, and a life's end.
func TestActivityStartedEndStaysAnEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, a := range answerLater {
		for _, c := range []struct {
			name        string
			life, works bool
		}{{"quiet, work returns", false, true}, {"quiet, still quiet", false, false}, {"life, work returns", true, true}} {
			b := newBench(t, true)
			w := b.worker()
			d := b.activity("phone", "act", false)
			started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
			quiet, at := workingStatus("r1", 0), started.Add(time.Minute)
			b.stepAt(w, quiet, at)
			end := at.Add(ActivityIdleEnd)
			if c.life {
				end = started.Add(service.ActivityLife)
			}
			b.answer(w, a)
			b.stepAt(w, quiet, end)
			if b.events(d) != "update end" {
				t.Fatalf("%s, %s: the end was not tried: %q", a.name, c.name, b.events(d))
			}
			if held, _ := b.store.ActivityOf(ctx, d.ID); held.Token.Empty() {
				t.Fatalf("%s, %s: an end that can pass later removed the token", a.name, c.name)
			}
			b.answer(w, answerTaken)
			next := quiet
			if c.works {
				next = workingStatus("r2", 1)
			}
			// Inside the retry's wait and the key's hold nothing goes.
			b.stepAt(w, next, end.Add(500*time.Millisecond))
			if b.events(d) != "update end" {
				t.Fatalf("%s, %s: a send inside the wait: %q", a.name, c.name, b.events(d))
			}
			b.stepAt(w, next, end.Add(maxBackoff))
			got := b.activityRequests(d)
			held, err := b.store.ActivityOf(ctx, d.ID)
			if err != nil || b.events(d) != "update end end" || !held.Token.Empty() || held.Activity != "act" {
				t.Fatalf("%s, %s: after the wait: %q, token kept %v, %v", a.name, c.name, b.events(d), !held.Token.Empty(), err)
			}
			// The final update has the newest content; it says ended
			// only for a quiet end while nothing works.
			last := got[2].APS.Content
			if last.Ended != (!c.life && !c.works) || (last.Working == 1) != c.works {
				t.Fatalf("%s, %s: the final content: %+v", a.name, c.name, last)
			}
		}
	}
	// A quiet time that work ends before any end was sent is no end.
	b := newBench(t, true)
	w := b.worker()
	d := b.activity("phone", "act", false)
	started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
	b.stepAt(w, workingStatus("r1", 0), started.Add(time.Minute))
	b.stepAt(w, workingStatus("r2", 1), started.Add(time.Minute+ActivityIdleEnd))
	if b.events(d) != "update update" {
		t.Fatalf("work at the quiet bound: %q", b.events(d))
	}
	// The phone starts another activity while an end is not settled:
	// the new activity has no end.
	b.answer(w, answerLater[1])
	b.stepAt(w, workingStatus("r3", 0), started.Add(10*time.Minute))
	b.stepAt(w, workingStatus("r3", 0), started.Add(10*time.Minute+ActivityIdleEnd))
	b.answer(w, answerTaken)
	rec, err := b.store.RegisterActivity(ctx, d.ID, "act-2", deviceToken(14), task.PushProduction, pushSeqs.Add(1))
	if err != nil {
		t.Fatal(err)
	}
	b.stepAt(w, workingStatus("r4", 1), started.Add(20*time.Minute))
	if b.events(rec.Activity) != "update" {
		t.Fatalf("a new activity took the old one's end: %q", b.events(rec.Activity))
	}
}

// Each bound (quiet end, life's end, deadline) one second before, at
// and one second after, for each answer of Apple; then the same with a
// daemon restart at the bound.
func TestActivityEndBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const quietB, lifeB, deadlineB = "quiet", "life", "deadline"
	// want is the event of the step at the bound plus the offset.
	want := map[string]map[time.Duration]string{
		quietB:    {-time.Second: "", 0: "end", time.Second: "end"},
		lifeB:     {-time.Second: "update", 0: "end", time.Second: "end"}, // before it: the refresh
		deadlineB: {-time.Second: "end", 0: "", time.Second: ""},
	}
	for _, bound := range []string{quietB, lifeB, deadlineB} {
		for _, off := range []time.Duration{-time.Second, 0, time.Second} {
			for _, a := range answersAll {
				for _, restart := range []bool{false, true} {
					// fails: how many times the ledger refuses the
					// finish's write before it takes it.
					for _, fails := range []int{0, 1, 3} {
						// The event of the step at the point, and whether it
						// finishes the activity: over; a token that Apple
						// ended; an end that Apple took or refused for good.
						event, over := want[bound][off], bound == deadlineB && off >= 0
						if restart && (bound == quietB || (bound == lifeB && off < 0)) {
							// No memory: the first update of the new loop;
							// a quiet time starts again.
							event = "update"
						}
						finished := over || (event != "" && a == answerGone) || (event == "end" && (a == answerTaken || a == answerRefused))
						if fails > 0 && !finished {
							// No finish: the ledger's answer to it has no case.
							continue
						}
						name := fmt.Sprintf("%s%+d %s restart=%v fails=%d", bound, off/time.Second, a.name, restart, fails)
						t.Run(name, func(t *testing.T) {
							t.Parallel()
							b := newBench(t, true)
							w := b.worker()
							d := b.activity("phone", "act", false)
							started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
							first := started.Add(time.Minute)
							life, deadline := started.Add(service.ActivityLife), started.Add(service.ActivityLife+Lifetime)
							st, at := workingStatus("r1", 1), life
							switch bound {
							case quietB:
								st, at = workingStatus("r1", 0), first.Add(ActivityIdleEnd)
							case deadlineB:
								at = deadline
							}
							at = at.Add(off)
							b.stepAt(w, st, first)
							if restart {
								w = b.worker()
							}
							b.answer(w, a)
							sent := strings.TrimSpace("update " + event)
							if fails > 0 {
								// The finish's write fails: the step says
								// so, the row keeps its token, the health
								// still counts the activity, and no step
								// sends anything more, whatever the status.
								undo := b.failFinish()
								for try := 0; try < fails; try++ {
									b.setClock(at.Add(time.Duration(try) * errorWait))
									status := st
									if try > 0 {
										status = workingStatus(fmt.Sprint("w", try), 2)
									}
									if w.step(ctx, status) {
										t.Fatalf("try %d: a step with a failed finish reported success", try)
									}
									row, err := b.store.ActivityOf(ctx, d.ID)
									if err != nil || row.Token.Empty() || b.events(d) != sent {
										t.Fatalf("try %d: token kept %v, sent %q, want %q, %v", try, !row.Token.Empty(), b.events(d), sent, err)
									}
									if _, known := w.activities[d.ID]; known && w.Health().Activities != 1 {
										t.Fatalf("try %d: the health dropped an activity that is not finished", try)
									}
								}
								undo()
								at = at.Add(time.Duration(fails) * errorWait)
								b.answer(w, answerTaken)
								b.stepAt(w, workingStatus("r8", 2), at)
							} else {
								b.stepAt(w, st, at)
							}
							if b.events(d) != sent {
								t.Fatalf("sent %q, want %q", b.events(d), sent)
							}
							row, err := b.store.ActivityOf(ctx, d.ID)
							if err != nil || row.Token.Empty() != finished || row.Activity != "act" || row.StartedAt != d.StartedAt {
								t.Fatalf("finished %v, want %v; row %+v %v", row.Token.Empty(), finished, row, err)
							}
							wait := b.waitAt(w, at)
							if finished {
								if wait != service.MaxStatusWait || w.Health().Activities != 0 {
									t.Fatalf("a finished activity wakes the worker in %v", wait)
								}
								// Nothing more goes for it, whatever the status.
								b.answer(w, answerTaken)
								b.stepAt(w, workingStatus("r9", 3), at.Add(time.Minute))
								if b.events(d) != sent {
									t.Fatalf("a finished activity got %q", b.events(d))
								}
								return
							}
							// Not finished: the worker wakes no later than
							// the next bound of the activity.
							next := deadline
							if event != "end" && at.Before(life) {
								next = life
								if quiet := first.Add(ActivityIdleEnd); bound == quietB && !restart && at.Before(quiet) {
									next = quiet
								}
							}
							if wait > next.Sub(at) {
								t.Fatalf("the worker waits %v, the next bound is in %v", wait, next.Sub(at))
							}
							// An end that did not pass is still that end at
							// the next allowed send, also when work has come
							// back; past the deadline it goes without a
							// request.
							if event == "end" {
								b.answer(w, answerTaken)
								retry := at.Add(maxBackoff)
								b.stepAt(w, workingStatus("r2", 2), retry)
								row, _ := b.store.ActivityOf(ctx, d.ID)
								wantSent := sent + " end"
								if !retry.Before(deadline) {
									wantSent = sent
								}
								if b.events(d) != wantSent || !row.Token.Empty() {
									t.Fatalf("the retry: %q, want %q; token kept %v", b.events(d), wantSent, !row.Token.Empty())
								}
							}
						})
					}
				}
			}
		}
	}
}

// failFinish makes the bench's ledger refuse the write that removes an
// activity's token, and only that write, until undo is called.
func (b *bench) failFinish() (undo func()) {
	b.t.Helper()
	db, err := testenv.OpenLedger(filepath.Join(b.state, "tasks.db"))
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TRIGGER finish_fault BEFORE UPDATE OF activity_token ON devices WHEN NEW.activity_token IS NULL BEGIN SELECT RAISE(FAIL,'synthetic failure of the finish'); END`); err != nil {
		b.t.Fatal(err)
	}
	return func() {
		b.t.Helper()
		if _, err := db.Exec(`DROP TRIGGER finish_fault`); err != nil {
			b.t.Fatal(err)
		}
	}
}

// The finish's ledger write fails after each final answer of Apple; the
// phone registers a new token meanwhile.
func TestActivityFinishWaitsForTheLedger(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, a := range []apnsAnswer{answerTaken, answerRefused, answerGone} {
		for _, fault := range []bool{false, true} {
			b := newBench(t, true)
			w := b.worker()
			d := b.activity("phone", "act", false)
			started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
			at, quiet := started.Add(time.Minute), workingStatus("r1", 0)
			b.stepAt(w, quiet, at)
			undo := func() {}
			if fault {
				undo = b.failFinish()
			}
			b.answer(w, a)
			end := at.Add(ActivityIdleEnd)
			b.setClock(end)
			if ok := w.step(ctx, quiet); ok == fault {
				t.Fatalf("%s fault %v: the step reported %v", a.name, fault, ok)
			}
			held, err := b.store.ActivityOf(ctx, d.ID)
			if err != nil || held.Token.Empty() == fault || (w.Health().Activities == 1) != fault {
				t.Fatalf("%s fault %v: token kept %v, health %+v, %v", a.name, fault, !held.Token.Empty(), w.Health(), err)
			}
			undo()
			b.answer(w, answerTaken)
			b.stepAt(w, workingStatus("r2", 1), end.Add(errorWait))
			held, err = b.store.ActivityOf(ctx, d.ID)
			if err != nil || !held.Token.Empty() || b.events(d) != "update end" || held.Activity != "act" || held.StartedAt != d.StartedAt || w.Health().Activities != 0 {
				t.Fatalf("%s fault %v: after the ledger works again: token kept %v, sent %q, %v", a.name, fault, !held.Token.Empty(), b.events(d), err)
			}
			if fault && !strings.Contains(b.log.String(), "the token was not removed") {
				t.Fatalf("the log does not say that the finish failed:\n%s", b.log)
			}
		}
	}

	// The fence. While a finish waits for the ledger, the phone gives a
	// new token for the same activity, then starts another activity: the
	// old finish removes neither, and each takes sends again.
	b := newBench(t, true)
	w := b.worker()
	d := b.activity("phone", "act", false)
	started, _ := time.Parse(time.RFC3339Nano, d.StartedAt)
	at := started.Add(time.Minute)
	b.stepAt(w, workingStatus("r1", 1), at)
	undo := b.failFinish()
	b.answer(w, answerGone)
	b.setClock(at.Add(time.Minute))
	if w.step(ctx, workingStatus("r2", 2)) {
		t.Fatal("a step with a failed finish reported success")
	}
	undo()
	b.answer(w, answerTaken)
	rec, err := b.store.RegisterActivity(ctx, d.ID, "act", deviceToken(14), task.PushProduction, pushSeqs.Add(1))
	if err != nil {
		t.Fatal(err)
	}
	b.stepAt(w, workingStatus("r3", 3), at.Add(2*time.Minute))
	if held, _ := b.store.ActivityOf(ctx, d.ID); !held.Token.Equal(rec.Activity.Token) || b.events(rec.Activity) != "update" {
		t.Fatalf("a new token of the activity: kept %v, sent %q", held.Token.Equal(rec.Activity.Token), b.events(rec.Activity))
	}

	// Without a sender and without memory (the deadline, at the loop's
	// own listing): a failed write leaves the row, and the next listing
	// decides the same from the row.
	b = newBench(t, false)
	w = b.worker()
	d = b.activity("phone", "act", false)
	started, _ = time.Parse(time.RFC3339Nano, d.StartedAt)
	b.setClock(started.Add(service.ActivityLife + Lifetime))
	undo = b.failFinish()
	if _, _, err := w.liveActivities(ctx); err == nil {
		t.Fatal("a failed finish at the listing reported no error")
	}
	if held, _ := b.store.ActivityOf(ctx, d.ID); held.Token.Empty() {
		t.Fatal("the token went with a failed write")
	}
	undo()
	live, _, err := w.liveActivities(ctx)
	if held, _ := b.store.ActivityOf(ctx, d.ID); err != nil || len(live) != 0 || !held.Token.Empty() {
		t.Fatalf("the listing after the ledger works again: %v %v", live, err)
	}
}
