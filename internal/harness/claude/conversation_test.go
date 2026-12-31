package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/jsonl"
)

// transcriptEnv is a temporary state dir whose installed config.js names a
// temporary Claude Code configuration directory, and one session's
// transcript path under it.
type transcriptEnv struct {
	state, config, session, path string
}

func newTranscriptEnv(t *testing.T) *transcriptEnv {
	t.Helper()
	root := t.TempDir()
	e := &transcriptEnv{state: filepath.Join(root, "state"), config: filepath.Join(root, "claude"), session: "0b1c2d3e-0000-4000-8000-000000000001"}
	hooks := filepath.Join(Dir(e.state), "plugin", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, _ := json.Marshal(e.config)
	if err := os.WriteFile(filepath.Join(hooks, "config.js"), []byte(configDirLine+string(dir)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(e.config, "projects", "-tmp-work")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	e.path = filepath.Join(project, e.session+".jsonl")
	return e
}

func (e *transcriptEnv) target(path string) harness.Target {
	addr, _ := json.Marshal(Address{TranscriptPath: path})
	return harness.Target{Originator: Name + ":" + e.session, Native: e.session, Address: addr}
}

func (e *transcriptEnv) query(cursor string) harness.ConversationQuery {
	return harness.ConversationQuery{Cursor: cursor, Limit: 60, StateDir: e.state}
}

func (e *transcriptEnv) write(t *testing.T, rows ...string) {
	t.Helper()
	if err := os.WriteFile(e.path, []byte(strings.Join(rows, "")), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e *transcriptEnv) append(t *testing.T, rows ...string) {
	t.Helper()
	f, err := os.OpenFile(e.path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(rows, "")); err != nil {
		t.Fatal(err)
	}
}

func row(v map[string]any) string {
	b, _ := json.Marshal(v)
	return string(b) + "\n"
}

func userRow(text string) string {
	return row(map[string]any{"type": "user", "timestamp": "2026-10-15T10:00:00Z", "message": map[string]any{"role": "user", "content": text}})
}

func agentRow(blocks ...map[string]any) string {
	return row(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": blocks}})
}

func resultRow(id, output string, isError bool) string {
	return row(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []map[string]any{
		{"type": "tool_result", "tool_use_id": id, "content": output, "is_error": isError}}}})
}

func callBlock(id, name, command string) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": map[string]any{"command": command}}
}

// skipped is a system row of about n bytes: read, never shown.
func skipped(n int) string {
	return row(map[string]any{"type": "system", "content": strings.Repeat("s", max(n-40, 1))})
}

// bigRow is a user row of about n bytes, over jsonl.LineCap when n is.
func bigRow(n int) string { return userRow(strings.Repeat("b", max(n-80, 1))) }

func texts(items []harness.ConversationItem) []string {
	var out []string
	for _, it := range items {
		switch {
		case it.Tool != nil:
			out = append(out, "tool:"+it.Tool.Name+":"+it.Tool.Summary+":"+it.Tool.Status)
		case len(it.Text) > 40:
			out = append(out, it.Kind+":"+it.Text[:1]+strconv.Itoa(len(it.Text)))
		default:
			out = append(out, it.Kind+":"+it.Text)
		}
	}
	return out
}

func tailRead(t *testing.T, e *transcriptEnv) harness.ConversationPage {
	t.Helper()
	p, err := Plugin{}.Tail(context.Background(), e.target(e.path), e.query(""))
	if err != nil || p.Unavailable != "" {
		t.Fatalf("tail: %v %q", err, p.Unavailable)
	}
	return p
}

func olderRead(t *testing.T, e *transcriptEnv, c string) harness.ConversationPage {
	t.Helper()
	p, err := Plugin{}.Before(context.Background(), e.target(e.path), e.query(c))
	if err != nil || p.Unavailable != "" {
		t.Fatalf("before %s: %v %q", c, err, p.Unavailable)
	}
	return p
}

func liveRead(t *testing.T, e *transcriptEnv, c string) harness.ConversationPage {
	t.Helper()
	p, err := Plugin{}.After(context.Background(), e.target(e.path), e.query(c))
	if err != nil || p.Unavailable != "" {
		t.Fatalf("after %s: %v %q", c, err, p.Unavailable)
	}
	return p
}

// all pages back from the tail, checking that each cursor is below the one
// before it; it returns every item, oldest first, and the page count.
func all(t *testing.T, e *transcriptEnv) ([]harness.ConversationItem, int) {
	t.Helper()
	p := tailRead(t, e)
	items := p.Items
	pages := 1
	last := int64(1 << 62)
	for p.Before != "" {
		_, off, seen, ok := parseCursor(p.Before, "b")
		if !ok || off+seen >= last && seen == 0 || off >= last {
			t.Fatalf("cursor %s does not advance below %d", p.Before, last)
		}
		last = off
		p = olderRead(t, e, p.Before)
		// A note keyed by its row's end replaces the earlier one.
		var kept []harness.ConversationItem
		for _, old := range items {
			dup := false
			for _, it := range p.Items {
				dup = dup || it.ID == old.ID
			}
			if !dup {
				kept = append(kept, old)
			}
		}
		items = append(append([]harness.ConversationItem{}, p.Items...), kept...)
		pages++
		if pages > 200 {
			t.Fatal("paging does not end")
		}
	}
	return items, pages
}

func TestTranscriptPathIsChecked(t *testing.T) {
	e := newTranscriptEnv(t)
	e.write(t, userRow("hello"))
	if got := texts(tailRead(t, e).Items); fmt.Sprint(got) != "[user:hello]" {
		t.Fatalf("tail = %v", got)
	}
	outside := filepath.Join(t.TempDir(), "projects", "-tmp-work", e.session+".jsonl")
	os.MkdirAll(filepath.Dir(outside), 0o755)
	os.WriteFile(outside, []byte(userRow("other")), 0o644)
	link := filepath.Join(e.config, "projects", "-tmp-work", "link.jsonl")
	os.Symlink(e.path, link)
	linkedDir := filepath.Join(e.config, "projects", "-linked")
	os.Symlink(filepath.Dir(outside), linkedDir)
	other := filepath.Join(e.config, "projects", "-tmp-work", "another-session.jsonl")
	os.WriteFile(other, []byte(userRow("x")), 0o644)
	deep := filepath.Join(e.config, "projects", "-tmp-work", "sub", e.session+".jsonl")
	os.MkdirAll(filepath.Dir(deep), 0o755)
	os.WriteFile(deep, []byte(userRow("x")), 0o644)
	asDir := filepath.Join(e.config, "projects", "-dir", e.session+".jsonl")
	os.MkdirAll(asDir, 0o755)
	sessionLink := filepath.Join(e.config, "projects", "-l", e.session+".jsonl")
	os.MkdirAll(filepath.Dir(sessionLink), 0o755)
	os.Symlink(e.path, sessionLink)
	for name, path := range map[string]string{
		"outside the config dir": outside, "a symlink to the transcript": link, "a symlinked project dir": filepath.Join(linkedDir, e.session+".jsonl"),
		"another session's file": other, "a deeper path": deep, "a directory": asDir, "the session's name as a symlink": sessionLink,
	} {
		p, err := Plugin{}.Tail(context.Background(), e.target(path), e.query(""))
		if err != nil || p.Unavailable != badTranscript || len(p.Items) != 0 {
			t.Errorf("%s: %v %q %v", name, err, p.Unavailable, texts(p.Items))
		}
	}
	// No address, or no config dir installed, is unavailable too.
	if p, _ := (Plugin{}).Tail(context.Background(), harness.Target{Native: e.session}, e.query("")); p.Unavailable != noTranscript {
		t.Errorf("no address: %q", p.Unavailable)
	}
	if p, _ := (Plugin{}).Tail(context.Background(), e.target(e.path), harness.ConversationQuery{Limit: 60, StateDir: t.TempDir()}); p.Unavailable != noConfigDir {
		t.Errorf("no config dir: %q", p.Unavailable)
	}
	// The config dir itself may be a link; nothing below it may.
	linkedConfig := filepath.Join(t.TempDir(), "claude-link")
	os.Symlink(e.config, linkedConfig)
	dir, _ := json.Marshal(linkedConfig)
	os.WriteFile(filepath.Join(Dir(e.state), "plugin", "hooks", "config.js"), []byte(configDirLine+string(dir)+"\n"), 0o644)
	p, err := Plugin{}.Tail(context.Background(), e.target(filepath.Join(linkedConfig, "projects", "-tmp-work", e.session+".jsonl")), e.query(""))
	if err != nil || p.Unavailable != "" || len(p.Items) != 1 {
		t.Errorf("linked config dir: %v %q", err, p.Unavailable)
	}
	for _, bad := range []string{`{"transcriptPath":"relative.jsonl"}`, `{"transcriptPath":"/a/../b.jsonl"}`, `{"codexHome":"/x"}`} {
		if err := (Plugin{}).CheckAddress(json.RawMessage(bad)); err == nil {
			t.Errorf("address %s was accepted", bad)
		}
	}
}

// TestTranscriptPageIsFullWithoutEmptyThoughts: they take no place of a page.
func TestTranscriptPageIsFullWithoutEmptyThoughts(t *testing.T) {
	e := newTranscriptEnv(t)
	var rows []string
	for i := range 100 {
		rows = append(rows, agentRow(map[string]any{"type": "thinking", "thinking": "", "signature": "s"}),
			agentRow(map[string]any{"type": "text", "text": fmt.Sprint("m", i)}))
	}
	e.write(t, rows...)
	q := e.query("")
	q.Limit = 60
	p, err := Plugin{}.Tail(context.Background(), e.target(e.path), q)
	if err != nil || len(p.Items) != 60 || p.Items[0].Text != "m40" || p.Items[59].Text != "m99" || p.Before == "" {
		t.Fatalf("tail = %v %d items %v", err, len(p.Items), texts(p.Items))
	}
}

func TestTranscriptRowsAndTools(t *testing.T) {
	e := newTranscriptEnv(t)
	e.write(t,
		row(map[string]any{"type": "summary", "summary": "s", "leafUuid": "u"}),
		userRow("first"),
		row(map[string]any{"type": "user", "isMeta": true, "message": map[string]any{"content": "a preview"}}),
		row(map[string]any{"type": "assistant", "isSidechain": true, "message": map[string]any{"content": []map[string]any{{"type": "text", "text": "side"}}}}),
		row(map[string]any{"type": "queue-operation", "operation": "enqueue"}),
		agentRow(map[string]any{"type": "thinking", "thinking": "hmm"}, map[string]any{"type": "text", "text": "answer"}),
		agentRow(callBlock("toolu_1", "Bash", "ls -la")),
		resultRow("toolu_1", "file1\nfile2", false),
		agentRow(callBlock("toolu_2", "Bash", "false")),
		resultRow("toolu_2", "exit 1", true),
		row(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{{"type": "image", "source": map[string]any{}}}}}),
		agentRow(callBlock("toolu_3", "Read", "x")),
	)
	p := tailRead(t, e)
	want := "[user:first thinking:hmm agent:answer tool:Bash:ls -la:completed tool:Bash:false:failed user:[image] tool:Read:x:in_progress]"
	if got := fmt.Sprint(texts(p.Items)); got != want {
		t.Fatalf("items\n got %s\nwant %s", got, want)
	}
	if p.Before != "" {
		t.Errorf("a whole file has no older page: %q", p.Before)
	}
	tool := p.Items[3]
	d, ok, err := Plugin{}.Item(context.Background(), e.target(e.path), e.query(""), tool.ID)
	if err != nil || !ok || d.Input != `{"command":"ls -la"}` || d.Output != "file1\nfile2" {
		t.Fatalf("detail = %+v %v %v", d, ok, err)
	}
	if _, ok, _ := (Plugin{}).Item(context.Background(), e.target(e.path), e.query(""), p.Items[0].ID); ok {
		t.Error("a user item has detail")
	}
	// The live read takes the result of the running call: the tool comes
	// whole under the call's id.
	e.append(t, resultRow("toolu_3", "contents", false), userRow("next"))
	live := liveRead(t, e, p.After)
	if got := fmt.Sprint(texts(live.Items)); got != "[tool:Read:x:completed user:next]" || live.Items[0].ID != p.Items[6].ID || live.Reset {
		t.Fatalf("live = %v (%s, want %s)", got, live.Items[0].ID, p.Items[6].ID)
	}
	if again := liveRead(t, e, live.After); len(again.Items) != 0 || again.After != live.After {
		t.Fatalf("a read with nothing new = %v %s", texts(again.Items), again.After)
	}
}

