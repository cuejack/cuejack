package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// stateDir is a t.TempDir whose end can remove the 0500 folders of in/
// (testenv.StateDir, which this package cannot import).
func stateDir(t *testing.T) string {
	dir := t.TempDir()
	t.Cleanup(func() {
		in, _ := filepath.Glob(filepath.Join(dir, Dir, "in", "*"))
		for _, d := range in {
			os.Chmod(d, 0o700)
		}
	})
	return dir
}

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(stateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// ingest stores text under name and lets it go: kept names what a Collect
// must keep.
func ingest(t *testing.T, s *Store, name, text string) Object {
	t.Helper()
	o, h, err := s.Ingest(context.Background(), name, strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	h.Release()
	return o
}

func collect(t *testing.T, s *Store, live ...string) int {
	t.Helper()
	keep := map[string]bool{}
	for _, k := range live {
		keep[k] = true
	}
	n, err := s.Collect(func() (map[string]bool, error) { return keep, nil })
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func stored(s *Store, sha string) bool {
	_, err := os.Stat(s.ObjectPath(sha))
	return err == nil
}

func content(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode().Perm()
}

// Ingest stores bytes once by their hash, with one read-only path per name
// that keeps the file's name, in a 0500 folder: an ordinary edit of it
// fails. Every name is one inode, counted once. The budget admits only new
// bytes: the same bytes at capacity are taken, under a new name too.
func TestIngestShares(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	o1, o2 := ingest(t, s, "note.txt", "hello"), ingest(t, s, "note.txt", "hello")
	if o1 != o2 || o1.Media != "text/plain" || o1.Size != 5 || o1.Path != s.SharedPath(o1.SHA256, "note.txt") {
		t.Fatalf("%+v %+v", o1, o2)
	}
	if content(t, o1.Path) != "hello" || modeOf(t, o1.Path) != 0o400 || modeOf(t, filepath.Dir(o1.Path)) != 0o500 {
		t.Fatalf("shared file: modes %v %v", modeOf(t, o1.Path), modeOf(t, filepath.Dir(o1.Path)))
	}
	if err := os.WriteFile(o1.Path, []byte("x"), 0o600); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("a plain write: %v", err)
	}
	if err := os.Remove(o1.Path); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("a plain removal: %v", err)
	}
	if _, _, err := s.Ingest(ctx, "../x", strings.NewReader("hello")); err == nil {
		t.Fatal("a name with a slash was taken")
	}
	big := bytes.Repeat([]byte("x"), MaxFileBytes+1)
	if _, _, err := s.Ingest(ctx, "big", bytes.NewReader(big)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over 8 MiB: %v", err)
	}
	s.SetQuota(5) // full
	if o := ingest(t, s, "again.txt", "hello"); content(t, o.Path) != "hello" || content(t, o1.Path) != "hello" {
		t.Fatal("a second name at capacity")
	}
	if _, _, err := s.Ingest(ctx, "x", strings.NewReader("x")); !errors.Is(err, ErrQuota) {
		t.Fatalf("new bytes over the quota: %v", err)
	}
	if used, err := s.Usage(); err != nil || used != 5 {
		t.Fatalf("usage %d %v", used, err)
	}
}

// Two arrivals of one content at once with different names both succeed,
// and leave the folder closed.
func TestShareNamesAtOnce(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	errs := make(chan error, 16)
	for i := range 16 {
		go func() {
			name := "f" + string(rune('a'+i))
			o, h, err := s.Ingest(ctx, name, strings.NewReader("hello"))
			if err == nil {
				if b, rerr := os.ReadFile(o.Path); rerr != nil || string(b) != "hello" {
					err = errors.New(name + " is not readable")
				}
				h.Release()
			}
			errs <- err
		}()
	}
	for range 16 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	dir := s.dir("in", sha("hello"))
	if entries, _ := os.ReadDir(dir); len(entries) != 16 || modeOf(t, dir) != 0o500 {
		t.Fatalf("%d names, mode %v", len(entries), modeOf(t, dir))
	}
	if used, err := s.Usage(); err != nil || used != 5 {
		t.Fatalf("usage %d %v", used, err)
	}
}

// A relink that stops with the folder open leaves an open folder whose
// other names are whole, nothing worse: the next share closes it, and so do
// the next Collect, which can also remove a closed folder, and the next
// Open.
func TestRelinkStopsWithTheFolderOpen(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	a := ingest(t, s, "a.txt", "hello")
	dir := filepath.Dir(a.Path)
	defer func() { relinkHook = nil }()
	n := 0
	stop := func() {
		t.Helper()
		// The state a process that dies here leaves; the panic stands in.
		relinkHook = func(string) error { panic("stop") }
		func() {
			defer func() { recover() }()
			n++
			s.Ingest(ctx, "new"+string(rune('a'+n)), strings.NewReader("hello"))
		}()
		relinkHook = nil
		if modeOf(t, dir) != 0o700 || content(t, a.Path) != "hello" {
			t.Fatalf("after the stop: mode %v", modeOf(t, dir))
		}
	}
	stop()
	if b := ingest(t, s, "a.txt", "hello"); modeOf(t, dir) != 0o500 || content(t, b.Path) != "hello" {
		t.Fatalf("the next share: mode %v", modeOf(t, dir))
	}
	stop()
	if _, err := Open(filepath.Dir(s.Root())); err != nil || modeOf(t, dir) != 0o500 {
		t.Fatalf("the next start: %v, mode %v", err, modeOf(t, dir))
	}
	stop()
	if n := collect(t, s, a.SHA256); n != 0 || modeOf(t, dir) != 0o500 || content(t, a.Path) != "hello" {
		t.Fatalf("a Collect that keeps it: removed %d, mode %v", n, modeOf(t, dir))
	}
	s, err := Open(filepath.Dir(s.Root())) // the stops left their holds
	if err != nil {
		t.Fatal(err)
	}
	if n := collect(t, s); n != 1 {
		t.Fatalf("removed %d", n)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) || stored(s, a.SHA256) {
		t.Fatalf("the closed folder stayed: %v", err)
	}
}

// Replacing a changed object and linking its names is one step: a push from
// another Mac that no request follows links them at its promotion, and a
// process that dies between two names leaves the rest to the next Collect or
// the next Open, which find them by their inode.
func TestReplacementIsFinished(t *testing.T) {
	if state := os.Getenv("CUEJACK_TEST_REPLACE_STATE"); state != "" { // the process that dies
		s, err := Open(state)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		link = func(src, dst string) error {
			if n++; n == 2 {
				os.Exit(47)
			}
			return os.Link(src, dst)
		}
		s.Ingest(context.Background(), "a", strings.NewReader("right"))
		t.Fatal("did not stop")
	}
	for _, by := range []string{"push", "sweep", "start"} {
		t.Run(by, func(t *testing.T) {
			state := stateDir(t)
			s, err := Open(state)
			if err != nil {
				t.Fatal(err)
			}
			a, b := ingest(t, s, "a", "right"), ingest(t, s, "b", "right")
			change(t, a.Path, "wrong")
			if by == "push" {
				if r, err := s.Append(context.Background(), "peer", a.SHA256, 5, 0, []byte("right")); err != nil || !r.Complete {
					t.Fatalf("%+v %v", r, err)
				}
			} else {
				cmd := exec.Command(os.Args[0], "-test.run=^TestReplacementIsFinished$")
				cmd.Env = append(os.Environ(), "CUEJACK_TEST_REPLACE_STATE="+state)
				out, _ := cmd.CombinedOutput()
				if cmd.ProcessState.ExitCode() != 47 {
					t.Fatalf("the process that dies: %s", out)
				}
				if content(t, a.Path) == content(t, b.Path) {
					t.Fatal("it did not stop between the two names")
				}
			}
			switch by {
			case "sweep":
				collect(t, s, a.SHA256)
			case "start":
				if _, err := Open(state); err != nil {
					t.Fatal(err)
				}
			}
			if content(t, a.Path) != "right" || content(t, b.Path) != "right" || modeOf(t, filepath.Dir(a.Path)) != 0o500 {
				t.Fatalf("a %q, b %q", content(t, a.Path), content(t, b.Path))
			}
			if by != "sweep" { // the start also removes the temporary link
				if used, err := s.Usage(); err != nil || used != 5 {
					t.Fatalf("usage %d %v", used, err)
				}
			}
		})
	}
}

// change does what an agent that forces it can: it writes into the file
// (the object and all its names are that inode).
func change(t *testing.T, path, text string) {
	t.Helper()
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A changed file is never read as whole: every read of the store says it
// changed, also at the same size, and it does not count as held. The same
// bytes coming again, by an upload, a spool file or a part, replace the
// object and link every name to it, so each path opened from then on gives
// the right bytes; a descriptor opened before keeps the changed ones.
func TestChangedFileIsFoundAndReplaced(t *testing.T) {
	ctx := context.Background()
	for _, by := range []string{"upload", "spool", "part"} {
		t.Run(by, func(t *testing.T) {
			s := open(t)
			a, b := ingest(t, s, "a.txt", "hello"), ingest(t, s, "b.txt", "hello")
			change(t, a.Path, "HELLO")
			if content(t, b.Path) != "HELLO" {
				t.Fatal("the names are not one file") // the accepted price
			}
			old, err := os.Open(b.Path)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Close()
			if _, err := s.ReadAt(a.SHA256, 0); !errors.Is(err, ErrChanged) {
				t.Fatalf("a read of a changed file: %v", err)
			}
			if ok, err := s.Held(a.SHA256, 5); ok || err != nil {
				t.Fatalf("held: %v %v", ok, err)
			}
			if _, err := s.Take(ctx, a.SHA256, 5, "c.txt"); !errors.Is(err, ErrNoObject) {
				t.Fatalf("take: %v", err)
			}
			if !isLost(ctx, s, a.SHA256, "a.txt", a.Path) {
				t.Fatal("a changed file is not lost")
			}
			switch by {
			case "upload":
				ingest(t, s, "b.txt", "hello")
			case "spool":
				state := filepath.Dir(s.Root())
				session := filepath.Join(state, "hosts", "s1")
				sp, err := WriteSpool(ctx, state, Quota, session, "b.txt", []byte("hello"))
				if err != nil {
					t.Fatal(err)
				}
				_, h, err := s.IngestSpool(ctx, session, sp)
				if err != nil {
					t.Fatal(err)
				}
				h.Release()
			case "part":
				if r, err := s.Append(ctx, "peer", a.SHA256, 5, 0, []byte("hello")); err != nil || !r.Complete {
					t.Fatalf("%+v %v", r, err)
				}
				if _, err := s.Take(ctx, a.SHA256, 5, "b.txt"); err != nil {
					t.Fatal(err)
				}
			}
			if content(t, a.Path) != "hello" || content(t, b.Path) != "hello" {
				t.Fatalf("names after the replacement: %q %q", content(t, a.Path), content(t, b.Path))
			}
			if got, err := s.ReadAt(a.SHA256, 0); err != nil || string(got) != "hello" {
				t.Fatalf("the object: %q %v", got, err)
			}
			if got, _ := io.ReadAll(old); string(got) != "HELLO" {
				t.Fatalf("the open descriptor reads %q", got)
			}
			if modeOf(t, filepath.Dir(a.Path)) != 0o500 || modeOf(t, a.Path) != 0o400 {
				t.Fatal("the replaced file is not read-only")
			}
		})
	}
}

// Whatever an agent puts in a stored name's place, a read of it neither
// waits, nor follows it, nor takes it for the file: a shared path whose
// object is whole is linked again; an older build's own copy is lost.
func TestStoredNamesOpenOnlyRegularFiles(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	other := filepath.Join(t.TempDir(), "same bytes")
	if err := os.WriteFile(other, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	for kind, put := range map[string]func(path string) error{
		"pipe":     func(p string) error { return syscall.Mkfifo(p, 0o600) },
		"link":     func(p string) error { return os.Symlink(other, p) },
		"dangling": func(p string) error { return os.Symlink(other+" gone", p) },
		"folder":   func(p string) error { return os.MkdirAll(filepath.Join(p, "sub"), 0o700) },
		"other":    func(p string) error { return os.WriteFile(p, []byte("other"), 0o600) },
		"nothing":  func(string) error { return nil },
	} {
		t.Run(kind, func(t *testing.T) {
			a := ingest(t, s, "a.txt", "hello")
			old := s.dir("in", "fu_"+strings.Repeat("0", 24), "a.txt")
			os.RemoveAll(filepath.Dir(old))
			if err := os.Mkdir(filepath.Dir(old), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Dir(a.Path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(a.Path); err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(put(a.Path), put(old)); err != nil {
				t.Fatal(err)
			}
			got := make(chan [2]bool, 1)
			go func() {
				_, err := ReadWhole(old, a.SHA256, MaxFileBytes)
				if err == nil {
					t.Error("it was read as the file")
				}
				got <- [2]bool{isLost(ctx, s, a.SHA256, "a.txt", a.Path), isLost(ctx, s, a.SHA256, "a.txt", old)}
			}()
			select {
			case lost := <-got:
				if lost != [2]bool{false, true} || content(t, a.Path) != "hello" {
					t.Fatalf("lost: shared %v, old %v; the shared path reads %q", lost[0], lost[1], content(t, a.Path))
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the read waits")
			}
		})
	}
	// A file with no read right is still the file.
	a := ingest(t, s, "a.txt", "hello")
	if err := os.Chmod(a.Path, 0); err != nil {
		t.Fatal(err)
	}
	if isLost(ctx, s, a.SHA256, "a.txt", a.Path) || content(t, a.Path) != "hello" {
		t.Fatal("a file with no read right")
	}
}

// A known mismatch and the outcome of its repair are two facts: a changed or
// absent path whose repair fails, for whatever reason, is lost, and logged
// once; only a repair that succeeded clears it.
func TestFailedRepairLeavesTheFileLost(t *testing.T) {
	ctx := context.Background()
	for _, absent := range []bool{false, true} {
		s := open(t)
		var lines []string
		s.SetLog(func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
		a := ingest(t, s, "a.txt", "right")
		os.Chmod(filepath.Dir(a.Path), 0o700)
		os.Remove(a.Path)
		if !absent {
			if err := os.WriteFile(a.Path, []byte("wrong"), 0o400); err != nil {
				t.Fatal(err)
			}
		}
		restore := FailLinksForTest(syscall.ENOSPC)
		first, second := isLost(ctx, s, a.SHA256, "a.txt", a.Path), isLost(ctx, s, a.SHA256, "a.txt", a.Path)
		restore()
		if !first || !second || len(lines) != 1 {
			t.Fatalf("absent %v: a failed repair: lost %v %v, logged %q", absent, first, second, lines)
		}
		if isLost(ctx, s, a.SHA256, "a.txt", a.Path) || content(t, a.Path) != "right" {
			t.Fatalf("absent %v: not repaired once links work", absent)
		}
	}
}

// A fault in one name is that name's: the start, the sweep and an arrival of
// the same content go on past it, it is logged once, and a later sweep
// repairs it.
func TestOneBadNameStopsNothing(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	bad, good, other := ingest(t, s, "bad", "right"), ingest(t, s, "good", "right"), ingest(t, s, "good", "other")
	for _, p := range []string{bad.Path, good.Path, other.Path} {
		os.Chmod(filepath.Dir(p), 0o700)
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("wrong"), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	// Another content's whole folder is a file.
	broken := filepath.Dir(ingest(t, s, "x", "broken").Path)
	if err := errors.Join(removeAll(broken), os.WriteFile(broken, []byte("x"), 0o600)); err != nil {
		t.Fatal(err)
	}
	defer func() { relinkHook = nil }()
	relinkHook = func(n string) error {
		if n == "bad" {
			return syscall.EIO
		}
		return nil
	}
	s, err := Open(filepath.Dir(s.Root()))
	if err != nil {
		t.Fatalf("the start: %v", err)
	}
	if content(t, good.Path) != "right" || content(t, other.Path) != "other" {
		t.Fatal("the start left the other names")
	}
	var lines []string
	s.SetLog(func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
	collect(t, s, bad.SHA256, other.SHA256)
	if c := ingest(t, s, "new", "right"); content(t, c.Path) != "right" {
		t.Fatal("an arrival of the same content")
	}
	if text := strings.Join(lines, "\n"); len(lines) != 2 || !strings.Contains(text, bad.Path) || !strings.Contains(text, broken) {
		t.Fatalf("logged %q", lines)
	}
	if !isLost(ctx, s, bad.SHA256, "bad", bad.Path) {
		t.Fatal("the bad name is not lost")
	}
	relinkHook = nil
	collect(t, s, bad.SHA256, other.SHA256)
	if content(t, bad.Path) != "right" {
		t.Fatal("a later sweep did not repair it")
	}
}

// A base folder that is a link stops the start, by its path, before the
// repair or the cleanup can reach what the link names.
func TestStartRefusesALinkedBaseFolder(t *testing.T) {
	for _, base := range []string{"objects", "in", "tmp", "part"} {
		t.Run(base, func(t *testing.T) {
			state := stateDir(t)
			s, err := Open(state)
			if err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(t.TempDir(), "session")
			sp, err := WriteSpool(context.Background(), t.TempDir(), Quota, outside, "notes.txt", []byte("report"))
			if err != nil {
				t.Fatal(err)
			}
			spool := filepath.Dir(SpoolPath(outside, sp.ID))
			os.Chmod(spool, 0o500)
			defer os.Chmod(spool, 0o700)
			if err := errors.Join(os.Remove(s.dir(base)), os.Symlink(outside, s.dir(base))); err != nil {
				t.Fatal(err)
			}
			if _, err = Open(state); err == nil || !strings.Contains(err.Error(), s.dir(base)+" must be a real folder") {
				t.Fatalf("the start: %v", err)
			}
			if content(t, SpoolPath(outside, sp.ID)) != "report" || modeOf(t, spool) != 0o500 {
				t.Fatal("the folder outside was touched")
			}
		})
	}
}

// The known faults are the last sweep's: a lasting one is logged once, and
// one whose name went is not kept.
func TestFaultsAreTheLastSweeps(t *testing.T) {
	s := open(t)
	a := ingest(t, s, "good", "right")
	dir := filepath.Dir(a.Path)
	lines := 0
	s.SetLog(func(string, ...any) { lines++ })
	relinkHook = func(string) error { return syscall.EIO }
	defer func() { relinkHook = nil }()
	for i := range 4 {
		p := filepath.Join(dir, fmt.Sprint("stale", i))
		if err := errors.Join(os.Chmod(dir, 0o700), os.WriteFile(p, []byte("wrong"), 0o400)); err != nil {
			t.Fatal(err)
		}
		for range 4 {
			collect(t, s, a.SHA256)
		}
		if lines != i+1 {
			t.Fatalf("%d lines for %d faults", lines, i+1)
		}
		if err := errors.Join(os.Chmod(dir, 0o700), os.Remove(p)); err != nil {
			t.Fatal(err)
		}
	}
	collect(t, s, a.SHA256)
	if n := len(s.faults); n != 0 {
		t.Fatalf("%d faults kept with one healthy name", n)
	}
}

// A read that fails for another reason is no evidence: the file is not
// lost, and the log says so once.
func TestUnreadableIsNotLost(t *testing.T) {
	s := open(t)
	var lines []string
	s.SetLog(func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
	a := ingest(t, s, "a.txt", "hello")
	dir := filepath.Dir(a.Path)
	os.Chmod(dir, 0)
	for range 3 {
		if lost, err := s.Lost(context.Background(), a.SHA256, "a.txt", a.Path); lost || err == nil {
			t.Fatal("an unreadable file is lost, or read", lost, err)
		}
	}
	os.Chmod(dir, 0o500)
	if len(lines) != 1 || !strings.Contains(lines[0], "it cannot be read now") {
		t.Fatalf("logged %q", lines)
	}
	if isLost(context.Background(), s, a.SHA256, "a.txt", a.Path) {
		t.Fatal("lost once readable")
	}
}

// A sweep that runs while a name is placed leaves its temporary link alone,
// however old the file is: the link has the file's own times. One that a
// stopped daemon left goes at the next start.
func TestSweepLeavesPlacementsAlone(t *testing.T) {
	s := open(t)
	defer func() { link = os.Link }()
	a := ingest(t, s, "a", "right")
	past := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(a.Path, past, past); err != nil {
		t.Fatal(err)
	}
	link = func(src, dst string) error {
		if err := os.Link(src, dst); err != nil {
			return err
		}
		collect(t, s, a.SHA256)
		return nil
	}
	if b := ingest(t, s, "b", "right"); content(t, b.Path) != "right" {
		t.Fatal("the placed name")
	}
	link = os.Link
	left := s.dir("tmp", "ln-left")
	if err := os.Link(s.ObjectPath(a.SHA256), left); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Dir(s.Root())); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(left); !os.IsNotExist(err) {
		t.Fatalf("a leftover stayed at the start: %v", err)
	}
}

// Names that differ only by case or Unicode form, of full length, or like
// the store's own, all give the file.
func TestNameAliases(t *testing.T) {
	s := open(t)
	for _, name := range []string{"a", "A", "\u00e9", "e\u0301", strings.Repeat("x", 128), "objects", "tmp", "ln-fu_000000000000000000000000", "budget.lock", "._abc", "..foo"} {
		if a := ingest(t, s, name, "ok"); content(t, a.Path) != "ok" {
			t.Fatal(name)
		}
	}
	if n, err := s.Usage(); n != 2 || err != nil {
		t.Fatal(n, err)
	}
}

// A check streams the file through its hash and keeps only what was asked
// for: it does not hold the whole file.
func TestReadsKeepOnlyWhatIsAsked(t *testing.T) {
	s := open(t)
	data := make([]byte, MaxFileBytes)
	data[Chunk] = 7
	o, h, err := s.Ingest(context.Background(), "a", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Release()
	allocated := func(f func()) uint64 {
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		f()
		runtime.ReadMemStats(&b)
		return b.TotalAlloc - a.TotalAlloc
	}
	if n := allocated(func() {
		if r, err := s.Have("peer", o.SHA256, o.Size); err != nil || !r.Complete {
			t.Fatal(r, err)
		}
	}); n > 1<<20 {
		t.Errorf("a check allocated %d bytes", n)
	}
	if n := allocated(func() {
		if b, err := s.ReadAt(o.SHA256, Chunk); err != nil || len(b) != Chunk || b[0] != 7 {
			t.Fatal(len(b), err)
		}
	}); n > 4*Chunk {
		t.Errorf("a chunk allocated %d bytes", n)
	}
	for off, want := range map[int64]int{MaxFileBytes - 3: 3, MaxFileBytes: 0, MaxFileBytes + 9: 0} {
		if b, err := s.ReadAt(o.SHA256, off); err != nil || len(b) != want {
			t.Errorf("from %d: %d bytes %v", off, len(b), err)
		}
	}
}

// A state folder without hard links refuses before anything is
// acknowledged, the upload and the host's spool write alike; another
// failure of the link call is that failure.
func TestNoHardLinksRefuses(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	state := filepath.Dir(s.Root())
	session := filepath.Join(state, "hosts", "s1")
	defer func() { link = os.Link }()
	for errno, none := range map[syscall.Errno]bool{syscall.ENOTSUP: true, syscall.EPERM: true, syscall.EXDEV: true, syscall.EIO: false, syscall.ENOSPC: false} {
		link = func(a, b string) error { return &os.LinkError{Op: "link", Old: a, New: b, Err: errno} }
		_, _, err := s.Ingest(ctx, "a.txt", strings.NewReader("hello"))
		if err == nil || errors.Is(err, ErrNoLinks) != none {
			t.Errorf("upload with %v: %v", errno, err)
		}
		_, err = WriteSpool(ctx, state, Quota, session, "a.txt", []byte("hello"))
		if err == nil || errors.Is(err, ErrNoLinks) != none {
			t.Errorf("spool with %v: %v", errno, err)
		}
		if n := SpoolUsage(session); n != 0 {
			t.Errorf("the refused spool file stayed: %d", n)
		}
	}
	link = os.Link
	ingest(t, s, "a.txt", "hello")
}

// A visible object is not proof that its name is durable: an ingest or an
// import whose objects folder does not sync fails, also when the object is
// there already; so does one whose path's folders do not sync.
func TestObjectNameSyncedBeforeUse(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	state := filepath.Dir(s.Root())
	real := syncDir
	defer func() { syncDir = real }()
	failing := ""
	syncDir = func(d string) error {
		if d == failing {
			return errors.New("sync failed")
		}
		return real(d)
	}
	session := filepath.Join(state, "hosts", "s1")
	sp, err := WriteSpool(ctx, state, Quota, session, "a.txt", []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	for _, failing = range []string{s.dir("objects"), s.dir("in", sha("hello")), s.dir("in")} {
		for range 2 { // the second finds the object there
			if _, _, err := s.Ingest(ctx, "a.txt", strings.NewReader("hello")); err == nil {
				t.Fatalf("an ingest was taken while %s did not sync", failing)
			}
		}
		if !stored(s, sha("hello")) {
			t.Fatal("the object's name is not visible after the failed sync")
		}
		if _, _, err := s.IngestSpool(ctx, session, sp); err == nil {
			t.Fatalf("an import was taken while %s did not sync", failing)
		}
	}
	failing = ""
	_, h, err := s.IngestSpool(ctx, session, sp)
	if err != nil {
		t.Fatal(err)
	}
	h.Release()
}

func sha(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// A Collect that stalls in a sync holds no lock an arrival needs: one of
// another content goes on within its deadline, and one of the content that
// goes now waits for it only up to its deadline, then is stored new.
func TestCollectStallDoesNotHoldArrivals(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	ingest(t, s, "gone.txt", "gone")
	real := syncDir
	stalled, resume := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	syncDir = func(d string) error {
		if d == s.dir("in") && first.CompareAndSwap(false, true) {
			close(stalled)
			<-resume // only Collect's sync stalls
		}
		return real(d)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Collect(func() (map[string]bool, error) { return nil, nil })
	}()
	<-stalled
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, h, err := s.Ingest(dctx, "x", strings.NewReader("keep"))
	h.Release()
	short, scancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer scancel()
	_, _, busy := s.Ingest(short, "gone.txt", strings.NewReader("gone"))
	close(resume)
	<-done
	syncDir = real
	if err != nil {
		t.Fatalf("an arrival while Collect stalls: %v", err)
	}
	if !errors.Is(busy, ErrBusy) {
		t.Fatalf("an arrival of what goes now: %v", busy)
	}
	if o := ingest(t, s, "gone.txt", "gone"); content(t, o.Path) != "gone" {
		t.Fatal("not stored again")
	}
}

// Collect removes only what is neither live nor held; a hold released
// while Collect read the ledger makes it read again (I2, I7). Bytes whose
// transaction never committed go, as does a folder of an older build
// that no live use's path names; a removal that stopped after the paths
// is finished by the next.
func TestCollectKeepsLiveAndHeld(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	keep, gone := ingest(t, s, "f", "keep"), ingest(t, s, "f", "gone")
	held, hh, err := s.Ingest(ctx, "f", strings.NewReader("held"))
	if err != nil {
		t.Fatal(err)
	}
	const oldLive, oldGone = "fu_000000000000000000000001", "fu_000000000000000000000002"
	for _, k := range []string{oldLive, oldGone} {
		os.Mkdir(s.dir("in", k), 0o700)
		os.WriteFile(s.dir("in", k, "f"), []byte("old"), 0o400)
	}
	half := ingest(t, s, "f", "half")
	if err := removeAll(filepath.Dir(half.Path)); err != nil { // a stop between
		t.Fatal(err)
	}
	reads := 0
	n, err := s.Collect(func() (map[string]bool, error) {
		reads++
		live := map[string]bool{keep.SHA256: true, oldLive: true}
		if reads == 1 {
			// A commit and its release land while the ledger is read.
			h, _ := s.Hold(ctx, gone.SHA256)
			h.Release()
		}
		return live, nil
	})
	if err != nil || reads != 2 || n != 3 {
		t.Fatalf("collect: removed %d, reads %d, %v", n, reads, err)
	}
	for path, want := range map[string]bool{keep.Path: true, held.Path: true, gone.Path: false, s.dir("in", oldLive, "f"): true, s.dir("in", oldGone): false,
		s.ObjectPath(keep.SHA256): true, s.ObjectPath(gone.SHA256): false, s.ObjectPath(held.SHA256): true, s.ObjectPath(half.SHA256): false} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s: exists %v, want %v", path, err == nil, want)
		}
	}
	hh.Release()
	if n := collect(t, s, keep.SHA256, oldLive); n != 1 {
		t.Fatalf("after the release: removed %d", n)
	}
}

// A new grant races the sweep of the last one: whichever comes first, an
// arrival that answered has its bytes until it lets them go.
func TestArrivalRacesTheSweep(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	stop := make(chan struct{})
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		for {
			select {
			case <-stop:
				return
			default:
				s.Collect(func() (map[string]bool, error) { return nil, nil })
			}
		}
	}()
	for i := range 40 {
		o, h, err := s.Ingest(ctx, "f", strings.NewReader("hello"))
		if err != nil {
			t.Fatalf("arrival %d: %v", i, err)
		}
		if content(t, o.Path) != "hello" {
			t.Fatalf("arrival %d has other bytes", i)
		}
		h.Release()
	}
	close(stop)
	<-swept
}

// The caller-side reader checks the caps before it sends: at most 8
// files, 8 MiB each, 16 MiB in all, absolute paths of regular files.
func TestReadLocalCaps(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, n int) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, bytes.Repeat([]byte("a"), n), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	small := write("small.txt", 10)
	var eight, nine []string
	for i := range 9 {
		p := write("f"+string(rune('a'+i)), 1)
		nine = append(nine, p)
		if i < 8 {
			eight = append(eight, p)
		}
	}
	if got, err := ReadLocal(eight); err != nil || len(got) != 8 || got[0].Name != "fa" {
		t.Fatalf("8 files: %v", err)
	}
	full := write("full.bin", MaxFileBytes)
	over := write("over.bin", MaxFileBytes+1)
	for name, c := range map[string]struct {
		paths []string
		want  string
	}{
		"nine":     {nine, "at most 8 files"},
		"relative": {[]string{"small.txt"}, "not an absolute path"},
		"dir":      {[]string{dir}, "not a regular file"},
		"missing":  {[]string{filepath.Join(dir, "nope")}, "cannot read file"},
		"over":     {[]string{over}, "is over 8 MiB"},
		"total":    {[]string{full, full, small}, "over 16 MiB together"},
	} {
		_, err := ReadLocal(c.paths)
		if !errors.Is(err, ErrRead) || !strings.Contains(err.Error(), c.want) || !strings.HasSuffix(err.Error(), "Nothing was sent.") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := ReadLocal([]string{full, full}); err != nil || len(got) != 2 {
		t.Fatalf("16 MiB in all: %v", err)
	}
	// A FIFO with no writer is refused at once, not waited on.
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := ReadLocal([]string{fifo}); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrRead) || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("fifo: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the read of a FIFO with no writer blocked")
	}
}

// A spool file is synced before its record names it; the import takes it
// only with the bytes its record names, else it is lost.
func TestSpoolWriteAndIngest(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	session := filepath.Join(filepath.Dir(s.Root()), "hosts", "s1")
	sp, err := WriteSpool(ctx, filepath.Dir(s.Root()), Quota, session, "a.txt", []byte("alpha"))
	if err != nil || !ValidSpoolID(sp.ID) || sp.Size != 5 || sp.Media != "text/plain" {
		t.Fatalf("%+v %v", sp, err)
	}
	if st, err := os.Stat(SpoolPath(session, sp.ID)); err != nil || st.Mode().Perm() != 0o400 {
		t.Fatalf("spool file: %v %v", st, err)
	}
	o, h, err := s.IngestSpool(ctx, session, sp)
	if err != nil || o.SHA256 != sp.SHA256 {
		t.Fatalf("%+v %v", o, err)
	}
	h.Release()
	// The import links the spool file as the object: one inode, counted
	// once, so taking it needs no room.
	a, _ := os.Stat(SpoolPath(session, sp.ID))
	b, _ := os.Stat(s.ObjectPath(sp.SHA256))
	if !os.SameFile(a, b) {
		t.Fatal("the object is not the spool file's inode")
	}
	if used, err := s.Usage(); err != nil || used != 5 {
		t.Fatalf("usage with the spool file and its object: %d %v", used, err)
	}
	wrong := sp
	wrong.SHA256 = strings.Repeat("0", 64)
	if _, _, err := s.IngestSpool(ctx, session, wrong); !errors.Is(err, ErrSpoolLost) {
		t.Fatalf("a changed file: %v", err)
	}
	if err := RemoveSpool(session, sp.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.IngestSpool(ctx, session, sp); !errors.Is(err, ErrSpoolLost) {
		t.Fatalf("a removed file: %v", err)
	}
	if content(t, o.Path) != "alpha" || filepath.Base(o.Path) != "a.txt" {
		t.Fatalf("the shared path after the spool file went: %s", o.Path)
	}
	if _, err := WriteSpool(ctx, filepath.Dir(s.Root()), Quota, session, "big", bytes.Repeat([]byte("a"), MaxFileBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over 8 MiB: %v", err)
	}
}

func TestSniffAndNames(t *testing.T) {
	if Sniff([]byte("\x89PNG\r\n\x1a\n")) != "image/png" || !NativeImage("image/webp") || NativeImage("application/pdf") {
		t.Fatal("sniff")
	}
	for _, bad := range []string{"", ".", "..", "a/b", "a\\b", "a\x01", strings.Repeat("a", 129), "\xff"} {
		if CheckName(bad) == nil {
			t.Errorf("%q passed", bad)
		}
	}
}

// The first spool write and the store's first open sync the parent of each
// folder they make, and a failed sync refuses: nothing names a file whose
// folder may not be durable.
func TestFirstUseSyncsParents(t *testing.T) {
	var synced []string
	fail := ""
	defer func(f func(string) error) { syncDir = f }(syncDir)
	real := syncDir
	syncDir = func(d string) error {
		synced = append(synced, d)
		if d == fail {
			return errors.New("sync failed")
		}
		return real(d)
	}
	state := filepath.Join(t.TempDir(), "state")
	if _, err := Open(state); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(synced, filepath.Dir(state)) || !slices.Contains(synced, state) {
		t.Fatalf("open synced %v", synced)
	}
	session := filepath.Join(t.TempDir(), "s1")
	if err := os.Mkdir(session, 0o700); err != nil {
		t.Fatal(err)
	}
	fail = session
	if _, err := WriteSpool(context.Background(), state, Quota, session, "a.txt", []byte("a")); err == nil {
		t.Fatal("a spool write whose folder's parent did not sync was taken")
	}
	fail = ""
	synced = nil
	if _, err := WriteSpool(context.Background(), state, Quota, session, "a.txt", []byte("a")); err != nil || !slices.Contains(synced, session) {
		t.Fatalf("spool write: %v, synced %v", err, synced)
	}
}

// isLost is Lost where the error does not matter.
func isLost(ctx context.Context, s *Store, sha, name, path string) bool {
	lost, _ := s.Lost(ctx, sha, name, path)
	return lost
}
