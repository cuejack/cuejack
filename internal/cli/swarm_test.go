package cli

import (
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
)

// A member's line names the finalizer, and the owner's line its task.
func TestMemberLine(t *testing.T) {
	t.Parallel()
	line := memberLine(service.SwarmMember{Name: "a", Finalizer: true, Handle: "p-1a2b3c", Provider: "p", TaskID: "task_1", State: "working", Role: "research"})
	if line != "a (finalizer)  p-1a2b3c  p  task task_1  working  research" {
		t.Fatalf("line = %q", line)
	}
	if line := memberLine(service.SwarmMember{Name: "b", Handle: "h"}); strings.Contains(line, "task") {
		t.Fatalf("caller's line = %q", line)
	}
}
