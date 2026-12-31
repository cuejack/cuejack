package ownerview

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/ownerview/ownerviewtest"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestPresentationDormantSessions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		a      service.StatusAgent
		hidden bool
	}{
		{"no-tasks", service.StatusAgent{Dormant: true}, true},
		{"final-tasks", service.StatusAgent{Dormant: true, Tasks: []service.StatusTask{{State: "completed"}, {State: "completed", Accepted: true}, {State: "failed"}, {State: "canceled"}, {State: "rejected"}}}, true},
		{"originated-task", service.StatusAgent{Dormant: true, OpenTasks: 1}, false},
		{"unknown-work", service.StatusAgent{Dormant: true, WorkUnknown: true}, false},
		{"waiting-message", service.StatusAgent{Dormant: true, WaitingMessages: 1}, false},
		{"queued-task", service.StatusAgent{Dormant: true, Tasks: []service.StatusTask{{State: "submitted"}}}, false},
		{"working-task", service.StatusAgent{Dormant: true, Tasks: []service.StatusTask{{State: "working"}}}, false},
		{"waiting-task", service.StatusAgent{Dormant: true, Tasks: []service.StatusTask{{State: "input-required", Reason: "owner-resolution"}}}, false},
		{"unknown-task", service.StatusAgent{Dormant: true, Tasks: []service.StatusTask{{State: "unknown"}}}, false},
		{"unreadable", service.StatusAgent{}, false},
		{"executor", service.StatusAgent{Kind: "executor", Dormant: true}, false},
		{"joined", service.StatusAgent{Kind: "joined", Dormant: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := tc.a
			a.Handle, a.Status = "session", "unverifiable"
			if a.Kind == "" {
				a.Kind = "session"
			}
			s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: []service.StatusAgent{a, {Handle: "claude", Kind: "session", Harness: "claude", Status: "idle"}}}}}}}
			m := Shape(plugins, s)
			w := m.Presentation.Repositories[0].Workspaces[0]
			want := 2
			if tc.hidden {
				want = 1
			}
			if len(w.Agents) != want || m.Agents != 1 || w.Count != "1 agent" || m.Presentation.AgentCount != "1 agent" {
				t.Fatalf("%+v", m)
			}
			if len(m.Status.Repositories[0].Workspaces[0].Agents) != 2 || len(s.Repositories[0].Workspaces[0].Agents) != 2 {
				t.Fatal("filter changed the service snapshot")
			}
			// A loaded thread returns on the next poll, without a ledger write.
			s.Repositories[0].Workspaces[0].Agents[0].Dormant = false
			s.Repositories[0].Workspaces[0].Agents[0].Status = "idle"
			m = Shape(plugins, s)
			if len(m.Presentation.Repositories[0].Workspaces[0].Agents) != 2 || m.Agents != 2 {
				t.Fatal("resumed thread did not return")
			}
		})
	}
}

