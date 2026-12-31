package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/harness"
	codexplugin "github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/redact"

	"github.com/cuejack/cuejack/internal/acp"
)

// A torn final line was never synced, so it is dropped; corruption before
// the tail is an error, never silently skipped.
func TestJournalTornTailAndCorruption(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, JournalFile)
	j, _, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := j.Append(RecActivity, 1, activity{Kind: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if recs, _ := j.Read(0, 10, JournalPageBytes); len(recs) != 0 {
		t.Fatal("unsynced records were readable")
	}
	if err := j.Sync(); err != nil {
		t.Fatal(err)
	}
	if recs, next := j.Read(1, 10, JournalPageBytes); len(recs) != 2 || next != 3 {
		t.Fatalf("read = %d records, next %d", len(recs), next)
	}
	j.Close()
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"seq":4,"type":"activ`)
	f.Close()
	j, recs, err := OpenJournal(path)
	if err != nil || len(recs) != 3 {
		t.Fatalf("reopen = %d records, %v", len(recs), err)
	}
	if _, err := j.Append(RecActivity, 1, nil); err != nil {
		t.Fatal(err)
	}
	j.Sync()
	j.Close()
	if _, recs, err := OpenJournal(path); err != nil || len(recs) != 4 {
		t.Fatalf("after torn tail: %d records, %v", len(recs), err)
	}
	b, _ := os.ReadFile(path)
	lines := strings.SplitAfter(string(b), "\n")
	lines[1] = "garbage\n"
	os.WriteFile(path, []byte(strings.Join(lines, "")), 0o600)
	if _, _, err := OpenJournal(path); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("corruption = %v", err)
	}
}

func TestReplayClassTable(t *testing.T) {
	for _, typ := range []string{RecHostStarted, RecHostStopped, RecAdapterStarted, RecAdapterReady, RecAdapterExited,
		RecAdapterOutput, RecSessionCreated, RecSessionLoaded, RecSettingsApplied, RecPromptIntent, RecActivity,
		RecApprovalRequested, RecApprovalDecided, RecApprovalWithdrawn, RecApprovalLost, RecCancelRequested,
		RecTurnEnd, RecStopEvidence, RecIdle, RecReport, RecRecovery, RecClosed, RecResolved, RecPromptCancelled, RecSteerIntent, RecSteerResult,
		RecQuestionRequested, RecQuestionRefused, RecQuestionAnswered, RecQuestionWithdrawn, RecQuestionCompleted, RecQuestionLost} {
		if RecordClasses[typ] == "" {
			t.Errorf("%s has no replay class", typ)
		}
	}
	if RecordClasses[RecPromptIntent] != Never || RecordClasses[RecApprovalDecided] != Never || RecordClasses[RecSteerIntent] != Never ||
		RecordClasses[RecQuestionAnswered] != Never {
		t.Fatal("prompt send, approval decision, question answer and steer send must never be replayed")
	}
	for _, s := range []string{"journal read", "history load", "report import"} {
		found := false
		for _, step := range Steps {
			found = found || (step.Name == s && step.Class == Safe)
		}
		if !found {
			t.Errorf("step %s is not safe to replay", s)
		}
	}
	if err := NewState().Apply(Record{Seq: 1, Type: "invented"}); err == nil {
		t.Fatal("unknown record type accepted")
	}
}

func update(kind string, body map[string]any) acp.Update {
	body["sessionUpdate"] = kind
	raw, _ := json.Marshal(body)
	return acp.Update{Kind: kind, Raw: raw}
}

// A call's edit is of what its updates last gave, when it completed; its output
// stays as it came, and says how much of it is diffs.
func TestActivityKeepsAnEdit(t *testing.T) {
	diff := func(path, to string) map[string]any {
		return map[string]any{"type": "diff", "path": path, "oldText": "a\nb\n", "newText": to, "_meta": map[string]any{"kind": "update"}}
	}
	type part = map[string]any
	at := func(paths ...string) (out []part) {
		for _, p := range paths {
			out = append(out, part{"path": p})
		}
		return
	}
	run := func(provider string, first part, rest ...part) []activity {
		c := compactor{editor: editReader(plugins, provider)}
		first["toolCallId"] = "f"
		out := c.add(1, update("tool_call", first))
		for _, p := range rest {
			p["toolCallId"] = "f"
			out = append(out, c.add(1, update("tool_call_update", p))...)
		}
		return out
	}
	start := func() part {
		return part{"status": "in_progress", "locations": at("/a"), "content": []any{diff("/a", "a\nc\nd\n")}}
	}
	for name, c := range map[string]struct {
		end  part
		want string
	}{
		"only a status":             {part{"status": "completed"}, "+2 -1"},
		"the same again":            {part{"status": "completed", "locations": at("/a"), "content": []any{diff("/a", "a\nc\nd\n")}}, "+2 -1"},
		"another diff":              {part{"status": "completed", "content": []any{diff("/a", "a\n")}}, "+0 -1"},
		"a file more, without diff": {part{"status": "completed", "locations": at("/a", "/b")}, "none"},
		"a failure":                 {part{"status": "failed"}, "none"},
	} {
		out := run("codex", start(), c.end)
		got := "none"
		if e := out[1].Edit; e != nil {
			got = fmt.Sprintf("+%d -%d", e.Added, e.Removed)
		}
		if got != c.want || out[0].Edit != nil || out[0].OutputDiff != len(out[0].Output) || !strings.HasPrefix(out[0].Output, "diff /a") {
			t.Errorf("%s: %s, want %s; %+v", name, got, c.want, out[0])
		}
	}
	if out := run("", start(), part{"status": "completed"}); out[1].Edit != nil {
		t.Error("a generic agent has an edit")
	}
	// Claude Code's record comes with the hook, before or after the call's end.
	hook := func() part {
		return part{"_meta": part{"claudeCode": part{"toolName": "Write", "toolResponse": part{"type": "create", "filePath": "/a", "content": "x\n"}}}}
	}
	for _, rest := range [][]part{{hook(), {"status": "completed"}}, {{"status": "completed"}, hook()}} {
		if out := run("claude", part{"status": "pending"}, rest...); out[1].Edit != nil == (out[2].Edit != nil) || out[2].Edit.Added != 1 {
			t.Errorf("claude: %+v", out)
		}
	}
	note := start()
	note["rawOutput"] = "WARNING"
	if a := run("codex", note)[0]; a.Output[a.OutputDiff:] != "\nWARNING" {
		t.Errorf("beside the diff: %q", a.Output[a.OutputDiff:])
	}
}

// Text is coalesced and capped per turn; other kinds keep bounded raw copies.
func TestActivityIsBounded(t *testing.T) {
	var c compactor
	var out []activity
	chunk := strings.Repeat("x", 1000)
	for i := 0; i < 100; i++ {
		out = append(out, c.add(1, update("agent_message_chunk", map[string]any{"content": acp.TextBlock(chunk)}))...)
	}
	out = append(out, c.add(1, update("future_kind", map[string]any{"blob": strings.Repeat("y", 10000)}))...)
	out = append(out, c.add(1, update("tool_call", map[string]any{"toolCallId": "t", "title": strings.Repeat("z", 500)}))...)
	out = append(out, c.flush()...)
	text, truncated := 0, false
	for _, a := range out {
		text += len(a.Text)
		if a.Kind == "future_kind" && (!a.Truncated || a.Bytes < 10000) {
			t.Fatalf("oversized unknown kind kept: %+v", a)
		}
		if a.ToolCall != nil && len(a.ToolCall.Title) > titleLimit {
			t.Fatal("title not clipped")
		}
		truncated = truncated || (a.Kind == "text_budget" && a.Bytes == 100*1000-turnTextBudget)
	}
	if text != turnTextBudget || !truncated || len(out) > 25 {
		t.Fatalf("text=%d truncated=%v records=%d", text, truncated, len(out))
	}
}

