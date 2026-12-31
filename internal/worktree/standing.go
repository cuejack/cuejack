package worktree

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Standing is what a workspace's worktree has checked out now: Branch, ""
// when HEAD is detached; Head, its commit; and Clean, no uncommitted file,
// untracked ones included, ignored ones not.
type Standing struct {
	Branch string
	Head   string
	Clean  bool
	// Operation is a git operation in progress ("a merge"), "" for none.
	Operation string
}

// operations are the entries of a worktree's admin directory that git keeps
// while an operation is in progress, its autostash included, which no ref
// holds and no status shows.
var operations = []struct{ entry, name string }{
	{"rebase-merge", "a rebase"}, {"rebase-apply", "a rebase or am"},
	{"MERGE_HEAD", "a merge"}, {"MERGE_AUTOSTASH", "a merge"},
	{"CHERRY_PICK_HEAD", "a cherry-pick"}, {"REVERT_HEAD", "a revert"}, {"sequencer", "a cherry-pick or revert"},
	{"BISECT_LOG", "a bisect"}, {"BISECT_START", "a bisect"},
}

// operation names the git operation in progress in the worktree whose admin
// directory is admin, "" for none. An error is unknown, never none.
func operation(admin string) (string, error) {
	for _, o := range operations {
		switch _, err := os.Lstat(filepath.Join(admin, o.entry)); {
		case err == nil:
			return o.name, nil
		case !errors.Is(err, os.ErrNotExist):
			return "", err
		}
	}
	return "", nil
}

// ErrNotRecorded: the directory is missing or is not the worktree recorded
// for the workspace.
var ErrNotRecorded = errors.New("the directory is not the worktree recorded for the workspace")

// ReadStanding reads p's worktree with one git command, which writes nothing
// (gitCapped). The directory must be the recorded worktree, checked by its
// files: git would else answer for a repository above it. An error is
// unknown, never clean: a warning on stderr too, since git warns there about
// a directory it could not read.
func ReadStanding(ctx context.Context, p Plan) (Standing, error) {
	if err := checkPath(p.Root, p.Path); err != nil {
		return Standing{}, ErrNotRecorded
	}
	admin, ok := checkoutGitDir(p.Path)
	if !ok || !p.Identity.Recorded() || realpath(admin) != p.Identity.AdminDir {
		return Standing{}, ErrNotRecorded
	}
	if id, err := identityOf(p.Identity.AdminDir); err != nil || id != p.Identity {
		return Standing{}, ErrNotRecorded
	}
	op, err := operation(p.Identity.AdminDir)
	if err != nil {
		return Standing{}, err
	}
	out, warn, err := gitCapped(ctx, p.Path, nil, "status", "--porcelain=v2", "--branch", "--no-ahead-behind", "-z",
		"--untracked-files=normal", "--ignore-submodules=none")
	if err != nil && !errors.Is(err, errCut) {
		return Standing{}, err
	}
	s := Standing{Clean: true, Operation: op}
	named := false
	for f := range bytes.SplitSeq(out, []byte{0}) {
		line := string(f)
		if line == "" {
			continue
		}
		// The headers come first; any other line is a change.
		if !strings.HasPrefix(line, "# ") {
			s.Clean = false
			break
		}
		if v, ok := strings.CutPrefix(line, "# branch.oid "); ok {
			s.Head = v
		}
		if v, ok := strings.CutPrefix(line, "# branch.head "); ok {
			if named = true; v != "(detached)" {
				s.Branch = v
			}
		}
	}
	switch {
	case s.Head == "" || strings.HasPrefix(s.Head, "(") || !named:
		return Standing{}, errors.New("git status named no commit")
	case s.Clean && err != nil:
		return Standing{}, err
	case s.Clean && len(warn) > 0:
		return Standing{}, errors.New("git status printed a warning, so its answer may be partial")
	}
	return s, nil
}

// OnBranch reports whether a branch, local or remote, of the repository
// holding dir has commit in its history, on the real commit graph. An error
// is unknown.
func OnBranch(ctx context.Context, dir, commit string) (bool, error) {
	out, _, err := gitCapped(ctx, dir, realGraph, "for-each-ref", "--count=1", "--format=%(refname)", "--contains", commit, "refs/heads/", "refs/remotes/")
	return len(out) > 0, err
}
