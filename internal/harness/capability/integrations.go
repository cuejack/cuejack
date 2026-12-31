package capability

import (
	"fmt"
	"regexp"

	"github.com/cuejack/cuejack/internal/harness"
)

// The standard doors: a
// generic ACP agent profile and an MCP connected agent. They need no
// plugin; their declarations are the core's.
const (
	GenericACP = "acp"
	MCPAgent   = "mcp"
)

// Integration is one column of the map: a plugin and one surface of its
// harness, or a standard door.
type Integration struct {
	// ID is "<plugin>/<surface>", or a standard door's name.
	ID string
	// Plugin is the plugin's name; "" for a standard door.
	Plugin  string
	Side    Side
	Title   string
	Desktop bool
	// Command and CheckedWith anchor an attached surface's version, or a hosted
	// harness that is its own adapter; another hosted integration's anchor is
	// the adapter set's harnesses.json.
	Command     string
	CheckedWith string
	// Simple marks an attached integration of the simple level (harness.Surface).
	Simple bool
	// Own marks a hosted harness that is its own adapter.
	Own bool
	// Records are the dated records that list cells of the integration,
	// newest first; only Confirm fills them.
	Records []RecordRef
	// Declared holds every capability of the integration's side; after
	// Confirm, a declared cell carries its newest record or is unknown.
	Declared map[harness.CapabilityID]Declaration
}

// Has reports whether the integration declares the capability, at least
// in part.
func (i Integration) Has(id harness.CapabilityID) bool { return i.Declared[id].Declares() }

var (
	surfaceName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	versionText = regexp.MustCompile(`^\d+(\.\d+)+([-+][0-9A-Za-z.-]+)?$`)
)

// Integrations computes every integration of the registry, in its order, then
// the standard doors; attached ones first, then hosted. Every attached plugin
// and every channel declares its surfaces. An error is a declaration the table
// refuses: the map generator and make check fail on it; at run time it is
// shown, never fatal.
func Integrations(r *harness.Registry) ([]Integration, error) {
	var attached, hosted []Integration
	for _, p := range r.Plugins() {
		title := p.Name()
		if t, ok := p.(harness.Titled); ok {
			title = t.Title()
		}
		if _, ok := p.(harness.Hosted); ok {
			i := Integration{ID: p.Name() + "/hosted", Plugin: p.Name(), Side: Hosted,
				Title: title + " (hosted)", Declared: Declared(Hosted, p, harness.Surface{})}
			if o, ok := p.(harness.OwnAdapter); ok {
				// Its own version anchor, not the set's.
				a := o.Anchor()
				if err := checkVersion(a.CheckedWith); err != nil {
					return nil, fmt.Errorf("plugin %s: hosted: %w", p.Name(), err)
				}
				i.Command, i.CheckedWith, i.Own = a.Command, a.CheckedWith, true
			}
			hosted = append(hosted, i)
		}
		_, isAttached := p.(harness.Attached)
		_, isChannel := p.(harness.Channel)
		if !isAttached && !isChannel {
			continue
		}
		sp, ok := p.(harness.Surfaced)
		if !ok || len(sp.Surfaces()) == 0 {
			return nil, fmt.Errorf("plugin %s is attached but declares no surface", p.Name())
		}
		seen := map[string]bool{}
		for _, s := range sp.Surfaces() {
			if !surfaceName.MatchString(s.Name) || seen[s.Name] || s.Title == "" {
				return nil, fmt.Errorf("plugin %s: surface %q has a bad or repeated name or no title", p.Name(), s.Name)
			}
			seen[s.Name] = true
			if err := checkVersion(s.CheckedWith); err != nil {
				return nil, fmt.Errorf("plugin %s: surface %s: %w", p.Name(), s.Name, err)
			}
			d, err := declareSurface(p, s)
			if err != nil {
				return nil, fmt.Errorf("plugin %s: surface %s: %w", p.Name(), s.Name, err)
			}
			attached = append(attached, Integration{ID: p.Name() + "/" + s.Name, Plugin: p.Name(), Side: Attached,
				Title: s.Title, Desktop: s.Desktop, Simple: s.Simple, Command: s.Command, CheckedWith: s.CheckedWith, Declared: d})
		}
	}
	attached = append(attached, Integration{ID: MCPAgent, Side: Attached, Title: "MCP connected agent",
		Declared: Declared(Attached, nil, harness.Surface{})})
	hosted = append(hosted, Integration{ID: GenericACP, Side: Hosted, Title: "Generic ACP agent",
		Declared: Declared(Hosted, nil, harness.Surface{})})
	out := append(attached, hosted...)
	for _, i := range out {
		for _, c := range Table {
			if c.Side == i.Side && c.Core && !i.Has(c.ID) {
				return nil, fmt.Errorf("%s does not declare core capability %s %s", i.ID, c.ID, c.Name)
			}
			if c.Side == i.Side && i.kindCore(c) && !i.Has(c.ID) {
				return nil, fmt.Errorf("%s does not declare capability %s %s, core of a %s integration", i.ID, c.ID, c.Name, i.kind())
			}
		}
	}
	return out, nil
}

