package codex

import (
	"encoding/json"

	"github.com/cuejack/cuejack/internal/harness"
)

// StepKind knows an attached thread's item by its type, and a hosted
// session's line by what codex-acp gives: it names only a command that Codex's
// unified exec started (exec_command). Its other "execute" lines are shell
// commands and MCP calls alike, so they are not told apart.
func (Plugin) StepKind(tool, acpKind string) harness.StepKind {
	switch tool {
	case "commandExecution":
		return harness.StepRun
	case "fileChange":
		return harness.StepEdit
	case "webSearch":
		return harness.StepWeb
	case "imageView":
		return harness.StepRead
	case "imageGeneration":
		return harness.StepImage
	case "write_stdin":
		return harness.StepOther // input to a command that already runs
	}
	if acpKind == "execute" && tool != "exec_command" {
		return harness.StepOther
	}
	return harness.ACPStepKind(acpKind)
}

// stepOf is a thread item's step: its kind, refined by what Codex's own record
// of the item says it did, and what it worked on.
func stepOf(c codexItem, tool string) harness.ToolStep {
	s := harness.ToolStep{Kind: Plugin{}.StepKind(c.Type, "")}
	on := func(v string) {
		if v != "" {
			s.On = append(s.On, v)
		}
	}
	switch c.Type {
	case "commandExecution":
		if c.Source == "unifiedExecInteraction" {
			return harness.ToolStep{Kind: harness.StepOther} // input to a command that already runs
		}
		var paths []string
		if s.Kind, paths = commandStep(c); s.Kind == harness.StepRead {
			s.On = paths
		}
	case "fileChange":
		for _, ch := range c.Changes {
			on(ch.Path)
		}
	case "imageView":
		on(c.Path)
	case "webSearch":
		var a struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		}
		_ = json.Unmarshal(c.Action, &a)
		if a.Type == "openPage" || a.Type == "findInPage" {
			s.Kind = harness.StepPage
			on(a.URL)
		}
	case "mcpToolCall":
		s.Kind = harness.MCPStepKind(tool)
	case "collabAgentToolCall":
		if tool == "spawnAgent" {
			s.Kind = harness.StepDelegate
			for _, id := range c.ReceiverThreadIDs {
				on(id)
			}
		}
	case "subAgentActivity":
		if c.Kind == "started" {
			s.Kind = harness.StepDelegate
			on(c.AgentThreadID)
		}
	}
	return s
}

// commandStep is a command's kind by Codex's own parse of it (commandActions):
// reads, searches, or a mix of reads, lists and searches; one part it does not
// know, or no parse, is a command.
func commandStep(c codexItem) (harness.StepKind, []string) {
	kinds := map[string]harness.StepKind{"read": harness.StepRead, "search": harness.StepSearch, "listFiles": harness.StepLook}
	kind := harness.StepKind("")
	var paths []string
	for _, a := range c.CommandActions {
		k, known := kinds[a.Type]
		switch {
		case !known:
			return harness.StepRun, nil
		case kind == "":
			kind = k
		case kind != k:
			kind = harness.StepLook
		}
		if a.Type == "read" {
			paths = append(paths, a.Path)
		}
	}
	if kind == "" {
		return harness.StepRun, nil
	}
	return kind, paths
}
