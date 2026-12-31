package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// claudeSession is a Claude Code session with a synthetic transcript: its waiter,
// its handle and a write of the whole transcript.
func claudeSession(t *testing.T, svc *Service, store *task.Store) (WaiterRequest, string, func(rows ...string)) {
	t.Helper()
	svc.setup.StateDir = t.TempDir()
	dir, sid := t.TempDir(), "0b1c2d3e-0000-4000-8000-000000000001"
	path := filepath.Join(dir, "projects", "-tmp", sid+".jsonl")
	write := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(claude.Dir(svc.setup.StateDir), "plugin", "hooks", "config.js"), fmt.Sprintf("export const configDir = %q\n", dir))
	rows := func(rows ...string) { t.Helper(); write(path, strings.Join(rows, "\n")+"\n") }
	rows(`{"type":"user","message":{"content":"go"}}`)
	addr, err := json.Marshal(claude.Address{TranscriptPath: path})
	if err != nil {
		t.Fatal(err)
	}
	w := WaiterRequest{Originator: claude.Name + ":" + sid, Waiter: "w", Inputs: true, TimedInputs: true, Address: addr, Cwd: dir}
	if _, err := svc.RegisterWaiter(t.Context(), Agent, w); err != nil {
		t.Fatal(err)
	}
	a, err := store.CurrentAgent(t.Context(), w.Originator)
	if err != nil {
		t.Fatal(err)
	}
	return w, a.Handle, rows
}

// noteRow is the row of a message that the Mod appended into a turn.
func noteRow(t *testing.T, text string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"type": "attachment", "uuid": "n", "attachment": map[string]any{
		"type": "plugin_note", "plugin": "cuejack", "rowUuid": "n", "content": []string{text}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A result brings its call into its page from far back, so the next older page has
// items after that call. The phone's test reads the same pages
// (OverlappingPages.nothingBetweenIsLost).
func TestOlderPageOverlapsACallBroughtByItsResult(t *testing.T) {
	t.Parallel()
	call := func(id string) string {
		return fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"%s","name":"Bash","input":{"command":"%s"}}]}}`, id, id)
	}
	result := func(id string) string {
		return fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"%s","content":"ok"}]}}`, id)
	}
	const start = `{"type":"user","message":{"content":"go"}}`
	note := noteRow(t, harness.OwnerInputText("iPhone", "inp_"+strings.Repeat("0f", 16), "also this", 0, false))
	got := map[string][]Conversation{}
	for _, c := range []struct {
		name  string
		rows  []string
		after int
		lost  string // what the older page has after the tail's first item
	}{
		{"message", []string{start, call("A"), note, result("A")}, 59, "user"},
		{"call", []string{start, call("A"), call("B"), result("B"), result("A"), call("C"), note, result("C")}, 57, "tool"},
	} {
		svc, store := openRoster(t, claude.Plugin{})
		_, handle, write := claudeSession(t, svc, store)
		for range c.after {
			c.rows = append(c.rows, `{"type":"assistant","message":{"content":"more"}}`)
		}
		write(c.rows...)
		req := ConversationRequest{Handle: handle, Epoch: "e"}
		tail := readConv(t, svc, req)
		req.Before = tail.Before
		older := readConv(t, svc, req)
		held := map[string]bool{}
		for _, it := range tail.Items {
			held[it.ID] = true
		}
		var between []ConversationItem
		for _, it := range older.Items {
			if !held[it.ID] && it.Order > tail.Items[0].Order {
				between = append(between, it)
			}
		}
		if tail.Before == "" || older.Before != "" || kinds(between) != c.lost {
			t.Fatalf("%s: between = %q, tail %q, older %q", c.name, kinds(between), kinds(tail.Items), kinds(older.Items))
		}
		// The parts of an answer that differ each time.
		for _, p := range []*Conversation{&tail, &older} {
			p.Handle, p.After = "s", ""
			if p.Before != "" {
				p.Before = "older"
			}
		}
		got[c.name] = []Conversation{tail, older}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", " ")
	if err := enc.Encode(got); err != nil {
		t.Fatal(err)
	}
	const pages = "../../apps/ios/CuejackKit/Tests/CuejackKitTests/Fixtures/overlapping-pages.json"
	testenv.PhoneApp(t, pages)
	want, err := os.ReadFile(pages)
	if err != nil || !bytes.Equal(b.Bytes(), want) {
		p := filepath.Join(os.TempDir(), "overlapping-pages.json")
		_ = os.WriteFile(p, b.Bytes(), 0o600)
		t.Fatalf("the phone's test has other pages (%v); these are in %s", err, p)
	}
}

// A message with a picture and a file into a running turn: its item, from the row
// that the Mod's append leaves, has both, with a text or none, and it ends the
// open input.
func TestSteeredInputShowsItsFiles(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"see", ""} {
		ctx := context.Background()
		svc, store := openRoster(t, claude.Plugin{})
		withFiles(t, store)
		w, handle, write := claudeSession(t, svc, store)
		if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: w.Originator, Waiter: "w", Seq: 1,
			Activity: json.RawMessage(`{"state":"working","turnId":"t1","running":true,"timedInputs":true}`)}); err != nil {
			t.Fatal(err)
		}
		pic := sendFile(t, svc, "dev_1", "photo.png", pngOf(t, 40, 30), 1000)
		doc := sendFile(t, svc, "dev_1", "trace.log", []byte("abc"), 3)
		in, err := svc.SendInput(ctx, Owner, "", InputRequest{To: handle, Key: "now", Timing: "steer", TurnID: "t1", Text: text, Files: []federation.FileRef{pic, doc}})
		if err != nil {
			t.Fatal(err)
		}
		p, err := svc.Poll(ctx, Agent, w, time.Second)
		if err != nil || p.Input == nil || !strings.Contains(p.Input.Text, "photo.png") {
			t.Fatalf("%+v %v", p.Input, err)
		}
		for _, o := range []string{"sending", "delivered"} {
			if _, err := svc.InputReport(ctx, Agent, InputReportRequest{Originator: w.Originator, Waiter: "w", InputID: in.ID, Outcome: o}); err != nil {
				t.Fatal(err)
			}
		}
		if c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"}); inputKeys(c) != "now:delivered" {
			t.Fatalf("before its row: %q", inputKeys(c))
		}
		write(`{"type":"user","message":{"content":"go"}}`, noteRow(t, p.Input.Text), `{"type":"assistant","message":{"content":"more"}}`)
		c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
		if kinds(c.Items) != "user user agent" || len(c.Inputs) != 0 {
			t.Fatalf("items %q, open %q", kinds(c.Items), inputKeys(c))
		}
		it := c.Items[1]
		if !it.Owner || it.InputID != in.ID || it.InputKey != "now" || it.Text != text || len(it.Images) != 1 || it.Images[0].Ref != in.Images[0].Ref ||
			len(it.Files) != 1 || it.Files[0].Name != "trace.log" {
			t.Fatalf("item = %+v", it)
		}
		d, err := svc.ConversationImage(ctx, Owner, ConversationImageRequest{Handle: handle, Ref: it.Images[0].Ref, Longest: 512, MaxBytes: 1 << 20})
		if err != nil || d.Width != 40 || d.Height != 30 || len(d.Data) == 0 {
			t.Fatalf("%+v %v", d, err)
		}
	}
}