// kindCore reports whether c is in the core of the integration's kind: a
// plugin's CLI integration (one with a CLI command) or desktop integration. A
// channel, the standard doors and the simple level have no kind.
func (i Integration) kindCore(c Capability) bool {
	switch i.kind() {
	case "desktop":
		return c.Desktop
	case "CLI":
		return c.CLI
	}
	return false
}

func (i Integration) kind() string {
	switch {
	case i.Plugin == "" || i.Side != Attached || i.Simple:
		return ""
	case i.Desktop:
		return "desktop"
	case i.Command != "":
		return "CLI"
	}
	return ""
}

// checkVersion refuses a checkedWith that is not a version; that a record lists
// the integration's cells is Confirm's check, made where the records are read.
func checkVersion(v string) error {
	if v != "" && !versionText.MatchString(v) {
		return fmt.Errorf("checkedWith %q is not a version", v)
	}
	return nil
}

// Declared computes what a plugin declares of each capability of a side
// from its interfaces and flags. A nil plugin is the side's standard door.
func Declared(side Side, p harness.Plugin, s harness.Surface) map[harness.CapabilityID]Declaration {
	sub := subject{plugin: p, surface: s}
	out := map[harness.CapabilityID]Declaration{}
	for _, c := range Table {
		if c.Side == side {
			out[c.ID] = c.declare(sub)
		}
	}
	return out
}

// declareSurface applies a surface's claims to its plugin's declarations.
// A supported claim declares a session-level capability (Capability.
// Session) the plugin's interfaces cannot show; a partial or absent claim
// narrows a capability the surface would otherwise have. Whether a record
// shows a cell is the records' to say (Confirm), never a claim's.
func declareSurface(p harness.Plugin, s harness.Surface) (map[harness.CapabilityID]Declaration, error) {
	d := Declared(Attached, p, s)
	seen := map[harness.CapabilityID]bool{}
	for _, cl := range s.Claims {
		c, ok := Get(cl.ID)
		switch {
		case !ok || c.Side != Attached:
			return nil, fmt.Errorf("claim %s names no attached capability", cl.ID)
		case seen[cl.ID]:
			return nil, fmt.Errorf("claim %s is repeated", cl.ID)
		case cl.Level == harness.Supported && !c.Session:
			return nil, fmt.Errorf("claim %s supported: only %s's interfaces declare it", cl.ID, c.Name)
		case cl.Level == harness.Supported && d[cl.ID].Level == harness.Supported:
			return nil, fmt.Errorf("claim %s supported: its interfaces declare it already", cl.ID)
		case cl.Level == harness.Absent && !d[cl.ID].Declares():
			return nil, fmt.Errorf("claim %s absent: the surface does not have it", cl.ID)
		case cl.Level == harness.Partial && !d[cl.ID].Declares() && !c.Session:
			return nil, fmt.Errorf("claim %s partial: only %s's interfaces declare it", cl.ID, c.Name)
		case cl.Level != harness.Supported && cl.Level != harness.Partial && cl.Level != harness.Absent:
			return nil, fmt.Errorf("claim %s has level %q; a cell no record lists is unknown by itself", cl.ID, cl.Level)
		case cl.Level != harness.Supported && cl.Note == "":
			return nil, fmt.Errorf("claim %s %s says no why", cl.ID, cl.Level)
		}
		seen[cl.ID] = true
		via := "claim"
		if d[cl.ID].Declares() && cl.Level != harness.Supported {
			via = d[cl.ID].Via
		}
		d[cl.ID] = Declaration{Level: cl.Level, Via: via, Note: cl.Note}
	}
	return d, nil
}
