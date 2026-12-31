package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// fakeSource is the status the worker reads.
// pushSeqs gives the tests' push writes rising numbers.
var pushSeqs atomic.Int64

type fakeSource struct {
	mu    sync.Mutex
	st    service.Status
	reads int
}

func (f *fakeSource) Status(ctx context.Context, role service.Role, in service.StatusRequest) (service.Status, error) {
	if role != service.Owner {
		return service.Status{}, errors.New("the worker reads as the owner")
	}
	f.mu.Lock()
	f.reads++
	st := f.st
	f.mu.Unlock()
	if in.Since == st.Revision && in.Wait > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(min(in.Wait, 10*time.Millisecond)):
		}
	}
	return st, nil
}

func (f *fakeSource) PushMachine(context.Context) (string, string, error) {
	return testMachine.ID, testMachine.Name, nil
}

func (f *fakeSource) set(st service.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st = st
}

func (f *fakeSource) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// syncBuffer is a log that the worker's loop and a test may use at once.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// bench is a worker's world: a temporary ledger and state directory, a
// generated key, a fake Apple and a settable status.
type bench struct {
	t       *testing.T
	store   *task.Store
	state   string
	apns    *fakeAPNs
	src     *fakeSource
	log     *syncBuffer
	pem     []byte
	priv    *ecdsa.PrivateKey
	devices int
	// at is the time of the workers that worker makes; a test sets it,
	// and the fake Apple can move it while a request is in flight.
	clockMu sync.Mutex
	at      time.Time
}

func (b *bench) clock() time.Time {
	b.clockMu.Lock()
	defer b.clockMu.Unlock()
	if b.at.IsZero() {
		return time.Now()
	}
	return b.at
}

func (b *bench) setClock(at time.Time) {
	b.clockMu.Lock()
	defer b.clockMu.Unlock()
	b.at = at
}

// advance moves the clock, as a request that takes d does.
func (b *bench) advance(d time.Duration) time.Time {
	b.clockMu.Lock()
	defer b.clockMu.Unlock()
	b.at = b.at.Add(d)
	return b.at
}

// waitAt is the worker's next wait when the time is at.
func (b *bench) waitAt(w *Worker, at time.Time) time.Duration {
	b.setClock(at)
	return w.wait(context.Background())
}

// fresh is a migrated ledger, built once for the test process: a bench
// opens a copy, so it does not run every migration again (testenv.Template
// has the measured cost under -race).
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

