package claude

import "testing"

func TestHarnessNotices(t *testing.T) {
	tn := "<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n<summary>Agent \"Distill lessons\" finished</summary>\n<note>n</note>\n</task-notification>"
	peerText := "Another Claude session sent a message:\nhello"
	from := func(text string, meta bool, origin map[string]any) string {
		r := map[string]any{"type": "user", "timestamp": "2026-10-28T10:00:00Z", "message": map[string]any{"role": "user", "content": text}}
		if origin != nil {
			r["origin"] = origin
		}
		if meta {
			r["isMeta"] = true
		}
		return row(r)
	}
	e := newTranscriptEnv(t)
	e.write(t,
		from(tn, false, map[string]any{"kind": "task-notification", "producer": "session-task"}),
		from("<task-notification><status>stopped</status></task-notification>", false, map[string]any{"kind": "task-notification"}),
		from(peerText, true, map[string]any{"kind": "peer", "from": "a13c", "name": "general-purpose"}),
		from(peerText, true, map[string]any{"kind": "peer", "from": "uds:/tmp/cc-socks/1.sock"}),
		from(tn, false, map[string]any{"kind": "human"}),
		from(tn, false, nil),
		from(tn, false, map[string]any{"kind": "plugin", "name": "cuejack", "asUser": true}),
		from(peerText, false, nil),
		from("preview", true, map[string]any{"kind": "plugin", "name": "cuejack"}),
	)
	items := tailRead(t, e).Items
	want := []string{`Agent "Distill lessons" finished`, "Task notification", "Message from general-purpose", "Message from another session", "", "", "", ""}
	if len(items) != len(want) {
		t.Fatalf("items = %q", texts(items))
	}
	for i, it := range items {
		if it.Kind != "user" || it.Notice != want[i] || it.Digest != "" {
			t.Errorf("item %d = %+v, want notice %q", i, it, want[i])
		}
	}
	if items[0].Text != tn {
		t.Fatalf("a notice keeps its full text: %q", items[0].Text)
	}
}

func TestInterruptMarkerIsANotice(t *testing.T) {
	user := func(content any, origin map[string]any) string {
		r := map[string]any{"type": "user", "timestamp": "2026-11-07T10:00:00Z", "message": map[string]any{"role": "user", "content": content}}
		if origin != nil {
			r["origin"] = origin
		}
		return row(r)
	}
	text := func(s ...string) []map[string]any {
		var out []map[string]any
		for _, x := range s {
			out = append(out, map[string]any{"type": "text", "text": x})
		}
		return out
	}
	e := newTranscriptEnv(t)
	e.write(t,
		user(text("[Request interrupted by user]"), nil),
		user(text("[Request interrupted by user for tool use]"), nil),
		user("[Request interrupted by user]", nil),
		user(text("again", "[Request interrupted by user]"), nil),
		user(text("[Request interrupted by user]"), map[string]any{"kind": "human"}),
		user("[Request interrupted by user] please", nil),
	)
	items := tailRead(t, e).Items
	want := []string{"Interrupted", "Interrupted", "Interrupted", "", "", "", ""}
	if len(items) != len(want) {
		t.Fatalf("items = %q", texts(items))
	}
	for i, it := range items {
		if it.Kind != "user" || it.Notice != want[i] {
			t.Errorf("item %d = %+v, want notice %q", i, it, want[i])
		}
	}
	if items[1].Text != "[Request interrupted by user for tool use]" {
		t.Fatalf("a notice keeps its text: %q", items[1].Text)
	}
}
