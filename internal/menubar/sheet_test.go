package menubar

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/worktree"
)

// fakeScreen is the event thread's side: it keeps what it shows.
type fakeScreen struct {
	closed             bool
	sheets             []Sheet
	quits, permissions int
}

func (f *fakeScreen) IsOpen() bool          { return !f.closed }
func (f *fakeScreen) Show(s Sheet)          { f.sheets = append(f.sheets, s) }
func (f *fakeScreen) OpenURL(string) bool   { return true }
func (f *fakeScreen) Guide(string)          {}
func (f *fakeScreen) RequestNotifications() { f.permissions++ }
func (f *fakeScreen) Quit()                 { f.quits++ }
func (f *fakeScreen) Handoff()              {}

const photoScript = "set -eu\nFROM=\"$HOME/Pictures/2026\"\nTO=./public/img\nmkdir -p \"$TO\"\nfind \"$FROM\" -name '*.HEIC' -newer .last-import |\nwhile read -r f; do\n  name=$(basename \"$f\" .HEIC)\n  sips -s format jpeg -Z 2400 \"$f\" --out \"$TO/$name.jpg\"\ndone\nrm -f \"$TO\"/*.tmp\ntouch .last-import\ngit add \"$TO\" .last-import\ngit commit -m \"Add the photos of December\"\ngit push origin main"

// asked is an approval as the daemon gives it: the tool call is the host's
// summary, and the operation is only in the request, as the adapter sent it.
func asked(id, call string) service.Approval {
	options := `[{"optionId":"once","name":"Yes, for this turn","kind":"allow_once"},{"optionId":"always","name":"Cancel","kind":"allow_always"},{"optionId":"no","name":"No","kind":"reject_once"},{"optionId":"never","name":"No, and block it","kind":"reject_always"},{"optionId":"prefix","name":"Yes, and don't ask again for commands that start with 'npm install --save-dev vitest --registry https://registry.npmjs.org'","kind":"allow_always"},{"optionId":"new","name":"Cancel","kind":"allow_in_folder"}]`
	var ref acp.ToolCallRef
	if err := json.Unmarshal([]byte(call), &ref); err != nil {
		panic(err)
	}
	summary, _ := json.Marshal(host.ApprovalTool{ToolCallRef: ref, Detail: "a summary of 160 bytes"})
	return service.Approval{ID: id, TaskID: "t_1", State: "pending", ToolCall: summary, Options: json.RawMessage(options),
		Request: json.RawMessage(`{"sessionId":"s","toolCall":` + call + `,"options":` + options + `}`)}
}

func jsonOf(v any) string { b, _ := json.Marshal(v); return string(b) }

// The tool calls of the two adapters' permission requests, as their sources
// build them.
var (
	codexScript  = `{"toolCallId":"c1","kind":"execute","status":"pending","title":"Run command","rawInput":{"command":` + jsonText(photoScript) + `,"cwd":"/Users/owner/site"},"locations":[]}`
	claudeBash   = `{"toolCallId":"c1","name":"Bash","status":"pending","rawInput":{"command":"npm install --save-dev vitest","description":"Install the test runner","dangerouslyDisableSandbox":true},"title":"npm install --save-dev vitest","kind":"execute","content":[{"type":"content","content":{"type":"text","text":"Install the test runner"}}]}`
	claudeEdit   = `{"toolCallId":"c1","name":"Edit","status":"pending","rawInput":{"file_path":"/Users/owner/site/src/clock.ts","old_string":"const day = 24 * 60;\nreturn day;","new_string":"const day = 24 * 60 * 60;\nreturn day;","replace_all":true},"title":"Edit src/clock.ts","kind":"edit","content":[{"type":"diff","path":"/Users/owner/site/src/clock.ts","oldText":"const day = 24 * 60;\nreturn day;","newText":"const day = 24 * 60 * 60;\nreturn day;"}],"locations":[{"path":"/Users/owner/site/src/clock.ts"}]}`
	codexEdit    = `{"toolCallId":"c1","kind":"edit","status":"pending","title":"Edit files","locations":[{"path":"/Users/owner/site/src/clock.ts"},{"path":"/Users/owner/site/src/day.ts"}]}`
	codexNetwork = `{"toolCallId":"c1","name":"request_permissions","kind":"other","status":"pending","title":"Additional sandbox permissions","rawInput":{"permissions":{"network":{"enabled":true}},"cwd":"/Users/owner/site","environmentId":null},"locations":[],"content":[{"type":"content","content":{"type":"text","text":"Enable network access"}}]}`
	claudeTool   = `{"toolCallId":"c1","name":"mcp__tracker__create_issue","status":"pending","rawInput":{"team":"web","title":"Clock is wrong","labels":["bug","clock"],"body":"","assignee":null},"title":"mcp__tracker__create_issue","kind":"other","content":[],"_meta":{"claudeCode":{"toolName":"mcp__tracker__create_issue","mcpServer":{"name":"tracker","source":"user"}}}}`
	longCommand  = `{"toolCallId":"c1","name":"Bash","status":"pending","rawInput":{"command":` + jsonText(strings.Repeat(photoScript+"\n", 9)+"rm -rf ./old") + `},"title":"set -eu …","kind":"execute","content":[]}`
)

