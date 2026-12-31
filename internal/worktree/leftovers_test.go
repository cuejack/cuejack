package worktree_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/worktree"
)

// leftoverFixture is a repository with a worktree directory under a
// temporary root.
type leftoverFixture struct {
	repo, dir string
}

func newLeftovers(t *testing.T) leftoverFixture {
	t.Helper()
	f := leftoverFixture{repo: Repo(t), dir: filepath.Join(t.TempDir(), "repo")}
	if err := os.Mkdir(f.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return f
}

// add makes a git worktree named name on a new branch from main.
func (f leftoverFixture) add(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(f.dir, name)
	Git(t, f.repo, "worktree", "add", "-q", "-b", "cuejack/"+strings.ReplaceAll(name, "\n", "-"), p, "main")
	return p
}

func (f leftoverFixture) scan(t *testing.T, recorded ...string) worktree.Scan {
	t.Helper()
	return worktree.Leftovers(context.Background(), []worktree.Dir{{Dir: f.dir, Repos: []worktree.Repo{{Repo: f.repo, Base: "refs/heads/main"}}}}, recorded, 100)
}

func byPath(s worktree.Scan) map[string]worktree.Leftover {
	out := map[string]worktree.Leftover{}
	for _, l := range s.Entries {
		out[l.Path] = l
	}
	return out
}

func mkdir(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLeftoversSayWhatIsThere(t *testing.T) {
	f := newLeftovers(t)
	merged, ahead, dirty, named := f.add(t, "merged"), f.add(t, "ahead"), f.add(t, "dirty"), f.add(t, "named")
	write(t, filepath.Join(ahead, "new"), "x\n")
	Git(t, ahead, "add", "new")
	Git(t, ahead, "commit", "-q", "-m", "ahead")
	write(t, filepath.Join(dirty, "untracked"), "x\n")
	home := mkdir(t, filepath.Join(f.dir, "home", "Library"))
	write(t, filepath.Join(home, "count"), strings.Repeat("x", 1000))
	Git(t, f.repo, "worktree", "lock", merged)

	s := f.scan(t, named)
	got := byPath(s)
	if s.Cut != "" || len(got) != 4 {
		t.Fatalf("scan = %+v, want ahead, dirty, home, merged", s)
	}
	if m := got[merged]; m.Kind != worktree.KindDirectory || m.Worktree != worktree.Yes || m.Repository != f.repo ||
		m.Branch != "cuejack/merged" || !m.Locked || m.Merged != worktree.Yes || m.Clean != worktree.Yes {
		t.Fatalf("merged = %+v", m)
	}
	if a := got[ahead]; a.Merged != worktree.No || a.Clean != worktree.Yes || a.Locked {
		t.Fatalf("ahead = %+v", a)
	}
	if d := got[dirty]; d.Merged != worktree.Yes || d.Clean != worktree.No {
		t.Fatalf("dirty = %+v", d)
	}
	h := got[filepath.Join(f.dir, "home")]
	if h.Worktree != worktree.No || h.Size < 1000 || h.SizeNote != "" || h.ChangedAt.IsZero() || h.Merged != "" {
		t.Fatalf("home = %+v", h)
	}
	for _, p := range []string{merged, ahead, dirty, named, home} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("the scan removed %s: %v", p, err)
		}
	}
	// Without a base, merged is unknown and says why.
	s = worktree.Leftovers(context.Background(), []worktree.Dir{{Dir: f.dir, Repos: []worktree.Repo{{Repo: f.repo}}}}, nil, 100)
	if m := byPath(s)[merged]; m.Merged != worktree.Unknown || m.MergedNote == "" {
		t.Fatalf("no base: %+v", m)
	}
}

