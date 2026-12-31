package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/worktree"
)

func TestWorkspaceListShowsUntracked(t *testing.T) {
	at := time.Date(2026, 11, 14, 12, 31, 0, 0, time.UTC)
	when := at.Local().Format("2006-01-02 15:04")
	var b strings.Builder
	showUntracked(&b, []service.Untracked{
		{Path: "/w/repo/done", Kind: worktree.KindDirectory, Size: 672e6, ChangedAt: at, Worktree: worktree.Yes, Repository: "/r",
			Branch: "cuejack/done", Locked: true, Base: "refs/heads/main", Merged: worktree.Yes, Clean: worktree.Unknown, CleanNote: "git status printed a warning"},
		{Path: "/w/repo/home", Kind: worktree.KindDirectory, Size: 40e3, SizeNote: "at least: 1 entries unreadable", ChangedAt: at, Worktree: worktree.No},
		{Path: "/w/repo/two  spaces\nline", Kind: worktree.KindDirectory, ChangedAt: at, Worktree: worktree.Unknown, WorktreeNote: "git could not list the worktrees of /r: git worktree failed (exit 128)"},
		{Path: "/w/other", Unreadable: "permission denied", Worktree: worktree.Unknown},
	}, "more than 100 entries")
	out := b.String()
	for _, want := range []string{
		"untracked: no workspace names these; Cuejack does not remove them\n",
		"/w/repo/done  directory, 672.0 MB, changed " + when + ", git worktree of /r, branch cuejack/done, locked, merged into refs/heads/main: yes, clean: unknown (git status printed a warning)\n",
		"/w/repo/home  directory, >= 40.0 kB (at least: 1 entries unreadable), changed " + when + ", not a git worktree\n",
		`"/w/repo/two  spaces\nline"  directory, 0.0 kB, changed ` + when + ", git worktree: unknown (git could not list the worktrees of /r: git worktree failed (exit 128))\n",
		"/w/other  unreadable: permission denied\n",
		"untracked: the read is incomplete: more than 100 entries\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "git -C") || strings.Contains(out, "remove") && !strings.Contains(out, "does not remove") {
		t.Fatalf("a command is offered:\n%s", out)
	}
	b.Reset()
	showUntracked(&b, nil, "/w has more than 400 names")
	if b.String() != "untracked: the read is incomplete: /w has more than 400 names\n" {
		t.Fatalf("a cut with no entry printed %q", b.String())
	}
	b.Reset()
	if showUntracked(&b, nil, ""); b.Len() != 0 {
		t.Fatalf("no entries printed %q", b.String())
	}
}
