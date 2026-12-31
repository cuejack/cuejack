package worktree_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cuejack/cuejack/internal/worktree"
)

func TestUnsaved(t *testing.T) {
	repo, root := Repo(t), t.TempDir()
	add := func(name string) string {
		t.Helper()
		dir := filepath.Join(root, "repo", name)
		Git(t, repo, "worktree", "add", "-q", "-b", name, dir)
		return dir
	}
	add("clean")
	changed, ignored, stray, sub := add("changed"), add("ignored"), add("stray"), add("sub")
	write(t, filepath.Join(changed, "note"), "x")
	write(t, filepath.Join(ignored, ".gitignore"), "private\n.gitignore\n")
	write(t, filepath.Join(ignored, "private"), "x")
	Git(t, stray, "checkout", "-q", "--detach")
	Git(t, stray, "commit", "-q", "--allow-empty", "-m", "stray")
	// The repository's own settings hide an edited submodule from git status.
	Git(t, sub, "-c", "protocol.file.allow=always", "submodule", "add", "-q", Repo(t), "lib")
	Git(t, sub, "config", "-f", ".gitmodules", "submodule.lib.ignore", "all")
	Git(t, sub, "add", ".")
	Git(t, sub, "commit", "-q", "-m", "sub")
	write(t, filepath.Join(sub, "lib", "edit"), "x")
	if err := os.MkdirAll(filepath.Join(root, "other", "plain"), 0o700); err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(root, "other", "plain") + ": git cannot read it",
		changed + ": 1 changed or new",
		ignored + ": 2 that git ignores",
		stray + ": commits on no branch",
		sub + ": 1 changed or new",
	}
	if got := worktree.Unsaved(t.Context(), root); !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if got := worktree.Unsaved(t.Context(), filepath.Join(root, "none")); len(got) != 0 {
		t.Fatalf("no folder: %q", got)
	}
	defer worktree.SetUnsavedTime(0)()
	if got := worktree.Unsaved(t.Context(), root); len(got) != 1 || got[0] != "the look ended before it saw every folder" {
		t.Fatalf("a cut look: %q", got)
	}
}