func newBench(t *testing.T, withKey bool) *bench {
	t.Helper()
	dir := t.TempDir()
	fresh.Copy(t, filepath.Join(dir, "tasks.db"))
	store, err := task.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	b := &bench{t: t, store: store, state: dir, apns: newFakeAPNs(t), src: &fakeSource{}, log: &syncBuffer{}}
	b.pem, b.priv = newTestKey(t)
	if withKey {
		if _, err := ImportKey(dir, b.pem, testKeyID, testTeamID, ""); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

// worker makes a worker that has read the key, for tests that drive its
// steps themselves.
func (b *bench) worker() *Worker {
	w := New(b.store, b.src, Options{StateDir: b.state, Log: b.log, NewSender: b.apns.sender, Now: b.clock})
	w.loadKey()
	b.t.Cleanup(func() {
		if w.sender != nil {
			w.sender.Close()
		}
	})
	return w
}

// device pairs a device and registers a push token for it.
func (b *bench) device(name string) task.PushDevice {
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
	p, err := b.store.RegisterPush(ctx, d.ID, deviceToken(byte(b.devices)), task.PushProduction, pushSeqs.Add(1))
	if err != nil {
		b.t.Fatal(err)
	}
	return p
}

// run steps worker w over snapshot st at now until no row is due: the
// loop's work for one snapshot, without its clock.
func (b *bench) run(w *Worker, st service.Status, now time.Time) {
	b.t.Helper()
	ctx := context.Background()
	b.setClock(now)
	for i := 0; i < 500; i++ {
		if !w.step(ctx, st) {
			b.t.Fatalf("a step failed; log:\n%s", b.log)
		}
		at := b.clock()
		due, err := b.store.DuePushes(ctx, at, 1)
		if err != nil {
			b.t.Fatal(err)
		}
		if len(due) == 0 || at.Before(w.holdUntil) {
			return
		}
	}
	b.t.Fatal("the worker did not come to rest")
}

// rows are a device's rows as "item=state", sorted.
func (b *bench) rows(d task.PushDevice) string {
	b.t.Helper()
	list, err := b.store.Pushes(context.Background(), d.ID)
	if err != nil {
		b.t.Fatal(err)
	}
	var out []string
	for _, p := range list {
		out = append(out, p.Item+"="+p.State)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// sentTo are the cj ids of the requests for the device's token, sorted.
func (b *bench) sentTo(d task.PushDevice) string {
	b.t.Helper()
	var out []string
	for _, r := range b.apns.requests() {
		if r.Token == d.Token.Reveal() {
			c := decode(b.t, r.Payload).CJ
			out = append(out, c.Kind+":"+c.ID)
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func oneApproval(id string, since time.Time) service.Status {
	return service.Status{Revision: "r-" + id, Approvals: []service.StatusApproval{{ID: id, TaskID: "task_a", Escalated: true, OwnerOnly: true, CreatedAt: task.Stamp(since),
		Summary: private, Options: []service.StatusOption{{ID: "o", Kind: harness.OptionAllowOnce}}}}}
}

func TestEachPushRowGoesOncePerDevice(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone, tablet := b.device("phone"), b.device("tablet")
	w := b.worker()
	st := fixture()
	// A task that reported and whose end is not known is a need, and no push.
	done := &st.Repositories[0].Workspaces[0].Agents[1].Tasks[3]
	done.Unresolved = true
	if n := attention.Needs(st); done.TaskID != "task_done" || !slices.ContainsFunc(n, func(n attention.Need) bool { return n.ID == done.TaskID }) {
		t.Fatalf("no need of %+v", done)
	}
	b.run(w, st, fixtureAt)
	ids := []string{"approval:apr_always", "approval:apr_owner", "connection:K7Q-49M", "prompt:" + digest("p1"), "prompt:" + digest("p2"),
		"question:ques_escalated", "question:ques_url", "resolve:task_brief", "resolve:task_uncertain"}
	sort.Strings(ids)
	want := strings.Join(ids, " ")
	for _, d := range []task.PushDevice{phone, tablet} {
		if got := b.sentTo(d); got != want {
			t.Fatalf("%s got\n %s\nwant\n %s", d.Name, got, want)
		}
		if rows := b.rows(d); strings.Count(rows, "=sent") != 9 || strings.Count(rows, "=") != 9 {
			t.Fatalf("%s rows: %s", d.Name, rows)
		}
	}
	for _, r := range b.apns.requests() {
		for _, not := range []string{"apr_agent", "apr_agent_always", "ques_form", "task_noreport", "task_failed", "task_done", private} {
			if strings.Contains(string(r.Payload), not) {
				t.Fatalf("a row that is not a push row was sent: %s", r.Payload)
			}
		}
	}
	for i := 0; i < 3; i++ {
		b.run(w, st, fixtureAt.Add(time.Duration(i)*time.Minute))
	}
	if n := len(b.apns.requests()); n != 18 {
		t.Fatalf("%d requests after more reads, want 18", n)
	}
	if h := w.Health(); h.State != service.PushReady || h.KeyID != testKeyID || h.LastSentAt == "" || h.LastError != "" {
		t.Fatalf("health = %+v", h)
	}
}

func TestGrace(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone := b.device("phone")
	w := b.worker()
	start := fixtureAt
	both := oneApproval("apr_settled", start)
	both.Approvals = append(both.Approvals, oneApproval("apr_stays", start.Add(5*time.Second)).Approvals...)
	b.run(w, both, start.Add(10*time.Second))
	if rows := b.rows(phone); rows != "" {
		t.Fatalf("a row before the grace: %s", rows)
	}
	// The next wake is the end of the first grace, not the long poll.
	if wait := b.waitAt(w, start.Add(10*time.Second)); wait != 10*time.Second {
		t.Fatalf("wait %s, want 10s", wait)
	}
	// The first is settled at the Mac at 15 s: it never sends.
	stays := oneApproval("apr_stays", start.Add(5*time.Second))
	b.run(w, stays, start.Add(15*time.Second))
	b.run(w, stays, start.Add(24*time.Second))
	if rows := b.rows(phone); rows != "" {
		t.Fatalf("a row before its grace: %s", rows)
	}
	b.run(w, stays, start.Add(25*time.Second))
	if got := b.sentTo(phone); got != "approval:apr_stays" {
		t.Fatalf("sent %q", got)
	}
	// An item without a readable time waits for the grace from when the
	// worker first saw it.
	odd := oneApproval("apr_odd", start)
	odd.Approvals[0].CreatedAt = "soon"
	b.run(w, odd, start.Add(time.Minute))
	b.run(w, odd, start.Add(time.Minute+19*time.Second))
	if got := b.sentTo(phone); got != "approval:apr_stays" {
		t.Fatalf("an item without a time skipped the grace: %q", got)
	}
	b.run(w, odd, start.Add(time.Minute+20*time.Second))
	if got := b.sentTo(phone); got != "approval:apr_odd approval:apr_stays" {
		t.Fatalf("sent %q", got)
	}
}

func TestRestartNeitherRepeatsNorBaselines(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone := b.device("phone")
	ctx := context.Background()
	b.run(b.worker(), oneApproval("apr_1", fixtureAt.Add(-time.Minute)), fixtureAt)
	if got := b.sentTo(phone); got != "approval:apr_1" {
		t.Fatalf("sent %q", got)
	}
	// While no worker ran, a second item began to wait.
	st := oneApproval("apr_1", fixtureAt.Add(-time.Minute))
	st.Approvals = append(st.Approvals, oneApproval("apr_2", fixtureAt.Add(-time.Minute)).Approvals...)
	restarted := b.worker()
	b.run(restarted, st, fixtureAt.Add(time.Minute))
	b.run(restarted, st, fixtureAt.Add(2*time.Minute))
	if got := b.sentTo(phone); got != "approval:apr_1 approval:apr_2" {
		t.Fatalf("after a restart: %q", got)
	}
	// A new token for the device does not send its items again.
	if _, err := b.store.RegisterPush(ctx, phone.ID, deviceToken(9), task.PushProduction, pushSeqs.Add(1)); err != nil {
		t.Fatal(err)
	}
	b.run(b.worker(), st, fixtureAt.Add(3*time.Minute))
	if n := len(b.apns.requests()); n != 2 {
		t.Fatalf("%d requests after a new token, want 2", n)
	}
}

func TestRetryExpireAndSettle(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone := b.device("phone")
	w := b.worker()
	ctx := context.Background()
	b.apns.answers(func(n int, _ sent) (int, string) {
		if n <= 2 {
			return http.StatusServiceUnavailable, "ServiceUnavailable"
		}
		return http.StatusOK, ""
	})
	st := oneApproval("apr_1", fixtureAt.Add(-time.Minute))
	at := fixtureAt
	b.run(w, st, at)
	row := func() task.Push {
		t.Helper()
		list, err := b.store.Pushes(ctx, phone.ID)
		if err != nil || len(list) == 0 {
			t.Fatal(list, err)
		}
		return list[0]
	}
	if r := row(); r.State != task.PushQueued || r.Attempts != 1 || r.Status != 503 || r.Reason != "ServiceUnavailable" || r.NextAt != task.Stamp(at.Add(time.Second)) {
		t.Fatalf("after one try: %+v", r)
	}
	if wait := b.waitAt(w, at); wait != time.Second {
		t.Fatalf("wait %s, want 1s", wait)
	}
	b.run(w, st, at.Add(500*time.Millisecond))
	if n := len(b.apns.requests()); n != 1 {
		t.Fatalf("a try before its time: %d requests", n)
	}
	b.run(w, st, at.Add(time.Second))
	if r := row(); r.State != task.PushQueued || r.Attempts != 2 || r.NextAt != task.Stamp(at.Add(3*time.Second)) {
		t.Fatalf("after two tries: %+v", r)
	}
	b.run(w, st, at.Add(3*time.Second))
	if r := row(); r.State != task.PushSent || r.Attempts != 3 || r.Status != 200 || r.APNsID == "" || r.Reason != "" {
		t.Fatalf("after the third try: %+v", r)
	}
	for attempts, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 5: 16 * time.Second, 9: 256 * time.Second, 10: 5 * time.Minute, 40: 5 * time.Minute} {
		if got := backoff(attempts); got != want {
			t.Fatalf("backoff(%d) = %s, want %s", attempts, got, want)
		}
	}

	// A row whose item stops waiting before a try is settled, not sent.
	b.apns.answers(func(int, sent) (int, string) { return http.StatusServiceUnavailable, "" })
	b.run(w, oneApproval("apr_2", at), at.Add(time.Minute))
	b.run(w, service.Status{Revision: "empty"}, at.Add(2*time.Minute))
	// A row that no try passed within an hour expires.
	b.run(w, oneApproval("apr_3", at), at.Add(3*time.Minute))
	before := len(b.apns.requests())
	b.run(w, oneApproval("apr_3", at), at.Add(3*time.Minute+Lifetime+time.Second))
	if n := len(b.apns.requests()); n != before {
		t.Fatalf("an expired row was sent")
	}
	if rows := b.rows(phone); rows != "approval:apr_1=sent approval:apr_2=settled approval:apr_3=expired" {
		t.Fatalf("rows: %s", rows)
	}
	if h := w.Health(); !strings.Contains(h.LastError, "Apple answered 503") || h.LastErrorAt == "" {
		t.Fatalf("health = %+v", h)
	}
}

func TestEndedTokenIsDeleted(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone, tablet := b.device("phone"), b.device("tablet")
	w := b.worker()
	ctx := context.Background()
	b.apns.answers(func(_ int, s sent) (int, string) {
		if s.Token == phone.Token.Reveal() {
			return http.StatusGone, "Unregistered"
		}
		return http.StatusOK, ""
	})
	st := oneApproval("apr_1", fixtureAt.Add(-time.Minute))
	st.Approvals = append(st.Approvals, oneApproval("apr_2", fixtureAt.Add(-time.Minute)).Approvals...)
	b.run(w, st, fixtureAt)
	if got, err := b.store.PushOf(ctx, phone.ID); err != nil || !got.Token.Empty() {
		t.Fatalf("the ended token stayed: %+v %v", got, err)
	}
	if got, err := b.store.PushOf(ctx, tablet.ID); err != nil || !got.Token.Equal(tablet.Token) {
		t.Fatalf("another device's token went: %+v %v", got, err)
	}
	b.run(w, st, fixtureAt.Add(time.Minute))
	// One try told Apple's answer; the device's other row is settled
	// without a send.
	if rows := b.rows(phone); rows != "approval:apr_1=failed approval:apr_2=settled" {
		t.Fatalf("phone rows: %s", rows)
	}
	if rows := b.rows(tablet); rows != "approval:apr_1=sent approval:apr_2=sent" {
		t.Fatalf("tablet rows: %s", rows)
	}
	if n := len(b.apns.requests()); n != 3 {
		t.Fatalf("%d requests, want 3", n)
	}
	if !strings.Contains(b.log.String(), "Apple answered 410 Unregistered; the token was deleted") {
		t.Fatalf("log: %s", b.log)
	}
}

func TestRefusedKeyHoldsTheRows(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone := b.device("phone")
	w := b.worker()
	b.apns.answers(func(int, sent) (int, string) { return http.StatusForbidden, "InvalidProviderToken" })
	st := oneApproval("apr_1", fixtureAt.Add(-time.Minute))
	st.Approvals = append(st.Approvals, oneApproval("apr_2", fixtureAt.Add(-time.Minute)).Approvals...)
	b.run(w, st, fixtureAt)
	if h := w.Health(); h.State != service.PushKeyRefused || h.Reason != "InvalidProviderToken" || h.KeyID != testKeyID {
		t.Fatalf("health = %+v", h)
	}
	b.run(w, st, fixtureAt.Add(time.Minute))
	if n := len(b.apns.requests()); n != 1 {
		t.Fatalf("%d requests while the key is refused, want 1", n)
	}
	if rows := b.rows(phone); rows != "approval:apr_1=queued approval:apr_2=queued" {
		t.Fatalf("rows: %s", rows)
	}
	// While held, the due rows do not make the loop spin: it waits as
	// long as a status read may.
	if wait := b.waitAt(w, fixtureAt.Add(time.Minute)); wait != service.MaxStatusWait {
		t.Fatalf("wait %s while held, want %s", wait, service.MaxStatusWait)
	}
	// The owner imports a key again: the worker reads it and sends.
	b.apns.answers(nil)
	if _, err := ImportKey(b.state, b.pem, testKeyID, testTeamID, ""); err != nil {
		t.Fatal(err)
	}
	w.loadKey()
	b.run(w, st, fixtureAt.Add(2*time.Minute))
	if rows := b.rows(phone); rows != "approval:apr_1=sent approval:apr_2=sent" {
		t.Fatalf("rows after the import: %s", rows)
	}
	if h := w.Health(); h.State != service.PushReady || h.Reason != "" {
		t.Fatalf("health = %+v", h)
	}
}

func TestReplyToTheSendingDevice(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone, tablet := b.device("phone"), b.device("tablet")
	ctx := context.Background()
	if _, err := b.store.RegisterWaiter(ctx, "claude:s1", "w1", &task.AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: "s1"}); err != nil {
		t.Fatal(err)
	}
	agents, err := b.store.AgentsOf(ctx, "claude:s1")
	if err != nil || len(agents) != 1 {
		t.Fatal(agents, err)
	}
	handle := agents[0].Handle
	in, _, err := b.store.RecordInput(ctx, task.OwnerInput{Key: "k1", To: handle, Text: private + " my message", DeviceID: phone.ID})
	if err != nil {
		t.Fatal(err)
	}
	w := b.worker()
	session := func(status string, lastActive time.Time) service.Status {
		a := service.StatusAgent{Handle: handle, RecordedName: named("General", task.NameUser), Kind: task.KindSession, Status: status, LastActive: lastActive.UTC().Format(time.RFC3339)}
		return service.Status{Revision: status + lastActive.String(), Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: []service.StatusAgent{a}}}}}}
	}
	now := time.Now()
	// Recorded, not delivered: an idle session is no reply.
	b.run(w, session(task.StatusIdle, now.Add(time.Hour)), now)
	for _, ok := range []func() (bool, error){
		func() (bool, error) { return b.store.ClaimInput(ctx, in.ID) },
		func() (bool, error) { return b.store.SettleInput(ctx, in.ID, task.InputDelivered, "") },
	} {
		if moved, err := ok(); err != nil || !moved {
			t.Fatal(moved, err)
		}
	}
	delivered, err := b.store.InputByID(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	at, _ := time.Parse(time.RFC3339Nano, delivered.UpdatedAt)
	// Idle since before the delivery: the turn has not started.
	b.run(w, session(task.StatusIdle, at.Add(-time.Minute)), now)
	// Working: the turn runs.
	b.run(w, session(task.StatusWorking, at.Add(2*time.Second)), now)
	// Waiting on its user is not a reply either.
	b.run(w, session(task.StatusWaitingOnUser, at.Add(2*time.Second)), now)
	if n := len(b.apns.requests()); n != 0 {
		t.Fatalf("%d requests before the reply", n)
	}
	replied := session(task.StatusIdle, at.Add(3*time.Second))
	b.run(w, replied, now)
	b.run(w, replied, now.Add(time.Minute))
	// The session works again: the row was sent and stays so.
	b.run(w, session(task.StatusWorking, at.Add(time.Hour)), now.Add(2*time.Minute))
	b.run(w, session(task.StatusIdle, at.Add(2*time.Hour)), now.Add(3*time.Minute))
	if got := b.sentTo(phone); got != "reply:"+in.ID {
		t.Fatalf("phone got %q", got)
	}
	if got := b.sentTo(tablet); got != "" {
		t.Fatalf("another device got %q", got)
	}
	r := b.apns.requests()[0]
	d := decode(t, r.Payload)
	if d.APS.Alert.Title != "General" || d.APS.Alert.Body != "Replied · mac-mini" || d.APS.Level != "active" || d.CJ.Handle != handle || strings.Contains(string(r.Payload), private) {
		t.Fatalf("payload: %s", r.Payload)
	}
	if r.Header.Get("apns-collapse-id") != "reply:"+in.ID {
		t.Fatalf("collapse id %q", r.Header.Get("apns-collapse-id"))
	}
}

func TestHourlyBudget(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone := b.device("phone")
	w := b.worker()
	st := service.Status{Revision: "many"}
	for i := 0; i < MaxPerHour+3; i++ {
		// The ids run against the wait: apr_32 has waited longest. An id
		// is no order.
		one := oneApproval(fmt.Sprintf("apr_%02d", i), fixtureAt.Add(-time.Hour-time.Duration(i)*time.Second))
		st.Approvals = append(st.Approvals, one.Approvals...)
	}
	b.run(w, st, fixtureAt)
	rows := b.rows(phone)
	if strings.Count(rows, "=sent") != MaxPerHour+1 || strings.Count(rows, "=dropped") != 3 {
		t.Fatalf("rows: %s", rows)
	}
	for _, newest := range []string{"apr_00=dropped", "apr_01=dropped", "apr_02=dropped"} {
		if !strings.Contains(rows, newest) {
			t.Fatalf("the oldest were dropped: %s", rows)
		}
	}
	var summaries []decoded
	for _, r := range b.apns.requests() {
		if d := decode(t, r.Payload); d.CJ.Kind == KindSummary {
			summaries = append(summaries, d)
		}
	}
	if len(summaries) != 1 || summaries[0].APS.Alert.Body != "3 more wait · mac-mini" || summaries[0].APS.Alert.Title != "Cuejack" ||
		summaries[0].CJ.ID != fixtureAt.UTC().Format("2006-01-02T15") {
		t.Fatalf("summaries: %+v", summaries)
	}
	if n := len(b.apns.requests()); n != MaxPerHour+1 {
		t.Fatalf("%d requests, want %d", n, MaxPerHour+1)
	}
}

// Thirty rows that Apple refuses with 503 and takes near the end of
// their hour, then thirty new items, also for a restarted worker.
func TestHourlyBudgetCountsSends(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone := b.device("phone")
	w := b.worker()
	batch := func(prefix string, since time.Time) service.Status {
		st := service.Status{Revision: prefix}
		for i := 0; i < MaxPerHour; i++ {
			st.Approvals = append(st.Approvals, oneApproval(fmt.Sprintf("%s_%02d", prefix, i), since).Approvals...)
		}
		return st
	}
	t0 := fixtureAt
	first := batch("first", t0.Add(-time.Minute))
	b.apns.answers(func(int, sent) (int, string) { return http.StatusServiceUnavailable, "ServiceUnavailable" })
	b.run(w, first, t0)
	if n := len(b.apns.requests()); n != MaxPerHour {
		t.Fatalf("%d tries at the start, want %d", n, MaxPerHour)
	}
	// Apple takes all thirty 3590 s later: tries used no budget.
	b.apns.answers(nil)
	b.run(w, first, t0.Add(3590*time.Second))
	if rows := b.rows(phone); strings.Count(rows, "=sent") != MaxPerHour {
		t.Fatalf("rows after the retries: %s", rows)
	}
	accepted := len(b.apns.requests())
	// Thirty new items 31 s later, when the first rows' creation is more
	// than an hour old: the budget is used, so none is sent.
	second := batch("second", t0.Add(3600*time.Second))
	at := t0.Add(3621 * time.Second)
	b.run(w, second, at)
	b.run(b.worker(), second, at.Add(time.Second)) // a restart keeps the count
	rows := b.rows(phone)
	if strings.Count(rows, "second_")-strings.Count(rows, "=dropped") != 0 || strings.Count(rows, "=dropped") != MaxPerHour {
		t.Fatalf("rows after the second batch: %s", rows)
	}
	alerts := 0
	for _, r := range b.apns.requests()[accepted:] {
		if decode(t, r.Payload).CJ.Kind != KindSummary {
			alerts++
		}
	}
	if alerts != 0 {
		t.Fatalf("%d alerts over the budget were sent", alerts)
	}
	// An hour after Apple took the first thirty, the budget is free.
	third := oneApproval("third", t0.Add(time.Hour))
	b.run(b.worker(), third, t0.Add(3590*time.Second+time.Hour+time.Second))
	if got := b.sentTo(phone); !strings.Contains(got, "approval:third") {
		t.Fatalf("after the hour: %s", got)
	}
}

func TestLoopIdlesUntilAKeyAndADevice(t *testing.T) {
	t.Parallel()
	b := newBench(t, false)
	b.src.set(oneApproval("apr_1", time.Now().Add(-time.Minute)))
	w := New(b.store, b.src, Options{StateDir: b.state, Log: b.log, NewSender: b.apns.sender, Grace: 10 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.Run(ctx) }()
	defer func() { cancel(); <-done }()
	eventually := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: never; log:\n%s", what, b.log)
			}
		}
	}
	eventually("no key", func() bool { return w.Health().State == service.PushNoKey })
	phone := b.device("phone")
	w.Kick()
	time.Sleep(50 * time.Millisecond)
	if n := b.src.count(); n != 0 {
		t.Fatalf("%d status reads without a key", n)
	}
	if _, err := ImportKey(b.state, b.pem, testKeyID, testTeamID, ""); err != nil {
		t.Fatal(err)
	}
	w.Reload()
	eventually("the push", func() bool { return b.sentTo(phone) == "approval:apr_1" })
	if h := w.Health(); h.State != service.PushReady || h.Devices != 1 {
		t.Fatalf("health = %+v", h)
	}
	// The device unregisters: the loop stops reading the status.
	if _, err := b.store.UnregisterPush(context.Background(), phone.ID, pushSeqs.Add(1)); err != nil {
		t.Fatal(err)
	}
	eventually("no device", func() bool { return w.Health().Devices == 0 })
	time.Sleep(30 * time.Millisecond)
	reads := b.src.count()
	time.Sleep(60 * time.Millisecond)
	if n := b.src.count(); n != reads {
		t.Fatalf("the loop reads the status without a device: %d then %d", reads, n)
	}
}

