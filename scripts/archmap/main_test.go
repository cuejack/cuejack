package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// module writes a small module: package a, and package b whose only
// import of a is in a file behind the build tag archmaptag.
func module(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":       "module example.invalid/m\n\ngo 1.22\n",
		"a/a.go":       "package a\n",
		"b/b.go":       "package b\n",
		"b/tagged.go":  "//go:build archmaptag\n\npackage b\n\nimport _ \"example.invalid/m/a\"\n",
		"b/exp.go":     "//go:build goexperiment.jsonv2\n\npackage b\n\nimport _ \"example.invalid/m/a\"\n",
		"b/v9.go":      "//go:build arm64.v9.0\n\npackage b\n\nimport _ \"example.invalid/m/a\"\n",
		"c/linux.go":   "//go:build linux\n\npackage c\n\nimport _ \"example.invalid/m/a\"\n",
		"c/darwin.go":  "//go:build darwin\n\npackage c\n",
		"c/race.go":    "//go:build race\n\npackage c\n\nimport _ \"example.invalid/m/b\"\n",
		"goenv/go.env": "GOFLAGS=-tags=archmaptag\n",
	}
	for name, text := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "add", "-A")
	return dir
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// go list runs on a copy of the tracked files: an ignored package, an
// untracked package, an untracked file in a tracked package, untracked
// nested checkouts without go.mod (one ignored, one not, one with its own
// vendored dependency) and a directory with two package names change
// neither the map nor the check. The packages sit in different
// components, so an extra import would change the map. A tracked embed
// target is copied, and an edit of a tracked file not yet staged counts.
func TestArchitectureMapIsBuiltFromTrackedFiles(t *testing.T) {
	dir := module(t)
	component := func(id, pkg string) string {
		return "  " + id + ":\n    label: " + id + "\n    layer: top\n    about: " + id + ".\n    packages:\n      - " + pkg + "\n"
	}
	writeFiles(t, dir, map[string]string{
		".gitignore": "bin/\n",
		GroupsPath:   "layers:\n  - top\ncomponents:\n" + component("ca", "a") + component("cb", "b") + component("cc", "c"),
		ModulesPath:  "modules:\n  m:\n    doc: docs/modules/m.md\n    files:\n      - a/a.go\n",
		"a/embed.go": "package a\n\nimport _ \"embed\"\n\n//go:embed data.txt\nvar data string\n",
		"a/data.txt": "data\n",
	})
	gitIn(t, dir, "add", "-A")
	t.Chdir(dir)
	tracked, err := load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{
		"bin/probe/main.go": "package main\n\nimport _ \"example.invalid/m/a\"\n\nfunc main() {}\n",
		"u/u.go":            "package u\n\nimport _ \"example.invalid/m/b\"\n",
		"a/extra.go":        "package a\n\nimport _ \"example.invalid/m/b\"\n",
		"bin/nested/p.go":   "package nested\n\nimport _ \"example.invalid/m/a\"\n",
		"loose/q.go":        "package loose\n\nimport _ \"example.invalid/m/b\"\n",
		"bin/vendored/p.go": "package vendored\n\nimport _ \"example.invalid/dep\"\n",
		"bin/vendored/vendor/example.invalid/dep/dep.go": "package dep\n",
		"bin/conflict/x.go": "package x\n",
		"bin/conflict/y.go": "package y\n",
	})
	for _, nested := range []string{"bin/nested", "loose", "bin/vendored"} {
		gitIn(t, filepath.Join(dir, nested), "init", "-q")
	}
	withExtras, err := load(t.Context())
	if err != nil {
		t.Fatalf("untracked files failed the map: %v", err)
	}
	if got, want := withExtras.Text(), tracked.Text(); got != want {
		t.Fatalf("untracked files changed the map:\n%s\nwant:\n%s", got, want)
	}
	writeFiles(t, dir, map[string]string{"c/darwin.go": "//go:build darwin\n\npackage c\n\nimport _ \"example.invalid/m/b\"\n"})
	edited, err := load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(edited.Text(), "| cc | cb |") {
		t.Fatalf("an unstaged edit of a tracked file did not reach the map:\n%s", edited.Text())
	}
}

