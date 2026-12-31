package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/awake"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestWatchPrinterActivityDeleted(t *testing.T) {
	t.Parallel()
	all := "The activity of this closed work was deleted on 2026-11-29."
	earlier := "Earlier activity of this closed work was deleted on 2026-11-29."
	item := func(text string, remains, full bool) service.WatchLine {
		l := service.WatchLine{At: "2026-11-29T01:00:00Z", Text: text, Deleted: &service.DeletedActivity{At: "2026-11-29T01:00:00Z", By: "period", Remains: remains}}
		if full {
			l.Entry = &service.TranscriptEntry{Entry: host.Entry{Kind: service.KindActivityDeleted, Text: text}}
		}
		return l
	}
	for _, full := range []bool{false, true} {
		var out bytes.Buffer
		p := &printer{out: &out, full: full, seen: map[string]service.WatchTask{}}
		p.page(service.WatchPage{Snapshot: &service.WatchSnapshot{Lines: []service.WatchLine{item(all+"\x1b[2J", false, full)}}})
		if got := out.String(); !strings.Contains(got, all) || strings.Contains(got, "\x1b") {
			t.Fatalf("full %v: output = %q", full, got)
		}
		out.Reset()
		p = &printer{out: &out, full: full, seen: map[string]service.WatchTask{}}
		rest := service.WatchLine{TaskID: "task_1", At: "2026-11-30T10:00:00Z", Text: "tool: run (completed)"}
		if full {
			rest.Entry = &service.TranscriptEntry{Entry: host.Entry{Kind: "note", Text: rest.Text}}
		}
		p.page(service.WatchPage{Snapshot: &service.WatchSnapshot{Lines: []service.WatchLine{item(earlier, true, full), rest}}})
		got := out.String()
		if at, line := strings.Index(got, earlier), strings.Index(got, "tool: run (completed)"); at < 0 || line < at || strings.Count(got, "was deleted") != 1 {
			t.Fatalf("full %v: watch with lines left = %q", full, got)
		}
	}
	var task bytes.Buffer
	showTask(&task, service.TaskDetail{Task: service.Task{ID: "task_1", State: "completed"}, Activity: []string{all}, DeletedActivity: &service.DeletedActivity{By: "period"}})
	if !strings.Contains(task.String(), "activity\n  "+all) {
		t.Fatalf("task view = %q", task.String())
	}
	task.Reset()
	showTask(&task, service.TaskDetail{Task: service.Task{ID: "task_1", State: "completed"}, Activity: []string{earlier, "tool: run (completed)"},
		DeletedActivity: &service.DeletedActivity{By: "period", Remains: true}})
	if !strings.Contains(task.String(), "activity\n  "+earlier+"\n  tool: run (completed)") {
		t.Fatalf("task view with lines left = %q", task.String())
	}
}

