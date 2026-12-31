package claude

import (
	"encoding/json"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// stepKinds are Claude Code's own tools whose step kind is known, by their
// names in a transcript, which claude-agent-acp also gives on its tool lines.
var stepKinds = map[string]harness.StepKind{
	"Edit": harness.StepEdit, "MultiEdit": harness.StepEdit, "Write": harness.StepEdit, "NotebookEdit": harness.StepEdit,
	"Read": harness.StepRead,
	"Bash": harness.StepRun, "PowerShell": harness.StepRun,
	"Glob": harness.StepSearch, "Grep": harness.StepSearch, "LS": harness.StepLook,
	"WebSearch": harness.StepWeb,
	"WebFetch":  harness.StepPage,
	"Agent":     harness.StepDelegate, "Task": harness.StepDelegate,
}

// StepKind knows a call by its tool name only: the adapter gives every call
// its name, so its ACP kind, which is coarser, is not read.
func (Plugin) StepKind(tool, _ string) harness.StepKind {
	if k, ok := stepKinds[tool]; ok {
		return k
	}
	if rest, ok := strings.CutPrefix(tool, "mcp__"); ok {
		if _, name, ok := strings.Cut(rest, "__"); ok {
			return harness.MCPStepKind(name)
		}
	}
	return harness.StepOther
}

// stepOf is a transcript call's step: its kind, and the file or page that its
// input names.
func stepOf(x block) harness.ToolStep {
	s := harness.ToolStep{Kind: Plugin{}.StepKind(x.name, "")}
	var in struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		URL          string `json:"url"`
	}
	_ = json.Unmarshal(x.input, &in)
	on := ""
	switch s.Kind {
	case harness.StepEdit, harness.StepRead:
		if on = in.FilePath; on == "" {
			on = in.NotebookPath
		}
	case harness.StepPage:
		on = in.URL
	}
	if on != "" {
		s.On = []string{on}
	}
	return s
}