func TestNoSecretInLogsHealthOrRows(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone, tablet := b.device("phone"), b.device("tablet")
	w := b.worker()
	ctx := context.Background()
	answers := []struct {
		status int
		reason string
	}{{403, "InvalidProviderToken"}, {403, "ExpiredProviderToken"}, {400, "BadDeviceToken"}, {410, "Unregistered"}, {429, "TooManyRequests"},
		{500, "InternalServerError"}, {400, "see bearer " + strings.Repeat("x", 80)},
		// An answer that reflects a device token as its reason and its id:
		// the retry row, the log and the health keep neither.
		{503, phone.Token.Reveal()}, {200, ""}}
	b.apns.id = tablet.Token.Reveal()
	var outputs []string
	collect := func() {
		raw, _ := json.Marshal(w.Health())
		outputs = append(outputs, string(raw), fmt.Sprintf("%+v %#v", w.Health(), w.Health()), fmt.Sprintf("%+v", w.sender), fmt.Sprintf("%#v", w.opt))
		for _, d := range []task.PushDevice{phone, tablet} {
			list, err := b.store.Pushes(ctx, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			outputs = append(outputs, fmt.Sprintf("%+v", list))
		}
	}
	at := fixtureAt
	for i, a := range answers {
		b.apns.answers(func(int, sent) (int, string) { return a.status, a.reason })
		w.holdUntil = time.Time{}
		at = at.Add(6 * time.Minute)
		// A new item for each answer: a row takes one final answer.
		b.run(w, oneApproval(fmt.Sprintf("apr_%d", i), at.Add(-time.Minute)), at)
		collect()
		// The tokens may have gone with Apple's answer: register again.
		for n, d := range []task.PushDevice{phone, tablet} {
			if _, err := b.store.RegisterPush(ctx, d.ID, deviceToken(byte(n+1)), task.PushProduction, pushSeqs.Add(1)); err != nil {
				t.Fatal(i, err)
			}
		}
	}
	// No answer at all, then a key file that fails its checks.
	w.sender.hosts = map[string]string{task.PushProduction: "https://127.0.0.1:1"}
	more := oneApproval("apr_more", at)
	b.run(w, more, at.Add(time.Minute))
	collect()
	if err := os.Chmod(filepath.Join(b.state, KeyDir, keyFile), 0o644); err != nil {
		t.Fatal(err)
	}
	w.loadKey()
	collect()
	if h := w.Health(); h.State != service.PushKeyUnreadable || h.Reason == "" {
		t.Fatalf("health = %+v", h)
	}
	outputs = append(outputs, b.log.String())

	hidden := append(secrets(t, b.pem, b.priv), phone.Token.Reveal(), tablet.Token.Reveal(), "eyJ", "bearer ")
	requests := b.apns.requests()
	if len(requests) < len(answers) {
		t.Fatalf("%d requests", len(requests))
	}
	for _, r := range requests {
		hidden = append(hidden, r.Bearer, strings.Split(r.Bearer, ".")[2])
	}
	for _, out := range outputs {
		for _, h := range hidden {
			if strings.Contains(out, h) {
				t.Fatalf("%q is in an output:\n%s", h, out)
			}
		}
	}
	if !strings.Contains(b.log.String(), "Apple answered 403 InvalidProviderToken") {
		t.Fatalf("the log says what Apple answered: %s", b.log)
	}
}

// loop runs worker w's real loop until the test ends.
func (b *bench) loop(w *Worker) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.Run(ctx) }()
	b.t.Cleanup(func() { cancel(); <-done })
}

