package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness/codex/codextest"
)

// The consent is said before the write and the result after it; a removal is
// main's, and status and removal start no app-server.
func TestIntegrateRecordsTheTrustOnce(t *testing.T) {
	state, _, config := integrateHome(t)
	log := codextest.Hooks(t)
	apps := func() int { b, _ := os.ReadFile(log); return strings.Count(string(b), "initialize\n") }
	args := []string{"integrate", "codex"}
	out, stderr, err := run(state, args...)
	if err != nil || !strings.Contains(stderr, config+": the trust in Cuejack's hooks. This setup is your consent") || !strings.Contains(out, "hooks: Codex trusts Cuejack's hooks: userPromptSubmit, stop, ") {
		t.Fatalf("%v\n%s\n%s", err, out, stderr)
	}
	installed, _ := os.ReadFile(config)
	for _, extra := range [][]string{{"--dry-run"}, {"--dry-run", "--json"}} {
		out, _, err := run(state, append(args, extra...)...)
		if err != nil || !strings.Contains(out, "the install also asks Codex to record the trust in Cuejack's hooks where it is missing") || strings.Contains(out, "the integration is current") {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	// A trust that is written alone is a change too.
	b := string(installed)
	if err := os.WriteFile(config, []byte(strings.ReplaceAll(b, "trusted_hash = \"sha256:", "trusted_hash = \"sha256:0")), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		out, _, err = run(state, append(args, "--json")...)
		var said struct {
			Changed   bool
			HookTrust struct{ State string }
		}
		if err != nil || json.Unmarshal([]byte(out), &said) != nil || said.Changed != want || said.HookTrust.State != "trusted" {
			t.Fatalf("%v %v\n%s", want, err, out)
		}
	}
	before := apps()
	if out, _, err := run(state, "integrate", "status", "--client", "codex"); err != nil || !strings.Contains(out, "cuejack integrate codex asks Codex to record its trust in the Cuejack hooks") || !strings.Contains(out, "/hooks in the Codex CLI") {
		t.Fatalf("%v\n%s", err, out)
	}
	out, _, err = run(state, "integrate", "codex", "--remove")
	left, _ := os.ReadFile(config)
	if err != nil || apps() != before || !strings.Contains(out, "They allow nothing by themselves") || strings.Contains(string(left), "[[hooks.") || !strings.Contains(string(left), "trusted_hash") {
		t.Fatalf("%v, %d app-servers\n%s\n%s", err, apps()-before, out, left)
	}
}

// A setup leaves the trust to the owner only when Codex did not take it in this run.
func TestSetupNamesTheTrustThatCodexDidNotTake(t *testing.T) {
	state, _, _ := integrateHome(t)
	codextest.Hooks(t)
	e := &env{plugins: harnesses, dir: state, stdout: io.Discard, stderr: io.Discard}
	for _, mode := range []string{"old", "", "old"} {
		t.Setenv("CODEX_HOOKS", mode)
		left, err := setupCodex(e)
		if err != nil || strings.Contains(strings.Join(left, "\n"), "Cuejack could not record Codex's trust") != (mode == "old") {
			t.Fatalf("%q: %v %q", mode, err, left)
		}
	}
}

// The trust is the last step: when the skill fails, Codex was not asked for it.
func TestAFailedSkillRecordsNoTrust(t *testing.T) {
	state, _, config := integrateHome(t)
	log := codextest.Hooks(t)
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), ".agents"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := run(state, "integrate", "codex")
	b, _ := os.ReadFile(config)
	calls, _ := os.ReadFile(log)
	if err == nil || !strings.Contains(err.Error(), "the skill step failed") || !strings.Contains(string(b), "[[hooks.") || strings.Contains(string(calls), "hooks/list") {
		t.Fatalf("%v\n%s\n%s", err, b, calls)
	}
}
