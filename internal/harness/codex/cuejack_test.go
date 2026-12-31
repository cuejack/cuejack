package codex

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

func TestCuejackItems(t *testing.T) {
	call := convert(itemEntry{decodedOK: true, decoded: codexItem{Type: "mcpToolCall", Server: "cuejack", Tool: []byte(`"task"`),
		Arguments: []byte(`{"taskId": "t1"}`)}}, 1)
	if call.Tool == nil || call.Tool.Cuejack != "task" || call.Tool.Input != `{"taskId":"t1"}` {
		t.Fatalf("Cuejack call = %+v", call.Tool)
	}
	for _, c := range []codexItem{
		{Type: "mcpToolCall", Server: "docs", Tool: []byte(`"task"`), Arguments: []byte(`{"q":1}`)},
		{Type: "commandExecution", Command: []byte(`"cuejack.task"`)},
		decodeItem(t, `{"type":"fileChange","changes":[{"path":"cuejack.delegate"}]}`),
	} {
		if it := convert(itemEntry{decodedOK: true, decoded: c}, 1); it.Tool.Cuejack != "" || it.Tool.Result != "" {
			t.Fatalf("not a Cuejack call: %+v", it.Tool)
		}
	}
	n := []task.Notice{{ID: "n1", Kind: task.NoticeResult, TaskID: "t1"}}
	d := task.Digest{ID: task.DigestID("o", n), Notices: n}
	user := func(text, client string) codexItem {
		b, _ := json.Marshal(map[string]any{"type": "userMessage", "clientId": client, "content": []map[string]string{{"type": "text", "text": text}}})
		return decodeItem(t, string(b))
	}
	if it := convert(itemEntry{decodedOK: true, decoded: user(delivery.Tools(nil).Text(d), d.ID)}, 1); it.Digest != d.ID {
		t.Fatalf("delivered digest = %+v", it)
	}
	for _, c := range []codexItem{user(delivery.Tools(nil).Text(d), ""), user(delivery.Tools(nil).Text(d)+" edited", "in_1")} {
		if it := convert(itemEntry{decodedOK: true, decoded: c}, 1); it.Digest != "" {
			t.Fatalf("typed copy = %+v", it)
		}
	}
	// Hosted Codex lines carry no MCP identity: the plugin finds no
	// bridge call there, so a command named like one stays a step.
	if _, ok := any(Plugin{}).(harness.CuejackCalls); ok {
		t.Fatal("the Codex plugin finds bridge calls in hosted lines it cannot tell from commands")
	}
}

func TestOwnerInputEvidence(t *testing.T) {
	id, other := "inp_"+strings.Repeat("0a", 16), "inp_"+strings.Repeat("0b", 16)
	user := func(text, client string) harness.ConversationItem {
		b, _ := json.Marshal(map[string]any{"type": "userMessage", "clientId": client, "content": []map[string]string{{"type": "text", "text": text}}})
		return convert(itemEntry{decodedOK: true, decoded: decodeItem(t, string(b))}, 1)
	}
	marked := harness.OwnerInputText("phone", id, "status?", 0, false)
	const legacy = `[From the user on device "phone", through Cuejack]` + "\n\nstatus?"
	plain := harness.OwnerInputText("phone", "", "status?", 0, false) // the line Codex gets now
	files := harness.OwnerInputText("phone", "", "status?", 2, false)
	for _, text := range []string{marked, legacy, plain, files} {
		it := user(text, id)
		if it.Input == nil || it.Input.ID != id || it.Input.Device != "phone" || it.Text != "status?" || it.Digest != "" {
			t.Fatalf("owner input %q = %+v", text, it)
		}
	}
	for _, c := range [][2]string{{marked, ""}, {marked, "client-uuid-1"}, {legacy, ""}, {plain, ""}, {legacy, "in_1"}, {marked, other}, {"status?", id}, {"words\n\n" + marked, id}} {
		if it := user(c[0], c[1]); it.Input != nil || it.Text != c[0] {
			t.Fatalf("text %q with client id %q = %+v", c[0], c[1], it)
		}
	}
}

func decodeItem(t *testing.T, raw string) codexItem {
	t.Helper()
	var c codexItem
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCuejackCallResult(t *testing.T) {
	sent := `{"messageId":"msg_1","to":"h@mbp","toName":"lead"}`
	call := func(server, result, errJSON string) string {
		c := codexItem{Type: "mcpToolCall", Server: server, Tool: []byte(`"send"`), Arguments: []byte(`{"to":"lead"}`), Result: []byte(result)}
		if errJSON != "" {
			c.Error = []byte(errJSON)
		}
		return convert(itemEntry{decodedOK: true, decoded: c}, 1).Tool.Result
	}
	text := `{"content":[{"type":"text","text":` + strconv.Quote(sent) + `}]}`
	for _, c := range []struct{ server, result, err, want string }{
		{"cuejack", `{"content":[],"structuredContent":` + sent + `}`, "", sent},
		{"cuejack", text, "", sent},
		{"cuejack", text, `{"message":"no"}`, ""},
		{"cuejack", `{"content":[{"type":"text","text":"no"}],"isError":true}`, "", ""},
		{"docs", text, "", ""},
		{"cuejack", `{"content":[{"type":"text","text":"` + strings.Repeat("n", harness.CuejackResultLimit+1) + `"}]}`, "", ""},
	} {
		if got := call(c.server, c.result, c.err); got != c.want {
			t.Errorf("%s %.60s = %q, want %q", c.server, c.result, got, c.want)
		}
	}
}
