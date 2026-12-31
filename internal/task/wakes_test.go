package task

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
)

// woken reports whether ch holds a wake, and takes it.
func woken(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// Also a connection the pool replaces, and a ledger migrated by Open.
func TestWakeFollowsCommittedChanges(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]*fixture{"fresh": newFixture(t), "migrated": newScratchFixture(t)} {
		t.Run(name, func(t *testing.T) {
			f.t = t
			sessions, stop := f.s.Wake(WakeSessions)
			defer stop()
			a := f.delegate("k1", "work")
			b := f.delegate("k2", "other")
			if !woken(sessions) {
				t.Fatal("a new session did not wake the sessions key")
			}
			wa, stopA := f.s.Wake(a.ContextID)
			defer stopA()
			wb, stopB := f.s.Wake(b.ContextID)
			defer stopB()
			check := func(what string, wantA, wantB bool) {
				t.Helper()
				if gotA, gotB := woken(wa), woken(wb); gotA != wantA || gotB != wantB {
					t.Fatalf("%s: woke a=%v b=%v, want a=%v b=%v", what, gotA, gotB, wantA, wantB)
				}
			}
			check("no change", false, false)
			if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: a.ID, Key: "m1", Text: "go on"}); err != nil {
				t.Fatal(err)
			}
			check("a message", true, false)
			if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: b.ID, Reason: "stop"}); err != nil {
				t.Fatal(err)
			}
			check("a cancel", false, true)
			err := f.s.inTx(f.ctx, func(tx *sql.Tx) error {
				if _, err := tx.ExecContext(f.ctx, `UPDATE tasks SET cancel_requested=1 WHERE id=?`, a.ID); err != nil {
					return err
				}
				return errors.New("roll back")
			})
			if err == nil {
				t.Fatal("the transaction committed")
			}
			check("a rolled back write", false, false)
			rev := f.settingsRevision()
			if _, err := f.s.UpdateSettings(f.ctx, SettingsPatch{Revision: &rev, Orbit: new(true)}); err != nil {
				t.Fatal(err)
			}
			check("the settings", true, true)
			rev = f.settingsRevision()
			if _, err := f.s.UpdateSettings(f.ctx, SettingsPatch{Revision: &rev, Orbit: new(true)}); err != nil {
				t.Fatal(err)
			}
			check("the settings again", true, true)
			// The pool replaces a connection it was told is bad.
			conn, err := f.s.unlocked().Conn(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			conn.Close()
			if _, _, err := f.s.Message(f.ctx, MessageIn{Originator: "orig", TaskID: a.ID, Key: "m2", Text: "more"}); err != nil {
				t.Fatal(err)
			}
			check("a message on a new connection", true, false)

			worker := f.delegate("w", "work", withWorktree)
			if err := f.s.WorkspaceReady(f.ctx, worker.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{}); err != nil {
				t.Fatal(err)
			}
			waiter := f.delegate("x", "waits", func(d *Delegate) { joining(worker.Workspace)(d); d.Start = StartWorkspaceIdle })
			ww, stopW := f.s.Wake(worker.ContextID)
			defer stopW()
			wx, stopX := f.s.Wake(waiter.ContextID)
			defer stopX()
			ses := f.session(worker)
			att := f.start(ses)
			woken(ww)
			woken(wx)
			f.observe(ses, Observation{Kind: ObsActivity, Turn: f.turnOf(att), Line: "working"})
			if !woken(ww) || woken(wx) {
				t.Fatal("an activity did not wake its own context alone")
			}
			f.idle(ses, att)
			if !woken(ww) || !woken(wx) {
				t.Fatal("a settled turn did not wake its workspace")
			}
			check("another workspace's turn", false, false)
		})
	}
}

func (f *fixture) settingsRevision() int64 {
	f.t.Helper()
	s, err := f.s.Settings(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return s.Revision
}

func TestDeliveryWakeFollowsAddressCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	wake, stop := f.s.Wake(WakeDelivery)
	defer stop()
	if err := f.s.SetOriginatorStatus(f.ctx, "push:empty", "no address"); err != nil || woken(wake) {
		t.Fatalf("empty status record woke delivery: %v", err)
	}
	if _, err := f.s.DiscoverOriginator(f.ctx, "push:peer", []byte(`{"home":"found"}`)); err != nil || !woken(wake) {
		t.Fatalf("discovery did not wake delivery: %v", err)
	}
	if _, err := f.s.DiscoverOriginator(f.ctx, "push:peer", []byte(`{"home":"other"}`)); err != nil || woken(wake) {
		t.Fatalf("ignored discovery woke delivery: %v", err)
	}
	if _, err := f.s.RegisterOriginator(f.ctx, "push:peer", []byte(`{"home":"call"}`)); err != nil || !woken(wake) {
		t.Fatalf("call address did not wake delivery: %v", err)
	}
	if err := f.s.SetOriginatorStatus(f.ctx, "push:peer", "busy"); err != nil || woken(wake) {
		t.Fatalf("status change woke delivery: %v", err)
	}
	rollback := errors.New("rollback")
	err := f.s.inTx(f.ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(f.ctx, `UPDATE originators SET address='{"home":"rolled-back"}' WHERE id='push:peer'`); err != nil {
			return err
		}
		return rollback
	})
	if err != rollback || woken(wake) {
		t.Fatalf("rolled back address woke delivery: %v", err)
	}
}
