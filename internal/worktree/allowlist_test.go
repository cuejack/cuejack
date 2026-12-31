package worktree_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/worktree"
)

// The branch delete's allow-list: each test below is one line of it, one
// row per repository state. A row that does not delete must leave every ref
// as it was.

// fixture is a kept branch: its repository, plan and the kept record.
type fixture struct {
	repo string
	p    worktree.Plan
	k    worktree.KeptBranch
}

// row is one repository state: after runs on a branch the cleanup kept for
// one commit not in its base; want is the look's end.
type row struct {
	name   string
	alias  bool   // needs a file system that folds case and normalizes Unicode
	branch string // "" is cuejack/w
	base   string // "" is main
	after  func(t *testing.T, f *fixture)
	want   func(f *fixture) worktree.Look
}

func refsOf(t *testing.T, repo string) string {
	t.Helper()
	return Git(t, repo, "for-each-ref", "--format=%(objectname) %(symref) %(refname)")
}

// newKept makes a branch the cleanup kept for one commit not in its base
// (base "" is main; a base other than main is made first).
func newKept(t *testing.T, base, branch string) *fixture {
	t.Helper()
	ctx := context.Background()
	repo := Repo(t)
	if base == "" {
		base = "main"
	} else if base != "main" {
		Git(t, repo, "branch", base)
	}
	if branch == "" {
		branch = "cuejack/w"
	}
	b, err := worktree.Resolve(ctx, repo, base)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "wt")
	f := &fixture{repo: repo, p: worktree.Plan{Root: root, Mark: "ws_fixture", Repo: b.Repo, Path: filepath.Join(root, "w"), Branch: branch, BaseRef: b.Ref, Commit: b.Commit}}
	ensure(t, &f.p)
	Git(t, f.p.Path, "commit", "-q", "--allow-empty", "-m", "own work")
	out, err := worktree.Clean(ctx, f.p)
	if err != nil || out.Branch.Tip == "" {
		t.Fatalf("clean = %+v, %v; want the branch kept for a later look", out, err)
	}
	f.k = out.Branch
	return f
}

// run builds each row's state with real git and checks its look.
func run(t *testing.T, rows []row) {
	t.Helper()
	fold := caseInsensitive(t, t.TempDir())
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			if r.alias && !fold {
				t.Skip("the file system makes no alias")
			}
			ctx := context.Background()
			f := newKept(t, r.base, r.branch)
			repo := f.repo
			if r.after != nil {
				r.after(t, f)
			}
			before := refsOf(t, repo)
			want := r.want(f)
			if got := worktree.LookAgain(ctx, f.p, f.k); got != want {
				t.Fatalf("look = %+v, want %+v", got, want)
			}
			if !want.Deleted && refsOf(t, repo) != before {
				t.Fatalf("a look that keeps changed the refs:\n%s\nwas:\n%s", refsOf(t, repo), before)
			}
		})
	}
}

func keptLook(f *fixture, again bool, why string) worktree.Look {
	return worktree.Look{Again: again, Detail: "branch " + f.p.Branch + " kept: " + why}
}

func deletedLook(f *fixture, merged string) worktree.Look {
	return worktree.Look{Deleted: true, Detail: "branch " + f.p.Branch + " deleted" + merged}
}

// unmerged is a commit on main's history that the kept tip is not in.
func unmerged(t *testing.T, repo string) string {
	t.Helper()
	return Git(t, repo, "commit-tree", "-m", "other", "-p", "main", "main^{tree}")
}

