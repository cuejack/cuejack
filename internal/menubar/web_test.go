package menubar

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/awake"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/limitsview"
	"github.com/cuejack/cuejack/internal/limitsview/limitstest"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/ownerview/ownerviewtest"
	"github.com/cuejack/cuejack/internal/task"

	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// webNode returns the node that runs a page script of web/. The scripts read
// web/ (the page and themselves), so the test reads it first and Go's test
// cache sees a change of it.
func webNode(t *testing.T) string {
	t.Helper()
	testenv.ChildInputs(t, "web")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("the page scripts need Node.js")
	}
	return node
}

// nodeCommand runs a page script with node and no inherited environment
// (testenv.ChildEnv): the scripts read none, and an inherited variable
// such as NODE_OPTIONS is an input the test cache never sees.
func nodeCommand(node string, args ...string) *exec.Cmd {
	cmd := exec.Command(node, args...)
	cmd.Env = testenv.ChildEnv()
	return cmd
}

func TestWebDraftsFocusAndCheckedSurvivePolls(t *testing.T) {
	node := webNode(t)
	output, err := nodeCommand(node, "web/drafts.test.cjs").CombinedOutput()
	if err != nil {
		t.Fatalf("embedded-page regression: %v\n%s", err, output)
	}
}

func TestWebSamePathWorkspacesAndIdleSession(t *testing.T) {
	node := webNode(t)
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/repo/.git", Workspaces: []service.StatusWorkspace{
		{ID: "wsp_one", Kind: "directory", Title: "First directory", Path: "/repo", Agents: []service.StatusAgent{{Handle: "first", RecordedName: task.RecordedName{Name: "First agent"}, Status: "idle"}}},
		{ID: "wsp_two", Kind: "directory", Title: "Second directory", Path: "/repo", Agents: []service.StatusAgent{{Handle: "second", RecordedName: task.RecordedName{Name: "Second agent"}, Status: "idle"}}},
		{Kind: "local", Path: "/repo", Agents: []service.StatusAgent{{Handle: "local", RecordedName: task.RecordedName{Name: "Local agent"}, Status: "idle"}}},
	}}}}
	// Two Codex accounts: each card names its account.
	reading := func(account string, used int) service.Reading {
		return service.Reading{Provider: "codex", Account: account, Source: "app-server", ObservedAt: "2026-11-14T15:29:00Z",
			Windows: []harness.UsageWindow{{ID: "weekly", Label: "week", WindowMinutes: 10080, UsedPercent: used, ResetsAt: "2026-11-18T06:00:00Z"}}}
	}
	parts := []service.ReadingsPart{{Machine: service.UsageMachine{ID: "m", Name: "Mac", State: service.UsageAnswered},
		Readings: &service.Readings{Readings: []service.Reading{reading("/tmp/work-codex", 17), reading("/tmp/personal-codex", 91)}, Reached: []service.Reached{}}}}
	m := Shape(plugins, s)
	limits := shapeLimits(plugins, limitsview.Shape(parts, 1, limitstest.Now, &limitstest.Reader{Names: plugins}), limitstest.Now)
	m.Limits = &limits
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []string{"workspace", "accounts"} {
		t.Run(test, func(t *testing.T) {
			out, err := nodeCommand(node, "web/review-regressions.cjs", path, test).CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		})
	}
}

func TestWebWorkspaceTreeDisclosure(t *testing.T) {
	node := webNode(t)
	output, err := nodeCommand(node, "web/workspace-tree.test.cjs").CombinedOutput()
	if err != nil {
		t.Fatalf("workspace tree regression: %v\n%s", err, output)
	}
}

func TestWebIdleSessionsSharePresentation(t *testing.T) {
	node := webNode(t)
	s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{
		ID: "wsp_idle", Kind: "directory", Path: "/repo", Agents: []service.StatusAgent{
			{Handle: "codex-idle", RecordedName: task.RecordedName{Name: "Codex session"}, Harness: "codex", Kind: "session", Status: "idle"},
			{Handle: "claude-idle", RecordedName: task.RecordedName{Name: "Claude session"}, Harness: "claude", Kind: "session", Status: "idle"},
		},
	}}}}}
	raw, err := json.Marshal(Shape(plugins, s))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "idle").CombinedOutput(); err != nil {
		t.Fatalf("idle session presentation: %v\n%s", err, out)
	}
}

