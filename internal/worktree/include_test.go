package worktree_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/worktree"
)

// Without a clone.
func TestInclude(t *testing.T) {
	defer worktree.NoClone()()
	ctx := context.Background()
	repo := Repo(t)
	write(t, filepath.Join(repo, ".gitignore"), ".env\nCLAUDE.local.md\nconf/\nbig/\nshared\nnew.txt\nunread/\nhooked\n")
	Git(t, repo, "add", ".gitignore")
	Git(t, repo, "commit", "-q", "-m", "ignore")
	// Ignored only by a change not committed: the new worktree does not
	// ignore it.
	write(t, filepath.Join(repo, ".gitignore"), ".env\nCLAUDE.local.md\nconf/\nbig/\nshared\nnew.txt\nunread/\nhooked\nlocal.txt\n")
	write(t, filepath.Join(repo, ".env"), "TOKEN=fixture\n")
	if err := os.Chmod(filepath.Join(repo, ".env"), 0o640); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "CLAUDE.local.md"), "@AGENTS.local.md\n")
	write(t, filepath.Join(repo, "local.txt"), "x\n")
	write(t, filepath.Join(repo, "untracked.txt"), "x\n")
	mkdirs(t, filepath.Join(repo, "conf", "sub"), filepath.Join(repo, "big"), filepath.Join(repo, "unread"))
	write(t, filepath.Join(repo, "conf", "run"), "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(repo, "conf", "run"), 0o750); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "conf", "sub", "b"), "b\n")
	symlink(t, "run", filepath.Join(repo, "conf", "link"))
	for _, n := range []string{"1", "2", "3", "4", "5"} {
		write(t, filepath.Join(repo, "big", n), n)
	}
	// A directory on the way that is a link is never followed.
	outside := t.TempDir()
	write(t, filepath.Join(outside, "secret"), "secret\n")
	symlink(t, outside, filepath.Join(repo, "shared"))
	write(t, filepath.Join(repo, "unread", "f"), "f\n")
	if err := os.Chmod(filepath.Join(repo, "unread", "f"), 0); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, worktree.IncludeFile), strings.Join([]string{
		"# team files", "", ".env", "./CLAUDE.local.md", "conf/", ".env",
		"README", "untracked.txt", "missing.txt", "local.txt",
		"*.log", "!keep", "/abs", "../escape", "a/../b", ".git/config",
		"hooked", "big", "shared/secret", "unread",
	}, "\n"))
	// The checkout's own hook made it in the new worktree: it is kept.
	write(t, filepath.Join(repo, "hooked"), "main\n")
	write(t, filepath.Join(repo, ".git", "hooks", "post-checkout"), "#!/bin/sh\necho hook > hooked\n")
	if err := os.Chmod(filepath.Join(repo, ".git", "hooks", "post-checkout"), 0o700); err != nil {
		t.Fatal(err)
	}
	restore := worktree.SetIncludeLimit(10, 1<<20)
	defer restore()

	// From a linked worktree too, the main checkout's files are copied.
	linked := filepath.Join(t.TempDir(), "linked")
	Git(t, repo, "worktree", "add", "-q", "-b", "linked", linked)
	p := plan(t, linked)
	id, created, err := worktree.Ensure(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	included := created.Include
	p.Identity = id
	want := []string{
		"copied 3: .env, CLAUDE.local.md, conf",
		`*.log: patterns are not supported, only literal paths`,
		`!keep: patterns are not supported`,
		`/abs: absolute paths are not supported`,
		`../escape: not a path in the repository`,
		`a/../b: not a path in the repository`,
		`.git/config: git's own files are not copied`,
		`shared/secret: a symbolic link or a file is in its path`,
		`local.txt: the new worktree does not ignore it`,
		`hooked: it is in the new worktree already`,
		`big: over the copy limit (10 files or directories, 1 MiB, for all entries)`,
	}
	for _, w := range want {
		if !strings.Contains(included, w) {
			t.Errorf("report lacks %q:\n%s", w, included)
		}
	}
	// What was skipped comes first.
	if !strings.HasPrefix(included, "skipped 1") || strings.Index(included, "copied 3") < strings.Index(included, "big:") {
		t.Errorf("report order:\n%s", included)
	}
	// Tracked, not ignored and missing paths are skipped without a word.
	for _, quiet := range []string{"README", "untracked", "missing"} {
		if strings.Contains(included, quiet) {
			t.Errorf("report names %s:\n%s", quiet, included)
		}
	}
	if os.Geteuid() != 0 {
		if !strings.Contains(included, "unread: copy failed: ") {
			t.Errorf("report lacks the failed copy:\n%s", included)
		}
		if _, err := os.Lstat(filepath.Join(p.Path, "unread")); !os.IsNotExist(err) {
			t.Errorf("a failed copy left %v", err)
		}
	}
	for path, body := range map[string]string{"hooked": "hook\n", ".env": "TOKEN=fixture\n", "CLAUDE.local.md": "@AGENTS.local.md\n", "conf/sub/b": "b\n"} {
		if b, err := os.ReadFile(filepath.Join(p.Path, path)); err != nil || string(b) != body {
			t.Errorf("%s = %q %v", path, b, err)
		}
	}
	for path, mode := range map[string]os.FileMode{".env": 0o640, "conf/run": 0o750} {
		if st, err := os.Stat(filepath.Join(p.Path, path)); err != nil || st.Mode().Perm() != mode {
			t.Errorf("%s mode = %v %v, want %v", path, st.Mode(), err, mode)
		}
	}
	if link, err := os.Readlink(filepath.Join(p.Path, "conf", "link")); err != nil || link != "run" {
		t.Errorf("conf/link = %q %v", link, err)
	}
	for _, absent := range []string{"untracked.txt", "local.txt", "big", "shared"} {
		if _, err := os.Lstat(filepath.Join(p.Path, absent)); !os.IsNotExist(err) {
			t.Errorf("%s copied: %v", absent, err)
		}
	}
	if s := Git(t, p.Path, "status", "--porcelain"); s != "" {
		t.Errorf("copies show in status:\n%s", s)
	}
	// Only a worktree Ensure creates gets copies.
	if _, again, err := worktree.Ensure(ctx, p); err != nil || again != nil {
		t.Fatalf("reuse = %+v %v", again, err)
	}
	// The copies are ignored: the cleanup removes them with the worktree.
	out, err := worktree.Clean(ctx, p)
	if err != nil || !out.Removed || !strings.Contains(out.Detail, ".env") || !strings.Contains(out.Detail, "conf") {
		t.Fatalf("clean = %+v %v", out, err)
	}
}

