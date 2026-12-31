package host_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/testenv"
)

// deleteCanceledEnv makes a delete-only host of this test binary run with
// a context the daemon's stop already ended.
const deleteCanceledEnv = "CUEJACK_TEST_DELETE_CANCELED"

func TestAutomaticDeleteStoppedKeepsTheFiles(t *testing.T) {
	t.Parallel()
	gem := t.TempDir()
	e := newEnv(t, func(s *host.Spec) {
		s.Profile.Provider = antigravity.Name
		s.Profile.Path = s.Profile.Adapter.Command[0]
		s.Profile.Config = map[string]any{antigravity.GeminiDirKey: gem}
		s.Profile.Adapter.Env["FAKE_ACP_UUID"] = "1"
	})
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-agy-1", "hello")
	e.phase(host.PhaseEnded)
	if _, err := e.call2(host.MethodClose, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	e.waitStopped()
	facts, err := host.Inspect(e.dir)
	if err != nil || !facts.Closed || facts.SessionID == "" {
		t.Fatalf("facts %+v %v", facts, err)
	}
	child := "00000000-0000-4000-8000-000000000001"
	// agy keeps its data in <geminiDir>/antigravity-cli.
	data := filepath.Join(gem, "antigravity-cli")
	files := []string{"conversations/" + facts.SessionID + ".db", "conversations/" + child + ".db"}
	run := func(extra ...string) host.SessionCleanup {
		t.Helper()
		cmd := exec.Command(e.bin, "__host", "--dir", e.dir, "--delete", "--auto")
		cmd.Env = append(append(append(os.Environ(), roleEnv+"=host", testenv.EnvOwned+"="+e.owned), e.extra...), extra...)
		b, err := cmd.Output()
		var out host.SessionCleanup
		if err != nil || json.Unmarshal(b, &out) != nil {
			t.Fatalf("delete-only host: %v %s\n%s", err, b, e.dump())
		}
		return out
	}
	// A delete that finds none of the session's files is not recorded
	// deleted: the session is kept with the reason, and a later try still
	// runs.
	if out := run(); out.Reason != host.KeptHarnessError || !strings.Contains(out.Error, "nothing was removed") {
		t.Fatalf("delete with no files = %+v", out)
	}
	for _, rel := range files {
		p := filepath.Join(data, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// No index: the child is found by nothing, so only the parent's file
	// would go; the stopped delete removes neither.
	if out := run(deleteCanceledEnv + "=1"); out.Reason != host.KeptInterrupted || out.Note != "" {
		t.Fatalf("stopped delete = %+v", out)
	}
	for _, rel := range files {
		if !exists(filepath.Join(data, filepath.FromSlash(rel))) {
			t.Fatalf("a stopped delete removed %s", rel)
		}
	}
	if facts, err := host.Inspect(e.dir); err != nil || facts.Deleted {
		t.Fatalf("after the stop: %+v %v", facts, err)
	}
	// The next try deletes the session's own file.
	if out := run(); out.Reason != "" || exists(filepath.Join(data, filepath.FromSlash(files[0]))) {
		t.Fatalf("the next try = %+v", out)
	}
}