func TestWebApprovalNeedShowsDetail(t *testing.T) {
	node := webNode(t)
	s := service.Status{Approvals: []service.StatusApproval{{ID: "apr_1", TaskID: "task_1", Summary: "Run command", Detail: "command: go test ./acme/...",
		Escalated: true, Options: []service.StatusOption{{ID: "once", Name: "Allow once", Kind: "allow_once"}}}}}
	raw, err := json.Marshal(Shape(plugins, s))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "need").CombinedOutput(); err != nil {
		t.Fatalf("approval need: %v\n%s", err, out)
	}
}

func TestWebShowsTheLauncher(t *testing.T) {
	node := webNode(t)
	s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{
		ID: "wsp_launcher", Kind: "directory", Path: "/repo", Agents: []service.StatusAgent{
			{Handle: "claude-paseo", RecordedName: task.RecordedName{Name: "Claude session"}, Harness: "claude", Kind: "session", Status: "idle", Launcher: "Paseo"},
			{Handle: "codex-idle", RecordedName: task.RecordedName{Name: "Codex session"}, Harness: "codex", Kind: "session", Status: "idle"},
		},
	}}}}}
	raw, err := json.Marshal(Shape(plugins, s))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "launcher").CombinedOutput(); err != nil {
		t.Fatalf("launcher presentation: %v\n%s", err, out)
	}
}

func TestWebDormantSessions(t *testing.T) {
	node := webNode(t)
	s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{
		ID: "wsp_dormant", Kind: "directory", Path: "/repo", Agents: []service.StatusAgent{
			{Handle: "dormant", RecordedName: task.RecordedName{Name: "Dormant session"}, Kind: "session", Status: "unverifiable", Dormant: true},
			{Handle: "open", RecordedName: task.RecordedName{Name: "Dormant with work"}, Kind: "session", Status: "unverifiable", Dormant: true, OpenTasks: 1},
			{Handle: "unknown", RecordedName: task.RecordedName{Name: "Unreadable session"}, Kind: "session", Status: "unverifiable"},
			{Handle: "claude", RecordedName: task.RecordedName{Name: "Claude session"}, Kind: "session", Harness: "claude", Status: "idle"},
		},
	}}}}}
	write := func(name string) string {
		t.Helper()
		raw, err := json.Marshal(Shape(plugins, s))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	before := write("dormant.json")
	s.Repositories[0].Workspaces[0].Agents[0].Dormant = false
	s.Repositories[0].Workspaces[0].Agents[0].Status = "idle"
	after := write("resumed.json")
	if out, err := nodeCommand(node, "web/review-regressions.cjs", before, "dormant", after).CombinedOutput(); err != nil {
		t.Fatalf("dormant presentation: %v\n%s", err, out)
	}
}

func TestWebRestyledRows(t *testing.T) {
	node := webNode(t)
	old := time.Now().Add(-73 * time.Hour).UTC().Format(time.RFC3339)
	s := service.Status{Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{
		ID: "wsp_rows", Kind: "directory", Path: "/repo", Agents: []service.StatusAgent{
			{Handle: "diary", RecordedName: task.RecordedName{Name: "Diary helper", Source: "user"}, Harness: "claude", Kind: "session", Status: "idle", LastActive: old},
			{Handle: "worker", RecordedName: task.RecordedName{Name: "Worker", Source: "task"}, Harness: "codex", Kind: "executor", Status: "working",
				Tasks: []service.StatusTask{{TaskID: "task_w", State: "working", Activity: &service.StatusLine{At: old, Text: "tool: make test"}}}},
			{Handle: "other", RecordedName: task.RecordedName{Name: "Other harness", Source: "user"}, Harness: "gemini", Kind: "session", Status: "idle"},
			{Handle: "bare", RecordedName: task.RecordedName{Name: "bare agent", Source: "user"}, Kind: "session", Status: "idle"},
		},
	}}}}}
	write := func(name string, m Model) string {
		t.Helper()
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	m := Shape(plugins, s)
	without := write("without.json", m)
	s.Repositories[0].Workspaces[0].Agents[0].Launcher = "Paseo"
	m = Shape(plugins, s)
	m.DirectAddress = DirectAddress(service.Settings{OwnerWebPort: 8765, OwnerWebHosts: []string{"mac.example.ts.net"}})
	with := write("with.json", m)
	if out, err := nodeCommand(node, "web/review-regressions.cjs", without, "rows", with).CombinedOutput(); err != nil {
		t.Fatalf("restyled rows: %v\n%s", err, out)
	}
}