// The watch view is plain lines; nothing from the daemon (executor summaries
// and timeline text) can put a control sequence on the terminal. A status is
// printed again only when it changed.
func TestWatchPrinter(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	p := &printer{out: &out, context: true, seen: map[string]service.WatchTask{}}
	done := service.WatchTask{TaskID: "task_0123456789abcdef", State: "completed", Outcome: "succeeded", Summary: "ok\x1b]0;pwned\x07"}
	p.page(service.WatchPage{Snapshot: &service.WatchSnapshot{
		Tasks: []service.WatchTask{done},
		Lines: []service.WatchLine{{TaskID: done.TaskID, At: "2026-10-06T10:00:00Z", Text: "tool: run\x1b[2J (completed)"}},
	}})
	p.page(service.WatchPage{Tasks: []service.WatchTask{done}, Lines: []service.WatchLine{{TaskID: done.TaskID, Text: "message: hi\nthere"}}})
	stuck := service.WatchTask{TaskID: "task_fedcba9876543210", State: "submitted", HostUnreachable: "host link unreachable"}
	p.page(service.WatchPage{Tasks: []service.WatchTask{done, stuck}})
	p.page(service.WatchPage{Reset: true, Dropped: 7, Snapshot: &service.WatchSnapshot{}})
	got := out.String()
	if strings.ContainsAny(got, "\x1b\x07") {
		t.Fatalf("control characters reached the terminal: %q", got)
	}
	for _, want := range []string{"== task_0123456789abcdef completed, generation 0: succeeded: ok ]0;pwned",
		"task_01234567 tool: run [2J (completed)", "--:--:-- task_01234567 message: hi there", "-- 7 lines dropped",
		"== task_fedcba9876543210 submitted, generation 0; host unreachable: host link unreachable"} {
		if !strings.Contains(got, want) {
			t.Fatalf("output lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "== task_0123") != 1 {
		t.Fatalf("an unchanged status was printed again:\n%s", got)
	}
}

// Without --full, each tool call shows once per state: the bare
// announcement of a call without input is dropped, an update without a
// status keeps the call's last one, adjacent lines of one call fold into the
// last, and a later page adds a line only when the call's state changed.
func TestWatchFoldsToolCalls(t *testing.T) {
	t.Parallel()
	const id = "task_0123456789abcdef"
	at := "2026-10-08T10:00:00Z"
	// tool is a line as the host makes it: the text with the status, cut at
	// the line limit, and the call's structured title and status.
	tool := func(title, call, status string, noInput bool) service.WatchLine {
		text := "tool: " + title
		if status != "" {
			text += " (" + status + ")"
		}
		return service.WatchLine{TaskID: id, At: at, Text: host.OneLine(text, host.LineLimit),
			Tool: &service.WatchTool{ID: call, Title: title, Status: status, NoInput: noInput}}
	}
	msg := service.WatchLine{TaskID: id, At: at, Text: "message: done"}
	var out bytes.Buffer
	p := &printer{out: &out, seen: map[string]service.WatchTask{}}
	// pages feeds each line as its own page, a live stream.
	pages := func(lines ...service.WatchLine) []string {
		out.Reset()
		for _, l := range lines {
			p.page(service.WatchPage{Lines: []service.WatchLine{l}})
		}
		return strings.Split(strings.TrimSpace(out.String()), "\n")
	}
	expect := func(lines []string, want ...string) {
		t.Helper()
		if len(lines) != len(want) {
			t.Fatalf("got %d lines, want %d:\n%s", len(lines), len(want), strings.Join(lines, "\n"))
		}
		for i, w := range want {
			if !strings.HasSuffix(lines[i], w) {
				t.Fatalf("line %d = %q, want %q", i, lines[i], w)
			}
			if len(lines[i]) > len("   15:04:05 ")+host.LineLimit || strings.ContainsAny(lines[i], "\x1b\x07") {
				t.Fatalf("line %d is over the limit or unsafe: %q", i, lines[i])
			}
		}
	}
	// One read: the Claude adapter's three updates of one Bash call, then a
	// second call whose start and end are adjacent.
	p.page(service.WatchPage{Snapshot: &service.WatchSnapshot{Lines: []service.WatchLine{
		tool("Terminal", "c1", "pending", true),
		tool("go test ./...", "c1", "", false),
		tool("go test ./...", "c1", "completed", true),
		tool("Read a.go", "c2", "pending", false),
		tool("Read a.go", "c2", "completed", true),
		msg,
	}}})
	expect(strings.Split(strings.TrimSpace(out.String()), "\n"),
		"tool: go test ./... (completed)", "tool: Read a.go (completed)", "message: done", "-- watching; Ctrl-C to stop")
	// A live stream adds a line only when the state changed.
	expect(pages(
		tool("Terminal", "c3", "pending", true),
		tool("make check", "c3", "", false),
		tool("make check", "c3", "", true), // output only
		tool("make check", "c3", "in_progress", true),
		tool("make check", "c3", "", true),
		tool("make check", "c3", "completed", true),
	), "tool: make check (pending)", "tool: make check (in_progress)", "tool: make check (completed)")
	// A title whose host line cut the status mid-word: an
	// update without a status is the same state.
	edge := strings.Repeat("e", 145)
	if host.OneLine("tool: "+edge+" (in_progress)", host.LineLimit) == "tool: "+edge+" (in_progress)" {
		t.Fatal("the edge title does not reach the line limit")
	}
	expect(pages(tool(edge, "c4", "in_progress", false), tool(edge, "c4", "", true)), " (in_progress)")
	// A title past the limit is cut; the status always shows, so a change
	// is visible.
	long := strings.Repeat("x", 200) + "\x1b[2J"
	expect(pages(tool(long, "c5", "in_progress", false), tool(long, "c5", "failed", true)), "… (in_progress)", "… (failed)")
	// A line without a title (an old entry) keeps the host's text.
	old := service.WatchLine{TaskID: id, At: at, Text: "tool: Run (completed)", Tool: &service.WatchTool{ID: "c6", Status: "completed"}}
	expect(pages(old, old), "tool: Run (completed)")
	// --full shows every update in the transcript.
	out.Reset()
	p = &printer{out: &out, full: true, seen: map[string]service.WatchTask{}}
	p.page(service.WatchPage{Lines: []service.WatchLine{
		tool("Terminal", "c1", "pending", true), tool("go test ./...", "c1", "completed", true),
	}})
	if got := out.String(); strings.Count(got, "tool: ") != 2 {
		t.Fatalf("--full folded:\n%s", got)
	}
}

// Without --full, a streamed message is one line: a part that continues
// the open line in a later read is appended to it, with the space between
// parts kept, made safe and cut at the line limit; any other output ends
// the line, and a part with no open line starts its own.
func TestWatchJoinsMessageParts(t *testing.T) {
	t.Parallel()
	const id = "task_0123456789abcdef"
	at := "2026-10-08T10:00:00Z"
	part := func(text string, cont bool) service.WatchLine {
		return service.WatchLine{TaskID: id, At: at, Text: host.OneLine("message: "+text, host.LineLimit),
			Part: &service.WatchPart{Kind: "message", Text: text, Cont: cont}}
	}
	var out bytes.Buffer
	p := &printer{out: &out, seen: map[string]service.WatchTask{}}
	for _, l := range []service.WatchLine{part("I read the ", false), part("par", true), part("ser\x1b[2J and", true), part(" ", true),
		part("the tests.", true), {TaskID: id, At: at, Text: "turn ended: end_turn"}, part("again", true)} {
		p.page(service.WatchPage{Lines: []service.WatchLine{l}})
	}
	p.endBody()
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	want := []string{"message: I read the parser [2J and the tests.", "turn ended: end_turn", "message: again"}
	if len(lines) != len(want) {
		t.Fatalf("got:\n%s", out.String())
	}
	for i, w := range want {
		if !strings.HasSuffix(lines[i], w) {
			t.Fatalf("line %d = %q, want %q", i, lines[i], w)
		}
	}
	// A long message stops at the limit with an ellipsis.
	out.Reset()
	p.page(service.WatchPage{Lines: []service.WatchLine{part("start", false)}})
	for range 40 {
		p.page(service.WatchPage{Lines: []service.WatchLine{part("0123456789", true)}})
	}
	p.endBody()
	got := strings.TrimSuffix(out.String(), "\n")
	if strings.Count(got, "\n") != 0 || !strings.HasSuffix(got, "…") || len(got) != len("   15:04:05 ")+host.LineLimit {
		t.Fatalf("long message = %q (%d bytes)", got, len(got))
	}
}

// The open line's state is explicit: a message whose own text
// ends with an ellipsis still takes its next part, and a line that is cut
// at any length ends with the marker within the limit.
func TestWatchMessageLineState(t *testing.T) {
	t.Parallel()
	feed := func(parts ...string) string {
		var out bytes.Buffer
		p := &printer{out: &out, seen: map[string]service.WatchTask{}}
		for i, s := range parts {
			p.page(service.WatchPage{Lines: []service.WatchLine{{TaskID: "task_1", Text: host.OneLine("message: "+s, host.LineLimit),
				Part: &service.WatchPart{Kind: "message", Text: s, Cont: i > 0}}}})
		}
		p.endBody()
		return strings.TrimSuffix(out.String(), "\n")
	}
	if got := feed("Checking…", " done; tests failed"); !strings.HasSuffix(got, "message: Checking… done; tests failed") {
		t.Fatalf("literal ellipsis: %q", got)
	}
	prefix := len("   --:--:-- ")
	for n := 145; n <= 152; n++ { // the first line at 154 to 161 bytes
		head := strings.Repeat("x", n)
		got := feed(head, " FAILED")
		if !strings.HasSuffix(got, "…") || len(got)-prefix != host.LineLimit || strings.Count(got, "\n") != 0 {
			t.Errorf("head of %d bytes: %q (%d bytes)", n+len("message: "), got, len(got)-prefix)
		}
		// Without a next part, a line that fits shows whole.
		if one := feed(head); (len("message: ")+n <= host.LineLimit) != !strings.HasSuffix(one, "…") {
			t.Errorf("head of %d bytes alone: %q", n+len("message: "), one)
		}
	}
	// A cut part (the transcript left text out) ends the line with the marker.
	var out bytes.Buffer
	p := &printer{out: &out, seen: map[string]service.WatchTask{}}
	p.page(service.WatchPage{Lines: []service.WatchLine{{TaskID: "task_1", Text: "message: short",
		Part: &service.WatchPart{Kind: "message", Text: "short", Cut: true}}}})
	p.page(service.WatchPage{Lines: []service.WatchLine{{TaskID: "task_1", Text: "message: more",
		Part: &service.WatchPart{Kind: "message", Text: "more", Cont: true}}}})
	p.endBody()
	if got := out.String(); !strings.HasSuffix(got, "message: short…\n") {
		t.Fatalf("cut part: %q", got)
	}
}

func TestWatchArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"task", "watch"}, {"task", "watch", "--originator", "o"},
		{"task", "watch", "--originator", "o", "--task", "task_1", "extra"}, {"session", "watch", "--originator", "o", "--task", "task_1"},
		{"task", "watch", "--originator", "o", "--task", "task_1", "--limit"}} {
		var out, stderr bytes.Buffer
		if err := Run(context.Background(), append([]string{"--state-dir", t.TempDir()}, args...), &out, &stderr, "test"); err == nil {
			t.Fatalf("%v succeeded", args)
		}
	}
}