func TestPresentationLabelsActivityAndCounts(t *testing.T) {
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/tmp/cuejack/.git", Workspaces: []service.StatusWorkspace{{Title: "silver-birch", Path: "/tmp/cuejack/silver-birch", Branch: "cuejack/silver-birch", Agents: []service.StatusAgent{
		{Handle: "worker", RecordedName: task.RecordedName{Name: "silver-birch"}, Kind: "executor", Harness: "codex", Model: "gpt-6.1-sol", Status: "working", Tasks: []service.StatusTask{{State: "working", Activity: &service.StatusLine{At: "2026-10-11T10:00:00Z", Text: "tool: cat internal/menubar/web_test.go"}}, {State: "completed", Activity: &service.StatusLine{At: "2026-10-11T11:00:00Z", Text: "tool: make race"}}}},
		{Handle: "review", RecordedName: task.RecordedName{Name: "silver-birch"}, Kind: "executor", Harness: "codex", Profile: "codex-review", Model: "gpt-6.1-sol", Status: "idle", Tasks: []service.StatusTask{{Activity: &service.StatusLine{Text: "tool: make check"}}}},
		{Handle: "owner", RecordedName: task.RecordedName{Name: "silver-birch"}, Kind: "session", Harness: "claude", Model: "claude-opus-5-5", Status: "idle"},
		{Handle: "named", RecordedName: task.RecordedName{Name: "Investigate recovery"}, Kind: "executor", Status: "waiting-on-user", Why: "Approval required"},
		{Handle: "unknown", RecordedName: task.RecordedName{Name: "old run"}, Status: "unverifiable"},
	}}}}}}
	m := Shape(plugins, s)
	p := m.Presentation
	r := p.Repositories[0]
	w := r.Workspaces[0]
	if p.AgentCount != "4 agents" || w.Count != "4 agents" || !w.NeedsYou || r.Name != "cuejack" || r.Path != "/tmp/cuejack/.git" {
		t.Fatalf("%+v %+v", p, w)
	}
	wants := []struct{ label, activity string }{{"Codex · sol 6.1", "Reading web_test.go"}, {"codex-review · sol 6.1", ""}, {"Claude Code · opus 5.5", ""}, {"Investigate recovery", "Approval required"}, {"old run", ""}}
	for i, want := range wants {
		if got := w.Agents[i]; got.Label != want.label || got.Activity != want.activity {
			t.Fatalf("row %d: %+v", i, got)
		}
	}
	// Details and the original snapshot retain full model, branch and raw activity.
	if w.Agents[0].Model != "gpt-6.1-sol" || w.Branch != "cuejack/silver-birch" || s.Repositories[0].Workspaces[0].Agents[0].Tasks[0].Activity.Text != "tool: cat internal/menubar/web_test.go" {
		t.Fatal("lost detail or mutated snapshot")
	}
	raw, err := json.Marshal(p)
	if err != nil || !strings.Contains(string(raw), `"currentActivity":"Reading web_test.go"`) || strings.Count(string(raw), `"handle":"worker"`) != 1 {
		t.Fatalf("presentation wire: %s %v", raw, err)
	}
	for _, tc := range []struct {
		n    int
		want string
	}{{0, "0 agents"}, {1, "1 agent"}, {2, "2 agents"}} {
		if got := Plural(tc.n, "agent"); got != tc.want {
			t.Fatalf("%d: %s", tc.n, got)
		}
	}
}
func TestHumanActivity(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"tool: cat internal/menubar/web_test.go", "Reading web_test.go"},
		{"tool: Read /tmp/repo/file.go (completed)", "Reading file.go"},
		{"tool: make check (in_progress)", "Running make check"},
		{"tool: Running make check", "Running make check"},
		{"Reading /tmp/repo/web_test.go", "Reading web_test.go"},
		{"Running /private/command secret args", "Working"},
		{"tool: go test ./internal/menubar/...", "Running Go tests"},
		{"tool: rg authority /absolute/private/path", "Searching files"},
		{"tool: apply_patch secret raw content", "Editing files"},
		{"message: long private response", "Writing a response"},
		{"tool: Terminal (pending)", "Working"},
		{"tool: sh -c cat /private/name", "Working"},
		{"", ""},
	} {
		if got := humanActivity(tc.raw); got != tc.want {
			t.Errorf("%q: %q != %q", tc.raw, got, tc.want)
		}
	}
}
func TestPresentationOwnerReasonAndProfile(t *testing.T) {
	s := service.Status{Approvals: []service.StatusApproval{{ID: "apr_owner", TaskID: "task_wait", Summary: "Allow access to Documents", Escalated: true}}, Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Title: "w", Agents: []service.StatusAgent{{RecordedName: task.RecordedName{Name: "w"}, Kind: "executor", Profile: "preview", Status: "idle", Tasks: []service.StatusTask{{TaskID: "task_wait"}}}}}}}}}
	p := Shape(plugins, s).Presentation
	w := p.Repositories[0].Workspaces[0]
	a := w.Agents[0]
	if !w.NeedsYou || !a.NeedsYou || a.Activity != "Allow access to Documents" || a.Label != "preview" {
		t.Fatalf("owner reason: %+v", a)
	}
}

func TestPresentationNamesMainCheckoutAndEmptyCount(t *testing.T) {
	for _, tc := range []struct{ repo, path, title, branch, label string }{
		{"/tmp/robin-services/.git", "/tmp/robin-services", "robin-services", "main", "main"},
		{"/tmp/robin-services/.git", "/tmp/robin-services", "", "production", "production"},
		{"/tmp/robin-services/.git", "/tmp/robin-services", "robin-services", "", "main"},
		{"/tmp/robin-services/.git", "/tmp/worktrees/robin-services", "robin-services", "work", "robin-services"},
		{"/tmp/robin-services/.git", "/tmp/robin-services", "Operations", "main", "Operations"},
		{"", "/tmp/local", "local", "", "local"},
	} {
		inMain := ""
		if tc.path+"/.git" == tc.repo {
			inMain = "."
		}
		s := service.Status{Repositories: []service.StatusRepository{{Repository: tc.repo, Workspaces: []service.StatusWorkspace{{Path: tc.path, Title: tc.title, Branch: tc.branch, InMain: inMain, Agents: []service.StatusAgent{{RecordedName: task.RecordedName{Name: "cuejack-orchestrator"}, Kind: "session", Status: "idle", Harness: "claude", Model: "claude-opus-5-5"}, {RecordedName: task.RecordedName{Name: "Old run"}, Status: "unverifiable"}}}}}}}
		w := Shape(plugins, s).Presentation.Repositories[0].Workspaces[0]
		if w.Label != tc.label || w.Count != "1 agent" || w.Agents[0].Label != "cuejack-orchestrator" {
			t.Fatalf("%+v: %+v", tc, w)
		}
		s.Repositories[0].Workspaces[0].Agents = s.Repositories[0].Workspaces[0].Agents[1:]
		if w = Shape(plugins, s).Presentation.Repositories[0].Workspaces[0]; w.Count != "" || len(w.Agents) != 1 {
			t.Fatalf("empty live count: %+v", w)
		}
	}
	for _, tc := range []struct{ name, profile, harness, kind, model, want string }{
		{"Task name", "codex-review", "codex", "executor", "gpt-6.1-sol", "Task name"},
		{"workspace", "codex-review", "codex", "executor", "gpt-6.1-sol", "codex-review · sol 6.1"},
		{"workspace", "claude-impl", "claude", "executor", "claude-opus-5-5", "claude-impl · opus 5.5"},
		{"workspace", "", "codex", "executor", "gpt-6.1-sol", "Codex · sol 6.1"},
		{"workspace", "", "claude", "session", "claude-opus-5-5", "Claude Code · opus 5.5"},
		{"workspace", "", "custom", "joined", "", "custom"},
		{"workspace", "", "", "executor", "", "workspace"},
	} {
		s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Title: "workspace", Path: "/tmp/workspace", Agents: []service.StatusAgent{{RecordedName: task.RecordedName{Name: tc.name}, Profile: tc.profile, Harness: tc.harness, Kind: tc.kind, Model: tc.model}}}}}}}
		if got := Shape(plugins, s).Presentation.Repositories[0].Workspaces[0].Agents[0].Label; got != tc.want {
			t.Fatalf("%+v: %q", tc, got)
		}
	}
	// Main-checkout sessions keep their actual names even if the workspace title matches.
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/tmp/cuejack/.git", Workspaces: []service.StatusWorkspace{{Title: "cuejack", Path: "/tmp/cuejack", InMain: ".", Agents: []service.StatusAgent{{RecordedName: task.RecordedName{Name: "cuejack"}, Kind: "session", Harness: "claude"}}}}}}}
	if got := Shape(plugins, s).Presentation.Repositories[0].Workspaces[0].Agents[0].Label; got != "cuejack" {
		t.Fatal(got)
	}
}