// A bare commit beside verified refs.
func TestAllowListProofIsAVerifiedRef(t *testing.T) {
	run(t, []row{
		{name: "hex default base", after: func(t *testing.T, f *fixture) { f.p.DefaultBase = f.k.Tip },
			want: func(f *fixture) worktree.Look { return keptLook(f, true, "1 commit not in main") }},
		{name: "recorded base commit alone", base: "feature", after: func(t *testing.T, f *fixture) {
			// The base ref goes; the recorded base commit is the tip's parent.
			Git(t, f.repo, "update-ref", "-d", "refs/heads/feature")
			Git(t, f.repo, "update-ref", "refs/heads/"+f.p.Branch, f.p.Commit, f.k.Tip)
			f.k.Tip = f.p.Commit
		}, want: func(f *fixture) worktree.Look {
			return keptLook(f, true, "no branch proves the merge now: feature is absent")
		}},
		{name: "verified proof ref that aliases the branch", alias: true, branch: "cuejack/class", after: func(t *testing.T, f *fixture) {
			// The branch is packed at the tip; the default base is a loose
			// sharp-s spelling of it at the same tip, which no simple fold
			// matches: git refuses the transaction on the shared lock.
			Git(t, f.repo, "pack-refs", "--all")
			Git(t, f.repo, "update-ref", "refs/heads/cuejack/claß", f.k.Tip)
			f.p.DefaultBase = "cuejack/claß"
		}, want: func(f *fixture) worktree.Look { return keptLook(f, true, "it or the base changed during cleanup") }},
	})
}

// Git itself refuses a transaction that verifies a ref and deletes another
// name of the same loose file, and deleting a loose ref leaves a packed
// entry of another spelling: the allow-list relies on both.
func TestGitKeepsAliasesApartInATransaction(t *testing.T) {
	if !caseInsensitive(t, t.TempDir()) {
		t.Skip("the file system makes no alias")
	}
	repo := Repo(t)
	tip := at(t, repo, "main")
	Git(t, repo, "update-ref", "refs/heads/cuejack/class", tip)
	Git(t, repo, "pack-refs", "--all")
	Git(t, repo, "update-ref", "refs/heads/cuejack/claß", tip)
	before := refsOf(t, repo)
	cmd := exec.Command("git", "-C", repo, "update-ref", "--stdin")
	cmd.Stdin = strings.NewReader("start\nverify refs/heads/cuejack/claß " + tip + "\noption no-deref\ndelete refs/heads/cuejack/class " + tip + "\ncommit\n")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("git committed a transaction over one file under two names: %s", out)
	}
	if refsOf(t, repo) != before {
		t.Fatal("the refused transaction changed the refs")
	}

	// A packed X and a loose x of one name under a fold: deleting x
	// leaves X.
	q := Repo(t)
	other := unmerged(t, q)
	Git(t, q, "update-ref", "refs/heads/cuejack/X", other)
	Git(t, q, "pack-refs", "--all")
	Git(t, q, "update-ref", "refs/heads/cuejack/x", at(t, q, "main"))
	Git(t, q, "update-ref", "-d", "refs/heads/cuejack/x", at(t, q, "main"))
	if got := Git(t, q, "for-each-ref", "--format=%(objectname)", "refs/heads/cuejack/X"); got != other {
		t.Fatalf("deleting the loose x removed packed X: %q", got)
	}
}

