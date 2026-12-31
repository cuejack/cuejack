package claude

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

// The Mod's word by the call's id and an older Mod's argument name the
// session; when both do, they must agree, and a wrong form names nothing.
func TestBinderChecksEachWayToNameTheSession(t *testing.T) {
	t.Parallel()
	pairs := map[string]string{"mine": "claude:s1", "void": "", "codex": "codex:s1"}
	b := Binder{
		CallSession: func(id string) (string, bool) { s, ok := pairs[id]; return s, ok },
		Liveness:    func(context.Context, string) (harness.Live, error) { return harness.Live{Live: true}, nil },
	}
	for _, c := range []struct{ meta, args, want string }{
		{`{"claudecode/toolUseId":"mine"}`, `{}`, "claude:s1"},
		{`{"claudecode/toolUseId":"mine"}`, `{"session_id":"s1"}`, "claude:s1"},
		{`{"claudecode/toolUseId":"mine"}`, `{"session_id":"s2"}`, ""},
		{`{"claudecode/toolUseId":"void"}`, `{"session_id":"s1"}`, ""},
		{`{"claudecode/toolUseId":"codex"}`, `{}`, ""},
		{`{"claudecode/toolUseId":"none"}`, `{"session_id":"s2"}`, "claude:s2"},
		{`{"claudecode/toolUseId":"none"}`, `{}`, ""},
		{``, `{"session_id":"s2"}`, "claude:s2"},
		{`{"claudecode/toolUseId":"none","claudecode/toolUseId":"mine"}`, `{}`, ""},
		{`{"claudecode/toolUseId":7}`, `{"session_id":"s2"}`, ""},
		{``, `{"session_id":"s1","session_id":"s2"}`, ""},
		{``, `{"session_id":["s1"]}`, ""},
	} {
		got, rest, err := b.Bind(context.Background(), harness.Call{Meta: json.RawMessage(c.meta), Arguments: json.RawMessage(c.args)})
		if got != c.want || (err == nil) != (c.want != "") || (err == nil && string(rest) != `{}`) {
			t.Errorf("%s %s = %q %s %v", c.meta, c.args, got, rest, err)
		}
	}
}
