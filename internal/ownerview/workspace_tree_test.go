package ownerview

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

func TestPresentationWorkspaceTree(t *testing.T) {
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/repo/.git", Workspaces: []service.StatusWorkspace{
		{ID: "old", Kind: "worktree", Seq: 1, Name: "amber-fields", Title: "Owner custom title", Path: "/trees/amber-fields", Agents: []service.StatusAgent{{Status: "idle", LastActive: "2026-10-12T09:00:00Z"}}},
		{ID: "z", Kind: "worktree", Seq: 2, Name: "zeta", Title: "Long default task title", Path: "/trees/z", Agents: []service.StatusAgent{{Status: "working", Tasks: []service.StatusTask{{State: "working", Activity: &service.StatusLine{At: "2026-10-12T10:00:00Z"}}}}}},
		{ID: "main", Kind: "local", Title: "repo", Path: "/repo", Branch: "main", InMain: "."},
		{ID: "a", Kind: "worktree", Seq: 4, Name: "alpha", Path: "/trees/a", Agents: []service.StatusAgent{{Status: "idle", LastActive: "2026-10-12T18:00:00+08:00"}}},
		{ID: "fallback", Kind: "worktree", Seq: 3, Title: "Another long task title", Path: "/trees/fallback", Agents: []service.StatusAgent{{Status: "idle", LastActive: "invalid"}}},
		{ID: "w", Kind: "worktree", Seq: 5, Name: "west", Path: "/trees/w", Agents: []service.StatusAgent{{Status: "working", Tasks: []service.StatusTask{{State: "working", Activity: &service.StatusLine{At: "2026-10-12T09:00:00Z"}}}}}},
		{ID: "n", Kind: "worktree", Seq: 0, Name: "north", Path: "/trees/n", Agents: []service.StatusAgent{{Status: "idle"}, {Status: "waiting-on-user"}}},
	}}}}
	before, _ := json.Marshal(s)
	p := Shape(plugins, s).Presentation
	after, _ := json.Marshal(s)
	if string(before) != string(after) {
		t.Fatal("shaping mutated service input")
	}
	var ids, labels []string
	raw, _ := json.Marshal(p.Repositories[0].Workspaces)
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	for _, w := range p.Repositories[0].Workspaces {
		ids = append(ids, w.Identity)
		labels = append(labels, w.Label)
	}
	// State group first (needs you, working, the rest), then creation
	// order, newest first; activity times do not move a worktree.
	if !reflect.DeepEqual(ids, []string{"main", "n", "w", "z", "a", "fallback", "old"}) || !reflect.DeepEqual(labels, []string{"main", "north", "west", "zeta", "alpha", "fallback", "amber-fields"}) {
		t.Fatalf("order/names: %v %v", ids, labels)
	}
	if rows[0]["mainCheckout"] != true || rows[0]["child"] == true {
		t.Fatalf("main: %+v", rows[0])
	}
	for _, w := range rows[1:] {
		if w["child"] != true {
			t.Fatalf("child: %+v", w)
		}
	}
	if p.Repositories[0].Workspaces[6].Title != "Owner custom title" {
		t.Fatal("lost full title")
	}
	// No phantom parent, and non-git paths keep their existing flat order.
	s.Repositories[0].Workspaces = append(s.Repositories[0].Workspaces[:2:2], s.Repositories[0].Workspaces[3:]...)
	for _, repo := range []string{s.Repositories[0].Repository, ""} {
		s.Repositories[0].Repository = repo
		p = Shape(plugins, s).Presentation
		if p.Repositories[0].Workspaces[0].Identity != "old" {
			t.Fatal("flat list reordered")
		}
		raw, _ = json.Marshal(p.Repositories[0].Workspaces)
		if err := json.Unmarshal(raw, &rows); err != nil {
			t.Fatal(err)
		}
		for _, w := range rows {
			if w["child"] == true || w["mainCheckout"] == true {
				t.Fatalf("invented main/tree: %+v", w)
			}
		}
	}
}