func TestUnnamedAgentFallback(t *testing.T) {
	for _, tc := range []struct{ kind, name, source, profile, harness, want string }{
		// An unnamed agent (no recorded name) shows its nickname.
		{"executor", "", "", "fake", "claude", task.Nickname("fake-394d9b")},
		{"session", "", "", "", "claude", task.Nickname("fake-394d9b")},
		{"executor", "fake-394d9b", "owner", "fake", "claude", "fake-394d9b"},
		{"session", "cuejack-orchestrator", "user", "", "claude", "cuejack-orchestrator"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			path := "/repo"
			if tc.kind == "executor" {
				path = "/repo/task"
			}
			s := service.Status{Repositories: []service.StatusRepository{{Repository: "/repo/.git", Workspaces: []service.StatusWorkspace{{Title: "repo", Path: path, Agents: []service.StatusAgent{{Handle: "fake-394d9b", RecordedName: task.RecordedName{Name: tc.name, Source: tc.source}, Profile: tc.profile, Harness: tc.harness, Model: "claude-opus-5-5", Kind: tc.kind, Status: "idle"}}}}}}}
			got := Shape(plugins, s).Presentation.Repositories[0].Workspaces[0].Agents[0].Label
			if got != tc.want {
				t.Fatalf("label=%q, want %q", got, tc.want)
			}
		})
	}
}

func TestPresentationShowsTheWait(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	wait := "Waiting for its own background work: monitor 'CI checks' since 12:18, ends by 12:48."
	s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: []service.StatusAgent{
		{Handle: "worker", Kind: "executor", Status: "working", Tasks: []service.StatusTask{{State: "working", Waiting: wait,
			Activity:   &service.StatusLine{At: "2026-10-14T12:20:00Z", Text: "tool: make test"},
			Background: &service.Background{Since: "2026-10-14T12:18:00Z", Wakes: []service.Wake{{Kind: "monitor", Label: "CI checks", Since: "2026-10-14T12:18:00Z"}}}}}},
	}}}}}}
	a := present(plugins, s, taskFactsOf(s), nil, 1, true, now).Repositories[0].Workspaces[0].Agents[0]
	if a.DisplayState != "working" || a.Activity != "Waiting 12 min: "+wait {
		t.Fatalf("%q %q", a.DisplayState, a.Activity)
	}
}

// An idle session's reason (messages do not wake it) is its row's line.
func TestPresentationSaysWhyMessagesWait(t *testing.T) {
	s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: []service.StatusAgent{
		{Handle: "a", Kind: "session", Status: "idle", Why: "Stopped by hand."}, {Handle: "b", Kind: "session", Status: "idle"},
	}}}}}}
	agents := present(plugins, s, taskFactsOf(s), nil, 1, true, time.Now()).Repositories[0].Workspaces[0].Agents
	if agents[0].DisplayState != "idle" || agents[0].Activity != "Stopped by hand." || agents[1].Activity != "" {
		t.Fatalf("%+v", agents)
	}
}

func TestPresentationDimsLongIdleAgents(t *testing.T) {
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: []service.StatusAgent{
		{Handle: "old", Kind: "session", Status: "idle", LastActive: "2026-10-13T11:00:00Z"},
		{Handle: "recent", Kind: "session", Status: "idle", LastActive: "2026-10-13T13:00:00Z"},
		{Handle: "queued", Kind: "executor", Status: "idle", LastActive: "2026-10-01T00:00:00Z", Tasks: []service.StatusTask{{State: "queued"}}},
		{Handle: "working", Kind: "executor", Status: "working", LastActive: "2026-10-01T00:00:00Z"},
		{Handle: "unknown", Kind: "session", Status: "idle", LastActive: "yesterday"},
	}}}}}}
	want := map[string]string{"old": "idle 2d", "recent": "idle", "queued": "queued", "working": "working", "unknown": "idle"}
	for _, a := range present(plugins, s, taskFactsOf(s), nil, 5, true, now).Repositories[0].Workspaces[0].Agents {
		if a.DisplayState != want[a.Handle] || a.Dim != (a.Handle == "old") {
			t.Errorf("%s: %q dim=%v", a.Handle, a.DisplayState, a.Dim)
		}
	}
}

