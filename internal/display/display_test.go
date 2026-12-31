package display

import (
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

// The decision's table, row by row.
func TestTaskStateTable(t *testing.T) {
	for _, c := range []struct {
		state, reason string
		accepted      bool
		want          string
	}{
		{"submitted", "", false, "queued"},
		{"working", "", false, "working"},
		{"input-required", "approval", false, "pending · approval"},
		{"input-required", "no-report", false, "pending · no report"},
		{"input-required", "owner-resolution", false, "pending · uncertain"},
		{"completed", "", false, "delivered"},
		{"completed", "", true, "signed"},
		{"failed", "", false, "failed"},
		{"canceled", "", false, "canceled"},
		{"rejected", "", false, "rejected"},
		{"input-required", "later", false, "pending · later"},
		{"unknown", "", false, "unknown"},
	} {
		if got := TaskState(c.state, c.reason, c.accepted); got != c.want {
			t.Errorf("%s/%s/%v: got %q, want %q", c.state, c.reason, c.accepted, got, c.want)
		}
	}
}

// A name shared by two shown agents is followed by its short id, and a
// plain-text label names its source.
func TestSharedNames(t *testing.T) {
	shared := SharedNames([]task.ShownName{"alpha", "beta", "alpha", ""})
	if !shared["alpha"] || shared["beta"] || shared[""] || len(shared) != 1 {
		t.Fatal(shared)
	}
	if NameLabel("c-x-1", "x", "auto", false) != "x (auto)" || NameLabel("c-x-1", "x", "preview", true) != "x · 1 (preview)" ||
		NameLabel("c-x-1", "x", "user", true) != "x · 1 (user)" {
		t.Fatal("labels")
	}
}
