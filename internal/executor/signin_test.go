package executor_test

import (
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

// A task whose harness is signed out fails with the command to run, and no
// protocol text.
func TestSignedOutTaskSaysWhatToRun(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_SIGNED_OUT=session/new")
	e.shutdown()
	e.prof.Provider, e.prof.Path = "claude", "/bin/sh"
	e.daemon()
	d := e.wait(e.delegate("fake:report never"), "failed", state(task.Failed))
	const want = "The executor session did not take the turn: Claude Code asks for a sign-in. Run `claude auth login`."
	if d.Report == nil || d.Report.Summary != want {
		t.Fatalf("%+v", d.Report)
	}
}