// A step shows the agent's words on its command; the prompt that asks for the
// same input shows the command.
func TestStepShowsTheDescriptionAPromptTheCommand(t *testing.T) {
	const command = "cd ~/work/site && go test ./... \\\n  -run 'TestClock'"
	for _, c := range []struct {
		name, tool   string
		input        map[string]any
		step, prompt string
	}{
		{"both", "Bash", map[string]any{"command": command, "description": "Run the clock tests"}, "Run the clock tests", command},
		{"by the fields, not the tool's name", "Watch", map[string]any{"command": command, "description": "Wait for the build"}, "Wait for the build", command},
		{"no description", "Bash", map[string]any{"command": command}, command, command},
		{"an empty description", "Bash", map[string]any{"command": command, "description": ""}, command, command},
		{"a description that shows nothing", "Bash", map[string]any{"command": command, "description": " \u200b\x1b\n"}, command, command},
		{"no text as description", "Bash", map[string]any{"command": command, "description": 1}, command, command},
		{"no command", "Agent", map[string]any{"description": "Check the docs", "prompt": "Read them."}, "Check the docs", "Check the docs"},
		{"a path", "Artifact", map[string]any{"file_path": "/w/a.html", "description": "A page"}, "/w/a.html", "/w/a.html"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newTranscriptEnv(t)
			e.write(t, agentRow(map[string]any{"type": "tool_use", "id": "toolu_1", "name": c.tool, "input": c.input}), resultRow("toolu_1", "exit 1", true))
			it := tailRead(t, e).Items[0]
			if it.Tool.Summary != c.step || it.Tool.Status != "failed" || !it.Tool.HasInput {
				t.Errorf("step = %+v, want %q", it.Tool, c.step)
			}
			raw, _ := json.Marshal(c.input)
			d, ok, err := Plugin{}.Item(context.Background(), e.target(e.path), e.query(""), it.ID)
			if err != nil || !ok || d.Input != string(raw) {
				t.Errorf("opened = %q %v %v, want the whole input", d.Input, ok, err)
			}
			if p := buildPrompt(hookInput{ToolName: c.tool, ToolInput: raw}); p.Title != c.tool+": "+c.prompt || p.Detail != string(raw) {
				t.Errorf("prompt = %q, %q", p.Title, p.Detail)
			}
		})
	}
}

