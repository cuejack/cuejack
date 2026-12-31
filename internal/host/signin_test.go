package host_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/acp/acptest"
	"github.com/cuejack/cuejack/internal/host"
)

const claudeSignIn = "Claude Code asks for a sign-in. Run `claude auth login`."

// signedOut is a host whose adapter answers method with ACP's auth error.
func signedOut(t *testing.T, provider, method string, extra ...string) *env {
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider, s.Profile.Name = provider, "own-agent" })
	e.start(append(extra, "FAKE_ACP_SIGNED_OUT="+method)...)
	return e
}

// noAccount checks that no record has the adapter's text of the error.
func noAccount(e *env) {
	e.t.Helper()
	if b, err := os.ReadFile(filepath.Join(e.dir, "journal.jsonl")); err != nil || strings.Contains(string(b), acptest.SignedOutCanary) {
		e.t.Fatalf("%v\n%s", err, b)
	}
}

// ACP's auth error at the session's start is the cause and the command alone,
// also when it answers a model that the adapter resolves.
func TestAuthErrorAtTheStart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ provider, method, model, want string }{
		{"claude", "initialize", "", claudeSignIn},
		{"claude", "session/new", "", claudeSignIn},
		{"claude", "session/set_config_option", "b", claudeSignIn},
		{"codex", "session/new", "", "Codex asks for a sign-in. Run `codex login`, or `codex login --device-auth` on a computer without a browser."},
		{"", "session/new", "", "own-agent asks for a sign-in. Sign in with its own command."},
	} {
		e := newEnv(t, func(s *host.Spec) {
			s.Profile.Provider, s.Profile.Name, s.Profile.Model = c.provider, "own-agent", c.model
			if c.provider == "codex" {
				s.Profile.Path = "/nonexistent/codex" // a Codex profile names its binary; the fake adapter starts none
			}
		})
		e.start("FAKE_ACP_ALIASES=1", "FAKE_ACP_SIGNED_OUT="+c.method)
		if _, err := e.prompt("task-1", "att-1", "nonce-signed-out", "hello"); rpcCode(err) != acp.CodeAuthRequired || err.Error() != c.want || e.count(host.RecPromptIntent) != 0 {
			t.Fatalf("%+v: %v\n%s", c, err, e.dump())
		}
		noAccount(e)
	}
}

func TestAuthErrorInATurn(t *testing.T) {
	t.Parallel()
	e := signedOut(t, "claude", "session/prompt")
	e.mustPrompt("task-1", "att-1", "nonce-signed-out", "hello")
	e.eventually("idle", func() bool { return e.count(host.RecIdle) == 1 })
	if idle := e.last(host.RecIdle); idle["harnessError"] != claudeSignIn {
		t.Fatalf("idle %v", idle)
	}
	noAccount(e)
}

func TestAuthErrorOfASteer(t *testing.T) {
	t.Parallel()
	e := signedOut(t, "claude", "_session/steering", "FAKE_ACP_STEER=1")
	e.mustPrompt("task-1", "att-1", "nonce-signed-out", "fake:steerable")
	e.eventually("the steer's answer", func() bool {
		v, err := e.steer("task-1", "att-1", "msg-1", "more")
		return err == nil && v.Outcome == host.SteerQueued && strings.HasSuffix(v.Reason, claudeSignIn)
	})
	noAccount(e)
}

// The resume falls back to a load, and the record says why.
func TestAuthErrorOfAResume(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Provider = "claude" })
	e.start("FAKE_ACP_RESUME=1")
	e.mustPrompt("task-1", "att-1", "nonce-before", "hello")
	e.phase(host.PhaseEnded)
	e.mustSleep()
	e.killHost()
	e.start("FAKE_ACP_RESUME=1", "FAKE_ACP_SIGNED_OUT=session/resume")
	e.mustPrompt("task-2", "att-2", "nonce-after", "hello")
	if got, _ := e.last(host.RecSessionLoaded)["resumeError"].(string); !strings.HasSuffix(got, claudeSignIn) {
		t.Fatalf("resume error %v\n%s", got, e.dump())
	}
	noAccount(e)
}