func TestAllowListThreeOIDsAgree(t *testing.T) {
	// moveAndAlias packs the branch at another commit and adds a loose alias
	// spelling at the recorded tip: a lookup of the branch's name reads the
	// alias.
	moveAndAlias := func(alias string) func(t *testing.T, f *fixture) {
		return func(t *testing.T, f *fixture) {
			merge(t, f.repo, "refs/heads/main", f.k.Tip)
			Git(t, f.repo, "update-ref", "refs/heads/"+f.p.Branch, unmerged(t, f.repo))
			Git(t, f.repo, "pack-refs", "--all")
			Git(t, f.repo, "update-ref", alias, f.k.Tip)
		}
	}
	run(t, []row{
		// The stored branch moved; a lookup still reads the recorded tip
		// through the alias: moved, for good.
		{name: "packed exact name elsewhere, loose case alias at the tip", alias: true, branch: "cuejack/CaseAlias",
			after: moveAndAlias("refs/heads/cuejack/casealias"),
			want:  func(f *fixture) worktree.Look { return keptLook(f, false, "it moved after the cleanup") }},
		{name: "packed exact name elsewhere, loose sharp-s alias at the tip", alias: true, branch: "cuejack/class",
			after: moveAndAlias("refs/heads/cuejack/cla\u00df"),
			want:  func(f *fixture) worktree.Look { return keptLook(f, false, "it moved after the cleanup") }},
		// The stored branch is at the tip; a loose alias at a merged later
		// commit shadows it: that alias can go, so the look waits.
		{name: "stored at the tip, a loose alias elsewhere shadows it", alias: true, branch: "cuejack/class", after: func(t *testing.T, f *fixture) {
			later := Git(t, f.repo, "commit-tree", "-m", "later", "-p", f.k.Tip, f.k.Tip+"^{tree}")
			merge(t, f.repo, "refs/heads/main", later)
			Git(t, f.repo, "pack-refs", "--all")
			Git(t, f.repo, "update-ref", "refs/heads/cuejack/cla\u00df", later)
		}, want: func(f *fixture) worktree.Look { return keptLook(f, true, "git stores and resolves it differently") }},
		{name: "stored under another spelling", alias: true, branch: "cuejack/Spelled", after: func(t *testing.T, f *fixture) {
			merge(t, f.repo, "refs/heads/main", f.k.Tip)
			f.p.Branch = "cuejack/spelled"
		}, want: func(f *fixture) worktree.Look { return keptLook(f, false, "git lists it under another spelling") }},
		{name: "moved", after: func(t *testing.T, f *fixture) {
			next := Git(t, f.repo, "commit-tree", "-m", "more", "-p", f.k.Tip, f.k.Tip+"^{tree}")
			merge(t, f.repo, "refs/heads/"+f.p.Branch, next)
			merge(t, f.repo, "refs/heads/main", next)
		}, want: func(f *fixture) worktree.Look { return keptLook(f, false, "it moved after the cleanup") }},
	})
}

