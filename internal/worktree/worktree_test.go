package worktree_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/worktree"
)

// includeBroken is a repository whose config includes a malformed file
// named "not a git repository.conf": git fails with exit 128 and a
// diagnostic that names the file, not with its own non-repository
// answer.
func includeBroken(t *testing.T) string {
	t.Helper()
	repo := Repo(t)
	included := filepath.Join(repo, "not a git repository.conf")
	write(t, included, "[broken\n")
	Git(t, repo, "config", "include.path", included)
	return repo
}

// Repo creates a temporary repository with one commit on main. Commits use
// explicit identity and no signing, so the user's git config cannot interfere.
func Repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	Git(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "README"), "fixture\n")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "sub", "file"), "x\n")
	Git(t, dir, "add", ".")
	Git(t, dir, "commit", "-q", "-m", "init")
	return dir
}

// Git runs git in dir with a fixed identity and no signing.
func Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=fixture", "-c", "user.email=fixture@invalid", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestResolve(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	head := Git(t, repo, "rev-parse", "HEAD")
	b, err := worktree.Resolve(ctx, filepath.Join(repo, "sub"), "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Subdir != "sub" || b.Name != "main" || b.Ref != "refs/heads/main" || b.Commit != head {
		t.Fatalf("base = %+v", b)
	}
	// An explicit commit has no ref.
	if b, err := worktree.Resolve(ctx, repo, head[:12]); err != nil || b.Commit != head || b.Ref != "" || b.Subdir != "" {
		t.Fatalf("commit base = %+v %v", b, err)
	}
	for _, bad := range []string{"nope", "-x", "main\nx"} {
		if _, err := worktree.Resolve(ctx, repo, bad); !errors.Is(err, worktree.ErrBase) {
			t.Fatalf("base %q: %v", bad, err)
		}
	}
	if _, err := worktree.Resolve(ctx, t.TempDir(), ""); !errors.Is(err, worktree.ErrNotRepo) {
		t.Fatalf("non-repo: %v", err)
	}
	// A checkout git cannot read is ErrCheck, never ErrNotRepo; git's
	// message is in GitMessage only, not in the error's text or description.
	broken := t.TempDir()
	Git(t, broken, "init", "-q")
	if err := os.WriteFile(filepath.Join(broken, ".git", "config"), []byte("[broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := worktree.Resolve(ctx, broken, ""); !errors.Is(err, worktree.ErrCheck) || errors.Is(err, worktree.ErrNotRepo) ||
		strings.Contains(err.Error(), "bad config") || strings.Contains(redact.Cause(err), "bad config") ||
		!strings.Contains(worktree.GitMessage(err), "bad config") {
		t.Fatalf("bad config: %v", err)
	}
	Git(t, repo, "checkout", "-q", "--detach")
	if _, err := worktree.Resolve(ctx, repo, ""); !errors.Is(err, worktree.ErrBase) {
		t.Fatalf("detached HEAD without a base: %v", err)
	}
	if _, err := worktree.Resolve(ctx, repo, "main"); err != nil {
		t.Fatalf("detached HEAD with a base: %v", err)
	}
	// Another repository's variables, inherited by the daemon, do not
	// redirect it.
	other := Repo(t)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	if b, err := worktree.Resolve(ctx, filepath.Join(repo, "sub"), "main"); err != nil || b.Subdir != "sub" || realpath(b.Repo) != realpath(repo) {
		t.Fatalf("with GIT_DIR set: %+v %v", b, err)
	}
}

func realpath(p string) string {
	r, _ := filepath.EvalSymlinks(p)
	return r
}

func plan(t *testing.T, repo string) worktree.Plan {
	t.Helper()
	b, err := worktree.Resolve(context.Background(), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "wt")
	return worktree.Plan{Root: root, Mark: "ws_fixture", Repo: b.Repo, Path: filepath.Join(root, "ctx_1"), Branch: "cuejack/abc", BaseRef: b.Ref, Commit: b.Commit}
}

// ensure creates the plan's worktree and records its identity.
func ensure(t *testing.T, p *worktree.Plan) {
	t.Helper()
	id, _, err := worktree.Ensure(context.Background(), *p)
	if err != nil {
		t.Fatal(err)
	}
	p.Identity = id
}

// Ensure creates the worktree once and reuses it. A recorded worktree whose
// directory is gone is an explicit error: nothing is recreated, and its
// registration and branch are left as they are.
func TestEnsure(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	p := plan(t, repo)
	ensure(t, &p)
	if id, _, err := worktree.Ensure(ctx, p); err != nil || id != p.Identity || worktree.Check(ctx, p) != nil {
		t.Fatalf("reuse = %+v %v, want %+v", id, err, p.Identity)
	}
	if p.Identity.AdminInode == 0 {
		t.Fatalf("identity = %+v", p.Identity)
	}
	if n := strings.Count(Git(t, repo, "worktree", "list"), "\n") + 1; n != 2 {
		t.Fatalf("worktrees = %d", n)
	}
	if err := os.RemoveAll(p.Path); err != nil {
		t.Fatal(err)
	}
	before := Git(t, repo, "worktree", "list", "--porcelain")
	for _, err := range []error{func() error { _, _, err := worktree.Ensure(ctx, p); return err }(), worktree.Check(ctx, p)} {
		if !errors.Is(err, worktree.ErrMissing) {
			t.Fatalf("missing directory: %v", err)
		}
	}
	if _, err := os.Stat(p.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the worktree was recreated")
	}
	if after := Git(t, repo, "worktree", "list", "--porcelain"); after != before || Git(t, repo, "branch", "--list", "cuejack/abc") == "" {
		t.Fatalf("the registration or branch changed:\n%s\n%s", before, after)
	}
}

// The identity is the admin directory, its inode and the mark in it, nothing
// else: a record made before the volume was mounted again (a reboot gives it
// another device number) still passes the check and is reused, and so is
// still cleaned. One made before there were marks, whose directory has none,
// does too, and gets no mark.
func TestIdentityIsPathInodeAndMark(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	for _, mark := range []bool{true, false} {
		p := plan(t, repo)
		ensure(t, &p)
		file := filepath.Join(p.Identity.AdminDir, "cuejack")
		text, err := os.ReadFile(file)
		if err != nil || string(text) != p.Mark {
			t.Fatalf("mark = %q %v", text, err)
		}
		// A run that ended before it recorded the identity finds the same one.
		again := p
		again.Identity = worktree.Identity{}
		if id, _, err := worktree.Ensure(ctx, again); err != nil || id != p.Identity {
			t.Fatalf("found = %+v %v, want %+v", id, err, p.Identity)
		}
		if !mark {
			text = nil
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			if err := worktree.Check(ctx, p); err == nil {
				t.Fatal("a worktree without its recorded mark passed the check")
			}
		}
		st, err := os.Stat(p.Identity.AdminDir)
		if err != nil {
			t.Fatal(err)
		}
		recorded := p
		recorded.Identity = worktree.Identity{AdminDir: p.Identity.AdminDir, AdminInode: uint64(st.Sys().(*syscall.Stat_t).Ino), AdminMark: string(text)}
		if err := worktree.Check(ctx, recorded); err != nil {
			t.Fatalf("mark %v: the recorded identity failed the check: %v", mark, err)
		}
		if id, _, err := worktree.Ensure(ctx, recorded); err != nil || id != recorded.Identity {
			t.Fatalf("mark %v: reuse = %+v %v", mark, id, err)
		}
		if _, err := worktree.ReadStanding(ctx, recorded); err != nil {
			t.Fatalf("mark %v: standing: %v", mark, err)
		}
		if _, err := os.Stat(file); (err == nil) != mark {
			t.Fatalf("mark %v: the mark file: %v", mark, err)
		}
		if out, err := worktree.Clean(ctx, recorded); err != nil || !out.Removed {
			t.Fatalf("mark %v: clean = %+v %v", mark, out, err)
		}
		if _, err := os.Stat(p.Identity.AdminDir); !os.IsNotExist(err) {
			t.Fatalf("mark %v: the admin directory is left: %v", mark, err)
		}
	}
}

// A worktree removed and created again at the same path, even on the same
// branch, reuses the admin path, and on ext4 its inode, but has no mark: it
// is not ours. The branch checked out is not part of the identity: an executor may
// create and switch branches in its worktree.
func TestIdentityTellsReplacementsApart(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	p := plan(t, repo)
	ensure(t, &p)
	Git(t, repo, "worktree", "remove", p.Path)
	Git(t, repo, "branch", "-D", "cuejack/abc")
	Git(t, repo, "worktree", "add", "-q", "-b", "cuejack/abc", p.Path)
	st, err := os.Stat(p.Identity.AdminDir)
	if err != nil {
		t.Fatalf("the replacement does not reuse the admin path: %v", err)
	}
	ino := uint64(st.Sys().(*syscall.Stat_t).Ino)
	t.Logf("inode reused: %v", ino == p.Identity.AdminInode)
	p.Identity.AdminInode = ino // as ext4 does, on every file system
	if _, _, err := worktree.Ensure(ctx, p); err == nil {
		t.Fatal("a replacement at the same path was reused")
	}
	if err := worktree.Check(ctx, p); err == nil {
		t.Fatal("a replacement passed the check")
	}
	if _, err := worktree.ReadStanding(ctx, p); !errors.Is(err, worktree.ErrNotRecorded) {
		t.Fatalf("standing of a replacement: %v", err)
	}
	if out, _ := worktree.Clean(ctx, p); out.Removed {
		t.Fatal("cleanup removed a replacement")
	}
	if out, _ := worktree.Remove(ctx, p); out.Removed {
		t.Fatal("the owner's force removed a replacement")
	}
	// The executor works on a branch of its own and goes back: still ours.
	// Its commits there are on a branch, not at risk: the worktree goes, the
	// context's branch (at its base) is deleted and the executor's is kept.
	q := plan(t, repo)
	q.Branch = "cuejack/def"
	ensure(t, &q)
	Git(t, q.Path, "checkout", "-q", "-b", "fix-x")
	if err := worktree.Check(ctx, q); err != nil {
		t.Fatalf("a worktree on another branch failed the check: %v", err)
	}
	if _, _, err := worktree.Ensure(ctx, q); err != nil {
		t.Fatalf("a worktree on another branch was not reused: %v", err)
	}
	Git(t, q.Path, "commit", "-q", "--allow-empty", "-m", "fix")
	Git(t, q.Path, "checkout", "-q", "cuejack/def")
	if out, _ := worktree.Clean(ctx, q); !out.Removed || out.Detail != "removed; branch cuejack/def deleted" {
		t.Fatalf("cleanup with work left on another branch = %+v", out)
	}
	if Git(t, repo, "branch", "--list", "fix-x") == "" {
		t.Fatal("the executor's branch was deleted")
	}
}

// Before the identity is recorded, a tree at the path is ours only with this
// workspace's mark: after a crash between the mark and the record. One
// without it, from a crash before the mark or made again by the user, and one
// with another workspace's mark, is refused, stays as it is and gets no mark.
// Once the owner removed it, Ensure makes the worktree.
func TestEnsureTakesOnlyItsMark(t *testing.T) {
	ctx := context.Background()
	none := plan(t, Repo(t))
	none.Mark = ""
	if _, _, err := worktree.Ensure(ctx, none); err == nil {
		t.Fatal("a plan without a mark was taken")
	}
	if _, err := os.Lstat(none.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a plan without a mark made a worktree: %v", err)
	}
	for name, c := range map[string]struct {
		mark     string // in the first tree; "" is a crash before the mark
		replaced bool
		again    string // in the replacement
		ours     bool
	}{
		"before the mark":               {},
		"before the mark, replaced":     {replaced: true},
		"after the mark":                {mark: "ws_fixture", ours: true},
		"after the mark, replaced":      {mark: "ws_fixture", replaced: true},
		"replaced by another workspace": {mark: "ws_fixture", replaced: true, again: "ws_fixture2"},
	} {
		t.Run(name, func(t *testing.T) {
			repo := Repo(t)
			p := plan(t, repo)
			ensure(t, &p)
			made := p.Identity
			p.Identity = worktree.Identity{}
			file := filepath.Join(made.AdminDir, "cuejack")
			mark := c.mark
			if c.replaced {
				Git(t, repo, "worktree", "remove", p.Path)
				Git(t, repo, "worktree", "add", "-q", p.Path, p.Branch)
				mark = c.again
			}
			if err := os.RemoveAll(file); err != nil {
				t.Fatal(err)
			}
			if mark != "" {
				if err := os.WriteFile(file, []byte(mark), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			own := filepath.Join(p.Path, "own")
			if err := os.WriteFile(own, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			id, created, err := worktree.Ensure(ctx, p)
			if c.ours {
				if err != nil || created != nil || id != made {
					t.Fatalf("ours = %+v %v %v", id, created, err)
				}
				return
			}
			if err == nil || id.Recorded() || !strings.Contains(err.Error(), p.Path) || !strings.Contains(err.Error(), "does not have this workspace's mark") ||
				!strings.Contains(err.Error(), "kept unchanged") || !strings.Contains(err.Error(), "git worktree remove") {
				t.Fatalf("refusal = %+v %v", id, err)
			}
			if b, _ := os.ReadFile(file); string(b) != mark {
				t.Fatalf("the mark is %q, want %q", b, mark)
			}
			if _, err := os.Stat(own); err != nil {
				t.Fatal(err)
			}
			Git(t, repo, "worktree", "remove", "--force", p.Path)
			if id, created, err := worktree.Ensure(ctx, p); err != nil || created == nil || id.AdminMark != p.Mark {
				t.Fatalf("after the removal = %+v %v %v", id, created, err)
			}
		})
	}
}

// An entry of the mark's name that is empty, a link, too large or no file is
// neither a mark nor the absence of one: no recorded identity matches, with
// a mark or from before there were marks, and nothing of it is returned.
func TestMalformedMarkIsAnError(t *testing.T) {
	ctx := context.Background()
	for name, put := range map[string]func(file, copied string) error{
		"empty":           func(file, _ string) error { return os.WriteFile(file, nil, 0o600) },
		"dangling link":   func(file, _ string) error { return os.Symlink(file+"-gone", file) },
		"link to a mark":  func(file, copied string) error { return os.Symlink(copied, file) },
		"larger than any": func(file, _ string) error { return os.WriteFile(file, make([]byte, 2<<10), 0o600) },
		"directory":       func(file, _ string) error { return os.Mkdir(file, 0o700) },
	} {
		t.Run(name, func(t *testing.T) {
			repo := Repo(t)
			p := plan(t, repo)
			ensure(t, &p)
			file := filepath.Join(p.Identity.AdminDir, "cuejack")
			copied := filepath.Join(p.Identity.AdminDir, "copied")
			if err := os.Rename(file, copied); err != nil {
				t.Fatal(err)
			}
			if err := put(file, copied); err != nil {
				t.Fatal(err)
			}
			old := p
			old.Identity.AdminMark = ""
			for _, q := range []worktree.Plan{p, old} {
				if id, _, err := worktree.Ensure(ctx, q); err == nil || !strings.Contains(err.Error(), "its mark") || id != (worktree.Identity{}) {
					t.Fatalf("Ensure = %+v %v", id, err)
				}
				if worktree.Check(ctx, q) == nil {
					t.Fatal("Check passed")
				}
				if _, err := worktree.ReadStanding(ctx, q); err == nil {
					t.Fatal("ReadStanding passed")
				}
				if out, _ := worktree.Clean(ctx, q); out.Removed {
					t.Fatal("Clean removed it")
				}
				if out, _ := worktree.Remove(ctx, q); out.Removed {
					t.Fatal("Remove removed it")
				}
			}
			old.Identity = worktree.Identity{}
			if id, _, err := worktree.Ensure(ctx, old); err == nil || !strings.Contains(err.Error(), "its mark") || id != (worktree.Identity{}) {
				t.Fatalf("not recorded: Ensure = %+v %v", id, err)
			}
		})
	}
}

// The planned path is never redirected or taken over: a symbolic link at it
// (even to another worktree of the same repository), a worktree that is not
// the recorded one, a plain directory, or an existing branch of the
// context's name are refused, and cleanup leaves them untouched.
func TestEnsureRefusesWhatIsNotOurs(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	victim := plan(t, repo)
	victim.Branch = "cuejack/victim"
	ensure(t, &victim)

	link := plan(t, repo)
	if err := os.MkdirAll(link.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim.Path, link.Path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := worktree.Ensure(ctx, link); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("symlink: %v", err)
	}
	link.Identity = victim.Identity // even with the victim's identity
	if out, err := worktree.Clean(ctx, link); err != nil || out.Removed {
		t.Fatalf("clean through a symlink = %+v %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(victim.Path, "README")); err != nil {
		t.Fatal("cleanup through a symlink touched another worktree")
	}

	// Another worktree at our path is not ours.
	squat := plan(t, repo)
	Git(t, repo, "worktree", "add", "-q", "-b", "someone/else", squat.Path)
	if _, _, err := worktree.Ensure(ctx, squat); err == nil || !strings.Contains(err.Error(), "does not have this workspace's mark") {
		t.Fatalf("someone else's worktree: %v", err)
	}
	squat.Identity = victim.Identity
	if _, _, err := worktree.Ensure(ctx, squat); err == nil {
		t.Fatal("a worktree with another identity was reused")
	}
	if out, _ := worktree.Clean(ctx, squat); out.Removed {
		t.Fatal("cleanup removed a worktree that is not the recorded one")
	}

	// A plain directory, and an existing branch of our name.
	plain := plan(t, repo)
	if err := os.MkdirAll(plain.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := worktree.Ensure(ctx, plain); err == nil || !strings.Contains(err.Error(), "not a worktree") {
		t.Fatalf("plain directory: %v", err)
	}
	taken := plan(t, repo)
	taken.Branch = "cuejack/taken"
	Git(t, repo, "branch", "cuejack/taken", Git(t, repo, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "other"))
	if _, _, err := worktree.Ensure(ctx, taken); err == nil || !strings.Contains(err.Error(), "is not taken for this workspace") {
		t.Fatalf("existing branch: %v", err)
	}
}

// Cleanup keeps a directory with uncommitted files (untracked included) or
// commits on no branch that the base lacks, and removes it otherwise.
// Ignored files are deleted with a removal, and named in its detail. After a
// removal the context's branch is deleted when the base contains its tip, and
// kept with the reason otherwise.
func TestClean(t *testing.T) {
	ctx := context.Background()
	commit := func(t *testing.T, dir string) {
		Git(t, dir, "commit", "-q", "--allow-empty", "-m", "work")
	}
	cases := map[string]struct {
		work    func(t *testing.T, repo string, p worktree.Plan)
		removed bool
		detail  string
		branch  bool // the context branch remains
	}{
		"clean": {func(*testing.T, string, worktree.Plan) {}, true, "removed; branch cuejack/abc deleted", false},
		"untracked": {func(t *testing.T, _ string, p worktree.Plan) {
			write(t, filepath.Join(p.Path, "new"), "untracked\n")
		}, false, "kept: 1 uncommitted file", true},
		"uncommitted": {func(t *testing.T, _ string, p worktree.Plan) {
			write(t, filepath.Join(p.Path, "README"), "changed\n")
		}, false, "kept: 1 uncommitted file", true},
		"ignored only": {func(t *testing.T, _ string, p worktree.Plan) {
			write(t, filepath.Join(p.Path, "sub", "x.o"), "")
			if err := os.MkdirAll(filepath.Join(p.Path, "build", "deep"), 0o700); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(p.Path, "build", "deep", "out"), "")
			write(t, filepath.Join(p.Path, ".gitignore-local"), "")
			Git(t, p.Path, "config", "core.excludesFile", filepath.Join(p.Path, ".gitignore-local"))
			write(t, filepath.Join(p.Path, ".gitignore-local"), "build/\n*.o\n.gitignore-local\n")
		}, true, "removed with its ignored files: .gitignore-local, build, sub; branch cuejack/abc deleted", false},
		// Unmerged commits on the context branch are not at risk: the
		// worktree goes, the branch stays.
		"unmerged on the branch": {func(t *testing.T, _ string, p worktree.Plan) {
			for range 3 {
				commit(t, p.Path)
			}
		}, true, "removed; branch cuejack/abc kept: 3 commits not in main", true},
		"merged, not pushed": {func(t *testing.T, repo string, p worktree.Plan) {
			commit(t, p.Path)
			Git(t, repo, "merge", "-q", "--ff-only", "cuejack/abc")
		}, true, "removed; branch cuejack/abc deleted", false},
		// The worker rebased onto a moved base, then the base
		// merged it. The pre-rebase commits are in no branch and no longer
		// keep the worktree.
		"rebased, then merged": {func(t *testing.T, repo string, p worktree.Plan) {
			commit(t, p.Path)
			commit(t, p.Path)
			Git(t, repo, "commit", "-q", "--allow-empty", "-m", "moved on")
			Git(t, p.Path, "rebase", "-q", "main")
			Git(t, repo, "merge", "-q", "--ff-only", "cuejack/abc")
		}, true, "removed; branch cuejack/abc deleted", false},
		// A commit made on a detached HEAD that no branch holds is at risk.
		"detached commit": {func(t *testing.T, _ string, p worktree.Plan) {
			Git(t, p.Path, "checkout", "-q", "--detach")
			commit(t, p.Path)
		}, false, "kept: 1 commit on no branch and not in the base", true},
		// The executor dropped its own commit: nothing keeps it.
		"reset": {func(t *testing.T, _ string, p worktree.Plan) {
			commit(t, p.Path)
			Git(t, p.Path, "reset", "-q", "--hard", "HEAD~")
		}, true, "removed; branch cuejack/abc deleted", false},
		// The context branch is checked out in another worktree after the
		// executor left it.
		"checked out elsewhere": {func(t *testing.T, repo string, p worktree.Plan) {
			Git(t, p.Path, "checkout", "-q", "--detach")
			Git(t, repo, "worktree", "add", "-q", filepath.Join(t.TempDir(), "other"), "cuejack/abc")
		}, true, "removed; branch cuejack/abc kept: checked out in another worktree", true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			repo := Repo(t)
			p := plan(t, repo)
			ensure(t, &p)
			c.work(t, repo, p)
			// The preview says what Clean then does, and changes nothing.
			preview, err := worktree.Preview(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			want := c.detail
			if c.removed {
				want = strings.Replace(strings.Replace(want, "removed", "would be removed if git allows it", 1),
					"cuejack/abc deleted", "cuejack/abc would be deleted", 1)
			}
			if preview.Removed != c.removed || preview.Detail != want || preview.AtRisk() == c.removed {
				t.Fatalf("preview = %+v, want %q", preview, want)
			}
			if _, err := os.Stat(p.Path); err != nil {
				t.Fatalf("the preview removed the worktree: %v", err)
			}
			if Git(t, repo, "branch", "--list", "cuejack/abc") == "" {
				t.Fatal("the preview deleted the branch")
			}
			out, err := worktree.Clean(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			if out.Removed != c.removed || out.Detail != c.detail {
				t.Fatalf("outcome = %+v, want %q", out, c.detail)
			}
			_, statErr := os.Stat(p.Path)
			if gone := errors.Is(statErr, os.ErrNotExist); gone != c.removed {
				t.Fatalf("directory gone = %v, want %v", gone, c.removed)
			}
			if kept := Git(t, repo, "branch", "--list", "cuejack/abc") != ""; kept != c.branch {
				t.Fatalf("branch kept = %v, want %v", kept, c.branch)
			}
			if Git(t, repo, "branch", "--list", "main") == "" {
				t.Fatal("the base branch was deleted")
			}
		})
	}
	// Already gone is removed, not an error; the registration is left alone.
	repo := Repo(t)
	p := plan(t, repo)
	ensure(t, &p)
	if err := os.RemoveAll(p.Path); err != nil {
		t.Fatal(err)
	}
	if out, err := worktree.Clean(ctx, p); err != nil || !out.Removed || !strings.Contains(out.Detail, "registration and branch are kept") {
		t.Fatalf("missing directory = %+v %v", out, err)
	}
	// Without a recorded identity nothing is removed.
	q := plan(t, repo)
	q.Branch = "cuejack/unrecorded"
	if _, _, err := worktree.Ensure(ctx, q); err != nil {
		t.Fatal(err)
	}
	if out, _ := worktree.Preview(ctx, q); out.Removed {
		t.Fatal("the preview would remove a worktree without a recorded identity")
	}
	if out, _ := worktree.Clean(ctx, q); out.Removed {
		t.Fatal("removed a worktree without a recorded identity")
	}
	// A repository that disappeared cannot be checked: the directory is kept,
	// as a final outcome rather than a retried error.
	r := plan(t, repo)
	r.Branch = "cuejack/gone"
	ensure(t, &r)
	if err := os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	if out, err := worktree.Preview(ctx, r); err != nil || out.Removed || out.AtRisk() || !strings.Contains(out.Detail, "kept") {
		t.Fatalf("preview, repository gone = %+v %v", out, err)
	}
	if out, err := worktree.Clean(ctx, r); err != nil || out.Removed || !strings.Contains(out.Detail, "kept") {
		t.Fatalf("repository gone = %+v %v", out, err)
	}
	if _, err := os.Stat(r.Path); err != nil {
		t.Fatal("the directory was removed")
	}
}

// A locked worktree is kept by Clean and by the owner's Remove, and the
// preview says so before either runs.
func TestCancelPreviewLocked(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	p := plan(t, repo)
	ensure(t, &p)
	Git(t, repo, "worktree", "lock", p.Path)
	const want = "kept: the worktree is locked (git worktree lock); left untouched"
	for name, run := range map[string]func(context.Context, worktree.Plan) (worktree.Outcome, error){
		"preview": worktree.Preview, "clean": worktree.Clean, "remove": worktree.Remove,
	} {
		if out, err := run(ctx, p); err != nil || out.Removed || out.AtRisk() || out.Detail != want {
			t.Fatalf("%s = %+v %v", name, out, err)
		}
	}
	if _, err := os.Stat(p.Path); err != nil {
		t.Fatalf("the locked worktree was removed: %v", err)
	}
}

// A reviewer's context starts from a worker's branch, which is later rebased
// and deleted: the reviewer's branch, with no commits of its own, is at its
// base commit and is deleted. A branch that moves between the check and the
// delete, or whose supporting base ref moves back, is kept. A
// symbolic ref under the context's name is never followed: the branch it
// names stays.
func TestCleanBranch(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	Git(t, repo, "branch", "worker")
	Git(t, repo, "commit", "-q", "--allow-empty", "-m", "worker's work")
	Git(t, repo, "branch", "-f", "worker")
	Git(t, repo, "reset", "-q", "--hard", "HEAD~")
	b, err := worktree.Resolve(ctx, repo, "worker")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "wt")
	p := worktree.Plan{Root: root, Mark: "ws_fixture", Repo: b.Repo, Path: filepath.Join(root, "ctx_r"), Branch: "cuejack/rev", BaseRef: b.Ref, Commit: b.Commit}
	ensure(t, &p)
	Git(t, repo, "branch", "-D", "worker")
	// Its base ref is gone: the recorded base commit alone proves nothing, so
	// the branch waits for a later look.
	if out, _ := worktree.Clean(ctx, p); !out.Removed || out.Detail != "removed; branch cuejack/rev kept: no branch proves the merge now: worker is absent" {
		t.Fatalf("reviewer branch = %+v", out)
	}
	if Git(t, repo, "branch", "--list", "cuejack/rev") == "" {
		t.Fatal("a branch whose base ref is gone was deleted")
	}

	q := plan(t, repo)
	ensure(t, &q)
	restore := worktree.SetBeforeDelete(func() {
		Git(t, repo, "branch", "-f", "cuejack/abc", Git(t, repo, "commit-tree", "-p", q.Commit, "-m", "late", q.Commit+"^{tree}"))
	})
	defer restore()
	if out, _ := worktree.Clean(ctx, q); !out.Removed || out.Detail != "removed; branch cuejack/abc kept: it or the base changed during cleanup" {
		t.Fatalf("moved branch = %+v", out)
	}
	if Git(t, repo, "branch", "--list", "cuejack/abc") == "" {
		t.Fatal("a branch that moved was deleted")
	}

	// The base merged the work, then moved back after the check: deleting
	// the branch would leave the work on no branch.
	m := plan(t, repo)
	m.Branch = "cuejack/merged"
	ensure(t, &m)
	Git(t, m.Path, "commit", "-q", "--allow-empty", "-m", "unique work")
	work := Git(t, m.Path, "rev-parse", "HEAD")
	Git(t, repo, "merge", "-q", "--ff-only", m.Branch)
	worktree.SetBeforeDelete(func() { Git(t, repo, "reset", "-q", "--hard", m.Commit) })
	if out, _ := worktree.Clean(ctx, m); out.Detail != "removed; branch cuejack/merged kept: it or the base changed during cleanup" {
		t.Fatalf("base moved back = %+v", out)
	}
	if Git(t, repo, "branch", "--contains", work) == "" {
		t.Fatal("the work is on no branch")
	}
	worktree.SetBeforeDelete(func() {})

	// The context's name is a symbolic ref to main.
	sym := plan(t, repo)
	sym.Branch = "cuejack/sym"
	ensure(t, &sym)
	Git(t, sym.Path, "checkout", "-q", "--detach")
	Git(t, repo, "branch", "-D", sym.Branch)
	Git(t, repo, "symbolic-ref", "refs/heads/"+sym.Branch, "refs/heads/main")
	if out, _ := worktree.Clean(ctx, sym); out.Detail != "removed; branch cuejack/sym kept: it is a symbolic ref" {
		t.Fatalf("symbolic ref = %+v", out)
	}
	if Git(t, repo, "branch", "--list", "main") == "" {
		t.Fatal("main was deleted through a symbolic ref")
	}
	Git(t, repo, "symbolic-ref", "--delete", "refs/heads/"+sym.Branch)

	// It becomes one after the check: the transaction does not follow it, so
	// main stays.
	late := plan(t, repo)
	late.Branch = "cuejack/late"
	ensure(t, &late)
	Git(t, late.Path, "checkout", "-q", "--detach")
	worktree.SetBeforeDelete(func() {
		Git(t, repo, "update-ref", "-d", "refs/heads/"+late.Branch)
		Git(t, repo, "symbolic-ref", "refs/heads/"+late.Branch, "refs/heads/main")
	})
	out, _ := worktree.Clean(ctx, late)
	if Git(t, repo, "rev-parse", "--verify", "refs/heads/main") != late.Commit {
		t.Fatalf("main was deleted through a symbolic ref: %+v", out)
	}
}

// A worktree of a repository is created only after another workspace's cleanup
// there removed its worktree and deleted its branch: git fails an add beside a
// removal that deletes the empty <common>/worktrees, and a delete beside an
// add's checkout that holds packed-refs.lock. The cleanup stops between its
// removal and its delete; an add in the same repository waits there, an add in
// another repository does not, and a waiting add ends with its context.
func TestWorktreeChangesOfOneRepositoryWait(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	old := plan(t, repo)
	ensure(t, &old)
	next := plan(t, repo)
	next.Branch = "cuejack/next"
	elsewhere := plan(t, Repo(t))

	waits := make(chan struct{}, 4)
	defer worktree.SetLockWait(func() { waits <- struct{}{} })()
	ensured := make(chan error, 1)
	defer worktree.SetBeforeDelete(func() {
		if _, _, err := worktree.Ensure(ctx, elsewhere); err != nil || len(waits) != 0 {
			t.Errorf("another repository's add = %v, %d waits", err, len(waits))
		}
		// An add whose context ends while it waits returns.
		stopped, cancel := context.WithCancel(ctx)
		gaveUp := make(chan error, 1)
		go func() { _, _, err := worktree.Ensure(stopped, next); gaveUp <- err }()
		select {
		case <-waits:
			cancel()
			if err := <-gaveUp; !errors.Is(err, context.Canceled) {
				t.Errorf("an add whose context ended while it waited = %v", err)
			}
		case err := <-gaveUp:
			cancel()
			t.Errorf("an add ran inside the cleanup: %v", err)
		}
		go func() { _, _, err := worktree.Ensure(ctx, next); ensured <- err }()
		select {
		case <-waits:
		case err := <-ensured:
			t.Errorf("a worktree was added between a cleanup's removal and its branch delete: %v", err)
			ensured <- err
		}
	})()
	if out, err := worktree.Clean(ctx, old); err != nil || out.Detail != "removed; branch cuejack/abc deleted" {
		t.Fatalf("cleanup = %+v %v", out, err)
	}
	if err := <-ensured; err != nil {
		t.Fatalf("the waiting add = %v", err)
	}
	if Git(t, next.Path, "symbolic-ref", "HEAD") != "refs/heads/cuejack/next" {
		t.Fatal("the waiting add did not create its worktree")
	}
}

// The lock is the repository's, as git names its common directory: a main
// checkout made with --separate-git-dir (its .git file leads to a directory
// with no commondir file) and a linked checkout of it take the same lock. An
// add from the linked checkout waits for a cleanup from the main one.
func TestWorktreeLockIsTheRepositorys(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	main := filepath.Join(dir, "main")
	Git(t, dir, "init", "-q", "-b", "main", "--separate-git-dir", filepath.Join(dir, "store.git"), main)
	write(t, filepath.Join(main, "README"), "fixture\n")
	Git(t, main, "add", ".")
	Git(t, main, "commit", "-q", "-m", "init")
	linked := filepath.Join(dir, "linked")
	Git(t, main, "worktree", "add", "-q", "-b", "linked", linked)

	old := plan(t, main)
	ensure(t, &old)
	next := plan(t, linked)
	next.Branch = "cuejack/next"

	waits := make(chan struct{}, 1)
	defer worktree.SetLockWait(func() { waits <- struct{}{} })()
	ensured := make(chan error, 1)
	defer worktree.SetBeforeDelete(func() {
		go func() { _, _, err := worktree.Ensure(ctx, next); ensured <- err }()
		select {
		case <-waits:
		case err := <-ensured:
			t.Errorf("an add from the linked checkout ran inside the main checkout's cleanup: %v", err)
			ensured <- err
		}
	})()
	if out, err := worktree.Clean(ctx, old); err != nil || out.Detail != "removed; branch cuejack/abc deleted" {
		t.Fatalf("cleanup = %+v %v", out, err)
	}
	if err := <-ensured; err != nil {
		t.Fatalf("the waiting add = %v", err)
	}
}

// A git command under the lock ends with its process group: a post-checkout
// hook that holds git's output open does not keep an add whose context ended,
// nor the lock, past that end. The hook says it started and then blocks; the
// add's context ends; the add returns, and another add in the repository gets
// the lock.
func TestWorktreeLockEndsWithTheHook(t *testing.T) {
	repo := Repo(t)
	dir := t.TempDir()
	started, hold := filepath.Join(dir, "started"), filepath.Join(dir, "hold")
	for _, f := range []string{started, hold} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	write(t, hook, "#!/bin/sh\necho up > "+started+"\nread x < "+hold+"\n")
	if err := os.Chmod(hook, 0o700); err != nil {
		t.Fatal(err)
	}
	// Whatever happens, the hook is released when the test ends.
	defer func() {
		if f, err := os.OpenFile(hold, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			f.WriteString("x\n")
			f.Close()
		}
	}()

	first := plan(t, repo)
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { _, _, err := worktree.Ensure(ctx, first); ended <- err }()
	b, err := os.ReadFile(started) // blocks until the hook runs
	if err != nil || string(b) != "up\n" {
		t.Fatalf("hook start = %q %v", b, err)
	}
	cancel()
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("the add whose context ended succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the add did not end with its context: the hook holds git's output")
	}

	next := plan(t, repo)
	next.Branch = "cuejack/next"
	os.Remove(hook)
	done, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if _, _, err := worktree.Ensure(done, next); err != nil {
		t.Fatalf("the next add = %v: the lock was not released", err)
	}
}

// Work starts from a feature branch and lands on the repository's default
// base: the branch is deleted, and the detail names the ref that contains it.
// Merged nowhere, it is kept and both refs are named; without a default base
// nothing changes. A default base that moves back after the check makes the
// transaction refuse, and a commit or the base ref itself as the default base
// works too.
func TestCleanDefaultBase(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	Git(t, repo, "branch", "feature")
	b, err := worktree.Resolve(ctx, repo, "feature")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	// work makes a workspace on feature with one commit of its own.
	work := func(def string) (worktree.Plan, string) {
		n++
		root := filepath.Join(t.TempDir(), "wt")
		p := worktree.Plan{Root: root, Mark: "ws_fixture", Repo: b.Repo, Path: filepath.Join(root, "ctx"), Branch: "cuejack/w" + strings.Repeat("x", n),
			BaseRef: b.Ref, Commit: b.Commit, DefaultBase: def}
		ensure(t, &p)
		Git(t, p.Path, "commit", "-q", "--allow-empty", "-m", p.Branch) // a distinct commit each
		return p, Git(t, p.Path, "rev-parse", "HEAD")
	}
	check := func(name string, p worktree.Plan, preview, clean string, deleted bool) {
		t.Helper()
		if out, err := worktree.Preview(ctx, p); err != nil || !out.Removed || out.Detail != "would be removed if git allows it; branch "+p.Branch+" "+preview ||
			(out.BranchKept != "") != strings.HasPrefix(preview, "kept") || (out.BranchKept != "" && out.BranchKept != preview) {
			t.Fatalf("%s: preview = %+v, %v", name, out, err)
		}
		if out, err := worktree.Clean(ctx, p); err != nil || !out.Removed || out.Detail != "removed; branch "+p.Branch+" "+clean {
			t.Fatalf("%s: clean = %+v, %v", name, out, err)
		}
		if gone := Git(t, repo, "branch", "--list", p.Branch) == ""; gone != deleted {
			t.Fatalf("%s: branch deleted = %v", name, gone)
		}
	}

	p, tip := work("origin/dev")
	Git(t, repo, "update-ref", "refs/remotes/origin/dev", tip) // landed on dev, never fetched
	check("merged into the default base", p, "would be deleted: merged into origin/dev", "deleted: merged into origin/dev", true)

	p, _ = work("origin/dev")
	check("merged nowhere", p, "kept: 1 commit not in feature or origin/dev", "kept: 1 commit not in feature or origin/dev", false)

	p, tip = work("")
	Git(t, repo, "update-ref", "refs/remotes/origin/dev", tip)
	check("no default base", p, "kept: 1 commit not in feature", "kept: 1 commit not in feature", false)

	p, tip = work("origin/dev")
	before := Git(t, repo, "rev-parse", "refs/remotes/origin/dev")
	Git(t, repo, "update-ref", "refs/remotes/origin/dev", tip)
	restore := worktree.SetBeforeDelete(func() { Git(t, repo, "update-ref", "refs/remotes/origin/dev", before) })
	check("the default base moved back", p, "would be deleted: merged into origin/dev", "kept: it or the base changed during cleanup", false)
	restore()
	if Git(t, repo, "branch", "--contains", tip) == "" {
		t.Fatal("the work is on no branch")
	}

	p, tip = work("")
	p.DefaultBase = tip
	check("a commit", p, "kept: 1 commit not in feature", "kept: 1 commit not in feature", false) // no bare commit

	p, _ = work("feature")
	check("the base itself", p, "kept: 1 commit not in feature", "kept: 1 commit not in feature", false)

	p, tip = work("HEAD~0")
	Git(t, repo, "checkout", "-q", "--detach", tip)
	check("an expression that can move", p, "kept: 1 commit not in feature", "kept: 1 commit not in feature", false)
	Git(t, repo, "checkout", "-q", "main")

	// The branch is no proof of its own merge, also through a
	// symbolic alias: Preview and Clean agree that it is kept.
	p, _ = work("")
	p.DefaultBase = p.Branch
	check("the branch itself", p, "kept: 1 commit not in feature", "kept: 1 commit not in feature", false)
	p, _ = work("self-alias")
	Git(t, repo, "symbolic-ref", "refs/heads/self-alias", "refs/heads/"+p.Branch)
	check("a symbolic alias of the branch", p, "kept: 1 commit not in feature", "kept: 1 commit not in feature", false)
	Git(t, repo, "symbolic-ref", "--delete", "refs/heads/self-alias")

	// Without a default base a remote-tracking base keeps its full name.
	Git(t, repo, "update-ref", "refs/remotes/origin/feature", "feature")
	rb, err := worktree.Resolve(ctx, repo, "origin/feature")
	if err != nil {
		t.Fatal(err)
	}
	p, _ = work("")
	p.BaseRef, p.Commit = rb.Ref, rb.Commit
	check("a remote base", p, "kept: 1 commit not in refs/remotes/origin/feature", "kept: 1 commit not in refs/remotes/origin/feature", false)

	p, _ = work("no-such-ref")
	check("a name that names nothing", p, "kept: 1 commit not in feature", "kept: 1 commit not in feature", false)
}

// The default branch is origin/HEAD's, on the side that has the other's
// commits; without origin/HEAD, the checkout's branch.
func TestDefaultBranch(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	is := func(want string) {
		t.Helper()
		if got := worktree.DefaultBranch(ctx, repo); got != want {
			t.Fatalf("default branch = %q, want %q", got, want)
		}
	}
	Git(t, repo, "switch", "-q", "-c", "work")
	is("work")
	base := Git(t, repo, "rev-parse", "main")
	ahead := Git(t, repo, "commit-tree", "-m", "ahead", "-p", "main", "main^{tree}")
	Git(t, repo, "update-ref", "refs/remotes/origin/main", ahead)
	Git(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	is("origin/main")
	Git(t, repo, "update-ref", "refs/heads/main", ahead)
	Git(t, repo, "update-ref", "refs/remotes/origin/main", base)
	is("main")
	Git(t, repo, "branch", "-q", "-D", "main")
	is("origin/main")
	if got := worktree.DefaultBranch(ctx, t.TempDir()); got != "" {
		t.Fatalf("outside git = %q", got)
	}
}

// A repository's main checkout, a subdirectory, a linked worktree and a
// Cuejack context worktree share one repository key, the git common dir;
// another repository and a directory outside git (by its realpath, also
// through a symbolic link) each have their own.
func TestRepositoryKey(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	key := worktree.Repository(ctx, repo)
	if key != realpath(filepath.Join(repo, ".git")) {
		t.Fatalf("key = %q", key)
	}
	linked := filepath.Join(t.TempDir(), "linked")
	Git(t, repo, "worktree", "add", "-q", "-b", "side", linked)
	p := plan(t, repo)
	ensure(t, &p)
	for _, dir := range []string{filepath.Join(repo, "sub"), linked, p.Path, filepath.Join(p.Path, "sub")} {
		if got := worktree.Repository(ctx, dir); got != key {
			t.Fatalf("%s: key %q, want %q", dir, got, key)
		}
	}
	if other := worktree.Repository(ctx, Repo(t)); other == key {
		t.Fatal("another repository shares the key")
	}
	plain := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(plain, link); err != nil {
		t.Fatal(err)
	}
	if got := worktree.Repository(ctx, link); got != realpath(plain) || got != worktree.Repository(ctx, plain) {
		t.Fatalf("outside git: %q, want %q", got, realpath(plain))
	}
}

// A directory's branch and commit are read now: a main checkout, a second
// worktree that git made, a detached HEAD, and a directory outside git.
func TestDirectoryHead(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	head := Git(t, repo, "rev-parse", "HEAD")
	linked := filepath.Join(t.TempDir(), "linked")
	Git(t, repo, "worktree", "add", "-q", "-b", "acme/fix/x", linked)
	if b, c, err := worktree.DirectoryHead(ctx, filepath.Join(repo, "sub")); err != nil || b != "main" || c != head {
		t.Fatal(b, c, err)
	}
	write(t, filepath.Join(linked, "new"), "y\n")
	Git(t, linked, "add", "new")
	Git(t, linked, "commit", "-q", "-m", "on the branch")
	moved := Git(t, linked, "rev-parse", "HEAD")
	if b, c, err := worktree.DirectoryHead(ctx, linked); err != nil || b != "acme/fix/x" || c != moved {
		t.Fatal(b, c, err)
	}
	Git(t, linked, "checkout", "-q", "--detach")
	if b, c, err := worktree.DirectoryHead(ctx, linked); err != nil || b != "" || c != moved {
		t.Fatal(b, c, err)
	}
	if _, _, err := worktree.DirectoryHead(ctx, t.TempDir()); !errors.Is(err, worktree.ErrNotRepo) {
		t.Fatalf("outside git: %v", err)
	}
}

// IsCommit and InHistory answer yes or no only from git's own answer: a sha
// the repository lacks, a tree or an annotated tag object (which git peels to
// its commit) is no commit; an ancestor is in the history and a sibling is
// not; outside git, or for a commit git lacks, the answer is unknown.
func TestIsCommitAndInHistory(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	base := Git(t, repo, "rev-parse", "HEAD")
	Git(t, repo, "commit", "-q", "--allow-empty", "-m", "next")
	tip := Git(t, repo, "rev-parse", "HEAD")
	Git(t, repo, "checkout", "-q", "-b", "side", base)
	Git(t, repo, "commit", "-q", "--allow-empty", "-m", "side")
	side := Git(t, repo, "rev-parse", "HEAD")
	Git(t, repo, "tag", "-a", "release", "-m", "tag", tip)
	tag := Git(t, repo, "rev-parse", "refs/tags/release")
	const fake = "0123456789abcdef0123456789abcdef01234567"
	for _, c := range []struct {
		sha  string
		want bool
	}{{tip, true}, {side, true}, {fake, false}, {Git(t, repo, "rev-parse", "HEAD^{tree}"), false}, {tag, false}} {
		if ok, err := worktree.IsCommit(ctx, filepath.Join(repo, "sub"), c.sha); ok != c.want || err != nil {
			t.Fatalf("IsCommit(%s) = %v %v", c.sha, ok, err)
		}
	}
	for _, c := range []struct {
		commit string
		want   bool
	}{{base, true}, {tip, true}, {side, false}} {
		if ok, err := worktree.InHistory(ctx, repo, c.commit, tip); ok != c.want || err != nil {
			t.Fatalf("InHistory(%s) = %v %v", c.commit, ok, err)
		}
	}
	if _, err := worktree.InHistory(ctx, repo, fake, tip); err == nil {
		t.Fatal("a commit git lacks is unknown")
	}
	if _, err := worktree.IsCommit(ctx, t.TempDir(), tip); err == nil {
		t.Fatal("outside git is unknown")
	}
}

// fakeGit puts a git on PATH that runs the real one, except for a call
// whose arguments contain match: that one fails with stderr and exit, or
// sleeps when exit is "sleep".
func fakeGit(t *testing.T, match, stderr, exit string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	fail := "echo '" + stderr + "' >&2; exit " + exit
	if exit == "sleep" {
		fail = "exec sleep 30"
	}
	script := "#!/bin/sh\ncase \"$*\" in *'" + match + "'*) " + fail + ";; esac\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Only git's own answers make a directory not a repository or a HEAD detached;
// a deleted directory, a failed first command, a failed symbolic-ref and a
// timeout are errors: unknown, never a head.
func TestDirectoryHeadFailuresAreUnknown(t *testing.T) {
	ctx := context.Background()
	unknown := func(t *testing.T, name string, err error) {
		t.Helper()
		if err == nil || errors.Is(err, worktree.ErrNotRepo) {
			t.Fatalf("%s: %v, want an unknown error", name, err)
		}
	}
	repo := Repo(t)
	gone := filepath.Join(t.TempDir(), "gone")
	Git(t, repo, "worktree", "add", "-q", "-b", "gone", gone)
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	_, _, err := worktree.DirectoryHead(ctx, gone)
	unknown(t, "deleted directory", err)

	t.Run("included config named like the answer", func(t *testing.T) {
		broken := includeBroken(t)
		_, _, err := worktree.DirectoryHead(ctx, broken)
		unknown(t, "included config", err)
		if _, err := worktree.Resolve(ctx, broken, ""); !errors.Is(err, worktree.ErrCheck) || errors.Is(err, worktree.ErrNotRepo) {
			t.Fatalf("Resolve: %v", err)
		}
	})
	t.Run("first command", func(t *testing.T) {
		fakeGit(t, "--is-inside-work-tree", "fatal: detected dubious ownership in repository", "128")
		_, _, err := worktree.DirectoryHead(ctx, repo)
		unknown(t, "first command", err)
	})
	t.Run("symbolic-ref", func(t *testing.T) {
		fakeGit(t, "symbolic-ref", "fatal: bad HEAD", "128")
		b, c, err := worktree.DirectoryHead(ctx, repo)
		if c != "" || b != "" {
			t.Fatalf("a head from a failed read: %q %q", b, c)
		}
		unknown(t, "symbolic-ref", err)
	})
	t.Run("timeout", func(t *testing.T) {
		defer worktree.SetHeadTimeout(200 * time.Millisecond)()
		fakeGit(t, "--is-inside-work-tree", "", "sleep")
		start := time.Now()
		_, _, err := worktree.DirectoryHead(ctx, repo)
		unknown(t, "timeout", err)
		if !strings.Contains(err.Error(), "timed out") || time.Since(start) > 10*time.Second {
			t.Fatalf("timeout: %v after %v", err, time.Since(start))
		}
	})
}

// Checkout reads a directory's checkout and branch from files: a main
// checkout, a linked worktree (its .git is a file), a detached HEAD, a
// directory outside git and one that does not exist.
func TestCheckout(t *testing.T) {
	repo := Repo(t)
	if err := os.Mkdir(filepath.Join(repo, "deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	if top, branch, missing := checkout(t, filepath.Join(repo, "deep")); top != repo || branch != "main" || missing {
		t.Fatal(top, branch, missing)
	}
	linked := filepath.Join(t.TempDir(), "linked")
	Git(t, repo, "worktree", "add", "-q", "-b", "side", linked)
	if top, branch, _ := checkout(t, linked); top != linked || branch != "side" {
		t.Fatal(top, branch)
	}
	Git(t, linked, "checkout", "-q", "--detach")
	head := strings.TrimSpace(Git(t, linked, "rev-parse", "HEAD"))
	if _, branch, _ := checkout(t, linked); branch != head[:12] {
		t.Fatal(branch, head)
	}
	plain := t.TempDir()
	if top, branch, missing := checkout(t, plain); top != plain || branch != "" || missing {
		t.Fatal(top, branch, missing)
	}
	gone := filepath.Join(plain, "gone")
	if top, _, missing := checkout(t, gone); top != gone || !missing {
		t.Fatal(top, missing)
	}
}

// Vanished needs positive proof: the directory gone, and the branch absent
// from the readable reference store of the repository that owns it (loose
// or packed). The store is found from the recorded admin directory, so a
// workspace delegated from a linked checkout is judged after that checkout
// is removed. Whenever it cannot tell it is false: a moved repository, a
// reftable store, a repository without a readable .git.
func TestVanished(t *testing.T) {
	repo := Repo(t)
	p := plan(t, repo)
	ensure(t, &p)
	admin := p.Identity.AdminDir
	if worktree.Vanished(repo, admin, p.Path, p.Branch) {
		t.Fatal("a present directory vanished")
	}
	Git(t, repo, "worktree", "remove", p.Path)
	if worktree.Vanished(repo, admin, p.Path, p.Branch) || worktree.Vanished(repo, "", p.Path, p.Branch) {
		t.Fatal("a loose branch was not found")
	}
	Git(t, repo, "pack-refs", "--all")
	if _, err := os.Stat(filepath.Join(repo, ".git", "refs", "heads", "cuejack", "abc")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the branch is not packed", err)
	}
	if worktree.Vanished(repo, admin, p.Path, p.Branch) {
		t.Fatal("a packed branch was not found")
	}
	// Recorded from a linked checkout: its refs are the common dir's.
	linked := filepath.Join(t.TempDir(), "linked")
	Git(t, repo, "worktree", "add", "-q", "-b", "side", linked)
	if worktree.Vanished(linked, "", p.Path, p.Branch) {
		t.Fatal("the branch was not found through a linked worktree")
	}
	Git(t, repo, "branch", "-D", p.Branch)
	if !worktree.Vanished(repo, admin, p.Path, p.Branch) || !worktree.Vanished(linked, "", p.Path, p.Branch) {
		t.Fatal("the directory and the branch are gone")
	}
	// Refs it does not read, or no readable .git: it cannot tell.
	if err := os.Mkdir(filepath.Join(repo, ".git", "reftable"), 0o700); err != nil {
		t.Fatal(err)
	}
	if worktree.Vanished(repo, admin, p.Path, p.Branch) {
		t.Fatal("a reftable repository was judged")
	}
	plain := t.TempDir()
	if worktree.Vanished(plain, "", p.Path, p.Branch) {
		t.Fatal("a directory without .git was judged")
	}
	if worktree.Vanished(filepath.Join(plain, "gone"), "", p.Path, p.Branch) {
		t.Fatal("a repository that is gone was taken as proof")
	}
}

// A repository that moved after the workspace's directory went is not
// proof that the branch is gone: the branch lives on where it moved.
func TestVanishedMovedRepository(t *testing.T) {
	repo := Repo(t)
	p := plan(t, repo)
	ensure(t, &p)
	Git(t, repo, "worktree", "remove", p.Path)
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(repo, moved); err != nil {
		t.Fatal(err)
	}
	Git(t, moved, "rev-parse", "--verify", "refs/heads/"+p.Branch)
	if worktree.Vanished(repo, p.Identity.AdminDir, p.Path, p.Branch) || worktree.Vanished(repo, "", p.Path, p.Branch) {
		t.Fatal("a moved repository was taken as proof that the branch is gone")
	}
}

// Work delegated from a linked checkout: removing that checkout does not
// remove the branch, which the main repository still holds; the admin
// directory finds it there. Deleting the branch then is proof.
func TestVanishedRemovedSourceCheckout(t *testing.T) {
	repo := Repo(t)
	source := filepath.Join(t.TempDir(), "source")
	Git(t, repo, "worktree", "add", "-q", "-b", "source", source)
	p := plan(t, source)
	ensure(t, &p)
	Git(t, repo, "worktree", "remove", "--force", p.Path)
	Git(t, repo, "worktree", "remove", "--force", source)
	Git(t, repo, "rev-parse", "--verify", "refs/heads/"+p.Branch)
	if worktree.Vanished(source, p.Identity.AdminDir, p.Path, p.Branch) || worktree.Vanished(source, "", p.Path, p.Branch) {
		t.Fatal("a removed source checkout was taken as proof that the branch is gone")
	}
	Git(t, repo, "branch", "-D", p.Branch)
	if !worktree.Vanished(source, p.Identity.AdminDir, p.Path, p.Branch) {
		t.Fatal("the branch is gone from the repository that owned it")
	}
}

// The owner's forced removal removes a worktree that Clean keeps and says what
// went with it; its branch is deleted only when the base contains it, so
// commits on the branch stay. It still never removes what is not the recorded
// worktree.
func TestRemoveForcesWhatCleanKeeps(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	p := plan(t, repo)
	ensure(t, &p)
	write(t, filepath.Join(p.Path, "new"), "untracked\n")
	Git(t, p.Path, "commit", "-q", "--allow-empty", "-m", p.Branch) // a distinct commit each
	if out, err := worktree.Clean(ctx, p); err != nil || out.Removed {
		t.Fatalf("clean = %+v %v", out, err)
	}
	out, err := worktree.Remove(ctx, p)
	if err != nil || !out.Removed || out.Detail != "removed by the owner's force, with 1 uncommitted file; branch cuejack/abc kept: 1 commit not in main" {
		t.Fatalf("remove = %+v %v", out, err)
	}
	if _, err := os.Stat(p.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory = %v", err)
	}
	if Git(t, repo, "branch", "--list", "cuejack/abc") == "" {
		t.Fatal("the branch with a commit was deleted")
	}
	q := plan(t, repo)
	q.Branch = "cuejack/unrecorded"
	if _, _, err := worktree.Ensure(ctx, q); err != nil {
		t.Fatal(err)
	}
	if out, _ := worktree.Remove(ctx, q); out.Removed {
		t.Fatal("forced the removal of a worktree without a recorded identity")
	}
	for name, ok := range map[string]bool{"feature/login": true, "cuejack/fix-1": true, "-x": false, "a..b": false, "a b": false, "x.lock": false} {
		if got := worktree.CheckBranch(ctx, repo, name); got != ok {
			t.Errorf("CheckBranch(%q) = %v", name, got)
		}
	}
}

func TestIsMainCheckout(t *testing.T) {
	for _, layout := range []string{"ordinary", "separate-git-dir", "submodule"} {
		t.Run(layout, func(t *testing.T) {
			t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
			t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			var repo string
			switch layout {
			case "ordinary":
				repo = Repo(t)
			case "separate-git-dir":
				root := t.TempDir()
				repo = filepath.Join(root, "checkout")
				Git(t, root, "init", "-q", "-b", "main", "--separate-git-dir="+filepath.Join(root, "metadata"), repo)
				Git(t, repo, "commit", "--allow-empty", "-q", "-m", "fixture")
			case "submodule":
				parent, source := realpath(Repo(t)), realpath(Repo(t))
				repo = filepath.Join(parent, "module")
				Git(t, parent, "-c", "protocol.file.allow=always", "submodule", "add", "-q", source, "module")
			}
			key := worktree.Repository(context.Background(), repo)
			linked := filepath.Join(t.TempDir(), "linked")
			Git(t, repo, "worktree", "add", "-q", "-b", "side", linked)
			subdir := filepath.Join(repo, "directory")
			if err := os.Mkdir(subdir, 0700); err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(t.TempDir(), "alias")
			if err := os.Symlink(repo, alias); err != nil {
				t.Fatal(err)
			}
			for _, dir := range []string{repo, linked, alias} {
				if !worktree.IsGitCheckout(dir) {
					t.Fatalf("current Git checkout was not recognized: %s", dir)
				}
			}
			if worktree.IsGitCheckout(subdir) || worktree.IsGitCheckout(t.TempDir()) {
				t.Fatal("a directory without its own checkout metadata is not a checkout top")
			}
			if !worktree.IsMainCheckout(key, repo) || !worktree.IsMainCheckout(key, alias) {
				metadata, _ := os.ReadFile(filepath.Join(repo, ".git"))
				t.Fatalf("actual main checkout was not recognized: key=%q repo=%q alias=%q gitdir=%q main=%v aliasMain=%v", key, repo, alias, metadata, worktree.IsMainCheckout(key, repo), worktree.IsMainCheckout(key, alias))
			}
			if top, branch, missing := checkout(t, alias); top != alias || branch != "main" || missing {
				t.Fatalf("checkout through alias: %s %s %v", top, branch, missing)
			}
			for _, dir := range []string{linked, subdir, t.TempDir(), filepath.Join(repo, "absent")} {
				if worktree.IsMainCheckout(key, dir) {
					t.Fatalf("not main: %s", dir)
				}
			}
			if worktree.IsMainCheckout(t.TempDir(), repo) || worktree.IsMainCheckout("", repo) {
				t.Fatal("unrelated repository was treated as main")
			}
			// A row's place in the main checkout: the checkout, an alias of
			// it, a directory below it or a symlink into it; a linked worktree
			// and what is below it are not in it.
			subLink := filepath.Join(t.TempDir(), "sub")
			if err := os.Symlink(subdir, subLink); err != nil {
				t.Fatal(err)
			}
			linkedSub := filepath.Join(linked, "below")
			if err := os.Mkdir(linkedSub, 0700); err != nil {
				t.Fatal(err)
			}
			// Under root git decides (Checkout's own walk never takes a
			// root-owned answer); the places are the same.
			for _, uid := range []int{os.Geteuid(), 0} {
				restore := worktree.SetEUID(uid)
				checkouts := worktree.NewCheckouts(context.Background())
				for dir, want := range map[string]string{repo: ".", alias: ".", subdir: "directory", subLink: "directory",
					linked: "", linkedSub: "", t.TempDir(): "", filepath.Join(repo, "absent"): ""} {
					if got := checkouts.InMain(key, dir); got != want {
						t.Fatalf("euid %d: InMain(%s) = %q, want %q", uid, dir, got, want)
					}
				}
				restore()
			}
			// A case alias on a case-insensitive file system is the checkout.
			upper := filepath.Join(filepath.Dir(repo), strings.ToUpper(filepath.Base(repo)))
			if a, errA := os.Stat(upper); errA == nil {
				if b, errB := os.Stat(repo); errB == nil && os.SameFile(a, b) && worktree.NewCheckouts(context.Background()).InMain(key, upper) != "." {
					t.Fatalf("case alias %s is not the main checkout", upper)
				}
			}
			if worktree.NewCheckouts(context.Background()).InMain(t.TempDir(), repo) != "" {
				t.Fatal("unrelated repository placed the checkout in main")
			}
			// The key of every layout is a Git directory; checkouts and plain
			// directories are not.
			if !worktree.IsGitDir(key) {
				t.Fatalf("the %s key %s is a Git directory", layout, key)
			}
			for _, dir := range []string{repo, linked, subdir, t.TempDir(), filepath.Join(repo, "absent")} {
				if worktree.IsGitDir(dir) {
					t.Fatalf("not a Git directory: %s", dir)
				}
			}
		})
	}
	t.Run("invalid gitdir", func(t *testing.T) {
		dir := t.TempDir()
		meta := t.TempDir()
		for _, contents := range []string{"broken", "gitdir: ", "gitdir: missing"} {
			write(t, filepath.Join(dir, ".git"), contents)
			if worktree.IsMainCheckout(meta, dir) {
				t.Fatalf("invalid metadata accepted: %q", contents)
			}
			if worktree.IsGitCheckout(dir) {
				t.Fatalf("invalid metadata treated as Git evidence: %q", contents)
			}
		}
	})
}

func TestKeptReasonIsTyped(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	p := plan(t, repo)
	ensure(t, &p)
	if out, err := worktree.Preview(ctx, p); err != nil || out.Kept != nil || out.AtRisk() {
		t.Fatalf("clean worktree = %+v %v", out, err)
	}
	for _, f := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(p.Path, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	Git(t, p.Path, "checkout", "-q", "--detach")
	Git(t, p.Path, "commit", "-q", "--allow-empty", "-m", "work")
	out, err := worktree.Preview(ctx, p)
	if err != nil || out.Kept == nil || *out.Kept != (worktree.Kept{Files: 2, StrayCommits: 1}) || !out.AtRisk() {
		t.Fatalf("at risk = %+v %+v %v", out, out.Kept, err)
	}
	Git(t, repo, "worktree", "lock", p.Path)
	if out, err = worktree.Preview(ctx, p); err != nil || out.Kept == nil || *out.Kept != (worktree.Kept{Refusal: worktree.RefusedLocked}) || out.AtRisk() {
		t.Fatalf("locked = %+v %v", out, err)
	}
	q := plan(t, repo)
	q.Branch = "cuejack/unrecorded"
	if _, _, err := worktree.Ensure(ctx, q); err != nil {
		t.Fatal(err)
	}
	if out, err = worktree.Preview(ctx, q); err != nil || out.Kept == nil || out.Kept.Refusal != worktree.RefusedUnrecorded {
		t.Fatalf("unrecorded = %+v %v", out, err)
	}
}

// wrapGit puts a git on PATH that runs body (sh) for a call whose
// arguments contain match, and the real git ($REAL) for every other call.
func wrapGit(t *testing.T, match, body string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nREAL='" + real + "'\ncase \" $* \" in\n*'" + match + "'*) " + body + " ;;\nesac\nexec \"$REAL\" \"$@\"\n"
	write(t, filepath.Join(bin, "git"), script)
	if err := os.Chmod(filepath.Join(bin, "git"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// unchanged fails the test when ref is not at want (or, for "", exists)
// or when the plan's worktree was created.
func unchanged(t *testing.T, p worktree.Plan, ref, want string) {
	t.Helper()
	got, _ := exec.Command("git", "-C", p.Repo, "rev-parse", "--verify", "--quiet", ref).Output()
	if strings.TrimSpace(string(got)) != want {
		t.Fatalf("%s = %q, want %q", ref, got, want)
	}
	if _, err := os.Lstat(p.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the worktree was created: %v", err)
	}
}

// A failed add leaves the branch it created; the same workspace's next Ensure
// adds its worktree on that branch. Before, the next turn failed with "already
// exists and was not created for this workspace".
func TestFailedAddLeavesItsBranchForTheNextTry(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	p := plan(t, repo)
	t.Run("failed add", func(t *testing.T) {
		// As git does when it created the branch and then could not make
		// the worktree.
		wrapGit(t, " worktree add -b ", `"$REAL" -C "$2" branch "$6" "$9" || exit 99; echo 'fatal: injected' >&2; exit 128`)
		if _, _, err := worktree.Ensure(ctx, p); err == nil || err.Error() != "git worktree failed (exit 128)" {
			t.Fatalf("err = %v", err)
		}
		unchanged(t, p, "refs/heads/"+p.Branch, p.Commit)
	})
	ensure(t, &p)
	if head := Git(t, p.Path, "symbolic-ref", "HEAD"); head != "refs/heads/"+p.Branch {
		t.Fatalf("the worktree is on %s", head)
	}
}

// A branch of the workspace's name in any other state than a failed add of its
// own leaves is refused with a typed reason, and nothing is changed: moved,
// checked out elsewhere, a symbolic ref (dangling or not; with a failing hook
// git would create the target and register a checkout), or a state git could
// not read.
func TestEnsureRefusesABranchItDidNotLeave(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	head := Git(t, repo, "rev-parse", "HEAD")
	other := Git(t, repo, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "other")
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	write(t, hook, "#!/bin/sh\nexit 17\n")
	if err := os.Chmod(hook, 0o700); err != nil {
		t.Fatal(err)
	}
	refused := func(t *testing.T, p worktree.Plan, want worktree.BranchRefusal) {
		t.Helper()
		_, _, err := worktree.Ensure(ctx, p)
		e, ok := errors.AsType[*worktree.BranchError](err)
		if !ok || e.Reason != want || !strings.Contains(err.Error(), "nothing was changed") {
			t.Fatalf("err = %v (%#v), want %s", err, e, want)
		}
	}
	for _, c := range []struct {
		name   string
		setup  func(branch string)
		want   worktree.BranchRefusal
		target string // the ref that must stay as it was
		at     string
	}{
		{"moved", func(b string) { Git(t, repo, "branch", b, other) }, worktree.BranchMoved, "", other},
		{"checked out", func(b string) {
			Git(t, repo, "worktree", "add", "-q", "--no-checkout", "-b", b, filepath.Join(t.TempDir(), "w"))
		},
			worktree.BranchCheckedOut, "", head},
		{"dangling symbolic", func(b string) { Git(t, repo, "symbolic-ref", "refs/heads/"+b, "refs/heads/review-target") },
			worktree.BranchSymbolic, "refs/heads/review-target", ""},
		{"symbolic alias", func(b string) { Git(t, repo, "symbolic-ref", "refs/heads/"+b, "refs/heads/main") },
			worktree.BranchSymbolic, "refs/heads/main", head},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := plan(t, repo)
			p.Branch = "cuejack/" + strings.ReplaceAll(c.name, " ", "-")
			c.setup(p.Branch)
			ref := "refs/heads/" + p.Branch
			if c.target != "" {
				ref = c.target
			}
			refused(t, p, c.want)
			unchanged(t, p, ref, c.at)
		})
	}
	t.Run("unreadable", func(t *testing.T) {
		p := plan(t, repo)
		p.Branch = "cuejack/unread"
		Git(t, repo, "branch", p.Branch)
		wrapGit(t, " show-ref --verify ", "echo 'fatal: injected' >&2; exit 128")
		refused(t, p, worktree.BranchUnchecked)
		unchanged(t, p, "refs/heads/"+p.Branch, head)
	})
}

// A caller that ends while the branch is read leaves an existing branch as it
// was and starts no add: a failed probe is unknown, never absent. The wrapped
// probe says it started and blocks; the test cancels on that word.
func TestEnsureCanceledInTheProbeChangesNothing(t *testing.T) {
	repo := Repo(t)
	p := plan(t, repo)
	Git(t, repo, "branch", p.Branch)
	dir := t.TempDir()
	started, added := filepath.Join(dir, "started"), filepath.Join(dir, "added")
	if err := syscall.Mkfifo(started, 0o600); err != nil {
		t.Fatal(err)
	}
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	write(t, filepath.Join(bin, "git"), "#!/bin/sh\ncase \" $* \" in\n*' symbolic-ref -q refs/heads/"+p.Branch+" '*) echo up > "+started+"; exec sleep 600 ;;\n*' worktree add '*) touch "+added+" ;;\nesac\nexec '"+real+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { _, _, err := worktree.Ensure(ctx, p); ended <- err }()
	if b, err := os.ReadFile(started); err != nil || string(b) != "up\n" {
		t.Fatalf("probe start = %q %v", b, err)
	}
	cancel()
	err = <-ended
	e, ok := errors.AsType[*worktree.BranchError](err)
	if !ok || e.Reason != worktree.BranchUnchecked || !strings.Contains(err.Error(), "stopped: its caller ended") {
		t.Fatalf("err = %v", err)
	}
	unchanged(t, p, "refs/heads/"+p.Branch, p.Commit)
	if _, err := os.Stat(added); err == nil {
		t.Fatal("the add started")
	}
}

// A failed add's error holds no stderr anywhere on its chain: a hook's output
// can carry a path or a token.
func TestFailedAddErrorHoldsNoStderr(t *testing.T) {
	const marker = "wfa3-private-marker"
	repo := Repo(t)
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	write(t, hook, "#!/bin/sh\necho "+marker+" \"$PWD\" >&2\nexit 17\n")
	if err := os.Chmod(hook, 0o700); err != nil {
		t.Fatal(err)
	}
	_, _, err := worktree.Ensure(context.Background(), plan(t, repo))
	if err == nil {
		t.Fatal("the add with a failing hook succeeded")
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		if s := fmt.Sprintf("%#v %v", e, e); strings.Contains(s, marker) {
			t.Fatalf("stderr on the error chain: %s", s)
		}
	}
}

// A git command whose caller's context ended says so, not that it timed out;
// its own timeout still says "timed out after".
func TestGitErrorSaysTheCallerEnded(t *testing.T) {
	repo := Repo(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := worktree.DirectoryHead(ctx, repo)
	if err == nil || err.Error() != "git rev-parse stopped: its caller ended" {
		t.Fatalf("canceled: %v", err)
	}
	past, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	if _, _, err := worktree.DirectoryHead(past, repo); err == nil || err.Error() != "git rev-parse stopped: its caller ended" {
		t.Fatalf("caller's deadline: %v", err)
	}
}

// A removal cut at its bound (git worktree remove timed out part way and
// left the tracked files deleted) is kept with the typed reason cut, which
// says the directory may be partly deleted and names the owner's forced
// close; nothing is forced or tried again on its own. The owner's Remove
// then finishes it. A removal git refuses by itself stays a git refusal.
func TestCutRemovalIsKept(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	p := plan(t, repo)
	ensure(t, &p)
	t.Run("refused", func(t *testing.T) {
		wrapGit(t, "worktree remove", "exit 1")
		out, err := worktree.Clean(ctx, p)
		if err != nil || out.Kept == nil || *out.Kept != (worktree.Kept{Refusal: worktree.RefusedGit}) || out.Detail != "kept: git worktree failed (exit 1)" {
			t.Fatalf("refused = %+v %v", out, err)
		}
	})
	t.Run("cut", func(t *testing.T) {
		defer worktree.SetRemoveTimeout(time.Second)()
		// git deletes part of the tree, then is slow: its bound ends it.
		wrapGit(t, "worktree remove", "rm -f '"+filepath.Join(p.Path, "README")+"'; sleep 30")
		out, err := worktree.Clean(ctx, p)
		want := "kept: the removal was cut before it ended (git worktree timed out after 1s); the directory may be partly deleted; " +
			"the owner's forced close (cuejack workspace close --force) finishes it"
		if err != nil || out.Removed || out.Kept == nil || *out.Kept != (worktree.Kept{Refusal: worktree.RefusedCut}) || out.AtRisk() || out.Detail != want {
			t.Fatalf("cut = %+v %v", out, err)
		}
	})
	if st := Git(t, p.Path, "status", "--porcelain"); st != "D README" {
		t.Fatalf("half removed: %q", st)
	}
	// A later Clean finishes nothing: the deletion is work to it.
	if out, err := worktree.Clean(ctx, p); err != nil || out.Removed || !out.AtRisk() {
		t.Fatalf("a later clean = %+v %v", out, err)
	}
	out, err := worktree.Remove(ctx, p)
	if err != nil || !out.Removed || !strings.HasPrefix(out.Detail, "removed by the owner's force, with 1 uncommitted file") {
		t.Fatalf("the owner's force = %+v %v", out, err)
	}
	if _, err := os.Lstat(p.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the directory stays: %v", err)
	}
}

// A git operation in progress keeps the worktree with status clean: its
// autostash and its place in the operation are only in the admin directory.
// The owner's force still removes it.
func TestCleanKeepsAnOperationInProgress(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	Git(t, repo, "commit", "-q", "--allow-empty", "-m", "second")
	p := plan(t, repo)
	ensure(t, &p)
	keeps := func(what string) {
		t.Helper()
		if s := Git(t, p.Path, "status", "--porcelain"); s != "" {
			t.Fatalf("%s: status = %q", what, s)
		}
		at, err := worktree.ReadStanding(ctx, p)
		if err != nil || !at.Clean || at.Operation != what {
			t.Fatalf("%s: standing = %+v %v", what, at, err)
		}
		out, err := worktree.Clean(ctx, p)
		if err != nil || out.Removed || !out.AtRisk() || *out.Kept != (worktree.Kept{Operation: what}) || out.Detail != "kept: "+what+" in progress" {
			t.Fatalf("%s: clean = %+v %+v %v", what, out, out.Kept, err)
		}
	}
	for entry, what := range map[string]string{"rebase-merge": "a rebase", "rebase-apply": "a rebase or am", "MERGE_HEAD": "a merge",
		"MERGE_AUTOSTASH": "a merge", "CHERRY_PICK_HEAD": "a cherry-pick", "REVERT_HEAD": "a revert", "sequencer": "a cherry-pick or revert",
		"BISECT_LOG": "a bisect"} {
		path := filepath.Join(p.Identity.AdminDir, entry)
		write(t, path, Git(t, repo, "rev-parse", "HEAD")+"\n")
		keeps(what)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	file := strings.Split(Git(t, p.Path, "ls-files"), "\n")[0]
	edit := filepath.Join(t.TempDir(), "edit")
	if err := os.WriteFile(edit, []byte("#!/bin/sh\n(echo break; cat \"$1\") > \"$1.tmp\" && mv \"$1.tmp\" \"$1\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(p.Path, file), "edited\n")
	Git(t, p.Path, "-c", "sequence.editor="+edit, "rebase", "--autostash", "-i", "HEAD~1")
	keeps("a rebase")
	Git(t, p.Path, "rebase", "--abort")
	Git(t, p.Path, "checkout", "-q", "--", file)
	Git(t, p.Path, "bisect", "start")
	keeps("a bisect")
	if out, err := worktree.Remove(ctx, p); err != nil || !out.Removed {
		t.Fatalf("force = %+v %v", out, err)
	}
}

// Work that appears while a cleanup waits for the repository's lock keeps the
// worktree: a merge whose autostash leaves the status clean, and a commit on
// no branch.
func TestCleanChecksAfterItsWaitForTheLock(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		work func(p worktree.Plan)
		want worktree.Kept
	}{
		"merge": {func(p worktree.Plan) {
			file := strings.Split(Git(t, p.Path, "ls-files"), "\n")[0]
			write(t, filepath.Join(p.Path, file), "edited\n")
			Git(t, p.Path, "merge", "--no-ff", "--no-commit", "--autostash", "side")
			Git(t, p.Path, "rev-parse", "--verify", "MERGE_AUTOSTASH")
		}, worktree.Kept{Operation: "a merge"}},
		"stray commit": {func(p worktree.Plan) {
			Git(t, p.Path, "checkout", "-q", "--detach")
			Git(t, p.Path, "commit", "-q", "--allow-empty", "-m", "work")
		}, worktree.Kept{StrayCommits: 1}},
	} {
		repo := Repo(t)
		p := plan(t, repo)
		ensure(t, &p)
		Git(t, repo, "update-ref", "refs/heads/side", Git(t, repo, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "side"))
		release, err := worktree.HoldRepo(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		waits := make(chan struct{}, 1)
		restore := worktree.SetLockWait(func() { waits <- struct{}{} })
		done := make(chan worktree.Outcome, 1)
		go func() {
			out, err := worktree.Clean(ctx, p)
			if err != nil {
				t.Error(err)
			}
			done <- out
		}()
		<-waits
		c.work(p)
		release()
		out := <-done
		restore()
		if out.Removed || out.Kept == nil || *out.Kept != c.want {
			t.Fatalf("%s: %+v %+v", name, out, out.Kept)
		}
	}
}
