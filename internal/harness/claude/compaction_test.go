package claude

import (
	"context"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

func TestTranscriptCompactionFlags(t *testing.T) {
	const summary = "<artifact-content-authored-by-others/> This session is being continued from a previous conversation"
	for _, tc := range []struct {
		name    string
		flags   map[string]any
		content any
		text    string
		notice  string
		hidden  bool
	}{
		{"summary string", map[string]any{"isCompactSummary": true, "isVisibleInTranscriptOnly": true}, summary, "Conversation compacted", "Conversation compacted", false},
		{"summary blocks", map[string]any{"isCompactSummary": true}, []map[string]any{{"type": "text", "text": "unrelated wording"}, {"type": "text", "text": "second block"}}, "Conversation compacted", "Conversation compacted", false},
		{"summary empty", map[string]any{"isCompactSummary": true}, "", "Conversation compacted", "Conversation compacted", false},
		{"meta summary", map[string]any{"isCompactSummary": true, "isMeta": true}, summary, "Conversation compacted", "Conversation compacted", false},
		{"typed summary", nil, summary, summary, "", false},
		{"false flag", map[string]any{"isCompactSummary": false}, summary, summary, "", false},
		{"visibility alone", map[string]any{"isVisibleInTranscriptOnly": true}, "ordinary text", "ordinary text", "", false},
		{"sidechain summary", map[string]any{"isCompactSummary": true, "isSidechain": true}, summary, "", "", true},
		{"meta preview", map[string]any{"isMeta": true}, summary, "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := map[string]any{"type": "user", "timestamp": "2026-10-31T10:00:00Z", "message": map[string]any{"role": "user", "content": tc.content}}
			for k, v := range tc.flags {
				r[k] = v
			}
			e := newTranscriptEnv(t)
			e.write(t, row(r))
			items := tailRead(t, e).Items
			if tc.hidden {
				if len(items) != 0 {
					t.Fatalf("hidden row = %+v", items)
				}
				return
			}
			if len(items) != 1 {
				t.Fatalf("row gives %d items, want one", len(items))
			}
			it := items[0]
			if it.Kind != "user" || it.Text != tc.text || it.Notice != tc.notice || it.Digest != "" || it.At != r["timestamp"] || it.ID != "r0.0" || len(it.Images) != 0 || it.Tool != nil {
				t.Fatalf("item = %+v", it)
			}
		})
	}
}

// History and live reads use the same notice, including a shrunk large row.
// No block in the summary is exposed as text, a tool or an image.
func TestTranscriptCompactionReads(t *testing.T) {
	e := newTranscriptEnv(t)
	before := userRow("before")
	e.write(t, before)
	initial := tailRead(t, e)
	start := int64(len(before))
	e.append(t, row(map[string]any{
		"type": "user", "timestamp": "2026-10-31T10:00:00Z", "isCompactSummary": true, "isVisibleInTranscriptOnly": true,
		"message": map[string]any{"role": "user", "content": []map[string]any{
			{"type": "text", "text": strings.Repeat("summary ", (2<<20)/8)},
			imageBlock(pngOf(t, 1, 1, false)),
			callBlock("summary-tool", "Bash", "hidden input"),
		}},
	}), userRow("after"))
	check := func(items []harness.ConversationItem) {
		t.Helper()
		if len(items) != 2 || items[1].Text != "after" {
			t.Fatalf("items = %v", texts(items))
		}
		it := items[0]
		if it.ID != itemID(start, 0) || it.Order != order(start, 0) || it.Kind != "user" || it.Text != "Conversation compacted" || it.Notice != "Conversation compacted" || it.Digest != "" || len(it.Images) != 0 || it.Tool != nil {
			t.Fatalf("compaction = %+v", it)
		}
	}
	check(liveRead(t, e, initial.After).Items)
	check(tailRead(t, e).Items[1:])
	q := e.query("")
	q.Limit = 1
	p, err := (Plugin{}).Tail(context.Background(), e.target(e.path), q)
	if err != nil || len(p.Items) != 1 || p.Before == "" {
		t.Fatalf("tail page = %+v, %v", p, err)
	}
	older := olderRead(t, e, p.Before)
	if len(older.Items) != 2 || older.Items[0].Text != "before" {
		t.Fatalf("older page = %v", texts(older.Items))
	}
	check(append(older.Items[1:], p.Items...))
	if _, ok := readImage(t, e, imageRef(start, 1, -1)); ok {
		t.Fatal("summary image is readable")
	}
	if _, ok, err := (Plugin{}).Item(context.Background(), e.target(e.path), e.query(""), itemID(start, 2)); err != nil || ok {
		t.Fatalf("summary tool is readable: %v, %v", ok, err)
	}
}