// twoApprovals is a status with two owner approvals that have waited.
func twoApprovals() service.Status {
	st := oneApproval("apr_1", time.Now().Add(-time.Minute))
	st.Approvals = append(st.Approvals, oneApproval("apr_2", time.Now().Add(-time.Minute)).Approvals...)
	st.Revision = "two"
	return st
}

// A device is revoked, unregistered or given a new token while a send
// is in flight.
func TestNextSendSeesTheDeviceAsItIsNow(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		during   func(b *bench, d task.PushDevice)
		requests int
		rows     string
		newToken bool
	}{
		"no change": {func(*bench, task.PushDevice) {}, 2, "approval:apr_1=sent approval:apr_2=sent", false},
		"revoke": {func(b *bench, d task.PushDevice) {
			if _, err := b.store.RevokeDevice(context.Background(), d.ID); err != nil {
				b.t.Error(err)
			}
		}, 1, "approval:apr_1=sent approval:apr_2=queued", false},
		"unregister": {func(b *bench, d task.PushDevice) {
			if _, err := b.store.UnregisterPush(context.Background(), d.ID, pushSeqs.Add(1)); err != nil {
				b.t.Error(err)
			}
		}, 1, "approval:apr_1=sent approval:apr_2=queued", false},
		"a new token": {func(b *bench, d task.PushDevice) {
			if _, err := b.store.RegisterPush(context.Background(), d.ID, deviceToken(9), task.PushSandbox, pushSeqs.Add(1)); err != nil {
				b.t.Error(err)
			}
		}, 2, "approval:apr_1=sent approval:apr_2=sent", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBench(t, true)
			phone := b.device("phone")
			b.src.set(twoApprovals())
			b.apns.during = func(n int, _ sent) {
				if n == 1 {
					c.during(b, phone)
				}
			}
			w := New(b.store, b.src, Options{StateDir: b.state, Log: b.log, NewSender: b.apns.sender})
			b.loop(w)
			// A device that takes no pushes leaves the loop idle: its
			// queued row stays, and nothing sends it.
			testenv.Eventually(t, "the rows to end", 20*time.Second, func() bool {
				return b.rows(phone) == c.rows && (c.requests == 2 || w.Health().Devices == 0)
			})
			got := b.apns.requests()
			if len(got) != c.requests {
				t.Fatalf("%d requests, want %d", len(got), c.requests)
			}
			if got[0].Token != phone.Token.Reveal() {
				t.Fatal("the first request used another token")
			}
			if c.newToken && got[1].Token != deviceToken(9).Reveal() {
				t.Fatal("the second request used the replaced token")
			}
		})
	}
}