func TestWebMarkAndNoMarkupInsertion(t *testing.T) {
	page, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	asset, err := os.ReadFile("../../assets/brand/menubar-working.svg")
	if err != nil {
		t.Fatal(err)
	}
	d := regexp.MustCompile(`d="([^"]+)"`).FindSubmatch(asset)
	if d == nil {
		t.Fatal("the brand asset has no path")
	}
	// The card mark is the app icon's: the master's card is white with
	// a thin border edge on light surfaces, its star is filled with the
	// brand token.
	card, star, ok := strings.Cut(string(d[1]), " Z M")
	if !ok {
		t.Fatal("the brand asset's path is not a card and a star")
	}
	mark := `<path class="mark-card" fill="#ffffff" d="` + card + ` Z"/><path fill="var(--brand)" d="M` + star + `"/>`
	if !strings.Contains(string(page), mark) {
		t.Fatal("the header mark differs from assets/brand/menubar-working.svg")
	}
	if !strings.Contains(string(page), `@media(prefers-color-scheme:light){.mark-card{stroke:var(--border);`) {
		t.Fatal("the white card has no border edge on light surfaces")
	}
	for _, sink := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "DOMParser", "document.write", "createContextualFragment", "srcdoc"} {
		if strings.Contains(string(page), sink) {
			t.Errorf("the page uses %s", sink)
		}
	}
}

// main is the containing block of the absolute elements inside it, so none of
// them makes the page itself scroll. render.cjs checks the layout.
func TestWebMainContainsItsAbsoluteContent(t *testing.T) {
	page, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	rule := regexp.MustCompile(`(?m)^main\{([^}]*)\}`).FindSubmatch(page)
	if rule == nil || !regexp.MustCompile(`(^|;)position:(relative|absolute|sticky)(;|$)`).Match(rule[1]) {
		t.Fatal("main is not positioned; an absolute element inside it can make the page scroll")
	}
}

// Settings shows the configurations `cuejack integrate mcp --print` prints.
func TestWebMCPConfigurationMatchesTheCLI(t *testing.T) {
	node := webNode(t)
	m := Shape(plugins, service.Status{})
	m.MCP = MCPSection{Note: mcp.ClientNote(plugins), Clients: mcp.ClientConfigs(plugins, "/Users/me/.local/bin/cuejack", "/tmp/state")}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	// The native answers come from the bridge code itself, with a fake
	// pasteboard that accepts or refuses the write.
	yes := CopyAnswer(Action{Action: "copy", Text: "x"}, &fakePasteboard{ok: true})
	no := CopyAnswer(Action{Action: "copy", Text: "x"}, &fakePasteboard{})
	out, err := nodeCommand(node, "web/mcp-config.test.cjs", path, yes, no).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// Each message the page posted decodes as a copy of exactly the shown
	// text, and the pasteboard receives that text.
	var posted []string
	for _, line := range strings.Split(string(out), "\n") {
		if raw, ok := strings.CutPrefix(line, "POSTED "); ok {
			posted = append(posted, raw)
		}
	}
	if len(posted) != len(m.MCP.Clients) {
		t.Fatalf("posted %d copy messages\n%s", len(posted), out)
	}
	for i, raw := range posted {
		a, err := DecodeAction([]byte(raw))
		if err != nil {
			t.Fatal(raw, err)
		}
		board := &fakePasteboard{ok: true}
		if answer := CopyAnswer(a, board); answer != yes || board.text != m.MCP.Clients[i].Text {
			t.Fatalf("%s: %q %q", m.MCP.Clients[i].Client, answer, board.text)
		}
	}
}

