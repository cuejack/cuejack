package host_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
)

// backgroundJob waits for the fake's background job, in a group of its own,
// and for the listing that records it as the adapter's descendant.
func (e *env) backgroundJob() int {
	e.t.Helper()
	pid := e.waitPID("background.pid")
	e.eventually("the job in the journal", func() bool {
		for _, r := range e.records() {
			if r.Type == host.RecAdapterProcesses && strings.Contains(string(r.Data), fmt.Sprintf(`"pid":%d,`, pid)) {
				return true
			}
		}
		return false
	})
	return pid
}

// The adapter says that its agent process ended in the turn and lives on
// without the session. The host stops that adapter with what it left before
// the turn's end, says so in plain words, and the next prompt resumes the
// session in a new adapter. No prompt is sent again.
func TestAdapterThatLostItsAgentIsReplaced(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"claude", ""} {
		t.Run("provider="+provider, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(s *host.Spec) { s.Profile.Provider = provider })
			e.start("FAKE_ACP_RESUME=1", "FAKE_ACP_AGENT_NAME=@agentclientprotocol/claude-agent-acp")
			e.mustPrompt("task-1", "att-1", "nonce-dies-1", "fake:background fake:agent-dies")
			e.phase(host.PhaseEnded)
			e.eventually("idle", func() bool { return e.count(host.RecIdle) == 1 })
			idle := e.last(host.RecIdle)
			if idle["harnessError"] != "Its agent process had ended, so this message did not get a normal answer. Look at what it did before you send it again: "+
				"the next message starts it with its memory." || idle["background"] != nil || idle["backgroundUnknown"] != nil {
				t.Fatalf("idle = %v", idle)
			}
			if e.count(host.RecAdapterExited) != 1 || syscall.Kill(e.waitPID("background.pid"), 0) == nil {
				t.Fatalf("the lost adapter or its job lives on\n%s", e.dump())
			}
			e.mustPrompt("task-1", "att-2", "nonce-dies-2", "again")
			if v := e.phase(host.PhaseEnded); v.Error != "" {
				t.Fatalf("the next turn = %+v", v)
			}
			if m := e.last(host.RecSessionLoaded); m["method"] != "session/resume" {
				t.Fatalf("the session was not resumed: %v", m)
			}
			if history, _ := e.fakeSession(); len(history) != 2 || e.promptsSent("nonce-dies-1") != 1 || e.promptsSent("nonce-dies-2") != 1 {
				t.Fatalf("history %q", history)
			}
		})
	}
}

// The agent process ended between two turns: the adapter answers the next
// prompt that it has no such session. That prompt is not sent again, since
// the answer does not prove that nothing ran; the one after it resumes.
func TestPromptWithoutASessionIsNotSentAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start("FAKE_ACP_RESUME=1")
	e.mustPrompt("task-1", "att-1", "nonce-gone-1", "fake:agent-dies-after")
	e.phase(host.PhaseEnded)
	e.mustPrompt("task-1", "att-2", "nonce-gone-2", "again")
	e.phase(host.PhaseEnded)
	e.eventually("idle", func() bool { return e.count(host.RecIdle) == 2 })
	if got := e.last(host.RecIdle)["harnessError"]; got != "Its agent process had ended, so this message did not get a normal answer. "+
		"Cuejack recorded no text, tool call or report for it, but cannot rule work out: the next message starts it with its memory." {
		t.Fatalf("harness error %q", got)
	}
	if e.count(host.RecAdapterStarted) != 1 || e.count(host.RecAdapterExited) != 1 || e.promptsSent("nonce-gone-2") != 0 {
		t.Fatal(e.dump())
	}
	e.mustPrompt("task-1", "att-3", "nonce-gone-3", "and again")
	if v := e.phase(host.PhaseEnded); v.Error != "" || e.promptsSent("nonce-gone-3") != 1 || e.promptsSent("nonce-gone-2") != 0 {
		t.Fatalf("turn = %+v\n%s", v, e.dump())
	}
}

// A stop that could not list the processes proves nothing: the turn is
// uncertain, and no adapter starts beside what may still run.
func TestUnprovedStopOfALostAgentIsUncertain(t *testing.T) {
	t.Parallel()
	psDir := t.TempDir()
	stub := "#!/bin/sh\n[ \"$1\" = -A ] && exit 1\nexec /bin/ps \"$@\"\n"
	if err := os.WriteFile(filepath.Join(psDir, "ps"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, claudeSpec)
	e.start("PATH=" + psDir + ":/usr/bin:/bin")
	e.mustPrompt("task-1", "att-1", "nonce-unproved-1", "fake:agent-dies")
	e.phase(host.PhaseUncertain)
	if _, err := e.prompt("task-1", "att-2", "nonce-unproved-2", "again"); rpcCode(err) != host.CodeBlocked {
		t.Fatalf("prompt = %v", err)
	}
	if e.count(host.RecAdapterStarted) != 1 || e.count(host.RecTurnEnd) != 0 || e.count(host.RecIdle) != 0 {
		t.Fatal(e.dump())
	}
}

// A recorded program that an earlier host's adapter left is not signalled:
// the refusal names it and says what to do.
func TestLeftProgramIsNamed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.RecoveryMillis = 300 })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-named-1", "fake:background")
	e.phase(host.PhaseEnded)
	job := e.backgroundJob()
	e.killHost()
	e.start()
	_, err := e.prompt("task-1", "att-2", "nonce-named-2", "again")
	if rpcCode(err) != host.CodeUnavailable || !strings.HasSuffix(err.Error(), fmt.Sprintf("still running: %d (sleep). End these programs, then send a follow-up in the context", job)) {
		t.Fatalf("prompt = %v", err)
	}
	if syscall.Kill(job, 0) != nil {
		t.Fatal("an earlier host's program was signalled")
	}
}

// An idle adapter that exits by itself has no stop. The next prompt ends what
// it left, since this host started it, and runs.
func TestNextPromptEndsWhatAnExitedAdapterLeft(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-left-1", "fake:background")
	e.phase(host.PhaseEnded)
	job := e.backgroundJob()
	e.signal(int(e.last(host.RecAdapterStarted)["pid"].(float64)), syscall.SIGKILL)
	e.eventually("the adapter's exit", func() bool { return e.count(host.RecAdapterExited) == 1 })
	if syscall.Kill(job, 0) != nil {
		t.Fatal("the job ended with its adapter: the case is not tested")
	}
	e.mustPrompt("task-1", "att-2", "nonce-left-2", "again")
	e.phase(host.PhaseEnded)
	if syscall.Kill(job, 0) == nil {
		t.Fatal("the job lives beside the new adapter")
	}
}