func TestPresentationQueuedAgentDeliveryWord(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		tasks        []service.StatusTask
		want         string
	}{
		{"queued only", "idle", []service.StatusTask{{State: "submitted"}}, "queued"},
		{"queued and signed", "idle", []service.StatusTask{{State: "submitted"}, {State: "completed", Accepted: true}}, "queued"},
		{"queued and terminal", "idle", []service.StatusTask{{State: "submitted"}, {State: "failed"}, {State: "canceled"}, {State: "rejected"}}, "queued"},
		{"no tasks", "idle", nil, "idle"},
		{"delivered result", "idle", []service.StatusTask{{State: "submitted"}, {State: "completed"}}, "idle"},
		{"pending work", "idle", []service.StatusTask{{State: "submitted"}, {State: "input-required", Reason: "no-report"}}, "idle"},
		{"working takes precedence", "working", []service.StatusTask{{State: "submitted"}}, "working"},
		{"waiting takes precedence", "waiting-on-user", []service.StatusTask{{State: "submitted"}}, "waiting-on-user"},
		{"unknown is not queued", "unverifiable", []service.StatusTask{{State: "submitted"}}, "unverifiable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := service.StatusAgent{Status: tc.status, Tasks: tc.tasks}
			s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Path: "/repo", Agents: []service.StatusAgent{a}}}}}}
			m := Shape(plugins, s)
			ap := m.Presentation.Repositories[0].Workspaces[0].Agents[0]
			raw, _ := json.Marshal(ap)
			var row map[string]any
			if err := json.Unmarshal(raw, &row); err != nil {
				t.Fatal(err)
			}
			if row["displayState"] != tc.want {
				t.Fatalf("state: %v, want %s", row["displayState"], tc.want)
			}
			if ap.Status != tc.status || s.Repositories[0].Workspaces[0].Agents[0].Status != tc.status {
				t.Fatal("changed roster authority")
			}
			if tc.status != "unverifiable" && (m.Agents != 1 || m.Presentation.Repositories[0].Workspaces[0].Count != "1 agent") {
				t.Fatal("queued agent lost live count")
			}
		})
	}
}

// All Git operations stay in temporary state with no user config, hooks or signing.
func presentationGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=fixture", "-c", "user.email=fixture@invalid"}, args...)...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func presentationRepo(t *testing.T, separate bool) (repo, linked string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo = filepath.Join(root, "checkout")
	args := []string{"init", "-q", "-b", "main"}
	if separate {
		args = append(args, "--separate-git-dir="+filepath.Join(root, "metadata"))
	}
	presentationGit(t, root, append(args, repo)...)
	presentationGit(t, repo, "commit", "--allow-empty", "-q", "-m", "fixture")
	linked = filepath.Join(root, "linked")
	presentationGit(t, repo, "worktree", "add", "-q", "-b", "cuejack/test", linked)
	return repo, linked
}

func TestReviewerDirectoryInGitRepository(t *testing.T) {
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/r/checkout/.git", Workspaces: []service.StatusWorkspace{
		{ID: "directory", Kind: "directory", Path: "/r/linked/subdir", Title: "Plain directory", Agents: []service.StatusAgent{{Handle: "directory-agent", RecordedName: task.RecordedName{Name: "Directory agent"}, Status: "idle"}}},
		{ID: "docs", Kind: "directory", Path: "/r/checkout/docs", Title: "Docs pass", InMain: "docs", Agents: []service.StatusAgent{{Handle: "docs-agent", RecordedName: task.RecordedName{Name: "Docs agent", Source: "owner"}, Status: "idle"}}},
		{ID: "worktree", Kind: "worktree", Name: "linked", Path: "/r/linked"},
		{ID: "main", Kind: "local", Path: "/r/checkout", Title: "checkout", Branch: "main", InMain: "."},
	}}}}
	m := Shape(plugins, s)
	t.Run("shape", func(t *testing.T) {
		ws := m.Presentation.Repositories[0].Workspaces
		if ws[0].Identity != "main" || !ws[0].MainCheckout {
			t.Fatalf("main: %+v", ws)
		}
		if len(ws[0].Agents) != 1 || ws[0].Agents[0].Label != "Docs agent · in docs" {
			t.Fatalf("main checkout directory not under main: %+v", ws[0].Agents)
		}
		var ids []string
		for _, w := range ws {
			ids = append(ids, w.Identity)
			if w.Identity == "directory" && (w.Child || w.MainCheckout) {
				t.Fatal("directory workspace became a tree child or main")
			}
		}
		if !reflect.DeepEqual(ids, []string{"main", "worktree", "directory"}) {
			t.Fatalf("rows: %v", ids)
		}
	})
}

