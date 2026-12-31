package task

import (
	"strings"
	"testing"
)

// The idle reads find a workspace's tasks by context: by holder, each
// workspace reads the holder's whole history. The contexts are grouped first.
func TestIdleWorkspacesReadTasksByContext(t *testing.T) {
	f := newFixture(t)
	for name, q := range map[string]string{"count": countIdleSelect, "list": idleSelect, "holders": idleHoldersSelect} {
		args := []any{"orig", 10}[:strings.Count(q, "LIMIT ?2")+min(1, strings.Count(q, "?1"))]
		rows, err := f.s.db.Query("EXPLAIN QUERY PLAN "+q, args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		text := strings.Join(plan, "\n")
		t.Logf("%s:\n%s", name, text)
		if !strings.Contains(text, "SEARCH t USING INDEX tasks_context (context_id=?)") || strings.Contains(text, "SCAN t") {
			t.Errorf("%s reads tasks another way", name)
		}
		if !strings.Contains(text, "MATERIALIZE h") {
			t.Errorf("%s tests a workspace once per context, not once per holder", name)
		}
	}
}
