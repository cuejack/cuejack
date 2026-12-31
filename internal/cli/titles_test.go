package cli

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestTableColumnsCutLongTitles(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", task.MaxTitle)
	if got := firstLine(oneSafeLine(long)); utf8.RuneCountInString(got) != 80 || !strings.HasSuffix(got, "…") {
		t.Fatalf("cut = %q", got)
	}
	if got := workspaceName(service.Workspace{Name: "fix", Title: long}); !strings.HasSuffix(got, "… (fix)") {
		t.Fatalf("workspace = %q", got)
	}
	if got := statusWorkspace(service.StatusWorkspace{Kind: "worktree", Name: "fix", Title: "Fix the parser", State: task.WorkspaceReady}); got != "Fix the parser (fix)" {
		t.Fatalf("short = %q", got)
	}
}