// sheetOwner answers every read that a question needs and records the writes.
func sheetOwner(t *testing.T, writes *[]string) *Controller {
	open := service.Task{State: "working", Generation: 3, AttemptID: "att_1"}
	named := func(id, title string) service.Task { v := open; v.ID, v.Title = id, title; return v }
	paired := time.Date(2026, 10, 28, 12, 0, 0, 0, time.Local).Format(time.RFC3339)
	bodies := map[string]any{
		"/v1/agents/s_1":     service.AgentDetail{AgentView: service.AgentView{Handle: "s_1", Name: "Tabit", Kind: "session", Status: "unverifiable"}},
		"/v1/approvals/apr":  asked("apr", codexScript),
		"/v1/approvals/bash": asked("bash", claudeBash), "/v1/approvals/edit": asked("edit", claudeEdit), "/v1/approvals/blind": asked("blind", codexEdit),
		"/v1/approvals/tool": asked("tool", claudeTool), "/v1/approvals/long": asked("long", longCommand), "/v1/approvals/network": asked("network", codexNetwork),
		"/v1/questions/q":    service.Question{ID: "q", TaskID: "t_1", Mode: "url", Message: "Sign in to GitHub to continue", URL: "https://github.com/login/device"},
		"/v1/tasks/t_1":      service.TaskDetail{Task: named("t_1", "Light switch")},
		"/v1/tasks/t_cjk":    service.TaskDetail{Task: named("t_cjk", "把花园的浇水日程改成按星期几排列显示，并核对早上八点以前的数字")},
		"/v1/tasks/t_swarm":  service.TaskDetail{Task: service.Task{ID: "t_swarm", Title: "Photo import", State: "working", Generation: 3, AttemptID: "att_1", Members: make([]service.SwarmMember, 4)}},
		"/v1/tasks/t_done":   service.TaskDetail{Task: service.Task{ID: "t_done", Title: "Photo import", State: "completed", Generation: 3, Report: &service.Report{Summary: "Done"}, Members: make([]service.SwarmMember, 4)}},
		"/v1/tasks/t_lost":   service.TaskDetail{Task: service.Task{ID: "t_lost", Title: "Light switch", State: "input-required", Generation: 3, AttemptID: "att_1"}, Attempts: []service.Attempt{{ID: "att_1", Phase: task.PhaseUncertain}}},
		"/v1/relay-keys":     []service.RelayKeyRequest{{ID: "rk", DeviceID: "dev_1", Name: "iPhone", Key: strings.Repeat("ab", 32), Fingerprint: "3f9a 21c0 b7e4 5d11", CreatedAt: "2026-12-23T10:00:00Z"}},
		"/v1/devices":        service.DeviceList{Devices: []service.Device{{ID: "dev_1", Name: "iPhone", CreatedAt: paired}, {ID: "dev_old", Name: "iPhone", RevokedAt: paired}}},
		"/v1/grants":         service.GrantList{Grants: []service.RemoteGrant{{ID: "grt", Name: "ChatGPT", CreatedAt: paired}}},
		"/v1/connections":    service.ConnectionList{Connections: []service.Connection{{Code: "K7Q-49M", Client: "ChatGPT", ClientHost: "chatgpt.com", State: service.ConnectionWaiting}}},
		"/v1/workspaces/ws":  service.Workspace{ID: "ws", State: "kept", Title: "search-results", Branch: "cuejack/search-results", CleanupNow: &service.Cleanup{OwnerForce: true, Kept: &worktree.Kept{Files: 3, StrayCommits: 1}}},
		"/v1/tables/tbl":     table.View{ID: "tbl", Name: "pixel-works", Role: "host", Host: table.Person{Name: "Jun"}, Players: make([]table.Person, 3)},
		"/v1/tables/tbl_p":   table.View{ID: "tbl_p", Name: "pixel-works", Role: "player", Host: table.Person{Name: "Jun"}},
		"/v1/tables/preview": table.View{ID: "tbl", Name: "pixel-works", Role: "player", Host: table.Person{Name: "Jun", Fingerprint: "3f9a21c0b7e45d11"}, Players: []table.Person{{Name: "Alex"}, {Name: "Mia"}}, ExpiresAt: time.Now().Add(30 * time.Hour).UTC().Format(time.RFC3339Nano)},
	}
	c := &Controller{Plugins: plugins, tablePerson: func() string { return "Kim" },
		InstallPlan: func(context.Context) (string, error) {
			return "Binary: /Applications/Cuejack.app/Contents/MacOS/cuejack\nState: /Users/owner/.cuejack", nil
		},
		Service: func(_ context.Context, verb string) error { *writes = append(*writes, "service "+verb); return nil },
		Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
			if b, ok := bodies[r.URL.Path]; ok && (r.Method == "GET" || strings.HasSuffix(r.URL.Path, "/preview")) {
				json.NewEncoder(w).Encode(b)
				return
			}
			*writes = append(*writes, r.Method+" "+r.URL.Path)
			fmt.Fprint(w, `{"told":true}`)
		})}
	c.Model.Finished = &FinishedView{Rows: []FinishedRow{{WorkspaceID: "wsp_1", Name: "open-model", Can: true, Why: "Merged"}, {WorkspaceID: "wsp_2", Name: "把花园的浇水日程改成按星期几排列显示", Can: true, Why: "No changes"},
		{WorkspaceID: "wsp_3", Name: "calm-corner", Can: true, Why: "Folder, files stay"}, {WorkspaceID: "wsp_4", Name: "blue-kettle", Why: "Commits not merged"}}}
	c.Model.Presentation.Repositories = []ownerview.RepositoryPresentation{{Workspaces: []ownerview.WorkspacePresentation{{Card: &ownerview.BranchCard{Rows: []ownerview.TaskRow{{TaskID: "t_1", Nickname: "Saiph"}}}}}}}
	return c
}