// Without a .worktreeinclude, or without a main checkout, nothing is copied.
func TestIncludeNothing(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	p := plan(t, repo)
	if _, c, err := worktree.Ensure(ctx, p); err != nil || c == nil || c.Include != "" {
		t.Fatalf("no .worktreeinclude: %+v %v", c, err)
	}
	bare := filepath.Join(t.TempDir(), "bare.git")
	Git(t, repo, "clone", "-q", "--bare", repo, bare)
	write(t, filepath.Join(bare, worktree.IncludeFile), "README\n")
	q := worktree.Plan{Root: p.Root, Mark: p.Mark, Repo: bare, Path: filepath.Join(p.Root, "bare"), Branch: "cuejack/bare", Commit: p.Commit}
	if _, c, err := worktree.Ensure(ctx, q); err != nil || c == nil || c.Include != "" {
		t.Fatalf("bare repository: %+v %v", c, err)
	}
}

func TestIncludeCopyStopsAtTheLimit(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	mkdirs(t, filepath.Join(src, "logs"))
	write(t, filepath.Join(src, "logs", "run.log"), "123456789")
	if err := worktree.CopyEntry(src, dst, "logs", 10, 4); !errors.Is(err, worktree.ErrGrew) {
		t.Fatalf("copy over the bytes left = %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "logs", "run.log")); len(b) > 5 {
		t.Fatalf("copied %d bytes past a limit of 4", len(b))
	}
	if err := worktree.CopyEntry(src, t.TempDir(), "logs", 1, 100); !errors.Is(err, worktree.ErrGrew) {
		t.Fatalf("copy over the files left = %v", err)
	}
	if err := worktree.CopyEntry(src, t.TempDir(), "logs", 2, 9); err != nil {
		t.Fatalf("copy within the limit = %v", err)
	}
}

// What was skipped comes first and stays visible, with counts, whatever
// was copied; the report keeps its cap.
func TestIncludeReportKeepsSkips(t *testing.T) {
	var copied []string
	for i := range 10 {
		copied = append(copied, strings.Repeat(string(rune('a'+i)), 222))
	}
	got := worktree.IncludeReport(nil, copied, []string{"blocked: it is in the new worktree already"})
	if !strings.HasPrefix(got, "skipped 1: blocked: it is in the new worktree already; copied 10: aaa") ||
		!strings.Contains(got, "and ") || len(got) > worktree.IncludeNoteMax {
		t.Fatalf("report (%d bytes) = %q", len(got), got)
	}
	var skipped []string
	for i := range 100 {
		skipped = append(skipped, fmt.Sprintf("entry%02d: %s", i, strings.Repeat("x", 40)))
	}
	got = worktree.IncludeReport(nil, copied, skipped)
	if !strings.HasPrefix(got, "skipped 100: entry00: ") || !strings.Contains(got, " more; copied 10") || len(got) > worktree.IncludeNoteMax {
		t.Fatalf("report (%d bytes) = %q", len(got), got)
	}
	// An item larger than the cap is counted, never cut.
	got = worktree.IncludeReport(nil, []string{"x"}, []string{strings.Repeat("y", 3000)})
	if got != "skipped 1 (not shown); copied 1: x" {
		t.Fatalf("report = %q", got)
	}
	if got := worktree.IncludeReport(nil, []string{".env"}, nil); got != "copied 1: .env" {
		t.Fatalf("report = %q", got)
	}
	if got := worktree.IncludeReport([]string{"node_modules"}, []string{".env"}, []string{"big: why"}); got != "skipped 1: big: why; cloned 1: node_modules; copied 1: .env" {
		t.Fatalf("report = %q", got)
	}
	// Each list keeps room for the counts of the lists after it.
	got = worktree.IncludeReport(copied, copied, nil)
	if !strings.HasPrefix(got, "cloned 10: aaa") || !strings.HasSuffix(got, "; copied 10 (not shown)") || len(got) > worktree.IncludeNoteMax {
		t.Fatalf("report (%d bytes) = %q", len(got), got)
	}
}

// The git on PATH runs the real one and fails the third common-dir lookup
// alone: the first is the repository lock's, the second identify's, the
// third include's.
func TestIncludeLookupFailure(t *testing.T) {
	repo := Repo(t)
	write(t, filepath.Join(repo, ".gitignore"), ".env\n")
	Git(t, repo, "add", ".gitignore")
	Git(t, repo, "commit", "-q", "-m", "ignore")
	write(t, filepath.Join(repo, ".env"), "fixture")
	write(t, filepath.Join(repo, worktree.IncludeFile), ".env\n")
	p := plan(t, repo)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	seen := filepath.Join(bin, "seen")
	write(t, filepath.Join(bin, "git"), "#!/bin/sh\ncase \" $* \" in\n*' --git-dir '*) ;;\n*' --git-common-dir '*)\n"+
		"if [ -f '"+seen+".2' ]; then echo fixture-lookup-failure >&2; exit 75; fi\n"+
		"if [ -f '"+seen+"' ]; then touch '"+seen+".2'; fi\ntouch '"+seen+"' ;;\nesac\nexec '"+real+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, created, err := worktree.Ensure(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	included := created.Include
	if !strings.HasPrefix(included, "skipped 1: .worktreeinclude: cannot find the main checkout: ") || strings.Contains(included, "fixture-lookup-failure") ||
		!strings.HasSuffix(included, "git rev-parse failed (exit 75)") { // a stored report keeps no stderr
		t.Fatalf("report = %q", included)
	}
}

// When a failed entry's partial copy cannot be removed, the report says so
// with the removal's error, and nothing more is copied: what is left of
// it is not counted.
func TestIncludeStopsWhenARemovalFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads an unreadable file")
	}
	defer worktree.NoClone()()
	repo := Repo(t)
	write(t, filepath.Join(repo, ".gitignore"), "bad/\nnext\nlast\n")
	Git(t, repo, "add", ".gitignore")
	Git(t, repo, "commit", "-q", "-m", "ignore")
	mkdirs(t, filepath.Join(repo, "bad"))
	write(t, filepath.Join(repo, "bad", "a"), "a")
	write(t, filepath.Join(repo, "bad", "b"), "b")
	if err := os.Chmod(filepath.Join(repo, "bad", "b"), 0); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "next"), "next")
	write(t, filepath.Join(repo, "last"), "last")
	write(t, filepath.Join(repo, worktree.IncludeFile), "bad\nnext\nlast\n")
	defer worktree.SetRemoveAll(func(string) error { return errors.New("fixture removal failure") })()
	p := plan(t, repo)
	_, created, err := worktree.Ensure(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	included := created.Include
	if !strings.HasPrefix(included, "skipped 2: bad: copy failed: ") ||
		!strings.Contains(included, "; its partial copy was not removed: fixture removal failure") ||
		!strings.HasSuffix(included, ".worktreeinclude: copying stopped, 2 more entries not copied") {
		t.Fatalf("report = %q", included)
	}
	for _, name := range []string{"next", "last"} {
		if _, err := os.Lstat(filepath.Join(p.Path, name)); !os.IsNotExist(err) {
			t.Fatalf("%s copied after a failed removal: %v", name, err)
		}
	}
}

