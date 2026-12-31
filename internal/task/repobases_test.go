package task

import (
	"errors"
	"testing"
)

func TestRepoBaseSetWithDelegation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	no := false
	for name, edit := range map[string]func(*Delegate){
		"no base":         func(in *Delegate) { withWorktree(in); in.Name = "a" },
		"no worktree":     func(in *Delegate) { in.Base, in.WorktreeOption = "main", &no },
		"no plan":         func(in *Delegate) { in.Base = "main" },
		"no repository":   func(in *Delegate) { withWorktree(in); in.Base, in.DefaultRepository = "main", "" },
		"a bad ref":       func(in *Delegate) { withWorktree(in); in.Base = "-x" },
		"repository only": func(in *Delegate) { withWorktree(in); in.Base, in.DefaultBase = "main", false },
	} {
		in := Delegate{Originator: "orig", Key: "k-" + name, Profile: "fake", Brief: "b", Cwd: "/work", DefaultBase: true, DefaultRepository: "/work/.git"}
		edit(&in)
		if _, _, err := f.s.Delegate(f.ctx, in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if list, err := f.s.RepoBases(f.ctx); err != nil || len(list) != 0 {
		t.Fatalf("after refusals: %v %v", list, err)
	}
	set := func(in *Delegate) {
		withWorktree(in)
		in.Base, in.DefaultBase, in.DefaultRepository = "origin/dev", true, "/work/.git"
	}
	tk := f.delegate("k1", "b", set)
	b, err := f.s.RepoBase(f.ctx, "/work/.git")
	if err != nil || b.Ref != "origin/dev" || b.SetBy != "orig" || b.SetAt == "" {
		t.Fatalf("set: %+v %v", b, err)
	}
	// A plain base with the same key conflicts: defaultBase is in the digest.
	plain := Delegate{Originator: "orig", Key: "k1", Profile: "fake", Brief: "b", Cwd: "/work"}
	withWorktree(&plain)
	plain.Base = "origin/dev"
	if _, _, err := f.s.Delegate(f.ctx, plain); !errors.Is(err, ErrConflict) {
		t.Fatalf("a repeat without defaultBase: %v", err)
	}
	if again := f.delegate("k1", "b", set); again.ID != tk.ID {
		t.Fatal("a repeat made another task")
	}
	if out, err := f.s.ClearRepoBase(f.ctx, "/work/.git"); err != nil || out.Ref != "origin/dev" {
		t.Fatalf("clear: %+v %v", out, err)
	}
	if _, err := f.s.RepoBase(f.ctx, "/work/.git"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after clear: %v", err)
	}
	if _, err := f.s.ClearRepoBase(f.ctx, "/work/.git"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("clear again: %v", err)
	}
}
