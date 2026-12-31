package service

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/ledgerdb"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

func TestUntrackedEntriesAreShown(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	real := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mine, other := gitRepo(t), gitRepo(t)
	delegate := func(who, repo, name string) string {
		t.Helper()
		out, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: name, Profile: "fake", Brief: "Work", Cwd: repo, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return out.Workspace.Path
	}
	svc.SetWorktreeRoot(real)
	recorded := delegate("pull:orc", mine, "recorded")
	elsewhere := delegate("pull:other", other, "elsewhere")
	svc.SetWorktreeRoot(alias)
	aliased := delegate("pull:orc", mine, "aliased")
	realAliased := filepath.Join(filepath.Dir(recorded), filepath.Base(aliased))
	stray := filepath.Join(filepath.Dir(recorded), "stray")
	foreign := filepath.Join(filepath.Dir(elsewhere), "foreign")
	for _, d := range []string{recorded, realAliased, stray, foreign} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	owner, err := svc.Workspaces(ctx, Owner, WorkspacesQuery{})
	if err != nil {
		t.Fatal(err)
	}
	// One identity, either spelling: the scan shows the spelling it read.
	find := func(want string) (Untracked, bool) {
		w, err := os.Stat(want)
		for _, u := range owner.Untracked {
			if g, e := os.Stat(u.Path); err == nil && e == nil && os.SameFile(w, g) {
				return u, true
			}
		}
		return Untracked{}, false
	}
	u, okStray := find(stray)
	_, okForeign := find(foreign)
	if len(owner.Untracked) != 2 || !okStray || !okForeign || owner.UntrackedCut != "" {
		t.Fatalf("owner untracked = %+v (cut %q), want %s and %s", owner.Untracked, owner.UntrackedCut, stray, foreign)
	}
	if u.Worktree != worktree.No || u.Kind != worktree.KindDirectory {
		t.Fatalf("a plain directory = %+v", u)
	}
	agent, err := svc.Workspaces(ctx, Agent, WorkspacesQuery{Originator: "pull:orc"})
	if err != nil || agent.Untracked != nil || agent.UntrackedCut != "" {
		t.Fatalf("agent workspace list untracked = %+v, err %v", agent.Untracked, err)
	}
}

// A field bug: a record from before the per-repository layout (path
// `<root>/<context id>`, root its parent: ledger step 17).
func TestUntrackedScansRepositoryDirectories(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	store, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	plugins, err := newRegistry(stubPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(store, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), plugins)
	root := t.TempDir()
	svc.SetWorktreeRoot(root)
	ctx := context.Background()
	var recorded []string
	for i, repo := range []string{gitRepo(t), gitRepo(t)} {
		name := fmt.Sprintf("work-%d", i)
		out, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:orc", Key: name, Profile: "fake", Brief: "Work", Cwd: repo, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if p := out.Workspace.Path; filepath.Dir(filepath.Dir(p)) != root {
			t.Fatalf("path %s is not <root>/<repo>/<name>", p)
		}
		recorded = append(recorded, out.Workspace.Path)
	}
	dsn, err := ledgerdb.DSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	old := filepath.Join(root, "ctx_old")
	if _, err := db.ExecContext(ctx, `INSERT INTO workspaces(id,kind,name,repo,base,base_commit,branch,root,path,state,created_at,updated_at)
SELECT 'wsp_old','worktree','old-context',repo,base,base_commit,'cuejack/old-context',root,?,'removed',created_at,updated_at FROM workspaces LIMIT 1`, old); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(filepath.Dir(recorded[0]), "stray")
	for _, d := range append(recorded, stray) {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	list, err := svc.Workspaces(ctx, Owner, WorkspacesQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Untracked) != 1 || list.Untracked[0].Path != stray || list.UntrackedCut != "" {
		t.Fatalf("untracked = %+v (cut %q), want only %s", list.Untracked, list.UntrackedCut, stray)
	}
}
