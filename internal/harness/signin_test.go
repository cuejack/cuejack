package harness_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/testenv"
)

// Only the exact answer of each CLI, on its stream and with a failed exit,
// says that it is not signed in.
func TestSaysSignedOut(t *testing.T) {
	t.Parallel()
	const claudeOut, codexOut = `echo '{"loggedIn": false, "authMethod": "none"}'`, "echo 'Not logged in' >&2"
	const agyOut = "echo \"Error: not signed in; run 'antigravity login' to sign in\" >&2"
	const spaces = "head -c 20000 /dev/zero | tr '\\0' ' '"
	cl, co, ag := claude.Plugin{}.SignIn(), codex.Plugin{}.SignIn(), antigravity.Plugin{}.SignIn()
	for _, c := range []struct {
		name   string
		signIn harness.SignIn
		args   string
		script string
		env    string
		want   bool
	}{
		{"claude", cl, "auth status", claudeOut + "; exit 1", "", true},
		{"claude exit 0", cl, "auth status", claudeOut, "", false},
		{"claude signed in", cl, "auth status", `echo '{"loggedIn": true}'; exit 1`, "", false},
		{"claude no field", cl, "auth status", "echo '{}'; exit 1", "", false},
		{"claude old", cl, "auth status", "echo 'error: unknown command' >&2; exit 1", "", false},
		{"claude too long", cl, "auth status", claudeOut + "; " + spaces + "; exit 1", "", false},
		{"claude too long an error", cl, "auth status", claudeOut + "; " + spaces + " >&2; exit 1", "", false},
		{"codex", co, "login status", codexOut + "; exit 1", "CODEX_API_KEY=", true},
		{"codex exit 0", co, "login status", codexOut, "", false},
		{"codex key", co, "login status", codexOut + "; exit 1", "CODEX_API_KEY=synthetic", false},
		{"codex other stream", co, "login status", "echo 'Not logged in'; exit 1", "", false},
		{"codex split", co, "login status", "printf 'Not logged '; echo in >&2; exit 1", "", false},
		{"codex more", co, "login status", "echo warning >&2; " + codexOut + "; exit 1", "", false},
		{"agy", ag, "login --status", agyOut + "; exit 1", "", true},
		{"agy killed", ag, "login --status", agyOut + "; kill -9 $$", "", false},
		{"agy key", ag, "login --status", agyOut + "; exit 1", "GEMINI_API_KEY=synthetic", false},
		{"agy other words", ag, "login --status", "echo 'cannot tell whether you are not signed in' >&2; exit 2", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			bin := filepath.Join(t.TempDir(), "cli")
			ran := bin + ".ran"
			script := "#!/bin/sh\n: > \"$0.ran\"\n[ \"$*\" = '" + c.args + "' ] || exit 3\n" + c.script + "\n"
			if !strings.Contains(c.script, "exit") && !strings.Contains(c.script, "kill") {
				script += "exit 0\n"
			}
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			ask := func() bool {
				return c.signIn.SaysSignedOut(context.Background(), bin, []string{"PATH=/usr/bin:/bin", c.env})
			}
			started := func() bool { _, err := os.Stat(ran); return err == nil }
			got := ask()
			if strings.HasSuffix(c.env, "=synthetic") {
				if started() {
					t.Fatal("the CLI ran")
				}
			} else {
				// macOS can hold a new script's first start past the read's own
				// bound. An answer counts only when the script ran.
				testenv.Eventually(t, "the CLI to run", startHang, func() bool {
					if started() {
						return true
					}
					got = ask()
					return started()
				})
			}
			if got != c.want {
				t.Fatalf("%v, want %v", got, c.want)
			}
		})
	}
	if (harness.SignIn{}).SaysSignedOut(context.Background(), "/bin/sh", nil) || cl.SaysSignedOut(context.Background(), "/nonexistent/claude", nil) {
		t.Fatal("a statement without a CLI")
	}
}

// startHang bounds the wait for a script's first start: only a hang reaches it.
const startHang = time.Minute

// A CLI that ignores its end, with a helper that left its process group and
// holds the output, does not outlive the caller's bound.
func TestSaysSignedOutIsBounded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin, pid := filepath.Join(dir, "cli"), filepath.Join(dir, "pid")
	script := "#!/bin/sh\ntrap '' TERM INT HUP\n" +
		`/usr/bin/perl -e 'use POSIX; setpgid(0,0); my $p = shift; open F, ">", "$p.tmp"; print F $$; close F; rename "$p.tmp", $p; sleep 20' "${0%/*}/pid" &` + "\n" +
		"echo '{\"loggedIn\": false}'\nwhile :; do sleep 1; done\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan bool, 1)
	ask := func() {
		go func() { done <- claude.Plugin{}.SignIn().SaysSignedOut(ctx, bin, []string{"PATH=/usr/bin:/bin"}) }()
	}
	ask()
	testenv.Eventually(t, "the helper to start", startHang, func() bool {
		if _, err := os.Stat(pid); err == nil {
			return true
		}
		select {
		case got := <-done: // the read's own bound ended a start that macOS held
			if got {
				t.Fatal("an unfinished answer is a statement")
			}
			ask()
		default:
		}
		return false
	})
	defer func() { // the helper left the group, so the test ends it
		b, _ := os.ReadFile(pid)
		if n, err := strconv.Atoi(string(b)); err == nil {
			_ = syscall.Kill(n, syscall.SIGKILL)
		}
	}()
	cancel()
	select {
	case got := <-done:
		if got {
			t.Fatal("an unfinished answer is a statement")
		}
	case <-time.After(5 * time.Second): // the helper would hold it for 20 s
		t.Fatal("the read outlived its bound")
	}
}

// Codex's sign-in needs a browser on the same computer; the owner of a server
// gets the other command too.
func TestSignInHow(t *testing.T) {
	t.Parallel()
	for want, s := range map[string]harness.SignIn{
		"Run `claude auth login`.": claude.Plugin{}.SignIn(),
		"Run `codex login`, or `codex login --device-auth` on a computer without a browser.": codex.Plugin{}.SignIn(),
		"Sign in with its own command.": {},
	} {
		if got := s.How(); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
