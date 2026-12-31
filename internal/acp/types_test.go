package acp_test

import (
	"encoding/json"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
)

func TestSessionTitleIsSparse(t *testing.T) {
	for _, c := range []struct {
		raw     string
		title   string
		present bool
	}{
		{`{"title":"New title"}`, "New title", true}, {`{"title":""}`, "", true},
		{`{"updatedAt":"now"}`, "", false}, {`{"title":null}`, "", false},
	} {
		got, ok := (acp.Update{Kind: "session_info_update", Raw: json.RawMessage(c.raw)}).SessionTitle()
		if got != c.title || ok != c.present {
			t.Errorf("%s: %q %v", c.raw, got, ok)
		}
	}
}

// session/delete counts only when initialize advertises it.
func TestDeleteSupported(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"agentCapabilities":{"sessionCapabilities":{"delete":{}}}}`:   true,
		`{"agentCapabilities":{"sessionCapabilities":{"close":{}}}}`:    false,
		`{"agentCapabilities":{"sessionCapabilities":{"delete":null}}}`: false,
		`{"agentCapabilities":{}}`:                                      false,
		`not json`:                                                      false,
	} {
		if got := acp.DeleteSupported(json.RawMessage(raw)); got != want {
			t.Errorf("%s: %v", raw, got)
		}
	}
}
