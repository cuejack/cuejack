package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// copyRepoFiles copies the repository files that scripts/heavy-lane.sh
// needs into a new git repository: the snippet, go-check.sh, go.mod,
// go.sum and the helper's source without its tests.
func copyRepoFiles(t *testing.T, root string) {
	t.Helper()
	src, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"scripts/heavy-lane.sh", "scripts/heavy_lane.py", "scripts/go-check.sh", "go.mod", "go.sum"}
	sources, _ := filepath.Glob(filepath.Join(src, "scripts/heavyslot/*.go"))
	for _, s := range sources {
		if !strings.HasSuffix(s, "_test.go") {
			names = append(names, filepath.Join("scripts/heavyslot", filepath.Base(s)))
		}
	}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			t.Fatal(err)
		}
		writeFiles(t, root, map[string]string{name: string(data)})
	}
	os.Chmod(filepath.Join(root, "scripts/go-check.sh"), 0o755)
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}

// A script that sources scripts/heavy-lane.sh, run outside the lane, runs
// itself again in the heavy lane with its arguments and exit status; with
// the helper's mark (under a make target) it runs at once and builds
// nothing. HOME is the test's own, so the lane's lock is private.
func TestScriptTakesTheHeavyLaneItself(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go tool")
	}
	root := t.TempDir()
	copyRepoFiles(t, root)
	writeFiles(t, root, map[string]string{"apps/ios/scripts/probe.sh": `#!/bin/sh
. "$(dirname "$0")/../../../scripts/heavy-lane.sh"
set -eu
echo "lane=${HEAVYSLOT_LANE:-none} args=$*"
exit 7
`})
	home := t.TempDir()
	gocache, _ := exec.Command("go", "env", "GOCACHE").Output()
	env := []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"GOCACHE=" + strings.TrimSpace(string(gocache)), "GOFLAGS=", "GOTOOLCHAIN=local", "HEAVYSLOT_LANE=", parallelEnv + "=", holdsEnv + "="}
	run := func(extra ...string) (string, int) {
		cmd := exec.Command("sh", "apps/ios/scripts/probe.sh", "a", "b c")
		cmd.Dir = root
		cmd.Env = append(append(os.Environ(), env...), extra...)
		out, err := cmd.CombinedOutput()
		code := 0
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return string(out), code
	}
	out, code := run()
	if code != 7 || !strings.Contains(out, "lane=heavy args=a b c") {
		t.Fatalf("outside the lane: exit %d, output:\n%s", code, out)
	}
	config := filepath.Join(home, ".config")
	if runtime.GOOS == "darwin" {
		config = filepath.Join(home, "Library", "Application Support")
	}
	if data, err := os.ReadFile(filepath.Join(config, lockDir, heavyFile(t)+holdsSuffix)); err != nil || !strings.Contains(string(data), `"target":"probe.sh"`) {
		t.Fatalf("the heavy lane's log = %q, %v", data, err)
	}
	if err := os.Remove(filepath.Join(root, "bin/heavyslot")); err != nil {
		t.Fatal(err)
	}
	out, code = run("HEAVYSLOT_LANE=heavy")
	if code != 7 || !strings.Contains(out, "lane=heavy args=a b c") {
		t.Fatalf("under the mark: exit %d, output:\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(root, "bin/heavyslot")); err == nil {
		t.Fatalf("under the mark the script built the helper again")
	}
	// A light script takes the light lane, and goes on at once in the
	// heavy lane or its own.
	writeFiles(t, root, map[string]string{"apps/ios/scripts/probe.sh": `#!/bin/sh
slot_lane=light
. "$(dirname "$0")/../../../scripts/heavy-lane.sh"
echo "lane=${HEAVYSLOT_LANE:-none} args=$*"
exit 7
`})
	for _, c := range []struct{ mark, want string }{{"", "light"}, {"heavy", "heavy"}, {"light", "light"}} {
		out, code = run("HEAVYSLOT_LANE=" + c.mark)
		if code != 7 || !strings.Contains(out, "lane="+c.want+" args=a b c") {
			t.Fatalf("light script, mark %q: exit %d, output:\n%s", c.mark, code, out)
		}
	}
	if data, err := os.ReadFile(filepath.Join(config, lockDir, "light-check.lock"+holdsSuffix)); err != nil || !strings.Contains(string(data), `"target":"probe.sh"`) {
		t.Fatalf("the light lane's log = %q, %v", data, err)
	}
	// The Python form, under python3 -I as the fixture runs.
	if _, err := exec.LookPath("python3"); err != nil {
		return
	}
	writeFiles(t, root, map[string]string{"apps/ios/scripts/probe.py": `import importlib.util, os, sys
from pathlib import Path
spec = importlib.util.spec_from_file_location('heavy_lane', Path(__file__).resolve().parents[3] / 'scripts/heavy_lane.py')
lane = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lane)
lane.take()
print('lane=%s isolated=%d args=%s' % (os.environ.get('HEAVYSLOT_LANE', 'none'), sys.flags.isolated, ' '.join(sys.argv[1:])))
sys.exit(7)
`})
	cmd := exec.Command("python3", "-I", "apps/ios/scripts/probe.py", "a", "b c")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), env...)
	pyOut, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 7 || !strings.Contains(string(pyOut), "lane=heavy isolated=1 args=a b c") {
		t.Fatalf("python script: %v, output:\n%s", err, pyOut)
	}
}

// The helper marks the command's environment with its lane.
func TestCommandSeesItsLane(t *testing.T) {
	dir := privateDir(t)
	out := filepath.Join(dir, "lane")
	cmd, stderr := laneHelper(t, filepath.Join(dir, "light.lock"), "light", "check", nil, "sh", "-c", "echo $"+laneEnv+" > "+out)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err, stderr.String())
	}
	if data, _ := os.ReadFile(out); string(data) != "light\n" {
		t.Fatalf("%s = %q, want light", laneEnv, data)
	}
}
