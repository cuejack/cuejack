package price

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/safehttp"
)

// Covers missing, null, inherently absent, restored and explicit zero
// cache quotes.
func TestRefreshExpectedCacheFreshness(t *testing.T) {
	for _, tc := range []struct {
		model, kind string
		index       int
		quoted      bool
	}{
		{"gpt-6.1-sol", "cache_read", 2, true},
		{"gpt-6.1-sol", "cache_write", 3, true},
		{"gpt-5.5", "cache_write", 3, false},
	} {
		t.Run(tc.model+"/"+tc.kind, func(t *testing.T) {
			dir := t.TempDir()
			now := stamp("2026-11-14T00:00:00Z")
			body := fixture()
			m := New(dir, true, Options{Now: func() time.Time { return now }, Fetch: func(context.Context) (safehttp.Response, error) {
				return safehttp.Response{Status: 200, Body: body}, nil
			}})
			for _, step := range []struct {
				name    string
				value   any
				restore bool
			}{
				{name: "complete", restore: true},
				{name: "missing"},
				{name: "null", value: json.RawMessage("null")},
				{name: "restored", restore: true},
				{name: "explicit zero", value: json.Number("0")},
				{name: "missing after zero"},
				{name: "restored again", restore: true},
			} {
				body = fixture()
				if !step.restore {
					body = changed(body, tc.model, tc.kind, step.value)
				}
				m.attempt(context.Background())
				missing := !step.restore && (step.value == nil || step.name == "null")
				info := m.Snapshot().Info()
				if info.State != "checked" || info.CheckedAt != now.Format(time.RFC3339Nano) {
					t.Fatalf("%s: got %+v; want a full check at %s", step.name, info, now)
				}
				// Validate the published and persisted read, not just observations().
				for _, snapshot := range []*Snapshot{m.Snapshot(), New(dir, true, Options{}).Snapshot()} {
					rates, ok := snapshot.Lookup(tc.model, now.Format(time.RFC3339Nano))
					if !ok || snapshot.Info() != info {
						t.Fatalf("%s: cache lost publication state", step.name)
					}
					quote := rates[tc.index]
					if missing || step.restore && !tc.quoted {
						if quote != nil {
							t.Fatalf("%s: absent quote inherited a price or became zero", step.name)
						}
					} else if step.name == "explicit zero" {
						if quote == nil || *quote != 0 {
							t.Fatalf("zero is not a known quote: %v", quote)
						}
					} else {
						want, _ := rate(*floor.Models[tc.model][0].values()[tc.index])
						if quote == nil || *quote != want {
							t.Fatalf("%s: reviewed quote was not restored", step.name)
						}
					}
				}
				now = now.Add(24 * time.Hour)
			}
		})
	}
}
