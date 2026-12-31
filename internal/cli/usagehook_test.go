package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/usagespool"
)

const hookRoot = "00000000-0000-7000-8000-000000000010"

func hookEvent(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "harness", "codex", "testdata", "usage-hook", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// spoolOf is a state directory with its agent directory, and its spool.
func spoolOf(t *testing.T) (state, dir string) {
	t.Helper()
	state = t.TempDir()
	if err := os.Mkdir(filepath.Join(state, "agent"), 0o700); err != nil {
		t.Fatal(err)
	}
	return state, usagespool.Dir(state)
}

func spoolReports(t *testing.T, dir string) []service.SpoolReport {
	t.Helper()
	list, _ := os.ReadDir(dir)
	var out []service.SpoolReport
	for _, e := range list {
		if !regexp.MustCompile(`^[0-9a-f]{32}\.json$`).MatchString(e.Name()) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var r service.SpoolReport
		d := json.NewDecoder(strings.NewReader(string(b)))
		d.DisallowUnknownFields()
		if err := d.Decode(&r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// withStdin runs f with os.Stdin reading text.
func withStdin(t *testing.T, text string, f func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	was := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = was }()
	f()
}

func TestHookHandlerSilent(t *testing.T) {
	state, dir := spoolOf(t)
	event := hookEvent(t, "root.json")
	for range 2 {
		withStdin(t, event, func() {
			out, stderr, err := run(state, harness.UsageHookCommand, "--client", "codex")
			if err != nil || out != "" || stderr != "" {
				t.Fatalf("run: %v %q %q", err, out, stderr)
			}
		})
	}
	reports := spoolReports(t, dir)
	if len(reports) != 2 {
		t.Fatalf("reports %+v", reports)
	}
	keys := map[string]bool{}
	for _, r := range reports {
		var item struct {
			Nonce string `json:"nonce"`
		}
		if r.Tokens.Session != "codex:"+hookRoot || r.Tokens.Projection != codex.ReportProjectionID || r.Tokens.Cut != 0 ||
			len(r.Tokens.Items) != 1 || json.Unmarshal(r.Tokens.Items[0], &item) != nil || len(item.Nonce) != 32 {
			t.Fatalf("report %+v", r)
		}
		keys[item.Nonce] = true
	}
	if len(keys) != 2 {
		t.Fatal("two runs share a nonce")
	}
	for name, in := range map[string]string{"malformed": event[:40], "unknown client": event} {
		args := []string{harness.UsageHookCommand, "--client", "codex"}
		if name == "unknown client" {
			args[2] = "nobody"
		}
		withStdin(t, in, func() {
			if out, stderr, err := run(state, args...); err != nil || out != "" || stderr != "" {
				t.Fatalf("%s: %v %q %q", name, err, out, stderr)
			}
		})
	}
	t.Setenv(harness.EnvRole, harness.RoleExecutor)
	withStdin(t, event, func() { run(state, harness.UsageHookCommand, "--client", "codex") })
	if n := len(spoolReports(t, dir)); n != 2 {
		t.Fatalf("%d reports after malformed and executor runs", n)
	}
	t.Setenv(harness.EnvRole, "")
	long := strings.Replace(event, `"error":null`, `"error":"`+strings.Repeat("x", harness.MaxHookInput)+`"`, 1)
	withStdin(t, long, func() { run(state, harness.UsageHookCommand, "--client", "codex") })
	reports = spoolReports(t, dir)
	cuts := 0
	for _, r := range reports {
		if r.Tokens.Cut == 1 && len(r.Tokens.Items) == 0 && r.Tokens.Session == "codex:"+hookRoot {
			cuts++
		}
	}
	if len(reports) != 3 || cuts != 1 {
		t.Fatalf("over the bound: %+v", reports)
	}
}

func TestHookHandlerFull(t *testing.T) {
	_, dir := spoolOf(t)
	if err := usagespool.Prepare(dir); err != nil {
		t.Fatal(err)
	}
	for i := range usagespool.MaxEntries {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032x.json", i)), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	err := runUsageHook(context.Background(), dir, codex.New(os.Environ), strings.NewReader(hookEvent(t, "root.json")), time.Now())
	if !errors.Is(err, usagespool.ErrFull) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, usagespool.LostAny)); err != nil {
		t.Fatal("no loss flag:", err)
	}
	if n := len(spoolReports(t, dir)); n != usagespool.MaxEntries {
		t.Fatalf("%d reports", n)
	}
}

func TestCodexHookDrains(t *testing.T) {
	_, dir := spoolOf(t)
	store, err := task.Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg, err := harness.NewRegistry(codex.New(os.Environ))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, _, err := store.RegisterSessionWaiter(ctx, "codex:"+hookRoot, "load-x", &task.AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: hookRoot}); err != nil {
		t.Fatal(err)
	}
	svc := service.New(store, host.ProfilesConfig(harnesses, nil), reg)
	for _, name := range []string{"root.json", "root.json", "agent.json"} {
		if err := runUsageHook(ctx, dir, codex.New(os.Environ), strings.NewReader(hookEvent(t, name)), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if p := usagespool.NewDrainer(dir, svc).Pass(ctx); p.Err != nil || p.Applied != 3 {
		t.Fatalf("pass %+v", p)
	}
	_, items, err := store.UsageSeriesOf(ctx, "codex:"+hookRoot)
	if err != nil || len(items) != 3 {
		t.Fatalf("items %+v %v", items, err)
	}
	uses := map[string]int{}
	for _, it := range items {
		if it.State != task.ItemRecorded || it.Origin != task.OriginSpool {
			t.Fatalf("item %+v", it)
		}
		for _, m := range it.Models {
			uses[m.Use]++
		}
	}
	if uses[harness.UseTurn] != 2 || uses[harness.UseSubagent] != 1 {
		t.Fatalf("uses %v", uses)
	}
}

// fakeCodex puts a codex on PATH whose --version prints version.
func fakeCodex(t *testing.T, version string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\necho 'codex-cli "+version+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func integrateHome(t *testing.T) (state, home, config string) {
	t.Helper()
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	state, home = t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	return state, home, filepath.Join(home, "config.toml")
}

func codexStatusOf(t *testing.T, state string) codexStatus {
	t.Helper()
	out, _, err := run(state, "integrate", "status", "--client", "codex", "--command", "/opt/bin/cuejack", "--json")
	var st integrationStatus
	if err != nil || json.Unmarshal([]byte(out), &st) != nil || st.Codex == nil {
		t.Fatalf("status: %v %s", err, out)
	}
	return *st.Codex
}

// codexTokenLine is the token data row of integrate status for Codex.
func codexTokenLine(t *testing.T, state string) string {
	t.Helper()
	out, _, err := run(state, "integrate", "status", "--client", "codex", "--command", "/opt/bin/cuejack")
	if err != nil {
		t.Fatalf("status: %v %s", err, out)
	}
	for _, line := range strings.Split(out, "\n") {
		if value, ok := strings.CutPrefix(line, "token data "); ok {
			return strings.TrimSpace(value)
		}
	}
	t.Fatalf("no token data row:\n%s", out)
	return ""
}

func TestIntegrateCodexTokenHook(t *testing.T) {
	state, home, config := integrateHome(t)
	fakeCodex(t, "0.163.0")
	out, stderr, err := run(state, "integrate", "codex", "--command", "/opt/bin/cuejack")
	if err != nil || !strings.Contains(out, "token usage: no token data: Codex 0.163.0 is older than 0.167.1, the first version known to have the PostModelRequest hook") {
		t.Fatalf("old Codex: %v %s %s", err, out, stderr)
	}
	shipped, _ := os.ReadFile(config)
	if strings.Contains(string(shipped), "PostModelRequest") {
		t.Fatalf("old Codex got the group:\n%s", shipped)
	}
	if st := codexStatusOf(t, state); !st.Entry.Current || st.TokenHook.Supported || !strings.Contains(codexTokenLine(t, state), "no token data") {
		t.Fatalf("old Codex status %+v", st)
	}

	fakeCodex(t, "0.167.1")
	if st := codexStatusOf(t, state); st.Entry.Current || len(st.Entry.Differs) != 1 || st.Entry.Differs[0].Part != "hooks" {
		t.Fatalf("before the update: %+v", st.Entry)
	}
	out, stderr, err = run(state, "integrate", "codex", "--command", "/opt/bin/cuejack")
	if err != nil || !strings.Contains(out, `token usage: the PostModelRequest hook is installed`) {
		t.Fatalf("new Codex: %v %s %s", err, out, stderr)
	}
	b, _ := os.ReadFile(config)
	group := "[[hooks.PostModelRequest]]\nhooks = [{ type = \"command\", command = \"'/opt/bin/cuejack' --state-dir '" + state +
		"' __usage-hook --client codex\", async = true, timeout = 5 }]\n"
	if strings.Count(string(b), "PostModelRequest") != 1 || strings.Replace(string(b), group, "", 1) != string(shipped) {
		t.Fatalf("config:\n%s", b)
	}
	out, _, err = run(state, "integrate", "codex", "--command", "/opt/bin/cuejack")
	if err != nil || !strings.Contains(out, "already has the current Cuejack entry") {
		t.Fatalf("repeat: %v %s", err, out)
	}
	st := codexStatusOf(t, state)
	line := codexTokenLine(t, state)
	if !st.Entry.Current || !st.TokenHook.Supported || !strings.Contains(line, "it gives token data only when Codex runs it") ||
		!strings.Contains(line, "as observed") || strings.Contains(line, "second Cuejack token handler") {
		t.Fatalf("status %+v: %s", st, line)
	}
	hooks := `{"hooks":{"PostModelRequest":[{"hooks":[{"type":"command","command":"cuejack __usage-hook --client codex"}]}]}}`
	if err := os.WriteFile(filepath.Join(home, "hooks.json"), []byte(hooks), 0o600); err != nil {
		t.Fatal(err)
	}
	if line := codexTokenLine(t, state); !strings.Contains(line, "A second Cuejack token handler (hooks.json)") {
		t.Fatalf("second handler: %s", line)
	}
	// The command the group runs is the hook command: it publishes.
	if err := os.Mkdir(filepath.Join(state, "agent"), 0o700); err != nil {
		t.Fatal(err)
	}
	withStdin(t, hookEvent(t, "root.json"), func() {
		if out, stderr, err := run(state, harness.UsageHookCommand, "--client", "codex"); err != nil || out+stderr != "" {
			t.Fatalf("%v %q %q", err, out, stderr)
		}
	})
	if n := len(spoolReports(t, usagespool.Dir(state))); n != 1 {
		t.Fatalf("%d reports", n)
	}
}

// claudeDoc is the document the Claude Mod writes for a fixture item.
func claudeDoc(t *testing.T, session, waiter, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "harness", "claude", "testdata", "reports", name))
	if err != nil {
		t.Fatal(err)
	}
	return `{"waiter":"` + waiter + `","session":"` + session + `","harnessVersion":"2.1.322","configDir":"/u/.claude","item":` + strings.TrimSpace(string(b)) + `}`
}

// The environment holds a token-shaped variable.
func TestClaudeHookHandler(t *testing.T) {
	state, dir := spoolOf(t)
	const secret = "tok-3b9f2c7e41d85a60"
	t.Setenv("CLAUDE_CODE_MESSAGING_TOKEN", secret)
	t.Setenv("ANTHROPIC_API_KEY", secret)
	quiet := func(name, stdin string) {
		t.Helper()
		withStdin(t, stdin, func() {
			if out, stderr, err := run(state, harness.UsageHookCommand, "--client", "claude"); err != nil || out != "" || stderr != "" {
				t.Fatalf("%s: %v %q %q", name, err, out, stderr)
			}
		})
	}
	quiet("an item", claudeDoc(t, "sid-1", "load-1", "turn.json"))
	quiet("a cut", `{"waiter":"load-1","session":"sid-1","harnessVersion":"2.1.322","configDir":"/u/.claude","loss":"cut"}`)
	quiet("empty", "")
	reports := spoolReports(t, dir)
	if len(reports) != 2 {
		t.Fatalf("reports %+v", reports)
	}
	items, cuts := 0, 0
	for _, r := range reports {
		if r.Waiter != "load-1" || r.Tokens.Session != "claude:sid-1" || r.Tokens.HarnessVersion != "2.1.322" ||
			r.Tokens.Projection != (claude.Plugin{}).ReportProjection().ID || r.Tokens.Integration != claude.HookIntegration || r.Tokens.Home != "/u/.claude" {
			t.Fatalf("report %+v", r)
		}
		items += len(r.Tokens.Items)
		cuts += r.Tokens.Cut
	}
	if items != 1 || cuts != 1 {
		t.Fatalf("items %d, cuts %d", items, cuts)
	}
	if _, err := os.Lstat(filepath.Join(dir, usagespool.LostAny)); err == nil {
		t.Fatal("a loss flag without a loss")
	}
	quiet("a loss with no session", `{"loss":"any"}`)
	quiet("a document that cannot be read", `{"waiter":`)
	if info, err := os.Lstat(filepath.Join(dir, usagespool.LostAny)); err != nil || info.Size() != 0 {
		t.Fatalf("the flag lost-any: %v", err)
	}
	if n := len(spoolReports(t, dir)); n != 2 {
		t.Fatalf("%d reports after the losses", n)
	}
	t.Setenv(harness.EnvRole, harness.RoleExecutor)
	quiet("an executor", claudeDoc(t, "sid-1", "load-1", "subagent.json"))
	t.Setenv(harness.EnvRole, "")
	if n := len(spoolReports(t, dir)); n != 2 {
		t.Fatalf("%d reports after an executor's run", n)
	}
	err := filepath.WalkDir(state, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(b), secret) {
			t.Fatalf("%s holds a value of the environment", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestClaudeHookDrains(t *testing.T) {
	_, dir := spoolOf(t)
	store, err := task.Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	plugin := claude.New()
	reg, err := harness.NewRegistry(plugin)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	svc := service.New(store, host.ProfilesConfig(harnesses, nil), reg)
	hand := func(doc string) {
		t.Helper()
		if err := runUsageHook(ctx, dir, plugin, strings.NewReader(doc), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	split := `{"waiter":"load-1","session":"sid-1","harnessVersion":"2.1.322","item":{"event":"turn.complete","turnId":"mixed","at":"2026-11-12T10:00:00Z",
"usage":{"input_tokens":300,"output_tokens":30,"cache_read_input_tokens":3,"cache_creation_input_tokens":4,"model":"model-b"},
"models":[{"model":"model-a","input_tokens":100,"output_tokens":10,"cache_read_input_tokens":1,"cache_creation_input_tokens":2},
{"model":"model-b","input_tokens":200,"output_tokens":20,"cache_read_input_tokens":2,"cache_creation_input_tokens":2}]}}`
	// The shape that Claude Code gives (turn.complete holds the step after
	// a compaction only), with a nested call.
	after := `{"waiter":"load-1","session":"sid-1","harnessVersion":"2.1.322","item":{"event":"turn.complete","turnId":"after","at":"2026-11-12T10:01:00Z","capture":"checked",
"usage":{"input_tokens":2,"output_tokens":139,"cache_read_input_tokens":28184,"cache_creation_input_tokens":7457,"model":"model-b"},
"models":[{"model":"model-b","input_tokens":4,"output_tokens":221,"cache_read_input_tokens":62785,"cache_creation_input_tokens":7727}],"partial":"nested_calls"}}`
	hand(split)
	hand(claudeDoc(t, "sid-1", "load-1", "turn.json"))
	hand(after)
	d := usagespool.NewDrainer(dir, svc)
	// The load has not registered: the young reports wait.
	if p := d.Pass(ctx); p.Err != nil || p.Kept != 3 || p.Applied != 0 {
		t.Fatalf("before the registration: %+v", p)
	}
	if _, _, err := store.RegisterSessionWaiter(ctx, "claude:sid-1", "load-1", &task.AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: "sid-1"}); err != nil {
		t.Fatal(err)
	}
	hand(claudeDoc(t, "sid-1", "load-1", "subagent.json"))
	hand(claudeDoc(t, "sid-1", "load-1", "compaction.json"))
	hand(split) // the same turn again
	hand(`{"waiter":"load-1","session":"sid-1","harnessVersion":"2.1.322","loss":"cut"}`)
	hand(`{"loss":"any"}`)
	for range 3 {
		if p := d.Pass(ctx); p.Err != nil {
			t.Fatalf("pass %+v", p)
		}
	}
	if list, _ := os.ReadDir(dir); len(list) != 0 {
		t.Fatalf("left %d", len(list))
	}
	series, items, err := store.UsageSeriesOf(ctx, "claude:sid-1")
	if err != nil || len(items) != 5 || series.Cut != 1 || series.HarnessVersion != "2.1.322" || series.Integration != claude.HookIntegration {
		t.Fatalf("series %+v, %d items, %v", series, len(items), err)
	}
	rows := map[string][]string{}
	for _, it := range items {
		if it.State != task.ItemRecorded || it.Origin != task.OriginSpool || it.Load != "load-1" {
			t.Fatalf("item %+v", it)
		}
		for _, m := range it.Models {
			rows[it.Key] = append(rows[it.Key], fmt.Sprintf("%s/%s/%d", m.Use, m.Model, *m.Input.Tokens))
		}
	}
	want := map[string][]string{
		"t:mixed":                {"turn/model-a/100", "turn/model-b/200"},
		"t:after":                {"turn/model-b/4"},
		"t:turn-7f3a":            {"turn//4"},
		"t:turn-9c21@agent-a41f": {"subagent//6"},
		"c:00000000-0000-4000-8000-000000000020:1": {"compaction//2388"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows %v", rows)
	}
	if st, err := store.UsageSpoolState(ctx); err != nil || st.LostAny == "" || len(st.Counts) != 0 {
		t.Fatalf("spool state %+v %v", st, err)
	}
}

func TestExecutorMarkerPublishesNothing(t *testing.T) {
	state, dir := spoolOf(t)
	events := []struct{ client, event string }{
		{"codex", hookEvent(t, "root.json")},
		{"codex", hookEvent(t, "agent.json")},
		{"codex", strings.Replace(hookEvent(t, "root.json"), `"error":null`, `"error":"`+strings.Repeat("x", harness.MaxHookInput)+`"`, 1)},
		{"claude", claudeDoc(t, "sid-1", "load-1", "turn.json")},
		{"claude", claudeDoc(t, "sid-1", "load-1", "subagent.json")},
		{"claude", `{"loss":"any"}`},
	}
	publish := func() int {
		t.Helper()
		for _, e := range events {
			withStdin(t, e.event, func() {
				if out, stderr, err := run(state, harness.UsageHookCommand, "--client", e.client); err != nil || out != "" || stderr != "" {
					t.Fatalf("%s: %v %q %q", e.client, err, out, stderr)
				}
			})
		}
		entries, err := os.ReadDir(dir)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return len(entries)
	}
	t.Setenv(harness.EnvRole, harness.RoleExecutor)
	if n := publish(); n != 0 {
		t.Fatalf("an executor's hook runs left %d spool entries", n)
	}
	t.Setenv(harness.EnvRole, "")
	if n := publish(); n != len(events) {
		t.Fatalf("the same events without the marker left %d spool entries, want %d", n, len(events))
	}
}
