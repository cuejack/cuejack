package host_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
)

func TestSessionTitleBeforeFirstPrompt(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"1", "", "error"} {
		t.Run("title="+mode, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(s *host.Spec) { s.Profile.Provider, s.Title = "claude", "Review\n the  branch" })
			e.start("FAKE_ACP_TITLE=" + mode)
			e.mustPrompt("task-1", "att-1", "nonce-title-1", "hello")
			e.phase(host.PhaseEnded)
			b, _ := os.ReadFile(filepath.Join(e.agent, "titles.log"))
			lines := strings.Split(strings.TrimSpace(string(b)), "\n")
			h, _ := e.hello()
			if mode == "" {
				if len(b) != 0 {
					t.Fatalf("set_title without the capability: %q", b)
				}
				return
			}
			if want := h.ACPSessionID + " Review the branch prompts=0"; len(lines) != 1 || lines[0] != want {
				t.Fatalf("titles.log %q, want %q", b, want)
			}
			log, _ := os.ReadFile(filepath.Join(e.dir, "host.log"))
			if failed := strings.Contains(string(log), "session/set_title failed"); failed != (mode == "error") {
				t.Fatalf("host.log %q", log)
			}
			if e.promptsSent("nonce-title-1") != 1 {
				t.Fatal("the turn did not run once")
			}
			if mode == "1" {
				// A new adapter loads the session: no second name.
				e.mustSleep()
				e.mustPrompt("task-1", "att-2", "nonce-title-3", "again")
				e.phase(host.PhaseEnded)
				if again, _ := os.ReadFile(filepath.Join(e.agent, "titles.log")); string(again) != string(b) {
					t.Fatalf("titles.log after a load %q", again)
				}
			}
		})
	}
}

func TestSessionTitleNoneWithoutSpecTitle(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start("FAKE_ACP_TITLE=1")
	e.mustPrompt("task-1", "att-1", "nonce-title-2", "hello")
	e.phase(host.PhaseEnded)
	if b, _ := os.ReadFile(filepath.Join(e.agent, "titles.log")); len(b) != 0 {
		t.Fatalf("set_title without a title: %q", b)
	}
}

// A short setup budget, an adapter that never answers set_title and a
// required model.
func TestUnansweredTitleLeavesSetupItsBudget(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Model, s.Title = "fake-b", "Review the branch" })
	e.start("FAKE_ACP_TITLE=hang", "CUEJACK_TEST_SETUP_TIMEOUT=1s")
	e.mustPrompt("task-1", "att-1", "nonce-title-hang", "hello")
	v := e.phase(host.PhaseEnded)
	if v.Settings["model"] != "fake-b" {
		t.Fatalf("settings %v\n%s", v.Settings, e.dump())
	}
	if e.promptsSent("nonce-title-hang") != 1 {
		t.Fatal("the first prompt did not run once")
	}
	b, _ := os.ReadFile(filepath.Join(e.agent, "titles.log"))
	if h, _ := e.hello(); strings.TrimSpace(string(b)) != h.ACPSessionID+" Review the branch prompts=0" {
		t.Fatalf("titles.log %q", b)
	}
}
