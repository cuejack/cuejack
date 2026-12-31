package worktree_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/worktree"
)

// checkout is worktree.Checkout for a checkout it can tell.
func checkout(t *testing.T, dir string) (top, branch string, missing bool) {
	t.Helper()
	top, branch, missing, err := worktree.Checkout(context.Background(), dir)
	if err != nil {
		t.Fatalf("Checkout(%s): %v", dir, err)
	}
	return top, branch, missing
}

// gitTop is git's own answer for dir: its top, or "" outside a repository.
func gitTop(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel")
	cmd.Env = append(os.Environ(), "LC_ALL=C") // git translates its messages
	out, err := cmd.CombinedOutput()
	if err != nil {
		if !strings.HasPrefix(string(out), "fatal: not a git repository") {
			t.Fatalf("git rev-parse in %s: %v\n%s", dir, err, out)
		}
		return ""
	}
	return strings.TrimSpace(string(out))
}

// A stray repository above the temporary root (an empty /tmp/.git) gets
// one answer from Checkout (status), Resolve (delegate) and git, whatever
// the GIT_CEILING_DIRECTORIES spelling: with a ceiling git decides, so
// literal entries after an empty one ("/." and "//" kept as written), a
// symbolic link, a relative entry and a directory named in another case
// agree. A repository made below the ceiling is found by all. The stray
// repository is in a test directory; the real /tmp is not touched.
func TestStrayRepositoryAboveCeilingOneAnswer(t *testing.T) {
	stray := t.TempDir()
	Git(t, stray, "init", "-q")
	tmp := filepath.Join(stray, "Mixed")
	plain := filepath.Join(tmp, "plain")
	if err := os.MkdirAll(plain, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(tmp, link); err != nil {
		t.Fatal(err)
	}
	sep := string(os.PathListSeparator)
	ctx := context.Background()
	cases := []struct {
		name, ceiling, dir string
		outside            bool // the answer where it does not depend on git's reading
	}{
		{"ceiling", tmp, plain, true},
		{"ceiling through a symbolic link", link, plain, true},
		{"several entries", "/nonexistent" + sep + tmp, plain, true},
		{"no ceiling", "", plain, false},
		{"link after an empty entry", sep + link, plain, false},
		{"relative entry", "Mixed", plain, false},
		{"literal entry ending in /.", sep + tmp + "/.", plain, false},
		{"literal entry with //", sep + stray + "//Mixed", plain, false},
	}
	if _, err := os.Stat(filepath.Join(stray, "MIXED", "plain")); err == nil {
		// A file system that ignores case (macOS by default): git walks
		// the physical directory, whatever the spelling of the path.
		cases = append(cases, struct {
			name, ceiling, dir string
			outside            bool
		}{"directory named in another case", tmp, filepath.Join(stray, "MIXED", "plain"), true})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("GIT_CEILING_DIRECTORIES", c.ceiling)
			top, branch, _ := checkout(t, c.dir)
			_, rerr := worktree.Resolve(ctx, c.dir, "")
			want := gitTop(t, c.dir)
			outside := top == c.dir && branch == ""
			switch {
			case outside != (want == "") || outside != errors.Is(rerr, worktree.ErrNotRepo):
				t.Fatalf("Checkout %q, git %q, Resolve %v: they disagree", top, want, rerr)
			case !outside && (!sameDir(top, stray) || !sameDir(want, stray) || !errors.Is(rerr, worktree.ErrBase)):
				// The stray repository has no commit: delegate finds it
				// and refuses its base.
				t.Fatalf("Checkout %q, git %q, Resolve %v: want the stray repository %s for all", top, want, rerr, stray)
			case c.outside && !outside:
				t.Fatalf("Checkout %q, git %q, Resolve %v: want outside git", top, want, rerr)
			}
		})
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", tmp)
	repo := filepath.Join(tmp, "repo")
	Git(t, tmp, "init", "-q", "-b", "main", repo)
	Git(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	sub := filepath.Join(repo, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := worktree.Resolve(ctx, sub, "")
	if top, branch, _ := checkout(t, sub); top != repo || branch != "main" || err != nil || b.Repo != gitTop(t, sub) {
		t.Fatalf("own repository: Checkout %q %q, Resolve %+v %v", top, branch, b, err)
	}
}

func sameDir(a, b string) bool {
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(x, y)
}

// Checkout decides alone only in the plain case: no ceiling in the
// environment and a candidate this (non-root) user owns; it then runs no
// git. Otherwise git decides (safe.directory lives in git's configuration;
// git compares a root process with SUDO_UID): Checkout asks git once,
// under its bound, and takes git's answer. A refusal, a failure, an empty
// answer or no answer in time is unknown (ErrCheck), with no branch, never
// outside git.
func TestCheckoutLeavesOwnershipToGit(t *testing.T) {
	repo := Repo(t)
	deep := filepath.Join(repo, "deep")
	if err := os.Mkdir(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	fake := func(body string) {
		t.Helper()
		write(t, filepath.Join(bin, "git"), "#!/bin/sh\necho \"$*\" >> '"+calls+"'\n"+body)
		if err := os.Chmod(filepath.Join(bin, "git"), 0o700); err != nil {
			t.Fatal(err)
		}
		os.Remove(calls)
	}
	ran := func() bool { _, err := os.Stat(calls); return err == nil }
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := context.Background()
	fake("exec '" + real + "' \"$@\"\n")
	if top, branch, _ := checkout(t, deep); top != repo || branch != "main" || !ran() {
		t.Fatalf("with a ceiling (testenv's): %q %q, git ran: %v", top, branch, ran())
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", "")
	if os.Geteuid() != 0 {
		fake("exec '" + real + "' \"$@\"\n")
		if top, branch, _ := checkout(t, deep); top != repo || branch != "main" || ran() {
			t.Fatalf("own checkout: %q %q, git ran: %v", top, branch, ran())
		}
	}
	for name, uid := range map[string]int{"root": 0, "another user": os.Geteuid() + 1} {
		restore := worktree.SetEUID(uid)
		fake("exec '" + real + "' \"$@\"\n")
		if top, branch, _ := checkout(t, deep); top != repo || branch != "main" || !ran() {
			t.Fatalf("%s, git allows it: %q %q, git ran: %v", name, top, branch, ran())
		}
		restore()
	}
	defer worktree.SetEUID(os.Geteuid() + 1)()
	fake("echo 'fatal: not a git repository (or any of the parent directories): .git' >&2\nexit 128\n")
	if top, branch, _ := checkout(t, deep); top != deep || branch != "" {
		t.Fatalf("git finds none: %q %q", top, branch)
	}
	for name, body := range map[string]string{
		"refused":      "echo \"fatal: detected dubious ownership in repository at '" + repo + "'\" >&2\nexit 128\n",
		"failed":       "exit 2\n",
		"empty answer": "exit 0\n",
		"no answer":    "exec sleep 5\n",
	} {
		fake(body)
		// Only the git that never answers meets the caller's deadline.
		bounded, cancel := ctx, func() {}
		if name == "no answer" {
			bounded, cancel = context.WithTimeout(ctx, 200*time.Millisecond)
		}
		start := time.Now()
		top, branch, missing, err := worktree.Checkout(bounded, deep)
		cancel()
		if !errors.Is(err, worktree.ErrCheck) || top != repo || branch != "" || missing || name == "no answer" && time.Since(start) > 4*time.Second {
			t.Fatalf("%s: %q %q %v %v after %v: want unknown", name, top, branch, missing, err, time.Since(start))
		}
	}
}
