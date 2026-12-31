package codex

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness/codex/codextest"
)

const ownHook = "[[hooks.Stop]]\nhooks = [{ type = \"command\", command = \"echo mine\" }]\n\n[hooks.state.\"/x:stop:9:0\"]\ntrusted_hash = 'sha256:aa'  # mine\n"

var trustEntry = regexp.MustCompile(`\n\[hooks\.state\."[^\n]*config\.toml:[^\n]*\]\n(\w+ = .*\n)+`)

// installedIn is an installed block with the owner's text before it.
func installedIn(t *testing.T, own string) Entry {
	t.Helper()
	e := entry(home(t, &own))
	e.TokenHook = true
	if _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestInstallTrustsExactlyTheHooksOfTheBlock(t *testing.T) {
	log := codextest.Hooks(t)
	e := installedIn(t, ownHook)
	installed := read(t, ConfigPath(e.CodexHome))
	trust := func(saved bool) {
		t.Helper()
		if got := trustHooks(t.Context(), os.Environ(), e); got.State != "trusted" || got.saved != saved {
			t.Fatalf("%+v", got)
		}
	}
	trust(true)
	text := read(t, ConfigPath(e.CodexHome))
	entries := trustEntry.FindAllString(text, -1)
	// The owner's Stop hook is the first of its event, so Cuejack's is the second.
	if len(entries) != len(HookEvents)+1 || strings.Contains(text, "config.toml:stop:0:0") || trustEntry.ReplaceAllString(text, "") != installed {
		t.Fatalf("config:\n%s", text)
	}
	trust(false)
	if strings.Count(read(t, log), "config/batchWrite") != 1 || read(t, ConfigPath(e.CodexHome)) != text {
		t.Fatal("a repeat wrote:\n" + read(t, log))
	}
	// An update changes a hook, and the owner turned another off.
	text = regexp.MustCompile(`(permission_request:0:0"\]\ntrusted_hash = "sha256:)..`).ReplaceAllString(text, "${1}--")
	text = strings.Replace(text, "config.toml:stop:1:0\"]\n", "config.toml:stop:1:0\"]\nenabled = false\n", 1)
	if err := os.WriteFile(ConfigPath(e.CodexHome), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	trust(true)
	if got := read(t, ConfigPath(e.CodexHome)); strings.Contains(got, "sha256:--") || !strings.Contains(got, "config.toml:stop:1:0\"]\nenabled = false\n") {
		t.Fatalf("config:\n%s", got)
	}
}

// Whatever makes it unclear which hook is ours, or what Codex took, nothing is trusted.
func TestTrustIsLeftToTheOwner(t *testing.T) {
	twin := "[[hooks.Interrupt]]\nhooks = [{ type = \"mcp_tool\", server = \"cuejack\", tool = \"hook\", timeout = 3, input = { x = \"y\" } }]\n"
	for _, c := range []struct{ mode, own, why string }{
		{"old", "", "too old"},
		{"refuse", "", "config is managed"},
		{"forget", "", "did not keep it"},
		{"errors", "", "could not read all"},
		{"reshape", "", "which stop hook is Cuejack's is not clear"},
		{"change", "", "changed meanwhile"},
		{"changed", "", "changed meanwhile"},
		{"", twin, "which interrupt hook is Cuejack's is not clear"},
	} {
		t.Run(c.mode, func(t *testing.T) {
			t.Setenv("CODEX_HOOKS", c.mode)
			log := codextest.Hooks(t)
			e := installedIn(t, c.own)
			got := trustHooks(t.Context(), os.Environ(), e)
			if got.State != "unrecorded" || !strings.Contains(got.Detail, "If Codex asks at its next start, review the hooks there") || !strings.Contains(got.Detail, c.why) || strings.Contains(read(t, ConfigPath(e.CodexHome)), "trusted_hash") {
				t.Fatalf("%+v\n%s", got, read(t, ConfigPath(e.CodexHome)))
			}
			if wrote := strings.Contains(read(t, log), "config/batchWrite"); wrote != (c.mode == "refuse" || c.mode == "forget") {
				t.Fatal(read(t, log))
			}
		})
	}
	// A block that is not ours as written is not even listed.
	log := codextest.Hooks(t)
	e := installedIn(t, "")
	text := strings.Replace(read(t, ConfigPath(e.CodexHome)), `turn_id = "`, `turn_id = "x`, 1)
	if err := os.WriteFile(ConfigPath(e.CodexHome), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := trustHooks(t.Context(), os.Environ(), e); got.State != "unrecorded" || strings.Contains(read(t, log), "hooks/list") {
		t.Fatalf("%+v\n%s", got, read(t, log))
	}
}

// A hook that this Codex does not list for the owner's config.toml gets no trust and
// is not named as trusted; the others are.
func TestTrustNamesOnlyWhatCodexLists(t *testing.T) {
	for _, mode := range []string{"missing", "project", "elsewhere"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("CODEX_HOOKS", mode)
			codextest.Hooks(t)
			e := installedIn(t, "")
			got := trustHooks(t.Context(), os.Environ(), e)
			if got.State != "trusted" || strings.Contains(got.Detail, "stop") || !strings.Contains(got.Detail, "sessionStart") || strings.Contains(read(t, ConfigPath(e.CodexHome)), ":stop:") {
				t.Fatalf("%+v\n%s", got, read(t, ConfigPath(e.CodexHome)))
			}
		})
	}
}

func TestTrustIsBoundedInTime(t *testing.T) {
	if hookTrustBudget != 15*time.Second {
		t.Fatal(hookTrustBudget)
	}
	hookTrustBudget = 2 * time.Second
	defer func() { hookTrustBudget = 15 * time.Second }()
	t.Setenv("CODEX_HOOKS", "hang")
	log := codextest.Hooks(t)
	e := installedIn(t, "")
	done := make(chan hookTrust, 1)
	go func() { done <- trustHooks(t.Context(), os.Environ(), e) }()
	select {
	case got := <-done:
		if got.State != "unrecorded" {
			t.Fatalf("%+v", got)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the call goes on over its budget")
	}
	pid, err := strconv.Atoi(read(t, log+".pid"))
	if err != nil || syscall.Kill(pid, 0) == nil {
		t.Fatal("the app-server still runs", pid, err)
	}
}
