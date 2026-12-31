package harness

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// The owner's leave-out list (owner setting hostedLeaveOut,
// docs/modules/harness-leave-out.md): the plugins and MCP servers of the
// owner's own harness configuration that hosted sessions of one harness do
// not load. A hosted session loads everything else the owner has; Cuejack
// never takes a capability the owner did not name.
// Entries are the harness's own names. The core stores the list opaque per
// provider; the provider's plugin checks and applies it.

// LeaveOut is one harness's list: plugin ids and MCP server names, as the
// harness names them.
type LeaveOut struct {
	Plugins    []string `json:"plugins,omitempty"`
	MCPServers []string `json:"mcpServers,omitempty"`
}

// LeavesOut is a hosted plugin that leaves the listed plugins and MCP
// servers out of its sessions.
type LeavesOut interface {
	// CheckLeaveOut refuses an entry that names what Cuejack itself needs
	// (the executor bridge). A name the owner's configuration does not
	// have is no error: the owner's list is global, and each start
	// decides per entry (ResolveLeaveOut).
	CheckLeaveOut(LeaveOut) error
	// ResolveLeaveOut splits l.LeaveOut, the owner's list, into the
	// entries this adapter start applies and those it cannot, each with
	// its reason. It decides from the names alone: it reads no file of the
	// harness, whose process reads its config later. It never fails the
	// start; an entry that is not safe for every config is not applied.
	ResolveLeaveOut(l Launch) LeftOut
}

// LeftOut is what one adapter start did with the owner's list: the
// entries it applied and those it did not.
type LeftOut struct {
	Applied    LeaveOut     `json:"applied"`
	NotApplied []NotApplied `json:"notApplied,omitempty"`
}

// NotApplied is one entry of the owner's list that an adapter start did
// not apply, and why.
type NotApplied struct {
	Kind   string `json:"kind"` // EntryPlugin or EntryMCPServer
	Name   string `json:"name"`
	Reason string `json:"reason"` // CannotLeaveOut or NotAddressable
}

// Entry kinds and the reasons an entry is not applied.
const (
	EntryPlugin    = "plugin"
	EntryMCPServer = "mcpServer"
	// CannotLeaveOut: the harness cannot leave out one entry of this kind
	// safely; the owner turns it off in the harness's own config.
	CannotLeaveOut = "cannotLeaveOut"
	// NotAddressable: the harness's override form cannot name this entry.
	NotAddressable = "notAddressable"
)

// Text is the entry and its reason in one short line, such as "MCP server
// ghost: the harness cannot leave out one server. Turn it off in its
// config".
func (n NotApplied) Text() string {
	kind := "plugin "
	if n.Kind == EntryMCPServer {
		kind = "MCP server "
	}
	why := n.Reason
	switch n.Reason {
	case CannotLeaveOut:
		why = "the harness cannot leave out one server. Turn it off in its config"
	case NotAddressable:
		why = "the harness cannot address this name"
	}
	return kind + n.Name + ": " + why
}

// AllApplied is the LeftOut of a plugin that applies every entry.
func AllApplied(l LeaveOut) LeftOut { return LeftOut{Applied: l.Sorted()} }

// Bounds of a list.
const (
	MaxLeaveOutEntries = 64
	maxLeaveOutName    = 200
)

// Empty reports whether the list names nothing.
func (l LeaveOut) Empty() bool { return len(l.Plugins) == 0 && len(l.MCPServers) == 0 }

// Check is the harness-neutral part of a list's check: bounds, names of 1
// to 200 bytes without spaces or control characters, no repeats.
func (l LeaveOut) Check() error {
	if len(l.Plugins)+len(l.MCPServers) > MaxLeaveOutEntries {
		return fmt.Errorf("the list takes at most %d entries", MaxLeaveOutEntries)
	}
	for _, kind := range []struct {
		what  string
		names []string
	}{{"plugin", l.Plugins}, {"MCP server", l.MCPServers}} {
		seen := map[string]bool{}
		for _, n := range kind.names {
			if n == "" || len(n) > maxLeaveOutName || strings.ContainsFunc(n, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
				return fmt.Errorf("%s name %q must be 1 to %d bytes without spaces or control characters", kind.what, n, maxLeaveOutName)
			}
			if seen[n] {
				return fmt.Errorf("%s %q is in the list twice", kind.what, n)
			}
			seen[n] = true
		}
	}
	return nil
}

// Sorted returns the list with each kind sorted, so equal lists encode
// alike.
func (l LeaveOut) Sorted() LeaveOut {
	out := LeaveOut{Plugins: slices.Clone(l.Plugins), MCPServers: slices.Clone(l.MCPServers)}
	slices.Sort(out.Plugins)
	slices.Sort(out.MCPServers)
	return out
}

// Entries names each entry as "plugin ID" or "MCP server NAME", plugins
// first.
func (l LeaveOut) Entries() []string {
	out := make([]string, 0, len(l.Plugins)+len(l.MCPServers))
	for _, p := range l.Plugins {
		out = append(out, "plugin "+p)
	}
	for _, s := range l.MCPServers {
		out = append(out, "MCP server "+s)
	}
	return out
}

// Line is what the executor reads in a session that left entries out;
// "" for an empty list.
func (l LeaveOut) Line() string {
	if l.Empty() {
		return ""
	}
	return "Not loaded in this session: " + strings.Join(l.Entries(), ", ") + " (owner setting)."
}

// LeavesOutFor returns the provider's leave-out capability, if its plugin
// has one.
func (r *Registry) LeavesOutFor(provider string) (LeavesOut, bool) {
	h, ok := r.Hosted(provider)
	if !ok {
		return nil, false
	}
	l, ok := h.(LeavesOut)
	return l, ok
}
