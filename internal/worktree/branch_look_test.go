package worktree_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/worktree"
)

// kept makes a workspace on main with one commit of its own, removes its
// worktree and returns the plan and the tip the cleanup kept for a later
// look.
func kept(t *testing.T, repo, name, def string) (worktree.Plan, worktree.KeptBranch) {
	t.Helper()
	b, err := worktree.Resolve(context.Background(), repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "wt")
	p := worktree.Plan{Root: root, Mark: "ws_fixture", Repo: b.Repo, Path: filepath.Join(root, name), Branch: "cuejack/" + name,
		BaseRef: b.Ref, Commit: b.Commit, DefaultBase: def}
	ensure(t, &p)
	Git(t, p.Path, "commit", "-q", "--allow-empty", "-m", name)
	tip := Git(t, p.Path, "rev-parse", "HEAD")
	out, err := worktree.Clean(context.Background(), p)
	if err != nil || !out.Removed || out.Branch.Tip != tip || out.Branch.Repository == "" || out.Branch.RepositoryInode == 0 {
		t.Fatalf("clean = %+v, %v; want removed with the branch kept at %s", out, err, tip)
	}
	return p, out.Branch
}

// merge puts tip into ref in the main checkout, as a later merge does.
func merge(t *testing.T, repo, ref, tip string) {
	t.Helper()
	Git(t, repo, "update-ref", ref, tip)
}

func at(t *testing.T, repo, branch string) string {
	t.Helper()
	return Git(t, repo, "for-each-ref", "--format=%(objectname)", "refs/heads/"+branch)
}

// A deleted branch, and one in a preview.
func TestCleanRecordsTheKeptBranchTip(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	p, _ := kept(t, repo, "unmerged", "")
	if at(t, repo, p.Branch) == "" {
		t.Fatal("the unmerged branch is gone")
	}
	q := plan(t, repo)
	ensure(t, &q)
	if out, err := worktree.Preview(ctx, q); err != nil || out.Branch != (worktree.KeptBranch{}) {
		t.Fatalf("preview = %+v, %v", out, err)
	}
	if out, err := worktree.Clean(ctx, q); err != nil || out.Branch != (worktree.KeptBranch{}) || !strings.HasSuffix(out.Detail, "deleted") {
		t.Fatalf("clean of a merged branch = %+v, %v", out, err)
	}
}