func TestTranscriptTornLastLine(t *testing.T) {
	e := newTranscriptEnv(t)
	full := userRow("being written")
	e.write(t, userRow("one"), full[:10])
	p := tailRead(t, e)
	if got := fmt.Sprint(texts(p.Items)); got != "[user:one]" {
		t.Fatalf("tail = %v", got)
	}
	if live := liveRead(t, e, p.After); len(live.Items) != 0 {
		t.Fatalf("a torn line was read: %v", texts(live.Items))
	}
	e.append(t, full[10:])
	live := liveRead(t, e, p.After)
	if got := fmt.Sprint(texts(live.Items)); got != "[user:being written]" {
		t.Fatalf("completed line = %v", got)
	}
	if again := liveRead(t, e, live.After); len(again.Items) != 0 {
		t.Fatalf("the line came twice: %v", texts(again.Items))
	}
}

func TestTranscriptNewEpoch(t *testing.T) {
	e := newTranscriptEnv(t)
	e.write(t, userRow("one"), userRow("two"))
	p := tailRead(t, e)
	// Truncated: a fresh tail.
	e.write(t, userRow("z"))
	live := liveRead(t, e, p.After)
	if !live.Reset || fmt.Sprint(texts(live.Items)) != "[user:z]" {
		t.Fatalf("truncation = %v %v", live.Reset, texts(live.Items))
	}
	// Another inode of the same size and more: a fresh tail, also for an
	// older page.
	e.write(t, userRow("one"), userRow("two"), userRow("three"))
	p = tailRead(t, e)
	swap := e.path + ".new"
	os.WriteFile(swap, []byte(userRow("four")+userRow("five")+userRow("six")+userRow("seven")), 0o644)
	if err := os.Rename(swap, e.path); err != nil {
		t.Fatal(err)
	}
	live = liveRead(t, e, p.After)
	if !live.Reset || fmt.Sprint(texts(live.Items)) != "[user:four user:five user:six user:seven]" {
		t.Fatalf("inode swap = %v %v", live.Reset, texts(live.Items))
	}
	ino, _, _, _ := parseCursor(p.After, "l")
	old := olderRead(t, e, cursor("b", ino, 10, 0))
	if !old.Reset || len(old.Items) != 4 {
		t.Fatalf("an older page of another inode = %v %v", old.Reset, texts(old.Items))
	}
}