type fakePasteboard struct {
	ok   bool
	text string
}

func (p *fakePasteboard) WriteText(s string) bool { p.text = s; return p.ok }

// longSentence is the daemon's single-sentence notCovered text
// (service/agents.go), wider than the popover.
const longSentence = `Cuejack cannot add the codex session "00000000-0000-7000-8000-000000000001" to the roster.`

func TestWebTidyWorkspaces(t *testing.T) {
	node := webNode(t)
	t.Setenv("HOME", "/Users/me")
	old := time.Now().Add(-5 * 24 * time.Hour).UTC().Format(time.RFC3339)
	tmp := "/private/var/folders/jk/abc/T"
	s := service.Status{Repositories: []service.StatusRepository{{Repository: tmp, Kind: service.RepositoryDirectory, Workspaces: []service.StatusWorkspace{{
		Kind: "local", Path: tmp, Agents: []service.StatusAgent{
			{Handle: "old", RecordedName: task.RecordedName{Name: "Old thread", Source: "user"}, Harness: "codex", Kind: "session", Status: "unverifiable", LastActive: old},
			{Handle: "unknown", RecordedName: task.RecordedName{Name: "Unknown time", Source: "user"}, Harness: "claude", Kind: "session", Status: "unverifiable"},
			{Handle: "live", RecordedName: task.RecordedName{Name: "Live session", Source: "user"}, Harness: "claude", Kind: "session", Status: "idle"},
		},
	}}}}, NotCovered: []string{ownerviewtest.CodexNotCovered, "Machine studio did not answer yet, so its sessions are not listed.", longSentence}}
	raw, err := json.Marshal(Shape(plugins, s))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tidy.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "tidy").CombinedOutput(); err != nil {
		t.Fatalf("tidy workspaces: %v\n%s", err, out)
	}
}

func TestWebOtherSection(t *testing.T) {
	node := webNode(t)
	s := service.Status{Repositories: []service.StatusRepository{
		{Repository: "", Workspaces: []service.StatusWorkspace{{Kind: "local", Agents: []service.StatusAgent{
			{Handle: "desk", RecordedName: task.RecordedName{Name: "Desktop chat", Source: "user"}, Harness: "claude", Kind: "session", Status: "idle"},
		}}}},
		{Repository: "/r/cuejack/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/r/cuejack", Agents: []service.StatusAgent{
			{Handle: "c", RecordedName: task.RecordedName{Name: "Here", Source: "user"}, Harness: "codex", Kind: "session", Status: "idle"},
			{Handle: "u", RecordedName: task.RecordedName{Name: "Lost", Source: "user"}, Harness: "codex", Kind: "session", Status: "unverifiable", Why: "Not loaded."},
		}}}},
	}, NotCovered: []string{"Machine studio did not answer yet, so its sessions are not listed."}}
	raw, err := json.Marshal(Shape(plugins, s))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "other.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "other").CombinedOutput(); err != nil {
		t.Fatalf("other: %v\n%s", err, out)
	}
}

func TestWebRelayKeyNeed(t *testing.T) {
	node := webNode(t)
	s := service.Status{RelayKeys: []service.RelayKeyRequest{{ID: "rk_1", DeviceID: "dev_1", Name: "phone", Key: strings.Repeat("ab", 32),
		Fingerprint: "0123456789abcdef", CreatedAt: "2026-10-19T00:00:00Z"}}}
	raw, err := json.Marshal(Shape(plugins, s))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "relay-key").CombinedOutput(); err != nil {
		t.Fatalf("relay key need: %v\n%s", err, out)
	}
}

