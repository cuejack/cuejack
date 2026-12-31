package host_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/testenv"
)

// cleanupRecord is the session_deleted or session_kept record, which close
// writes after closed.
func (e *env) cleanupRecord() (string, host.SessionCleanup) {
	e.t.Helper()
	for _, r := range e.records() {
		if r.Type == host.RecSessionDeleted || r.Type == host.RecSessionKept {
			var v host.SessionCleanup
			if err := json.Unmarshal(r.Data, &v); err != nil {
				e.t.Fatal(err)
			}
			return r.Type, v
		}
	}
	e.t.Fatalf("no cleanup record:\n%s", e.dump())
	return "", host.SessionCleanup{}
}

// Close never deletes while the adapter runs: with deletion asked it
// journals the pending record, and the delete-only host deletes once the
// adapter is gone, so the file the adapter writes at exit (as Claude Code
// writes its transcript) goes too; without the ask nothing is sent.
func TestCloseDefersTheDelete(t *testing.T) {
	t.Parallel()
	for _, asked := range []bool{true, false} {
		e := newEnv(t, nil)
		e.start("FAKE_ACP_DELETE=1", "FAKE_ACP_EXIT_WRITE=1")
		e.mustPrompt("task-1", "att-1", "nonce-del-1", "hello")
		e.phase(host.PhaseEnded)
		h, _ := e.hello()
		if _, err := e.call2(host.MethodClose, host.CloseParams{Control: ctl("task-1", "att-1"), DeleteSession: asked}); err != nil {
			t.Fatal(err)
		}
		e.waitStopped()
		typ, v := e.cleanupRecord()
		file := filepath.Join(e.agent, h.ACPSessionID+".json")
		b, _ := os.ReadFile(filepath.Join(e.agent, "deletes.log"))
		if written, _ := os.ReadFile(file); len(b) != 0 || !strings.Contains(string(written), `"exit":true`) {
			t.Fatalf("the close deleted %q, or the adapter wrote nothing at exit: %s", b, written)
		}
		if !asked {
			if typ != host.RecSessionKept || v.Reason != host.KeptNotAsked {
				t.Fatalf("not asked: %s %+v", typ, v)
			}
			continue
		}
		if typ != host.RecSessionKept || v.Reason != host.KeptDeferred || v.SessionID != h.ACPSessionID {
			t.Fatalf("asked: %s %+v", typ, v)
		}
		if out := e.deleteOnly(); out.Reason != "" || out.SessionID != h.ACPSessionID {
			t.Fatalf("delete-only = %+v\n%s", out, e.dump())
		}
		if exists(file) {
			t.Fatal("the session's file is back after the delete")
		}
	}
}

// A host restarted since the last turn has no adapter at close.
func TestCloseWithoutAnAdapterDefersTheDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start("FAKE_ACP_DELETE=1")
	e.mustPrompt("task-1", "att-1", "nonce-del-1", "hello")
	e.phase(host.PhaseEnded)
	e.killHost()
	e.start("FAKE_ACP_DELETE=1")
	if _, err := e.call2(host.MethodClose, host.CloseParams{Control: ctl("task-1", "att-1"), DeleteSession: true}); err != nil {
		t.Fatal(err)
	}
	e.waitStopped()
	if typ, v := e.cleanupRecord(); typ != host.RecSessionKept || v.Reason != host.KeptDeferred {
		t.Fatalf("%s %+v", typ, v)
	}
	out := e.deleteOnly()
	if out.Reason != "" || out.SessionID == "" {
		t.Fatalf("delete-only = %+v\n%s", out, e.dump())
	}
	if facts, err := host.Inspect(e.dir); err != nil || !facts.Deleted || !facts.Closed {
		t.Fatalf("journal = %+v %v", facts, err)
	}
	if again := e.deleteOnly(); again.SessionID != out.SessionID || e.count(host.RecSessionDeleted) != 1 {
		t.Fatalf("repeat = %+v", again)
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func TestDeleteOnlyHostRefusesAndKeeps(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-del-1", "hello")
	e.phase(host.PhaseEnded)
	e.killHost()
	// In its own process, as always: a fork of this test process while an
	// in-process delete held the lock would keep it from the next host.
	if err := e.deleteOnlyErr(); err == nil || !strings.Contains(err.Error(), "not closed") {
		t.Fatalf("delete-only of an open session: %v", err)
	}
	e.start()
	if _, err := e.call2(host.MethodClose, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	e.waitStopped()
	if out := e.deleteOnly(); out.Reason != host.KeptNotSupported {
		t.Fatalf("delete-only = %+v", out)
	}
}

// deleteOnly runs the delete-only host as the daemon does, with the
// test's host environment.
func (e *env) deleteOnly(extra ...string) host.SessionCleanup {
	e.t.Helper()
	cmd := exec.Command(e.bin, "__host", "--dir", e.dir, "--delete")
	cmd.Env = append(append(os.Environ(), roleEnv+"=host", testenv.EnvOwned+"="+e.owned), e.extra...)
	cmd.Env = append(cmd.Env, extra...)
	b, err := cmd.Output()
	var out host.SessionCleanup
	if err != nil || json.Unmarshal(b, &out) != nil {
		e.t.Fatalf("delete-only host: %v %s\n%s", err, b, e.dump())
	}
	return out
}

// deleteOnlyErr runs the delete-only host and returns its failure. An
// extra that starts with "--" is a flag; any other is an environment entry.
func (e *env) deleteOnlyErr(extra ...string) error {
	e.t.Helper()
	cmd := exec.Command(e.bin, "__host", "--dir", e.dir, "--delete")
	cmd.Env = append(append(os.Environ(), roleEnv+"=host", testenv.EnvOwned+"="+e.owned), e.extra...)
	for _, x := range extra {
		if strings.HasPrefix(x, "--") {
			cmd.Args = append(cmd.Args, x)
		} else {
			cmd.Env = append(cmd.Env, x)
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return errors.New(string(out))
	}
	return nil
}

// A host that crashed right after journaling closed may leave its adapter or
// a recorded descendant alive.
func TestDeleteOnlyHostWaitsForTheEarlierAdapter(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, brief, role string }{
		{"adapter", "fake:linger hello", "agent"},
		{"descendant", "fake:background", "background"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, nil)
			e.start("FAKE_ACP_DELETE=1", "CUEJACK_TEST_CRASH_AT="+host.RecClosed)
			e.mustPrompt("task-1", "att-1", "nonce-del-1", c.brief)
			e.phase(host.PhaseEnded)
			if c.role == "background" {
				e.eventually("descendant recorded", func() bool { return e.count(host.RecAdapterProcesses) > 0 })
			}
			_, _ = e.call2(host.MethodClose, host.CloseParams{Control: ctl("task-1", "att-1"), DeleteSession: true})
			e.waitStopped()
			if e.count(host.RecClosed) != 1 || e.count(host.RecSessionKept)+e.count(host.RecSessionDeleted) != 0 {
				t.Fatalf("journal after the crash:\n%s", e.dump())
			}
			n := len(e.records())
			if err := e.deleteOnlyErr(); err == nil || !strings.Contains(err.Error(), "still run") || strings.Contains(err.Error(), "follow-up") {
				t.Fatalf("delete-only host with %s alive: %v", c.name, err)
			}
			if len(e.records()) != n || e.count(host.RecAdapterStarted) != 1 {
				t.Fatalf("the refused delete-only host journaled:\n%s", e.dump())
			}
			e.killOwned(c.role)
			if out := e.deleteOnly(); out.Reason != "" {
				t.Fatalf("delete-only = %+v\n%s", out, e.dump())
			}
		})
	}
}