// The full transcript renders every entry kind as plain text: a streamed
// message continues across pages, cut text says how much is missing, bodies
// wrap to the width, and no escape sequence or control character from the
// executor reaches the terminal; styling is the printer's own, on request.
func TestTranscriptPrinter(t *testing.T) {
	t.Parallel()
	const evil = "ok\x1b]0;pwned\x07 tests\x1b[2J passed\x1b]8;;http://evil\x1b\\link\x1b]8;;\x1b\\ \u009b31mred\u202e\r\nend\x1b"
	id := "task_0123456789abcdef"
	at := "2026-10-06T10:00:00Z"
	line := func(e host.Entry) service.WatchLine {
		return service.WatchLine{TaskID: id, At: at, Text: "summary", Entry: &service.TranscriptEntry{Entry: e}}
	}
	var out bytes.Buffer
	p := &printer{out: &out, full: true, width: 40, seen: map[string]service.WatchTask{}}
	permission := line(host.Entry{Kind: "permission", Tool: &host.EntryTool{Kind: "execute", Title: "Run\x1b[31m tests", Input: "command: rm\x07 -rf x"}, Options: []string{"Allow", "Reject"}})
	permission.Entry.ApprovalID = "appr_1"
	decision := line(host.Entry{Kind: "decision", Answer: "allow", By: "link"})
	decision.Entry.DecidedBy = "owner"
	p.page(service.WatchPage{Lines: []service.WatchLine{
		line(host.Entry{Kind: "turn", Turn: 1, Text: "fix the parser"}),
		line(host.Entry{Kind: "thought", Text: "Considering"}),
		line(host.Entry{Kind: "thought", Text: "\n "}),
		line(host.Entry{Kind: "thought", Text: "Another", Cont: true}),
		line(host.Entry{Kind: "thought", Text: "\n "}),
		line(host.Entry{Kind: "message", Text: "Running the "}),
	}})
	p.page(service.WatchPage{Lines: []service.WatchLine{
		line(host.Entry{Kind: "message", Text: "tests now, with a sentence long enough to wrap twice.\nThen.", Cont: true}),
		line(host.Entry{Kind: "plan", Plan: []host.PlanItem{{Content: "Run", Status: "completed"}, {Content: "Fix", Status: "in_progress"}, {Content: "Report"}}}),
		line(host.Entry{Kind: "tool", Tool: &host.EntryTool{Kind: "execute", Title: "Run tests", Status: "pending", Input: "command: go test\ttimeout: 60"}}),
		line(host.Entry{Kind: "tool", Tool: &host.EntryTool{Title: "Run tests", Status: "completed", Output: evil, OutputCut: 1234}}),
		line(host.Entry{Kind: "tool", Tool: &host.EntryTool{Title: "ls", Words: "List it", Command: "ls &&\nls", Input: "timeout: 60"}}),
		permission, decision,
		line(host.Entry{Kind: "turn_end", Turn: 1, Stop: "end_turn"}),
		line(host.Entry{Kind: "idle"}),
		line(host.Entry{Kind: "stop", Text: "adapter-processes-gone"}),
		line(host.Entry{Kind: "report", Report: &host.EntryReport{Outcome: "succeeded", Summary: "all\x1b[8m done", Branch: "fix/parser", Commits: []string{"abc123"}, More: 2}}),
		line(host.Entry{Kind: "note", Text: "recovery: interrupted"}),
	}})
	p.endBody()
	got := out.String()
	if strings.ContainsAny(got, "\x1b\x07\u009b\u202e\r") {
		t.Fatalf("control characters reached the terminal: %q", got)
	}
	for _, want := range []string{
		"turn 1 started\n  fix the parser\n",
		"thinking\n  Considering\n", "thinking (continued)\n  Another\n",
		"assistant\n  Running the tests now, with a sentence\n  long enough to wrap twice.\n  Then.\n",
		"plan\n  [x] Run\n  [~] Fix\n  [ ] Report\n",
		"tool [execute] Run tests (pending)\n  > command: go test        timeout: 60\n",
		"tool Run tests (completed)\n  | ok tests passedlink red\n  | end\n  … 1234 more bytes not shown\n",
		"tool ls\n  > command: ls &&\n  > ls\n  > description: List it\n  > timeout: 60\n",
		"permission requested: [execute] Run tests (appr_1)\n  > command: rm -rf x\n  options: Allow, Reject\n",
		"permission answered: allow by the owner\n",
		"turn 1 ended: end_turn\n", "idle: the turn ended without a report\n", "stopped: adapter-processes-gone\n",
		"report: succeeded\n  all done\n  branch: fix/parser\n  commit: abc123\n  … 2 more items\n",
		"recovery: interrupted\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("output lacks %q:\n%s", want, got)
		}
	}
	if n := strings.Count(got, "thinking"); n != 2 {
		t.Fatalf("%d thoughts shown, want the two with words:\n%s", n, got)
	}
	for _, l := range strings.Split(got, "\n") {
		if !strings.HasPrefix(l, "  | ") && len([]rune(l)) > 40 && strings.HasPrefix(l, "  ") {
			t.Fatalf("body line wider than 40: %q", l)
		}
	}
	// A continuation without its start (a snapshot cut mid-message) says so.
	out.Reset()
	p = &printer{out: &out, full: true, context: true, color: true, seen: map[string]service.WatchTask{}}
	p.page(service.WatchPage{Lines: []service.WatchLine{line(host.Entry{Kind: "message", Text: "tail\x1b[2J", Cont: true})}})
	p.endBody()
	if got := out.String(); !strings.HasPrefix(got, "\x1b[2m") || !strings.HasSuffix(got, " task_01234567\x1b[0m \x1b[1massistant (continued)\x1b[0m\n  tail\n") || strings.Contains(got, "[2J") {
		t.Fatalf("styled continuation = %q", got)
	}
}

