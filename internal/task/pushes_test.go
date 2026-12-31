package task

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/redact"
)

// seqs gives the tests' push writes rising numbers.
var seqs atomic.Int64

func nextSeq() int64 { return seqs.Add(1) }

func pushToken(n int) redact.Secret { return redact.NewSecret(fmt.Sprintf("%064x", n)) }

// pairedDevice pairs one device and returns it.
func pairedDevice(t *testing.T, s *Store, name string) Device {
	t.Helper()
	ctx := context.Background()
	code := hashOf("code-" + name)
	if _, err := s.EnrollDevice(ctx, name, code, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	d, _, err := s.PairDevice(ctx, code, "", testKey())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPushRegistration(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	d := pairedDevice(t, s, "phone")
	for _, bad := range [][2]string{{"", PushProduction}, {strings.Repeat("g", 64), PushProduction}, {strings.ToUpper(pushToken(0xab).Reveal()), PushProduction},
		{pushToken(1).Reveal()[:63], PushSandbox}, {pushToken(1).Reveal(), "staging"}, {strings.Repeat("a", 402), PushSandbox}} {
		if _, err := s.RegisterPush(ctx, d.ID, redact.NewSecret(bad[0]), bad[1], nextSeq()); !errors.Is(err, ErrInvalid) {
			t.Fatalf("token %q env %q: %v", bad[0], bad[1], err)
		}
	}
	if _, err := s.RegisterPush(ctx, "dev_unknown", pushToken(1), PushProduction, nextSeq()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown device: %v", err)
	}
	first, err := s.RegisterPush(ctx, d.ID, pushToken(1), PushProduction, nextSeq())
	if err != nil || !first.Token.Equal(pushToken(1)) || first.Env != PushProduction || first.At == "" {
		t.Fatalf("register = %+v %v", first, err)
	}
	again, err := s.RegisterPush(ctx, d.ID, pushToken(1), PushProduction, nextSeq())
	if err != nil || !again.Token.Equal(first.Token) || again.Env != first.Env || again.At != first.At {
		t.Fatalf("a repeat changed the registration: %+v %v", again, err)
	}
	time.Sleep(time.Millisecond)
	next, err := s.RegisterPush(ctx, d.ID, pushToken(2), PushSandbox, nextSeq())
	if err != nil || !next.Token.Equal(pushToken(2)) || next.Env != PushSandbox || next.At <= first.At {
		t.Fatalf("a new token = %+v %v", next, err)
	}
	// Apple's answer about the old token deletes nothing.
	if ok, err := s.EndPushToken(ctx, d.ID, pushToken(1)); err != nil || ok {
		t.Fatal("an old token's answer deleted the new one", ok, err)
	}
	if ok, err := s.EndPushToken(ctx, d.ID, pushToken(2)); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// It is not a write of the device: the device's number stays.
	if got, err := s.PushOf(ctx, d.ID); err != nil || got.Seq != next.Seq {
		t.Fatalf("Apple's answer changed the device's number: %+v %v", got, err)
	}
	if ok, err := s.EndPushToken(ctx, d.ID, pushToken(2)); err != nil || ok {
		t.Fatal("a second end deleted something", ok, err)
	}
	if _, err := s.EndPushToken(ctx, d.ID, redact.Secret{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an end without a token: %v", err)
	}
	if got, err := s.PushOf(ctx, d.ID); err != nil || !got.Token.Empty() || got.Env != "" || got.At != "" {
		t.Fatalf("after unregister: %+v %v", got, err)
	}

	// Revoke: the token goes in the revoke's transaction, and a revoked
	// device registers no more.
	if _, err := s.RegisterPush(ctx, d.ID, pushToken(3), PushProduction, nextSeq()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.QueuePush(ctx, d.ID, "approval:a1", "approval", time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RevokeDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PushOf(ctx, d.ID); err != nil || !got.Token.Empty() {
		t.Fatalf("after revoke: %+v %v", got, err)
	}
	if _, err := s.RegisterPush(ctx, d.ID, pushToken(3), PushProduction, nextSeq()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a revoked device registered: %v", err)
	}
	if list, err := s.PushDevices(ctx, time.Now(), time.Hour); err != nil || len(list) != 0 {
		t.Fatalf("push devices after revoke: %+v %v", list, err)
	}

	// Purge: the token and the rows go with the device, deleted whole or
	// kept as a tombstone.
	whole, named := pairedDevice(t, s, "tablet"), pairedDevice(t, s, "watch")
	for _, x := range []Device{whole, named} {
		if _, err := s.RegisterPush(ctx, x.ID, pushToken(4), PushProduction, nextSeq()); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.QueuePush(ctx, x.ID, "approval:a1", "approval", time.Now(), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	h := inputSession(t, s, "s1")
	if _, _, err := s.RecordInput(ctx, OwnerInput{Key: "k1", To: h, Text: "hello", DeviceID: named.ID}); err != nil {
		t.Fatal(err)
	}
	if gone, err := s.PurgeDevices(ctx, time.Now().Add(time.Minute)); err != nil || len(gone) != 3 {
		t.Fatalf("purge = %+v %v", gone, err)
	}
	var tokens, rows int
	if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM devices WHERE push_token IS NOT NULL OR push_env IS NOT NULL OR push_at IS NOT NULL),(SELECT count(*) FROM pushes)`).Scan(&tokens, &rows); err != nil || tokens != 0 || rows != 0 {
		t.Fatalf("after the purge: %d tokens, %d rows, %v", tokens, rows, err)
	}
}

func TestPushRows(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	d, other := pairedDevice(t, s, "phone"), pairedDevice(t, s, "tablet")
	at := time.Now()
	if _, _, err := s.QueuePush(ctx, d.ID, "approval:a1", "approval", at, at); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a device without a token queued: %v", err)
	}
	for _, x := range []Device{d, other} {
		if _, err := s.RegisterPush(ctx, x.ID, pushToken(1), PushProduction, nextSeq()); err != nil {
			t.Fatal(err)
		}
	}
	p, created, err := s.QueuePush(ctx, d.ID, "approval:a1", "approval", at, at)
	if err != nil || !created || p.State != PushQueued || p.Attempts != 0 || p.NextAt != Stamp(at) {
		t.Fatalf("queue = %+v %v %v", p, created, err)
	}
	if again, created, err := s.QueuePush(ctx, d.ID, "approval:a1", "approval", at.Add(time.Minute), at.Add(time.Minute)); err != nil || created || again != p {
		t.Fatalf("a repeat = %+v %v %v", again, created, err)
	}
	// The key is per device.
	if _, created, err := s.QueuePush(ctx, other.ID, "approval:a1", "approval", at, at); err != nil || !created {
		t.Fatal(created, err)
	}
	for _, item := range []string{"approval:a2", "approval:a3", "summary:h"} {
		if _, _, err := s.QueuePush(ctx, d.ID, item, strings.SplitN(item, ":", 2)[0], at, at); err != nil {
			t.Fatal(err)
		}
	}
	due, err := s.DuePushes(ctx, at, 64)
	if err != nil || len(due) != 5 {
		t.Fatalf("due = %+v %v", due, err)
	}
	if next, ok, err := s.NextPush(ctx); err != nil || !ok || !next.Equal(at.UTC().Truncate(time.Nanosecond)) {
		t.Fatal(next, ok, err)
	}

	// A retry stays queued with its next time; a send is final.
	p.Attempts, p.Status, p.Reason, p.NextAt = 1, 503, "ServiceUnavailable", Stamp(at.Add(time.Second))
	if ok, err := s.MovePush(ctx, p, at); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if due, err := s.DuePushes(ctx, at, 64); err != nil || len(due) != 4 {
		t.Fatalf("due after a retry = %+v %v", due, err)
	}
	// The row and the registration as they are now, in one read.
	row, reg, err := s.DuePush(ctx, d.ID, "approval:a1", at, time.Hour)
	if err != nil || row.Attempts != 1 || row.State != PushQueued || reg.ID != d.ID || !reg.Token.Equal(pushToken(1)) || reg.Env != PushProduction {
		t.Fatalf("due row = %+v %+v %v", row, reg, err)
	}
	sentAt := at.Add(30 * time.Minute)
	p.State, p.Attempts, p.Status, p.Reason, p.APNsID = PushSent, 2, 200, "", "0f0f0f0f-0000-4000-8000-000000000001"
	if ok, err := s.MovePush(ctx, p, sentAt); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, _, err := s.DuePush(ctx, d.ID, "approval:a1", at, time.Hour); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a sent row is still due: %v", err)
	}
	p.State, p.APNsID = PushQueued, "0f0f0f0f-0000-4000-8000-000000000002"
	if ok, err := s.MovePush(ctx, p, sentAt); err != nil || ok {
		t.Fatal("a sent row moved again", ok, err)
	}
	move := func(item, state string, when time.Time) {
		t.Helper()
		if ok, err := s.MovePush(ctx, Push{DeviceID: d.ID, Item: item, State: state}, when); err != nil || !ok {
			t.Fatal(item, ok, err)
		}
	}
	move("approval:a2", PushDropped, sentAt)
	move("summary:h", PushSent, sentAt)
	// The budget counts by the time Apple took a row, not by its
	// creation, and leaves out the kind it is told to.
	for since, want := range map[time.Duration][2]int{0: {2, 1}, 31 * time.Minute: {0, 0}} {
		all, err := s.SentPushes(ctx, d.ID, "", at.Add(since))
		alerts, err2 := s.SentPushes(ctx, d.ID, "summary", at.Add(since))
		if err != nil || err2 != nil || all != want[0] || alerts != want[1] {
			t.Fatalf("sent since +%s: %d and %d, want %v (%v %v)", since, all, alerts, want, err, err2)
		}
	}
	if n, err := s.DroppedPushes(ctx, d.ID, at); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := s.DroppedPushes(ctx, d.ID, sentAt.Add(time.Second)); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	// A device that takes no pushes now has no due row to send: a
	// revoke, an unregister and a device not used within idle.
	if _, _, err := s.DuePush(ctx, d.ID, "approval:a3", at.Add(48*time.Hour), time.Hour); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unused device's row is due: %v", err)
	}
	if _, err := s.RegisterPush(ctx, d.ID, pushToken(7), PushSandbox, nextSeq()); err != nil {
		t.Fatal(err)
	}
	if _, reg, err := s.DuePush(ctx, d.ID, "approval:a3", at, time.Hour); err != nil || !reg.Token.Equal(pushToken(7)) || reg.Env != PushSandbox {
		t.Fatalf("after a new token: %+v %v", reg, err)
	}
	if _, err := s.RevokeDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.DuePush(ctx, d.ID, "approval:a3", at, time.Hour); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a revoked device's row is due: %v", err)
	}
	if _, err := s.UnregisterPush(ctx, other.ID, nextSeq()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.DuePush(ctx, other.ID, "approval:a1", at, time.Hour); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unregistered device's row is due: %v", err)
	}

	list, err := s.Pushes(ctx, d.ID)
	if err != nil || len(list) != 4 {
		t.Fatalf("rows = %+v %v", list, err)
	}
	for _, row := range list {
		if row.Item == "approval:a1" && (row.State != PushSent || row.APNsID != "0f0f0f0f-0000-4000-8000-000000000001" || row.Attempts != 2 || row.Status != 200 || row.UpdatedAt != Stamp(sentAt)) {
			t.Fatalf("the sent row = %+v", row)
		}
	}
	if got, err := s.PushOf(ctx, d.ID); err != nil || got.SentAt != Stamp(sentAt) {
		t.Fatalf("last sent = %+v %v", got, err)
	}
	p.State = "sending"
	if _, err := s.MovePush(ctx, p, at); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	p.State, p.APNsID = PushQueued, strings.Repeat("a", 37)
	if _, err := s.MovePush(ctx, p, at); !errors.Is(err, ErrInvalid) {
		t.Fatal("an id longer than a UUID was stored", err)
	}
	if _, _, err := s.QueuePush(ctx, other.ID, "approval:late", "approval", at.Add(2*time.Hour), at.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if n, err := s.PurgePushes(ctx, at.Add(time.Hour)); err != nil || n != 5 {
		t.Fatalf("purged %d, %v", n, err)
	}
}

// A name from the brief's first line, a name of unknown provenance and a name
// from before the step.
func TestTaskNameProvenance(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		task   Task
		name   string
		titled bool
	}{
		{Task{Title: "Login page", Brief: "PRIVATE brief"}, "Login page", true},
		{Task{Brief: "\n  PRIVATE first line of the brief\nmore"}, "PRIVATE first line of the brief", false},
		{Task{Title: " \u200b ", Brief: "PRIVATE brief"}, "PRIVATE brief", false},
		{Task{}, "", false},
	} {
		if name, titled := TaskNamed(c.task); name != c.name || titled != c.titled || TaskName(c.task) != c.name {
			t.Fatalf("%+v: %q %v", c.task, name, titled)
		}
	}
	f := fixtureAt(t, freshPath(t))
	defer f.s.Close()
	titled := func(handle string) (string, string, bool) {
		t.Helper()
		a, err := f.s.AgentByHandle(f.ctx, handle)
		if err != nil {
			t.Fatal(err)
		}
		return a.Name.Name, a.Name.Source, a.TaskTitled
	}
	first := f.delegate("k1", "PRIVATE brief", func(d *Delegate) { d.Title = "Login page" })
	ses := f.session(first)
	handle := f.executor(first.ContextID)
	a := f.start(ses)
	if name, source, ok := titled(handle); name != "Login page" || source != NameTask || !ok {
		t.Fatalf("a titled task: %q %q %v", name, source, ok)
	}
	// The next task of the context has no title: its name is the brief's
	// first line, and the provenance changes with the name.
	f.report(ses, a, "succeeded", false)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
	f.delegate("k2", "\n  PRIVATE first line\nrest", func(d *Delegate) { d.ContextID = first.ContextID })
	b := f.start(ses)
	if b == nil {
		t.Fatal("the next task did not start")
	}
	if name, source, ok := titled(handle); name != "PRIVATE first line" || source != NameTask || ok {
		t.Fatalf("a task named by its brief: %q %q %v", name, source, ok)
	}
	// A third task whose title is the same text as that brief line is
	// titled: the provenance is the write's, not the text's.
	f.report(ses, b, "succeeded", false)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(b), StopReason: "end_turn"})
	f.delegate("k3", "brief", func(d *Delegate) { d.ContextID = first.ContextID; d.Title = "PRIVATE first line" })
	if f.start(ses) == nil {
		t.Fatal("the third task did not start")
	}
	if name, _, ok := titled(handle); name != "PRIVATE first line" || !ok {
		t.Fatalf("a title equal to the earlier brief line: %q %v", name, ok)
	}
	// A task name set without a task has no known provenance, also when
	// its text is the titled name's own.
	for _, name := range []string{"PRIVATE first line", "renamed"} {
		if err := f.s.SetAgentName(f.ctx, handle, name, NameTask); err != nil {
			t.Fatal(err)
		}
		if got, _, ok := titled(handle); got != name || ok {
			t.Fatalf("a task name of unknown provenance: %q %v", got, ok)
		}
	}
}

func TestReplyInputs(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	d, silent := pairedDevice(t, s, "phone"), pairedDevice(t, s, "tablet")
	h := inputSession(t, s, "s1")
	send := func(key, device, state string) OwnerInput {
		t.Helper()
		in, _, err := s.RecordInput(ctx, OwnerInput{Key: key, To: h, Text: "text " + key, DeviceID: device})
		if err != nil {
			t.Fatal(err)
		}
		if state == InputRecorded {
			return in
		}
		if ok, err := s.ClaimInput(ctx, in.ID); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if state == InputDelivered {
			if ok, err := s.SettleInput(ctx, in.ID, InputDelivered, ""); err != nil || !ok {
				t.Fatal(ok, err)
			}
		}
		return in
	}
	send("before", d.ID, InputDelivered) // before the registration
	time.Sleep(time.Millisecond)
	if _, err := s.RegisterPush(ctx, d.ID, pushToken(1), PushProduction, nextSeq()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	want := send("k1", d.ID, InputDelivered)
	send("k2", d.ID, InputUnknown)
	send("k3", d.ID, InputRecorded)
	send("k4", silent.ID, InputDelivered) // a device without a token
	send("k5", "", InputDelivered)        // a local owner call
	got, cut, err := s.ReplyInputs(ctx, time.Now().Add(-time.Hour), "reply:")
	if err != nil || cut || len(got) != 1 || got[0].ID != want.ID || got[0].DeviceID != d.ID || got[0].To != h {
		t.Fatalf("reply inputs = %+v %v", got, err)
	}
	if got, _, err := s.ReplyInputs(ctx, time.Now().Add(time.Hour), "reply:"); err != nil || len(got) != 0 {
		t.Fatalf("after the window = %+v %v", got, err)
	}
	// An input whose push ended holds no place; one whose row is still
	// queued stays, because that row needs it.
	if _, _, err := s.QueuePush(ctx, d.ID, "reply:"+want.ID, "reply", time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _, err := s.ReplyInputs(ctx, time.Now().Add(-time.Hour), "reply:"); err != nil || len(got) != 1 {
		t.Fatalf("with a queued row = %+v %v", got, err)
	}
	if ok, err := s.MovePush(ctx, Push{DeviceID: d.ID, Item: "reply:" + want.ID, State: PushSent}, time.Now()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if got, _, err := s.ReplyInputs(ctx, time.Now().Add(-time.Hour), "reply:"); err != nil || len(got) != 0 {
		t.Fatalf("after its push was sent = %+v %v", got, err)
	}
}

func TestReplyInputsKeepTheNewest(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	d := pairedDevice(t, s, "phone")
	h := inputSession(t, s, "s1")
	if _, err := s.RegisterPush(ctx, d.ID, pushToken(1), PushProduction, nextSeq()); err != nil {
		t.Fatal(err)
	}
	// The inputs' ids are random: their record times give the order.
	base := time.Now().Add(-time.Hour)
	var ids []string
	for i := 0; i < MaxReplyInputs+3; i++ {
		in, _, err := s.RecordInput(ctx, OwnerInput{Key: fmt.Sprintf("k%03d", i), To: h, Text: "text", DeviceID: d.ID})
		if err != nil {
			t.Fatal(err)
		}
		at := Stamp(base.Add(time.Duration(i) * time.Second))
		if _, err := s.write(`UPDATE owner_inputs SET state='delivered',created_at=?,updated_at=? WHERE id=?`, at, at, in.ID); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, in.ID)
	}
	if _, err := s.write(`UPDATE devices SET push_at=? WHERE id=?`, Stamp(base.Add(-time.Minute)), d.ID); err != nil {
		t.Fatal(err)
	}
	got, cut, err := s.ReplyInputs(ctx, base.Add(-time.Minute), "reply:")
	if err != nil || !cut || len(got) != MaxReplyInputs {
		t.Fatalf("%d inputs, cut %v, %v", len(got), cut, err)
	}
	for i, in := range got {
		if in.ID != ids[i+3] {
			t.Fatalf("place %d holds input %d of the record order; the newest %d, oldest first, are wanted", i, slices.Index(ids, in.ID), MaxReplyInputs)
		}
	}
	// The pushes of the ten newest end: ten older inputs take their
	// places, so the three that were cut come in.
	for _, id := range ids[len(ids)-10:] {
		if _, _, err := s.QueuePush(ctx, d.ID, "reply:"+id, "reply", base, base); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.MovePush(ctx, Push{DeviceID: d.ID, Item: "reply:" + id, State: PushSent}, base); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	got, cut, err = s.ReplyInputs(ctx, base.Add(-time.Minute), "reply:")
	if err != nil || cut || len(got) != MaxReplyInputs-7 || got[0].ID != ids[0] || got[len(got)-1].ID != ids[len(ids)-11] {
		t.Fatalf("after ten ended: %d inputs, cut %v, %v", len(got), cut, err)
	}
}

// Ids and creation order run against the wait.
func TestDuePushesGoByWait(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	a, b := pairedDevice(t, s, "phone"), pairedDevice(t, s, "tablet")
	for _, d := range []Device{a, b} {
		if _, err := s.RegisterPush(ctx, d.ID, pushToken(1), PushProduction, nextSeq()); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now()
	// zzz waited longest, aaa least; the rows are written newest first.
	waits := map[string]time.Duration{"approval:aaa": time.Minute, "approval:mmm": 2 * time.Minute, "approval:zzz": 3 * time.Minute}
	for _, item := range []string{"approval:aaa", "approval:mmm", "approval:zzz"} {
		for _, d := range []Device{b, a} {
			p, _, err := s.QueuePush(ctx, d.ID, item, "approval", at.Add(-waits[item]), at)
			if err != nil || p.Since != Stamp(at.Add(-waits[item])) {
				t.Fatal(p, err)
			}
		}
	}
	due, err := s.DuePushes(ctx, at, 64)
	if err != nil || len(due) != 6 {
		t.Fatal(due, err)
	}
	var order []string
	devices := map[string]bool{}
	for i, p := range due {
		order = append(order, p.Item)
		if i < 2 {
			devices[p.DeviceID] = true
		}
	}
	if strings.Join(order, " ") != "approval:zzz approval:zzz approval:mmm approval:mmm approval:aaa approval:aaa" || len(devices) != 2 {
		t.Fatalf("due order %v: the longest wait goes first, for both devices", order)
	}
	// A retry leaves the order of the others; the one row read alone is
	// the longest wait that is due.
	first := due[0]
	first.NextAt = Stamp(at.Add(time.Minute))
	if ok, err := s.MovePush(ctx, first, at); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if one, err := s.DuePushes(ctx, at, 1); err != nil || len(one) != 1 || one[0].Item != "approval:zzz" || one[0].DeviceID == first.DeviceID {
		t.Fatalf("the next due row = %+v %v", one, err)
	}
}
