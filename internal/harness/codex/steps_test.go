package codex

import (
	"encoding/json"
	"fmt"
	"testing"
)

// An item's step is what Codex's own record says it did: a command that only
// reads or searches is no command run, and a page opened is no search.
func TestConversationSteps(t *testing.T) {
	for _, c := range []struct{ item, want string }{
		{`{"type":"commandExecution","command":"make","commandActions":[{"type":"unknown","command":"make"}]}`, "{run []}"},
		{`{"type":"commandExecution","command":"make"}`, "{run []}"},
		{`{"type":"commandExecution","commandActions":[{"type":"read","path":"/w/a"},{"type":"read","path":"/w/b"}]}`, "{read [/w/a /w/b]}"},
		{`{"type":"commandExecution","commandActions":[{"type":"search","query":"q"},{"type":"read","path":"/w/b"}]}`, "{look []}"},
		{`{"type":"commandExecution","commandActions":[{"type":"search","query":"q"},{"type":"search","query":"r"}]}`, "{search []}"},
		{`{"type":"commandExecution","commandActions":[{"type":"listFiles","path":"/w"}]}`, "{look []}"},
		{`{"type":"commandExecution","commandActions":[{"type":"read","path":"/w/a"},{"type":"unknown","command":"rm a"}]}`, "{run []}"},
		{`{"type":"commandExecution","source":"unifiedExecInteraction","commandActions":[{"type":"unknown"}]}`, "{other []}"},
		{`{"type":"fileChange","changes":[{"path":"/w/a"},{"path":"/w/b"}]}`, "{edit [/w/a /w/b]}"},
		{`{"type":"webSearch","query":"q"}`, "{web []}"},
		{`{"type":"webSearch","query":"q","action":{"type":"search","query":"q"}}`, "{web []}"},
		{`{"type":"webSearch","action":{"type":"openPage","url":"https://example.com"}}`, "{page [https://example.com]}"},
		{`{"type":"imageView","path":"/w/a.png"}`, "{read [/w/a.png]}"},
		{`{"type":"imageGeneration"}`, "{image []}"},
		{`{"type":"mcpToolCall","server":"chrome-devtools","tool":"take_screenshot"}`, "{screenshot []}"},
		{`{"type":"mcpToolCall","server":"demo","tool":"delete_screenshot"}`, "{other []}"},
		{`{"type":"mcpToolCall","server":"files","tool":"edit"}`, "{other []}"},
		{`{"type":"collabAgentToolCall","tool":"spawnAgent","receiverThreadIds":["t1"]}`, "{delegate [t1]}"},
		{`{"type":"collabAgentToolCall","tool":"wait","receiverThreadIds":["t1"]}`, "{other []}"},
		{`{"type":"subAgentActivity","kind":"started","agentThreadId":"t1"}`, "{delegate [t1]}"},
		{`{"type":"subAgentActivity","kind":"completed","agentThreadId":"t1"}`, "{other []}"},
		{`{"type":"aNewItem"}`, "{other []}"},
	} {
		var item codexItem
		if err := json.Unmarshal([]byte(c.item), &item); err != nil {
			t.Fatal(err)
		}
		it := convert(itemEntry{key: "k", decodedOK: true, decoded: item}, 1)
		if got := fmt.Sprint(it.Tool.Step); got != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.item, got, c.want)
		}
	}
}
