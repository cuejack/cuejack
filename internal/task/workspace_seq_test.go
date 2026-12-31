package task

import "testing"

// A reopen and an older workspace's removal.
func TestWorkspaceSeqPersists(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	var ids []string
	for _, name := range []string{"one", "two", "three"} {
		tk := f.delegate(name, "b", func(in *Delegate) { withWorktree(in); in.Worktree.Name = name })
		ids = append(ids, tk.Workspace.ID)
	}
	rows, err := f.s.StatusWorkspaces(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]int64{}
	for _, w := range rows {
		before[w.ID] = w.Seq
	}
	if len(before) != 3 || before[ids[0]] <= 0 || before[ids[2]] <= before[ids[1]] {
		t.Fatalf("initial seq: %v", before)
	}
	if _, err := f.s.write(`UPDATE workspaces SET state='removed' WHERE id=?`, ids[0]); err != nil {
		t.Fatal(err)
	}
	f.s.Close()
	f.s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.s.Close()
	rows, err = f.s.StatusWorkspaces(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatal("removed workspace still listed")
	}
	for _, w := range rows {
		if before[w.ID] != w.Seq {
			t.Fatalf("seq moved: %s", w.ID)
		}
	}
	tk := f.delegate("four", "b", func(in *Delegate) { withWorktree(in); in.Worktree.Name = "four" })
	rows, err = f.s.StatusWorkspaces(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range rows {
		if w.ID == tk.Workspace.ID && w.Seq <= before[ids[2]] {
			t.Fatal("seq reused")
		}
	}
}
