// Package display holds the words people-facing surfaces show for ledger
// states (decision "Display names for task states"). The ledger, MCP
// results and the status API keep the A2A states; the CLI tables map them
// here.
package display

import (
	"strings"

	"github.com/cuejack/cuejack/internal/task"
)

// Reasons an input-required task waits, as the ledger names them
// (task.ReasonApproval and the rest). They are repeated here so that a
// client of the status API needs no ledger package.
const (
	reasonApproval        = "approval"
	reasonQuestion        = "question"
	reasonNoReport        = "no-report"
	reasonOwnerResolution = "owner-resolution"
)

// WithTurn adds to a shown task state the task's turn note (the status
// API's turn).
func WithTurn(shown, turn string) string {
	if turn == "" {
		return shown
	}
	return shown + " · " + turn
}

// TaskState is the word shown for a task in A2A state state, input-required
// reason reason, and accepted (a completed task whose result its originator
// accepted). An unknown state or reason is shown as it is.
func TaskState(state, reason string, accepted bool) string {
	switch state {
	case "submitted":
		return "queued"
	case "working", "failed", "canceled", "rejected":
		return state
	case "input-required":
		switch reason {
		case reasonApproval:
			return "pending · approval"
		case reasonQuestion:
			return "pending · question"
		case reasonNoReport:
			return "pending · no report"
		case reasonOwnerResolution:
			return "pending · uncertain"
		}
		return "pending · " + reason
	case "completed":
		if accepted {
			return "signed"
		}
		return "delivered"
	}
	return state
}

// Sources of an agent's name, as the status API names them
// (harness.NameUser and the rest).
const (
	nameAuto     = "auto"
	namePreview  = "preview"
	nameNickname = "nickname"
)

// ShortID is a handle's last part (its random hex), or the handle itself.
func ShortID(handle string) string {
	if i := strings.LastIndex(handle, "-"); i >= 0 {
		return handle[i+1:]
	}
	return handle
}

// SharedNames lists the names that two or more of the shown agents have.
// A name only identifies an agent when no other shown agent has it; a
// shared name is still shown, with its short id (NameLabel).
func SharedNames(names []task.ShownName) map[task.ShownName]bool {
	seen := map[task.ShownName]int{}
	for _, n := range names {
		if n != "" {
			seen[n]++
		}
	}
	out := map[task.ShownName]bool{}
	for n, c := range seen {
		if c > 1 {
			out[n] = true
		}
	}
	return out
}

// NameLabel is an agent's name in a plain-text table: followed by its
// short id when shared and its source in parentheses.
func NameLabel(handle string, shown task.ShownName, source string, shared bool) string {
	name := string(shown)
	if shared {
		name += " · " + ShortID(handle)
	}
	switch source {
	case "owner", "user", "task", nameAuto, namePreview, nameNickname:
		return name + " (" + source + ")"
	}
	return name
}

// ToolActivity is a neutral label for a tool call of ACP kind kind, for a
// row that must not show the call's title (a shell command, a path) or
// input.
func ToolActivity(kind string) string {
	switch kind {
	case "read":
		return "Reading files"
	case "edit":
		return "Editing files"
	case "delete":
		return "Deleting files"
	case "move":
		return "Moving files"
	case "search":
		return "Searching files"
	case "execute":
		return "Running a command"
	case "think":
		return "Thinking"
	case "fetch":
		return "Reading the web"
	case "switch_mode":
		return "Changing mode"
	}
	return "Using a tool"
}

// FirstLine is text's first line that is not blank, trimmed.
func FirstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}
