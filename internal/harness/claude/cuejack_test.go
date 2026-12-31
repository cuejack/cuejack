package claude

import (
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

func TestCuejackItems(t *testing.T) {
	n := []task.Notice{{ID: "n1", Kind: task.NoticeResult, TaskID: "t1"}}
	d := task.RecordedForTest(task.Digest{ID: task.DigestID("o", n), Notices: n})
	digest := delivery.Tools(nil).Text(d)
	// Claude Code wraps a plugin's prompt; this wrapper's text is invented.
	wrapped := "A plugin wrote this:\n" + digest + "\n\nInvented words that end the frame."
	from := func(text string, origin map[string]any) string {
		return row(map[string]any{"type": "user", "timestamp": "2026-10-29T10:00:00Z", "origin": origin, "message": map[string]any{"role": "user", "content": text}})
	}
	plugin := map[string]any{"kind": "plugin", "name": "cuejack"}
	e := newTranscriptEnv(t)
	e.write(t,
		row(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []map[string]any{
			{"type": "tool_use", "id": "c1", "name": "mcp__plugin_cuejack_cuejack__task", "input": map[string]any{"taskId": "t1"}},
			{"type": "tool_use", "id": "c2", "name": "Read", "input": map[string]any{"file_path": "mcp__cuejack__task"}},
			callBlock("c3", "Bash", "mcp__plugin_cuejack_cuejack__delegate"),
		}}}),
		from(wrapped, plugin),
		userRow(digest),
		userRow(strings.Replace(digest, "result", "result!", 1)),
		from(wrapped, map[string]any{"kind": "plugin", "name": "cuejack", "asUser": true}),
		from(wrapped, map[string]any{"kind": "plugin", "name": "other"}),
	)
	items := tailRead(t, e).Items
	if len(items) != 8 {
		t.Fatalf("items = %q", texts(items))
	}
	if c := items[0].Tool; c.Cuejack != "task" || c.Input != `{"taskId":"t1"}` {
		t.Fatalf("Cuejack call = %+v", c)
	}
	for _, it := range items[1:3] {
		if it.Tool.Cuejack != "" || it.Tool.Input != "" {
			t.Fatalf("a call that names a Cuejack tool in its input = %+v", it.Tool)
		}
	}
	if items[3].Digest != d.ID {
		t.Fatalf("delivered digest = %+v", items[3])
	}
	for _, it := range items[4:] {
		if it.Kind != "user" || it.Digest != "" {
			t.Fatalf("not delivered by Cuejack: %+v", it)
		}
	}
	// Hosted: only the tool name the adapter sent counts; a shell call
	// whose command (its title) looks like a bridge tool is not one.
	p := Plugin{}
	for _, c := range []struct{ name, want string }{
		{"mcp__cuejack_executor__send", "send"},
		{"mcp__cuejack_executor__task_done", "task_done"},
		{"Bash", ""},
		{"", ""},
		{"mcp__cuejack__task", ""},
		{"mcp__cuejack_executorx__send", ""},
	} {
		if got, ok := p.CuejackCall(c.name); got != c.want || ok != (c.want != "") {
			t.Errorf("%q = %q %v", c.name, got, ok)
		}
	}
}

func TestCuejackCallResult(t *testing.T) {
	sent := `{"messageId":"msg_1","to":"h@mbp","toName":"lead"}`
	big := `{"name":"` + strings.Repeat("n", harness.CuejackResultLimit) + `"}`
	e := newTranscriptEnv(t)
	e.write(t,
		agentRow(map[string]any{"type": "tool_use", "id": "c1", "name": "mcp__plugin_cuejack_cuejack__send", "input": map[string]any{"to": "lead"}}),
		resultBlocks("c1", map[string]any{"type": "text", "text": sent}),
		agentRow(callBlock("c2", "Bash", "ls")),
		resultRow("c2", sent, false),
		agentRow(map[string]any{"type": "tool_use", "id": "c3", "name": "mcp__plugin_cuejack_cuejack__send", "input": map[string]any{"to": "x"}}),
		resultRow("c3", `{"error":"no"}`, true),
		agentRow(map[string]any{"type": "tool_use", "id": "c4", "name": "mcp__plugin_cuejack_cuejack__agents", "input": map[string]any{"agent": "x"}}),
		resultRow("c4", big, false),
	)
	items := tailRead(t, e).Items
	if len(items) != 4 {
		t.Fatalf("items = %q", texts(items))
	}
	if got := items[0].Tool.Result; got != sent {
		t.Fatalf("Cuejack call result = %q", got)
	}
	for _, it := range items[1:] {
		if it.Tool.Result != "" {
			t.Fatalf("%+v carries a result", it.Tool)
		}
	}
}