func TestClaudeAdvisorOff(t *testing.T) {
	cfg, err := LoadConfig(plugins, writeProfiles(t, `{"profiles":[
		{"name":"off","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/bin/x"]},"config":{"advisor":false}},
		{"name":"default","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/bin/x"]}},
		{"name":"on","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/bin/x"]},"config":{"advisor":true}}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	provider, err := cfg.Resolve(plugins, "", "claude", Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range cfg.Profiles[:1] {
		env, err := p.AdapterEnv(plugins, t.TempDir(), []string{"CLAUDE_CODE_DISABLE_ADVISOR_TOOL=0", "PATH=/bin"}, nil)
		if err != nil || !slices.Contains(env, "CLAUDE_CODE_DISABLE_ADVISOR_TOOL=1") || slices.Contains(env, "CLAUDE_CODE_DISABLE_ADVISOR_TOOL=0") {
			t.Fatalf("%q advisor off env = %v, %v", p.Name, env, err)
		}
		if got := p.Without(plugins); !slices.Contains(got, "advisor") {
			t.Fatalf("%q without = %v", p.Name, got)
		}
	}
	for _, on := range []Profile{cfg.Profiles[1], cfg.Profiles[2], provider} {
		env, err := on.AdapterEnv(plugins, t.TempDir(), []string{"PATH=/bin"}, nil)
		if err != nil || slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "CLAUDE_CODE_DISABLE_ADVISOR_TOOL=") }) {
			t.Fatalf("%q on env = %v, %v", on.Name, env, err)
		}
		if got := on.Without(plugins); slices.Contains(got, "advisor") {
			t.Fatalf("%q on without = %v", on.Name, got)
		}
	}
}

func writeProfiles(t *testing.T, body string) string {
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProfiles(t *testing.T) {
	ps, err := LoadProfiles(writeProfiles(t, `{"profiles":[
		{"name":"codex-dev","purpose":"code","provider":"codex","adapter":{"command":["/usr/bin/node","/opt/codex-acp/dist/index.js"],"package":"@agentclientprotocol/codex-acp@2.2.2","env":{"RUST_LOG":"warn"}},"path":"/opt/homebrew/bin/codex","config":{"features":{"apps":true},"model_reasoning_effort":"high"}},
		{"name":"claude-review","purpose":"review","provider":"claude","adapter":{"command":["/usr/bin/node","/opt/claude-agent-acp/dist/index.js"]},"path":"/opt/homebrew/bin/claude","mode":"plan","model":"opus","effort":"high","permissions":"reject","autoAllow":["Read"]}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	codex := ps[0]
	if codex.Mode != "" || codex.Permissions != PermissionsRelay { // no built-in mode
		t.Fatalf("codex defaults = %+v", codex)
	}
	// The owner's config passes as flags, with no features added; no
	// CODEX_CONFIG is set.
	_, script, err := codexplugin.WrapperPath(t.TempDir(), codex.launch(plugins), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(string(script), "'", ""); !strings.Contains(got, `/codex -c features.apps=true -c model_reasoning_effort="high" "$@"`) {
		t.Fatalf("flags = %s", got)
	}
	if _, ok := codex.Adapter.Env["CODEX_CONFIG"]; ok {
		t.Fatal("CODEX_CONFIG still set")
	}
	if got := ps[1].settings(); len(got) != 3 || got["thought_level"] != "high" {
		t.Fatalf("claude settings = %v", got)
	}
	// Each harness auto-allows its spelling of the bridge tool, keeping the owner's list.
	if got := strings.Join(ps[1].AutoAllow, ","); got != "Read,mcp__cuejack_executor__task_done,mcp__cuejack_executor__ask,mcp__cuejack_executor__send,mcp__cuejack_executor__task" {
		t.Fatalf("claude autoAllow = %s", got)
	}
	// claudePath reaches the adapter as CLAUDE_CODE_EXECUTABLE, over any inherited value.
	env, err := ps[1].AdapterEnv(plugins, t.TempDir(), []string{"CLAUDE_CODE_EXECUTABLE=/elsewhere/claude", "PATH=/bin"}, nil)
	if err != nil || !slices.Contains(env, "CLAUDE_CODE_EXECUTABLE=/opt/homebrew/bin/claude") || slices.Contains(env, "CLAUDE_CODE_EXECUTABLE=/elsewhere/claude") {
		t.Fatalf("claude adapter env = %v, %v", env, err)
	}
	// Codex requests carry no tool name; its bridge is pre-approved by config.
	if len(codex.AutoAllow) != 0 {
		t.Fatalf("codex autoAllow = %v", codex.AutoAllow)
	}
	for name, body := range map[string]string{
		"unknown field":      `{"profiles":[{"name":"a","purpose":"p","adapter":{"command":["/bin/x"]},"colour":"red"}]}`,
		"relative":           `{"profiles":[{"name":"a","purpose":"p","adapter":{"command":["node"]}}]}`,
		"duplicate":          `{"profiles":[{"name":"a","purpose":"p","adapter":{"command":["/bin/x"]}},{"name":"a","purpose":"p","adapter":{"command":["/bin/x"]}}]}`,
		"codex config env":   `{"profiles":[{"name":"a","purpose":"p","provider":"codex","path":"/bin/codex","adapter":{"command":["/bin/x"],"env":{"CODEX_CONFIG":"{}"}}}]}`,
		"codex path env":     `{"profiles":[{"name":"a","purpose":"p","provider":"codex","path":"/bin/codex","adapter":{"command":["/bin/x"],"env":{"CODEX_PATH":"/bin/codex"}}}]}`,
		"no codex path":      `{"profiles":[{"name":"a","purpose":"p","provider":"codex","adapter":{"command":["/bin/x"]}}]}`,
		"nested array table": `{"profiles":[{"name":"a","purpose":"p","provider":"codex","path":"/bin/codex","adapter":{"command":["/bin/x"]},"config":{"x":[{"a":1}]}}]}`,
		"permissions":        `{"profiles":[{"name":"a","purpose":"p","adapter":{"command":["/bin/x"]},"permissions":"allow"}]}`,
		"no purpose":         `{"profiles":[{"name":"a","adapter":{"command":["/bin/x"]}}]}`,
		"claude config key":  `{"profiles":[{"name":"a","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/bin/x"]},"config":{"advisorModel":""}}]}`,
		"claude advisor str": `{"profiles":[{"name":"a","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/bin/x"]},"config":{"advisor":"no"}}]}`,
		"claude advisor env": `{"profiles":[{"name":"a","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/bin/x"],"env":{"CLAUDE_CODE_DISABLE_ADVISOR_TOOL":"1"}}}]}`,
		"path on generic":    `{"profiles":[{"name":"a","purpose":"p","adapter":{"command":["/bin/x"]},"path":"/bin/codex"}]}`,
		"bridge reserved":    `{"profiles":[{"name":"a","purpose":"p","provider":"codex","path":"/bin/codex","adapter":{"command":["/bin/x"]},"config":{"mcp_servers":{"cuejack_executor":{"enabled":false}}}}]}`,
		"claude env":         `{"profiles":[{"name":"a","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/bin/x"],"env":{"CLAUDE_CODE_EXECUTABLE":"/bin/claude"}}}]}`,
		"relative claude":    `{"profiles":[{"name":"a","purpose":"p","provider":"claude","path":"claude","adapter":{"command":["/bin/x"]}}]}`,
		"bare in subdir":     `{"profiles":[{"name":"a","purpose":"p","adapter":{"command":["bin/x"]}}]}`,
	} {
		if _, err := LoadProfiles(writeProfiles(t, body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// "thinking" is renamed "effort", with no alias, in any spelling.
	for _, key := range []string{"thinking", "Thinking"} {
		body := `{"profiles":[{"name":"a","purpose":"p","adapter":{"command":["/bin/x"]},"` + key + `":"high"}]}`
		if _, err := LoadProfiles(writeProfiles(t, body)); err == nil || !strings.Contains(err.Error(), `the key "`+key+`" is renamed. Use "effort"`) {
			t.Errorf("%s: %v", key, err)
		}
	}
}

// Paths in a profiles file may start with ~/ (the home) or ./ and ../ (the
// file's directory); a bare name is refused, never looked up on PATH.
func TestProfilePathsResolve(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(t.TempDir(), "conf")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "profiles.json")
	body := `{"profiles":[
		{"name":"impl","purpose":"p","provider":"claude","adapter":{"command":["~/acp/claude-agent-acp","./not-resolved"]},"path":"../bin/claude","worktreeRoot":"~/wt"},
		{"name":"rev","purpose":"p","provider":"codex","adapter":{"command":["./acp/codex-acp"]},"path":"~/bin/codex"}]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ps, err := LoadProfiles(path)
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Dir(dir)
	if got := ps[0].Adapter.Command; got[0] != filepath.Join(home, "acp/claude-agent-acp") || got[1] != "./not-resolved" {
		t.Fatalf("command = %v", got)
	}
	if ps[0].Path != filepath.Join(parent, "bin/claude") || ps[0].WorktreeRoot != filepath.Join(home, "wt") {
		t.Fatalf("claude paths = %q %q", ps[0].Path, ps[0].WorktreeRoot)
	}
	if ps[1].Adapter.Command[0] != filepath.Join(dir, "acp/codex-acp") || ps[1].Path != filepath.Join(home, "bin/codex") {
		t.Fatalf("codex paths = %v %q", ps[1].Adapter.Command, ps[1].Path)
	}
	if err := os.WriteFile(path, []byte(`{"profiles":[{"name":"a","purpose":"p","adapter":{"command":["node"]}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProfiles(path); err == nil || !strings.Contains(err.Error(), "not looked up on PATH") {
		t.Fatalf("bare name: %v", err)
	}
}

func TestConfigOptionValues(t *testing.T) {
	o := acp.ConfigOption{Options: json.RawMessage(`[{"value":"a","name":"A"},{"group":"g","name":"G","options":[{"value":"b","name":"B"}]}]`)}
	if got := strings.Join(o.Values(), ","); got != "a,b" {
		t.Fatalf("values = %s", got)
	}
}

// The Codex wrapper execs the real binary with the profile's -c flags and all
// arguments; it is written 0700, reused when identical, and replaced by a new
// file when the profile changes.
func TestCodexWrapper(t *testing.T) {
	root := t.TempDir()
	p, err := Profile{Name: "codex-dev", Purpose: "code", Provider: "codex", Path: "/bin/echo",
		Adapter: AdapterCommand{Command: []string{"/bin/x"}},
		Config:  map[string]any{"model_reasoning_effort": "high", "notice": "it's", "sandbox_workspace_write": map[string]any{"writable_roots": []any{"/a", "/b"}}},
	}.Effective(plugins)
	if err != nil {
		t.Fatal(err)
	}
	env, err := p.AdapterEnv(plugins, root, []string{"PATH=/bin", "CODEX_PATH=/elsewhere"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var wrapper string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CODEX_PATH="); ok {
			if wrapper != "" {
				t.Fatal("CODEX_PATH set twice")
			}
			wrapper = v
		}
	}
	if !strings.HasPrefix(wrapper, filepath.Join(root, "profiles", "codex-dev", "codex-")) {
		t.Fatalf("wrapper = %s", wrapper)
	}
	st, err := os.Stat(wrapper)
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("wrapper mode = %v, %v", st, err)
	}
	out, err := exec.Command(wrapper, "app-server", "--x", "two words").Output()
	if err != nil {
		t.Fatal(err)
	}
	want := `-c model_reasoning_effort="high" -c notice="it's" -c sandbox_workspace_write.writable_roots=["/a","/b"] app-server --x two words` + "\n"
	if string(out) != want {
		t.Fatalf("wrapper ran:\n%s\nwant:\n%s", out, want)
	}
	again, err := p.AdapterEnv(plugins, root, nil, nil)
	if err != nil || !contains(again, "CODEX_PATH="+wrapper) {
		t.Fatalf("regenerated differently: %v %v", again, err)
	}
	if st2, _ := os.Stat(wrapper); !st2.ModTime().Equal(st.ModTime()) {
		t.Fatal("identical wrapper was rewritten")
	}
	p.Config["model_reasoning_effort"] = "low"
	changed, _, err := codexplugin.WrapperPath(root, p.launch(plugins), nil)
	if err != nil || changed == wrapper {
		t.Fatalf("changed profile kept the wrapper path %s", changed)
	}
}

// For a session, the Codex wrapper declares the bridge as an app-server MCP
// server with task_done pre-approved, and the adapter env carries the
// per-session identity that the app-server forwards to it.
func TestCodexBridgeConfig(t *testing.T) {
	root := t.TempDir()
	p, err := Profile{Name: "codex-dev", Purpose: "code", Provider: "codex", Path: "/bin/echo", Adapter: AdapterCommand{Command: []string{"/bin/x"}}}.Effective(plugins)
	if err != nil {
		t.Fatal(err)
	}
	be := &harness.BridgeEnv{Bridge: harness.Bridge{Command: "/opt/cuejack", Args: []string{"mcp", "--executor"}, Env: map[string]string{"ROLE": "bridge"}}, Socket: "/s/host.sock", Incarnation: "inc_1"}
	env, err := p.AdapterEnv(plugins, root, []string{"CUEJACK_HOST_SOCKET=/stale"}, be)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(env, "\n")
	if !contains(env, "CUEJACK_ROLE=executor") {
		t.Fatalf("no executor marker: %s", joined)
	}
	if !strings.Contains(joined, "CUEJACK_HOST_SOCKET=/s/host.sock") || strings.Contains(joined, "/stale") || !strings.Contains(joined, "CUEJACK_SESSION_INCARNATION=inc_1") {
		t.Fatalf("env = %s", joined)
	}
	var wrapper string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CODEX_PATH="); ok {
			wrapper = v
		}
	}
	out, err := exec.Command(wrapper).Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`-c mcp_servers.cuejack_executor.args=["mcp","--executor"]`,
		`-c mcp_servers.cuejack_executor.command="/opt/cuejack"`,
		`-c mcp_servers.cuejack_executor.enabled=true`,
		`-c mcp_servers.cuejack_executor.env.ROLE="bridge"`,
		`-c mcp_servers.cuejack_executor.env_vars=["CUEJACK_HOST_SOCKET","CUEJACK_SESSION_INCARNATION"]`,
		`-c mcp_servers.cuejack_executor.tools.task_done.approval_mode="approve"`,
		`-c mcp_servers.cuejack_executor.tools.task.approval_mode="approve"`,
	} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("wrapper flags lack %s:\n%s", want, out)
		}
	}
	if strings.Contains(string(out), "inc_1") || strings.Contains(string(out), "/s/host.sock") {
		t.Fatal("per-session identity leaked into the per-profile wrapper")
	}
}

// A target whose start time or group no longer matches
// the snapshot is not signalled, and is reported as unverifiable.
func TestKillSnapshotChecksIdentity(t *testing.T) {
	c := exec.Command("/bin/sleep", "60")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Process.Kill()
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	rows, err := psTable()
	if err != nil {
		t.Fatal(err)
	}
	live := rows[c.Process.Pid].Proc
	staleStart, staleGroup := live, live
	staleStart.Start = "different process start time"
	staleGroup.PGID = live.PGID + 1
	for _, stale := range []Proc{staleStart, staleGroup} {
		if skipped, err := SignalIdentified([]Proc{stale}, syscall.SIGKILL, true); skipped != 1 || err != nil {
			t.Fatalf("skipped = %d, %v", skipped, err)
		}
	}
	select {
	case err := <-ended:
		t.Fatalf("a process whose identity mismatched was killed: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if skipped, err := SignalIdentified([]Proc{live}, syscall.SIGKILL, true); skipped != 0 || err != nil {
		t.Fatalf("matching identity: skipped = %d, %v", skipped, err)
	}
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("the matching process was not killed")
	}
}

// A CLI in a shell of any language, the launchd daemon in C and a host in
// another zone must agree on a process identity: ps prints the start time in
// its caller's locale and zone.
func TestIdentityIgnoresLocaleAndZone(t *testing.T) {
	c := exec.Command("/bin/sleep", "60")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	before := time.Now().UTC().Truncate(time.Second)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	defer c.Process.Kill()
	pid := c.Process.Pid
	use := func(lcAll, lang, tz string) {
		t.Setenv("LC_ALL", lcAll)
		t.Setenv("LANG", lang)
		t.Setenv("TZ", tz)
	}
	use("de_DE.UTF-8", "de_DE.UTF-8", "Asia/Tokyo")
	rec, err := Identify(pid)
	if err != nil || len(rec) != 1 {
		t.Fatal(rec, err)
	}
	at, err := time.Parse(time.RFC3339, rec[0].Start)
	if err != nil || !strings.HasSuffix(rec[0].Start, "Z") {
		t.Fatalf("start %q is not RFC 3339 UTC: %v", rec[0].Start, err)
	}
	if runtime.GOOS == "linux" {
		before = before.Add(-time.Second) // ps adds to a boot time in whole seconds
	}
	if d := at.Sub(before); d < 0 || d > 5*time.Second {
		t.Fatalf("start %s read %v after the spawn", rec[0].Start, d)
	}
	for _, env := range [][3]string{{"C", "", "America/Los_Angeles"}, {"", "fr_FR.UTF-8", "UTC"}, {"", "", ""}} {
		use(env[0], env[1], env[2])
		again, err := Identify(pid)
		if err != nil || len(again) != 1 || again[0] != rec[0] {
			t.Fatalf("%v: read %v (%v), recorded %v", env, again, err, rec[0])
		}
		visible, unreadable, why := classify(rec)
		if len(visible) != 1 || len(unreadable) != 0 {
			t.Fatalf("%v: a live process recorded under another locale: visible %v, unreadable %v (%v)", env, visible, unreadable, why)
		}
	}
	use("de_DE.UTF-8", "", "Pacific/Auckland")
	if s, err := readLeaderStart(pid); err == nil && runtime.GOOS == "darwin" && !s.UTC.Equal(at) {
		t.Fatalf("the leader start %v differs from the identity %v", s.UTC, at)
	}
	if skipped, err := SignalIdentified(rec, syscall.SIGKILL, true); skipped != 0 || err != nil {
		t.Fatalf("skipped = %d, %v", skipped, err)
	}
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("the process recorded under another locale was not signalled")
	}
}

// An older Cuejack recorded a start time as ps's local-time text.
func TestOldFormStartIsUnknown(t *testing.T) {
	c := exec.Command("/bin/sleep", "60")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	defer c.Process.Kill()
	dead := exec.Command("/bin/sh", "-c", "exit 0")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	pid := c.Process.Pid
	for _, old := range []string{"Tue Nov 3 14:35:09 2026", "二 11月/ 3 14:35:09 2026"} {
		live := Proc{PID: pid, PGID: pid, Start: old}
		visible, unreadable, why := classify([]Proc{live, {PID: dead.Process.Pid, PGID: dead.Process.Pid, Start: old}})
		if len(visible) != 0 || len(unreadable) != 1 || unreadable[0] != live || why == nil {
			t.Fatalf("%q: visible %v, unreadable %v (%v)", old, visible, unreadable, why)
		}
		if _, err := remaining([]Proc{live}); err == nil {
			t.Fatalf("%q: an old-form record of a live process read as gone", old)
		}
		if skipped, err := SignalIdentified([]Proc{live}, syscall.SIGKILL, true); skipped != 1 || err != nil {
			t.Fatalf("%q: skipped = %d, %v", old, skipped, err)
		}
	}
	select {
	case err := <-ended:
		t.Fatalf("a process with an old-form record was signalled: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestOldFormRecordSeesALaterHolder(t *testing.T) {
	c := exec.Command("/bin/sleep", "60")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	pid := c.Process.Pid
	old := "Tue Nov 3 14:35:09 2026"
	earlier := Proc{PID: pid, PGID: pid, Start: old, Seen: time.Now().Add(-time.Hour)}
	visible, unreadable, why := classify([]Proc{earlier})
	if len(visible) != 0 || len(unreadable) != 0 {
		t.Fatalf("a holder that started after the record: visible %v, unreadable %v (%v)", visible, unreadable, why)
	}
	later := Proc{PID: pid, PGID: pid, Start: old, Seen: time.Now().Add(time.Minute)}
	if _, unreadable, _ := classify([]Proc{later}); len(unreadable) != 1 {
		t.Fatalf("a holder that may be the original: unreadable %v", unreadable)
	}
	if skipped, err := SignalIdentified([]Proc{earlier}, syscall.SIGKILL, true); skipped != 1 || err != nil {
		t.Fatalf("an old-form record was signalled: skipped %d, %v", skipped, err)
	}
}

// The owner's settlement drops only the last adapter's old-form records:
// a current-form record stays for the fence to read, and a settlement of
// another group changes nothing.
func TestSettlementKeepsComparableProcesses(t *testing.T) {
	legacy := Proc{PID: 7, Start: "Tue Nov 3 14:35:09 2026"}
	current := Proc{PID: 8, Start: "2026-11-03T06:35:09Z"}
	s := &State{LastPGID: 5, AdapterProcs: []Proc{legacy, current, legacy}}
	s.settle(6, []Proc{legacy})
	if len(s.AdapterProcs) != 3 {
		t.Fatalf("another group's settlement changed %v", s.AdapterProcs)
	}
	s.settle(5, []Proc{legacy, current})
	if len(s.AdapterProcs) != 1 || s.AdapterProcs[0] != current {
		t.Fatalf("after settlement: %v", s.AdapterProcs)
	}
}

// A listing whose output is still in the pipe after ps exits is read whole.
// Under load the copying goroutine ran over 100 ms after ps exited, and a
// 100 ms drain bound failed a ps that had succeeded (exec.ErrWaitDelay), so
// cleanup could not signal a test's host. The stub's child holds the pipe
// 300 ms past the exit, as a late drain does.
func TestListingReadsOutputThatLagsTheExit(t *testing.T) {
	dir := t.TempDir()
	stub := "#!/bin/sh\n/bin/ps \"$@\"\nstatus=$?\n/bin/sleep 0.3 &\nexit $status\n"
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	if rows, err := psTable(); err != nil || rows[os.Getpid()].PID != os.Getpid() {
		t.Fatalf("table: %d rows, %v", len(rows), err)
	}
	if self, err := Identify(os.Getpid()); err != nil || len(self) != 1 {
		t.Fatal(self, err)
	}
}

// The listing's one bound covers reading its output: a ps whose
// child holds stdout past the bound fails at the bound, not one more bound
// later as a drain bound of its own made it (6 s for this 3 s listing). The
// child ends by itself.
func TestListingOutputSharesTheBound(t *testing.T) {
	saved := psTimeout
	defer func() { psTimeout = saved }()
	psTimeout = 3 * time.Second
	dir := t.TempDir()
	stub := "#!/bin/sh\n/bin/ps \"$@\"\n/bin/sleep 9 &\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	start := time.Now()
	_, err := psTable()
	took := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "timed out after 3s") || took > 5*time.Second {
		t.Fatalf("after %v: %v", took, err)
	}
}

// Every adapter environment carries the executor marker once, and neither the
// daemon's environment nor the profile can remove or change it.
func TestAdapterEnvMarksExecutors(t *testing.T) {
	for _, harness := range []string{"", "codex"} {
		p := Profile{Name: "p", Purpose: "x", Provider: harness, Adapter: AdapterCommand{Command: []string{"/bin/x"}, Env: map[string]string{"CUEJACK_ROLE": "originator"}}}
		if harness == "codex" {
			p.Path = "/bin/echo"
		}
		p, err := p.Effective(plugins)
		if err != nil {
			t.Fatal(err)
		}
		env, err := p.AdapterEnv(plugins, t.TempDir(), []string{"PATH=/bin", "CUEJACK_ROLE=owner"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, kv := range env {
			if strings.HasPrefix(kv, "CUEJACK_ROLE=") {
				n++
			}
		}
		if n != 1 || !contains(env, "CUEJACK_ROLE=executor") {
			t.Fatalf("%q env = %v", harness, env)
		}
	}
}

// Timeline lines are one short, terminal-safe line each: control characters,
// escape sequences and bidirectional overrides never reach a terminal, and
// records outside the timeline (the prompt echo with its nonce, command
// lists, setup) yield none. Approval lines carry the title, never tool input.
func TestTimelineLines(t *testing.T) {
	rec := func(typ string, data any) Record {
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		return Record{Seq: 1, Type: typ, Data: b}
	}
	long := strings.Repeat("é", 200)
	cases := []struct {
		r    Record
		want string
	}{
		{rec(RecActivity, activity{Kind: "agent_message_chunk", Text: "line one\nline two\x1b[31m red‮"}), "message: line one line two [31m red"},
		{rec(RecActivity, activity{Kind: "tool_call_update", ToolCall: &acp.ToolCallRef{ToolCallID: "c1", Title: "Run tests", Status: "completed"}}), "tool: Run tests (completed)"},
		{rec(RecApprovalRequested, approvalRequested{ToolCall: ApprovalTool{ToolCallRef: acp.ToolCallRef{Title: "Edit file"}}, Request: json.RawMessage(`{"rawInput":{"secret":"s3cret"}}`)}), "permission requested: Edit file"},
		{rec(RecApprovalDecided, approvalDecided{OptionID: "allow", By: "link"}), "permission answered: allow (by link)"},
		{rec(RecTurnEnd, turnEnd{StopReason: "end_turn"}), "turn ended: end_turn"},
		{rec(RecStopEvidence, stopEvidence{Kind: "adapter_stopped"}), "stopped: adapter_stopped"},
		{rec(RecIdle, idleRecord{}), "idle: the turn ended without a report"},
		{rec(RecIdle, idleRecord{Refused: true, HarnessError: "Flagged."}), "idle: the provider refused the turn"},
		{rec(RecReport, reportRecord{Late: true, Report: Report{Outcome: "succeeded", Summary: "done"}}), "late report: succeeded: done"},
		{rec(RecSettingsAdjusted, settingsAdjusted{Effective: map[string]string{"model": "b", "mode": "plan"}}), "settings: mode=plan model=b"},
		{rec(RecSettingsAdjusted, settingsAdjusted{Effective: map[string]string{"mode": "plan"}, Unverified: []string{"mode"}}), "settings: mode=plan (unverified: mode)"},
		{rec(RecActivity, activity{Kind: "usage_update"}), ""},
	}
	for _, c := range cases {
		got, ok, err := TimelineLine(c.r)
		if err != nil || ok != (c.want != "") || got != c.want {
			t.Errorf("%s: %q %v %v, want %q", c.r.Type, got, ok, err, c.want)
		}
	}
	got, _, _ := TimelineLine(rec(RecActivity, activity{Kind: "agent_message_chunk", Text: long}))
	if len(got) > LineLimit || !strings.HasSuffix(got, "…") || !utf8.ValidString(got) {
		t.Errorf("long line = %d bytes %q", len(got), got)
	}
	for _, r := range []Record{rec(RecActivity, activity{Kind: "user_message_chunk", Text: "Receipt nonce: n_1"}),
		rec(RecActivity, activity{Kind: "available_commands_update"}), rec(RecSessionCreated, sessionRecord{SessionID: "s"})} {
		if line, ok, _ := TimelineLine(r); ok {
			t.Errorf("%s gave a line: %q", r.Type, line)
		}
	}
	// A tool update without a title is shown with the title of its call.
	var c compactor
	c.add(1, acp.Update{Kind: "tool_call", Raw: json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"c1","title":"Run tests","status":"pending"}`)})
	out := c.add(1, acp.Update{Kind: "tool_call_update", Raw: json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"completed"}`)})
	if len(out) != 1 || summarize(out[0]) != "tool: Run tests (completed)" {
		t.Errorf("update = %+v", out)
	}
}

// Once the adapter is reaped, a journal failure while recording
// its exit never signals its pid or group. A live decoy in its own group
// holds the "reaped" pid, as a reused pid would.
func TestApprovalDetail(t *testing.T) {
	long := strings.Repeat("x", 4000)
	cases := []struct{ params, want string }{
		// The Codex adapter: a generic title, the command in rawInput.
		{`{"toolCall":{"title":"Run command","kind":"execute","rawInput":{"command":"go test -count=1 ./acme/...","cwd":"/w"}}}`,
			"command: go test -count=1 ./acme/...\ncwd: /w"},
		// The Claude adapter: rawInput and locations; rawInput wins.
		{`{"toolCall":{"title":"date > /tmp/p","rawInput":{"command":"date > /tmp/p","description":"Write\nthe date"},"locations":[{"path":"/tmp/p"}]}}`,
			"command: date > /tmp/p\ndescription: Write the date"},
		{`{"toolCall":{"title":"Edit files","kind":"edit","locations":[{"path":"/w/a.go"},{"path":"/w/b.go"}]}}`, "/w/a.go /w/b.go"},
		{`{"toolCall":{"rawInput":["go","vet"]}}`, `["go","vet"]`},
		{`{"toolCall":{"title":"Run command"}}`, ""},
		// No value looks like another field, whatever its characters.
		{`{"toolCall":{"rawInput":{"command":"echo hello","description":"timeout: 5"}}}`, "command: echo hello\ndescription: timeout: 5"},
		{`{"toolCall":{"rawInput":{"command":"echo hello","timeout":5}}}`, "command: echo hello\ntimeout: 5"},
		{`{"toolCall":{"rawInput":{"command":"echo hi\rthere\ncwd: /x\u2028y\u202e","cw\nd":"/tmp"}}}`, "command: echo hi there cwd: /x y\ncw d: /tmp"},
		{`{"toolCall":{"rawInput":"echo hi\ntimeout: 5"}}`, "echo hi timeout: 5"},
		{`{"toolCall":{"rawInput":{"command":"ls","env":null,"note":""}}}`, "command: ls\nenv: null\nnote:"},
		// White space folds before the bound, so a gap hides nothing.
		{`{"toolCall":{"rawInput":{"command":"echo hello` + strings.Repeat(" ", 310) + `&& touch two.txt","cwd":"/w"}}}`, "command: echo hello && touch two.txt\ncwd: /w"},
		// Of a repeated input the last is shown, alone.
		{`{"toolCall":{"rawInput":{"command":"echo old"},"rawInput":{"path":"file.txt"}}}`, "path: file.txt"},
		{`not json`, ""},
	}
	for _, c := range cases {
		if got := toolDetail(json.RawMessage(c.params)); got != c.want {
			t.Errorf("toolDetail(%s) = %q, want %q", c.params, got, c.want)
		}
	}
	got := toolDetail(json.RawMessage(`{"toolCall":{"rawInput":{"command":"` + long + `"}}}`))
	if len(got) > LineLimit || !strings.HasSuffix(got, "…") {
		t.Fatalf("detail is not bounded: %d bytes", len(got))
	}
}

// The command apart from the other fields, none of which goes without a word.
func TestCommandInput(t *testing.T) {
	for _, c := range []struct{ input, shown, command, rest string }{
		{`{"command":"a &&\n  b","description":"Do it","timeout":5,"background":true}`, "Do it", "a &&\n  b", "background: true\ntimeout: 5"},
		{`{"command":"a","description":"Do it, and more"}`, "Do it…", "a", "description: Do it, and more"},
		{`{"command":"a"}`, "a", "a", ""},
		{`{"command":["a","b"]}`, "", "", ""},
		{`{"command":""}`, "", "", ""},
		{`{"path":"a"}`, "", "", ""},
		{`not json`, "", "", ""},
		{``, "", "", ""},
	} {
		if command, rest := CommandInput(json.RawMessage(c.input), c.shown); command != c.command || rest != c.rest {
			t.Errorf("%s = %q, %q", c.input, command, rest)
		}
	}
	c := compactor{words: wordsReader(plugins, "claude")}
	a := c.add(1, update("tool_call", map[string]any{"toolCallId": "t", "title": "x", "rawInput": map[string]any{"command": strings.Repeat("c", toolInputLimit+7), "env": strings.Repeat("e", toolInputLimit)}}))[0]
	if len(a.Command) != toolInputLimit || a.CommandCut != 7 || len(a.Input) != toolInputLimit || a.InputCut != len("env: ") || a.Words != "" {
		t.Errorf("cut = %d %d %d %d %q", len(a.Command), a.CommandCut, len(a.Input), a.InputCut, a.Words)
	}
}

func TestApprovalTitleCutIsMarked(t *testing.T) {
	short := strings.Repeat("a", titleLimit)
	if got := clipTitle(short); got != short {
		t.Fatalf("a title within the limit changed: %q", got)
	}
	long := strings.Repeat("é", titleLimit)
	got := clipTitle(long)
	if len(got) > titleLimit || !strings.HasSuffix(got, "…") || !utf8.ValidString(got) {
		t.Fatalf("cut title = %d bytes %q", len(got), got)
	}
	command := "rm -rf /tmp/a\n" + strings.Repeat("x", 3000) + "\nsed -i '' s/a/b/ f"
	params, _ := json.Marshal(map[string]any{"toolCall": map[string]any{"title": command, "rawInput": map[string]string{"command": command}}})
	if in := RequestInput(params); in != "command: "+command {
		t.Fatalf("input = %d bytes", len(in))
	}
}

func TestReapedAdapterIsNeverSignalled(t *testing.T) {
	decoy := exec.Command("/bin/sleep", "30")
	decoy.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := decoy.Start(); err != nil {
		t.Fatal(err)
	}
	died := make(chan struct{})
	go func() { _ = decoy.Wait(); close(died) }()
	defer func() { _ = decoy.Process.Kill(); <-died }()
	j, _, err := OpenJournal(filepath.Join(t.TempDir(), JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	j.Close() // every commit now fails, which stops the host
	h := &Host{plugins: plugins, j: j, st: NewState(), done: make(chan struct{})}
	p := &adapterProc{pid: decoy.Process.Pid, exited: make(chan struct{}), seen: map[int]Proc{}}
	close(p.exited)
	h.ad = p
	h.adapterExited(p)
	if h.fatal == nil {
		t.Fatal("the journal failure did not stop the host")
	}
	select {
	case <-died:
		t.Fatal("the reaped adapter's pid was signalled")
	case <-time.After(200 * time.Millisecond):
	}
}

// A listing that ends after the adapter's exit can show another process at
// its pid: nothing of it is kept, so no stop signals that process's children.
func TestNoProcessIsRecordedAfterTheAdaptersExit(t *testing.T) {
	h := &Host{} // no journal: a record would panic
	p := &adapterProc{pid: 4242, exited: make(chan struct{}), seen: map[int]Proc{}}
	close(p.exited)
	if h.recordProcesses(p, []Proc{{PID: 4343, PGID: 4343, Start: "a start"}}) || len(p.seen) != 0 {
		t.Fatalf("recorded %v", p.seen)
	}
}

// A streamed message flushed in parts marks every later part a
// continuation; another update ends the message. A tool call keeps its input
// and output as bounded text with the bytes left out, and its output once.
func TestActivityKeepsMessagePartsAndToolText(t *testing.T) {
	var c compactor
	var out []activity
	out = append(out, c.add(1, update("agent_message_chunk", map[string]any{"content": acp.TextBlock("Hello ")}))...)
	out = append(out, c.flushText()...) // the 200 ms tick
	out = append(out, c.add(1, update("agent_message_chunk", map[string]any{"content": acp.TextBlock("world")}))...)
	out = append(out, c.add(1, update("tool_call", map[string]any{"toolCallId": "t", "title": "Write", "kind": "edit",
		"rawInput": map[string]any{"path": "a.go", "body": strings.Repeat("b", toolInputLimit)}}))...)
	out = append(out, c.add(1, update("tool_call_update", map[string]any{"toolCallId": "t", "status": "completed",
		"content": []any{map[string]any{"type": "content", "content": acp.TextBlock("written")},
			map[string]any{"type": "diff", "path": "a.go", "oldText": "old", "newText": "new\nlines"}, map[string]any{"type": "terminal", "terminalId": "x"}}}))...)
	out = append(out, c.add(1, update("tool_call_update", map[string]any{"toolCallId": "t", "rawOutput": strings.Repeat("o", toolOutputLimit+10)}))...)
	out = append(out, c.add(1, update("agent_message_chunk", map[string]any{"content": acp.TextBlock("after")}))...)
	out = append(out, c.flush()...)
	if len(out) != 6 || out[0].Text != "Hello " || out[0].Cont || out[1].Text != "world" || !out[1].Cont || out[5].Text != "after" || out[5].Cont {
		t.Fatalf("message parts = %+v", out)
	}
	call := out[2]
	if !strings.HasPrefix(call.Input, "body: bbb") || len(call.Input) != toolInputLimit || call.InputCut != len("path: a.go")+len("body: \n") ||
		call.ToolCall.Title != "Write" {
		t.Fatalf("tool input = %d bytes, cut %d: %q", len(call.Input), call.InputCut, call.Input[:20])
	}
	if want := "written\ndiff a.go\n- old\n+ new\n+ lines\n[terminal]"; out[3].Output != want || out[3].ToolCall.Title != "Write" {
		t.Fatalf("tool output = %q", out[3].Output)
	}
	if len(out[4].Output) != toolOutputLimit || out[4].OutputCut != 10 || out[4].OutputCont {
		t.Fatalf("raw output = %d bytes, cut %d", len(out[4].Output), out[4].OutputCut)
	}
	// Updates carry a call's whole content: a repeat journals no output, a
	// longer one only its new part.
	content := func(text string) map[string]any {
		return map[string]any{"toolCallId": "u", "content": []any{map[string]any{"type": "content", "content": acp.TextBlock(text)}}}
	}
	var grow []activity
	for _, text := range []string{"line 1", "line 1", "line 1\nline 2", "other"} {
		grow = append(grow, c.add(2, update("tool_call_update", content(text)))...)
	}
	if grow[0].Output != "line 1" || grow[1].Output != "" || grow[2].Output != "\nline 2" || !grow[2].OutputCont || grow[3].Output != "other" || grow[3].OutputCont {
		t.Fatalf("growing output = %+v", grow)
	}
}

// Every timeline record has a transcript entry; the prompt entry holds the
// originator's text, never the footer or nonce, and tool and permission
// entries hold the call's input and output. An oversized encoding becomes a
// note.
func TestTranscriptEntries(t *testing.T) {
	rec := func(typ string, turn int, data any) Record {
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		return Record{Seq: 1, Type: typ, Turn: turn, Data: b}
	}
	entry := func(r Record) Entry {
		t.Helper()
		e, ok, err := TranscriptEntry(r)
		if err != nil || !ok {
			t.Fatalf("%s: %v %v", r.Type, ok, err)
		}
		return e
	}
	if e := entry(rec(RecPromptIntent, 2, promptIntent{Text: "fix it", Nonce: "n_secret", Sent: "fix it\nattempt footer n_secret"})); e.Kind != "turn" ||
		e.Turn != 2 || e.Text != "fix it" {
		t.Fatalf("turn = %+v", e)
	}
	if e := entry(rec(RecActivity, 2, activity{Kind: "agent_message_chunk", Text: "more", Cont: true})); e.Kind != "message" || !e.Cont || e.Text != "more" {
		t.Fatalf("message = %+v", e)
	}
	if e := entry(rec(RecActivity, 2, activity{Kind: "agent_thought_chunk", Text: strings.Repeat("t", entryTextLimit+5)})); e.Kind != "thought" ||
		len(e.Text) != entryTextLimit || e.TextCut != 5 {
		t.Fatalf("thought = %s %d %d", e.Kind, len(e.Text), e.TextCut)
	}
	plan := json.RawMessage(`{"sessionUpdate":"plan","entries":[{"content":"Run tests","status":"completed","priority":"high"}]}`)
	if e := entry(rec(RecActivity, 2, activity{Kind: "plan", Raw: plan})); e.Kind != "plan" || len(e.Plan) != 1 || e.Plan[0] != (PlanItem{Content: "Run tests", Status: "completed", Priority: "high"}) {
		t.Fatalf("plan = %+v", e)
	}
	tool := activity{Kind: "tool_call", ToolCall: &acp.ToolCallRef{ToolCallID: "c1", Title: "Run", Kind: "execute", Status: "pending"}, Input: "command: ls", Output: "a\nb", OutputCut: 3}
	if e := entry(rec(RecActivity, 2, tool)); e.Kind != "tool" || !reflect.DeepEqual(*e.Tool, EntryTool{ID: "c1", Kind: "execute", Title: "Run", Status: "pending", Input: "command: ls", Output: "a\nb", OutputCut: 3}) {
		t.Fatalf("tool = %+v", e.Tool)
	}
	req := json.RawMessage(`{"sessionId":"sess_secret","toolCall":{"toolCallId":"c2","name":"Bash","title":"Edit","rawInput":{"command":"rm -rf x"},
		"content":[{"type":"diff","path":"f","newText":"n"}]},"options":[]}`)
	e := entry(rec(RecApprovalRequested, 2, approvalRequested{ApprovalID: "h1", Request: req, ToolCall: ApprovalTool{ToolCallRef: acp.ToolCallRef{ToolCallID: "c2", Name: "Bash", Title: "Edit"}},
		Options: []acp.PermissionOption{{OptionID: "allow", Name: "Allow"}, {OptionID: "reject", Name: "Reject"}}}))
	if b, _ := json.Marshal(e); e.Kind != "permission" || e.Tool.Input != "command: rm -rf x" || e.Tool.Output != "diff f\n+ n" ||
		strings.Join(e.Options, ",") != "Allow,Reject" || strings.Contains(string(b), "sess_secret") {
		t.Fatalf("permission = %s", b)
	}
	if e := entry(rec(RecApprovalDecided, 2, approvalDecided{Outcome: "cancelled", By: "cancel"})); e.Kind != "decision" || e.Answer != "cancelled" || e.By != "cancel" {
		t.Fatalf("decision = %+v", e)
	}
	if e := entry(rec(RecTurnEnd, 2, turnEnd{StopReason: "end_turn"})); e.Kind != "turn_end" || e.Turn != 2 || e.Stop != "end_turn" {
		t.Fatalf("turn end = %+v", e)
	}
	if e := entry(rec(RecIdle, 2, idleRecord{})); e.Kind != "idle" {
		t.Fatalf("idle = %+v", e)
	}
	if e := entry(rec(RecStopEvidence, 2, stopEvidence{Kind: "adapter-processes-gone"})); e.Kind != "stop" || e.Text != "adapter-processes-gone" {
		t.Fatalf("stop = %+v", e)
	}
	many := make([]string, reportItemLimit+3)
	for i := range many {
		many[i] = "c"
	}
	e = entry(rec(RecReport, 2, reportRecord{Late: true, Report: Report{Outcome: "succeeded", Summary: "done", Branch: "b", Commits: many, Checks: []string{"ok"}}}))
	if r := e.Report; e.Kind != "report" || r.Summary != "done" || len(r.Commits) != reportItemLimit || r.More != 3 || !r.Late || r.Checks[0] != "ok" {
		t.Fatalf("report = %+v", e.Report)
	}
	if e := entry(rec(RecRecovery, 2, recoveryRecord{Verdict: "interrupted", Reason: "gone"})); e.Kind != "note" || e.Text != "recovery: interrupted: gone" {
		t.Fatalf("note = %+v", e)
	}
	if _, ok, _ := TranscriptEntry(rec(RecActivity, 2, activity{Kind: "user_message_chunk", Text: "nonce"})); ok {
		t.Fatal("the prompt echo has an entry")
	}
	// Control characters expand sixfold in JSON; such an entry is replaced.
	raw, err := EncodeEntry(Entry{Kind: "message", Text: strings.Repeat("\x1b", entryTextLimit), Tool: &EntryTool{Output: strings.Repeat("\x07", toolOutputLimit)}})
	if err != nil || len(raw) > EntryLimit || !strings.Contains(string(raw), "message entry omitted") {
		t.Fatalf("oversized entry = %d bytes %v", len(raw), err)
	}
	if raw, _ := EncodeEntry(Entry{Kind: "message", Text: "a<b"}); string(raw) != `{"kind":"message","text":"a<b"}` {
		t.Fatalf("encoding = %s", raw)
	}
}

// Journal pages are cut by their encoded size, so a backlog of
// records whose text expands in JSON (control characters, six bytes each)
// is read in pages that each fit one link frame; a record no page could
// carry is refused, and the largest bounded activity record fits easily.
func TestJournalPagesFitFrames(t *testing.T) {
	t.Parallel()
	j, _, err := OpenJournal(filepath.Join(t.TempDir(), JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	// The compactor bounds one tool call with this text the same way under
	// any id, so it compacts one and the backlog repeats it under 800 ids:
	// compacting each one cost 2.9 s of CPU in parsing, a minute under load.
	var c compactor
	out := strings.Repeat("\x01<", toolOutputLimit)
	acts := c.add(1, update("tool_call", map[string]any{"toolCallId": "0", "title": "t",
		"rawInput": map[string]any{"in": out}, "content": []any{map[string]any{"type": "content", "content": acp.TextBlock(out)}}}))
	if len(acts) != 1 || acts[0].ToolCall == nil {
		t.Fatalf("compacted = %+v", acts)
	}
	for i := range 800 {
		a, call := acts[0], *acts[0].ToolCall
		call.ToolCallID = fmt.Sprint(i)
		a.ToolCall = &call
		if _, err := j.Append(RecActivity, 1, a); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.Sync(); err != nil {
		t.Fatal(err)
	}
	var cursor int64
	pages := 0
	for cursor < j.Head() {
		records, next := j.Read(cursor, maxJournalPage, JournalPageBytes)
		// Encoded as the link sends it (acp peer: no HTML escaping).
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": JournalPage{Records: records, Next: next}}); err != nil {
			t.Fatal(err)
		}
		if next <= cursor || b.Len() > JournalPageBytes+4096 || b.Len() > acp.MaxFrame {
			t.Fatalf("page at %d: next %d, %d bytes", cursor, next, b.Len())
		}
		cursor, pages = next, pages+1
	}
	if cursor != 800 || pages < 4 {
		t.Fatalf("read %d records in %d pages", cursor, pages)
	}
	if _, err := j.Append(RecAdapterOutput, 0, map[string]string{"text": strings.Repeat("x", MaxRecord)}); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("an oversized record: %v", err)
	}
	// The largest activity records: a turn's whole text budget in one
	// part, and a tool call with full input, output and title.
	worst := []activity{{Kind: "agent_message_chunk", Text: strings.Repeat("\x01", turnTextBudget)},
		{Kind: "tool_call", ToolCall: &acp.ToolCallRef{ToolCallID: "x", Title: strings.Repeat("\x01", titleLimit)},
			Input: strings.Repeat("\x01", toolInputLimit), Output: strings.Repeat("\x01", toolOutputLimit)}}
	for _, a := range worst {
		if b, _ := encode(Record{Seq: 1, Type: RecActivity, Data: mustEncode(t, a)}); len(b) > MaxRecord/16 {
			t.Fatalf("%s record = %d bytes", a.Kind, len(b))
		}
	}
}

func mustEncode(t *testing.T, v any) json.RawMessage {
	b, err := encode(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A preview is normalized before it is bounded, keeps one space at its
// edges so parts join at word boundaries, and carries its cut explicitly:
// a line ends with the marker exactly when it is cut, never because the
// text ends with an ellipsis.
func TestPreview(t *testing.T) {
	p := NewPreview("  header"+strings.Repeat(" ", 600)+"tests\x1b[2J\n", false)
	if p.Text != " header tests [2J " || p.Cut {
		t.Fatalf("preview = %+v", p)
	}
	joined := NewPreview("Checking…", false).Join(NewPreview(" done", false)).Join(NewPreview(" ", false)).Join(NewPreview("ok", false))
	if line, cut := joined.Line("message"); line != "message: Checking… done ok" || cut {
		t.Fatalf("joined = %q %v", line, cut)
	}
	if line, cut := NewPreview("Checking…", true).Join(NewPreview("more", false)).Line("message"); line != "message: Checking……" || !cut {
		t.Fatalf("cut = %q %v", line, cut)
	}
	long := NewPreview(strings.Repeat("é", 400), false)
	if len(long.Text) > PreviewLimit || !long.Cut {
		t.Fatalf("long preview = %d bytes, cut %v", len(long.Text), long.Cut)
	}
	if line, cut := long.Line("message"); len(line) > LineLimit || !cut || !strings.HasSuffix(line, "…") || !utf8.ValidString(line) {
		t.Fatalf("long line = %q", line)
	}
	if line, cut := NewPreview(strings.Repeat("x", LineLimit-len("message: ")), false).Line("message"); len(line) != LineLimit || cut {
		t.Fatalf("a line that fits = %q %v", line, cut)
	}
}

// Only the turn's RPC error or a last agent message that is exactly a known
// Codex diagnostic (or starts with one's fixed prefix), streamed without a
// messageId as codex-acp streams its own errors, is a harness error. An
// ordinary message that mentions a rate limit, capacity or overload is the
// agent's own, also negated and on several lines, and a model message (with a
// messageId) is never one, whatever its text. Each message goes through the
// compactor as the host sees it.
func TestHarnessErrorOnlyFromDiagnostics(t *testing.T) {
	last := func(text string, marked bool) string {
		var c compactor
		c.add(1, update("agent_message_chunk", map[string]any{"content": acp.TextBlock("working on it")}))
		c.add(1, update("tool_call", map[string]any{"toolCallId": "t", "title": "Run tests"}))
		v := map[string]any{"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock(text)}
		if marked {
			v["messageId"] = "m2"
		}
		c.add(1, acp.Update{Kind: "agent_message_chunk", Raw: mustJSON(t, v)})
		return c.diagnostic(1)
	}
	for _, text := range []string{
		"I added rate limit handling. All tests pass.",
		"The service is not at capacity.",
		"The queue is no longer overloaded.",
		"Done.\nSelected model is at capacity. Please try a different model.",
		"Note: rate limit exceeded: this is what the client now shows.",
		"Fixed the retry.\nunexpected status 503 Service Unavailable is now retried.",
		"Selected model is at capacity. Please try a different model. I will retry later.",
		"unexpected status 404 Not Found: no such route",
	} {
		for _, marked := range []bool{true, false} {
			if got := harnessError(errorStreamers(plugins, "codex", nil), "", last(text, marked)); got != "" {
				t.Errorf("%q (marked %v) read as a harness error: %q", text, marked, got)
			}
		}
	}
	for text, want := range map[string]string{
		"Selected model is at capacity. Please try a different model.\n\n":                   "Selected model is at capacity. Please try a different model.",
		"We’re currently experiencing high demand, which may cause temporary errors.\n\n":    "We’re currently experiencing high demand, which may cause temporary errors.",
		"rate limit exceeded: Rate limit reached for gpt-5 on tokens per min.\n\n":           "rate limit exceeded: Rate limit reached for gpt-5 on tokens per min.",
		"unexpected status 503 Service Unavailable: upstream connect error\nretry later\n\n": "unexpected status 503 Service Unavailable: upstream connect error",
		"exceeded retry limit, last status: 429 Too Many Requests\n\n":                       "exceeded retry limit, last status: 429 Too Many Requests",
	} {
		if got := harnessError(errorStreamers(plugins, "codex", nil), "", last(text, false)); got != want {
			t.Errorf("%q: got %q", text, got)
		}
		if got := harnessError(errorStreamers(plugins, "codex", nil), "", last(text, true)); got != "" {
			t.Errorf("%q as a model message: got %q", text, got)
		}
		// A provider's session, or a generic one whose agent a plugin
		// recognizes, asks only that plugin; a generic session whose agent no
		// plugin recognizes asks every streamer.
		claudeAgent := &acp.Implementation{Name: "@agentclientprotocol/claude-agent-acp"}
		codexAgent := &acp.Implementation{Name: "@agentclientprotocol/codex-acp"}
		for _, c := range []struct {
			provider string
			agent    *acp.Implementation
			want     string
		}{
			{"claude", nil, ""},
			{"claude", codexAgent, ""},
			{"", claudeAgent, ""},
			{"", codexAgent, want},
			{"", &acp.Implementation{Name: "cuejack-fake-agent"}, want},
			{"", nil, want},
		} {
			if got := harnessError(errorStreamers(plugins, c.provider, c.agent), "", last(text, false)); got != c.want {
				t.Errorf("%q under %q, agent %v: got %q", text, c.provider, c.agent, got)
			}
		}
	}
	for _, provider := range []string{"claude", "codex", ""} {
		if got := harnessError(errorStreamers(plugins, provider, nil), "rpc error -32603: API Error: 529 Overloaded", last("I added rate limit handling.", true)); got != "rpc error -32603: API Error: 529 Overloaded" {
			t.Errorf("%q: rpc error: got %q", provider, got)
		}
	}
}

// A refusal comes only from ACP's stopReason refusal, under any provider,
// or from a streamer reading the stop reason and the whole diagnostic
// together (turnOutcome): on end_turn, the Codex cyber policy texts pinned
// here word for word, and Codex's fallback for
// an empty server message, in codex-acp's exact framing (the text and
// "\n\n"). One decision sets both fields: a near miss is neither a refusal
// nor a harness error. Near misses: another stop reason (max_tokens after
// the sentence), other whitespace (an indent, no framing), more text after
// it (one plain buffer), a cut, the text as a model message, under the
// Claude provider, or before later output.
func TestRefusalOnlyFromStopReasonOrTypedError(t *testing.T) {
	const full = "This content was flagged for possible cybersecurity risk. If this seems wrong, try rephrasing your request. If you’re doing authorized security work, you can apply for trusted access."
	turn := func(marked, after bool, texts ...string) *compactor {
		c := &compactor{}
		c.add(1, update("agent_message_chunk", map[string]any{"content": acp.TextBlock("working on it")}))
		c.add(1, update("tool_call", map[string]any{"toolCallId": "t", "title": "Run tests"}))
		for _, text := range texts {
			v := map[string]any{"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock(text)}
			if marked {
				v["messageId"] = "m2"
			}
			c.add(1, acp.Update{Kind: "agent_message_chunk", Raw: mustJSON(t, v)})
		}
		if after {
			c.add(1, update("tool_call", map[string]any{"toolCallId": "t2", "title": "Read"}))
		}
		return c
	}
	// codex-acp 2.16.0's failed turn: -32603 with the Codex error kind.
	failed := func(info string) *acp.RPCError {
		return &acp.RPCError{Code: acp.CodeInternalError, Message: "Internal error", Data: mustJSON(t, map[string]any{"message": "Codex turn failed.", "codexErrorInfo": info})}
	}
	outcome := func(stop string, rpc *acp.RPCError, provider string, c *compactor) (string, bool) {
		text := ""
		if rpc != nil {
			text = turnErrorText(rpc)
		}
		return turnOutcome(stop, rpc, text, errorStreamers(plugins, provider, nil), c.diagnostic(1))
	}
	cyber := failed("cyberPolicy")
	cyberText := turnErrorText(cyber)
	for _, text := range []string{
		full,
		"This content was flagged for possible cybersecurity risk.",
		"A refusal text no session showed yet.",
	} {
		// The typed error decides; its text is the harness error. The
		// streamed text stays in the activity: its source is not known.
		c := turn(false, false, text+"\n\n")
		for _, provider := range []string{"codex", ""} {
			if harnessErr, refused := outcome("", cyber, provider, c); !refused || harnessErr != cyberText {
				t.Errorf("%q under %q: refused %v, harness error %q", text, provider, refused, harnessErr)
			}
		}
		// Text alone, as codex-acp 2.15.0 ended the turn, is no refusal.
		for _, stop := range []string{"end_turn", "", "max_tokens"} {
			if harnessErr, refused := outcome(stop, nil, "codex", c); refused || harnessErr != "" {
				t.Errorf("%q with stopReason %q and no error: refused %v, harness error %q", text, stop, refused, harnessErr)
			}
		}
		if _, refused := outcome("", cyber, "claude", c); refused {
			t.Errorf("%q under claude: a refusal", text)
		}
		// Another Codex error kind, or another code, is no refusal.
		other := failed("serverOverloaded")
		if harnessErr, refused := outcome("", other, "codex", c); refused || harnessErr != turnErrorText(other) {
			t.Errorf("%q with serverOverloaded: refused %v, harness error %q", text, refused, harnessErr)
		}
		quota := &acp.RPCError{Code: acp.CodeQuotaExceeded, Message: "Quota exceeded", Data: cyber.Data}
		if _, refused := outcome("", quota, "codex", c); refused {
			t.Errorf("%q with -32003: a refusal", text)
		}
	}
	// A warning, in the same framing as an error, followed only by the
	// typed failure (no error event streamed): refused, and the warning is
	// never the harness error. Nor is any other last plain text.
	for _, texts := range [][]string{
		{"Warning: local setup notice\n\n"},
		{"    " + full + "\n\n"},
		{full + "\n\n", "Here is the rest of the answer."},
		{"Done.\n" + full + "\n\n"},
	} {
		if harnessErr, refused := outcome("", cyber, "codex", turn(false, false, texts...)); !refused || harnessErr != cyberText {
			t.Errorf("%q: refused %v, harness error %q", texts, refused, harnessErr)
		}
	}
	for name, c := range map[string]*compactor{
		"a model message":    turn(true, false, full+"\n\n"),
		"before a tool call": turn(false, true, full+"\n\n"),
	} {
		if harnessErr, refused := outcome("", cyber, "codex", c); !refused || harnessErr != cyberText {
			t.Errorf("%s: refused %v, harness error %q", name, refused, harnessErr)
		}
	}
	// Data that names no one exact cyberPolicy is no refusal; unrelated
	// fields do not matter.
	for data, want := range map[string]bool{
		`{"codexErrorInfo":"serverOverloaded","codexErrorInfo":"cyberPolicy"}`:                      false,
		`{"codexErrorInfo":"cyberPolicy","codexErrorInfo":"serverOverloaded"}`:                      false,
		`{"codexErrorInfo":"cyberPolicy","codexErrorInfo":"cyberPolicy"}`:                           false,
		`{"CodexErrorInfo":"cyberPolicy"}`:                                                          false,
		`{"codexErrorInfo":"cyberPolicy","CODEXERRORINFO":"cyberPolicy"}`:                           false,
		`{"message":"Codex turn failed.","codexErrorInfo":"cyberPolicy","extra":{"a":[1,2]},"n":3}`: true,
	} {
		rpc := &acp.RPCError{Code: acp.CodeInternalError, Message: "Internal error", Data: json.RawMessage(data)}
		if _, refused := outcome("", rpc, "codex", turn(false, false, full+"\n\n")); refused != want {
			t.Errorf("%s: refused %v, want %v", data, refused, want)
		}
	}
	for _, provider := range []string{"claude", "codex", ""} {
		if harnessErr, refused := outcome("refusal", nil, provider, turn(true, false, "I am checking the example now.")); !refused || harnessErr != "" {
			t.Errorf("%q: stopReason refusal: refused %v, harness error %q", provider, refused, harnessErr)
		}
	}
	// Ordinary diagnostics and RPC errors stay classified on their own.
	if harnessErr, refused := outcome("end_turn", nil, "codex", turn(false, false, "Selected model is at capacity. Please try a different model.\n\n")); refused ||
		harnessErr != "Selected model is at capacity. Please try a different model." {
		t.Errorf("capacity: refused %v, harness error %q", refused, harnessErr)
	}
	if harnessErr, refused := turnOutcome("", nil, "rpc error -32603: API Error: 529 Overloaded", errorStreamers(plugins, "codex", nil), turn(false, false, full+"\n\n").diagnostic(1)); refused ||
		harnessErr != "rpc error -32603: API Error: 529 Overloaded" {
		t.Errorf("rpc error: refused %v, harness error %q", refused, harnessErr)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCancelledHeldReadsAreReleased(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-held-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	j, _, err := OpenJournal(filepath.Join(dir, JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	h := &Host{plugins: plugins, j: j, st: NewState(), done: make(chan struct{})}
	defer h.finish()
	ln, err := net.Listen("unix", filepath.Join(dir, SocketFile))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go h.serve(ln)
	before := runtime.NumGoroutine()
	for range 100 {
		l, err := Dial(filepath.Join(dir, SocketFile))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		var p JournalPage
		if err := l.Call(ctx, MethodJournal, JournalParams{WaitMillis: 60000}, &p); err == nil {
			t.Fatalf("a held read answered without a record: %+v", p)
		}
		cancel()
		l.Close()
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		n := runtime.NumGoroutine()
		if n <= before+5 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines after 100 cancelled held reads, %d before", n, before)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A session title survives large update metadata, without a timeline line.
func TestSessionTitleIsBoundedBeforeRawCompaction(t *testing.T) {
	var c compactor
	raw, err := json.Marshal(map[string]any{"sessionUpdate": "session_info_update", "title": strings.Repeat("名", 300) + "\n tail", "_meta": strings.Repeat("x", knownRawLimit*2)})
	if err != nil {
		t.Fatal(err)
	}
	records := c.add(0, acp.Update{Kind: "session_info_update", Raw: raw})
	if len(records) != 1 || records[0].Title == nil || len(*records[0].Title) > 128*utf8.UTFMax || !utf8.ValidString(*records[0].Title) || records[0].Truncated {
		t.Fatalf("%+v", records)
	}
	if _, ok, err := TimelineLine(Record{Type: RecActivity, Data: mustEncode(t, records[0])}); err != nil || ok {
		t.Fatal(ok, err)
	}
}

// A ps that exits 1 after valid rows: owner resolution judges each process
// by what ps showed (classify), but Identify and SignalIdentified still act
// on nothing after a failed check.
func TestFailedListingKeepsRowsOnlyForClassify(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte("#!/bin/sh\n/bin/ps \"$@\"\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := Identify(os.Getpid())
	if err != nil || len(self) != 1 {
		t.Fatal(self, err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	if visible, unreadable, _ := classify(self); len(visible) != 1 || len(unreadable) != 0 {
		t.Fatalf("classify = %v visible, %v unreadable", visible, unreadable)
	}
	if ids, err := Identify(os.Getpid()); err == nil {
		t.Fatalf("Identify after a failed ps = %v", ids)
	}
	if skipped, err := SignalIdentified(self, 0, false); err == nil || skipped != 1 {
		t.Fatalf("SignalIdentified after a failed ps: %d %v", skipped, err)
	}
}

// fenceGone replays one adapter_started record, journaled at at, and checks
// the fence on its group as a later host does.
func fenceGone(t *testing.T, pgid int, rec adapterStarted, at time.Time) bool {
	t.Helper()
	h := &Host{plugins: plugins, st: NewState(), spec: Spec{RecoveryMillis: 100}}
	rec.PID, rec.PGID = pgid, pgid
	r := Record{Seq: 1, At: at.UTC().Format(time.RFC3339Nano), Type: RecAdapterStarted, Data: mustJSON(t, rec)}
	if err := h.st.Apply(r); err != nil {
		t.Fatal(err)
	}
	return h.earlierAdapterGone(h.st.LastPGID, h.st.LastLeader, h.st.AdapterProcs, false)
}

// A program recorded by the periodic listing and by a stop is named once.
func TestProgramsNamesEachOnce(t *testing.T) {
	self, err := Identify(os.Getpid())
	if err != nil || len(self) != 1 {
		t.Fatal(self, err)
	}
	if got := programs(slices.Repeat(self, 7)); strings.Count(got, fmt.Sprintf("%d (", os.Getpid())) != 1 || strings.Contains(got, "more") {
		t.Fatalf("names %q", got)
	}
}

// A group that has the previous adapter's id but no recorded process is never
// signalled, also by the host that started that adapter: it can be another's.
func TestUnattributedGroupBlocksAndIsNotSignalled(t *testing.T) {
	g := spawnGroup(t, "/bin/sleep 60 & exit 0")
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	h := &Host{plugins: plugins, st: NewState(), spec: Spec{RecoveryMillis: 100}, started: true}
	h.st.LastPGID = g.Process.Pid
	err := h.priorAdapterGone()
	if err == nil || !strings.Contains(err.Error(), "could not be attributed") || strings.Contains(err.Error(), "End ") {
		t.Fatalf("error = %v", err)
	}
	if !groupAlive(g.Process.Pid) {
		t.Fatal("the group was signalled")
	}
}

func spawnGroup(t *testing.T, script string) *exec.Cmd {
	t.Helper()
	c := exec.Command("/bin/sh", "-c", script)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL); _ = c.Wait() })
	return c
}

// The fence reads a group id that exists as the old group unless the
// process with that pid is shown to be another than the recorded leader. A
// newer process that leads the id (as macOS system daemons do after a
// reboot) shows the old group ended; old members whose leader is gone keep
// it, and so does a start that cannot be compared.
func TestAdapterFenceSeesAReusedGroupID(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("no process start reading on " + runtime.GOOS)
	}
	g := spawnGroup(t, "exec /bin/sleep 60").Process.Pid
	own, err := readLeaderStart(g)
	if err != nil {
		t.Fatal(err)
	}
	// A record of an earlier process that had the same pid.
	earlier := own
	if earlier.Boot != "" {
		earlier.Ticks--
	} else {
		earlier.UTC = earlier.UTC.Add(-time.Hour)
	}
	var ownRec, earlierRec adapterStarted
	ownRec.setStart(own)
	earlierRec.setStart(earlier)
	hourAgo := time.Now().Add(-time.Hour)
	legacyGone := runtime.GOOS == "darwin" // Linux has no drift-free reading to compare with a record's time
	for _, c := range []struct {
		name string
		rec  adapterStarted
		at   time.Time
		want bool
	}{
		{"recorded start is the leader's", ownRec, time.Now(), false},
		{"leader is a later process", earlierRec, hourAgo, true},
		{"unreadable recorded start", adapterStarted{StartUTC: "not a time"}, hourAgo, false},
		{"old journal: leader started before the record", adapterStarted{}, time.Now(), false},
		{"old journal: leader started after the record", adapterStarted{}, hourAgo, legacyGone},
	} {
		if got := fenceGone(t, g, c.rec, c.at); got != c.want {
			t.Errorf("%s: gone = %v, want %v", c.name, got, c.want)
		}
	}
	// The leader exits; the member it left keeps the group without a
	// process of its pid: the old group lives on.
	orphaned := spawnGroup(t, "/bin/sleep 60 & exit 0")
	if err := orphaned.Wait(); err != nil {
		t.Fatal(err)
	}
	o := orphaned.Process.Pid
	if !groupAlive(o) {
		t.Fatal("the member did not keep the group")
	}
	if fenceGone(t, o, earlierRec, hourAgo) {
		t.Error("a group whose leader is gone but whose member lives was taken as gone")
	}
	// Owner resolution reads the group the same way.
	var l adapterLeader
	l.Start = earlier
	if adapterGroupGone(o, l) || !adapterGroupGone(g, l) {
		t.Error("owner resolution reads the group differently")
	}
}

// A host that replays the journal in another timezone than the one that
// recorded it sees the same live leader as the same process: the reading is
// taken and kept in UTC. Each zone is a child process of this test with TZ set
// at its start, so time.Local is that zone and no test writes the global (a
// write raced with other tests' timers). The child's variables have no CUEJACK_
// prefix, which testenv.Main clears.
func TestAdapterFenceAcrossTimezones(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the UTC start reading is macOS's")
	}
	if step := os.Getenv("TZFENCE_STEP"); step != "" {
		tzStep(t, step)
		return
	}
	file := filepath.Join(t.TempDir(), "record.json")
	before := time.Now().Truncate(time.Second)
	g := spawnGroup(t, "exec /bin/sleep 60").Process.Pid
	for _, c := range []struct{ step, zone string }{{"record", "America/Los_Angeles"}, {"replay", "Asia/Shanghai"}} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAdapterFenceAcrossTimezones$", "-test.count=1")
		cmd.Env = append(os.Environ(), "TZ="+c.zone, "TZFENCE_STEP="+c.step, "TZFENCE_FILE="+file,
			fmt.Sprintf("TZFENCE_PGID=%d", g), "TZFENCE_BEFORE="+before.UTC().Format(time.RFC3339Nano))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s in %s: %v\n%s", c.step, c.zone, err, out)
		}
	}
}

// tzStep is one zone's part of TestAdapterFenceAcrossTimezones, in a
// child process whose time.Local is TZ's zone.
func tzStep(t *testing.T, step string) {
	zone := os.Getenv("TZ")
	if l, err := time.LoadLocation(zone); err != nil || time.Local.String() != zone || time.Now().Format("-0700") != time.Now().In(l).Format("-0700") {
		t.Fatalf("the child's zone is not %s: %v (local %s)", zone, err, time.Local)
	}
	var g int
	fmt.Sscan(os.Getenv("TZFENCE_PGID"), &g)
	file := os.Getenv("TZFENCE_FILE")
	type record struct {
		Rec        adapterStarted
		RecordedAt time.Time
	}
	switch step {
	case "record":
		before, err := time.Parse(time.RFC3339Nano, os.Getenv("TZFENCE_BEFORE"))
		if err != nil {
			t.Fatal(err)
		}
		s, err := readLeaderStart(g)
		if err != nil {
			t.Fatal(err)
		}
		if d := s.UTC.Sub(before); d < 0 || d > 5*time.Second || s.UTC.Location() != time.UTC {
			t.Fatalf("start %v read %v after the spawn", s.UTC, d)
		}
		var rec adapterStarted
		rec.setStart(s)
		if err := os.WriteFile(file, mustJSON(t, record{rec, time.Now()}), 0o600); err != nil {
			t.Fatal(err)
		}
	case "replay":
		var r record
		b, err := os.ReadFile(file)
		if err != nil || json.Unmarshal(b, &r) != nil {
			t.Fatalf("record: %v", err)
		}
		if fenceGone(t, g, r.Rec, r.RecordedAt) {
			t.Error("a live leader recorded in one timezone read as gone in another")
		}
		if fenceGone(t, g, adapterStarted{}, r.RecordedAt) {
			t.Error("a live leader of an old record read as gone in another timezone")
		}
	}
}

// In a DST fold the same local time names two instants; the fence never
// reads local time. A leader that started at
// 01:30 EDT, the first 01:30 of 2026-11-01 in New York, with its record
// journaled a moment later, is the leader.
func TestAdapterFenceInADSTFold(t *testing.T) {
	start, err := parseStart("Sun Nov  1 05:30:00 2026") // what ps prints with TZ=UTC0
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC); !start.Equal(want) {
		t.Fatalf("parsed %v, want %v", start, want)
	}
	legacy := adapterLeader{At: start.Add(400 * time.Millisecond)}
	if legacy.replacedBy(leaderStart{UTC: start}) {
		t.Error("a live leader in a DST fold read as another process")
	}
	if !legacy.replacedBy(leaderStart{UTC: start.Add(time.Hour)}) {
		t.Error("a process that started an hour later read as the leader")
	}
}

// Linux identity is the boot id and the start ticks, which a clock step
// does not move; a record without them
// cannot be compared and refuses.
func TestAdapterFenceLinuxIdentity(t *testing.T) {
	proc := func(boot, stat string) func(string) ([]byte, error) {
		return func(path string) ([]byte, error) {
			switch path {
			case "/proc/sys/kernel/random/boot_id":
				return []byte(boot + "\n"), nil
			case "/proc/4242/stat":
				return []byte(stat), nil
			}
			return nil, os.ErrNotExist
		}
	}
	// The command name holds spaces and a parenthesis; field 22 is 88001.
	stat := "4242 (a (b) c) S 1 4242 4242 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 1 0 88001 1000 50"
	s, err := linuxStart(proc("boot-a", stat), 4242)
	if err != nil || s != (leaderStart{Boot: "boot-a", Ticks: 88001}) {
		t.Fatalf("read %+v, %v", s, err)
	}
	if _, err := linuxStart(proc("boot-a", "4242 (x) S 1"), 4242); err == nil {
		t.Error("a short stat line was read")
	}
	recorded := adapterLeader{Start: s}
	// The wall clock stepped since: the same boot and ticks are the leader.
	if recorded.replacedBy(s) {
		t.Error("the same boot id and ticks read as another process")
	}
	if !recorded.replacedBy(leaderStart{Boot: "boot-a", Ticks: 99000}) || !recorded.replacedBy(leaderStart{Boot: "boot-b", Ticks: 88001}) {
		t.Error("another process or another boot read as the leader")
	}
	legacy := adapterLeader{At: time.Now().Add(-time.Hour)}
	if legacy.replacedBy(s) {
		t.Error("an old record was compared with a Linux reading")
	}
	if (adapterLeader{Start: leaderStart{UTC: time.Now().Add(-time.Hour)}}).replacedBy(s) {
		t.Error("a macOS record was compared with a Linux reading")
	}
}

// LoadProfiles reads the effective profiles of a profiles file (LoadConfig).
func LoadProfiles(path string) ([]Profile, error) {
	cfg, err := LoadConfig(plugins, path)
	return cfg.Profiles, err
}

func TestSetupRefusesAnAdapterWithoutRecovery(t *testing.T) {
	for name, init := range map[string]map[string]any{
		"protocol":    {"protocolVersion": acp.ProtocolVersion + 1, "agentCapabilities": map[string]any{"loadSession": true}},
		"loadSession": {"protocolVersion": acp.ProtocolVersion, "agentCapabilities": map[string]any{"loadSession": false}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			j, _, err := OpenJournal(filepath.Join(dir, JournalFile))
			if err != nil {
				t.Fatal(err)
			}
			defer j.Close()
			h := &Host{plugins: plugins, dir: dir, prof: Profile{Name: "p", Provider: "claude"}, j: j, st: NewState(), spec: Spec{Cwd: dir}}
			p := &adapterProc{}
			h.ad = p
			r, w := io.Pipe()
			reqr, reqw := io.Pipe()
			defer r.Close()
			defer w.Close()
			defer reqr.Close()
			defer reqw.Close()
			p.client = acp.NewClient(r, reqw, h.sink(p))
			go func() {
				dec := json.NewDecoder(reqr)
				for {
					var f acp.Frame
					if dec.Decode(&f) != nil {
						return
					}
					response := map[string]any{"jsonrpc": "2.0", "id": f.ID}
					switch f.Method {
					case acp.MethodInitialize:
						response["result"] = init
					default:
						response["error"] = map[string]any{"code": -32603, "message": "unexpected " + f.Method}
					}
					_ = json.NewEncoder(w).Encode(response)
				}
			}()
			err = h.setupSession(p, nil, "", nil)
			want := map[string]string{"protocol": "adapter speaks ACP protocol", "loadSession": "does not support session/load"}[name]
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("setup = %v, want %q", err, want)
			}
		})
	}
}

func TestCloseBoundCoversTheWrite(t *testing.T) {
	old := sleepCloseWait
	sleepCloseWait = 50 * time.Millisecond
	defer func() { sleepCloseWait = old }()
	r, w := io.Pipe()
	reqr, reqw := io.Pipe() // never read: every write blocks
	defer r.Close()
	defer w.Close()
	defer reqr.Close()
	p := &adapterProc{stdin: reqw}
	p.client = acp.NewClient(r, reqw, func(acp.Inbound) error { return nil })
	done := make(chan bool)
	go func() { done <- firstStopWrite(p, 0, "s1", true) }()
	select {
	case wrote := <-done:
		if !wrote {
			t.Fatal("the write that began was reported as not written")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session/close held the sleep past its bound")
	}
}

func TestFrameInTheWriterQueueAbortsTheFirstWrite(t *testing.T) {
	for _, closes := range []bool{true, false} {
		r, w := io.Pipe()
		reqr, reqw := io.Pipe()
		p := &adapterProc{stdin: reqw}
		p.client = acp.NewClient(r, reqw, func(acp.Inbound) error { return nil })
		// Another write holds the writer until the pipe is read.
		go func() { _ = p.client.Cancel("s1") }()
		time.Sleep(50 * time.Millisecond)
		done := make(chan bool)
		go func() { done <- firstStopWrite(p, 0, "s1", closes) }()
		time.Sleep(50 * time.Millisecond)
		p.frames.Add(1) // a frame arrives before the first byte
		var mu sync.Mutex
		var got bytes.Buffer
		copied := make(chan error)
		go func() {
			buf := make([]byte, 4096)
			for {
				n, err := reqr.Read(buf)
				mu.Lock()
				got.Write(buf[:n])
				mu.Unlock()
				if err != nil {
					copied <- err
					return
				}
			}
		}()
		if wrote := <-done; wrote {
			t.Fatalf("closes=%v: the first write went out after a frame", closes)
		}
		// stdin is still open: a later write goes through.
		if _, err := reqw.Write([]byte("probe\n")); err != nil {
			t.Fatalf("closes=%v: stdin was closed: %v", closes, err)
		}
		reqr.Close()
		<-copied
		mu.Lock()
		out := got.String()
		mu.Unlock()
		if strings.Contains(out, "session/close") || !strings.Contains(out, "session/cancel") {
			t.Fatalf("closes=%v: the adapter read %q", closes, out)
		}
		r.Close()
		w.Close()
	}
}

// fullPipe is an OS pipe whose buffer is full: a write to w blocks at zero
// bytes until r is read. filler is what is in it. It writes until the
// kernel takes no byte (EAGAIN on a 1-byte write), never until a deadline:
// a paused goroutine passed a 100 ms deadline before the pipe was full,
// and the write under test then sent a byte.
func fullPipe(t *testing.T) (r, w *os.File, filler int) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	rc, err := w.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	// The runtime keeps the pipe nonblocking. Large writes first, then
	// single bytes, so no space smaller than a chunk stays free.
	var werr error
	if err := rc.Write(func(fd uintptr) bool {
		for _, size := range []int{4096, 1} {
			for buf := make([]byte, size); ; {
				n, e := syscall.Write(int(fd), buf)
				if e == syscall.EINTR {
					continue
				}
				if e == syscall.EAGAIN {
					break
				}
				if e != nil {
					werr = e
					return true
				}
				filler += n
			}
		}
		return true
	}); err != nil || werr != nil {
		t.Fatal(err, werr)
	}
	return r, w, filler
}

// drain reads r to its end in the background; the result is what it read.
func drain(r *os.File) <-chan []byte {
	out := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(r); out <- b }()
	return out
}

func TestFrameWhileFirstByteBlocked(t *testing.T) {
	old := sleepCloseWait
	defer func() { sleepCloseWait = old }()
	stdout, stdoutW := io.Pipe()
	defer stdout.Close()
	defer stdoutW.Close()
	for _, c := range []struct {
		name   string
		wait   time.Duration
		before bool // the frame comes before the call
		during bool // the frame comes while the write is at zero bytes
		read   int  // bytes read first, so the write sends some
		then   int  // bytes read right after that frame: the pipe becomes writable
		wrote  bool
	}{
		{name: "frame while blocked", wait: 5 * time.Second, during: true},
		{name: "frame, then the pipe becomes writable", wait: 5 * time.Second, during: true, then: 4096},
		{name: "bound at zero bytes", wait: 200 * time.Millisecond},
		{name: "frame before the call", wait: 5 * time.Second, before: true},
		{name: "byte out, then the bound", wait: 300 * time.Millisecond, read: 4096, wrote: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			sleepCloseWait = c.wait
			r, w, filler := fullPipe(t)
			if c.read > 0 {
				if _, err := io.ReadFull(r, make([]byte, c.read)); err != nil {
					t.Fatal(err)
				}
			}
			p := &adapterProc{stdin: w}
			p.client = acp.NewClient(stdout, w, func(acp.Inbound) error { return nil })
			if c.before {
				p.frames.Add(1)
			}
			done := make(chan bool)
			start := time.Now()
			go func() { done <- firstStopWrite(p, 0, "s1", true) }()
			if c.during {
				time.Sleep(100 * time.Millisecond)
				p.frames.Add(1)
				if c.then > 0 {
					if _, err := io.ReadFull(r, make([]byte, c.then)); err != nil {
						t.Fatal(err)
					}
				}
			}
			wrote := <-done
			if wrote != c.wrote || time.Since(start) > c.wait+time.Second {
				t.Fatalf("wrote %v after %v", wrote, time.Since(start))
			}
			got := drain(r)
			if !c.wrote {
				// stdin is open: a later write goes through.
				if _, err := w.Write([]byte("probe")); err != nil {
					t.Fatalf("stdin was closed: %v", err)
				}
			}
			w.Close() // the sleep closes stdin next
			b := <-got
			if c.wrote {
				if len(b) <= filler-c.read {
					t.Fatalf("no close byte went out: %d bytes", len(b))
				}
				return
			}
			if len(b) != filler-c.read-c.then+len("probe") || strings.Contains(string(b), "session/close") {
				t.Fatalf("the adapter read %d bytes (filler %d): close bytes went out", len(b), filler)
			}
		})
	}
}

// credPlugin is a synthetic hosted plugin that declares credential
// variables; it launches as Codex does.
type credPlugin struct {
	codexplugin.Plugin
	name  string
	creds []string
}

func (p credPlugin) Name() string            { return p.name }
func (p credPlugin) CredentialEnv() []string { return p.creds }

func TestAdapterEnvDropsForeignCredentials(t *testing.T) {
	plugins, err := harness.NewRegistry(
		credPlugin{name: "alpha", creds: []string{"ALPHA_TOKEN", "SHARED_KEY"}},
		credPlugin{name: "beta", creds: []string{"BETA_KEY", "BETA_TOKEN", "SHARED_KEY"}})
	if err != nil {
		t.Fatal(err)
	}
	base := []string{"PATH=/bin", "ALPHA_TOKEN=synthetic-a", "BETA_KEY=synthetic-b", "BETA_TOKEN=synthetic-c", "SHARED_KEY=synthetic-s", "OTHER_TOKEN=synthetic-o"}
	for _, c := range []struct {
		provider   string
		keep, drop []string
	}{
		{"alpha", []string{"ALPHA_TOKEN", "SHARED_KEY", "OTHER_TOKEN"}, []string{"BETA_KEY"}},
		{"beta", []string{"BETA_KEY", "BETA_TOKEN", "SHARED_KEY", "OTHER_TOKEN"}, []string{"ALPHA_TOKEN"}},
		{"", []string{"OTHER_TOKEN"}, []string{"ALPHA_TOKEN", "BETA_KEY", "SHARED_KEY"}},
	} {
		// The profile sets BETA_TOKEN itself: the owner's explicit choice.
		p := Profile{Name: "p", Purpose: "x", Provider: c.provider, Adapter: AdapterCommand{Command: []string{"/bin/x"}, Env: map[string]string{"BETA_TOKEN": "synthetic-p"}}}
		if c.provider != "" {
			p.Path = "/bin/echo"
		}
		p, err := p.Effective(plugins)
		if err != nil {
			t.Fatal(err)
		}
		env, err := p.AdapterEnv(plugins, t.TempDir(), slices.Clone(base), nil)
		if err != nil {
			t.Fatal(err)
		}
		names := map[string]bool{}
		for _, kv := range env {
			name, _, _ := strings.Cut(kv, "=")
			names[name] = true
		}
		for _, n := range c.keep {
			if !names[n] {
				t.Errorf("%q: %s dropped", c.provider, n)
			}
		}
		for _, n := range c.drop {
			if names[n] {
				t.Errorf("%q: %s passed", c.provider, n)
			}
		}
		if !contains(env, "BETA_TOKEN=synthetic-p") || contains(env, "BETA_TOKEN=synthetic-c") {
			t.Errorf("%q: BETA_TOKEN is not the profile's", c.provider)
		}
	}
}

func TestTurnErrorTextKeepsData(t *testing.T) {
	e := &acp.RPCError{Code: -32603, Message: "Internal error", Data: json.RawMessage(`{"message":"You've hit your usage limit."}`)}
	if got := turnErrorText(e); got != `rpc error -32603: Internal error ({"message":"You've hit your usage limit."})` {
		t.Fatal(got)
	}
	if strings.Contains(e.Error(), "usage limit") {
		t.Fatal(e.Error())
	}
}

func TestSetupErrorTextAndDescription(t *testing.T) {
	rpc := &acp.RPCError{Code: -32603, Message: "Internal error: canary-Su8j-token"}
	for _, err := range []error{
		&setupError{"initialize", rpc},
		&resumeFailed{&setupError{"session/resume", rpc}},
		errors.Join(&setupError{"profile p", fmt.Errorf("%w (model unmet)", rpc)}, errors.New("journal")),
	} {
		if !strings.Contains(err.Error(), "canary-Su8j-token") {
			t.Fatalf("the caller's text lost the message: %q", err.Error())
		}
		if got := redact.Cause(err); strings.Contains(got, "canary") || !strings.HasSuffix(got, ": rpc error -32603") {
			t.Fatalf("Cause = %q", got)
		}
	}
}
