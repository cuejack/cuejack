package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// A session's tool items carry their plugin's step kind, with short keys that
// tell files apart and name none; an unknown tool and a Cuejack call carry
// none.
func TestSessionConversationSteps(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	step := func(kind harness.StepKind, on ...string) harness.ConversationItem {
		return harness.ConversationItem{Kind: "tool", Tool: &harness.ConversationTool{Name: "x", Status: "completed", Step: harness.ToolStep{Kind: kind, On: on}}}
	}
	var many []string
	for i := range 3 * convStepKeys {
		many = append(many, fmt.Sprintf("/w/%d.go", i))
	}
	delegate := step(harness.StepRun)
	delegate.Tool.Cuejack = "delegate"
	f.add(step(harness.StepEdit, "/w/a.go", "/w/b.go", "/w/a.go"), step(harness.StepRead, "/w/a.go"), step(harness.StepRun),
		step(harness.StepOther), step(""), delegate, step(harness.StepEdit, many...))
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	at := func(i int) *ConversationStep { return c.Items[i].Tool.Step }
	if s := at(0); s == nil || s.Kind != "edit" || len(s.On) != 2 || s.On[0] == s.On[1] {
		t.Fatalf("edit = %+v", s)
	}
	if s := at(1); s == nil || s.Kind != "read" || len(s.On) != 1 || s.On[0] != at(0).On[0] {
		t.Fatalf("read of the same file = %+v, edit = %+v", s, at(0))
	}
	if s := at(2); s == nil || s.Kind != "run" || s.On != nil {
		t.Fatalf("run = %+v", s)
	}
	for i := 3; i < 6; i++ {
		if at(i) != nil {
			t.Fatalf("item %d has step %+v", i, at(i))
		}
	}
	if s := at(6); len(s.On) != convStepKeys {
		t.Fatalf("%d keys", len(s.On))
	}
	if b, _ := json.Marshal(at(0)); strings.Contains(string(b), "/w") {
		t.Fatalf("a step names its file: %s", b)
	}
}

// An executor's tool lines take their kinds from its harness's plugin, where
// the agent's own ACP kind says less.
func TestExecutorConversationSteps(t *testing.T) {
	t.Parallel()
	svc, s := openRoster(t, claude.Plugin{})
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	line := func(id, name, kind string) task.Observation {
		return mustEntry(task.ObsActivity, "tool", host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: id, Name: name, Kind: kind, Title: name, Status: "completed"}})
	}
	ses.add(line("c1", "WebFetch", "fetch"), line("c2", "Read", "read"), line("c3", "Skill", "execute"))
	var got []string
	for _, it := range readConv(t, svc, ConversationRequest{Handle: executorHandle(t, s, tk.ContextID)}).Items {
		if it.Kind == "tool" && it.Tool.Step != nil {
			got = append(got, it.Tool.Step.Kind)
		} else if it.Kind == "tool" {
			got = append(got, "-")
		}
	}
	if fmt.Sprint(got) != "[page read -]" {
		t.Fatalf("steps = %v", got)
	}
}