// safeText keeps text, newlines and tabs and drops escape sequences whole,
// cutting an unterminated one at the next control character.
func TestSafeText(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"plain\ttext\nnext":                 "plain\ttext\nnext",
		"a\x1b[1;31mb\x1b[0m":               "ab",
		"t\x1b]0;title\x07x":                "tx",
		"t\x1b]0;title\x1b\\x":              "tx",
		"unterminated\x1b]0;title\nshown":   "unterminated\nshown",
		"c1\u009b2Jx\u009d0;t\u009cy":       "c1xy",
		"esc\x1bMx\x1b":                     "escx",
		"bidi\u202egnp\u200b.exe\x00\x7f\r": "bidignp.exe\n",
		"中文 ok":                             "中文 ok",
	} {
		if got := safeText(in); got != want {
			t.Errorf("safeText(%q) = %q, want %q", in, got, want)
		}
	}
}

// A watch whose daemon stays unreachable ends after watchGiveUp with an
// error that says so, instead of retrying forever.
func TestWatchGivesUpOnAGoneDaemon(t *testing.T) {
	old := watchGiveUp
	watchGiveUp = 1500 * time.Millisecond
	t.Cleanup(func() { watchGiveUp = old })
	var out, stderr bytes.Buffer
	start := time.Now()
	err := Run(context.Background(), []string{"--state-dir", t.TempDir(), "session", "watch", "--originator", "o", "--context", "ctx_1"}, &out, &stderr, "test")
	if err == nil || !strings.Contains(err.Error(), "unreachable for 1.5s; watch ends") || time.Since(start) > 10*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
	if !strings.Contains(out.String(), "daemon unreachable; retrying for up to 1.5s") {
		t.Fatal(out.String())
	}
}