// The item is settled while another send is in flight.
func TestNextSendSeesTheStatusAsItIsNow(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone := b.device("phone")
	b.src.set(twoApprovals())
	b.apns.during = func(n int, _ sent) {
		if n == 1 {
			// The owner settles the second approval at the Mac.
			first := oneApproval("apr_1", time.Now().Add(-time.Minute))
			first.Revision = "one"
			b.src.set(first)
		}
	}
	w := New(b.store, b.src, Options{StateDir: b.state, Log: b.log, NewSender: b.apns.sender})
	b.loop(w)
	testenv.Eventually(t, "the rows to end", 20*time.Second, func() bool {
		return b.rows(phone) == "approval:apr_1=sent approval:apr_2=settled"
	})
	if got := b.sentTo(phone); got != "approval:apr_1" {
		t.Fatalf("sent %q", got)
	}
}

// The reload is asked while a send is in flight.
func TestReloadSaysWhetherTheKeyWasRead(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone := b.device("phone")
	b.src.set(oneApproval("apr_1", time.Now().Add(-time.Minute)))
	hold := make(chan struct{})
	b.apns.mu.Lock()
	b.apns.hold = hold
	b.apns.mu.Unlock()
	w := New(b.store, b.src, Options{StateDir: b.state, Log: b.log, NewSender: b.apns.sender, ReloadWait: 50 * time.Millisecond})
	b.loop(w)
	testenv.Eventually(t, "the send to start", 20*time.Second, func() bool { return len(b.apns.requests()) == 1 })
	other, _ := newTestKey(t)
	if _, err := ImportKey(b.state, other, "ZZZ999ZZZ9", testTeamID, ""); err != nil {
		t.Fatal(err)
	}
	if w.Reload() {
		t.Fatal("a reload during a send said that the key was read")
	}
	if h := w.Health(); h.KeyID != testKeyID {
		t.Fatalf("health during the send = %+v", h)
	}
	close(hold)
	testenv.Eventually(t, "the new key", 20*time.Second, func() bool { return w.Health().KeyID == "ZZZ999ZZZ9" })
	// An idle loop reads the file within the reload's wait. This test's
	// wait is short, so under load one call may still say "not yet": a
	// later call says yes, and no clock decides the test.
	testenv.Eventually(t, "a reload that the idle loop took", 20*time.Second, w.Reload)
	if h := w.Health(); h.KeyID != "ZZZ999ZZZ9" || h.State != service.PushReady {
		t.Fatalf("health after the reload = %+v", h)
	}
	if got := b.sentTo(phone); got != "approval:apr_1" {
		t.Fatalf("sent %q", got)
	}
}