// A command step is the same from a session's record and from an executor's kept
// lines: the agent's words on its line, and opened the command beside the other
// fields, each cut by itself. The approval of the same call shows its title.
func TestConversationCommandSteps(t *testing.T) {
	t.Parallel()
	command := "cd /w &&\n  make " + strings.Repeat("x", 5000)
	args, _ := json.Marshal(map[string]any{"command": command, "description": "Build it", "timeout": 9})
	check := func(svc *Service, handle string, it ConversationItem) {
		t.Helper()
		d, err := svc.ConversationItem(context.Background(), Owner, handle, it.ID)
		if err != nil || it.Tool.Summary != "Build it" || d.Command != command[:4<<10] || d.CommandCut != len(command)-4<<10 || d.Input != "timeout: 9" || d.InputCut != 0 {
			t.Errorf("%q: %d bytes, cut %d, %q %d %v", it.Tool.Summary, len(d.Command), d.CommandCut, d.Input, d.InputCut, err)
		}
	}
	svc, f, handle := convSession(t)
	f.src.detail = harness.ConversationTool{Summary: "Build it", Input: string(args), Args: args}
	f.add(harness.ConversationItem{ID: "tool", Kind: "tool", Tool: &harness.ConversationTool{Name: "Bash", Summary: "Build it", HasInput: true}})
	check(svc, handle, readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"}).Items[0])

	svc, s := openRoster(t, claude.Plugin{})
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	line := func(kind string, e host.EntryTool) task.Observation {
		return mustEntry(task.ObsActivity, kind, host.Entry{Kind: kind, Tool: &e})
	}
	ses.add(line("tool", host.EntryTool{ID: "c1", Name: "Bash", Title: "Terminal", Status: "pending"}),
		line("tool", host.EntryTool{ID: "c1", Title: "cd /w", Words: "Build it", Command: command[:4<<10], CommandCut: len(command) - 4<<10, Input: "timeout: 9"}),
		line("permission", host.EntryTool{ID: "c1", Title: "cd /w", Input: "command: cd /w\ndescription: Build it"}),
		line("tool", host.EntryTool{ID: "c1", Title: "cd /w", Status: "completed"}))
	handle = executorHandle(t, s, tk.ContextID)
	var steps, approvals int
	for _, it := range readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"}).Items {
		switch it.Kind {
		case "tool":
			steps++
			check(svc, handle, it)
		case "approval":
			approvals++
			if it.Text != "cd /w" {
				t.Errorf("approval = %q", it.Text)
			}
		}
	}
	if steps != 1 || approvals != 1 {
		t.Errorf("%d steps, %d approvals", steps, approvals)
	}
}