// cuejack status shows every agent's name with its source; two shown agents
// with the same name each add the short id of their handle.
func TestStatusTellsSharedNamesApart(t *testing.T) {
	t.Parallel()
	agent := func(handle, name, source string) service.StatusAgent {
		return service.StatusAgent{Handle: handle, RecordedName: task.RecordedName{Name: name, Source: source}, Kind: "session", Harness: "claude", Status: "idle"}
	}
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/r/.git", Workspaces: []service.StatusWorkspace{
		{Kind: "local", Path: "/r", Agents: []service.StatusAgent{
			agent("claude-cli-aaaaaa", "Fix the parser", "auto"),
			agent("claude-cli-bbbbbb", "Fix the parser", "auto"),
			agent("claude-cli-cccccc", "lead", "user"),
			agent("claude-cli-dddddd", "", ""),
		}},
	}}}}
	var b strings.Builder
	showStatus(&b, s, time.Now())
	out := b.String()
	for _, want := range []string{"claude-cli-aaaaaa Fix the parser · aaaaaa (auto)", "claude-cli-bbbbbb Fix the parser · bbbbbb (auto)",
		"claude-cli-cccccc lead (user) (claude)",
		// An unnamed agent shows its nickname.
		"claude-cli-dddddd " + task.Nickname("claude-cli-dddddd") + " (nickname) (claude)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("%q not in:\n%s", want, out)
		}
	}
}

