package codex

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
)

// Entry is the Cuejack MCP server `cuejack integrate codex` adds to a Codex
// configuration: `cuejack mcp --client codex` with the daemon's state
// directory and the CODEX_HOME pinned as arguments, and the executor marker
// forwarded, since Codex passes MCP servers only the environment variables
// it is told to.
type Entry struct {
	Command   string // absolute path of the cuejack binary
	StateDir  string // the daemon's state directory
	CodexHome string // the CODEX_HOME whose config.toml holds the entry
	// Preapprove: the block has preapproveLine, so Codex neither asks for the
	// server's tools nor refuses them under approval_policy "never". A tool's
	// own approval_mode, in a table of the owner's, wins over it in Codex.
	Preapprove bool
	// Preapproval, when set, decides Preapprove from the block as found.
	Preapproval *integration.Preapproval
	// DisableApps holds connector ids proven by codex_apps tool signatures.
	// These owner settings live outside the managed block and survive removal.
	DisableApps []string
	// AppsOff, when set, limits DisableApps to the apps without a setting in the
	// content that is edited, and gets the ids that the edit turned off.
	AppsOff *[]string
	// ExcludeEnv names the variables Codex's shell commands must not get:
	// integrate adds them to [shell_environment_policy] exclude, outside the
	// managed block, and removal keeps them.
	ExcludeEnv []string
	// TokenHook says that the Codex in use has the PostModelRequest hook
	// (TokenHookMin or later): the block then ends with the one token usage
	// handler group. Without it the block has no such group.
	TokenHook bool
}

// preapproveKey is Codex's approval mode for each tool of a server that has no
// mode of its own (Codex 0.122.0 and later; an older one ignores the key).
const (
	preapproveKey  = "default_tools_approval_mode"
	preapproveLine = preapproveKey + " = \"approve\"\n"
)

// chosen is the entry as an install writes it over the block that got found:
// with Preapprove decided, and with the command as written there when that can
// stay (integration.Kept), so no hook's text changes and its trust stays.
func (e Entry) chosen(got Installed) Entry {
	if e.Preapproval != nil {
		e.Preapprove, e.Preapproval = e.Preapproval.Of(got.State == "managed", got.Preapproved), nil
	}
	if c, ok := blockCommand(got.Block); ok {
		e.Command = integration.Kept(c, e.Command)
	}
	return e
}

const (
	beginMarker = "# >>> cuejack: managed by `cuejack integrate codex`; remove it with `cuejack integrate codex --remove`"
	endMarker   = "# <<< cuejack"
	// ServerName is the MCP server name Codex shows; the executor bridge uses
	// another (host's bridgeServerName), so the two never collide.
	ServerName = "cuejack"
)

// Block is the managed block, markers included, ending in a newline.
func (e Entry) Block() string {
	args := e.args()
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = quote(a)
	}
	preapprove := ""
	if e.Preapprove {
		preapprove = preapproveLine
	}
	return beginMarker + "\n" +
		"[mcp_servers." + ServerName + "]\n" +
		"command = " + quote(e.Command) + "\n" +
		"args = [" + strings.Join(quoted, ", ") + "]\n" +
		"env_vars = " + envVars() + "\n" +
		preapprove +
		hookGroups() +
		e.tokenHookGroup() +
		endMarker + "\n"
}

// args are the server's arguments; stateDirArg and homeArg index them.
func (e Entry) args() []string {
	return []string{"--state-dir", e.StateDir, "mcp", "--client", "codex", "--codex-home", e.CodexHome}
}

// envVars is the env_vars value of the block.
func envVars() string {
	return "[" + quote(harness.EnvRole) + ", " + quote(harness.EnvIncarnation) + "]"
}

// HookEvents are the Codex hooks the block installs, in its order: a turn start
// and a turn's end hand notices; the session start, an interrupt and a
// permission request report the thread's state; a finished tool call hands
// notices into the running turn and reports the step. A new event goes last, so
// no earlier group moves.
var HookEvents = []string{harness.HookPromptSubmit, harness.HookStop,
	harness.HookSessionStart, harness.HookInterrupt, harness.HookPermission, harness.HookPostToolUse}

// HookTool is the unlisted tool of Cuejack's MCP server the hooks call
// (mcp.HookToolName).
const HookTool = "hook"

// hookTimeout is the hooks' timeout in seconds, well above the server's own
// bound on its answer; Interrupt's is Codex's cap for it. PostToolUse, which
// runs after every tool call and reports state only, has the same 3 s: a daemon
// that does not answer holds a tool call at most that long.
const (
	hookTimeout      = 10
	interruptTimeout = 3
)