func TestAllowListProofRefIsAPlainBranch(t *testing.T) {
	run(t, []row{
		{name: "short default resolving to a loose tag alias", alias: true, after: func(t *testing.T, f *fixture) {
			Git(t, f.repo, "update-ref", "refs/heads/base", f.k.Tip)
			Git(t, f.repo, "update-ref", "refs/tags/Base", unmerged(t, f.repo))
			f.p.DefaultBase = "base"
		}, want: func(f *fixture) worktree.Look { return keptLook(f, true, "1 commit not in main") }},
		{name: "root ref above a branch of its name", after: func(t *testing.T, f *fixture) {
			Git(t, f.repo, "update-ref", "refs/heads/ORIG_HEAD", f.k.Tip)
			Git(t, f.repo, "update-ref", "ORIG_HEAD", unmerged(t, f.repo))
			f.p.DefaultBase = "ORIG_HEAD"
		}, want: func(f *fixture) worktree.Look { return keptLook(f, true, "1 commit not in main") }},
		{name: "symbolic base", base: "feature", after: func(t *testing.T, f *fixture) {
			Git(t, f.repo, "update-ref", "refs/heads/target", f.k.Tip)
			Git(t, f.repo, "update-ref", "-d", "refs/heads/feature")
			Git(t, f.repo, "symbolic-ref", "refs/heads/feature", "refs/heads/target")
		}, want: func(f *fixture) worktree.Look {
			return keptLook(f, false, "no branch proves the merge: feature is not a branch")
		}},
		{name: "base symbolic to the branch itself", base: "feature", after: func(t *testing.T, f *fixture) {
			Git(t, f.repo, "update-ref", "-d", "refs/heads/feature")
			Git(t, f.repo, "symbolic-ref", "refs/heads/feature", "refs/heads/"+f.p.Branch)
		}, want: func(f *fixture) worktree.Look {
			return keptLook(f, false, "no branch proves the merge: feature is not a branch")
		}},
		{name: "default is the branch itself", after: func(t *testing.T, f *fixture) { f.p.DefaultBase = f.p.Branch },
			want: func(f *fixture) worktree.Look { return keptLook(f, true, "1 commit not in main") }},
		{name: "default stored and resolved differently", alias: true, after: func(t *testing.T, f *fixture) {
			Git(t, f.repo, "update-ref", "refs/heads/dev", unmerged(t, f.repo))
			Git(t, f.repo, "pack-refs", "--all")
			Git(t, f.repo, "update-ref", "refs/heads/Dev", f.k.Tip) // a lookup of dev reads it
			f.p.DefaultBase = "dev"
		}, want: func(f *fixture) worktree.Look { return keptLook(f, true, "1 commit not in main") }},
		{name: "short default naming a symbolic branch", after: func(t *testing.T, f *fixture) {
			Git(t, f.repo, "update-ref", "refs/heads/target", f.k.Tip)
			Git(t, f.repo, "symbolic-ref", "refs/heads/dev", "refs/heads/target")
			f.p.DefaultBase = "dev"
		}, want: func(f *fixture) worktree.Look { return keptLook(f, true, "1 commit not in main") }},
		{name: "short default resolved through a remote HEAD", after: func(t *testing.T, f *fixture) {
			Git(t, f.repo, "update-ref", "refs/remotes/origin/main", f.k.Tip)
			Git(t, f.repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
			f.p.DefaultBase = "origin"
		}, want: func(f *fixture) worktree.Look { return keptLook(f, true, "1 commit not in main") }},
		// The tag rows and the shadow row have no other candidate (no
		// recorded base, as for a base given as a commit), so each clause's
		// state is the look's end.
		{name: "a tag as the default, short", after: func(t *testing.T, f *fixture) {
			f.p.BaseRef = "" // the only candidate
			Git(t, f.repo, "tag", "v1", f.k.Tip)
			f.p.DefaultBase = "v1"
		}, want: func(f *fixture) worktree.Look {
			return keptLook(f, false, "no branch proves the merge: v1 is not a branch")
		}},
		// The full name passes the short-name clause, so only
		// the namespace clause refuses it.
		{name: "a tag as the default, full", after: func(t *testing.T, f *fixture) {
			f.p.BaseRef = "" // the only candidate
			Git(t, f.repo, "tag", "v1", f.k.Tip)
			f.p.DefaultBase = "refs/tags/v1"
		}, want: func(f *fixture) worktree.Look {
			return keptLook(f, false, "no branch proves the merge: refs/tags/v1 is not a branch")
		}},
		// A same-name tag shadows origin/dev now; it can go,
		// so the look waits (the base itself is gone).
		{name: "short remote default shadowed by a tag", after: func(t *testing.T, f *fixture) {
			f.p.BaseRef = "" // the only candidate
			Git(t, f.repo, "update-ref", "refs/remotes/origin/dev", f.k.Tip)
			Git(t, f.repo, "update-ref", "refs/tags/origin/dev", unmerged(t, f.repo))
			f.p.DefaultBase = "origin/dev"
		}, want: func(f *fixture) worktree.Look {
			return keptLook(f, true, "no branch proves the merge now: origin/dev is shadowed by another ref of that name")
		}},
		{name: "short remote default", after: func(t *testing.T, f *fixture) {
			Git(t, f.repo, "update-ref", "refs/remotes/origin/dev", f.k.Tip)
			f.p.DefaultBase = "origin/dev"
		}, want: func(f *fixture) worktree.Look { return deletedLook(f, ": merged into origin/dev") }},
		{name: "short branch default", after: func(t *testing.T, f *fixture) {
			Git(t, f.repo, "update-ref", "refs/heads/dev", f.k.Tip)
			f.p.DefaultBase = "dev"
		}, want: func(f *fixture) worktree.Look { return deletedLook(f, ": merged into dev") }},
	})
}

func TestAllowListASCIIName(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ branch, detail string }{
		{"cuejack/café", "kept: its name is not plain ASCII, which Cuejack does not judge"},
		{"cuejack/plain", "deleted"},
	} {
		repo := Repo(t)
		p := plan(t, repo)
		p.Branch = c.branch
		ensure(t, &p)
		out, err := worktree.Clean(ctx, p)
		if err != nil || out.Detail != "removed; branch "+c.branch+" "+c.detail || out.Branch != (worktree.KeptBranch{}) {
			t.Fatalf("%s: clean = %+v, %v", c.branch, out, err)
		}
	}
}