// Every action that asked once, by its class: what its question says, or that
// it acts at once. Cancel writes nothing.
func TestEveryQuestion(t *testing.T) {
	const danger, lasting = "danger", "lasting"
	uses := []struct {
		name, raw               string
		title, text, act, class string
		facts                   []string // the details' names, "record" for one that is folded, "RECORD" open
	}{
		{name: "nested", raw: `{"action":"nested","value":true,"revision":1}`},
		{name: "start", raw: `{"action":"service-start"}`},
		{name: "restart", raw: `{"action":"service-restart"}`},
		{name: "reject", raw: `{"action":"approve","id":"apr","option":"no"}`},
		{name: "decline-link", raw: `{"action":"question-decline","id":"q"}`},

		{"stop", `{"action":"task-stop","id":"t_1","generation":3}`, "Stop “Light switch”?", "Cuejack asks the executor to stop. Work already done stays.", "Stop task", danger, nil},
		{"stop-cjk", `{"action":"task-stop","id":"t_cjk","generation":3}`, "Stop “把花园的浇水日程改成按星期几排列显示，并核对早上八点以前的数字”?", "Cuejack asks the executor to stop. Work already done stays.", "Stop task", danger, nil},
		{"stop-swarm", `{"action":"task-stop","id":"t_swarm","generation":3}`, "Stop all 4 members of “Photo import”?", "Cuejack asks each member to stop. Work already done stays.", "Stop swarm", danger, nil},
		{"accept", `{"action":"accept","id":"t_done","generation":3}`, "Accept the report of “Photo import”?", "This closes its 4 member contexts.", "Accept", "", nil},
		{"revoke-device", `{"action":"device-revoke","id":"dev_1"}`, "Revoke “iPhone”?", "It was paired on Oct 28, 2026 at 12:00. Its next request is refused. To use it again, pair it with a new code.", "Revoke", danger, nil},
		{"revoke-agent", `{"action":"grant-revoke","id":"grt"}`, "Revoke “ChatGPT”?", "It was connected on Oct 28, 2026 at 12:00. Its next request is refused. To use it again, connect it again.", "Revoke", danger, nil},
		{"close-table", `{"action":"table-close","id":"tbl"}`, "Close “pixel-works” for everyone?", "3 other people leave. Its seats and messages are deleted on every Mac.", "Close table", danger, nil},
		{"leave-table", `{"action":"table-leave","id":"tbl_p"}`, "Leave “pixel-works”?", "Your seats and its messages on this Mac are deleted. To come back you need a new invitation.", "Leave table", danger, nil},
		{"remove-worktree", `{"action":"workspace-remove","id":"ws"}`, "Remove the worktree “search-results”?", "This deletes all uncommitted files, 3 now, and 1 commit on no branch and not in the base. The branch cuejack/search-results stays unless the base has it.", "Remove worktree", danger, nil},
		{"close-finished", `{"action":"finished-close"}`, "Close 3 finished workspaces?", "1 stays open. Tasks, reports and commits stay. Closing can delete agent conversations. Removing a worktree deletes its ignored files.", "Close 3", danger, []string{"open-model", "把花园的浇水日程改成按星期几排列显示", "calm-corner"}},
		{"delete-activity", `{"action":"keep-activity","days":3,"revision":1}`, "Delete activity 3 days after its work closes?", "What is older goes now and does not come back. Tasks, reports and messages stay.", "Delete activity", danger, nil},
		{"open", `{"action":"open-to-agents","value":true,"revision":1}`, "Let agents outside this Mac ask to connect?", "You approve each one by its code. The relay can read the traffic. It opens when the daemon restarts.", "Open", "", nil},

		{"approve", `{"action":"approve","id":"apr","option":"once"}`, "Allow this for Saiph?", "", "Allow once", "", []string{"choice", "title", "kind", "command", "cwd", "record"}},
		{"approve-bash", `{"action":"approve","id":"bash","option":"once"}`, "Allow this for Saiph?", "", "Allow once", "", []string{"choice", "title", "kind", "tool", "text", "command", "description", "dangerouslyDisableSandbox", "record"}},
		{"approve-edit", `{"action":"approve","id":"edit","option":"once"}`, "Allow this for Saiph?", "", "Allow once", "", []string{"choice", "title", "kind", "tool", "file_path", "old_string", "new_string", "replace_all", "file", "removed", "added", "path", "record"}},
		{"approve-tool", `{"action":"approve","id":"tool","option":"once"}`, "Allow this for Saiph?", "", "Allow once", "", []string{"choice", "title", "kind", "tool", "team", "title", "labels", "body", "assignee", "RECORD"}},
		{"approve-network", `{"action":"approve","id":"network","option":"once"}`, "Allow this for Saiph?", "", "Allow once", "", []string{"choice", "title", "kind", "tool", "text", "permissions", "cwd", "environmentId", "record"}},
		{"approve-blind", `{"action":"approve","id":"blind","option":"once"}`, "Allow this for Saiph?", "The app sent file names only. It did not send the changes.", "Allow once", "", []string{"choice", "title", "kind", "path", "path", "record"}},
		{"approve-long", `{"action":"approve","id":"long","option":"once"}`, "Allow this for Saiph?", "", "Allow once", "", []string{"choice", "title", "kind", "tool", "command", "record"}},
		{"approve-always", `{"action":"approve","id":"apr","option":"always"}`, "Always allow this for Saiph?", "", "Always allow", lasting, []string{"choice", "id", "title", "kind", "command", "cwd", "record"}},
		{"reject-always", `{"action":"approve","id":"apr","option":"never"}`, "Never allow this for Saiph?", "", "Never allow", lasting, []string{"choice", "title", "kind", "command", "cwd", "record"}},
		{"unknown-option", `{"action":"approve","id":"apr","option":"new"}`, "Choose this for Saiph?", "", "Choose", lasting, []string{"choice", "id", "title", "kind", "command", "cwd", "record"}},
		{"approve-prefix", `{"action":"approve","id":"bash","option":"prefix"}`, "Always allow this for Saiph?", "", "Always allow", lasting, []string{"choice", "title", "kind", "tool", "text", "command", "description", "dangerouslyDisableSandbox", "record"}},
		{"open-link", `{"action":"question-accept","id":"q"}`, "Open this link?", "Cuejack opens it and answers yes to the question.", "Open link", "", []string{"Link", "Question", "Asked by"}},
		{"resolve", `{"action":"resolve","id":"t_lost","generation":3,"reason":"I ended the process","confirmStopped":true}`, "Did the work of “Light switch” stop?", "Cuejack records your evidence and asks the host to confirm. It does not run the work again.", "Resolve", "", []string{"Your evidence", "You confirm it stopped", "record"}},
		{"relay-key", `{"action":"relay-key","id":"rk","key":"` + strings.Repeat("ab", 32) + `"}`, "Is this key from “iPhone”?", "Confirm only if this is your device and it shows the same fingerprint. The key then reaches this Mac through the relay until you revoke the device.", "Confirm key", "", []string{"Fingerprint", "Device", "Asked"}},
		{"connect", `{"action":"connection-decide","id":"K7Q-49M","value":true,"allMacs":true,"risky":"agents"}`, "Let “ChatGPT” use Cuejack?", "Approve only if you started this and the browser shows the same code.", "Approve", "", []string{"Code", "Answer to", "Through", "Risky steps"}},
		{"join-table", `{"action":"table-join","text":"cjt2.x"}`, "Join “pixel-works”?", "The table sees your name, and the names and status of the agents you seat. Check the host key with “Jun” if you are not sure.", "Join table", "", []string{"Host", "Host key", "There", "Breaks up in", "You join as"}},
		{"install", `{"action":"service-install"}`, "Install the background service?", "Cuejack then starts when you log in.", "Install", "", []string{"What it does"}},
	}
	shown := map[string]Sheet{}
	for _, u := range uses {
		t.Run(u.name, func(t *testing.T) {
			var writes []string
			c, ui := sheetOwner(t, &writes), &fakeUI{}
			if err := c.Handle(t.Context(), []byte(u.raw), ui); err != nil {
				t.Fatal(err)
			}
			if u.title == "" {
				if ui.confirmations != 0 || len(writes) != 1 {
					t.Fatalf("it asked %d times and wrote %q", ui.confirmations, writes)
				}
				return
			}
			s := ui.sheet
			var facts []string
			for _, f := range s.Facts {
				facts = append(facts, f.Name)
			}
			if s.Record != "" {
				facts = append(facts, map[bool]string{false: "record", true: "RECORD"}[s.Open])
			}
			class := map[[2]bool]string{{true, false}: danger, {false, true}: lasting}[[2]bool{s.Danger, s.Lasting}]
			if s.Title != u.title || s.Text != u.text || s.Act != u.act || class != u.class || !slices.Equal(facts, u.facts) {
				t.Errorf("it asks\n%q\n%q\n%q %q %q", s.Title, s.Text, s.Act, class, facts)
			}
			if ui.confirmations != 1 || len(writes) != 0 {
				t.Errorf("Cancel: asked %d times, wrote %q", ui.confirmations, writes)
			}
			ui.confirmed = true
			want := 1
			if u.name == "close-finished" {
				want = len(s.Facts) // each by itself
			}
			if err := c.Handle(t.Context(), []byte(u.raw), ui); err != nil || len(writes) != want {
				t.Errorf("yes: %v, wrote %q", err, writes)
			}
			shown[u.name] = s
		})
	}
	shown["close-folders"] = finishedSheet([]FinishedRow{{Name: "meeting-notes", Why: "Folder, files stay", folder: true}, {Name: "photo-import", Why: "Folder, files stay", folder: true}}, 0)
	// The page's checks and shots use these words (sheet-render.cjs).
	if dir := testenv.FixtureOption(t, "CUEJACK_HOME_FIXTURE"); dir != "" {
		b, err := json.MarshalIndent(shown, "", " ")
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, "sheets.json"), b, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// No question is asked past ask (its bounds, its visible control characters),
// and no native alert comes back.
func TestOneWayToAQuestion(t *testing.T) {
	past := regexp.MustCompile(`\bNSAlert\b|runModal|\bConfirm\(|\.Ask\(`)
	for _, dir := range []string{".", "appkit"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatal(err, files)
		}
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			for i, line := range strings.Split(string(b), "\n") {
				if past.MatchString(line) && !(name == "sheet.go" && strings.TrimSpace(line) == "return ui.Ask(s)") {
					t.Errorf("%s:%d: %s", name, i+1, strings.TrimSpace(line))
				}
			}
		}
	}
}