func TestTranscriptOwnerInputId(t *testing.T) {
	id := "inp_" + strings.Repeat("0f", 16)
	text := harness.OwnerInputText("phone", id, "status?", 0, false)
	const legacy = "[From the user, through Cuejack]\n\nold"
	long := `[From the user on device "phone", through Cuejack · ` + id + "]\n\nlong"
	n := []task.Notice{{ID: "n1", Kind: task.NoticeResult, TaskID: "t1"}}
	digest := delivery.Tools(nil).Text(task.RecordedForTest(task.Digest{ID: task.DigestID("o", n), Notices: n}))
	plugin := map[string]any{"kind": "plugin", "name": "cuejack"}
	asUser := map[string]any{"kind": "plugin", "name": "cuejack", "asUser": true}
	submitted := func(text string, origin map[string]any) string {
		v := map[string]any{"type": "user", "timestamp": "2026-11-11T10:00:00Z", "message": map[string]any{"role": "user", "content": text},
			"promptSource": "system", "turnOrigin": "system", "queuePriority": "later"}
		if origin != nil {
			v["origin"] = origin
		}
		return row(v)
	}
	appended := func(text string, origin map[string]any) string {
		return row(map[string]any{"type": "user", "timestamp": "2026-11-11T10:00:01Z", "isMeta": true, "origin": origin,
			"message": map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": text}}}})
	}
	e := newTranscriptEnv(t)
	e.write(t,
		submitted(text, asUser), // 0: After turn
		appended(text, plugin),  // 1: Now
		submitted(text, nil),    // 2: pasted by the user
		submitted(text, map[string]any{"kind": "plugin", "name": "other", "asUser": true}), // 3: another plugin
		appended(text, map[string]any{"kind": "plugin", "name": "other"}),                  // no item
		appended("Cuejack preview: 1 notice", plugin),                                      // no item
		appended("words\n\n"+text, plugin),                                                 // no item: the line is not first
		appended(text+"\n"+digest, plugin),                                                 // 4: an input that ends as a digest does
		submitted(legacy, asUser),                                                          // 5: written before the id
		appended(legacy, plugin),                                                           // 6: a Now input written before the id
		submitted(legacy, nil),                                                             // 7: a pasted old line
		submitted(long, asUser),                                                            // 8: written with the whole id
	)
	items := tailRead(t, e).Items
	if len(items) != 9 {
		t.Fatalf("items = %q", texts(items))
	}
	type want struct {
		owner    bool
		id, text string
	}
	for i, w := range []want{{true, id[4:12], "status?"}, {true, id[4:12], "status?"}, {false, "", text}, {false, "", text},
		{true, id[4:12], "status?\n" + digest}, {true, "", "old"}, {true, "", "old"}, {false, "", legacy}, {true, id, "long"}} {
		it := items[i]
		if it.Kind != "user" || it.Digest != "" || (it.Input != nil) != w.owner || it.Text != w.text {
			t.Fatalf("item %d = %+v (input %+v), want %+v", i, it, it.Input, w)
		}
		if w.owner && (it.Input.ID+it.Input.Short != w.id || (w.id != "" && it.Input.Device != "phone")) {
			t.Fatalf("item %d input = %+v, want id %q", i, it.Input, w.id)
		}
	}
	if items[1].At != "2026-11-11T10:00:01Z" {
		t.Fatalf("appended input = %+v", items[1])
	}
}

// A message that the Mod appends into a turn stands as a plugin_note row
// (Claude Code 2.1.358).
func TestTranscriptSteeredRows(t *testing.T) {
	owner := harness.OwnerInputText("iPhone", "inp_"+strings.Repeat("0f", 16), "also this", 0, false)
	n := []task.Notice{{ID: "n1", Kind: task.NoticeMessage, TaskID: "t1"}}
	d := task.RecordedForTest(task.Digest{ID: task.DigestID("o", n), Notices: n})
	digest := delivery.Tools(nil).Text(d)
	note := func(plugin, rowUUID, text string, more map[string]any) string {
		v := map[string]any{"type": "attachment", "uuid": "u1", "timestamp": "2026-12-26T09:19:14Z", "isSidechain": false,
			"attachment": map[string]any{"type": "plugin_note", "plugin": plugin, "rowUuid": rowUUID, "content": []string{text}, "sentAs": "system"},
			"rendered":   []map[string]any{{"content": "<system-reminder>\n" + text + "\n</system-reminder>"}}}
		for k, x := range more {
			v[k] = x
		}
		return row(v)
	}
	before := []string{userRow("go"), agentRow(callBlock("c1", "Bash", "one")), resultRow("c1", "1", false)}
	steered := []string{
		note("cuejack", "u1", owner, nil),
		note("cuejack", "u1", "Cuejack early preview during this turn.", nil),
		note("cuejack", "u1", "words\n\n"+owner, nil),
		note("other", "u1", owner, nil),
		note("cuejack", "u0", owner, nil), // a copy of another row
		note("cuejack", "u1", owner, map[string]any{"isSidechain": true}),
		note("cuejack", "u1", owner, map[string]any{"attachment": map[string]any{"type": "queued_command", "plugin": "cuejack", "rowUuid": "u1", "content": []string{owner}}}),
		row(map[string]any{"type": "attachment", "uuid": "u1", "attachment": map[string]any{"type": "skill_listing", "content": owner}}),
		note("cuejack", "u1", digest, nil),
	}
	after := []string{agentRow(callBlock("c2", "Bash", "two")), resultRow("c2", "2", false), agentRow(map[string]any{"type": "text", "text": "done"})}
	check := func(items []harness.ConversationItem) {
		t.Helper()
		var kinds []string
		for _, it := range items {
			kinds = append(kinds, it.Kind)
		}
		if got := strings.Join(kinds, " "); got != "user tool user user tool agent" {
			t.Fatalf("items = %s: %q", got, texts(items))
		}
		in, notice := items[2], items[3]
		if in.Input == nil || in.Input.Short != "0f0f0f0f" || in.Input.Device != "iPhone" || in.Text != "also this" || in.Digest != "" || in.At != "2026-12-26T09:19:14Z" {
			t.Fatalf("owner input = %+v (input %+v)", in, in.Input)
		}
		if notice.Digest != d.ID || notice.Input != nil {
			t.Fatalf("digest = %+v", notice)
		}
	}
	e := newTranscriptEnv(t)
	e.write(t, append(append(append([]string{}, before...), steered...), after...)...)
	check(tailRead(t, e).Items)
	// The page is open: the live read gives the message where it was sent, and
	// a compaction after it gives no second one.
	e = newTranscriptEnv(t)
	e.write(t, before...)
	open := tailRead(t, e)
	e.append(t, append(append([]string{}, steered...), after...)...)
	live := liveRead(t, e, open.After)
	check(append(open.Items, live.Items...))
	e.append(t, row(map[string]any{"type": "user", "isCompactSummary": true, "message": map[string]any{"role": "user", "content": "Summary: " + owner}}))
	if got := tailRead(t, e).Items; len(got) != 7 || got[6].Input != nil {
		t.Fatalf("after a compaction = %q", texts(got))
	}
}