// hookInputs are the fields each hook passes, only ones its input has (a
// missing one fails the hook). The first two are the entries shipped first,
// kept byte for byte so their trust stays.
var hookInputs = map[string]string{
	harness.HookPromptSubmit: `event = "${hook_event_name}", turn_id = "${turn_id}"`,
	harness.HookStop:         `event = "${hook_event_name}", turn_id = "${turn_id}"`,
	harness.HookSessionStart: `event = "${hook_event_name}", session_id = "${session_id}", cwd = "${cwd}", transcript_path = "${transcript_path}", source = "${source}"`,
	harness.HookInterrupt:    `event = "${hook_event_name}", turn_id = "${turn_id}", session_id = "${session_id}"`,
	harness.HookPermission:   `event = "${hook_event_name}", turn_id = "${turn_id}", session_id = "${session_id}", tool_name = "${tool_name}"`,
	harness.HookPostToolUse:  `event = "${hook_event_name}", turn_id = "${turn_id}", session_id = "${session_id}", tool_name = "${tool_name}"`,
}

func timeoutOf(event string) int {
	if event == harness.HookInterrupt || event == harness.HookPostToolUse {
		return interruptTimeout
	}
	return hookTimeout
}

// hookGroups is one [[hooks.<Event>]] group per event, each with one
// mcp_tool handler on one line. Codex keys a hook's trust by its definition,
// so the text must not change without need: a change needs the trust again
// (hooktrust.go).
func hookGroups() string {
	var b strings.Builder
	for _, event := range HookEvents {
		fmt.Fprintf(&b, "[[hooks.%s]]\nhooks = [{ type = \"mcp_tool\", server = %s, tool = %s, timeout = %d, input = { %s } }]\n",
			event, quote(ServerName), quote(HookTool), timeoutOf(event), hookInputs[event])
	}
	return b.String()
}

// TokenHookEvent is the Codex hook that reports each model request's token
// usage: an observation-only event, which Codex added after 0.163.0.
const TokenHookEvent = "PostModelRequest"

// UsageHookCommand is the hidden cuejack command line's tail the token hook
// runs. The command's name in a hooks value marks a Cuejack token handler.
const (
	UsageHookCommand = harness.UsageHookCommand
	usageHookArgs    = UsageHookCommand + " --client " + Name
)

// tokenHookTimeout is the token hook's timeout in seconds: the handler
// bounds itself well below it.
const tokenHookTimeout = 5

// tokenHookGroup is the [[hooks.PostModelRequest]] group of the block when the
// entry has the token hook, else "". The handler is a command, not an mcp_tool:
// Codex runs an mcp_tool handler synchronously, and only an async command adds
// no delay to a turn. Its text is fixed for a binary and a state directory, so
// its trust stays.
func (e Entry) tokenHookGroup() string {
	if !e.TokenHook {
		return ""
	}
	return fmt.Sprintf("[[hooks.%s]]\nhooks = [{ type = \"command\", command = %s, async = true, timeout = %d }]\n",
		TokenHookEvent, quote(e.tokenHookCommand()), tokenHookTimeout)
}

func (e Entry) tokenHookCommand() string {
	return shellQuote(e.Command) + " --state-dir " + shellQuote(e.StateDir) + " " + usageHookArgs
}

// hookEvents are the events of the block's groups, in their order.
func (e Entry) hookEvents() []string {
	if e.TokenHook {
		return append(slices.Clone(HookEvents), TokenHookEvent)
	}
	return HookEvents
}

// ConfigPath is the Codex configuration file of a CODEX_HOME.
func ConfigPath(codexHome string) string { return filepath.Join(codexHome, "config.toml") }

// Installed describes the Cuejack entry in a Codex configuration.
type Installed struct {
	// State is "absent", "managed" (written by integrate) or "foreign" (a
	// cuejack server definition integrate did not write).
	State string `json:"state"`
	// Block is the managed block as found.
	Block string `json:"block,omitempty"`
	// Current: the managed block equals the entry asked about.
	Current bool `json:"current"`
	// Custom lists the owner's own sub-tables of the server, such as
	// [mcp_servers.cuejack.tools.delegate] for one tool's approval, by line.
	Custom []string `json:"custom,omitempty"`
	// Preapproved: the managed block pre-approves Cuejack's tools.
	Preapproved bool `json:"preapproved"`
	// Hooks lists the hook events the managed block installs.
	Hooks []string `json:"hooks,omitempty"`
	// OtherTokenHandlers names each Cuejack token handler outside the
	// managed block (a config.toml line, hooks.json): Codex runs each one,
	// so each model request counts once more for each.
	OtherTokenHandlers []string `json:"otherTokenHandlers,omitempty"`
	// Differs names each part of a managed block that is not current and
	// how it differs; empty when it is current.
	Differs []Difference `json:"differs,omitempty"`
}