func TestAllowListNoCaseCollision(t *testing.T) {
	run(t, []row{
		{name: "another ref in another case", alias: true, branch: "cuejack/CaseAlias", after: func(t *testing.T, f *fixture) {
			merge(t, f.repo, "refs/heads/main", f.k.Tip)
			Git(t, f.repo, "update-ref", "-d", "refs/heads/cuejack/CaseAlias")
			Git(t, f.repo, "update-ref", "refs/heads/cuejack/casealias", unmerged(t, f.repo))
			Git(t, f.repo, "pack-refs", "--all")
			Git(t, f.repo, "update-ref", "refs/heads/cuejack/CaseAlias", f.k.Tip)
		}, want: func(f *fixture) worktree.Look { return keptLook(f, true, "another ref has its name in another case") }},
		{name: "equal tips, the loose alias checked out", alias: true, branch: "cuejack/CaseAlias", after: func(t *testing.T, f *fixture) {
			merge(t, f.repo, "refs/heads/main", f.k.Tip)
			Git(t, f.repo, "pack-refs", "--all")
			Git(t, f.repo, "update-ref", "refs/heads/cuejack/casealias", f.k.Tip)
			headOf(t, f.repo, "refs/heads/cuejack/casealias")
		}, want: func(f *fixture) worktree.Look { return keptLook(f, true, "another ref has its name in another case") }},
		{name: "a worktree names it in another case, then packed", alias: true, branch: "cuejack/CaseAlias", after: func(t *testing.T, f *fixture) {
			merge(t, f.repo, "refs/heads/main", f.k.Tip)
			headOf(t, f.repo, "refs/heads/cuejack/casealias")
			Git(t, f.repo, "pack-refs", "--all")
		}, want: func(f *fixture) worktree.Look { return keptLook(f, true, "another worktree names it in another case") }},
		{name: "a worktree names it with a Kelvin sign", alias: true, branch: "cuejack/kelvin", after: func(t *testing.T, f *fixture) {
			merge(t, f.repo, "refs/heads/main", f.k.Tip)
			headOf(t, f.repo, "refs/heads/cuejack/Kelvin")
		}, want: func(f *fixture) worktree.Look { return keptLook(f, true, "another worktree names it in another case") }},
	})
}

// Also an unborn branch, and an alias that the fold misses.
func TestAllowListWorktreesNameListedBranches(t *testing.T) {
	run(t, []row{
		{name: "unborn branch", after: func(t *testing.T, f *fixture) {
			merge(t, f.repo, "refs/heads/main", f.k.Tip)
			headOf(t, f.repo, "refs/heads/never-made")
		}, want: func(f *fixture) worktree.Look {
			return keptLook(f, true, "another worktree names a branch that git does not list under that name")
		}},
		{name: "sharp-s alias checked out", alias: true, branch: "cuejack/class", after: func(t *testing.T, f *fixture) {
			merge(t, f.repo, "refs/heads/main", f.k.Tip)
			headOf(t, f.repo, "refs/heads/cuejack/claß")
		}, want: func(f *fixture) worktree.Look {
			return keptLook(f, true, "another worktree names a branch that git does not list under that name")
		}},
		{name: "checked out", after: func(t *testing.T, f *fixture) {
			merge(t, f.repo, "refs/heads/main", f.k.Tip)
			headOf(t, f.repo, "refs/heads/"+f.p.Branch)
		}, want: func(f *fixture) worktree.Look { return keptLook(f, true, "checked out in another worktree") }},
		// A detached worktree names no branch.
		{name: "a detached worktree", after: func(t *testing.T, f *fixture) {
			merge(t, f.repo, "refs/heads/main", f.k.Tip)
			Git(t, f.repo, "worktree", "add", "-q", "--detach", filepath.Join(t.TempDir(), "detached"), "main")
		}, want: func(f *fixture) worktree.Look { return deletedLook(f, "") }},
		{name: "another listed branch checked out", after: func(t *testing.T, f *fixture) {
			merge(t, f.repo, "refs/heads/main", f.k.Tip)
			Git(t, f.repo, "branch", "elsewhere")
			headOf(t, f.repo, "refs/heads/elsewhere")
		}, want: func(f *fixture) worktree.Look { return deletedLook(f, "") }},
	})
}

