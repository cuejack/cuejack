package host_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/host"
)

func TestAdapterLogInTheHostDirectory(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) {
		s.Profile.Provider = antigravity.Name
		s.Profile.Path = s.Profile.Adapter.Command[0]
		s.Profile.Adapter.Env["FAKE_ACP_UUID"] = "1"
	})
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-agy-log", "hello")
	e.phase(host.PhaseEnded)
	b, err := os.ReadFile(filepath.Join(e.dir, host.JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--log-file", filepath.Join(e.dir, host.HarnessLogFile)}
	found := false
	for _, line := range strings.Split(string(b), "\n") {
		var r struct {
			Type string `json:"type"`
			Data struct {
				Argv []string `json:"argv"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(line), &r) != nil || r.Type != "adapter_started" {
			continue
		}
		n := len(r.Data.Argv)
		if n < 2 || r.Data.Argv[n-2] != want[0] || r.Data.Argv[n-1] != want[1] {
			t.Fatalf("argv = %q", r.Data.Argv)
		}
		found = true
	}
	if !found {
		t.Fatal("no adapter start")
	}
}