// A record written through a symbolic link to the root or another case,
// and a directory given in two spellings.
func TestLeftoversOneIdentity(t *testing.T) {
	f := newLeftovers(t)
	named := f.add(t, "named")
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(filepath.Dir(f.dir), alias); err != nil {
		t.Fatal(err)
	}
	aliased := filepath.Join(alias, "repo", "named")
	dirs := []worktree.Dir{
		{Dir: f.dir, Repos: []worktree.Repo{{Repo: f.repo, Base: "main"}}},
		{Dir: filepath.Join(alias, "repo"), Repos: []worktree.Repo{{Repo: f.repo, Base: "main"}}},
	}
	if s := worktree.Leftovers(context.Background(), dirs, []string{aliased}, 100); len(s.Entries) != 0 || s.Cut != "" {
		t.Fatalf("a record through an alias: %+v", s)
	}
	stray := mkdir(t, filepath.Join(f.dir, "stray"))
	if s := worktree.Leftovers(context.Background(), dirs, []string{aliased}, 100); len(s.Entries) != 1 || s.Entries[0].Path != stray {
		t.Fatalf("two spellings of one directory: %+v", s)
	}
	upper := filepath.Join(f.dir, "NAMED")
	if _, err := os.Stat(upper); err != nil {
		t.Logf("case-sensitive volume: no case alias to check")
		return
	}
	if s := f.scan(t, upper); len(byPath(s)) != 1 || byPath(s)[named].Path != "" {
		t.Fatalf("a record in another case: %+v", s)
	}
}

// A FIFO or a symbolic link as the directory and as an entry.
func TestLeftoversFollowAndBlockNothing(t *testing.T) {
	f := newLeftovers(t)
	target := mkdir(t, filepath.Join(t.TempDir(), "target"))
	write(t, filepath.Join(target, "big"), strings.Repeat("x", 100000))
	if err := os.Symlink(target, filepath.Join(f.dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(f.dir, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	fifoDir := filepath.Join(t.TempDir(), "fifo-dir")
	if err := syscall.Mkfifo(fifoDir, 0o600); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(t.TempDir(), "link-dir")
	if err := os.Symlink(f.dir, linkDir); err != nil {
		t.Fatal(err)
	}
	done := make(chan worktree.Scan, 1)
	go func() {
		done <- worktree.Leftovers(context.Background(), []worktree.Dir{
			{Dir: f.dir, Repos: []worktree.Repo{{Repo: f.repo}}},
			{Dir: fifoDir, Repos: []worktree.Repo{{Repo: f.repo}}},
			{Dir: linkDir + "/", Repos: []worktree.Repo{{Repo: f.repo}}},
		}, nil, 100)
	}()
	var s worktree.Scan
	select {
	case s = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the scan blocked")
	}
	got := byPath(s)
	if l := got[filepath.Join(f.dir, "link")]; l.Kind != worktree.KindSymlink || l.Size >= 100000 || l.Worktree != worktree.No {
		t.Fatalf("link entry = %+v", l)
	}
	if p := got[filepath.Join(f.dir, "fifo")]; p.Kind != worktree.KindOther {
		t.Fatalf("fifo entry = %+v", p)
	}
	if d := got[fifoDir]; d.Unreadable != "not a directory" {
		t.Fatalf("fifo directory = %+v", d)
	}
	if len(s.Entries) != 3 {
		t.Fatalf("entries = %+v (the linked directory is the same as the first)", s.Entries)
	}
	// A link as the directory itself, in its only spelling, is not followed.
	s = worktree.Leftovers(context.Background(), []worktree.Dir{{Dir: linkDir, Repos: []worktree.Repo{{Repo: f.repo}}}}, nil, 100)
	if len(s.Entries) != 1 || s.Entries[0].Unreadable != "a symbolic link: not followed" {
		t.Fatalf("linked directory = %+v", s)
	}
}

// An unreadable directory, and an unreadable part of an entry.
func TestLeftoversUnreadableIsShown(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	f := newLeftovers(t)
	locked := mkdir(t, filepath.Join(f.dir, "stray", "locked"))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	s := f.scan(t)
	if len(s.Entries) != 1 || !strings.HasPrefix(s.Entries[0].SizeNote, "at least:") || !strings.Contains(s.Entries[0].SizeNote, "1 entries unreadable") {
		t.Fatalf("unreadable part: %+v", s)
	}
	if err := os.Chmod(f.dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(f.dir, 0o700) })
	if s := f.scan(t); len(s.Entries) != 1 || s.Entries[0].Path != f.dir || s.Entries[0].Unreadable == "" || s.Entries[0].Worktree != worktree.Unknown {
		t.Fatalf("unreadable directory: %+v", s)
	}
	if s := worktree.Leftovers(context.Background(), []worktree.Dir{{Dir: filepath.Join(t.TempDir(), "absent")}}, nil, 10); len(s.Entries) != 0 || s.Cut != "" {
		t.Fatalf("absent directory: %+v", s)
	}
}

// An unreadable untracked directory makes git warn.
func TestLeftoversStatusReadsOnly(t *testing.T) {
	f := newLeftovers(t)
	w := f.add(t, "stale")
	// Same contents, new mtime: a status with optional locks rewrites the
	// index to refresh its stat data.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(w, "README"), old, old); err != nil {
		t.Fatal(err)
	}
	index := strings.TrimSpace(Git(t, w, "rev-parse", "--git-path", "index"))
	if !filepath.IsAbs(index) {
		index = filepath.Join(w, index)
	}
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	if l := byPath(f.scan(t))[w]; l.Clean != worktree.Yes {
		t.Fatalf("stale stat data: %+v", l)
	}
	if after, _ := os.ReadFile(index); string(after) != string(before) {
		t.Fatal("the status read rewrote the index")
	}
	if os.Geteuid() == 0 {
		return
	}
	hidden := mkdir(t, filepath.Join(w, "hidden"))
	write(t, filepath.Join(hidden, "file"), "x\n")
	if err := os.Chmod(hidden, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(hidden, 0o700) })
	if l := byPath(f.scan(t))[w]; l.Clean != worktree.Unknown || l.CleanNote == "" {
		t.Fatalf("an unreadable untracked directory: %+v", l)
	}
}

