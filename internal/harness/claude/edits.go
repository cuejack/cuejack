package claude

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/jsonl"
)

// editRecord is Claude Code's own record of an edit call's result: a
// transcript row's toolUseResult, and the tool_response of the PostToolUse hook
// that claude-agent-acp sends on (sdk-tools.d.ts FileEditOutput,
// FileWriteOutput and NotebookEditOutput).
type editRecord struct {
	FilePath string `json:"filePath"`
	// StructuredPatch is empty when the change was too large or too slow to
	// compare, not only when nothing changed.
	StructuredPatch []struct {
		OldStart int      `json:"oldStart"`
		OldLines int      `json:"oldLines"`
		NewStart int      `json:"newStart"`
		NewLines int      `json:"newLines"`
		Lines    []string `json:"lines"`
	} `json:"structuredPatch"`
	// Type and Content are a Write's; OriginalFile is null when it is not known.
	Type         string  `json:"type"`
	Content      *string `json:"content"`
	OriginalFile *string `json:"originalFile"`
	// Staged: the change waits for a review and the file is as before.
	Staged bool `json:"staged"`

	// A NotebookEdit's: the cell's source before and after.
	NotebookPath string  `json:"notebook_path"`
	NewSource    *string `json:"new_source"`
	OldSource    *string `json:"old_source"`
	CellID       string  `json:"cell_id"`
	EditMode     string  `json:"edit_mode"`
	Error        string  `json:"error"`
}

// editOf is what a call of an edit tool changed by its record; nil when the
// record does not tell it. cuts are a shrunk row's.
func editOf(tool string, record json.RawMessage, cuts []jsonl.Cut) *harness.Edit {
	var r editRecord
	if stepKinds[tool] != harness.StepEdit || len(record) == 0 || json.Unmarshal(record, &r) != nil || r.Staged || r.Error != "" {
		return nil
	}
	// known is a text that the record has whole; end adds a last line's end.
	known := func(s *string, end string) *string {
		if s == nil {
			return nil
		}
		if _, cut := jsonl.CutOf(*s, cuts); cut {
			return nil
		}
		if *s == "" || strings.HasSuffix(*s, "\n") {
			end = ""
		}
		text := *s + end
		return &text
	}
	c := harness.FileChange{Path: r.FilePath}
	switch tool {
	case "NotebookEdit":
		c.Path, c.Kind = r.NotebookPath, map[string]string{"insert": "add", "delete": "delete", "replace": "update"}[r.EditMode]
		c.Old, c.New = known(r.OldSource, "\n"), known(r.NewSource, "\n")
		c.Head = "@@ " + strings.Join(strings.Fields("cell "+r.CellID+" "+r.EditMode), " ") + " @@"
	case "Write":
		c.Kind = map[string]string{"create": "add", "update": "update"}[r.Type]
		c.Old, c.New = known(r.OriginalFile, ""), known(r.Content, "")
	default:
		c.Kind = "update"
	}
	for _, h := range r.StructuredPatch {
		c.Patch = append(append(c.Patch, fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.OldStart, h.OldLines, h.NewStart, h.NewLines)), h.Lines...)
	}
	return harness.NewEdit([]harness.FileChange{c})
}

// HostedEdit reads the update that claude-agent-acp sends from the PostToolUse
// hook. The diffs of its other updates are made from the call's input: a Write
// there looks like a new file, and an Edit of all places like an edit of one.
func (Plugin) HostedEdit(call *harness.EditCall, update json.RawMessage) *harness.Edit {
	var u struct {
		Meta struct {
			ClaudeCode struct {
				ToolName     string          `json:"toolName"`
				ToolResponse json.RawMessage `json:"toolResponse"`
			} `json:"claudeCode"`
		} `json:"_meta"`
	}
	if json.Unmarshal(update, &u) == nil && len(u.Meta.ClaudeCode.ToolResponse) > 0 {
		call.Tool, call.Record = u.Meta.ClaudeCode.ToolName, u.Meta.ClaudeCode.ToolResponse
	}
	return editOf(call.Tool, call.Record, nil)
}
