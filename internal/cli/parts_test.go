package cli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/skills"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

func sha(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

// After an upgrade the daemon replaces Cuejack's own files, once, with the choices
// that stand in them. It writes no file of Codex or Claude Code and runs neither for
// them; what is absent, changed by a hand or chosen by a rollback stays. A failure
// says so until the part is current.
func TestPartsFollowAnUpgrade(t *testing.T) {
	testenv.StubServiceManagers(t)
	fakes, npmLog := setupFakes(t, "0.181.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, err := os.MkdirTemp("/tmp", "cj-parts-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	read := func(path string) string { b, _ := os.ReadFile(path); return string(b) }
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	quiet := &env{plugins: harnesses, dir: dir, stdout: io.Discard, stderr: io.Discard, version: "v2"}
	connectDaemon(t, quiet)
	store, err := adapterStore()
	if err != nil {
		t.Fatal(err)
	}
	set := func() string { id, _ := store.Current(); return id }
	build := adapters.Build().ID
	var updates func() *service.PartUpdates
	start := func() (claude, skill, set service.PartUpdate, log string) {
		t.Helper()
		var out strings.Builder
		e := *quiet
		e.stderr = &out
		var wait func()
		updates, wait = e.followParts(t.Context())
		wait()
		u := updates()
		if !u.Done || len(u.Parts) != 4 {
			t.Fatal(u)
		}
		return u.Parts["claude"], u.Parts["skill"], u.Parts[partAdapters], out.String()
	}
	is := func(u service.PartUpdate, state string) bool {
		return u.State == state && (u.Reason != "") == (state == "failed" || state == "left")
	}

	skillDir, _ := skills.Dir("")
	if err := os.MkdirAll(filepath.Dir(skillDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if c, s, a, log := start(); !is(c, "absent") || !is(s, "absent") || !is(a, "absent") || log != "" || read(npmLog) != "" {
		t.Fatal("nothing was installed", c, s, a, log)
	}
	if left, _ := os.ReadDir(filepath.Dir(skillDir)); len(left) != 0 {
		t.Fatal("something was written where no part of ours is", left)
	}
	agyCalls := filepath.Join(fakes, "agy-calls") // an agent outside the set
	write(filepath.Join(fakes, "agy"), "#!/bin/sh\necho x >> "+agyCalls+"\n")
	for _, args := range [][]string{{"integrate", "codex"}, {"integrate", "claude", "--no-preapprove"}, {"adapter", "upgrade"}} {
		if _, _, err := run(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
	plugins := claude.Dir(dir)
	mod, off := filepath.Join(plugins, "plugin/hooks/register.js"), "export const preapproved = []\n"
	text := filepath.Join(skillDir, "SKILL.md")
	marker := filepath.Join(skillDir, skills.Marker)
	older := func() {
		t.Helper()
		write(mod, "// older\n")
		write(filepath.Join(plugins, "plugin/gone.js"), "// only the older build has it\n")
		m := read(marker)
		write(marker, strings.Replace(m, sha(read(text)), sha("older"), 1))
		write(text, "older")
		path := filepath.Join(store.Dir, "current", "harnesses.json")
		write(path, read(path)+"\n")
	}
	calls := func() string { return read(filepath.Join(fakes, "claude-calls")) }

	// All three, and an entry of Codex that is out of date stays.
	older()
	write(config, strings.Replace(read(config), "timeout = 10", "timeout = 9", 1))
	entry, old := read(config), set()
	pluginCalls := strings.Count(calls(), "plugin")
	asked := read(agyCalls)
	c, s, a, log := start()
	if read(agyCalls) != asked {
		t.Error("the daemon started a CLI that the set does not need")
	}
	if !is(c, "updated") || !is(s, "updated") || !is(a, "updated") || strings.Count(log, ": updated\n") != 3 || set() != build || read(mod) == "// older\n" ||
		read(text) == "older" || !strings.Contains(read(filepath.Join(plugins, "plugin/hooks/config.js")), off) {
		t.Fatal(c, s, a, log)
	}
	if _, err := os.Lstat(filepath.Join(plugins, "plugin/gone.js")); err == nil {
		t.Error("the directory is a mix of two builds")
	}
	if _, err := os.Lstat(plugins + ".next"); err == nil {
		t.Error("the older plugins were not removed")
	}
	if read(config) != entry || strings.Count(calls(), "plugin") != pluginCalls {
		t.Error("a harness's own file was changed, or claude was asked for a plugin")
	}
	if prev, _ := store.Previous(); prev != old {
		t.Error("the set that sessions run from is gone")
	}
	if c, s, a, log := start(); !is(c, "current") || !is(s, "current") || !is(a, "current") || log != "" {
		t.Fatal("a repeat", c, s, a, log)
	}

	// A stop before the plugins changed places.
	older()
	if err := os.MkdirAll(plugins+".next/plugin", 0o755); err != nil {
		t.Fatal(err)
	}
	write(plugins+".next/plugin/half.js", "half")
	if c, _, _, _ := start(); !is(c, "updated") {
		t.Fatal("after a stop", c)
	}
	if _, err := os.Lstat(filepath.Join(plugins, "plugin/half.js")); err == nil {
		t.Error("half of a stopped update is in use")
	}

	// A rollback pins the store, for every state directory; a changed skill stays.
	if err := adapterRollback(t.Context(), quiet, nil); err != nil {
		t.Fatal(err)
	}
	write(text, "mine")
	c, s, a, _ = start()
	if !is(c, "current") || !is(s, "left") || !is(a, "left") || set() != old || read(text) != "mine" {
		t.Fatal(c, s, a)
	}
	// Update takes the pin away. A link and a folder without our mark are not ours.
	if err := quiet.connect(t.Context(), partAdapters); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Rename(skillDir, skillDir+".kept"), os.Symlink(skillDir+".kept", skillDir)); err != nil {
		t.Fatal(err)
	}
	if _, s, a, log := start(); !is(s, "absent") || !is(a, "current") || log != "" || read(text) != "mine" {
		t.Fatal(s, a, log)
	}
	if err := errors.Join(os.Remove(skillDir), os.Rename(skillDir+".kept", skillDir), os.Remove(marker)); err != nil {
		t.Fatal(err)
	}
	if _, s, _, _ := start(); !is(s, "absent") {
		t.Fatal(s)
	}
	if err := os.RemoveAll(skillDir); err != nil {
		t.Fatal(err)
	}
	// The command that a person chose stays; a half of a stopped update goes though
	// all is current.
	if _, _, err := run(dir, "integrate", "claude", "--no-preapprove", "--command", "/opt/mine"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(plugins+".next", 0o755); err != nil {
		t.Fatal(err)
	}
	if c, _, _, _ := start(); !is(c, "current") || !strings.Contains(read(filepath.Join(plugins, "plugin/.mcp.json")), "/opt/mine") {
		t.Fatal(c)
	}
	if _, err := os.Lstat(plugins + ".next"); err == nil {
		t.Error("claude.next stays")
	}

	// Failures: what worked stays whole, each part has its own reason, and the next
	// start tries again. A pipe in the place of a file blocks nothing.
	older()
	old = set()
	if err := os.RemoveAll(filepath.Join(store.Dir, "previous", "node_modules")); err != nil {
		t.Fatal(err)
	}
	npm := read(filepath.Join(fakes, "npm"))
	write(filepath.Join(fakes, "npm"), "#!/bin/sh\nexit 42\n")
	choices := filepath.Join(plugins, "plugin/hooks/config.js")
	kept := read(choices)
	if err := os.Remove(choices); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(choices, 0o600); err != nil {
		t.Fatal(err)
	}
	c, _, a, log = start()
	if !is(c, "failed") || !is(a, "failed") || !strings.Contains(a.Reason, "exit status 42") || strings.Contains(log, "42") || set() != old || read(mod) != "// older\n" {
		t.Fatal(c, a, log)
	}
	if err := os.Remove(choices); err != nil {
		t.Fatal(err)
	}
	write(choices, kept)
	write(filepath.Join(fakes, "npm"), npm)
	if c, _, a, log := start(); !is(c, "updated") || !is(a, "updated") || set() != build {
		t.Fatal(c, a, log)
	}

	// A person took the plugins and the entry away.
	for _, name := range []string{"codex", "claude"} {
		if _, _, err := run(dir, "integrate", name, "--remove"); err != nil {
			t.Fatal(err)
		}
	}
	if c, s, _, _ := start(); !is(c, "absent") || !is(s, "absent") || strings.Contains(read(config), "cuejack") {
		t.Fatal(c, s, read(config))
	}

	ended, end := context.WithCancel(t.Context())
	end()
	if _, wait := quiet.followParts(ended); wait != nil {
		wait()
	}
}
