// Package capability is the one list of what a harness integration can give the
// owner and the agents, the integrations declared against it and the static map
// generated from both. Every capability states its side, whether it is core,
// what declares it, what shows it at run time, how it is tested and what the
// owner and the agent see where it is not supported. The map, the conformance
// test and the unsupported texts read this list; no other list of capabilities
// exists.
package capability

import (
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
)

// Side is the side of an integration: who starts its sessions.
type Side string

const (
	// Attached: the owner starts the session; it joins Cuejack.
	Attached Side = "attached"
	// Hosted: Cuejack starts and drives the session.
	Hosted Side = "hosted"
)

// Test says how a capability is tested.
type Test string

const (
	// Conformance: TestCapabilityConformance runs the capability's case
	// for every integration that declares it.
	Conformance Test = "conformance"
	// Core: one harness-neutral core path serves every integration that
	// declares it; synthetic core tests (a fake ACP agent, a joined
	// client) test that path once.
	Core Test = "core"
	// Plugin: only the plugin's own tests test it; a new plugin can omit
	// them.
	Plugin Test = "plugin"
)

// Reason is why a session does not have a capability.
type Reason string

const (
	// NotDeclared: the session's integration does not declare it.
	NotDeclared Reason = "not declared"
	// Joined: the session is a client joined through MCP.
	Joined Reason = "joined"
	// OutOfReach: the integration declares it, but this session runs where
	// Cuejack cannot reach its turns, a run-time observation.
	OutOfReach Reason = "out of reach"
)

// Place is where the session runs, so a text can say where the owner
// acts instead; "" is any place.
type Place string

const (
	Terminal   Place = "terminal"
	DesktopApp Place = "desktop app"
)

// PlaceOf is the place of an integration's sessions.
func PlaceOf(desktop bool) Place {
	if desktop {
		return DesktopApp
	}
	return Terminal
}

// Text is what the owner and the agent see for one reason a session lacks
// a capability. Both are plain text; "" means that side sees nothing.
type Text struct {
	Reason Reason
	Place  Place
	Owner  string
	Agent  string
}

// Capability is one row of the table.
type Capability struct {
	ID   harness.CapabilityID
	Side Side
	Name string
	// Shows is what the owner or the agent gets with it.
	Shows string
	// Core marks a capability every integration of its side declares, at
	// least in part; Integrations refuses one without it.
	Core bool
	// CLI and Desktop mark the core of an attached plugin's integration
	// of that kind: Integrations refuses one without it.
	CLI, Desktop bool
	// Declares names the interfaces or flags that declare it.
	Declares string
	// Session marks a capability a plugin's sessions implement below its
	// plugin-level interfaces: a surface claim declares it.
	Session bool
	// Observed is the run-time observation that shows it, "" for none.
	Observed string
	Test     Test
	// Unsupported has a NotDeclared text for every capability that is
	// not core, and a text for each other reason a session can have.
	Unsupported []Text
	declare     func(s subject) Declaration
}

// Declaration is what an integration declares of one capability.
type Declaration struct {
	// Level is harness.Supported, Partial, Unknown or Absent.
	Level string
	// Via is what declares it: an interface, a flag, a claim or the core
	// path.
	Via string
	// Note says which part a partial declaration covers, why the
	// capability is absent where its plugin has it, or why it is unknown.
	Note string
	// Record and Date are the newest record that lists the cell and its
	// date (Confirm); "" before Confirm or when none does.
	Record, Date string
}

// Declares reports whether the integration declares the capability, at
// least in part or unverified.
func (d Declaration) Declares() bool { return d.Level != harness.Absent && d.Level != "" }

// subject is what a declaration is computed from: the plugin, nil for a
// standard door, and the surface.
type subject struct {
	plugin  harness.Plugin
	surface harness.Surface
}

func yes(via string) Declaration { return Declaration{Level: harness.Supported, Via: via} }
func part(via, note string) Declaration {
	return Declaration{Level: harness.Partial, Via: via, Note: note}
}
func no() Declaration { return Declaration{Level: harness.Absent} }