// Merged into the base or the default base, moved, symbolic, checked out,
// and unreadable.
func TestLookAgainDeletesOnlyAMergedBranch(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	look := func(name string, p worktree.Plan, k worktree.KeptBranch, want worktree.Look) {
		t.Helper()
		if got := worktree.LookAgain(ctx, p, k); got != want {
			t.Fatalf("%s: look = %+v, want %+v", name, got, want)
		}
	}

	p, k := kept(t, repo, "later", "")
	tip := k.Tip
	look("still unmerged", p, k, worktree.Look{Again: true, Detail: "branch cuejack/later kept: 1 commit not in main"})
	if at(t, repo, p.Branch) != tip {
		t.Fatal("an unmerged branch changed")
	}
	merge(t, repo, "refs/heads/main", tip)
	look("merged later into the base", p, k, worktree.Look{Deleted: true, Detail: "branch cuejack/later deleted"})
	if at(t, repo, p.Branch) != "" {
		t.Fatal("the merged branch is still there")
	}
	look("a repeat", p, k, worktree.Look{Detail: "branch cuejack/later already gone"})

	p, k = kept(t, repo, "dev", "origin/dev")
	tip = k.Tip
	merge(t, repo, "refs/remotes/origin/dev", tip)
	look("merged only into the default base", p, k, worktree.Look{Deleted: true, Detail: "branch cuejack/dev deleted: merged into origin/dev"})

	// moved: the branch got a commit after the cleanup, now merged too.
	p, k = kept(t, repo, "moved", "")
	tip = k.Tip
	next := Git(t, repo, "commit-tree", "-m", "moved", "-p", tip, tip+"^{tree}")
	merge(t, repo, "refs/heads/"+p.Branch, next)
	merge(t, repo, "refs/heads/main", next)
	look("moved", p, k, worktree.Look{Detail: "branch cuejack/moved kept: it moved after the cleanup"})
	if at(t, repo, p.Branch) != next {
		t.Fatal("a moved branch was deleted")
	}

	p, k = kept(t, repo, "out", "")
	tip = k.Tip
	merge(t, repo, "refs/heads/main", tip)
	other := filepath.Join(t.TempDir(), "other")
	Git(t, repo, "worktree", "add", "-q", other, p.Branch)
	look("checked out", p, k, worktree.Look{Again: true, Detail: "branch cuejack/out kept: checked out in another worktree"})
	if at(t, repo, p.Branch) != tip {
		t.Fatal("a checked out branch was deleted")
	}

	// symbolic: the name now aliases main, which holds the tip.
	p, k = kept(t, repo, "alias", "")
	tip = k.Tip
	merge(t, repo, "refs/heads/main", tip)
	Git(t, repo, "update-ref", "-d", "refs/heads/"+p.Branch)
	Git(t, repo, "symbolic-ref", "refs/heads/"+p.Branch, "refs/heads/main")
	look("symbolic", p, k, worktree.Look{Detail: "branch cuejack/alias kept: it is a symbolic ref"})
	if Git(t, repo, "symbolic-ref", "refs/heads/"+p.Branch) != "refs/heads/main" || at(t, repo, "main") != tip {
		t.Fatal("the symbolic ref or its target changed")
	}

	// the base ref deleted later, its work merged into it before: the
	// recorded base commit lacks the tip, and nothing else proves it.
	b := Repo(t)
	Git(t, b, "branch", "feature")
	r, err := worktree.Resolve(ctx, b, "feature")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "wt")
	q := worktree.Plan{Root: root, Mark: "ws_fixture", Repo: r.Repo, Path: filepath.Join(root, "gone-base"), Branch: "cuejack/gone-base", BaseRef: r.Ref, Commit: r.Commit}
	ensure(t, &q)
	Git(t, q.Path, "commit", "-q", "--allow-empty", "-m", "w")
	qtip := Git(t, q.Path, "rev-parse", "HEAD")
	out, err := worktree.Clean(ctx, q)
	if err != nil || out.Branch.Tip != qtip {
		t.Fatalf("clean = %+v, %v", out, err)
	}
	merge(t, b, "refs/heads/feature", qtip)
	Git(t, b, "update-ref", "-d", "refs/heads/feature")
	look("base ref deleted later", q, out.Branch, worktree.Look{Again: true, Detail: "branch cuejack/gone-base kept: no branch proves the merge now: feature is absent"})
	if at(t, b, q.Branch) != qtip {
		t.Fatal("a branch whose base is gone was deleted")
	}

	// the repository gone (a disk not mounted): unknown, looked at again.
	p, k = kept(t, repo, "away", "")
	tip = k.Tip
	merge(t, repo, "refs/heads/main", tip)
	away := repo + ".away"
	if err := os.Rename(repo, away); err != nil {
		t.Fatal(err)
	}
	got := worktree.LookAgain(ctx, p, k)
	if err := os.Rename(away, repo); err != nil {
		t.Fatal(err)
	}
	if got.Deleted || !got.Again {
		t.Fatalf("repository gone: look = %+v", got)
	}
	if at(t, repo, p.Branch) != tip {
		t.Fatal("the branch of a repository that was away changed")
	}
}

func TestLookAgainKeepsABranchThatChangesDuringTheDelete(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	p, k := kept(t, repo, "race", "")
	tip := k.Tip
	before := at(t, repo, "main")
	merge(t, repo, "refs/heads/main", tip)
	restore := worktree.SetBeforeDelete(func() { merge(t, repo, "refs/heads/main", before) })
	got := worktree.LookAgain(ctx, p, k)
	restore()
	if got != (worktree.Look{Again: true, Detail: "branch cuejack/race kept: it or the base changed during cleanup"}) {
		t.Fatalf("look = %+v", got)
	}
	if at(t, repo, p.Branch) != tip {
		t.Fatal("the branch was deleted while its base moved back")
	}
}