// codexUnlisted is CodexNotCovered's typed parts, at line 0.
var codexUnlisted = service.StatusUnlisted{Handles: []string{"c-1"}, Harness: "codex", Places: []string{"/Users/me/.codex"}, Reason: "the shared Codex app-server did not answer"}

// usePlaces fixes the home and temporary folders; the returned func restores them.
func usePlaces(t *testing.T, home string, temps ...string) func() {
	t.Helper()
	saved := placesNow
	placesNow = func() places { return places{home: home, temps: temps} }
	return func() { placesNow = saved }
}

func TestPresentationReadableRepositoryNames(t *testing.T) {
	where := places{home: "/Users/me", temps: []string{"/custom/tmp"}}
	for path, want := range map[string]string{
		"/private/var/folders/jk/2v15q7/T":     "temporary folder",
		"/var/folders/jk/2v15q7/T":             "temporary folder",
		"/private/var/folders/jk/2v15q7/T/a/b": "temporary folder/a/b",
		"/tmp":                                 "temporary folder",
		"/tmp/scratch":                         "temporary folder/scratch",
		"/custom/tmp/x":                        "temporary folder/x",
		"/private/tmp/claude-501/-Users-me-x/3813/scratchpad/coldstart/work": "temporary folder/…/coldstart/work",
		"/Users/me":                             "~",
		"/Users/me/notes":                       "~/notes",
		"/Users/me/Projects/notes":              "~/Projects/notes",
		"/Users/me/Projects/Code/site":          "~/…/Code/site",
		"/srv/data":                             "/srv/data",
		"/srv/data/projects/site":               "/…/projects/site",
		"/":                                     "/",
		"/private/var/folders/jk/2v15q7/Tother": "/…/2v15q7/Tother",
	} {
		if got := where.readable(path); got != want {
			t.Errorf("readable(%q) = %q, want %q", path, got, want)
		}
	}

	// Plain directory groups take the readable name. A Git repository keeps
	// its name, also with a separate git dir in a temporary folder and only
	// a linked checkout; so does a group whose kind is unknown (an older daemon).
	defer usePlaces(t, "/Users/me")()
	s := service.Status{Repositories: []service.StatusRepository{
		{Repository: "/private/var/folders/jk/abc/T", Kind: service.RepositoryDirectory, Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/private/var/folders/jk/abc/T"}}},
		{Repository: "/Users/me/Projects/Code/site", Kind: service.RepositoryDirectory, Workspaces: []service.StatusWorkspace{{Kind: "directory", Path: "/Users/me/Projects/Code/site"}}},
		{Repository: "/Users/me/src/tool/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{{Kind: "worktree", Path: "/Users/me/.cuejack/worktrees/tool/x", Name: "x"}}},
		{Repository: "/tmp/probe/metadata", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/tmp/probe/linked"}}},
		{Repository: "/tmp/old", Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/tmp/old"}}},
	}}
	var names []string
	for _, r := range present(plugins, s, taskFactsOf(s), nil, 0, true, time.Now()).Repositories {
		names = append(names, r.Name)
	}
	if want := []string{"temporary folder", "~/…/Code/site", "tool", "metadata", "old"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("repository names = %q, want %q", names, want)
	}
}

// Other's place names a plain directory once, including the shortened
// temporary path consumed by the iOS app.
func TestPresentationDirectoryOtherPlace(t *testing.T) {
	defer usePlaces(t, "/Users/me")()
	for _, tc := range []struct{ path, title, want string }{
		{"/Users/me/.claude", "", "~/.claude"},
		{"/private/tmp/claude-501/scratchpad/coldstart/work", "", "temporary folder/…/coldstart/work"},
		{"/Users/me/notes", "Design notes", "~/notes"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			s := service.Status{Repositories: []service.StatusRepository{{
				Repository: tc.path, Kind: service.RepositoryDirectory,
				Workspaces: []service.StatusWorkspace{{Kind: "local", Lobby: true, Path: tc.path, Title: tc.title,
					Agents: []service.StatusAgent{{Handle: "a", Kind: "session", Status: "unverifiable"}}}},
			}}}
			p := present(plugins, s, taskFactsOf(s), nil, 0, true, time.Now())
			if len(p.Other) != 1 || p.Other[0].Place != tc.want {
				t.Fatalf("Other = %+v, want place %q", p.Other, tc.want)
			}
		})
	}
}

func TestPresentationNotChecked(t *testing.T) {
	defer usePlaces(t, "/Users/me")()
	short := "The roster has more than 500 agents. This list shows only the 500 newest."
	claude := `Cuejack cannot list the claude sessions in /srv/claude. dial unix /srv/claude/s.sock: connect: connection refused`
	s := service.Status{Repositories: []service.StatusRepository{}, NotCovered: []string{ownerviewtest.CodexNotCovered, short, claude},
		Unlisted: []service.StatusUnlisted{codexUnlisted, {Line: 2, Handles: []string{"cc-1"}, Harness: "claude", Places: []string{"/srv/claude", "/srv/b"}, MorePlaces: 2}}}
	got := present(plugins, s, taskFactsOf(s), nil, 0, true, time.Now()).NotChecked
	want := []NotCheckedPresentation{
		{Summary: "Codex sessions at ~/.codex", Reason: "the shared Codex app-server did not answer", Text: ownerviewtest.CodexNotCovered},
		{Summary: "The roster has more than 500 agents.", Text: short},
		{Summary: "Claude Code sessions at /srv/claude, /srv/b and 2 more", Text: claude},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("notChecked = %#v\nwant %#v", got, want)
	}
	if got := present(plugins, service.Status{}, taskFacts{}, nil, 0, true, time.Now()).NotChecked; got == nil || len(got) != 0 {
		t.Fatalf("no notCovered must give an empty list, got %#v", got)
	}
}

func TestPresentationNotCheckedOnlyWhenItMatters(t *testing.T) {
	defer usePlaces(t, "/Users/me")()
	claude := `Cuejack cannot list the claude sessions in /srv/claude. connection refused`
	short := "More approvals wait. This snapshot shows the first 100."
	codex := codexUnlisted
	codex.Handles = []string{}
	s := service.Status{NotCovered: []string{ownerviewtest.CodexNotCovered, claude, short},
		Unlisted: []service.StatusUnlisted{codex, {Line: 1, Handles: []string{"cc-1"}, Harness: "claude", Places: []string{"/srv/claude"}}}}
	var texts []string
	for _, n := range present(plugins, s, taskFactsOf(s), nil, 0, true, time.Now()).NotChecked {
		texts = append(texts, n.Text)
	}
	if !reflect.DeepEqual(texts, []string{claude, short}) {
		t.Fatalf("%q", texts)
	}
	s.Unlisted = nil
	if got := present(plugins, s, taskFactsOf(s), nil, 0, true, time.Now()).NotChecked; len(got) != 3 {
		t.Fatalf("without the link every text shows: %#v", got)
	}
}

func TestPresentationShowsTheCurrentStep(t *testing.T) {
	working := service.StatusTask{TaskID: "t1", State: "working", Activity: &service.StatusLine{At: "2026-10-19T10:00:00Z", Text: "message: hi"}}
	agent := func(handle, status, step string) service.StatusAgent {
		return service.StatusAgent{Handle: handle, RecordedName: task.RecordedName{Name: handle}, Kind: "executor", Status: status, Step: step, Tasks: []service.StatusTask{working}}
	}
	s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Kind: service.WorkspaceLocal, Path: "/p",
		Agents: []service.StatusAgent{agent("a", "working", "Read status.go"), agent("b", "working", ""), agent("c", "idle", "Read x")}}}}}}
	got := map[string]string{}
	for _, a := range present(plugins, s, taskFactsOf(s), nil, 3, true, time.Now()).Repositories[0].Workspaces[0].Agents {
		got[a.Handle] = a.Activity
	}
	if got["a"] != "Read status.go" || got["b"] != "Writing a response" || got["c"] != "" {
		t.Fatal(got)
	}
}