func TestTranscriptOversizedRows(t *testing.T) {
	e := newTranscriptEnv(t)
	// A row over the 4 MiB budget at the tail: the read that found the last
	// newline counts against the budget too.
	e.write(t, userRow("old"), bigRow(5<<20+100))
	p := tailRead(t, e)
	if got := fmt.Sprint(texts(p.Items)); got != "[note:A row of at least 3.9 MiB is not shown.]" || p.Before == "" {
		t.Fatalf("tail = %v %q", got, p.Before)
	}
	if _, _, seen, _ := parseCursor(p.Before, "b"); seen == 0 {
		t.Fatalf("the cursor carries no discard state: %s", p.Before)
	}
	items, _ := all(t, e)
	if got := fmt.Sprint(texts(items)); got != "[user:old note:A row of 5.0 MiB is not shown.]" {
		t.Fatalf("all = %v", got)
	}
	// A row over jsonl.LineCap in the middle, across several continuations.
	var rows []string
	for i := range 3 {
		rows = append(rows, userRow("before "+strconv.Itoa(i)))
	}
	rows = append(rows, bigRow(9<<20+500))
	for i := range 3 {
		rows = append(rows, userRow("after "+strconv.Itoa(i)))
	}
	e.write(t, rows...)
	items, pages := all(t, e)
	want := "[user:before 0 user:before 1 user:before 2 note:A row of 9.0 MiB is not shown. user:after 0 user:after 1 user:after 2]"
	if got := fmt.Sprint(texts(items)); got != want || pages < 3 {
		t.Fatalf("all (%d pages) = %v", pages, got)
	}
	// A live read shrinks a row over jsonl.LineCap: its long string is left out.
	p = tailRead(t, e)
	e.append(t, bigRow(2<<20), userRow("last"))
	live := liveRead(t, e, p.After)
	if got := fmt.Sprint(texts(live.Items)); got != "[user:[2.0 MiB not shown] user:last]" {
		t.Fatalf("live = %v", got)
	}
}