func TestWebPairingView(t *testing.T) {
	node := webNode(t)
	m := Shape(plugins, service.Status{})
	m.Pairing = NewPairingView(service.Enrollment{Name: "phone", Code: "ABCDE-FGHIJ-KLMNO-PQRST-UVWXY-Z",
		ExpiresAt: "2026-10-19T10:10:00Z", Pairing: "cjp2." + strings.Repeat("x", 400), Relay: "relay.example.dev"})
	if len(m.Pairing.QR) == 0 {
		t.Fatal("no QR code")
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "pairing").CombinedOutput(); err != nil {
		t.Fatalf("pairing view: %v\n%s", err, out)
	}
}

func TestWebSettingsShowKeepAwake(t *testing.T) {
	node := webNode(t)
	m := Shape(plugins, service.Status{KeepAwake: &awake.View{Setting: awake.OnPower, State: awake.Holding}})
	m.Online = true
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "keepAwake").CombinedOutput(); err != nil {
		t.Fatalf("keep awake line: %v\n%s", err, out)
	}
}

func TestWebMenuBarMotionChoice(t *testing.T) {
	node := webNode(t)
	m := Shape(plugins, service.Status{})
	m.Online = true
	m.Settings.Revision = 4
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "menuBarMotion").CombinedOutput(); err != nil {
		t.Fatalf("menu bar motion: %v\n%s", err, out)
	}
}

func TestWebKeepActivity(t *testing.T) {
	node := webNode(t)
	m := Shape(plugins, service.Status{})
	m.Online = true
	m.Settings.Revision = 4
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "keepActivity").CombinedOutput(); err != nil {
		t.Fatalf("keep activity: %v\n%s", err, out)
	}
}

// The Tables section runs in the embedded page.
func TestWebTablesSection(t *testing.T) {
	node := webNode(t)
	now := time.Now()
	session := func(handle, status string) service.StatusAgent {
		return service.StatusAgent{Handle: handle, Kind: task.KindSession, Status: status, RecordedName: task.RecordedName{Name: handle + " label", Source: task.NameUser}}
	}
	s := service.Status{Tables: ownerviewtest.Tables(now), Repositories: []service.StatusRepository{{Repository: "/r/.git", Workspaces: []service.StatusWorkspace{{
		Kind: service.WorkspaceLocal, Path: "/r", Agents: []service.StatusAgent{session("orch", "working"), session("other", "idle"), session("gone", "unverifiable")}}}}}}
	m := shapeAt(plugins, service.Status{}, now)
	m.Presentation = shapeAt(plugins, s, now).Presentation
	m.Machines = []MachinePresentation{{Name: "Other Mac", MachineID: "m2", Reachable: true}}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "tables").CombinedOutput(); err != nil {
		t.Fatalf("tables section: %v\n%s", err, out)
	}
}

func TestHomeRowNickname(t *testing.T) {
	now := time.Now()
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339Nano) }
	work := func(id string) service.StatusTask {
		return service.StatusTask{TaskID: id, State: "working", CreatedAt: at(5 * time.Minute), UpdatedAt: at(time.Minute)}
	}
	st := service.Status{Repositories: []service.StatusRepository{{Repository: "/r/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{{
		Kind: service.WorkspaceWorktree, ID: "wsp_nick", Name: "nick", Path: "/r/nick", Branch: "cuejack/nick",
		Agents: []service.StatusAgent{
			{Handle: "worker-a1b2c3", Kind: task.KindExecutor, Harness: "claude", Profile: "worker", Status: "working",
				RecordedName: task.RecordedName{Name: "Fix the flakes", Source: task.NameTask}, Tasks: []service.StatusTask{work("task_exec")}},
			// A peer task's row is under its assignee, a session.
			{Handle: "codex-peer", Kind: task.KindSession, Harness: "codex", Status: "working", Tasks: []service.StatusTask{work("task_peer")}},
		}}}}}}
	m := shapeAt(plugins, st, now)
	rows := map[string]ownerview.TaskRow{}
	for _, r := range homeCards(t, m)["wsp_nick"].Rows {
		rows[r.TaskID] = r
	}
	nick := task.Nickname("worker-a1b2c3")
	if r := rows["task_exec"]; r.Nickname != nick || r.Role != "worker" {
		t.Fatalf("executor row %+v, want nickname %q", r, nick)
	}
	if r, ok := rows["task_peer"]; !ok || r.Nickname != "" {
		t.Fatalf("a row without an executor has no nickname: %+v", r)
	}
	node := webNode(t)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "nick.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "row-nickname", nick).CombinedOutput(); err != nil {
		t.Fatalf("row nickname: %v\n%s", err, out)
	}
}