// These two handles share one nickname.
func TestSharedNicknameGetsTheShortID(t *testing.T) {
	t.Parallel()
	a, b := "claude-impl-000188", "claude-impl-000214"
	if task.Nickname(a) != task.Nickname(b) {
		t.Fatal("the pinned handles no longer share a nickname")
	}
	agent := func(handle string) service.StatusAgent {
		return service.StatusAgent{Handle: handle, Kind: "executor", Harness: "claude", Status: "idle"}
	}
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/r/.git", Workspaces: []service.StatusWorkspace{
		{Kind: "local", Path: "/r", Agents: []service.StatusAgent{agent(a), agent(b)}},
	}}}}
	var out strings.Builder
	showStatus(&out, s, time.Now())
	for _, want := range []string{a + " " + task.Nickname(a) + " · 000188 (nickname)", b + " " + task.Nickname(b) + " · 000214 (nickname)"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("%q not in:\n%s", want, out.String())
		}
	}
}

func TestStatusShowsAsleep(t *testing.T) {
	t.Parallel()
	s := service.Status{Repositories: []service.StatusRepository{{Repository: "/r/.git", Workspaces: []service.StatusWorkspace{
		{Kind: "local", Path: "/r", Agents: []service.StatusAgent{
			{Handle: "claude-impl-aaaaaa", Kind: "executor", Harness: "claude", Status: "idle", Asleep: true},
			{Handle: "claude-impl-bbbbbb", Kind: "executor", Harness: "claude", Status: "idle"},
			{Handle: "claude-impl-cccccc", Kind: "executor", Harness: "claude", Status: "idle", Awake: &host.AwakeReason{Kind: host.AwakeBackground, Count: 1}},
			{Handle: "codex-impl-dddddd", Kind: "executor", Harness: "codex", Status: "idle", Awake: &host.AwakeReason{Kind: host.AwakeHarness}},
		}},
	}}}}
	var b strings.Builder
	showStatus(&b, s, time.Now())
	out := b.String()
	if strings.Count(out, "idle · asleep") != 1 {
		t.Fatalf("want one asleep agent:\n%s", out)
	}
	if strings.Count(out, "idle · awake: 1 background process") != 1 || strings.Count(out, "awake:") != 1 {
		t.Fatalf("want one awake reason, none for the harness kind:\n%s", out)
	}
}