// The No directory group comes after every repository in any incoming order;
// a row of the "" repository that has a path stays a group of its own.
func TestPresentationOtherSection(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339)
	s := service.Status{Repositories: []service.StatusRepository{
		{Repository: "/a/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/a", Branch: "dev", Agents: []service.StatusAgent{
			{Handle: "a", Kind: "session", Status: "idle"},
			{Handle: "u", RecordedName: task.RecordedName{Name: "Lost", Source: "user"}, Kind: "session", Status: "unverifiable", Why: "No waiter. It may still run."},
			{Handle: "e", RecordedName: task.RecordedName{Name: "Ended", Source: "user"}, Kind: "session", Status: "unverifiable", LastActive: old},
		}}}},
		{Repository: "", Workspaces: []service.StatusWorkspace{
			{Kind: "local", Agents: []service.StatusAgent{
				{Handle: "claude-desktop-1", Harness: "claude", Kind: "session", Status: "idle"},
				{Handle: "codex-cli-1", Harness: "codex", Kind: "session", Status: "unverifiable"},
				{Handle: "web-generic-1", Kind: "joined", Status: "unverifiable"},
				{Handle: "impl-1", Profile: "impl", Kind: "executor", Status: "idle"},
			}},
			{Kind: "local", Path: "/old/place", Agents: []service.StatusAgent{{Handle: "p", Kind: "executor", Status: "idle"}}},
		}},
		{Repository: "/b", Kind: service.RepositoryDirectory, Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/b", Agents: []service.StatusAgent{{Handle: "b", Kind: "session", Status: "idle"}}}}},
	}, NotCovered: []string{"Machine studio did not answer yet, so its sessions are not listed."}}
	p := Shape(plugins, s).Presentation
	var names []string
	for _, r := range p.Repositories {
		names = append(names, r.Name)
	}
	if len(names) != 4 || names[0] != "a" || names[1] != "place" || names[3] != "No directory" || !p.Repositories[3].NoDirectory {
		t.Fatalf("order: %q", names)
	}
	var got []string
	for _, o := range p.Other {
		got = append(got, strings.Join([]string{o.Tag, o.Handle, o.Place, o.Detail}, "|"))
	}
	want := []string{
		"lobby|claude-desktop-1||", "lobby|codex-cli-1||", "lobby|web-generic-1||", "lobby|impl-1||",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Lobby: %v", got)
	}
	if len(p.NotChecked) != 1 || p.NotChecked[0].Text != s.NotCovered[0] {
		t.Fatal("lost footnote", p.NotChecked)
	}

	// The tree keeps every agent, marked with its tag, so a surface shows
	// each one once.
	tags := map[string]string{}
	for _, r := range p.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				tags[a.Handle] = a.Other
			}
		}
	}
	if tags["a"] != "" || tags["b"] != "" || tags["p"] != "" || tags["u"] != "" || tags["e"] != "" || tags["impl-1"] != "lobby" {
		t.Fatalf("tags: %v", tags)
	}
}

