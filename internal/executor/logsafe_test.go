package executor_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// The repository's config holds a private value that git's stderr shows.
func TestWorkspaceTroubleKeepsNoGitText(t *testing.T) {
	const canary = "canary-Wg5n-token"
	e := newEnv(t)
	tk := e.delegate("fake:report")
	e.wait(tk, "completed", state(task.Completed))
	e.shutdown()
	config := filepath.Join(e.work, ".git", "config")
	original, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, append(original, []byte("\n[core]\nrepositoryformatversion = "+canary+"\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	raw := worktree.Check(e.ctx, worktree.Plan{Root: filepath.Join(e.root, "worktrees"), Repo: e.work, Path: tk.Workspace.Path})
	if raw == nil {
		t.Fatal("the check passed")
	}
	for _, err := range []error{raw, fmt.Errorf("outer: %w", raw), fmt.Errorf("a: %w; b: %w", fmt.Errorf("n: %w", raw), os.ErrNotExist)} {
		if got := redact.Cause(err); strings.Contains(got, canary) || err.Error() != "" && strings.Contains(err.Error(), canary) {
			t.Fatalf("Cause %q, text %q", got, err.Error())
		}
	}
	e.daemon()
	next := e.delegate("fake:report next", inContext(tk))
	d := e.wait(next, "failed", state(task.Failed))
	if d.Workspace == nil || d.Workspace.Detail == "" || strings.Contains(d.Workspace.Detail, canary) || !strings.Contains(d.Workspace.Detail, "exit 128") ||
		strings.Contains(e.logged.String(), canary) {
		t.Fatalf("workspace %+v\nlog %s", d.Workspace, e.logged.String())
	}
	if err := os.WriteFile(config, original, 0o600); err != nil {
		t.Fatal(err)
	}
	fixed := e.wait(e.delegate("fake:report repaired", inContext(tk)), "completed after the repair", state(task.Completed))
	if fixed.Workspace.Detail != "" {
		t.Fatal(fixed.Workspace.Detail)
	}
}

// The pre-wake fails at initialize with a canary in the adapter's message.
func TestPrewakeFailureLogKeepsNoAdapterText(t *testing.T) {
	const canary = "canary-Pw3k-token"
	e := sleepEnv(t, 2)
	e.shutdown()
	marker := filepath.Join(e.agent, "fail-now")
	e.prof.Adapter.Command = []string{"/bin/sh", "-c", `if [ -f "$1" ]; then export FAKE_ACP_FAIL=initialize FAKE_ACP_FAIL_TEXT=` + canary + `; fi; shift; exec "$@"`,
		"probe", marker, e.bin}
	e.daemon()
	tk := sleepingExecutor(e, 100)
	if err := os.WriteFile(marker, []byte("fail"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.readTask(tk.ID)
	const want = "pre-wake: rpc error -32016: adapter unavailable: initialize: rpc error -32603"
	e.eventually("the failed pre-wake's log line", func() bool { return strings.Contains(e.logged.String(), want) })
	if strings.Contains(e.logged.String(), canary) {
		t.Fatal(e.logged.String())
	}
}