// The actual page's task-page branch chain shows each asker's "Asked Nm ago"
// from its card row, though its link is open; an owner wait keeps its
// plain link.
func TestTaskPageChainShowsAsks(t *testing.T) {
	now := time.Now()
	m := shapeAt(plugins, ownerviewtest.AskChain(now), now)
	c := homeCards(t, m)["wsp_ask"]
	for _, l := range c.Chain {
		if (l.TaskID == "task_w" || l.TaskID == "task_i") && l.At != "" {
			t.Fatalf("an asker's link is open, with no age: %+v", l)
		}
	}
	node := webNode(t)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ask.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "ask-chain").CombinedOutput(); err != nil {
		t.Fatalf("ask chain: %v\n%s", err, out)
	}
}

func TestListSections(t *testing.T) {
	s := service.Status{Repositories: []service.StatusRepository{
		{Repository: "/repo/.git", Kind: "git", Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/repo", Agents: []service.StatusAgent{{Handle: "unknown", Status: "unverifiable", Kind: "session"}}}}},
		{Repository: "/chat", Kind: "directory", Workspaces: []service.StatusWorkspace{{Kind: "local", Lobby: true, Path: "/chat", Agents: []service.StatusAgent{
			{Handle: "old", Status: "idle", Kind: "session", LastSeen: "2026-11-01T01:00:00.99Z"},
			{Handle: "new", Status: "working", Kind: "session", DirectoryLabel: "Private chat · 2026-11-01", Tasks: []service.StatusTask{{UpdatedAt: "2026-11-01T01:00:01Z"}}},
			{Handle: "stop", Status: "stopped", Kind: "session"},
		}}}},
	}, NotCovered: []string{"Cannot read fixture. Run the fixture command."}}
	m := Shape(plugins, s)
	if len(m.Presentation.Other) != 3 || m.Presentation.Other[0].Handle != "new" || m.Presentation.Other[0].Place != "Private chat · 2026-11-01" {
		t.Fatal(m.Presentation.Other)
	}
	if m.Presentation.Repositories[0].Workspaces[0].Agents[0].Other != "" {
		t.Fatal("unknown git row left workspace")
	}
	if len(m.Presentation.NotChecked) != 1 {
		t.Fatal("lost footnote")
	}
	if m.Presentation.Repositories[1].Workspaces[0].Agents[2].Glow != "off" {
		t.Fatal("stopped glow")
	}
}

func TestWebDirectoryInGitRepository(t *testing.T) {
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/r/checkout/.git", Workspaces: []service.StatusWorkspace{
		{ID: "directory", Kind: "directory", Path: "/r/linked/subdir", Title: "Plain directory", Agents: []service.StatusAgent{{Handle: "directory-agent", RecordedName: task.RecordedName{Name: "Directory agent"}, Status: "idle"}}},
		{ID: "docs", Kind: "directory", Path: "/r/checkout/docs", Title: "Docs pass", InMain: "docs", Agents: []service.StatusAgent{{Handle: "docs-agent", RecordedName: task.RecordedName{Name: "Docs agent", Source: "owner"}, Status: "idle"}}},
		{ID: "worktree", Kind: "worktree", Name: "linked", Path: "/r/linked"},
		{ID: "main", Kind: "local", Path: "/r/checkout", Title: "checkout", Branch: "main", InMain: "."},
	}}}}
	m := Shape(plugins, s)
	node := webNode(t)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	out, err := nodeCommand(node, "web/review-regressions.cjs", path, "directory").CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