func TestImportGraphIgnoresTheCallersBuildSelection(t *testing.T) {
	dir := module(t)
	t.Chdir(dir)
	want := "a: | b: | c:a"
	show := func(g map[string][]string) string {
		var parts []string
		for _, p := range sortedKeys(g) {
			parts = append(parts, p+":"+strings.Join(g[p], ","))
		}
		return strings.Join(parts, " | ")
	}
	plain, err := importGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := show(plain); got != want {
		t.Fatalf("graph %q, want %q", got, want)
	}
	for _, env := range [][2]string{
		{"GOFLAGS", "-tags=archmaptag"},
		{"GOFLAGS", "-race"},
		{"GOEXPERIMENT", "jsonv2"},
		{"GOARM64", "v9.0"},
		{"GOENV", filepath.Join(dir, "goenv/go.env")},
		{"GOOS", "windows"},
		{"CGO_ENABLED", "1"},
	} {
		t.Run(env[0]+"="+env[1], func(t *testing.T) {
			t.Setenv(env[0], env[1])
			g, err := importGraph(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if got := show(g); got != want {
				t.Fatalf("with %s=%s the graph is %q, want %q", env[0], env[1], got, want)
			}
		})
	}
}

// An import that only one platform's file makes breaks a barrier on every
// machine (c imports a on Linux only, d on Darwin only).
func TestBarrierSeesEachPlatformsImports(t *testing.T) {
	dir := module(t)
	writeFiles(t, dir, map[string]string{"d/d.go": "package d\n", "d/d_darwin.go": "package d\n\nimport _ \"example.invalid/m/a\"\n"})
	gitIn(t, dir, "add", "-A")
	t.Chdir(dir)
	g, err := importGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{"c", "d"} {
		if err := checkReach(g, []barrier{{from, "a"}}); err == nil || err.Error() != from+" must not reach a: "+from+" -> a" {
			t.Errorf("%s: %v", from, err)
		}
	}
}

func TestGoListIsBoundedWhenItsChildHoldsTheOutput(t *testing.T) {
	dir := module(t)
	t.Chdir(dir)
	shim := filepath.Join(t.TempDir(), "go")
	// The shim's child keeps the shim's stdout open long past the bound.
	if err := os.WriteFile(shim, []byte("#!/bin/sh\nsleep 30 &\nwait\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GO", shim)
	saved := childTimeout
	childTimeout = time.Second
	t.Cleanup(func() { childTimeout = saved })
	start := time.Now()
	_, err := importGraph(t.Context())
	if err == nil {
		t.Fatal("a go list that never ended gave a graph")
	}
	// The product bound is childTimeout per call (two calls at most);
	// 10 s leaves room for a loaded machine and stays far below the
	// child's 30 s.
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("returned after %s, past the bound", elapsed)
	}
}

// A tracked file reached through a directory link to outside the
// checkout, and a tracked link whose target is outside, stay out of the
// graph and are named; a tracked link to a tracked file inside counts as
// a copy of that file.
func TestTrackedCopyLeavesOutPathsOutsideTheCheckout(t *testing.T) {
	dir := module(t)
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{
		"d/d.go":    "package d\n\nimport _ \"example.invalid/m/b\"\n",
		"e/leaf.go": "package e\n\nimport _ \"example.invalid/m/b\"\n",
	})
	writeFiles(t, dir, map[string]string{
		"d/d.go":    "package d\n",
		"e/e.go":    "package e\n",
		"x/impl.go": "package e\n\nimport _ \"example.invalid/m/c\"\n",
	})
	for link, target := range map[string]string{
		"e/link.go":   filepath.Join(outside, "e/leaf.go"),
		"e/inside.go": "../x/impl.go",
	} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "add", "-A")
	// The tracked directory d becomes a link to a directory outside.
	if err := os.RemoveAll(filepath.Join(dir, "d")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "d"), filepath.Join(dir, "d")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	tree, skipped, err := trackedCopy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(tree)
	if got := strings.Join(skipped, ","); got != "d/d.go,e/link.go" {
		t.Fatalf("skipped %q, want d/d.go,e/link.go", got)
	}
	g, err := importGraph(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, p := range sortedKeys(g) {
		parts = append(parts, p+":"+strings.Join(g[p], ","))
	}
	if got, want := strings.Join(parts, " | "), "a: | b: | c:a | e:c | x:c"; got != want {
		t.Fatalf("graph %q, want %q", got, want)
	}
}

// SIGINT and SIGTERM while go list runs in the copy end archmap and
// remove the copy. The test binary runs main in a child (TestMain).
func TestSignalRemovesTheCopy(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			dir := module(t)
			writeFiles(t, dir, map[string]string{
				GroupsPath:  "layers:\n  - top\ncomponents:\n  all:\n    label: All\n    layer: top\n    about: All.\n    packages:\n      - a\n",
				ModulesPath: "modules:\n",
			})
			mark := filepath.Join(t.TempDir(), "mark")
			shim := filepath.Join(t.TempDir(), "go")
			// The shim says where it runs, then waits in the copy.
			if err := os.WriteFile(shim, []byte("#!/bin/sh\npwd -P > \"$ARCHMAP_MARK.tmp\" && mv \"$ARCHMAP_MARK.tmp\" \"$ARCHMAP_MARK\"\nexec sleep 30\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0])
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "ARCHMAP_RUN_MAIN=1", "GO="+shim, "ARCHMAP_MARK="+mark, "TMPDIR="+t.TempDir())
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			var tree []byte
			deadline := time.After(20 * time.Second)
			for tree == nil {
				select {
				case err := <-done:
					t.Fatalf("archmap ended before go list ran: %v", err)
				case <-deadline:
					cmd.Process.Kill()
					t.Fatal("go list did not start within 20 s")
				case <-time.After(20 * time.Millisecond):
				}
				tree, _ = os.ReadFile(mark)
			}
			path := strings.TrimSpace(string(tree))
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("the copy %s is not there while go list runs: %v", path, err)
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				cmd.Process.Kill()
				t.Fatal("archmap did not end within 20 s of the signal")
			}
			if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the copy %s is still there after %s: %v", path, sig, err)
			}
		})
	}
}

// TestMain runs the command's main instead of the tests when a test
// starts the test binary as archmap -check.
func TestMain(m *testing.M) {
	if os.Getenv("ARCHMAP_RUN_MAIN") == "1" {
		os.Args = []string{"archmap", "-check"}
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}