// Every verb, as a value and as a pointer, and JSON.
func TestSecretCarriersNeverFormatTheirSecret(t *testing.T) {
	t.Parallel()
	key, pemBytes, priv := mustKey(t)
	apns := newFakeAPNs(t)
	s := apns.sender(key)
	token := deviceToken(3)
	req := testRequest()
	req.Token = token
	if res := s.Send(context.Background(), req); res.Outcome != Sent {
		t.Fatal(res)
	}
	bearer := apns.requests()[0].Bearer
	device := task.PushDevice{ID: "dev_1", Name: "phone", Token: token, Env: task.PushProduction}
	registration := service.PushRegistration{Token: token, Environment: task.PushProduction}
	var decodedRegistration service.PushRegistration
	if err := json.Unmarshal([]byte(`{"token":"`+token.Reveal()+`","environment":"production"}`), &decodedRegistration); err != nil ||
		!decodedRegistration.Token.Equal(token) {
		t.Fatalf("a registration decodes its token: %v", err)
	}
	type holder struct {
		Sender *Sender
		sender *Sender
		Token  redact.Secret
		token  redact.Secret
		Device task.PushDevice
	}
	h := holder{s, s, token, token, device}
	// The Sender by value, without a copy that vet refuses.
	senderValue := reflect.ValueOf(s).Elem().Interface()
	carriers := []any{s, senderValue, req, &req, device, &device, registration, &registration, decodedRegistration, token, &token,
		h, &h, []redact.Secret{token}, map[string]redact.Secret{"t": token}, s.bearer, &s.bearer}
	hidden := append(secrets(t, pemBytes, priv), token.Reveal(), bearer, strings.Split(bearer, ".")[0], strings.Split(bearer, ".")[2])
	for _, c := range carriers {
		outputs := []string{fmt.Sprint(c), fmt.Sprintln(c)}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%T %v", "%10v", "%-80s"} {
			outputs = append(outputs, fmt.Sprintf(verb, c), fmt.Errorf("wrapped: "+strings.Replace(verb, "%T ", "", 1), c).Error())
		}
		if raw, err := json.Marshal(c); err == nil {
			outputs = append(outputs, string(raw))
		}
		for _, out := range outputs {
			for _, secret := range hidden {
				if strings.Contains(out, secret) {
					t.Fatalf("%T shows a secret: %q", c, out)
				}
			}
		}
	}
	if got := fmt.Sprintf("%v %s", token, registration.Token); got != "[secret] [secret]" {
		t.Fatalf("a secret shows as %q", got)
	}
}

