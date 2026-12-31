package task

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

// A cancel that leaves no task wanting it is TestWorktreeSetupCanceled.
func TestWorkspaceSetupRecorded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "b", withWorktree)
	w := tk.Workspace
	if err := f.s.WorkspaceReady(f.ctx, tk.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{State: SetupOK}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ready with an outcome: %v", err)
	}
	if err := f.s.WorkspaceReady(f.ctx, tk.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{State: SetupRunning, Source: "elsewhere"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ready with an unknown source: %v", err)
	}
	running := Setup{State: SetupRunning, Log: "/state/workspaces/" + w.ID + "/setup.log", Source: SetupFromMainCheckout}
	if err := f.s.WorkspaceReady(f.ctx, tk.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", running); err != nil {
		t.Fatal(err)
	}
	if list, err := f.s.RunningSetups(f.ctx); err != nil || len(list) != 1 || list[0].ID != w.ID || list[0].Setup != running {
		t.Fatalf("running = %+v %v", list, err)
	}
	if wanted, err := f.s.SetupWanted(f.ctx, w.ID); err != nil || !wanted {
		t.Fatalf("wanted = %v %v", wanted, err)
	}
	failed := Setup{State: SetupFailed, Detail: "exit 2", Millis: 3200, Log: running.Log, Tail: "npm ERR!"}
	if err := f.s.WorkspaceSetupDone(f.ctx, w.ID, failed); err != nil {
		t.Fatal(err)
	}
	// Only a running setup moves: a late second outcome changes nothing.
	if err := f.s.WorkspaceSetupDone(f.ctx, w.ID, Setup{State: SetupInterrupted}); err != nil {
		t.Fatal(err)
	}
	// The outcome keeps the source Ready recorded (step 54).
	failed.Source = running.Source
	got, err := f.s.Workspace(f.ctx, tk.ContextID)
	if err != nil || got.Setup != failed {
		t.Fatalf("setup = %+v %v", got.Setup, err)
	}
	want := "failed: exit 2 after 3.2s; from the main checkout; log " + running.Log
	if got.Setup.Summary() != want {
		t.Fatalf("summary = %q, want %q", got.Setup.Summary(), want)
	}
	events, err := f.s.Events(f.ctx, tk.ID, 0)
	if err != nil || events[len(events)-1].Kind != "worktree.setup" || events[len(events)-1].Detail != want {
		t.Fatalf("events = %+v %v", events, err)
	}
	if list, err := f.s.RunningSetups(f.ctx); err != nil || len(list) != 0 {
		t.Fatalf("running = %+v %v", list, err)
	}
	var seen []*Setup
	record := func(fr Framing) string {
		seen = append(seen, fr.Setup)
		return compose(fr)
	}
	ses := f.session(tk)
	a, err := f.s.NextAttempt(f.ctx, ses, record)
	if err != nil || a == nil || len(seen) != 1 || seen[0] == nil || *seen[0] != failed {
		t.Fatalf("first turn = %+v %v, setup %v", a, err, seen)
	}
	f.observe(ses, Observation{Kind: ObsPrompt, AttemptID: a.ID, Turn: 1})
	f.report(ses, a, "succeeded", false)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: 1, StopReason: "end_turn"})
	f.delegate("k2", "again", func(in *Delegate) { in.ContextID, in.Profile, in.Cwd = tk.ContextID, "", "" })
	if a, err := f.s.NextAttempt(f.ctx, ses, record); err != nil || a == nil || len(seen) != 2 || seen[1] != nil {
		t.Fatalf("second turn = %+v %v, setup %v", a, err, seen)
	}
}

func TestWorkspaceSetupDetailIsBounded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "b", withWorktree)
	long := strings.Repeat("é", 3000)
	if err := f.s.WorkspaceReady(f.ctx, tk.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{State: SetupRunning, Log: "/l"}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.WorkspaceSetupHeld(f.ctx, tk.Workspace.ID, long); err != nil {
		t.Fatal(err)
	}
	if w, _ := f.s.Workspace(f.ctx, tk.ContextID); utf8.RuneCountInString(w.Setup.Detail) != SetupDetailMax || !strings.HasSuffix(w.Setup.Detail, "é…") {
		t.Fatalf("held detail = %d runes", utf8.RuneCountInString(w.Setup.Detail))
	}
	if err := f.s.WorkspaceSetupDone(f.ctx, tk.Workspace.ID, Setup{State: SetupFailed, Detail: long, Log: "/l", Tail: strings.Repeat("ü", 5000)}); err != nil {
		t.Fatal(err)
	}
	w, err := f.s.Workspace(f.ctx, tk.ContextID)
	if err != nil || utf8.RuneCountInString(w.Setup.Detail) != SetupDetailMax || utf8.RuneCountInString(w.Setup.Tail) != SetupTailMax || !utf8.ValidString(w.Setup.Detail) {
		t.Fatalf("done = %d, %d runes %v", utf8.RuneCountInString(w.Setup.Detail), utf8.RuneCountInString(w.Setup.Tail), err)
	}
}