func TestPresentationLoadAndBackgroundRows(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339)
	s := service.Status{Repositories: []service.StatusRepository{
		{Repository: "/a/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/a", Agents: []service.StatusAgent{
			{Handle: "codex-load-1", RecordedName: task.RecordedName{Name: "Codex session"}, Harness: "codex", Kind: "session", Status: "unverifiable", Unbound: true, LastSeen: old,
				Why: "Cuejack learns this Codex session's thread at its next turn. Until then it cannot receive messages."},
			{Handle: "codex-cli-1", Harness: "codex", Kind: "session", Status: "idle", Background: true},
			{Handle: "codex-cli-2", Harness: "codex", Kind: "session", Status: "idle"},
		}}}},
	}}
	p := Shape(plugins, s).Presentation
	if len(p.Other) != 0 {
		t.Fatalf("other: %+v", p.Other)
	}
	got := map[string]AgentPresentation{}
	for _, a := range p.Repositories[0].Workspaces[0].Agents {
		got[a.Handle] = a
	}
	if a := got["codex-load-1"]; a.Tag != "" || !a.Inert || a.Other != "" || a.Unheard != nil || a.Folded || a.Glow != "calm" {
		t.Fatalf("load row: %+v", a)
	}
	if a := got["codex-cli-1"]; a.Tag != TagBackground || a.Inert || a.Other != "" {
		t.Fatalf("background row: %+v", a)
	}
	if a := got["codex-cli-2"]; a.Tag != "" || a.Inert {
		t.Fatalf("front row: %+v", a)
	}
}

// A load whose child named no cwd.
func TestPresentationUnplacedLoadStaysInert(t *testing.T) {
	why := "Cuejack learns this Codex session's thread at its next turn. Until then it cannot receive messages."
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "", Workspaces: []service.StatusWorkspace{{Kind: "local", Agents: []service.StatusAgent{
		{Handle: "codex-load-1", RecordedName: task.RecordedName{Name: "Codex session"}, Harness: "codex", Kind: "session", Status: "unverifiable", Unbound: true, Why: why},
	}}}}}}
	p := Shape(plugins, s).Presentation
	if len(p.Other) != 1 || p.Other[0].Tag != "lobby" || p.Other[0].Handle != "codex-load-1" || p.Other[0].Detail != why {
		t.Fatalf("other: %+v", p.Other)
	}
	a := p.Repositories[0].Workspaces[0].Agents[0]
	if !a.Inert || a.Tag != "" || a.Other != "lobby" {
		t.Fatalf("%+v", a)
	}
}

// A dimmed executor is asleep too.
func TestPresentationAsleepExecutor(t *testing.T) {
	s := service.Status{Repositories: []service.StatusRepository{
		{Repository: "/a/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/a", Agents: []service.StatusAgent{
			{Handle: "fake-1", Harness: "claude", Kind: "executor", Status: "idle", ContextID: "ctx_1", Cwd: "/a", Asleep: true},
			{Handle: "fake-2", Harness: "claude", Kind: "executor", Status: "idle", ContextID: "ctx_2", Cwd: "/a", Asleep: true, LastActive: time.Now().Add(-72 * time.Hour).UTC().Format(time.RFC3339)},
			{Handle: "fake-3", Harness: "claude", Kind: "executor", Status: "working", ContextID: "ctx_3", Cwd: "/a", Asleep: true},
			{Handle: "fake-4", Harness: "claude", Kind: "executor", Status: "idle", ContextID: "ctx_4", Cwd: "/a", Awake: &host.AwakeReason{Kind: host.AwakeBackground, Count: 1}},
			{Handle: "fake-5", Harness: "codex", Kind: "executor", Status: "idle", ContextID: "ctx_5", Cwd: "/a", Awake: &host.AwakeReason{Kind: host.AwakeHarness}},
		}}}},
	}}
	p := Shape(plugins, s).Presentation
	agents := p.Repositories[0].Workspaces[0].Agents
	if len(p.Other) != 0 || len(agents) != 5 {
		t.Fatalf("rows: %+v other %+v", agents, p.Other)
	}
	// An idle row held awake says why in its state's words and keeps the idle
	// glow.
	if agents[3].Glow != "idle" {
		t.Fatalf("awake row glow = %q", agents[3].Glow)
	}
	for i, want := range []string{"asleep", "asleep", "working", "idle · awake: 1 background process", "idle"} {
		a := agents[i]
		if a.Tag != "" || a.Inert || a.NeedsYou || a.DisplayState != want {
			t.Fatalf("row %d: %+v", i, a)
		}
	}
	if !agents[1].Dim {
		t.Fatalf("an asleep row idle three days stays dimmed: %+v", agents[1])
	}
}

