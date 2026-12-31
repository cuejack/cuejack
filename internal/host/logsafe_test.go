package host_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
)

// canary stands for a credential in an adapter's error message and data.
const canary = "canary-Hx9q-token"

func TestTitleFailureLogKeepsNoAdapterText(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider, s.Title = "claude", "Review" })
	e.start("FAKE_ACP_TITLE=1", "FAKE_ACP_FAIL=session/set_title", "FAKE_ACP_FAIL_TEXT="+canary)
	e.mustPrompt("task-1", "att-1", "nonce-title-canary", "hello")
	e.phase(host.PhaseEnded)
	var log []byte
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(string(log), "session/set_title failed"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("host.log %q", log)
		}
		log, _ = os.ReadFile(filepath.Join(e.dir, "host.log"))
	}
	if strings.Contains(string(log), canary) || !strings.Contains(string(log), "rpc error -32603") {
		t.Fatalf("host.log %q", log)
	}
}

func TestDeleteFailureRecordKeepsNoAdapterText(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start("FAKE_ACP_DELETE=1", "FAKE_ACP_FAIL=session/delete", "FAKE_ACP_FAIL_TEXT="+canary)
	e.mustPrompt("task-1", "att-1", "nonce-del-canary", "hello")
	e.phase(host.PhaseEnded)
	if _, err := e.call2(host.MethodClose, host.CloseParams{Control: ctl("task-1", "att-1"), DeleteSession: true}); err != nil {
		t.Fatal(err)
	}
	e.waitStopped()
	out := e.deleteOnly()
	if out.Reason != host.KeptError || out.Error != "rpc error -32603" {
		t.Fatalf("delete-only = %+v\n%s", out, e.dump())
	}
}