// A worktree whose path holds a newline, and a listing git fails or cuts.
func TestLeftoversMembershipIsTyped(t *testing.T) {
	f := newLeftovers(t)
	odd := f.add(t, "new\nline")
	if l := byPath(f.scan(t))[odd]; l.Worktree != worktree.Yes {
		t.Fatalf("a newline path: %+v", l)
	}
	plain := mkdir(t, filepath.Join(f.dir, "plain"))
	notRepo := t.TempDir()
	s := worktree.Leftovers(context.Background(), []worktree.Dir{{Dir: f.dir, Repos: []worktree.Repo{{Repo: notRepo}}}}, nil, 100)
	if l := byPath(s)[plain]; l.Worktree != worktree.Unknown || !strings.Contains(l.WorktreeNote, notRepo) {
		t.Fatalf("a failed listing: %+v", l)
	}
	restore := worktree.SetScanBounds(8*time.Second, 64)
	defer restore()
	if l := byPath(f.scan(t))[plain]; l.Worktree != worktree.Unknown || !strings.Contains(l.WorktreeNote, "more than the bound") {
		t.Fatalf("a cut listing: %+v", l)
	}
	for _, bad := range []string{"worktree /a\x00branch refs/heads/x", "branch refs/heads/x\x00\x00"} {
		if _, err := worktree.ParseWorktreeList([]byte(bad)); err == nil {
			t.Fatalf("parsed malformed %q", bad)
		}
	}
	if paths, err := worktree.ParseWorktreeList([]byte("worktree /a\nb\x00HEAD 1\x00branch refs/heads/x\x00\x00worktree /c\x00detached\x00\x00")); err != nil ||
		len(paths) != 2 || paths[0] != "/a\nb" {
		t.Fatalf("parse = %q, %v", paths, err)
	}
}

// More names than one read takes, more entries than the limit, the scan's
// one deadline; no entry shown.
func TestLeftoversSayEveryCut(t *testing.T) {
	f := newLeftovers(t)
	var recorded []string
	for i := range 401 {
		recorded = append(recorded, mkdir(t, filepath.Join(f.dir, fmt.Sprintf("w%03d", i))))
	}
	if s := f.scan(t, recorded...); len(s.Entries) != 0 || !strings.Contains(s.Cut, "more than 400 names") {
		t.Fatalf("names cut with no entry: %+v", s)
	}
	s := worktree.Leftovers(context.Background(), []worktree.Dir{{Dir: f.dir, Repos: []worktree.Repo{{Repo: f.repo}}}}, nil, 2)
	if len(s.Entries) != 2 || !strings.Contains(s.Cut, "more than 2 entries") {
		t.Fatalf("entries cut: %d entries, cut %q", len(s.Entries), s.Cut)
	}
	restore := worktree.SetScanBounds(time.Nanosecond, 256<<10)
	defer restore()
	if s := f.scan(t); !strings.Contains(s.Cut, "the scan ran out of time") {
		t.Fatalf("deadline: cut %q", s.Cut)
	}
}