// span is the managed block's place in a file: [start, end) covers the block
// lines and, when the block does not open the file, the newline before it,
// which integrate added; first and last are its marker lines.
type span struct {
	start, end, blockStart int
	first, last            int
	// innerStart and innerEnd hold the text between the marker lines; ours
	// holds the byte ranges of Cuejack's tables in it, in order. The rest is
	// what someone else wrote inside the block (Codex writes its trust state
	// and settings there).
	innerStart, innerEnd int
	ours                 [][2]int
}

// foreign is the text inside the block that is not Cuejack's tables.
func (sp *span) foreign(s string) string {
	var b strings.Builder
	at := sp.innerStart
	for _, r := range sp.ours {
		b.WriteString(s[at:r[0]])
		at = r[1]
	}
	b.WriteString(s[at:sp.innerEnd])
	return b.String()
}

// block is the managed block as integrate wrote it: the marker lines and
// Cuejack's tables, without what others wrote inside.
func (sp *span) block(s string) string {
	b := s[sp.blockStart:sp.innerStart]
	for _, r := range sp.ours {
		b += s[r[0]:r[1]]
	}
	return b + s[sp.innerEnd:sp.end]
}

func lineAt(s string, i int) int { return strings.Count(s[:i], "\n") + 1 }

// lineEnd is the offset after the newline that ends the line holding i.
func lineEnd(s string, i int) int {
	if j := strings.IndexByte(s[i:], '\n'); j >= 0 {
		return i + j + 1
	}
	return len(s)
}

// managed finds the one managed block, if any. A marker is a whole comment
// line outside any value (comments, from the scanner): the same text inside
// a string is not one.
func managed(s string, comments []int) (*span, error) {
	var begins, ends []int
	for _, i := range comments {
		if i > 0 && s[i-1] != '\n' {
			continue
		}
		switch strings.TrimRight(s[i:lineEnd(s, i)], "\r\n") {
		case beginMarker:
			begins = append(begins, i)
		case endMarker:
			ends = append(ends, i)
		}
	}
	switch {
	case len(begins) == 0 && len(ends) == 0:
		return nil, nil
	case len(begins) != 1 || len(ends) != 1 || ends[0] < begins[0]:
		return nil, fmt.Errorf("the Cuejack markers in the config are damaged or repeated")
	}
	sp := &span{start: begins[0], end: lineEnd(s, ends[0]), blockStart: begins[0], first: lineAt(s, begins[0]), last: lineAt(s, ends[0]),
		innerStart: lineEnd(s, begins[0]), innerEnd: ends[0]}
	if sp.start > 0 && s[sp.start-1] == '\n' {
		sp.start--
	}
	return sp, nil
}

// cuejackPath reports whether a table path is one only integrate writes in
// the block: the server and its sub-tables, and the hook groups of the events
// a block may hold.
func cuejackPath(path []string) bool {
	return len(path) >= 2 && (slices.Equal(path[:2], []string{"mcp_servers", ServerName}) ||
		path[0] == "hooks" && slices.Contains(blockEvents, path[1]))
}

// split sorts the tables between the markers by their header: a table at a
// Cuejack path is Cuejack's, any other is someone else's. It records the
// ranges of Cuejack's tables and returns their definitions. A marker inside
// Cuejack's table, or a begin marker inside any table, is an error.
func (sp *span) split(s string, defs []definition) ([]definition, error) {
	inside := func(d definition) bool { return d.line > sp.first && d.line < sp.last }
	var ours []definition
	header := -1
	for i, d := range defs {
		if d.header {
			header = i
			if inside(d) && cuejackPath(d.path) {
				ours = append(ours, d)
				start := lineStart(s, d.line)
				sp.ours = append(sp.ours, [2]int{start, lineEnd(s, start)})
			}
			continue
		}
		in, tableIn := inside(d), header >= 0 && inside(defs[header])
		ourTable := tableIn && cuejackPath(defs[header].path)
		switch {
		case in && !tableIn:
			return nil, fmt.Errorf("line %d: the Cuejack begin marker is inside a table; restore or remove the block by hand", sp.first)
		case ourTable && !in:
			return nil, fmt.Errorf("line %d: the Cuejack end marker is inside [%s]; restore or remove the block by hand", sp.last, strings.Join(defs[header].path, "."))
		case ourTable:
			ours = append(ours, d)
			sp.ours[len(sp.ours)-1][1] = lineEnd(s, d.valueEnd)
		}
	}
	return ours, nil
}