// A directory workspace at the main checkout itself was its own main row,
// first by incoming order. Its agents work in main, so they show there.
func TestPresentationDirectoryWorkspaceInMainCheckout(t *testing.T) {
	directory := service.StatusWorkspace{ID: "wsp_dir", Kind: "directory", Path: "/repo", InMain: ".", Title: "Search: page through a long list of results in steps",
		Agents: []service.StatusAgent{{Handle: "codex-review-000123", Kind: "executor", Status: "working", Profile: "codex-review",
			Tasks: []service.StatusTask{{TaskID: "task_1", State: "working", Activity: &service.StatusLine{Text: "Reading", At: "2026-10-14T08:00:00Z"}}}}}}
	main := service.StatusWorkspace{Kind: "local", Path: "/repo", Branch: "main", InMain: ".",
		Agents: []service.StatusAgent{{Handle: "claude-cli-000363", RecordedName: task.RecordedName{Name: "Orchestrator", Source: "owner"}, Kind: "session", Status: "idle"}}}
	outside := service.StatusWorkspace{ID: "wsp_out", Kind: "directory", Path: "/notes", Title: "Notes",
		Agents: []service.StatusAgent{{Handle: "notes", RecordedName: task.RecordedName{Name: "Notes agent", Source: "owner"}, Status: "idle"}}}
	// Status orders directory rows before local rows in a repository.
	s := service.Status{Repositories: []service.StatusRepository{
		{Repository: "/repo/.git", Workspaces: []service.StatusWorkspace{directory, main}},
		{Workspaces: []service.StatusWorkspace{outside}},
	}}
	m := Shape(plugins, s)
	ws := m.Presentation.Repositories[0].Workspaces
	// The directory workspace owns a task, so it keeps its branch card and
	// does not fold into the main row.
	if len(ws) != 2 || !ws[0].MainCheckout || ws[0].Label != "main" || ws[0].Count != "1 agent" {
		t.Fatalf("main row: %+v", ws)
	}
	var labels []string
	for _, a := range ws[0].Agents {
		labels = append(labels, a.Label+"/"+a.DisplayState)
	}
	if !reflect.DeepEqual(labels, []string{"Orchestrator/idle"}) {
		t.Fatalf("main agents: %v", labels)
	}
	if d := ws[1]; d.Identity != "wsp_dir" || d.Card == nil || len(d.Card.Rows) != 1 || d.Card.Rows[0].TaskID != "task_1" || d.Agents[0].Label != task.Nickname("codex-review-000123") {
		t.Fatalf("directory card: %+v", d)
	}
	if out := m.Presentation.Repositories[1].Workspaces; len(out) != 1 || out[0].Identity != "wsp_out" || out[0].MainCheckout || out[0].Agents[0].Label != "Notes agent" {
		t.Fatalf("outside directory: %+v", out)
	}
	if m.Agents != 3 {
		t.Fatalf("live count: %d", m.Agents)
	}

	// With no observed main row, the directory workspace at the checkout is main.
	s.Repositories[0].Workspaces = s.Repositories[0].Workspaces[:1]
	ws = Shape(plugins, s).Presentation.Repositories[0].Workspaces
	if len(ws) != 1 || ws[0].Identity != "wsp_dir" || !ws[0].MainCheckout || ws[0].Label != "main" {
		t.Fatalf("directory as main: %+v", ws)
	}
}