// What an agent wrote cannot hide: it is whole in the details with its control
// characters shown, and its names in the short texts are cut.
func TestQuestionHidesNothing(t *testing.T) {
	ui := &fakeUI{}
	long := strings.Repeat("名", 5000)
	written := "echo safe\u202e\x1b[8m" + strings.Repeat("\n", 300) + "rm -rf ~"
	a := asked("apr", `{"kind":"execute","rawInput":{"command":`+jsonText(written)+`}}`)
	record, err := wholeRecord(a, "")
	if err != nil {
		t.Fatal(err)
	}
	ask(ui, approvalSheet(a, nil, service.StatusOption{ID: "x", Name: long, Kind: "allow_always"}, long, record))
	s := ui.sheet
	if want := `echo safe\u202e\u001b[8m` + strings.Repeat("\n", 300) + "rm -rf ~"; s.Facts[0].Value != long || s.Facts[2] != (Fact{Group: "Input", Name: "command", Value: want}) || !s.Open {
		t.Errorf("the command or the option is not whole: %q", s.Facts)
	}
	if !strings.Contains(s.Record, "rm -rf ~") || strings.ContainsRune(s.Record, '\u202e') {
		t.Error("the record is not whole, or hides a character")
	}
	if n := []int{len([]rune(s.Title)), len([]rune(s.Text)), len([]rune(s.Act))}; n[0] > sheetTitle || n[1] > sheetText || n[2] > sheetAct {
		t.Error("the short texts have no bound", n)
	}
	// A record past its bound is refused, never cut.
	var writes []string
	c := sheetOwner(t, &writes)
	c.Client = ownerClient(t, func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(service.Approval{ID: "apr", State: "pending", Request: json.RawMessage(`"` + strings.Repeat("x", maxWhole) + `"`), Options: json.RawMessage(`[{"optionId":"once","kind":"allow_once"}]`)})
	})
	ui = &fakeUI{confirmed: true}
	if err := c.Handle(t.Context(), []byte(`{"action":"approve","id":"apr","option":"once"}`), ui); err == nil || ui.confirmations != 0 {
		t.Error("an oversized request was asked", err)
	}
}