func TestStatusShowsKeepAwake(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		view *awake.View
		want string
	}{
		{&awake.View{Setting: awake.OnPower, State: awake.Holding}, "keep awake: on power, holding (the display still sleeps; a closed lid without an external display still sleeps)\n"},
		{&awake.View{Setting: awake.SettingOff, State: awake.Off}, "keep awake: off\n"},
		{&awake.View{Setting: awake.OnPower, State: awake.Unsupported}, "keep awake: on power, not supported on this system\n"},
		{&awake.View{Setting: awake.OnPower, State: "failed: caffeinate ended: exit status 1"}, "keep awake: on power, failed: caffeinate ended: exit status 1\n"},
		{&awake.View{State: "failed: cannot read the setting: disk I/O error"}, "keep awake: failed: cannot read the setting: disk I/O error\n"},
		{nil, ""},
	} {
		var b strings.Builder
		showStatus(&b, service.Status{KeepAwake: test.view}, time.Now())
		got, _, _ := strings.Cut(strings.SplitN(b.String(), "\n", 2)[1], "no agents")
		if got != test.want {
			t.Fatalf("%+v: %q, want %q", test.view, got, test.want)
		}
	}
}

func TestWatchPrinterShowsTheTurnNote(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	p := &printer{out: &out, seen: map[string]service.WatchTask{}}
	ending := service.WatchTask{TaskID: "task_0123456789abcdef", State: "completed", Outcome: "succeeded", Summary: "ok", Turn: "reported; the turn is ending"}
	ended := ending
	ended.Turn = ""
	p.page(service.WatchPage{Snapshot: &service.WatchSnapshot{Tasks: []service.WatchTask{ending}}})
	p.page(service.WatchPage{Tasks: []service.WatchTask{ended}})
	got := out.String()
	for _, want := range []string{"== task_0123456789abcdef completed (reported; the turn is ending), generation 0: succeeded: ok\n",
		"== task_0123456789abcdef completed, generation 0: succeeded: ok\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("output lacks %q:\n%s", want, got)
		}
	}
}