// Its base ref moved away.
func TestCleanKeepsACommitOnlyTheRecordedBaseNames(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	Git(t, repo, "commit", "-q", "--allow-empty", "-m", "base work")
	p := plan(t, repo)
	ensure(t, &p)
	Git(t, p.Path, "switch", "-q", "--detach")
	Git(t, repo, "branch", "-D", p.Branch)
	Git(t, repo, "reset", "-q", "--hard", "HEAD~") // main moves back past the base commit
	out, err := worktree.Clean(ctx, p)
	if err != nil || out.Removed || out.Kept == nil || out.Kept.StrayCommits != 1 {
		t.Fatalf("clean = %+v, %v; want kept for 1 commit only the recorded base names", out, err)
	}
}

// A clean detached worktree at its recorded base commit; the base and the
// workspace's branch are gone, origin/dev still holds that commit.
func TestCleanCountsEverySurvivingBranch(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	Git(t, repo, "branch", "feature")
	b, err := worktree.Resolve(ctx, repo, "feature")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "wt")
	p := worktree.Plan{Root: root, Mark: "ws_fixture", Repo: b.Repo, Path: filepath.Join(root, "detached"), Branch: "cuejack/detached", BaseRef: b.Ref, Commit: b.Commit}
	ensure(t, &p)
	Git(t, p.Path, "switch", "-q", "--detach")
	Git(t, repo, "update-ref", "refs/remotes/origin/dev", b.Commit)
	Git(t, repo, "branch", "-D", "feature", p.Branch)
	Git(t, repo, "update-ref", "refs/heads/main", Git(t, repo, "commit-tree", "-m", "unrelated", Git(t, repo, "rev-parse", "main^{tree}")))
	out, err := worktree.Clean(ctx, p)
	if err != nil || !out.Removed {
		t.Fatalf("clean = %+v, %v; want removed: origin/dev holds its commit", out, err)
	}
}

// A base ref absent now beside a terminal default, restored with the tip
// merged; then a base that is a tag beside a default not fetched yet.
func TestAllowListEveryCandidateMustBeNever(t *testing.T) {
	ctx := context.Background()
	look := func(f *fixture, want worktree.Look) {
		t.Helper()
		before := refsOf(t, f.repo)
		if got := worktree.LookAgain(ctx, f.p, f.k); got != want {
			t.Fatalf("look = %+v, want %+v", got, want)
		}
		if !want.Deleted && refsOf(t, f.repo) != before {
			t.Fatal("a look that keeps changed the refs")
		}
	}

	f := newKept(t, "feature", "")
	Git(t, f.repo, "update-ref", "-d", "refs/heads/feature")
	Git(t, f.repo, "tag", "v1", f.k.Tip)
	f.p.DefaultBase = "refs/tags/v1"
	look(f, keptLook(f, true, "no branch proves the merge now: feature is absent; refs/tags/v1 is not a branch"))
	Git(t, f.repo, "update-ref", "refs/heads/feature", f.k.Tip) // a fetch or a branch brings it back, merged
	look(f, deletedLook(f, ""))

	// The mirror: the recorded base is a tag, the default not fetched yet.
	f = newKept(t, "main", "")
	Git(t, f.repo, "tag", "v2", "main")
	b, err := worktree.Resolve(ctx, f.repo, "v2")
	if err != nil || b.Ref != "refs/tags/v2" {
		t.Fatalf("resolve = %+v, %v", b, err)
	}
	f.p.BaseRef = b.Ref
	f.p.DefaultBase = "origin/dev"
	look(f, keptLook(f, true, "no branch proves the merge now: refs/tags/v2 is not a branch; origin/dev is absent"))
	Git(t, f.repo, "update-ref", "refs/remotes/origin/dev", f.k.Tip)
	look(f, deletedLook(f, ": merged into origin/dev"))

	// No candidate at all: a base given as a commit and no default base;
	// nothing in the repository can come to prove it.
	f = newKept(t, "main", "")
	f.p.BaseRef = ""
	merge(t, f.repo, "refs/heads/main", f.k.Tip)
	look(f, keptLook(f, false, "no base is configured to prove the merge"))
}