// inspect classifies a config's text against the wanted entry and returns the
// managed span. A config whose definitions the scanner cannot locate is an
// error.
func inspect(s string, want Entry) (Installed, *span, error) {
	defs, comments, err := scanFile(s)
	if err != nil {
		return Installed{}, nil, err
	}
	sp, err := managed(s, comments)
	if err != nil {
		return Installed{}, nil, err
	}
	out := Installed{State: "absent"}
	var ours []definition
	isOurs := map[int]bool{}
	if sp != nil {
		out.State = "managed"
		if ours, err = sp.split(s, defs); err != nil {
			return Installed{}, nil, err
		}
		if out.Preapproved, out.Hooks, err = blockParts(s, ours); err != nil {
			return Installed{}, nil, err
		}
		for _, d := range ours {
			isOurs[d.line] = true
		}
		out.Block = sp.block(s)
	}
	server := []string{"mcp_servers", ServerName}
	under := func(path []string) bool { return len(path) > 2 && slices.Equal(path[:2], server) }
	for _, d := range defs {
		if isOurs[d.line] {
			continue
		}
		events := want.hookEvents()
		if slices.Contains(out.Hooks, TokenHookEvent) && !want.TokenHook {
			events = append(slices.Clone(events), TokenHookEvent)
		}
		if err := ownerHooks(d, sp, events); err != nil {
			return Installed{}, nil, err
		}
		if len(d.path) >= 2 && d.path[0] == "hooks" && d.path[1] == TokenHookEvent && !d.header &&
			strings.Contains(s[d.valueStart:d.valueEnd], UsageHookCommand) {
			for range strings.Count(s[d.valueStart:d.valueEnd], UsageHookCommand) {
				out.OtherTokenHandlers = append(out.OtherTokenHandlers, fmt.Sprintf("config.toml line %d", d.line))
			}
		}
		switch {
		case d.header && under(d.path) && !d.array:
			// The owner's sub-table of the server, defined apart from its
			// header: valid TOML that integrate leaves alone.
			out.Custom = append(out.Custom, fmt.Sprintf("line %d: [%s]", d.line, strings.Join(d.path, ".")))
		case !d.header && under(d.table):
		case len(d.path) >= 2 && slices.Equal(d.path[:2], server):
			// The server itself, or keys that define it outside its table.
			return Installed{State: "foreign"}, sp, nil
		case len(d.path) == 1 && d.path[0] == "mcp_servers" && (!d.header || d.array):
			// mcp_servers = {...} or [[mcp_servers]]: no table can be added.
			return Installed{}, nil, fmt.Errorf("line %d defines mcp_servers in a form that a [mcp_servers.%s] table cannot extend", d.line, ServerName)
		}
	}
	if out.State == "managed" {
		w := want.chosen(out)
		out.Current = out.Block == w.Block()
		if !out.Current {
			out.Differs = differences(s, ours, out, w)
		}
	}
	return out, sp, nil
}