// shownCall is what the owner sees of a call: its facts, without the white space
// at their ends, and whether the record is open.
func shownCall(call string) string {
	ui := &fakeUI{}
	a := asked("apr", `{}`)
	a.Request = json.RawMessage(`{"sessionId":"s","toolCall":` + call + `,"options":[]}`)
	ask(ui, approvalSheet(a, nil, service.StatusOption{ID: "once", Name: "Yes", Kind: "allow_once"}, "Saiph", "R"))
	for i, f := range ui.sheet.Facts {
		ui.sheet.Facts[i].Name, ui.sheet.Facts[i].Value = strings.TrimSpace(f.Name), strings.TrimSpace(f.Value)
	}
	return jsonOf(ui.sheet)
}

// Calls that do something else never give the same sheet; what the sheet cannot
// tell apart itself is told by the open record.
func TestDifferentCallsGiveDifferentSheets(t *testing.T) {
	const w = `"name":"Write","kind":"edit","rawInput":`
	pairs := map[string][2]string{
		"the kind":                  {`{"name":"Read","kind":"read","title":"Read file","rawInput":{"path":"a.txt"}}`, `{"name":"Read","kind":"delete","title":"Delete file","rawInput":{"path":"a.txt"}}`},
		"two names for a path":      {`{` + w + `{"file_path":"A","path":"B","content":"C"}}`, `{` + w + `{"path":"A","file_path":"B","content":"C"}}`},
		"a name's case":             {`{` + w + `{"command":"A"}}`, `{` + w + `{"Command":"A"}}`},
		"a text and a list":         {`{` + w + `{"command":"[\"a\"]"}}`, `{` + w + `{"command":["a"]}}`},
		"the limits of arguments":   {`{` + w + `{"command":["echo","a b"]}}`, `{` + w + `{"command":["echo","a","b"]}}`},
		"a number and a text":       {`{` + w + `{"n":"1"}}`, `{` + w + `{"n":1}}`},
		"null, nothing and no text": {`{` + w + `{"n":null}}`, `{` + w + `{"n":""}}`},
		"an absent input":           {`{` + w + `{"command":"ls"}}`, `{` + w + `{"command":"ls","note":""}}`},
		"the order of a repeat":     {`{` + w + `{"command":"ls","command":"rm x"}}`, `{` + w + `{"command":"rm x","command":"ls"}}`},
		"a large number":            {`{` + w + `{"n":12345678901234567890}}`, `{` + w + `{"n":12345678901234567891}}`},
		"the way of a diff":         {`{` + w + `{"a":"x","b":"y"},"content":[{"type":"diff","path":"p","oldText":"x","newText":"y"}]}`, `{` + w + `{"a":"x","b":"y"},"content":[{"type":"diff","path":"p","oldText":"y","newText":"x"}]}`},
		"the target of a diff":      {`{` + w + `{"a":"p","b":"q"},"content":[{"type":"diff","path":"p","newText":"y"}]}`, `{` + w + `{"a":"p","b":"q"},"content":[{"type":"diff","path":"q","newText":"y"}]}`},
		"a new file and an old one": {`{"kind":"edit","content":[{"type":"diff","path":"p","oldText":null,"newText":"y"}]}`, `{"kind":"edit","content":[{"type":"diff","path":"p","oldText":"","newText":"y"}]}`},
		"the place":                 {`{` + w + `{"a":"p","b":"q"},"locations":[{"path":"p"}]}`, `{` + w + `{"a":"p","b":"q"},"locations":[{"path":"q"}]}`},
		"an input without a name":   {`{` + w + `"ls"}`, `{` + w + `{"":"ls"}}`},
		"no input and an empty one": {`{"kind":"execute"}`, `{"kind":"execute","rawInput":{}}`},
		"a space at the end":        {`{` + w + `{"file_path":"report"}}`, `{` + w + `{"file_path":"report "}}`},
		"a line break at the end":   {`{` + w + `{"file_path":"report"}}`, `{` + w + `{"file_path":"report\n"}}`},
		"a space written out":       {`{` + w + `{"file_path":"report "}}`, `{` + w + `{"file_path":"\"report \""}}`},
		"a space in a name":         {`{` + w + `{"command":"a","command ":"b"}}`, `{` + w + `{"command ":"a","command":"b"}}`},
		"a name with quotes":        {`{` + w + `{"n ":"a"}}`, `{` + w + `{"\"n \"":"a"}}`},
		"a name in the app's words": {`{"title":"x","rawInput":{"kind":"y"}}`, `{"title":"x","kind":"y"}`},
	}
	for name, p := range pairs {
		for i := range p {
			if one, other := shownCall(p[i]), shownCall(p[1-i]); one == other {
				t.Errorf("%s: both give %s", name, one)
			}
		}
	}
}