func TestPresentationGlow(t *testing.T) {
	old := time.Now().Add(-72 * time.Hour).UTC().Format(time.RFC3339)
	agents := []service.StatusAgent{
		{Handle: "idle", Kind: "executor", Status: "idle", ContextID: "c1", Cwd: "/a"},
		{Handle: "work", Kind: "executor", Status: "working", ContextID: "c2", Cwd: "/a"},
		{Handle: "wait", Kind: "session", Status: "waiting-on-user", Cwd: "/a"},
		{Handle: "queue", Kind: "executor", Status: "idle", ContextID: "c3", Cwd: "/a", Tasks: []service.StatusTask{{TaskID: "t", State: "submitted"}}},
		{Handle: "sleep", Kind: "executor", Status: "idle", ContextID: "c4", Cwd: "/a", Asleep: true},
		{Handle: "old", Kind: "executor", Status: "idle", ContextID: "c5", Cwd: "/a", LastActive: old},
		{Handle: "closed", Kind: "executor", Status: "idle", ContextID: "c6", Cwd: "/a", Closed: true},
		{Handle: "unknown", Kind: "executor", Status: "unverifiable", ContextID: "c7", Cwd: "/a"},
		// A load before its session is calm, not none.
		{Handle: "load", Kind: "session", Harness: "codex", Status: "unverifiable", Cwd: "/a", Unbound: true},
		{Handle: "gone-load", Kind: "session", Harness: "codex", Status: "gone", Cwd: "/a", Unbound: true},
	}
	want := map[string]string{"idle": "idle", "work": "working", "wait": "needs-you", "queue": "calm", "sleep": "none", "old": "off", "closed": "off", "unknown": "none", "load": "calm", "gone-load": "off"}
	s := service.Status{Repositories: []service.StatusRepository{
		{Repository: "/a/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/a", Agents: agents}}},
	}}
	got := map[string]string{}
	for _, w := range Shape(plugins, s).Presentation.Repositories[0].Workspaces {
		for _, a := range w.Agents {
			got[a.Handle] = a.Glow
		}
	}
	for h, g := range want {
		if got[h] != g {
			t.Errorf("%s: glow %q, want %q (all %v)", h, got[h], g, got)
		}
	}
}

func TestPresentationConnectedSection(t *testing.T) {
	now := time.Date(2026, 10, 29, 15, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "", Workspaces: []service.StatusWorkspace{{Kind: "local", Agents: []service.StatusAgent{
		{Handle: "gpt", RecordedName: task.RecordedName{Name: "ChatGPT", Source: "user"}, Kind: "joined", Status: "connected", LastSeen: at(10 * time.Second)},
		{Handle: "grok", RecordedName: task.RecordedName{Name: "Grok Bot", Source: "user"}, Kind: "joined", Status: "connected", LastSeen: at(20 * time.Hour)},
		{Handle: "web-generic-1", Kind: "joined", Status: "unverifiable"},
	}}}}, {Repository: "/w/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/w", Agents: []service.StatusAgent{
		// Its work is that of the executors it delegated.
		{Handle: "exec-1", Kind: "executor", Status: "working", Originator: "gpt", Tasks: []service.StatusTask{{TaskID: "t1", State: "working", CreatedAt: at(2 * time.Minute)}}},
		{Handle: "exec-0", Kind: "executor", Status: "idle", Originator: "gpt", Tasks: []service.StatusTask{{TaskID: "t0", State: "completed", CreatedAt: at(time.Hour)}}},
		{Handle: "exec-grok", Kind: "executor", Status: "idle", Originator: "grok", Tasks: []service.StatusTask{{TaskID: "t2", State: "completed", CreatedAt: at(3 * time.Hour)}}},
	}}}}}, ConnectedHidden: 2}
	p := ShapeAt(plugins, s, true, now).Presentation
	if p.ConnectedHidden != 2 {
		t.Fatal("the hidden count (menubar.R65):", p.ConnectedHidden)
	}
	var got []string
	for _, c := range p.Connected {
		got = append(got, strings.Join([]string{c.Handle, c.Label, c.Line, c.Glow}, "|"))
	}
	want := []string{"gpt|ChatGPT|2 min ago|working", "grok|Grok Bot|yesterday|idle"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("connected:\n%s", strings.Join(got, "\n"))
	}
	if len(p.Other) != 1 || p.Other[0].Handle != "web-generic-1" {
		t.Fatalf("other: %+v", p.Other)
	}
	for _, a := range p.Repositories[1].Workspaces[0].Agents {
		if (a.Status == "connected") != (a.Other == TagConnected) {
			t.Fatalf("tree mark: %+v", a)
		}
	}
	if p := ShapeAt(plugins, service.Status{}, true, now).Presentation; p.Connected == nil || len(p.Connected) != 0 {
		t.Fatalf("no connected agent: %#v", p.Connected)
	}
	for _, c := range []struct {
		ago  time.Duration
		want string
	}{{30 * time.Second, "just now"}, {5 * time.Minute, "5 min ago"}, {3 * time.Hour, "3 h ago"}, {16 * time.Hour, "yesterday"}, {40 * time.Hour, "2 days ago"}} {
		if got := WhenLabel(at(c.ago), now); got != c.want {
			t.Errorf("%v ago: %q, want %q", c.ago, got, c.want)
		}
	}
}