// Apple takes a request ten minutes after its step began.
func TestOutcomeTimeIsTheAnswersTime(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone := b.device("phone")
	w := b.worker()
	ctx := context.Background()
	t0 := fixtureAt
	// The slow one: its step begins at t0, Apple answers at t0+10m.
	var slow time.Duration
	b.apns.during = func(int, sent) {
		if slow > 0 {
			b.advance(slow)
		}
	}
	slow = 10 * time.Minute
	b.run(w, oneApproval("slow", t0.Add(-time.Minute)), t0)
	slow = 0
	rows, err := b.store.Pushes(ctx, phone.ID)
	if err != nil || len(rows) != 1 || rows[0].State != task.PushSent || rows[0].UpdatedAt != task.Stamp(t0.Add(10*time.Minute)) {
		t.Fatalf("the slow row = %+v %v; its sent time is the answer's", rows, err)
	}
	if h := w.Health(); h.LastSentAt != task.Stamp(t0.Add(10*time.Minute)) {
		t.Fatalf("last sent %s", h.LastSentAt)
	}
	// 29 more at t0+30m.
	others := service.Status{Revision: "others"}
	for i := 0; i < MaxPerHour-1; i++ {
		others.Approvals = append(others.Approvals, oneApproval(fmt.Sprintf("other_%02d", i), t0).Approvals...)
	}
	b.run(w, others, t0.Add(30*time.Minute))
	// At t0+1h5m the window begins at t0+5m: after the slow step began,
	// before Apple took it. It holds 30 accepted alerts, so the next one
	// is over the budget.
	at := t0.Add(65 * time.Minute)
	before := len(b.apns.requests())
	b.run(w, oneApproval("next", at.Add(-time.Minute)), at)
	if n, err := b.store.SentPushes(ctx, phone.ID, KindSummary, at.Add(-time.Hour)); err != nil || n != MaxPerHour {
		t.Fatalf("%d accepted in the window, want %d (%v)", n, MaxPerHour, err)
	}
	for _, r := range b.apns.requests()[before:] {
		if d := decode(t, r.Payload); d.CJ.Kind != KindSummary {
			t.Fatalf("a 31st alert was sent in the window: %s", r.Payload)
		}
	}
	if rows := b.rows(phone); !strings.Contains(rows, "approval:next=dropped") {
		t.Fatalf("rows: %s", rows)
	}

	// A retry waits from the answer, not from the step.
	later := t0.Add(3 * time.Hour)
	b.apns.answers(func(int, sent) (int, string) { return http.StatusServiceUnavailable, "ServiceUnavailable" })
	slow = 30 * time.Second
	b.run(w, oneApproval("retry", later.Add(-time.Minute)), later)
	slow = 0
	for _, r := range mustRows(t, b, phone) {
		if r.Item == "approval:retry" && (r.State != task.PushQueued || r.NextAt != task.Stamp(later.Add(31*time.Second)) || r.UpdatedAt != task.Stamp(later.Add(30*time.Second))) {
			t.Fatalf("the retry row = %+v; it waits 1 s from the answer", r)
		}
	}
	if h := w.Health(); h.LastErrorAt != task.Stamp(later.Add(30*time.Second)) {
		t.Fatalf("last error at %s", h.LastErrorAt)
	}
	// A refused key's hold starts at the answer.
	hold := t0.Add(5 * time.Hour)
	b.apns.answers(func(int, sent) (int, string) { return http.StatusForbidden, "InvalidProviderToken" })
	slow = 2 * time.Minute
	b.run(w, oneApproval("held", hold.Add(-time.Minute)), hold)
	slow = 0
	if !w.holdUntil.Equal(hold.Add(2*time.Minute + maxBackoff)) {
		t.Fatalf("the hold ends at %s, want %s", w.holdUntil, hold.Add(2*time.Minute+maxBackoff))
	}
}