// Replace refs and grafts make a commit look like an ancestor of a ref that
// does not hold it.
func TestLookAgainIgnoresReplacedHistory(t *testing.T) {
	ctx := context.Background()
	for _, how := range []string{"replace", "graft"} {
		repo := Repo(t)
		p, k := kept(t, repo, how, "")
		Git(t, repo, "commit", "-q", "--allow-empty", "-m", "main moves on")
		main := at(t, repo, "main")
		parent := Git(t, repo, "rev-parse", "main~1")
		if how == "replace" {
			Git(t, repo, "replace", "--graft", main, parent, k.Tip)
		} else {
			write(t, filepath.Join(repo, ".git", "info", "grafts"), main+" "+parent+" "+k.Tip+"\n")
		}
		if n := Git(t, repo, "-c", "advice.graftFileDeprecated=false", "rev-list", "--count", k.Tip, "--not", "main"); n != "0" {
			t.Fatalf("%s: git sees %s commits not in main; the probe needs 0", how, n)
		}
		want := worktree.Look{Again: true, Detail: "branch cuejack/" + how + " kept: 1 commit not in main"}
		if got := worktree.LookAgain(ctx, p, k); got != want {
			t.Fatalf("%s: look = %+v, want %+v", how, got, want)
		}
		if at(t, repo, p.Branch) != k.Tip {
			t.Fatalf("%s: a branch merged only through %s was deleted", how, how)
		}
	}
}

func TestCleanIgnoresReplacedHistoryForStrayCommits(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	p := plan(t, repo)
	ensure(t, &p)
	Git(t, p.Path, "switch", "-q", "--detach")
	Git(t, p.Path, "commit", "-q", "--allow-empty", "-m", "stray")
	stray := Git(t, p.Path, "rev-parse", "HEAD")
	Git(t, repo, "commit", "-q", "--allow-empty", "-m", "main moves on")
	Git(t, repo, "replace", "--graft", at(t, repo, "main"), Git(t, repo, "rev-parse", "main~1"), stray)
	out, err := worktree.Clean(ctx, p)
	if err != nil || out.Removed || out.Kept == nil || out.Kept.StrayCommits != 1 {
		t.Fatalf("clean = %+v, %v; want kept for 1 stray commit", out, err)
	}
}

// caseInsensitive reports whether dir's file system folds case.
func caseInsensitive(t *testing.T, dir string) bool {
	t.Helper()
	write(t, filepath.Join(dir, "Fold"), "x")
	_, err := os.Stat(filepath.Join(dir, "fOLD"))
	return err == nil
}

// headOf points a new linked worktree's HEAD at ref, as git itself would
// write it for a checkout of that spelling.
func headOf(t *testing.T, repo, ref string) {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	Git(t, repo, "worktree", "add", "-q", "--detach", other)
	admin := Git(t, other, "rev-parse", "--path-format=absolute", "--git-dir")
	write(t, filepath.Join(admin, "HEAD"), "ref: "+ref+"\n")
}

// A repository linked or made at its path since, with the same branch
// merged at the same tip.
func TestLookAgainActsOnlyInTheRecordedRepository(t *testing.T) {
	ctx := context.Background()
	for _, how := range []string{"linked", "moved"} {
		parent := t.TempDir()
		repo := filepath.Join(parent, "a")
		if err := os.Rename(Repo(t), repo); err != nil {
			t.Fatal(err)
		}
		p, k := kept(t, repo, how, "")
		other := filepath.Join(parent, "b")
		Git(t, parent, "clone", "-q", repo, other)
		Git(t, other, "branch", p.Branch, k.Tip)
		merge(t, other, "refs/heads/main", k.Tip)
		if err := os.Rename(repo, filepath.Join(parent, "a-aside")); err != nil {
			t.Fatal(err)
		}
		if how == "linked" {
			if err := os.Symlink(other, repo); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Rename(other, repo); err != nil {
			t.Fatal(err)
		}
		want := worktree.Look{Detail: "branch cuejack/" + how + " kept: the repository is no longer the one the cleanup recorded"}
		if got := worktree.LookAgain(ctx, p, k); got != want {
			t.Fatalf("%s: look = %+v, want %+v", how, got, want)
		}
		if at(t, repo, p.Branch) != k.Tip || at(t, filepath.Join(parent, "a-aside"), p.Branch) != k.Tip {
			t.Fatalf("%s: a branch of another repository was deleted", how)
		}
	}
}