func TestTranscriptRowSplitByTheBudget(t *testing.T) {
	e := newTranscriptEnv(t)
	half := userRow(strings.Repeat("h", 512<<10))
	var rows []string
	rows = append(rows, userRow("oldest"), half)
	// About 3.8 MiB of rows after it: the budget ends inside it.
	for range 38 {
		rows = append(rows, skipped(100<<10))
	}
	rows = append(rows, userRow("newest"))
	e.write(t, rows...)
	p := tailRead(t, e)
	if got := fmt.Sprint(texts(p.Items)); got != "[user:newest]" || p.Before == "" {
		t.Fatalf("tail = %v", got)
	}
	items, _ := all(t, e)
	if got := fmt.Sprint(texts(items)); got != "[user:oldest user:h"+strconv.Itoa(512<<10)+" user:newest]" {
		t.Fatalf("all = %v", got)
	}
}

func TestTranscriptSkippedRowsAdvance(t *testing.T) {
	e := newTranscriptEnv(t)
	rows := []string{userRow("start")}
	for range 100 {
		rows = append(rows, skipped(100<<10)) // 10 MiB
	}
	rows = append(rows, userRow("end"))
	e.write(t, rows...)
	items, pages := all(t, e)
	if got := fmt.Sprint(texts(items)); got != "[user:start user:end]" || pages < 3 {
		t.Fatalf("all (%d pages) = %v", pages, got)
	}
}