func mustRows(t *testing.T, b *bench, d task.PushDevice) []task.Push {
	t.Helper()
	rows, err := b.store.Pushes(context.Background(), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// A read is under way when the reload is asked. The import keeps the
// key id and changes the key and the topic, so no id tells them apart.
func TestReloadIsNotAcknowledgedByAnOlderRead(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	b.device("phone")
	entered, release := make(chan string, 4), make(chan struct{})
	w := New(b.store, b.src, Options{StateDir: b.state, Log: b.log, ReloadWait: testenv.Scale(60 * time.Second), NewSender: func(key *Key) *Sender {
		// The file is read and parsed; the load has not ended.
		select {
		case entered <- key.Topic():
		case <-release:
		}
		<-release
		return b.apns.sender(key)
	}})
	b.loop(w)
	// A failure must not leave the loop held: this runs before the
	// loop's own cleanup.
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	if topic := <-entered; topic != DefaultTopic {
		t.Fatalf("the first read has topic %q", topic)
	}
	other, _ := newTestKey(t)
	if _, err := ImportKey(b.state, other, testKeyID, testTeamID, "dev.example.second"); err != nil {
		t.Fatal(err)
	}
	acknowledged := make(chan bool, 1)
	asked := w.reloads.Load()
	go func() { acknowledged <- w.Reload() }()
	testenv.Eventually(t, "the reload to be asked", 20*time.Second, func() bool { return w.reloads.Load() > asked })
	// The older read ends. It serves the requests made before it began,
	// not this one: the loop reads again.
	release <- struct{}{}
	topic := <-entered
	// The second read has begun, so the older one has ended and recorded
	// what it served: less than this request. That number is what Reload
	// compares, so the check needs no wait.
	if served := w.loaded.Load(); served > asked {
		t.Fatalf("the older read acknowledged request %d: it served up to %d", asked+1, served)
	}
	select {
	case got := <-acknowledged:
		t.Fatalf("the older read acknowledged the reload (%v)", got)
	default:
	}
	if topic != "dev.example.second" {
		t.Fatalf("the second read has topic %q", topic)
	}
	release <- struct{}{}
	if !<-acknowledged {
		t.Fatal("the read that began after the reload did not acknowledge it")
	}
	if h := w.Health(); h.KeyID != testKeyID || h.State != service.PushReady {
		t.Fatalf("health = %+v", h)
	}
	free()
}

// A pending approval whose row was settled while a live agent could
// answer it (its first try failed) is queued again when it needs the owner
// again: the agent is lost again, or escalates. A sent row stays sent.
func TestSuppressedApprovalIsQueuedAgain(t *testing.T) {
	t.Parallel()
	approval := func(answers, escalated bool) service.Status {
		a := service.StatusApproval{ID: "apr_review", TaskID: "task_review", Summary: private, CreatedAt: task.Stamp(fixtureAt),
			AgentAnswers: answers, Escalated: escalated, OwnerOnly: escalated,
			Options: []service.StatusOption{{ID: "yes", Kind: harness.OptionAllowOnce}, {ID: "no", Kind: harness.OptionRejectOnce}, {ID: "always", Kind: harness.OptionAllowAlways}}}
		return service.Status{Revision: fmt.Sprint("r-", answers, escalated), Approvals: []service.StatusApproval{a}}
	}
	for _, tc := range []string{"still_lost", "returns_then_lost", "returns_then_escalated"} {
		t.Run(tc, func(t *testing.T) {
			b := newBench(t, true)
			phone := b.device("phone")
			w := b.worker()
			b.apns.answers(func(n int, _ sent) (int, string) {
				if n == 1 {
					return 503, "ServiceUnavailable"
				}
				return 200, ""
			})
			at := fixtureAt.Add(time.Minute)
			b.run(w, approval(false, false), at)
			b.run(w, approval(tc != "still_lost", false), at.Add(2*time.Second))
			last := approval(false, tc == "returns_then_escalated")
			b.run(w, last, at.Add(10*time.Second))
			b.run(b.worker(), last, at.Add(40*time.Second))
			if rows := b.rows(phone); rows != "approval:apr_review=sent" {
				t.Fatalf("rows %q, %d requests", rows, len(b.apns.requests()))
			}
			b.run(b.worker(), approval(true, false), at.Add(50*time.Second))
			b.run(b.worker(), last, at.Add(80*time.Second))
			if rows, n := b.rows(phone), len(b.apns.requests()); rows != "approval:apr_review=sent" || n != 2 {
				t.Fatalf("after the send: rows %q, %d requests", rows, n)
			}
		})
	}
}

// idleSessions is a pull plugin whose sessions are idle: a live
// originator.
type idleSessions struct{}

func (idleSessions) Name() string                       { return "idle" }
func (idleSessions) Kind() harness.Kind                 { return harness.Pull }
func (idleSessions) CheckAddress(json.RawMessage) error { return errors.New("no address") }
func (idleSessions) Observe(_ context.Context, _ *harness.Pass, targets []harness.Target, _ bool) map[string]harness.Observation {
	out := map[string]harness.Observation{}
	for _, t := range targets {
		out[t.Native] = harness.Observation{Status: task.StatusIdle}
	}
	return out
}

// liveApproval puts into store a pending approval of a task that an idle
// session delegated, with both one-time choices and a persistent one, and
// returns the service over store and the approval's creation time.
func liveApproval(t *testing.T, store *task.Store) (*service.Service, time.Time) {
	t.Helper()
	ctx := context.Background()
	reg, err := harness.NewRegistry(idleSessions{})
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(store, host.ProfilesConfig(nil, []host.Profile{{Name: "fake", Purpose: "fixture", Permissions: host.PermissionsRelay,
		Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}}), reg)
	if _, err := svc.RegisterWaiter(ctx, service.Agent, service.WaiterRequest{Originator: "idle:lead", Waiter: "wlead", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	tk, err := svc.Delegate(ctx, service.Agent, service.DelegateRequest{Originator: "idle:lead", Key: "k", Profile: "fake", Brief: "b",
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
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	options := json.RawMessage(`[{"optionId":"o","kind":"allow_once"},{"optionId":"r","kind":"reject_once"},{"optionId":"a","kind":"allow_always"}]`)
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", Options: options}}}); err != nil {
		t.Fatal(err)
	}
	list, _, err := store.Approvals(ctx, "", 0, false)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	created, err := time.Parse(time.RFC3339Nano, list[0].CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	return svc, created
}

// statusAt is the owner status with the service clock at at.
func statusAt(t *testing.T, svc *service.Service, at time.Time) service.Status {
	t.Helper()
	svc.SetClock(func() time.Time { return at })
	st, err := svc.Status(context.Background(), service.Owner, service.StatusRequest{})
	if err != nil || len(st.Approvals) != 1 {
		t.Fatalf("%v: %+v", err, st.Approvals)
	}
	return st
}

// After a live agent's window ended and the first try failed, a wall
// clock set back keeps the need: the retry is sent.
func TestApprovalPushStaysAfterClockBack(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone := b.device("phone")
	w := b.worker()
	b.apns.answers(func(n int, _ sent) (int, string) {
		if n == 1 {
			return 503, "ServiceUnavailable"
		}
		return 200, ""
	})
	svc, created := liveApproval(t, b.store)
	expired := statusAt(t, svc, created.Add(service.AgentWindow+time.Second))
	b.run(w, expired, created.Add(service.AgentWindow+time.Second))
	rewound := statusAt(t, svc, created.Add(service.AgentWindow-time.Second))
	if len(attention.Needs(rewound)) != 1 {
		t.Fatal("the clock set back made the approval the agent's again")
	}
	b.run(w, rewound, created.Add(service.AgentWindow+time.Minute))
	if rows := b.rows(phone); !strings.HasSuffix(rows, "=sent") || len(b.apns.requests()) != 2 {
		t.Fatalf("rows %q, %d requests", rows, len(b.apns.requests()))
	}
}