// Rows the daemon places in the main checkout (aliases of it, a directory
// below it; worktree.Checkouts.InMain resolves them) are one main row, each
// agent once.
func TestReviewerMainCheckoutAliases(t *testing.T) {
	session := func(name string) []service.StatusAgent {
		return []service.StatusAgent{{Handle: name, RecordedName: task.RecordedName{Name: name, Source: "owner"}, Kind: "session", Status: "idle"}}
	}
	main := service.StatusWorkspace{Kind: "local", Path: "/r/checkout", Branch: "main", InMain: ".", Agents: session("real")}
	for _, tc := range []struct {
		name string
		rows []service.StatusWorkspace
		want []string
	}{
		{"multiple local aliases", []service.StatusWorkspace{main, {Kind: "local", Path: "/links/root", Branch: "main", InMain: ".", Agents: session("alias")}}, []string{"real", "alias"}},
		{"subdirectory symlink", []service.StatusWorkspace{{ID: "dir", Kind: "directory", Path: "/links/docs", Title: "Docs", InMain: "docs", Agents: session("linked")}, main}, []string{"real", "linked · in docs"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := service.Status{Repositories: []service.StatusRepository{{Repository: "/r/checkout/.git", Workspaces: tc.rows}}}
			ws := Shape(plugins, s).Presentation.Repositories[0].Workspaces
			if len(ws) != 1 || !ws[0].MainCheckout || ws[0].Label != "main" || ws[0].Count != "2 agents" {
				t.Fatalf("rows: %+v", ws)
			}
			var labels []string
			for _, a := range ws[0].Agents {
				labels = append(labels, a.Label)
			}
			if !reflect.DeepEqual(labels, tc.want) {
				t.Fatalf("agents: %v", labels)
			}
		})
	}
}

// A separate git dir's key is its metadata directory; the group is named
// by the main checkout.
func TestReviewerSeparateGitDirMain(t *testing.T) {
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/r/metadata", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{
		{ID: "worktree", Kind: "worktree", Name: "linked", Path: "/r/linked"},
		{ID: "main", Kind: "local", Path: "/r/checkout", Title: "checkout", Branch: "main", InMain: ".", Agents: []service.StatusAgent{{RecordedName: task.RecordedName{Name: "checkout"}, Kind: "session", Status: "idle", Harness: "claude"}}},
	}}}}
	r := Shape(plugins, s).Presentation.Repositories[0]
	if r.Workspaces[0].Identity != "main" || !r.Workspaces[0].MainCheckout || !r.Workspaces[1].Child {
		t.Fatalf("separate git-dir main/tree: %+v", r)
	}
	if r.Name != "checkout" || r.Workspaces[0].Label != "main" || r.Workspaces[0].Agents[0].Label != "checkout" {
		t.Fatalf("main labels: %+v", r)
	}
}

// A real main checkout on disk, in a view without inMain (an older
// daemon). The test fails if a file read comes back.
func TestPresentationGroupsWithoutFileReads(t *testing.T) {
	repo, linked := presentationRepo(t, false)
	key := worktree.Repository(context.Background(), repo)
	if worktree.NewCheckouts(context.Background()).InMain(key, repo) != "." {
		t.Fatal("fixture: the checkout on disk is not the main checkout")
	}
	s := service.Status{Repositories: []service.StatusRepository{{Repository: key, Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{
		{ID: "worktree", Kind: "worktree", Name: "linked", Path: linked},
		{Kind: "local", Path: repo, Branch: "main", Agents: []service.StatusAgent{{Handle: "lead", RecordedName: task.RecordedName{Name: "Lead", Source: "owner"}, Kind: "session", Status: "idle"}}},
	}}}}
	for _, w := range Shape(plugins, s).Presentation.Repositories[0].Workspaces {
		if w.MainCheckout || w.Child {
			t.Fatalf("grouped from this Mac's files: %+v", w)
		}
	}
}