func TestStoppedPresentation(t *testing.T) {
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/repo", Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/repo", Agents: []service.StatusAgent{
		{Handle: "stopped", RecordedName: task.RecordedName{Name: "My conversation"}, Kind: "session", Status: "stopped", Why: service.StoppedReason, Tasks: []service.StatusTask{{TaskID: "open", State: "input-required", Reason: "no-report"}}},
		{Handle: "live", Kind: "session", Status: "idle"},
	}}}}}}
	m := Shape(plugins, s)
	w := m.Presentation.Repositories[0].Workspaces[0]
	a := w.Agents[0]
	if a.Handle != "stopped" || a.Label != "My conversation" || a.DisplayState != "stopped" || !a.Dim || a.Inert || a.NeedsYou || a.Glow != "off" || a.Other != "" || a.Activity != "" {
		t.Fatalf("%+v", a)
	}
	if m.Agents != 1 || w.Count != "1 agent" {
		t.Fatal(m.Agents, w.Count)
	}
}

// The presentation decides "canceled" once: chain links and swarm members
// in state canceled, each once, and only on a complete read.
func TestPresentationListsCanceledTasks(t *testing.T) {
	ws := service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: "w", Name: "w", Path: "/r/w",
		Chain: []service.StatusLink{{TaskID: "c", State: "canceled"}, {TaskID: "k", State: "working"}},
		Swarms: []service.StatusSwarm{{TaskID: "p", SwarmRoster: service.SwarmRoster{Members: []service.SwarmMember{
			{TaskID: "m1", State: task.Canceled}, {TaskID: "m2", State: "working"}, {TaskID: "c", State: task.Canceled}}}}}}
	s := service.Status{Complete: true, Repositories: []service.StatusRepository{{Repository: "/r", Workspaces: []service.StatusWorkspace{ws}}}}
	if got := present(plugins, s, taskFactsOf(s), nil, 0, true, readNow).Canceled; !slices.Equal(got, []string{"c", "m1"}) {
		t.Fatalf("canceled %v", got)
	}
	s.Complete = false
	if got := present(plugins, s, taskFactsOf(s), nil, 0, true, readNow).Canceled; got != nil {
		t.Fatalf("a cut read listed %v", got)
	}
}

// The presentation lists the failed tasks from a complete read's own
// states, wherever the read names them: chain links, swarm members and
// agents' tasks, each once, with the verdict of whichever place has one.
func TestPresentationListsFailedTasks(t *testing.T) {
	ws := service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: "w", Name: "w", Path: "/r/w",
		Chain:  []service.StatusLink{{TaskID: "f", State: "failed"}, {TaskID: "n", State: "failed", Verdict: "NOGO"}, {TaskID: "k", State: "working"}, {TaskID: "c", State: "canceled"}},
		Agents: []service.StatusAgent{{Kind: "executor", Handle: "codex-exec-1a2b3c", Harness: "codex", Tasks: []service.StatusTask{{TaskID: "m1", State: "failed", Verdict: "NOGO"}, {TaskID: "f", State: "failed"}, {TaskID: "past", State: "failed"}, {TaskID: "gone", State: "canceled"}}}},
		Swarms: []service.StatusSwarm{{TaskID: "p", SwarmRoster: service.SwarmRoster{Members: []service.SwarmMember{{TaskID: "m1", State: task.Failed}, {TaskID: "m2", State: task.Completed}, {TaskID: "f", State: task.Failed}}}}}}
	s := service.Status{Complete: true, Repositories: []service.StatusRepository{{Repository: "/r", Workspaces: []service.StatusWorkspace{ws}}}}
	p := ShapeAt(plugins, s, true, readNow).Presentation
	if want := []FailedTask{{"f", ""}, {"n", "NOGO"}, {"m1", "NOGO"}, {"past", ""}}; !slices.Equal(p.Failed, want) || !slices.Equal(p.Canceled, []string{"c", "gone"}) {
		t.Fatalf("failed %v, want %v; canceled %v", p.Failed, want, p.Canceled)
	}
	s.Complete = false
	if p := ShapeAt(plugins, s, true, readNow).Presentation; p.Failed != nil || p.Canceled != nil {
		t.Fatalf("a cut read listed %v and %v", p.Failed, p.Canceled)
	}
}

// readNow is when the reads of these tests were made.
var readNow = time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