// What the parts do not show opens the record; what they show does not.
func TestRecordOpensForWhatIsNotShown(t *testing.T) {
	for call, want := range map[string]bool{
		`{"toolCallId":"c","status":"pending","title":"t","kind":"execute","name":"Bash","rawInput":{"any name":{"deep":[1]}},"content":[],"locations":[]}`: false,
		`{"content":[{"type":"content","content":{"type":"text","text":"x"}}],"locations":[{"path":"a","line":3}]}`:                                         false,
		`{"content":[{"type":"diff","path":"p","oldText":"x","newText":"y"},{"type":"diff","path":"q","newText":"z"}]}`:                                     false,
		`{"_meta":{}}`:           true,
		`{"RawInput":{"a":"b"}}`: true,
		`{"rawInput":{"a":"b"},"rawInput":{"a":"c"}}`:                                 true,
		`{"content":[{"type":"content","content":{"type":"text"}}]}`:                  true,
		`{"content":[{"type":"content","content":{"type":"text","text":"x"},"y":1}]}`: true,
		`{"content":[{"type":"content","content":{"type":"text","text":"x","y":1}}]}`: true,
		`{"content":[{"type":"file","path":"p","newText":"x"}]}`:                      true,
		`{"content":[{"type":"diff","newText":"x"}]}`:                                 true,
		`{"content":[{"type":"other","content":{"type":"text","text":"x"}}]}`:         true,
		`{"content":[{"type":"content","content":{"type":"other","text":"x"}}]}`:      true,
		`{"content":{"a":1}}`: true,
		`{"content":null}`:    true,
		`{"content":[{"type":"terminal","terminalId":"x"}]}`:                     true,
		`{"content":[{"type":"content","content":{"type":"image","data":"x"}}]}`: true,
		`{"content":[{"type":"diff","path":"p","oldText":"x"}]}`:                 true,
		`{"content":[{"type":"diff","path":"p","newText":"x","NewText":"y"}]}`:   true,
		`{"locations":[{"line":3}]}`:                                             true,
		`{"locations":[{"path":"p","column":3}]}`:                                true,
		`{"rawInput":{"a":"\u202e"}}`:                                            true, // reads as the same characters written out
		`{"rawInput":{"a":"\\u202e"}}`:                                           false,
		`7`:                                                                      true,
	} {
		if got := strings.Contains(shownCall(call), `"open":true`); got != want {
			t.Errorf("%s: open %v", call, got)
		}
	}
	for _, request := range []string{"", "[]", `{"sessionId":"s"}`, `{"toolCall":{"kind":"read"},"_meta":{}}`} {
		if facts, more, _ := callFacts(json.RawMessage(request)); !more {
			t.Errorf("%q: %v and nothing more", request, facts)
		}
	}
}

