package harness

// StepKind is a neutral word for what a tool call does. The plugin gives it by
// the tool's actual name; the core and the app know no tool names.
type StepKind string

// The step kinds. StepOther is every tool the plugin does not know: never a
// guess.
const (
	StepEdit       StepKind = "edit"       // changed files
	StepRead       StepKind = "read"       // read files
	StepRun        StepKind = "run"        // ran a command
	StepSearch     StepKind = "search"     // searched, in what the call names
	StepLook       StepKind = "look"       // read, listed or searched files: the harness does not say which
	StepWeb        StepKind = "web"        // searched the web
	StepPage       StepKind = "page"       // opened a web page
	StepScreenshot StepKind = "screenshot" // took a screenshot
	StepImage      StepKind = "image"      // made an image
	StepDelegate   StepKind = "delegate"   // started another agent
	StepOther      StepKind = "other"
)

// StepKinds are the kinds a plugin may give.
var StepKinds = []StepKind{StepEdit, StepRead, StepRun, StepSearch, StepLook, StepWeb, StepPage, StepScreenshot, StepImage, StepDelegate, StepOther}

// ToolStep is a tool call's kind and what it worked on: the files it edits or
// reads, the web pages it opens, the agents it starts. On is empty when the
// call does not say; the zero ToolStep is StepOther.
type ToolStep struct {
	Kind StepKind
	On   []string
}

// StepKinder says what kind of step a tool call is, by the harness's own name
// of the tool. acpKind is the kind the adapter gave on a hosted session's tool
// line; it is empty for an attached session's call. A tool it does not know is
// StepOther. The core asks it for a hosted session's lines; an attached plugin
// sets ConversationTool.Step with it.
type StepKinder interface {
	Plugin
	StepKind(tool, acpKind string) StepKind
}

// ACPStepKind is the kind of a tool line of an agent whose plugin does not
// know the tool, from the tool kind the agent itself gave (the ACP ToolKind).
// Agents give read for a file and for a directory listing alike; ACP's fetch,
// think, switch_mode and other do not say what was done.
func ACPStepKind(acpKind string) StepKind {
	switch acpKind {
	case "edit", "delete", "move":
		return StepEdit
	case "read":
		return StepLook
	case "execute":
		return StepRun
	case "search":
		return StepSearch
	}
	return StepOther
}

// MCPStepKind is the kind of an MCP server's tool by its own exact name: the
// browser servers' screenshot tools; any other is StepOther.
func MCPStepKind(tool string) StepKind {
	switch tool {
	case "take_screenshot", "browser_take_screenshot":
		return StepScreenshot
	}
	return StepOther
}