func TestTranscriptCallBeyondTheBudget(t *testing.T) {
	e := newTranscriptEnv(t)
	rows := []string{agentRow(callBlock("toolu_far", "Bash", "sleep 1"))}
	// Past the tail's budget, within the older page's forward read.
	for range 32 {
		rows = append(rows, skipped(100<<10))
	}
	rows = append(rows, resultRow("toolu_far", "done", false), agentRow(callBlock("toolu_near", "Bash", "pwd")),
		skipped(1<<20), resultRow("toolu_near", "/tmp", false))
	e.write(t, rows...)
	p := tailRead(t, e)
	want := "[tool::call not shown:completed tool:Bash:pwd:completed]"
	if got := fmt.Sprint(texts(p.Items)); got != want {
		t.Fatalf("tail = %v, want %s", got, want)
	}
	d, ok, _ := Plugin{}.Item(context.Background(), e.target(e.path), e.query(""), p.Items[0].ID)
	if !ok || d.Output != "done" || d.Input != "" {
		t.Fatalf("a result without its call = %+v %v", d, ok)
	}
	// The older page shows the call with its result, found forward.
	items, _ := all(t, e)
	if got := fmt.Sprint(texts(items)); got != "[tool:Bash:sleep 1:completed tool::call not shown:completed tool:Bash:pwd:completed]" {
		t.Fatalf("all = %v", got)
	}
}

func TestTranscriptPageLimit(t *testing.T) {
	e := newTranscriptEnv(t)
	var rows []string
	for i := range 150 {
		rows = append(rows, userRow("m"+strconv.Itoa(i)))
	}
	e.write(t, rows...)
	p := tailRead(t, e)
	if len(p.Items) != 60 || p.Items[59].Text != "m149" || p.Items[0].Text != "m90" {
		t.Fatalf("tail = %d items", len(p.Items))
	}
	items, pages := all(t, e)
	if len(items) != 150 || pages != 3 {
		t.Fatalf("all = %d items in %d pages", len(items), pages)
	}
	for i, it := range items {
		if it.Text != "m"+strconv.Itoa(i) {
			t.Fatalf("item %d = %q", i, it.Text)
		}
	}
	// More new items than one live read holds: a fresh tail.
	var more []string
	for i := range 70 {
		more = append(more, userRow("n"+strconv.Itoa(i)))
	}
	e.append(t, more...)
	if live := liveRead(t, e, p.After); !live.Reset || len(live.Items) != 60 {
		t.Fatalf("a large live read = %v %d", live.Reset, len(live.Items))
	}
}

// One budget per read: a full page's search for a result's call reads only
// what the page left, and never again past it for a row it ended at.
func TestTranscriptCallSearchKeepsTheBudget(t *testing.T) {
	e := newTranscriptEnv(t)
	rows := []string{userRow(strings.Repeat("u", 600<<10))}
	for range 30 {
		rows = append(rows, skipped(100<<10))
	}
	rows = append(rows, resultRow("toolu_gone", "out", false))
	for i := range 59 {
		rows = append(rows, userRow("m"+strconv.Itoa(i)))
	}
	e.write(t, rows...)
	s, why := openSource(e.target(e.path), e.query(""))
	if s == nil {
		t.Fatal(why)
	}
	defer s.f.Close()
	r := jsonl.New(s.f)
	end, _, err := r.LastRowEnd(s.size)
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.before(r, harness.ConversationPage{}, jsonl.Position{Off: end}, 60, end)
	if err != nil || len(page.Items) != 60 {
		t.Fatalf("page: %v %d items", err, len(page.Items))
	}
	if r.Budget < 0 {
		t.Fatalf("the read went %d bytes past its budget", -r.Budget)
	}
}

// A FIFO at the transcript's path is refused at once: the open does not
// wait for a writer.
func TestTranscriptFIFORefused(t *testing.T) {
	e := newTranscriptEnv(t)
	if err := syscall.Mkfifo(e.path, 0o600); err != nil {
		t.Skip("no FIFO here:", err)
	}
	done := make(chan harness.ConversationPage, 1)
	go func() {
		p, _ := Plugin{}.Tail(context.Background(), e.target(e.path), e.query(""))
		done <- p
	}()
	select {
	case p := <-done:
		if p.Unavailable != badTranscript {
			t.Fatalf("a FIFO = %q", p.Unavailable)
		}
	case <-time.After(20 * time.Second):
		// Release the blocked open so the test ends.
		if w, err := os.OpenFile(e.path, os.O_WRONLY, 0); err == nil {
			w.Close()
		}
		t.Fatal("the open waited on a FIFO")
	}
}