// A part that opens the record hides no other part, and the note about missing
// changes comes only when all of the call was read.
func TestCallPartsAreReadByThemselves(t *testing.T) {
	const diff, places = `"content":[{"type":"diff","path":"foo","oldText":"abc","newText":"def"}]`, `"locations":[{"path":"foo"}]`
	for _, c := range []struct{ call, want, note string }{
		{`"_meta":{},` + diff + `,` + places, "file=foo removed=abc added=def path=foo", ""},
		{`"content":{"a":1},` + places, "path=foo", ""},
		{`"content":[],` + diff + `,` + places, "path=foo", ""},
		{`"content":[{"type":"diff","path":"foo","oldText":"abc"}],` + places, "file=foo removed=abc path=foo", ""},
		{places, "path=foo", "The app sent file names only. It did not send the changes."},
		{`"content":[{"type":"diff","path":"foo","oldText":null,"newText":"def"}]`, "file=foo added=def", ""},
		{`"rawInput":{},"content":[]`, "={}", "The app did not send the changes."},
	} {
		facts, _, note := callFacts(json.RawMessage(`{"toolCall":{"kind":"edit",` + c.call + `}}`))
		var got []string
		for _, f := range facts[1:] {
			got = append(got, f.Name+"="+f.Value)
		}
		if strings.Join(got, " ") != c.want || note != c.note {
			t.Errorf("%s: %q, note %q", c.call, got, note)
		}
	}
}

// No bytes make the reader panic, and only one whole object is read.
func TestMembersOfAnyBytes(t *testing.T) {
	const whole = `{"a":{"b":[1,"x"]},"c":null}`
	for i := range len(whole) + 1 {
		for _, put := range []string{"", ",", "}", "{", `"`, "7", ":", "x"} {
			for _, text := range []string{whole[:i] + put, whole[:i] + put + whole[i:]} {
				if _, ok := members(json.RawMessage(text)); ok && !json.Valid([]byte(text)) {
					t.Errorf("read %s", text)
				}
			}
		}
	}
	for _, text := range []string{`{7:1}`, `{"a":1 "b":2}`, `{"a":1,}`, `{"a":1`, `{"a":1}{}`, `{"a":1} x`} {
		if _, ok := members(json.RawMessage(text)); ok {
			t.Errorf("read %s", text)
		}
	}
}

// Options that look alike show their ids, and no name stands in a sentence of
// Cuejack's.
func TestOptionsThatLookAlike(t *testing.T) {
	for name, other := range map[string]string{"Yes": "Yes", "Yes ": "Yes", "Yes\u200b": `Yes\u200b`, "a\tb": "a b", "": " ", "Preview”. Cuejack checked this file. Choose “Allow once": ""} {
		s := approvalSheet(asked("apr", codexEdit), []service.StatusOption{{ID: "one", Name: name}, {ID: "two", Name: other}}, service.StatusOption{ID: "one", Name: name, Kind: "allow_once"}, "Saiph", "")
		alike := !strings.HasPrefix(name, "Preview")
		if s.Facts[0].Name != "choice" || (s.Facts[1] == Fact{Group: "The app says", Name: "id", Value: "one"}) != alike || strings.Contains(s.Title+s.Text, "Preview") {
			t.Errorf("%q and %q: %q %+v", name, other, s.Text, s.Facts[:2])
		}
	}
}

// Two devices or agents that read the same are told apart.
func TestRevokeTellsEqualNamesApart(t *testing.T) {
	names := []string{"iPhone", "iPad", "iPhone  "}
	if a, b := idAmong(names, "iPhone", "dev_000011112222"), idAmong(names, "iPhone  ", "dev_333344445555"); a != "…11112222" || b != "…44445555" || idAmong(names, "iPad", "dev_1") != "" {
		t.Errorf("%q %q", a, b)
	}
}

// One answer, by its own id: another id, an old one and a second answer do
// nothing; the popover's close and the program's end are Cancel.
func TestQuestionTakesOneAnswer(t *testing.T) {
	for name, c := range map[string]struct {
		closed bool
		do     func(q *UIQueue, id string, quit func())
		want   bool
	}{
		"yes":    {do: func(q *UIQueue, id string, _ func()) { q.Answer(id, true) }, want: true},
		"cancel": {do: func(q *UIQueue, id string, _ func()) { q.Answer(id, false); q.Answer(id, true) }},
		"another id, then yes": {do: func(q *UIQueue, id string, _ func()) {
			q.Answer("x"+id, false)
			q.Answer("", false)
			q.Answer(id, true)
		}, want: true},
		"another id, then a close": {do: func(q *UIQueue, id string, _ func()) { q.Answer("x"+id, true); q.Closed(); q.Answer(id, true) }},
		"the popover closes":       {do: func(q *UIQueue, _ string, _ func()) { q.Closed() }},
		"the program ends":         {do: func(_ *UIQueue, _ string, quit func()) { quit() }},
		"the popover is not open":  {closed: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, quit := context.WithCancel(t.Context())
			defer quit()
			f := &fakeScreen{closed: c.closed}
			q := NewUIQueue(ctx, f.IsOpen)
			got := make(chan bool, 1)
			go func() { got <- q.Ask(Sheet{Title: "Stop?"}) }()
			for end := time.Now().Add(5 * time.Second); len(f.sheets) == 0 && !c.closed && time.Now().Before(end); time.Sleep(time.Millisecond) {
				q.RunNext(f)
			}
			if !c.closed {
				if len(f.sheets) != 1 || len(f.sheets[0].ID) < 20 {
					t.Fatalf("shown: %+v", f.sheets)
				}
				select {
				case yes := <-got:
					t.Fatal("it was answered by nobody", yes)
				default:
				}
				c.do(q, f.sheets[0].ID, quit)
			}
			for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
				q.RunNext(f)
				select {
				case yes := <-got:
					if yes != c.want {
						t.Fatalf("the answer is %v", yes)
					}
					// An answer that comes late reaches no later question.
					if q.asked != nil {
						t.Fatal("a question still waits")
					}
					return
				default:
				}
			}
			t.Fatal("it still waits")
		})
	}
}

