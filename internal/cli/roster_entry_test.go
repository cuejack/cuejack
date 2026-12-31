package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
)

// With a Codex that has the token hook event and with one that does not.
func TestTheRosterJudgesAnIntegratedHomeAsIntegrateStatusDoes(t *testing.T) {
	p, _ := harnesses.Get(codex.Name)
	e := p.(harness.Enumerator)
	for _, version := range []string{"0.163.0", "0.167.1"} {
		t.Run(version, func(t *testing.T) {
			state, home, _ := integrateHome(t)
			fakeCodex(t, version)
			if out, stderr, err := run(state, "integrate", "codex", "--command", "/opt/bin/cuejack"); err != nil {
				t.Fatalf("%v %s %s", err, out, stderr)
			}
			address, _ := json.Marshal(codex.Address{CodexHome: home})
			daemon := harness.Daemon{StateDir: state, Binary: "/opt/bin/cuejack"}
			if st := codexStatusOf(t, state); !st.Entry.Current {
				t.Fatalf("status: %+v", st.Entry)
			}
			if ids, err := e.Enumerate(context.Background(), nil, address, daemon); err != nil || len(ids) != 0 {
				t.Fatalf("roster: %v %v", ids, err)
			}
			// Another Codex on PATH: both see the hooks differ.
			other := map[string]string{"0.163.0": "0.167.1", "0.167.1": "0.163.0"}[version]
			fakeCodex(t, other)
			if st := codexStatusOf(t, state); st.Entry.Current || len(st.Entry.Differs) != 1 || st.Entry.Differs[0].Part != "hooks" {
				t.Fatalf("status after %s: %+v", other, st.Entry)
			}
			if ids, err := e.Enumerate(context.Background(), nil, address, daemon); err != nil || len(ids) != 0 {
				t.Fatalf("roster after %s: %v %v", other, ids, err)
			}
		})
	}
}

func TestTheRosterJudgmentStartsNoProcess(t *testing.T) {
	p, _ := harnesses.Get(codex.Name)
	e := p.(harness.Enumerator)
	for _, version := range []string{"0.163.0", "0.167.1"} {
		t.Run(version, func(t *testing.T) {
			state, home, _ := integrateHome(t)
			fakeCodex(t, version)
			if out, stderr, err := run(state, "integrate", "codex", "--command", "/opt/bin/cuejack"); err != nil {
				t.Fatalf("%v %s %s", err, out, stderr)
			}
			// From now on a run of codex leaves a marker.
			bin := t.TempDir()
			marker := filepath.Join(bin, "ran")
			script := "#!/bin/sh\n: > '" + marker + "'\nsleep 0.4\necho 'codex-cli 0.163.0'\n"
			if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			address, _ := json.Marshal(codex.Address{CodexHome: home})
			daemon := harness.Daemon{StateDir: state, Binary: "/opt/bin/cuejack"}
			cancelled, cancel := context.WithCancel(context.Background())
			cancel()
			// The marker, not the time taken, shows that codex never ran.
			for _, ctx := range []context.Context{cancelled, context.Background()} {
				if _, err := e.Enumerate(ctx, nil, address, daemon); err != nil {
					t.Fatalf("roster: %v", err)
				}
			}
			if _, err := os.Stat(marker); err == nil {
				t.Fatal("the roster ran codex")
			}
		})
	}
}