// Difference is one part of a managed block that differs from the entry asked
// about. Part is "binary", "stateDir", "codexHome" (Have and Want are the
// paths), "args" or "envVars" (another form of that line), "hooks" (Added and
// Removed name the hook events this entry adds or drops; none for another order
// or changed definitions) or "text" (no part above differs, yet the text does).
type Difference struct {
	Part    string   `json:"part"`
	Have    string   `json:"have,omitempty"`
	Want    string   `json:"want,omitempty"`
	Added   []string `json:"added,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// stateDirArg and homeArg are the places of the state directory and the
// Codex home in the args Block writes.
const stateDirArg, homeArg = 1, 6

// differences compares a managed block that is not current with want,
// part by part, from the block's definitions (ours, in s).
func differences(s string, ours []definition, got Installed, want Entry) []Difference {
	var out []Difference
	value := func(d definition) string { return s[d.valueStart:d.valueEnd] }
	if c, ok := blockCommand(got.Block); !ok {
		out = append(out, Difference{Part: "binary", Have: strings.TrimSpace(value(ours[1])), Want: want.Command})
	} else if c != want.Command {
		out = append(out, Difference{Part: "binary", Have: c, Want: want.Command})
	}
	wantArgs := want.args()
	if have, _, err := stringArray(value(ours[2])); err != nil || len(have) != len(wantArgs) {
		out = append(out, Difference{Part: "args"})
	} else {
		other := false
		for i := range have {
			if i != stateDirArg && i != homeArg && have[i] != wantArgs[i] {
				other = true
			}
		}
		if other {
			out = append(out, Difference{Part: "args"})
		}
		if have[stateDirArg] != wantArgs[stateDirArg] {
			out = append(out, Difference{Part: "stateDir", Have: have[stateDirArg], Want: wantArgs[stateDirArg]})
		}
		if have[homeArg] != wantArgs[homeArg] {
			out = append(out, Difference{Part: "codexHome", Have: have[homeArg], Want: wantArgs[homeArg]})
		}
	}
	if strings.TrimSpace(value(ours[3])) != envVars() {
		out = append(out, Difference{Part: "envVars"})
	}
	events := want.hookEvents()
	if hooks := blockHooks(got.Block); !slices.Equal(got.Hooks, events) || hooks != hookGroups()+want.tokenHookGroup() {
		out = append(out, Difference{Part: "hooks", Added: missing(events, got.Hooks), Removed: missing(got.Hooks, events)})
	}
	if len(out) == 0 {
		out = append(out, Difference{Part: "text"})
	}
	return out
}

// missing lists the names of a that b lacks, in a's order.
func missing(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

// blockHooks is the hook groups' text of a managed block: from its first
// [[hooks. header to the end marker.
func blockHooks(block string) string {
	i := strings.Index(block, "\n[[hooks.")
	j := strings.LastIndex(block, endMarker)
	if i < 0 || j < i {
		return ""
	}
	return block[i+1 : j]
}

// blockCommand is the command a managed block runs, read from the
// `command = "..."` line integrate writes; false when that line has
// another form, which then compares as written.
func blockCommand(block string) (string, bool) {
	for _, line := range strings.Split(block, "\n") {
		if v, ok := strings.CutPrefix(line, "command = "); ok {
			c, err := strconv.Unquote(v)
			return c, err == nil && quote(c) == v
		}
	}
	return "", false
}

// ownerHooks refuses an owner's hooks definition the block's [[hooks.<Event>]]
// groups cannot live with: hooks as a value or an array, a hooked event as a
// value or a plain table, and, after the block, a sub-table of a hooked event,
// which would extend the block's own last group of that event. The owner's own
// [[hooks.<Event>]] groups and [hooks.state] tables are fine.
func ownerHooks(d definition, sp *span, events []string) error {
	if len(d.path) == 0 || d.path[0] != "hooks" {
		return nil
	}
	if len(d.path) == 1 {
		if !d.header || d.array {
			return fmt.Errorf("line %d defines hooks in a form that the Cuejack [[hooks.<event>]] groups cannot extend", d.line)
		}
		return nil
	}
	if !slices.Contains(events, d.path[1]) {
		return nil
	}
	switch {
	case len(d.path) == 2 && d.header && d.array:
		return nil
	case len(d.path) == 2:
		return fmt.Errorf("line %d defines hooks.%s in a form that the Cuejack [[hooks.%s]] group cannot extend", d.line, d.path[1], d.path[1])
	case d.header && sp != nil && d.line > sp.last:
		return fmt.Errorf("line %d: [%s] after the Cuejack block would extend its [[hooks.%s]] group", d.line, strings.Join(d.path, "."), d.path[1])
	}
	return nil
}

// lineStart is the offset where 1-based line n starts (len(s) past the end).
func lineStart(s string, n int) int {
	i := 0
	for line := 1; line < n; line++ {
		j := strings.IndexByte(s[i:], '\n')
		if j < 0 {
			return len(s)
		}
		i += j + 1
	}
	return i
}

// blockParts checks that Cuejack's tables in the managed block hold what
// integrate writes and returns whether they pre-approve Cuejack's tools, which
// takes the value approve and no other one, and the hook events they install. A
// block from before preapproveLine, with a table per tool, is read for the
// owner's choice alone: it is never current. Any other definition there means the
// block was edited by hand.
func blockParts(s string, ours []definition) (preapproved bool, hooks []string, err error) {
	edited := fmt.Errorf("the Cuejack block in the config was edited by hand; restore or remove it by hand")
	server := []string{"mcp_servers", ServerName}
	table := func(d definition, path []string) bool { return d.header && !d.array && slices.Equal(d.path, path) }
	key := func(d definition, in []string, name string) bool {
		return !d.header && slices.Equal(d.table, in) && slices.Equal(d.path, append(slices.Clone(in), name))
	}
	if len(ours) < 4 || !table(ours[0], server) || !key(ours[1], server, "command") || !key(ours[2], server, "args") ||
		!key(ours[3], server, "env_vars") {
		return false, nil, edited
	}
	n, other := 4, false
	mode := func(d definition) {
		preapproved = true
		other = other || strings.TrimSpace(s[d.valueStart:d.valueEnd]) != quote("approve")
	}
	if n < len(ours) && key(ours[n], server, preapproveKey) {
		mode(ours[n])
		n++
	}
	for ; n+1 < len(ours) && len(ours[n].path) == 4 && table(ours[n], append(slices.Clone(server), "tools", ours[n].path[3])) &&
		key(ours[n+1], ours[n].path, "approval_mode"); n += 2 {
		mode(ours[n+1])
	}
	for ; n+1 < len(ours) && ours[n].header && ours[n].array && len(ours[n].path) == 2 && ours[n].path[0] == "hooks"; n += 2 {
		h := ours[n]
		if !slices.Contains(blockEvents, h.path[1]) || slices.Contains(hooks, h.path[1]) || !key(ours[n+1], h.path, "hooks") {
			return false, nil, edited
		}
		hooks = append(hooks, h.path[1])
	}
	if n != len(ours) {
		return false, nil, edited
	}
	return preapproved && !other, hooks, nil
}

// blockEvents are the events a managed block may hold a group of: the turn
// hooks and the token hook, which a block written for a newer Codex has.
var blockEvents = append(slices.Clone(HookEvents), TokenHookEvent)

// overlaps refuses a config in which the tables at root, a path of two parts,
// collide: one table defined twice, or a table that a key already defines, as a
// value (an inline table) or through a dotted key from a table above it. The rest
// of the file is not judged.
func overlaps(defs []definition, root []string) error {
	under := func(path []string) bool { return len(path) >= 2 && slices.Equal(path[:2], root) }
	prefix := func(a, b []string) bool { return len(a) < len(b) && slices.Equal(a, b[:len(a)]) }
	headers := map[string]int{}
	for _, h := range defs {
		if !h.header || h.array || !under(h.path) {
			continue
		}
		name := strings.Join(h.path, ".")
		if line, seen := headers[name]; seen {
			return fmt.Errorf("[%s] is defined twice (lines %d and %d)", name, line, h.line)
		}
		headers[name] = h.line
		for _, k := range defs {
			if k.header || !under(k.path) {
				continue
			}
			switch {
			case slices.Equal(k.path, h.path), prefix(k.path, h.path):
				return fmt.Errorf("line %d: [%s] extends a value that line %d already defines", h.line, name, k.line)
			case prefix(h.path, k.path) && prefix(k.table, h.path):
				return fmt.Errorf("line %d: [%s] repeats a table that the dotted key on line %d already defines", h.line, name, k.line)
			}
		}
	}
	return nil
}

// Inspect reports the Cuejack entry of a CODEX_HOME's configuration.
func Inspect(codexHome string, want Entry) (Installed, error) {
	snap, err := readConfig(codexHome)
	if err != nil {
		return Installed{}, err
	}
	out, _, err := inspect(snap.content, want)
	if err != nil {
		return Installed{}, fmt.Errorf("%s: %w", ConfigPath(codexHome), err)
	}
	out.OtherTokenHandlers = append(out.OtherTokenHandlers, jsonTokenHandlers(codexHome)...)
	return out, nil
}

// maxHooksJSON bounds the hooks.json that Inspect reads.
const maxHooksJSON = 1 << 20

// jsonTokenHandlers names each Cuejack token handler in the Codex home's
// hooks.json, the other file Codex loads hooks from. A file that cannot be read
// or parsed gives none: Codex loads no hook from it either. One over the bound
// is named as not checked.
func jsonTokenHandlers(codexHome string) []string {
	path := filepath.Join(codexHome, "hooks.json")
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxHooksJSON+1))
	if err != nil {
		return nil
	}
	if len(raw) > maxHooksJSON {
		return []string{"hooks.json (over 1 MiB, not checked)"}
	}
	var file struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if json.Unmarshal(raw, &file) != nil {
		return nil
	}
	var out []string
	for _, group := range file.Hooks[TokenHookEvent] {
		for _, h := range group.Hooks {
			if h.Type == "command" && strings.Contains(h.Command, UsageHookCommand) {
				out = append(out, "hooks.json")
			}
		}
	}
	return out
}

// Install adds or updates the managed entry. It changes nothing else in the
// file, keeps a copy of the replaced bytes as config.toml.cuejack-backup
// unless that backup exists (the first one holds the file from before
// Cuejack and is never overwritten), and replaces the file atomically. An identical entry is a no-op. It refuses, and
// changes nothing, when the scanner cannot locate the file's definitions, when
// a cuejack server integrate did not write exists, when mcp_servers has a form
// that cannot take a table, or when config.toml is a link it cannot resolve.
// It does not validate the rest of the file: other bytes stay exactly as they
// were, valid or not.
func Install(e Entry) (changed bool, err error) {
	refuse, plan, err := e.installPlan()
	if err != nil {
		return false, err
	}
	return edit(e.CodexHome, refuse, plan)
}

// PlanInstall reports whether Install would change config.toml now, with
// the refusal it would give, and writes nothing: the same plan Install
// commits (integrate --dry-run).
func PlanInstall(e Entry) (changed bool, err error) {
	refuse, plan, err := e.installPlan()
	if err != nil {
		return false, err
	}
	snap, err := readConfig(e.CodexHome)
	if err != nil {
		return false, refuse(err.Error())
	}
	_, changed, err = plan(snap.content)
	return changed, err
}

// installPlan checks the entry and returns Install's refusal and its plan
// of the file's next content.
func (e Entry) installPlan() (func(string) error, func(string) (string, bool, error), error) {
	for _, p := range []string{e.Command, e.StateDir, e.CodexHome} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return nil, nil, fmt.Errorf("the command, state directory and Codex home must be clean absolute paths")
		}
	}
	note := ""
	if e.Preapproval != nil && e.Preapproval.Set {
		e = e.chosen(Installed{})
	} else if e.Preapproval != nil {
		note = "\nThis block pre-approves no tool, since what is installed now is not known; " + integration.PreapprovalCommands(Name) + "."
	}
	refuse := func(why string) error {
		return fmt.Errorf("%s: %s; nothing was changed. To connect Codex by hand, add:\n\n%s%s", ConfigPath(e.CodexHome), why, e.Block(), note)
	}
	return refuse, func(content string) (string, bool, error) {
		got, sp, err := inspect(content, e)
		e := e.chosen(got)
		switch {
		case err != nil:
			return "", false, refuse(err.Error())
		case got.State == "foreign":
			return "", false, refuse("it already defines an mcp_servers." + ServerName + " server that integrate did not write; remove it first")
		}
		block := e.Block()
		var next string
		switch {
		case got.Current:
			next = content
		case sp != nil:
			// What others wrote inside the old block stays, after the new one.
			next = content[:sp.blockStart] + block + sp.foreign(content) + content[sp.end:]
		case content == "":
			next = block
		default:
			next = content + "\n" + block
		}
		if check, _, err := inspect(next, e); err != nil || !check.Current {
			return "", false, refuse(fmt.Sprintf("the edited config would not hold exactly one current entry (%v)", err))
		}
		if e.AppsOff != nil {
			e.DisableApps = unsetApps(next, e.DisableApps)
			*e.AppsOff = e.DisableApps
		}
		next, err = disableRecordedApps(next, e.DisableApps)
		if err != nil {
			return "", false, refuse(err.Error())
		}
		if next, _, err = excludeEnv(next, e.ExcludeEnv); err != nil {
			return "", false, refuse(err.Error() + ". " + ExcludeHelp(e.ExcludeEnv))
		}
		return next, next != content, nil
	}, nil
}

// Uninstall removes the managed entry and the newline integrate added before
// it, restoring the file's other bytes exactly; a file left empty is removed.
// A cuejack server integrate did not write is refused.
func Uninstall(codexHome string) (changed bool, err error) {
	refuse := func(why string) error {
		return fmt.Errorf("%s: %s; nothing was changed", ConfigPath(codexHome), why)
	}
	return edit(codexHome, refuse, func(content string) (string, bool, error) {
		got, sp, err := inspect(content, Entry{})
		switch {
		case err != nil:
			return "", false, refuse(err.Error())
		case got.State == "foreign":
			return "", false, refuse("its mcp_servers." + ServerName + " server was not written by integrate; remove it by hand")
		case sp == nil:
			return "", false, nil
		case len(got.Custom) > 0:
			return "", false, refuse(fmt.Sprintf("remove your own tables of the %s server first (%s); without the entry, Codex would read a server with no command",
				ServerName, strings.Join(got.Custom, "; ")))
		}
		// The newline integrate added before the block goes with it, unless
		// the text kept after it would then join the line before.
		start, after := sp.start, sp.foreign(content)+content[sp.end:]
		if start > 0 && content[start-1] != '\n' && after != "" && after[0] != '\n' && after[0] != '\r' {
			start = sp.blockStart
		}
		next := content[:start] + after
		if _, err := scanTOML(next); err != nil {
			return "", false, refuse(fmt.Sprintf("the scanner could not locate definitions after removing the entry (%v)", err))
		}
		return next, true, nil
	})
}

// snapshot is one read of config.toml: where it lives (through a symlink),
// its bytes and the identity they were read from.
type snapshot struct {
	target  string
	exists  bool
	content string
	mode    os.FileMode
	dev     uint64
	ino     uint64
	size    int64
	mtime   time.Time
	sum     [32]byte
}

// same reports whether nothing about the file changed between two reads.
func (s snapshot) same(o snapshot) bool {
	return s.target == o.target && s.exists == o.exists && s.dev == o.dev && s.ino == o.ino &&
		s.size == o.size && s.mtime.Equal(o.mtime) && s.sum == o.sum && s.mode == o.mode
}

// beforeCommit runs after the new file and backup are prepared, just before
// the last check; tests use it to edit the config concurrently.
var beforeCommit = func() {}

// edit plans a change from a snapshot of the config and commits it only if
// the file is still that snapshot: same file (device and inode), size, mtime,
// mode and content hash. A file that changed meanwhile (Codex saving its
// config, say) is planned once more from its new content; one that changed
// again is refused, so a concurrent save is never overwritten and the backup
// always holds exactly the bytes replaced. Only the final rename itself is
// unguarded: Codex takes no lock Cuejack could share.
func edit(codexHome string, refuse func(string) error, plan func(content string) (next string, changed bool, err error)) (bool, error) {
	snap, err := readConfig(codexHome)
	if err != nil {
		return false, refuse(err.Error())
	}
	for attempt := 0; ; attempt++ {
		next, changed, err := plan(snap.content)
		if err != nil || !changed {
			return false, err
		}
		dir := filepath.Dir(snap.target)
		var staged, backup string
		cleanup := func() {
			for _, f := range []string{staged, backup} {
				if f != "" {
					os.Remove(f)
				}
			}
		}
		if next != "" {
			if staged, err = stage(dir, next, snap.mode); err != nil {
				cleanup()
				return false, err
			}
		}
		if snap.exists && !exists(snap.backupPath()) {
			if backup, err = stage(dir, snap.content, 0o600); err != nil {
				cleanup()
				return false, fmt.Errorf("writing the backup: %w", err)
			}
		}
		beforeCommit()
		now, err := readConfig(codexHome)
		if err != nil {
			cleanup()
			return false, refuse(err.Error())
		}
		if !now.same(snap) {
			cleanup()
			if attempt == 1 {
				return false, refuse("config.toml changed while integrate was editing it, twice; retry when Codex is not saving its config")
			}
			snap = now
			continue
		}
		return true, commit(snap, staged, backup, cleanup)
	}
}

// backupPath is the copy of the config from before the first integrate
// change, beside the file a link resolves to.
func (s snapshot) backupPath() string { return s.target + ".cuejack-backup" }

// Backup returns the path of the integrate backup and whether it exists.
func Backup(codexHome string) (path string, ok bool, err error) {
	snap, err := readConfig(codexHome)
	if err != nil {
		return "", false, err
	}
	return snap.backupPath(), exists(snap.backupPath()), nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// commit moves the prepared backup and new file into place. The backup is
// linked, never renamed over one that appeared since: the first backup is
// kept. A config that did not exist is created without replacing one that
// appeared since; an emptied config is removed.
func commit(snap snapshot, staged, backup string, cleanup func()) error {
	defer cleanup()
	if backup != "" {
		if err := os.Link(backup, snap.backupPath()); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("writing the backup: %w", err)
		}
	}
	var err error
	switch {
	case staged == "":
		err = os.Remove(snap.target)
	case !snap.exists:
		// Link fails if a config appeared after the last check.
		if err = os.Link(staged, snap.target); err != nil {
			err = fmt.Errorf("%s appeared while integrate was creating it; nothing was changed, retry: %w", snap.target, err)
		}
	default:
		err = os.Rename(staged, snap.target)
	}
	if err != nil {
		return err
	}
	return atomicfile.SyncDir(filepath.Dir(snap.target))
}

// readConfig reads a CODEX_HOME's config.toml. A symlinked config is read at
// its target, so it is edited in place; a link whose target cannot be
// resolved is an error, never replaced by a regular file. A missing file
// reads as empty.
func readConfig(codexHome string) (snapshot, error) {
	if st, err := os.Stat(codexHome); err != nil || !st.IsDir() {
		return snapshot{}, fmt.Errorf("Codex home %s is not a directory; run codex once or pass --codex-home", codexHome)
	}
	path := ConfigPath(codexHome)
	snap := snapshot{target: path, mode: 0o600}
	link, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return snap, nil
	case err != nil:
		return snapshot{}, err
	case link.Mode()&os.ModeSymlink != 0:
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return snapshot{}, fmt.Errorf("config.toml is a symlink whose target cannot be resolved (%v); fix the link or edit its target", err)
		}
		snap.target = resolved
	}
	// Do not wait for a FIFO writer before the regular-file check below.
	f, err := os.OpenFile(snap.target, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return snapshot{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return snapshot{}, err
	}
	if !st.Mode().IsRegular() {
		return snapshot{}, fmt.Errorf("%s is not a regular file", snap.target)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return snapshot{}, err
	}
	snap.exists, snap.content, snap.mode = true, string(b), st.Mode().Perm()
	snap.size, snap.mtime, snap.sum = st.Size(), st.ModTime(), sha256.Sum256(b)
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		snap.dev, snap.ino = uint64(sys.Dev), uint64(sys.Ino)
	}
	return snap, nil
}

// stage writes content to a synced temporary file in dir and returns its path.
func stage(dir, content string, mode os.FileMode) (string, error) {
	f, err := os.CreateTemp(dir, ".cuejack-")
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(content)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
