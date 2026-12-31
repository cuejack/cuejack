package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestForgetSessionKeepsLedgerAndDecision(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	a, err := f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	tk := f.delegate("completed", "work", func(d *Delegate) { d.Originator = a.Originator })
	ses := f.session(tk)
	attempt := f.start(ses)
	f.report(ses, attempt, "succeeded", false)
	before := f.get(tk.ID)
	notices, err := f.s.ReadNotices(f.ctx, a.Originator, nil, ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gone, err := f.s.ForgetAgent(f.ctx, a.Handle, "Acceptance run ended")
	if err != nil || gone.State != AgentGone || !gone.Forgotten || gone.ForgetReason != "Acceptance run ended" || gone.ForgotAt == "" {
		t.Fatal(gone, err)
	}
	again, err := f.s.ForgetAgent(f.ctx, a.Handle, "different reason on retry")
	if err != nil || !reflect.DeepEqual(gone, again) {
		t.Fatal("retry changed the decision", again, err)
	}
	if got := f.get(tk.ID); !reflect.DeepEqual(before, got) {
		t.Fatal("forget changed task or result", before, got)
	}
	afterNotices, err := f.s.ReadNotices(f.ctx, a.Originator, nil, ReadOptions{})
	if err != nil || !reflect.DeepEqual(notices, afterNotices) {
		t.Fatal("forget changed pending notices", afterNotices, err)
	}
	list, _, err := f.s.Agents(f.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.Handle == a.Handle {
			t.Fatal("forgotten session still listed")
		}
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	saved, err := reopened.AgentByHandle(f.ctx, a.Handle)
	if err != nil || saved.ForgetReason != gone.ForgetReason || saved.ForgotAt != gone.ForgotAt || !saved.Forgotten {
		t.Fatal("decision did not survive restart", saved, err)
	}
	resumed, err := reopened.RegisterAgent(f.ctx, AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "s1"})
	if err != nil || resumed.Handle != a.Handle || resumed.State != AgentActive || resumed.Forgotten || resumed.ForgetReason != gone.ForgetReason {
		t.Fatal("resume lost identity or decision", resumed, err)
	}
	if _, err := reopened.ForgetAgent(f.ctx, a.Handle, "Second decision"); err != nil {
		t.Fatal(err)
	}
	latest, err := reopened.AgentByHandle(f.ctx, a.Handle)
	if err != nil || latest.ForgetReason != "Second decision" {
		t.Fatal(latest, err)
	}
}

func TestForgetRejectsNonSessionsAndInvalidReasons(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, err := f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"", "  ", strings.Repeat("x", 4097), "a\x00b"} {
		if _, err := f.s.ForgetAgent(f.ctx, a.Handle, r); !errors.Is(err, ErrInvalid) {
			t.Fatal(r, err)
		}
	}
	tk := f.delegate("executor", "brief")
	if _, err := f.s.ForgetAgent(f.ctx, f.executor(tk.ContextID), "done"); !errors.Is(err, ErrNotTarget) {
		t.Fatal(err)
	}
	if _, err := f.s.ForgetAgent(f.ctx, "missing", "done"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestForgottenWaiterReturnsOnlyOnCurrentContact(t *testing.T) {
	t.Parallel()
	for _, contact := range []string{"poll", "report"} {
		t.Run(contact, func(t *testing.T) {
			f := newFixture(t)
			if _, err := f.s.RegisterWaiter(f.ctx, "claude:s1", "old", claudeAgent("s1", "")); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.RegisterWaiter(f.ctx, "claude:s1", "current", claudeAgent("s1", "")); err != nil {
				t.Fatal(err)
			}
			list, err := f.s.AgentsOf(f.ctx, "claude:s1")
			if err != nil || len(list) != 1 {
				t.Fatal(list, err)
			}
			handle := list[0].Handle
			report := json.RawMessage(`{"running":true}`)
			if _, _, err := f.s.ObserveSession(f.ctx, "claude:s1", "current", 1, report, false); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.ForgetAgent(f.ctx, handle, "gone"); err != nil {
				t.Fatal(err)
			}
			if err := f.s.TouchWaiter(f.ctx, "claude:s1", "old"); !errors.Is(err, ErrSuperseded) {
				t.Fatal(err)
			}
			if _, _, err := f.s.ObserveSession(f.ctx, "claude:s1", "old", 2, report, false); !errors.Is(err, ErrSuperseded) {
				t.Fatal(err)
			}
			// An exact repeat returns the recorded result and is no new
			// contact (the repair writes only the turn mark).
			if _, _, err := f.s.ObserveSession(f.ctx, "claude:s1", "current", 1, report, false); err != nil {
				t.Fatal(err)
			}
			gone, err := f.s.AgentByHandle(f.ctx, handle)
			if err != nil || !gone.Forgotten {
				t.Fatal("invalid contact revived forgotten entry", gone, err)
			}
			if contact == "poll" {
				err = f.s.TouchWaiter(f.ctx, "claude:s1", "current")
			} else {
				_, _, err = f.s.ObserveSession(f.ctx, "claude:s1", "current", 2, report, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			live, err := f.s.AgentByHandle(f.ctx, handle)
			if err != nil || live.State != AgentActive || live.Forgotten || live.ForgetReason != "gone" {
				t.Fatal(live, err)
			}
			if _, err := f.s.ForgetAgent(f.ctx, handle, "gone again"); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.ReleaseWaiter(f.ctx, "claude:s1", "current"); err != nil {
				t.Fatal(err)
			}
			if err := f.s.TouchWaiter(f.ctx, "claude:s1", "current"); !errors.Is(err, ErrNotFound) {
				t.Fatal(err)
			}
			ended, err := f.s.AgentByHandle(f.ctx, handle)
			if err != nil || ended.State != AgentGone || ended.Forgotten {
				t.Fatal(ended, err)
			}
		})
	}
}

func TestForgottenContactRequiresLaterCallTime(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, err := f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	gone, err := f.s.ForgetAgent(f.ctx, a.Handle, "owner decision")
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339Nano, gone.ForgotAt)
	if err != nil {
		t.Fatal(err)
	}
	for _, calledAt := range []time.Time{{}, at.Add(-time.Nanosecond), at} {
		if err := f.s.ContactAgent(f.ctx, a.Originator, calledAt); err != nil {
			t.Fatal(err)
		}
		got, err := f.s.AgentByHandle(f.ctx, a.Handle)
		if err != nil || !reflect.DeepEqual(gone, got) {
			t.Fatal("non-new contact changed decision", got, err)
		}
	}
	if err := f.s.ContactAgent(f.ctx, a.Originator, at.Add(time.Nanosecond)); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.AgentByHandle(f.ctx, a.Handle)
	if err != nil || got.Forgotten || got.State != AgentActive || got.ForgotAt != gone.ForgotAt || got.ForgetReason != gone.ForgetReason {
		t.Fatal("later contact did not revive intact decision", got, err)
	}
	// RFC3339Nano omits trailing zeroes, so compare instants, never strings.
	if _, err := f.s.ForgetAgent(f.ctx, a.Handle, "next decision"); err != nil {
		t.Fatal(err)
	}
	raw := "2026-10-12T06:00:00Z"
	if _, err := f.s.exec(f.ctx, `UPDATE agents SET forgot_at=? WHERE handle=?`, raw, a.Handle); err != nil {
		t.Fatal(err)
	}
	at, err = time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.ContactAgent(f.ctx, a.Originator, at.Add(time.Nanosecond)); err != nil {
		t.Fatal(err)
	}
	got, err = f.s.AgentByHandle(f.ctx, a.Handle)
	if err != nil || got.Forgotten {
		t.Fatal("fractional later call treated as older", got, err)
	}
}

func TestForgottenContactChecksEachSurfaceDecision(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	var handles []string
	for i, surface := range []string{"cli", "desktop"} {
		a, err := f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "codex", Surface: surface, NativeKey: "same-thread"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.ForgetAgent(f.ctx, a.Handle, surface+" decision"); err != nil {
			t.Fatal(err)
		}
		raw := []string{"2000-01-01T00:00:01Z", "2000-01-01T00:00:02Z"}[i]
		if _, err := f.s.exec(f.ctx, `UPDATE agents SET forgot_at=? WHERE handle=?`, raw, a.Handle); err != nil {
			t.Fatal(err)
		}
		handles = append(handles, a.Handle)
	}
	calledAt, err := time.Parse(time.RFC3339Nano, "2000-01-01T00:00:01.5Z")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.ContactAgent(f.ctx, "codex:same-thread", calledAt); err != nil {
		t.Fatal(err)
	}
	for i, handle := range handles {
		got, err := f.s.AgentByHandle(f.ctx, handle)
		if err != nil || got.Forgotten != (i == 1) {
			t.Fatal("contact used another surface's forget time", got, err)
		}
	}
}

// A hide is a mark: the state stays under it, an undo gives that back, and
// each contact, a new registration and the session's end take it off.
func TestHideSessionsKeepsTheState(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	session := func(name string) string {
		t.Helper()
		if _, err := f.s.RegisterWaiter(f.ctx, "claude:"+name, "w", claudeAgent(name, "")); err != nil {
			t.Fatal(err)
		}
		list, err := f.s.AgentsOf(f.ctx, "claude:"+name)
		if err != nil || len(list) != 1 {
			t.Fatal(list, err)
		}
		return list[0].Handle
	}
	get := func(h string) Agent {
		t.Helper()
		a, err := f.s.AgentByHandle(f.ctx, h)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	mark := func(undo bool, handles ...string) {
		t.Helper()
		if err := f.s.HideSessions(f.ctx, handles, "Hidden.", undo); err != nil {
			t.Fatal(err)
		}
	}
	active, stopped, forgotten := session("active"), session("stopped"), session("forgotten")
	if ok, err := f.s.ReleaseWaiter(f.ctx, "claude:stopped", "w"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := f.s.ForgetAgent(f.ctx, forgotten, "ended"); err != nil {
		t.Fatal(err)
	}
	// One that is no attached session, or not known, and nothing changes.
	joined, _ := f.connectedAgent("dot", "k")
	for bad, want := range map[string]error{joined.Handle: ErrNotTarget, "missing": ErrNotFound} {
		if err := f.s.HideSessions(f.ctx, []string{active, bad}, "Hidden.", false); !errors.Is(err, want) || get(active).Forgotten {
			t.Fatal(err, get(active))
		}
	}
	mark(false, active, stopped, active)
	a, s := get(active), get(stopped)
	if !a.Hidden() || a.State != AgentActive || s.Hidden() || s.Stopped() || s.State != AgentGone || !s.Forgotten {
		t.Fatal(a, s)
	}
	mark(false, active)
	if again := get(active); again.ForgotAt != a.ForgotAt || !f.listed(active) {
		t.Fatal("a repeat changed the hide, or the ledger's list lost it", again)
	}
	mark(true, active, stopped, active, forgotten)
	if a, s := get(active), get(stopped); a.State != AgentActive || a.Forgotten || !s.Stopped() || s.ReleasedAt == "" {
		t.Fatal(a, s)
	}
	if g := get(forgotten); g.State != AgentGone || !g.Forgotten || g.ForgetReason != "ended" {
		t.Fatal("an undo changed a session that the owner ended", g)
	}
	for name, contact := range map[string]func() error{
		"poll": func() error { return f.s.TouchWaiter(f.ctx, "claude:active", "w") },
		"report": func() error {
			_, _, err := f.s.ObserveSession(f.ctx, "claude:active", "w", 1, json.RawMessage(`{"running":true}`), false)
			return err
		},
		"call": func() error { return f.s.ContactAgent(f.ctx, "claude:active", time.Now()) },
		"a new load": func() error {
			_, err := f.s.RegisterWaiter(f.ctx, "claude:active", "w", claudeAgent("active", ""))
			return err
		},
	} {
		mark(false, active)
		if err := contact(); err != nil {
			t.Fatal(name, err)
		}
		if a := get(active); a.Forgotten || a.State != AgentActive {
			t.Fatal(name, a)
		}
	}
	mark(false, active)
	if ok, err := f.s.ReleaseWaiter(f.ctx, "claude:active", "w"); err != nil || !ok || !get(active).Stopped() {
		t.Fatal("the end of a hidden session", ok, err, get(active))
	}
	// Forget ends a hidden one as any other.
	live := session("live")
	mark(false, live)
	if g, err := f.s.ForgetAgent(f.ctx, live, "gone"); err != nil || g.State != AgentGone || g.ForgetReason != "gone" {
		t.Fatal(g, err)
	}
}

// Each way back of a session that the owner hid over seven days ago refuses its
// waiting inputs first; within them it brings them back.
func TestReturnAfterSevenDaysRefusesWaitingInputs(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for name, back := range map[string]func(Agent) error{
		"contact": func(a Agent) error { return f.s.ContactAgent(f.ctx, a.Originator, time.Now()) },
		"poll":    func(a Agent) error { return f.s.TouchWaiter(f.ctx, a.Originator, "w") },
		"report": func(a Agent) error {
			_, _, err := f.s.ObserveSession(f.ctx, a.Originator, "w", 1, json.RawMessage(`{}`), false)
			return err
		},
		"register": func(a Agent) error {
			_, err := f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: a.NativeKey})
			return err
		},
	} {
		for days, state := range map[int]string{6: InputRecorded, 8: InputRefused} {
			key := fmt.Sprint(name, days)
			a, err := f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: key})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.RegisterWaiter(f.ctx, a.Originator, "w", nil); err != nil {
				t.Fatal(err)
			}
			in, _, err := f.s.RecordInput(f.ctx, OwnerInput{Key: key, To: a.Handle, Text: "x"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.ForgetAgent(f.ctx, a.Handle, "done"); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.write(`UPDATE agents SET forgot_at=? WHERE handle=?`, Stamp(time.Now().Add(-time.Duration(days)*24*time.Hour)), a.Handle); err != nil {
				t.Fatal(err)
			}
			if err := back(a); err != nil {
				t.Fatal(key, err)
			}
			got, err := f.s.InputByID(f.ctx, in.ID)
			if err != nil || got.State != state || (state == InputRefused) != (got.Reason == InputForgotten) {
				t.Error(key, got.State, got.Reason, err)
			}
			if b, err := f.s.AgentByHandle(f.ctx, a.Handle); err != nil || b.State != AgentActive {
				t.Error(key, b.State, err)
			}
		}
	}
}