func TestSendsArePrinted(t *testing.T) {
	t.Parallel()
	sends := []service.Send{
		{MessageID: "msg_1", AttemptID: "att_1", To: "claude-cli-aaaaaa", Text: "CI failed\x1b[31m on main", State: "queued", At: "2026-10-26T10:00:00Z"},
		{MessageID: "msg_2", AttemptID: "att_1", To: "codex-bbbbbb", Sibling: true, Text: "rebase first", State: "queued", At: "2026-10-26T10:05:00Z"},
	}
	var b bytes.Buffer
	showTask(&b, service.TaskDetail{Task: service.Task{ID: "task_1"}, Sends: sends, SendCount: 3})
	show := b.String()
	for _, want := range []string{"sends (the last 2 of 3)", "originator claude-cli-aaaaaa", "sibling codex-bbbbbb", "att_1", "rebase first"} {
		if !strings.Contains(show, want) {
			t.Fatalf("task show lacks %q:\n%s", want, show)
		}
	}
	if strings.Contains(show, "\x1b") {
		t.Fatalf("task show prints an escape:\n%q", show)
	}
	var out bytes.Buffer
	p := &printer{out: &out, seen: map[string]service.WatchTask{}}
	w := service.WatchTask{TaskID: "task_1", State: "working", Sends: sends[:1], SendCount: 1}
	p.page(service.WatchPage{Snapshot: &service.WatchSnapshot{Tasks: []service.WatchTask{w}}})
	p.page(service.WatchPage{Tasks: []service.WatchTask{w}}) // nothing new
	acked := w
	acked.Sends = []service.Send{sends[0], sends[1]}
	acked.Sends[0].State = "acked"
	p.page(service.WatchPage{Tasks: []service.WatchTask{acked}})
	got := out.String()
	if strings.Count(got, "== task_1 working") != 1 || strings.Count(got, "send to originator claude-cli-aaaaaa (att_1, queued): CI failed") != 1 ||
		!strings.Contains(got, "send msg_1: acked\n") || !strings.Contains(got, "send to sibling codex-bbbbbb (att_1, queued): rebase first\n") ||
		strings.Contains(got, "\x1b") {
		t.Fatalf("watch output:\n%q", got)
	}
}

func TestAgentViewShowsTheRetentionCut(t *testing.T) {
	t.Parallel()
	statement := "Earlier activity of this closed work was deleted on 2026-11-29."
	var b bytes.Buffer
	showAgent(&b, service.AgentDetail{Activity: &service.AgentActivity{Source: "journal", Lines: []service.WatchLine{
		{At: "2026-11-29T01:00:00Z", Text: statement, Deleted: &service.DeletedActivity{At: "2026-11-29T01:00:00Z", By: "period", Remains: true}},
		{TaskID: "task_1", At: "2026-11-30T10:00:00Z", Text: "tool: run (completed)"}}}})
	if at, line := strings.Index(b.String(), statement), strings.Index(b.String(), "tool: run (completed)"); at < 0 || line < at {
		t.Fatalf("agent view = %q", b.String())
	}
}

func TestTaskViewSaysASizeCut(t *testing.T) {
	t.Parallel()
	statement := "The activity of this closed work was deleted on 2026-11-29."
	var b bytes.Buffer
	showTask(&b, service.TaskDetail{Task: service.Task{ID: "task_1", State: "completed"}, Cut: true})
	if got := b.String(); strings.Count(got, taskCutLine) != 1 || strings.Contains(got, "activity\n") {
		t.Fatalf("a cut view without lines = %q", got)
	}
	b.Reset()
	showTask(&b, service.TaskDetail{Task: service.Task{ID: "task_1", State: "completed"}, Cut: true, Activity: []string{statement},
		DeletedActivity: &service.DeletedActivity{By: "period"}})
	if got := b.String(); strings.Count(got, taskCutLine) != 1 || !strings.Contains(got, "activity\n  "+statement) {
		t.Fatalf("a cut view with the retention's item = %q", got)
	}
	b.Reset()
	showTask(&b, service.TaskDetail{Task: service.Task{ID: "task_1", State: "completed"}, Activity: []string{"tool: run"}})
	if got := b.String(); strings.Contains(got, "cut") {
		t.Fatalf("a whole view = %q", got)
	}
}
