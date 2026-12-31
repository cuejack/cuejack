package codex

import (
	"encoding/json"
	"maps"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// editOf is what a file change item changed, from its diffs: the whole text of
// a file added or deleted, and the unified diff of an updated one.
func editOf(c codexItem) *harness.Edit {
	if c.Type != "fileChange" {
		return nil
	}
	var changes []harness.FileChange
	for _, ch := range c.Changes {
		f := harness.FileChange{Kind: ch.Kind.Type, Path: ch.Path, Old: ch.Diff, New: ch.Diff}
		if f.Kind == "update" && ch.Diff != nil {
			diff := *ch.Diff
			f.Old, f.New = nil, nil
			if to := ch.Kind.MovePath; to != "" {
				// Codex adds the new path to the diff's text (format_file_change_diff).
				f.Path, f.Head = to, "moved from "+ch.Path
				diff = strings.TrimSuffix(diff, "\n\nMoved to: "+to)
			}
			if f.Patch = strings.SplitAfter(strings.TrimSuffix(diff, "\n"), "\n"); f.Head != "" && diff == "" {
				f.Patch, f.Old, f.New = nil, &diff, &diff // moved, no line changed
			} else if len(f.Patch) > 1 && strings.HasPrefix(f.Patch[0], "--- ") && strings.HasPrefix(f.Patch[1], "+++ ") {
				f.Patch = f.Patch[2:] // the file's own head
			}
		}
		changes = append(changes, f)
	}
	return harness.NewEdit(changes)
}

// HostedEdit reads the diffs that codex-acp sends with a file change
// (FileChangeReporter): its _meta says what was done to the file, and an
// updated file has one diff for each hunk, with the lines around it. The
// locations name every file: codex-acp leaves out the diff of one that is over
// 1 MiB or that it cannot parse. A move names both its paths and has one diff,
// the same as a file left out, so it is not known.
func (Plugin) HostedEdit(call *harness.EditCall, update json.RawMessage) *harness.Edit {
	var locations []struct {
		Path string `json:"path"`
	}
	var content []struct {
		Type    string  `json:"type"`
		Path    string  `json:"path"`
		OldText *string `json:"oldText"`
		NewText *string `json:"newText"`
		Meta    struct {
			Kind string `json:"kind"`
		} `json:"_meta"`
	}
	if json.Unmarshal(update, call) != nil || json.Unmarshal(call.Locations, &locations) != nil || json.Unmarshal(call.Content, &content) != nil {
		return nil
	}
	var changes []harness.FileChange
	changed, listed := map[string]bool{}, map[string]bool{}
	for _, c := range content {
		if c.Type != "diff" {
			continue
		}
		f := harness.FileChange{Kind: c.Meta.Kind, Path: c.Path, Old: c.OldText, New: c.NewText}
		if f.Kind == "update" {
			f.Head = "@@" // the diff has no line numbers
		}
		changes, changed[c.Path] = append(changes, f), true
	}
	for _, l := range locations {
		listed[l.Path] = true
	}
	if !maps.Equal(changed, listed) {
		return nil
	}
	return harness.NewEdit(changes)
}