// A command alone is an input for every reader: the item, its detail and the
// watch. A new input takes the words on the one before with it; a line without an
// input keeps them.
func TestConversationCommandAlone(t *testing.T) {
	t.Parallel()
	svc, s := openRoster(t, claude.Plugin{})
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	line := func(e host.EntryTool) task.Observation {
		e.ID, e.Name = "c", "Bash"
		return mustEntry(task.ObsActivity, "tool", host.Entry{Kind: "tool", Tool: &e})
	}
	handle := executorHandle(t, s, tk.ContextID)
	check := func(name string, input bool, summary, command string) {
		t.Helper()
		items := slices.DeleteFunc(readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"}).Items, func(it ConversationItem) bool { return it.Kind != "tool" })
		d, err := svc.ConversationItem(context.Background(), Owner, handle, items[0].ID)
		if err != nil || len(items) != 1 || items[0].Tool.Input != input || items[0].Tool.Summary != summary || d.Command != command {
			t.Errorf("%s: %+v, detail %+v, %v", name, items[0].Tool, d, err)
		}
		page, err := svc.Watch(context.Background(), Agent, WatchRequest{Originator: "o", TaskID: tk.ID})
		if err != nil {
			t.Fatal(err)
		}
		if l := page.Snapshot.Lines[len(page.Snapshot.Lines)-1]; l.Tool.NoInput != (command == "" || l.Tool.Status != "") {
			t.Errorf("%s: watch %+v", name, l.Tool)
		}
	}
	ses.add(line(host.EntryTool{Title: "Terminal", Status: "pending"}))
	check("no input yet", false, "Terminal", "")
	ses.add(line(host.EntryTool{Title: "make", Command: "make", Words: "Build it"}))
	check("the command", true, "Build it", "make")
	ses.add(line(host.EntryTool{Title: "make", Status: "in_progress"}))
	check("a status", true, "Build it", "make")
	ses.add(line(host.EntryTool{Title: "make clean", Command: "make clean"}))
	check("another command without words", true, "make clean", "make clean")
	lines, err := s.AttemptLines(context.Background(), ses.att, 0)
	if err != nil || slices.ContainsFunc(lines, func(l task.ConversationLine) bool { return strings.Contains(l.Entry, `"command"`) }) {
		t.Errorf("a page reads the commands: %v", err)
	}
}

// An edit's lines are the same numbers from a session's record and from an
// executor's kept lines, only when the call completed and its harness tells
// them; opened, the change stands for the input and for an output of only diffs.
func TestConversationEditLines(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	edit := harness.NewEdit([]harness.FileChange{{Kind: "update", Path: "/w/clock/a.go", Patch: []string{"@@ -1 +1,2 @@", "-a", "+b", "+c"}}})
	show := func(svc *Service, handle string, it ConversationItem) string {
		d, err := svc.ConversationItem(ctx, Owner, handle, it.ID)
		if err != nil {
			t.Fatal(err)
		}
		lines, opened := "none", ""
		if l := it.Tool.Step.Lines; l != nil {
			lines = fmt.Sprintf("+%d -%d", l.Added, l.Removed)
		}
		if d.Edit != nil {
			opened = d.Edit.Files[0].Path + "\n" + d.Edit.Diffs[0]
		}
		return fmt.Sprintf("%s, %s, %d file, %q, input %q, output %q", it.Tool.Summary, lines, len(it.Tool.Step.On), opened, d.Input, d.Output)
	}
	const diff = `/w/clock/a.go\n@@ -1 +1,2 @@\n-a\n+b\n+c`
	for _, c := range []struct {
		tool harness.ConversationTool
		want string
	}{
		{harness.ConversationTool{Status: "completed", Edit: edit}, `clock/a.go, +2 -1, 1 file, "` + diff + `", input "", output "out"`},
		{harness.ConversationTool{Status: "failed", Error: true, Edit: edit}, `long, none, 1 file, "", input "in", output "out"`},
		{harness.ConversationTool{Status: "", Edit: edit}, `long, none, 1 file, "", input "in", output "out"`},
		{harness.ConversationTool{Status: "completed"}, `long, none, 1 file, "", input "in", output "out"`},
	} {
		svc, f, handle := convSession(t)
		tool := c.tool
		tool.Name, tool.Summary, tool.Input, tool.HasInput, tool.Output = "Edit", "long", "in", true, "out"
		tool.Step = harness.ToolStep{Kind: harness.StepEdit, On: []string{"/w/clock/a.go"}}
		f.src.detail = tool
		f.add(harness.ConversationItem{ID: "tool", Kind: "tool", Tool: &tool})
		if got := show(svc, handle, readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"}).Items[0]); got != c.want {
			t.Errorf("session\n got %s\nwant %s", got, c.want)
		}
	}

	svc, s := openRoster(t, claude.Plugin{})
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	line := func(e host.EntryTool) task.Observation {
		return mustEntry(task.ObsActivity, "tool", host.Entry{Kind: "tool", Tool: &e})
	}
	ses.add(line(host.EntryTool{ID: "c1", Name: "Edit", Title: "long", Status: "pending", Input: "in", Output: "diff a", OutputDiff: 6}),
		line(host.EntryTool{ID: "c1", Output: "\nWARNING", OutputCont: true}),
		line(host.EntryTool{ID: "c1", Status: "completed"}), line(host.EntryTool{ID: "c1", Edit: edit}), // the hook comes last
		line(host.EntryTool{ID: "c2", Name: "Edit", Title: "long", Input: "in", Edit: edit, Output: "diff a", OutputDiff: 6}), line(host.EntryTool{ID: "c2", Status: "failed", Output: "\nrefused", OutputCont: true}),
		line(host.EntryTool{ID: "c3", Name: "Edit", Title: "long", Input: "in", Output: "diff a", OutputDiff: 6, Status: "completed"}))
	handle := executorHandle(t, s, tk.ContextID)
	var got []string
	for _, it := range readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"}).Items {
		if it.Kind == "tool" {
			got = append(got, show(svc, handle, it))
		}
	}
	want := []string{
		`clock/a.go, +2 -1, 1 file, "` + diff + `", input "", output "WARNING"`,
		`long, none, 1 file, "", input "in", output "diff a\nrefused"`,
		`long, none, 0 file, "", input "in", output "diff a"`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("executor\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}