// Where the volume can clone (APFS on macOS, btrfs or XFS on Linux); also a
// clone not done in time.
func TestIncludeClone(t *testing.T) {
	if why := worktree.Cloneable(t.TempDir()); why != "" {
		t.Skipf("the temporary directory cannot clone: %s", why)
	}
	repo := Repo(t)
	write(t, filepath.Join(repo, ".gitignore"), "node_modules/\nshared\nhooked\n.env\n")
	Git(t, repo, "add", ".gitignore")
	Git(t, repo, "commit", "-q", "-m", "ignore")
	bin := filepath.Join(repo, "node_modules", "pkg", "bin")
	mkdirs(t, bin)
	for i := range 30 {
		write(t, filepath.Join(repo, "node_modules", "pkg", fmt.Sprintf("f%d.js", i)), "x")
	}
	write(t, filepath.Join(bin, "run"), "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(bin, "run"), 0o751); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, 0o750); err != nil {
		t.Fatal(err)
	}
	symlink(t, "pkg/bin/run", filepath.Join(repo, "node_modules", "run"))
	// Data on the device (synced), so a clone can share its blocks.
	blob := filepath.Join(repo, "node_modules", "pkg", "blob")
	write(t, blob, strings.Repeat("blob data ", 1<<14))
	if f, err := os.OpenFile(blob, os.O_RDWR, 0); err != nil {
		t.Fatal(err)
	} else if err := f.Sync(); err != nil {
		t.Fatal(err)
	} else {
		f.Close()
	}
	write(t, filepath.Join(repo, ".env"), "TOKEN=fixture\n")
	outside := t.TempDir()
	write(t, filepath.Join(outside, "secret"), "secret\n")
	symlink(t, outside, filepath.Join(repo, "shared"))
	write(t, filepath.Join(repo, "hooked"), "main\n")
	write(t, filepath.Join(repo, ".git", "hooks", "post-checkout"), "#!/bin/sh\necho hook > hooked\n")
	if err := os.Chmod(filepath.Join(repo, ".git", "hooks", "post-checkout"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, worktree.IncludeFile), "node_modules\nshared/secret\nhooked\n.env\n")
	defer worktree.SetIncludeLimit(10, 1<<20)()

	p := plan(t, repo)
	_, created, err := worktree.Ensure(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	const want = "skipped 2: shared/secret: a symbolic link or a file is in its path; hooked: it is in the new worktree already; cloned 2: node_modules, .env"
	if created.Include != want {
		t.Fatalf("report = %q, want %q", created.Include, want)
	}
	for path, mode := range map[string]os.FileMode{"node_modules/pkg/bin/run": 0o751, "node_modules/pkg/bin": 0o750 | os.ModeDir} {
		if st, err := os.Lstat(filepath.Join(p.Path, path)); err != nil || st.Mode() != mode {
			t.Errorf("%s mode = %v %v, want %v", path, st.Mode(), err, mode)
		}
	}
	if link, err := os.Readlink(filepath.Join(p.Path, "node_modules", "run")); err != nil || link != "pkg/bin/run" {
		t.Errorf("node_modules/run = %q %v", link, err)
	}
	if b, err := os.ReadFile(filepath.Join(p.Path, "hooked")); err != nil || string(b) != "hook\n" {
		t.Errorf("hooked = %q %v", b, err)
	}
	a, _ := os.Stat(filepath.Join(repo, ".env"))
	b, err := os.Stat(filepath.Join(p.Path, ".env"))
	if err != nil || os.SameFile(a, b) {
		t.Errorf(".env is not a separate file: %v", err)
	}
	if s := Git(t, p.Path, "status", "--porcelain"); s != "" {
		t.Errorf("clones show in status:\n%s", s)
	}
	// A clone, not a byte copy.
	checkSharedStorage(t, blob, filepath.Join(p.Path, "node_modules", "pkg", "blob"))

	// Out of time, the clones stop; node_modules is over the copy limit,
	// .env is copied.
	defer worktree.SetCloneTimeout(time.Nanosecond)()
	q := plan(t, repo)
	q.Path, q.Branch = filepath.Join(q.Root, "late"), "cuejack/late"
	_, created, err = worktree.Ensure(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(created.Include, "node_modules: over the copy limit (10 files or directories, 1 MiB, for all entries), not cloned: the clones took longer than 1ns") ||
		!strings.HasSuffix(created.Include, "; copied 1: .env") {
		t.Fatalf("report = %q", created.Include)
	}
	if _, err := os.Lstat(filepath.Join(q.Path, "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("node_modules after the time ran out: %v", err)
	}
}

// Entries within and over the limit.
func TestIncludeCloneFailure(t *testing.T) {
	repo := Repo(t)
	write(t, filepath.Join(repo, ".gitignore"), "small/\nbig/\n")
	Git(t, repo, "add", ".gitignore")
	Git(t, repo, "commit", "-q", "-m", "ignore")
	mkdirs(t, filepath.Join(repo, "small"), filepath.Join(repo, "big"))
	write(t, filepath.Join(repo, "small", "a"), "a")
	for i := range 20 {
		write(t, filepath.Join(repo, "big", fmt.Sprint(i)), "x")
	}
	write(t, filepath.Join(repo, worktree.IncludeFile), "small\nbig\n")
	defer worktree.SetIncludeLimit(10, 1<<20)()
	defer worktree.SetClone(func(_ context.Context, from, to string) error {
		if err := os.Mkdir(to, 0o700); err != nil {
			return err
		}
		write(t, filepath.Join(to, "partial"), "p")
		return errors.New("fixture clone failure")
	})()
	p := plan(t, repo)
	_, created, err := worktree.Ensure(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	const want = "skipped 1: big: over the copy limit (10 files or directories, 1 MiB, for all entries), not cloned: fixture clone failure; copied 1: small"
	if created.Include != want {
		t.Fatalf("report = %q, want %q", created.Include, want)
	}
	if _, err := os.Lstat(filepath.Join(p.Path, "big")); !os.IsNotExist(err) {
		t.Fatalf("the failed clone left %v", err)
	}
	if _, err := os.Lstat(filepath.Join(p.Path, "small", "partial")); !os.IsNotExist(err) {
		t.Fatalf("the failed clone's partial file stayed: %v", err)
	}
}

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func symlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// A failed `git worktree add` (a hook, LFS or a remote that prints its
// token URL).
func TestWorktreeAddFailureKeepsNoStderr(t *testing.T) {
	const canary = "https://user:canary-Gw2t-token@git.example/repo"
	repo := Repo(t)
	p := plan(t, repo)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	write(t, filepath.Join(bin, "git"), "#!/bin/sh\ncase \" $* \" in\n*' worktree add '*) echo 'fatal: unable to access "+canary+"' >&2; exit 128 ;;\nesac\nexec '"+real+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, _, err = worktree.Ensure(context.Background(), p)
	if err == nil || strings.Contains(err.Error(), "canary") || err.Error() != "git worktree failed (exit 128)" {
		t.Fatalf("err = %v", err)
	}
}