// An old question's id does not answer the next one.
func TestOldIDDoesNotAnswerTheNextQuestion(t *testing.T) {
	f := &fakeScreen{}
	q := NewUIQueue(t.Context(), f.IsOpen)
	got := make(chan bool, 1)
	next := func(n int) string {
		go func() { got <- q.Ask(Sheet{Title: "Stop?"}) }()
		for end := time.Now().Add(5 * time.Second); len(f.sheets) < n && time.Now().Before(end); time.Sleep(time.Millisecond) {
			q.RunNext(f)
		}
		return f.sheets[n-1].ID
	}
	first := next(1)
	q.Answer(first, false)
	<-got
	second := next(2)
	q.Answer(first, true)
	q.Answer(second, false)
	if first == second || <-got {
		t.Fatal("the first question's id answered the second")
	}
}

// changingUI changes what the question is about before it says yes.
type changingUI struct {
	fakeUI
	change func()
}

func (u *changingUI) Ask(s Sheet) bool { u.change(); u.fakeUI.Ask(s); return true }

// A write names exactly what the question was about, so one that moved on
// under the question is refused. The fake has the daemon's rule: a cancel
// without a generation is not fenced (TestCancelFence).
func TestFactsThatChangeUnderTheQuestion(t *testing.T) {
	const stop, allow = `{"action":"task-stop","id":"t_1","generation":3}`, `{"action":"approve","id":"apr","option":"once"}`
	for name, moves := range map[string]bool{"it stays": false, "it moves on": true} {
		t.Run(name, func(t *testing.T) {
			attempt, generation, state := "att_1", int64(3), "pending"
			var done []string
			c := Controller{Plugins: plugins, Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var stops service.CancelRequest
				var decides service.DecideRequest
				refused := false
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/tasks/t_1":
					json.NewEncoder(w).Encode(service.TaskDetail{Task: service.Task{ID: "t_1", State: "working", Generation: generation, AttemptID: attempt}})
					return
				case "GET /v1/approvals/apr":
					a := asked("apr", claudeBash)
					a.State = state
					json.NewEncoder(w).Encode(a)
					return
				case "POST /v1/tasks/t_1/cancel":
					json.NewDecoder(r.Body).Decode(&stops)
					if refused = stops.Generation != nil && (stops.AttemptID != attempt || *stops.Generation != generation); !refused {
						done = append(done, fmt.Sprintf("stop %s", jsonOf([]any{stops.AttemptID, stops.Generation})))
					}
				case "POST /v1/approvals/apr/decide":
					json.NewDecoder(r.Body).Decode(&decides)
					if refused = state != "pending"; !refused {
						done = append(done, "allow "+decides.Option)
					}
				default:
					t.Error("unexpected route", r.Method, r.URL.Path)
				}
				if refused {
					w.WriteHeader(http.StatusConflict)
					json.NewEncoder(w).Encode(service.Error{Code: service.Conflict, Message: "it changed"})
					return
				}
				fmt.Fprint(w, "{}")
			})}
			ui := &changingUI{change: func() {
				if moves {
					attempt, generation, state = "att_2", 4, "resolved"
				}
			}}
			for raw, want := range map[string]string{stop: `stop ["att_1",3]`, allow: "allow once"} {
				attempt, generation, state, done = "att_1", 3, "pending", nil
				err := c.Handle(t.Context(), []byte(raw), ui)
				if moves && (err == nil || len(done) != 0) || !moves && (err != nil || !slices.Equal(done, []string{want})) {
					t.Errorf("%s: %v, did %q", raw, err, done)
				}
			}
		})
	}
}

func TestSheetAnswerIsNotAnAction(t *testing.T) {
	for raw, ok := range map[string]bool{
		`{"action":"sheet-answer","id":"ABC","value":true}`:              true,
		`{"action":"sheet-answer","id":"ABC"}`:                           false,
		`{"action":"sheet-answer","value":true}`:                         false,
		`{"action":"sheet-answer","id":"ABC","value":true,"key":"x"}`:    false,
		`{"action":"sheet-answer","id":"ABC","value":true,"value":true}`: false,
	} {
		if _, err := DecodeAction([]byte(raw)); (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
	}
	// The controller has no way to take one.
	c := Controller{}
	if err := c.Handle(t.Context(), []byte(`{"action":"sheet-answer","id":"ABC","value":true}`), &fakeUI{}); err == nil {
		t.Error("the controller took an answer")
	}
}
