package acp

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/plan"
)

// Plan reads the complete ACP v1 checklist. Missing, null or malformed entries
// are invalid; an empty array explicitly replaces the previous plan. Extension
// fields are ignored. No v2 narrative plan or tool input is interpreted here.
func (u Update) Plan() ([]plan.Item, error) {
	if u.Kind != "plan" {
		return nil, fmt.Errorf("not a plan update")
	}
	var p struct {
		Entries []struct {
			Content  *string `json:"content"`
			Status   *string `json:"status"`
			Priority *string `json:"priority"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(u.Raw, &p); err != nil || p.Entries == nil || !utf8.Valid(u.Raw) {
		return nil, fmt.Errorf("invalid plan entries")
	}
	out := make([]plan.Item, 0, len(p.Entries))
	for _, e := range p.Entries {
		if e.Content == nil || e.Status == nil || e.Priority == nil || !utf8.ValidString(*e.Content) || !plan.Status(*e.Status) || !plan.Priority(*e.Priority) {
			return nil, fmt.Errorf("invalid plan entry")
		}
		out = append(out, plan.Item{Content: *e.Content, Status: *e.Status, Priority: *e.Priority})
	}
	return out, nil
}
