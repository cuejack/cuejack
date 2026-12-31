package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// cacheHold runs a heavy hold with a 1 MiB cache bound on the cache at
// gocache and returns what the helper printed.
func cacheHold(t *testing.T, gocache string) string {
	t.Helper()
	cmd := helperCommand("-target", "race", "-lane", "heavy", "-lock", filepath.Join(privateDir(t), "heavy.lock"),
		"-gocache-max-mib", "1", "--", "true")
	cmd.Env = append(cmd.Env, "GOCACHE="+gocache)
	cmd, out := start(t, cmd)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err, out.String())
	}
	return out.String()
}

// fakeCache is a directory with Go's marks: its README and 00 to ff.
func fakeCache(t *testing.T, readme bool) string {
	t.Helper()
	root := t.TempDir()
	for i := 0; i < 256; i++ {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("%02x", i)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if readme {
		if err := os.WriteFile(filepath.Join(root, "README"), []byte(goReadme+"\nRun \"go clean -cache\" if the directory is getting too large.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func writeAged(t *testing.T, path string, size int, age time.Duration) {
	t.Helper()
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// A newer entry, an old file that is not an entry and an entry-named
// symlink; the cache is reached through a symlink, as Go follows one.
func TestOldCacheEntriesAreTrimmed(t *testing.T) {
	root := fakeCache(t, true)
	old := filepath.Join(root, "ab", strings.Repeat("ab", 32)+"-d")
	fresh := filepath.Join(root, "cd", strings.Repeat("cd", 32)+"-d")
	notEntry := filepath.Join(root, "ab", "owner-data")
	writeAged(t, old, 1<<20, trimAge+time.Hour)
	writeAged(t, fresh, 2<<20, trimAge-time.Hour)
	writeAged(t, notEntry, 1<<20, trimAge+time.Hour)
	outside := filepath.Join(t.TempDir(), "keep")
	writeAged(t, outside, 10, trimAge+time.Hour)
	link := filepath.Join(root, "ef", strings.Repeat("ef", 32)+"-a")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	gocache := filepath.Join(t.TempDir(), "cache")
	if err := os.Symlink(root, gocache); err != nil {
		t.Fatal(err)
	}

	report := cacheHold(t, gocache)
	if exists(old) || !exists(fresh) || !exists(notEntry) || !exists(link) || !exists(outside) {
		t.Fatalf("old entry gone %v, fresh entry %v, not-entry %v, symlink %v, its target %v; want only the old entry gone:\n%s",
			!exists(old), exists(fresh), exists(notEntry), exists(link), exists(outside), report)
	}
	if !strings.Contains(report, "removed 1 entries (1 MiB) not used for 12h0m0s; it is still 3 MiB, above the bound") || strings.Count(report, "Go build cache") != 1 {
		t.Fatalf("want one line that names the removed entry and the size above the bound:\n%s", report)
	}
}

func TestDirectoryWithoutGoMarksIsRefused(t *testing.T) {
	root := fakeCache(t, false)
	old := filepath.Join(root, "ab", strings.Repeat("ab", 32)+"-d")
	writeAged(t, old, 2<<20, trimAge+time.Hour)
	report := cacheHold(t, root)
	if !exists(old) || !strings.Contains(report, "has no README of the Go build cache; nothing is removed") {
		t.Fatalf("a directory without Go's marks must be refused and kept:\n%s", report)
	}
}

// probeModule writes a module whose main imports dep and dep imports
// leaf, and returns a go command in it on the cache at cache.
func probeModule(t *testing.T, module, cache string) func(args ...string) *exec.Cmd {
	t.Helper()
	files := map[string]string{
		"go.mod":       "module example.local/probe\n\ngo 1.21\n",
		"main.go":      "package main\n\nimport \"example.local/probe/dep\"\n\nfunc main() { dep.Print() }\n",
		"dep/dep.go":   "package dep\n\nimport \"example.local/probe/leaf\"\n\nfunc Print() { leaf.Print(leaf.Value{N: 1}) }\n",
		"leaf/leaf.go": "package leaf\n\nimport \"fmt\"\n\ntype Value struct{ N int }\n\nfunc Print(v Value) { fmt.Println(v.N) }\n",
	}
	for name, text := range files {
		path := filepath.Join(module, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return func(args ...string) *exec.Cmd {
		cmd := exec.Command(goTool(), args...)
		cmd.Dir = module
		cmd.Env = append(os.Environ(), "GOCACHE="+cache, "GOFLAGS=", "GOTOOLCHAIN=local", "GOPROXY=off", "GOWORK=off", "GO111MODULE=on")
		return cmd
	}
}

// The barriers: a build paused before the main package's compile, a vet
// and an editor's export lookup (go list -export) paused before the compile
// of a changed dependency. The cache is a real one of the Go command, in
// the test's own GOCACHE.
func TestPausedGoCommandsSurviveTheTrim(t *testing.T) {
	for _, c := range []struct {
		name, change, pkg string
		args              []string
	}{
		{"build", "main.go", "main", []string{"build", "-o", "probe"}},
		{"vet", "dep/dep.go", "example.local/probe/dep", []string{"vet"}},
		{"list-export", "dep/dep.go", "example.local/probe/dep", []string{"list", "-export"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			module, cache := filepath.Join(dir, "module"), filepath.Join(dir, "cache")
			goCmd := probeModule(t, module, cache)
			for _, warm := range [][]string{{"build", "-o", "probe", "."}, {"vet", "./..."}, {"list", "-export", "./..."}} {
				if out, err := goCmd(warm...).CombinedOutput(); err != nil {
					t.Fatalf("warm %v: %v\n%s", warm, err, out)
				}
			}
			old := filepath.Join(cache, "ab", strings.Repeat("ab", 32)+"-d")
			writeAged(t, old, 2<<20, trimAge+time.Hour)
			path := filepath.Join(module, c.change)
			text, _ := os.ReadFile(path)
			if err := os.WriteFile(path, append(text, []byte("\nvar changed = 2\n")...), 0o600); err != nil {
				t.Fatal(err)
			}
			ready, release := filepath.Join(dir, "ready"), filepath.Join(dir, "release")
			wrapper := filepath.Join(dir, "toolexec.sh")
			script := "#!/bin/sh\ncase \"$1\" in *compile) case \" $* \" in *\" -p " + c.pkg + " \"*) if [ ! -e " + ready + " ]; then touch " + ready + "; " + waitRelease(release) + "; fi;; esac;; esac\nexec \"$@\"\n"
			if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
			paused := goCmd(append(append(c.args, "-toolexec", wrapper), "./...")...)
			if c.name == "build" {
				paused = goCmd(append(c.args, "-toolexec", wrapper, ".")...)
			}
			var out strings.Builder
			paused.Stdout, paused.Stderr = &out, &out
			if err := paused.Start(); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the command to pause before the compile of "+c.pkg, func() bool { return exists(ready) })

			report := cacheHold(t, cache)
			if !strings.Contains(report, "removed 1 entries (2 MiB)") || exists(old) {
				t.Errorf("the trim must remove the old entry beside the paused command, and only it:\n%s", report)
			}
			os.WriteFile(release, nil, 0o600)
			if err := paused.Wait(); err != nil {
				t.Fatalf("the paused go %s failed after the trim: %v\n%s", c.name, err, out.String())
			}
		})
	}
}

// One that leaves the root, and one that points to another subdirectory.
func TestSwappedSubdirectoryIsNotEntered(t *testing.T) {
	dir := fakeCache(t, true)
	root, err := goCacheRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	outside := t.TempDir()
	outsideEntry := filepath.Join(outside, strings.Repeat("00", 32)+"-d")
	writeAged(t, outsideEntry, 2<<20, trimAge+time.Hour)
	inside := filepath.Join(dir, "ab", strings.Repeat("01", 32)+"-d")
	writeAged(t, inside, 10, trimAge+time.Hour)
	// An absolute target outside, and a relative one inside the root.
	for sub, target := range map[string]string{"00": outside, "01": "ab"} {
		if err := os.Remove(filepath.Join(dir, sub)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, sub)); err != nil {
			t.Fatal(err)
		}
	}
	if size, err := measure(root, 1<<62, time.Now().Add(time.Minute)); err != nil || size >= 1<<20 {
		t.Errorf("measure = %d, %v; the outside file must not be counted", size, err)
	}
	removed, _, err := trim(root, time.Now().Add(-trimAge), time.Now().Add(time.Minute))
	if err != nil || removed != 0 || !exists(outsideEntry) || !exists(inside) {
		t.Fatalf("trim removed %d (%v); outside entry kept %v, entry reached through the inside symlink kept %v; want nothing removed",
			removed, err, exists(outsideEntry), exists(inside))
	}
}

func TestTrimStopsInsideALargeExecutableEntry(t *testing.T) {
	dir := fakeCache(t, true)
	root, err := goCacheRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	entry := filepath.Join(dir, "00", strings.Repeat("00", 32)+"-d")
	if err := os.Mkdir(entry, 0o700); err != nil {
		t.Fatal(err)
	}
	const children = 12000
	for i := 0; i < children; i++ {
		if err := os.WriteFile(filepath.Join(entry, fmt.Sprintf("f%05d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	when := time.Now().Add(-trimAge - time.Hour)
	if err := os.Chtimes(entry, when, when); err != nil {
		t.Fatal(err)
	}
	left := func() int { names, _ := os.ReadDir(entry); return len(names) }
	cutoff := time.Now().Add(-trimAge)

	if removed, _, err := trim(root, cutoff, time.Now().Add(-time.Second)); err != errStopped || removed != 0 || left() != children {
		t.Fatalf("past deadline: removed %d, err %v, %d files left; want errStopped and nothing removed", removed, err, left())
	}
	if removed, _, err := trim(root, cutoff, time.Now().Add(3*time.Millisecond)); err != errStopped || removed != 0 || left() == 0 {
		t.Fatalf("3 ms deadline: removed %d, err %v, %d files left; want errStopped with files left in the entry", removed, err, left())
	}
	// A removal inside the entry made its mtime new: what a stop leaves goes
	// at a trim 12 hours later. Make it old again for the last step.
	if err := os.Chtimes(entry, when, when); err != nil {
		t.Fatal(err)
	}
	if removed, _, err := trim(root, cutoff, time.Now().Add(time.Minute)); err != nil || removed != 1 || exists(entry) {
		t.Fatalf("with time: removed %d, err %v, entry kept %v; want the entry gone", removed, err, exists(entry))
	}
}

// What a stop inside an executable entry leaves, its directory without the
// executable.
func TestPartlyRemovedExecutableEntryIsRebuilt(t *testing.T) {
	dir := t.TempDir()
	module, cache := filepath.Join(dir, "module"), filepath.Join(dir, "cache")
	goCmd := probeModule(t, module, cache)
	if out, err := goCmd("run", ".").CombinedOutput(); err != nil {
		t.Fatalf("go run: %v\n%s", err, out)
	}
	var entries []string
	for i := 0; i < 256; i++ {
		sub := filepath.Join(cache, fmt.Sprintf("%02x", i))
		names, _ := os.ReadDir(sub)
		for _, n := range names {
			if n.IsDir() && strings.HasSuffix(n.Name(), "-d") {
				entries = append(entries, filepath.Join(sub, n.Name()))
			}
		}
	}
	if len(entries) != 1 {
		t.Fatalf("want one executable entry in the cache after go run, found %v", entries)
	}
	files, _ := os.ReadDir(entries[0])
	for _, f := range files {
		if err := os.Remove(filepath.Join(entries[0], f.Name())); err != nil {
			t.Fatal(err)
		}
	}
	out, err := goCmd("run", ".").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "1" {
		t.Fatalf("go run after a partly removed entry: %v\n%s", err, out)
	}
	if files, _ := os.ReadDir(entries[0]); len(files) != 1 {
		t.Fatalf("the entry holds %d files after the rerun; want the executable again", len(files))
	}
}