// is reports whether the subject's plugin implements T.
func is[T any](s subject) bool {
	_, ok := s.plugin.(T)
	return ok
}

func attachedKind(s subject) harness.Kind {
	if a, ok := s.plugin.(harness.Attached); ok {
		return a.Kind()
	}
	return ""
}

func notDeclared(owner, agent string) Text {
	return Text{Reason: NotDeclared, Owner: owner, Agent: agent}
}

// Table is the capability table, attached side first, in id order.
var Table = []Capability{
	{ID: "A1", Side: Attached, Name: "Bind", Core: true, CLI: true, Desktop: true, Test: Core,
		Shows:    "The session's Cuejack calls carry its identity: an originator <plugin>:<id>, or a joined handle",
		Declares: "Binding; Channel (a grant); the MCP join mode", Observed: "O10 (joined clientInfo name)",
		declare: func(s subject) Declaration {
			switch {
			case is[harness.Binding](s):
				return yes("Binding")
			case is[harness.Channel](s):
				return yes("Channel: the grant names the agent")
			case s.plugin == nil:
				return yes("MCP join mode: a joined handle")
			}
			return no()
		}},
	{ID: "A2", Side: Attached, Name: "Notice delivery", Core: true, CLI: true, Desktop: true, Test: Core,
		Shows:    "Task results, approvals and messages reach the session as notice digests; only an ack counts",
		Declares: "Attached.Kind: push (Pusher) or pull (the session's waiter); Channel (webhook)", Observed: "notice acks in the ledger",
		declare: func(s subject) Declaration {
			switch {
			case attachedKind(s) == harness.Push:
				return yes("Kind push: Pusher")
			case attachedKind(s) == harness.Pull:
				return yes("Kind pull: the session's waiter")
			case is[harness.Channel](s):
				return yes("Channel: MCP events to a webhook")
			case s.plugin == nil:
				return part("MCP join mode", "pull: the agent reads its notices on its next Cuejack call")
			}
			return no()
		}},
	{ID: "A3", Side: Attached, Name: "Wake when idle", CLI: true, Desktop: true, Test: Plugin,
		Shows:    "An idle session starts a turn by itself when a notice arrives",
		Declares: "push send at idle (Pusher), the pull driver's submit at idle, Ringer (a doorbell), Channel webhook",
		Unsupported: []Text{
			notDeclared("Cuejack cannot wake this agent: it reads its messages when it next calls Cuejack.",
				"Cuejack cannot wake you. Call notices to read your messages."),
			{Reason: Joined, Owner: "Cuejack cannot wake this agent: it joined through MCP and reads its messages when it next calls Cuejack.",
				Agent: "Cuejack cannot wake you. Call notices to read your messages."},
		},
		declare: func(s subject) Declaration {
			switch {
			case attachedKind(s) != "":
				return yes("Kind " + string(attachedKind(s)))
			case is[harness.Channel](s):
				return yes("Channel: the webhook wakes the chat")
			}
			return no()
		}},
	{ID: "A4", Side: Attached, Name: "Message modes", CLI: true, Test: Conformance,
		Shows:    "A peer's send can steer or interrupt the running turn, else it is queued",
		Declares: "Moder.Modes; a push Session's Turns", Observed: "O8 (each steer's outcome)",
		Unsupported: []Text{
			notDeclared("", "Queued: this agent cannot take steer or interrupt messages. It gets the message when it is idle."),
			{Reason: Joined, Agent: "Queued: this agent joined through MCP and has no turn to steer or end. It reads the message with notices."},
			{Reason: OutOfReach, Place: Terminal, Agent: "Queued: Cuejack cannot reach this session's running turn. The agent gets the message when the turn ends."},
			{Reason: OutOfReach, Place: DesktopApp, Agent: "Queued: this session runs in its desktop app, where Cuejack cannot reach its running turn. The agent gets the message when the turn ends."},
		},
		declare: func(s subject) Declaration {
			if m, ok := s.plugin.(harness.Moder); ok && len(m.Modes()) > 0 {
				return yes("Moder")
			}
			return no()
		}},
	{ID: "A5", Side: Attached, Name: "Owner input", CLI: true, Desktop: true, Session: true, Test: Plugin,
		Shows:    "The owner types into the session from the phone or the menu bar, with a timing (core of a desktop integration: queue)",
		Declares: "the pull driver (PullInputModes for timings); a push Session's Inputter and TimedInputter (claim); InputQueuer (queue only)", Observed: "O7 (the timings a session supports now)",
		Unsupported: []Text{
			notDeclared("Not sent: this session's harness takes no input from Cuejack.", ""),
			{Reason: Joined, Owner: "This agent joined through a client that Cuejack cannot give input to."},
			{Reason: OutOfReach, Place: Terminal, Owner: "Cuejack can only queue a message for this session's next turn: it cannot reach the running turn."},
			{Reason: OutOfReach, Place: DesktopApp, Owner: "This session runs in its desktop app. Cuejack can only queue a message for its next turn."},
		},
		declare: func(s subject) Declaration {
			switch {
			case attachedKind(s) == harness.Pull && is[harness.PullInputModes](s):
				return yes("the pull driver; PullInputModes")
			case attachedKind(s) == harness.Pull:
				return part("the pull driver", "queue only")
			case is[harness.InputQueuer](s):
				return part("InputQueuer", "queue only, into the harness's own queue")
			}
			return no()
		}},
	{ID: "A6", Side: Attached, Name: "Owner stop", CLI: true, Session: true, Test: Plugin,
		Shows:    "The owner stops the running turn remotely, as Esc in its terminal",
		Declares: "the pull driver; a push Session's Stopper (claim)", Observed: "stop outcomes in the ledger",
		Unsupported: []Text{
			notDeclared("Not stopped: this session's harness cannot stop a turn from Cuejack.", ""),
			{Reason: Joined, Owner: "This agent joined through a client that Cuejack cannot stop."},
			{Reason: OutOfReach, Owner: "Not stopped: Cuejack cannot stop this session's turn. Stop it where it runs."},
			{Reason: OutOfReach, Place: Terminal, Owner: "Not stopped: Cuejack cannot stop this session's turn. Stop it in its terminal."},
			{Reason: OutOfReach, Place: DesktopApp, Owner: "Not stopped: Cuejack cannot stop a turn in this session's desktop app. Stop it in the app."},
		},
		declare: func(s subject) Declaration {
			if attachedKind(s) == harness.Pull {
				return yes("the pull driver")
			}
			return no()
		}},
	{ID: "A7", Side: Attached, Name: "Roster status", CLI: true, Desktop: true, Test: Plugin,
		Shows:    "The roster shows idle, working, waiting on the user or unverifiable, with end evidence",
		Declares: "Observer", Observed: "O7 (status, dormant, sighting, last active)",
		Unsupported: []Text{
			notDeclared("Unverifiable: this agent's harness does not tell Cuejack when it is idle.", ""),
			{Reason: Joined, Owner: "It joined through MCP. Cuejack cannot see when it is idle. It gets its messages when it reads its notices."},
		},
		declare: func(s subject) Declaration {
			if is[harness.Observer](s) {
				return yes("Observer")
			}
			return no()
		}},
	{ID: "A8", Side: Attached, Name: "Current step", CLI: true, Session: true, Test: Plugin,
		Shows:    "The roster row shows the running tool call",
		Declares: "Stepper; Observation.Step (claim)",
		Unsupported: []Text{
			notDeclared("No current step: this agent's harness does not report its running tool call to Cuejack.", ""),
			{Reason: OutOfReach, Place: DesktopApp, Owner: "Step not shown: this session runs in its desktop app."},
		},
		declare: func(s subject) Declaration {
			if is[harness.Stepper](s) {
				return yes("Stepper")
			}
			return no()
		}},
	{ID: "A9", Side: Attached, Name: "Session listing", Test: Plugin,
		Shows:    "Live sessions are listed, also ones that never called Cuejack",
		Declares: "Enumerator; the pull driver registers at load",
		Unsupported: []Text{
			notDeclared("Only sessions that called Cuejack are listed: Cuejack cannot list this harness's other sessions.", "")},
		declare: func(s subject) Declaration {
			switch {
			case is[harness.Enumerator](s):
				return yes("Enumerator")
			case attachedKind(s) == harness.Pull:
				return yes("the pull driver registers at load")
			}
			return no()
		}},
	{ID: "A10", Side: Attached, Name: "Session name", Test: Plugin,
		Shows:    "The harness's own title of the session (user, auto or preview)",
		Declares: "Namer",
		Unsupported: []Text{
			notDeclared("No session name: the harness gives Cuejack none. The roster shows the session's key.", "")},
		declare: func(s subject) Declaration {
			if is[harness.Namer](s) {
				return yes("Namer")
			}
			return no()
		}},
	{ID: "A11", Side: Attached, Name: "Conversation view", CLI: true, Desktop: true, Test: Plugin,
		Shows:    "The owner reads the transcript, images and file changes; Cuejack calls, notices and inputs are marked",
		Declares: "Conversation, ConversationImages, ConversationChanges",
		Unsupported: []Text{
			notDeclared("Conversation not available yet.", "")},
		declare: func(s subject) Declaration {
			if is[harness.Conversation](s) {
				return yes("Conversation")
			}
			return no()
		}},
	{ID: "A12", Side: Attached, Name: "Prompts remote", CLI: true, Test: Plugin,
		Shows:    "The owner answers the session's approval and question dialogs from a device",
		Declares: "PromptHook or Prompter", Observed: "prompt answers in the ledger",
		Unsupported: []Text{
			notDeclared("This session's dialogs do not show here: answer them where the session runs.", ""),
			{Reason: OutOfReach, Place: Terminal, Owner: harness.InTerminal},
			{Reason: OutOfReach, Place: DesktopApp, Owner: "Answer it in the desktop app."},
		},
		declare: func(s subject) Declaration {
			switch {
			case is[harness.PromptHook](s):
				return yes("PromptHook")
			case is[harness.Prompter](s):
				return yes("Prompter")
			}
			return no()
		}},
	{ID: "A13", Side: Attached, Name: "Limits", Test: Plugin,
		Shows:    "Rate and usage limits show on the limit cards",
		Declares: "LimitReader; UsageReader or UsagePusher (subscription usage readings); ErrorStreamer, LimitModeler", Observed: "O9 (limit readings and their source)",
		Unsupported: []Text{
			notDeclared("No limit readings: this agent's harness reports no rate or usage limits to Cuejack.", "")},
		declare: func(s subject) Declaration {
			switch {
			case is[harness.LimitReader](s):
				return yes("LimitReader")
			case is[harness.UsageReader](s), is[harness.UsagePusher](s):
				return yes("UsageReader or UsagePusher")
			case is[harness.ErrorStreamer](s), is[harness.LimitModeler](s):
				return part("ErrorStreamer", "limit texts of failed turns only")
			}
			return no()
		}},
	{ID: "A14", Side: Attached, Name: "Usage", CLI: true, Desktop: true, Test: Conformance,
		Shows:    "The session's token rows count in cuejack usage",
		Declares: "UsageReporter (the session token-report path; UsageHook for a hook command)", Observed: "O4 (rows carry harnessVersion)",
		Unsupported: []Text{
			notDeclared("Not counted: this agent's harness reports no token usage to Cuejack.", "")},
		declare: func(s subject) Declaration {
			if is[harness.UsageReporter](s) {
				return yes("UsageReporter")
			}
			return no()
		}},
	{ID: "A15", Side: Attached, Name: "Roles", Test: Conformance,
		Shows:    "A forked or continued session keeps its role's tasks and handle; a session that ran no turn (the empty one a continuation leaves) is not listed and ends with its process",
		Declares: "Continuations; TurnGate (roster.R55)",
		Unsupported: []Text{
			notDeclared("A forked or continued session starts a new role: its tasks stay with the session it came from.", "")},
		declare: func(s subject) Declaration {
			switch c, g := is[harness.Continuations](s), is[harness.TurnGate](s); {
			case c && g:
				return yes("Continuations, TurnGate")
			case c:
				return part("Continuations", "a session that ran no turn is listed")
			}
			return no()
		}},
	{ID: "A16", Side: Attached, Name: "Integrate", CLI: true, Desktop: true, Test: Conformance,
		Shows:    "cuejack integrate <name>, integrate status and setup install and read its configuration",
		Declares: "integration.Integrator", Observed: "O11 (setup read facts)",
		Unsupported: []Text{
			notDeclared("Cuejack does not install into this client: add Cuejack to its MCP configuration by hand.", "")},
		declare: func(s subject) Declaration {
			if is[integration.Integrator](s) {
				return yes("Integrator")
			}
			return no()
		}},
	{ID: "A17", Side: Attached, Name: "Tool names", Test: Conformance,
		Shows:    "Reply lines name Cuejack's tools as the model sees them",
		Declares: "ToolNamer",
		Unsupported: []Text{
			notDeclared("", "Reply lines name the bare tool: call the Cuejack tool of that name.")},
		declare: func(s subject) Declaration {
			if is[harness.ToolNamer](s) {
				return yes("ToolNamer")
			}
			return no()
		}},
	{ID: "A18", Side: Attached, Name: "Home", Test: Conformance,
		Shows:    "cuejack mcp takes the harness's home flag",
		Declares: "Binding.TakesHome with HomeFlagger",
		Unsupported: []Text{
			notDeclared("cuejack mcp takes no home for this client: it has one configuration home.", "")},
		declare: func(s subject) Declaration {
			if b, ok := s.plugin.(harness.Binding); ok && b.TakesHome() {
				return yes("TakesHome; HomeFlagger")
			}
			return no()
		}},
	{ID: "A19", Side: Attached, Name: "Surface", CLI: true, Desktop: true, Session: true, Test: Plugin,
		Shows:    "The row says where the session runs (terminal or desktop app): the session's integration is known",
		Declares: "the session reports its surface at registration (claim); MadeInReader (where the session was made); for a joined client, a plugin's ClientRecognizer", Observed: "the agent's surface and made-in value; O10",
		Unsupported: []Text{
			notDeclared("Where this session runs is not known: its harness does not tell Cuejack.", "")},
		declare: func(s subject) Declaration {
			switch {
			case is[harness.MadeInReader](s):
				return part("MadeInReader", "where the session was made, read once; a session can move to another surface")
			case s.plugin == nil:
				return part("clientInfo name", "a plugin's ClientRecognizer marks a desktop app it knows")
			}
			return no()
		}},
	{ID: "A20", Side: Attached, Name: "Step kinds", Test: Conformance,
		Shows:    "The folded steps of a conversation say what was done (edited 3 files, ran 2 commands)",
		Declares: "StepKinder",
		Unsupported: []Text{
			notDeclared("Steps say only that a tool was used.", "")},
		declare: func(s subject) Declaration {
			if is[harness.StepKinder](s) {
				return yes("StepKinder")
			}
			return no()
		}},
	{ID: "A21", Side: Attached, Name: "Owner input files", Test: Plugin,
		Shows:    "The owner's message to the session can carry pictures and files, by their paths in its text; Codex also gets the pictures as images",
		Declares: "FileInputter", Observed: "the file uses of an input in the ledger",
		Unsupported: []Text{
			notDeclared("This session takes no files. Nothing was sent.", "")},
		declare: func(s subject) Declaration {
			if is[harness.FileInputter](s) {
				return yes("FileInputter")
			}
			return no()
		}},
	{ID: "A22", Side: Attached, Name: "Last reply", Session: true, Test: Plugin,
		Shows:    "The phone's Home shows a session's last answer (one line), idle or at work, and marks a reply that was not seen",
		Declares: "Observation.Reply (claim)",
		Unsupported: []Text{
			notDeclared("No last answer: this agent's harness does not give it to Cuejack. The row shows its branch.", "")},
		declare: func(subject) Declaration { return no() }},

	{ID: "H1", Side: Hosted, Name: "Launch", Core: true, Test: Conformance,
		Shows:    "A profile starts a session; bad settings fail at profile create",
		Declares: "Hosted.Check, LaunchEnv, OwnAdapter; generic: the profile's adapter command", Observed: "O3 (the ACP initialize answer)",
		declare: func(s subject) Declaration {
			if s.plugin == nil {
				return part("the adapter command", "path, config and speed are refused")
			}
			return yes("Hosted")
		}},
	{ID: "H2", Side: Hosted, Name: "Report", Core: true, Test: Core,
		Shows:    "The executor reports with task_done over the bridge, without an approval for it",
		Declares: "Hosted.BridgeTools, BridgeInSession; generic: autoAllow",
		declare: func(s subject) Declaration {
			if s.plugin == nil {
				return part("autoAllow", "only with autoAllow set by hand; else each task_done waits for approval")
			}
			return yes("Hosted bridge")
		}},
	{ID: "H3", Side: Hosted, Name: "Turns, follow-ups, idle", Core: true, Test: Core,
		Shows:    "Turns in one context; a turn that ends without a report is idle",
		Declares: "ACP prompt and turn end", declare: acp},
	{ID: "H4", Side: Hosted, Name: "Approvals", Core: true, Test: Core,
		Shows:    "Permission requests reach the originator or the owner",
		Declares: "ACP session/request_permission", Observed: "approvals per session", declare: acp},
	{ID: "H5", Side: Hosted, Name: "Questions", Test: Core,
		Shows:       "Executor questions and secret fields reach the originator",
		Declares:    "ACP elicitation, when the adapter sends it",
		Unsupported: []Text{notDeclared("", "Call ask to put a question to your originator.")},
		declare:     acp},
	{ID: "H6", Side: Hosted, Name: "Cancel", Core: true, Test: Core,
		Shows: "cancel ends the running turn", Declares: "ACP session/cancel", declare: acp},
	{ID: "H7", Side: Hosted, Name: "Recovery", Core: true, Test: Core,
		Shows:    "After an adapter or daemon restart the session is loaded, never run again",
		Declares: "ACP session/resume or session/load (setup refuses an adapter without it)", declare: acp},
	{ID: "H8", Side: Hosted, Name: "Catalog", Test: Conformance,
		Shows:    "providers lists models, efforts and modes; high-permission modes marked; a Cuejack default mode",
		Declares: "Hosted.Seed, discovery unless Undiscovered", Observed: "O1 (catalog source and time)",
		Unsupported: []Text{
			notDeclared("The catalog is what the last session offered: no high-permission marks, no Cuejack default mode.", "")},
		declare: func(s subject) Declaration {
			if s.plugin == nil {
				return part("the last session", "what the last session offered; no marks, no default mode")
			}
			if _, ok := s.plugin.(harness.Undiscovered); ok {
				return yes("Seed, then the last session")
			}
			return yes("Seed")
		}},
	{ID: "H9", Side: Hosted, Name: "Model aliases", Test: Plugin,
		Shows:    "A model alias runs the listed model it names",
		Declares: "Hosted.ResolvesModels",
		Unsupported: []Text{
			notDeclared("A model value the session does not list is refused before the turn.", "")},
		declare: func(s subject) Declaration {
			if h, ok := s.plugin.(harness.Hosted); ok && h.ResolvesModels() {
				return yes("ResolvesModels")
			}
			return no()
		}},
	{ID: "H10", Side: Hosted, Name: "Speed", Test: Conformance,
		Shows:    "A fast tier per model",
		Declares: "Hosted.Speed",
		Unsupported: []Text{
			notDeclared("speed is not supported: its adapter has no speed setting", "")},
		declare: func(s subject) Declaration {
			if h, ok := s.plugin.(harness.Hosted); ok && h.Speed() != nil {
				return yes("Speed")
			}
			return no()
		}},
	{ID: "H11", Side: Hosted, Name: "Steer", Test: Core,
		Shows:    "A message goes into the running turn",
		Declares: "ACP _session/steering, when the adapter advertises it", Observed: "O2 (steer support), O8",
		Unsupported: []Text{
			notDeclared("", "The message waits for the next turn; one still queued at task_done is dropped with a notice.")},
		declare: acp},
	{ID: "H12", Side: Hosted, Name: "Sleep and wake", Test: Plugin,
		Shows:    "An idle executor sleeps and wakes for a cycle it started itself",
		Declares: "Waker.AnnouncesSelfStarts, WakeReader", Observed: "sleep and wake journal",
		Unsupported: []Text{
			notDeclared("", "sleep is refused: this harness does not announce the turns it starts by itself.")},
		declare: func(s subject) Declaration {
			if w, ok := s.plugin.(harness.Waker); ok && w.AnnouncesSelfStarts() {
				return yes("Waker")
			}
			return no()
		}},
	{ID: "H13", Side: Hosted, Name: "Usage", Test: Conformance,
		Shows:    "Tokens counted per turn",
		Declares: "UsageProjector", Observed: "O4 (rows carry the adapter and its version)",
		Unsupported: []Text{
			notDeclared("Not counted: the scope of this agent's usage is unknown (scope_unknown).", "")},
		declare: func(s subject) Declaration {
			if is[harness.UsageProjector](s) {
				return yes("UsageProjector")
			}
			return no()
		}},
	{ID: "H14", Side: Hosted, Name: "Limits", Test: Plugin,
		Shows:    "Limit cards; failed turns as typed limit errors",
		Declares: "LimitReader, UsageReader, ErrorStreamer, AgentRecognizer", Observed: "O9",
		Unsupported: []Text{
			notDeclared("No limit cards: a failed turn shows the agent's error, typed only when a plugin recognizes the agent.", "")},
		declare: func(s subject) Declaration {
			switch {
			case is[harness.LimitReader](s):
				return yes("LimitReader")
			case is[harness.UsageReader](s):
				return part("UsageReader", "limit cards only; a failed turn is not a typed limit error")
			case is[harness.ErrorStreamer](s):
				return part("ErrorStreamer", "limit texts of failed turns only")
			}
			return no()
		}},
	{ID: "H15", Side: Hosted, Name: "Leave-out", Test: Plugin,
		Shows:    "The owner's list of plugins and MCP servers not to load",
		Declares: "LeavesOut",
		Unsupported: []Text{
			notDeclared("The leave-out list is refused: this harness's plugin does not apply such a list.", "")},
		declare: func(s subject) Declaration {
			if is[harness.LeavesOut](s) {
				return yes("LeavesOut")
			}
			return no()
		}},
	{ID: "H16", Side: Hosted, Name: "Credentials", Core: true, Test: Core,
		Shows:    "Another harness's credentials never reach the agent",
		Declares: "Credentialed (checked at registration); the core withholds every other plugin's",
		declare:  func(subject) Declaration { return yes("the core") }},
	{ID: "H17", Side: Hosted, Name: "Plans", Test: Core,
		Shows: "The plan shows in the task view", Declares: "ACP plan updates",
		Unsupported: []Text{notDeclared("No plan shows: the agent sends none.", "")},
		declare:     acp},
	{ID: "H18", Side: Hosted, Name: "Bridge calls marked", Test: Plugin,
		Shows:    "Cuejack calls show as such in the conversation, not as plain tool calls",
		Declares: "CuejackCalls",
		Unsupported: []Text{
			notDeclared("Cuejack calls show as plain tool calls.", "")},
		declare: func(s subject) Declaration {
			if is[harness.CuejackCalls](s) {
				return yes("CuejackCalls")
			}
			return no()
		}},
	{ID: "H19", Side: Hosted, Name: "Session delete and sizes", Test: Plugin,
		Shows:    "Closed sessions are deleted; session purge shows their sizes",
		Declares: "SessionSizer; delete by ACP session/delete or SessionDeleter",
		Unsupported: []Text{
			notDeclared("Closed sessions stay on disk; session purge shows them as not found.", "")},
		declare: func(s subject) Declaration {
			switch {
			case is[harness.SessionSizer](s):
				return yes("SessionSizer")
			case is[harness.SessionDeleter](s):
				return part("SessionDeleter", "deletes; shows no sizes")
			}
			return no()
		}},
	{ID: "H21", Side: Hosted, Name: "Back after background work", Test: Core,
		Shows: "A turn that ends while work it started still runs keeps the task working, with no idle notice, " +
			"until the agent comes back and reports, a message, cancel or the adapter's exit",
		Declares: "ComesBack (yes or no, with its evidence); yes holds by the Waker's reader, " +
			"else by the tool calls the turn left open (one ACP rule); no changes nothing",
		Observed: "wakes journal",
		Unsupported: []Text{
			notDeclared("A turn that ends without a report gets the idle notice at once, also while work it started still runs.", "")},
		declare: func(s subject) Declaration {
			c, ok := s.plugin.(harness.ComesBack)
			if !ok {
				return no()
			}
			yes, evidence := c.ComesBackAfterBackground()
			if !yes {
				return Declaration{Level: harness.Absent, Via: "ComesBack: no", Note: "no: " + evidence}
			}
			if is[harness.Waker](s) {
				return Declaration{Level: harness.Supported, Via: "ComesBack: yes; Waker", Note: evidence}
			}
			return Declaration{Level: harness.Supported, Via: "ComesBack: yes; open tool calls", Note: evidence}
		}},
	{ID: "H22", Side: Hosted, Name: "Step kinds", Test: Conformance,
		Shows:    "The folded steps of a conversation say what was done (edited 3 files, ran 2 commands)",
		Declares: "StepKinder",
		Unsupported: []Text{
			notDeclared("Steps say what the agent's own ACP tool kinds say.", "")},
		declare: func(s subject) Declaration {
			if is[harness.StepKinder](s) {
				return yes("StepKinder")
			}
			return no()
		}},
	{ID: "H23", Side: Hosted, Name: "Sign-in state", Test: Plugin,
		Shows:    "Setup says when the harness's CLI says that it is not signed in; setup and a failed task name the command that signs it in",
		Declares: "SignsIn",
		Unsupported: []Text{
			notDeclared("Setup does not say when this harness is not signed in; a task that fails for it names no command.", "")},
		declare: func(s subject) Declaration {
			if is[harness.SignsIn](s) {
				return yes("SignsIn")
			}
			return no()
		}},
}

// acp declares a capability of the one ACP path every hosted integration
// shares.
func acp(subject) Declaration { return yes("ACP") }

// Get returns the capability of an id.
func Get(id harness.CapabilityID) (Capability, bool) {
	for _, c := range Table {
		if c.ID == id {
			return c, true
		}
	}
	return Capability{}, false
}

// Unsupported is what the owner and the agent see when a session lacks
// capability id for reason, where it runs: the text of that place, else
// the reason's text for any place. A capability or reason the table does
// not have is a build defect.
func Unsupported(id harness.CapabilityID, reason Reason, place Place) Text {
	c, ok := Get(id)
	if !ok {
		panic("capability " + string(id) + " is not in the table")
	}
	var any *Text
	for i, t := range c.Unsupported {
		if t.Reason != reason {
			continue
		}
		if t.Place == place {
			return t
		}
		if t.Place == "" {
			any = &c.Unsupported[i]
		}
	}
	if any == nil {
		panic("capability " + string(id) + " has no text for " + string(reason) + " at " + string(place))
	}
	return *any
}
