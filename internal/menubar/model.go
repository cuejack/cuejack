// Package menubar holds the popover's model around the owner's view
// (internal/ownerview) and validates menu bar actions.
// It owns no ledger or configuration and has no dependency on AppKit.
package menubar

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
)

// ServiceSnapshot is read from the service manager, not inferred from daemon reachability.
type ServiceSnapshot struct {
	Summary string
	Daemon  JobState
	MenuBar JobState
}
type JobState struct {
	Installed bool
	Current   bool
	Running   bool
}
type ServiceControls struct {
	Install bool `json:"install"`
	Start   bool `json:"start"`
}

func (s ServiceSnapshot) Controls() ServiceControls {
	return ServiceControls{
		Install: !s.Daemon.Installed || !s.Daemon.Current || !s.MenuBar.Installed || !s.MenuBar.Current,
		// The existing Start action starts the daemon, not the separate menu bar job.
		Start: s.Daemon.Installed && !s.Daemon.Running,
	}
}

type Model struct {
	Reading      bool                  `json:"reading"`
	Stale        bool                  `json:"stale"`
	LastRead     string                `json:"lastRead,omitempty"`
	Loading      bool                  `json:"loading"`
	Conversation *service.Conversation `json:"conversation,omitempty"`
	// StatusRead marks a model shaped from a status that was read; a
	// failed read has none, so the page keeps its machine selection
	// through it.
	StatusRead bool             `json:"statusRead,omitempty"`
	Status     service.Status   `json:"status"`
	Needs      []ownerview.Need `json:"needs"`
	// Questions are the form questions with a card, each in its one state.
	Questions []QuestionCard `json:"questions,omitempty"`
	Agents    int            `json:"agents"`
	Icon      string         `json:"icon"`
	// ExecutorsWorking counts the working executors of this Mac and of
	// each fresh paired Mac: the menu bar mark's star turns while it is
	// above zero.
	ExecutorsWorking int `json:"executorsWorking,omitempty"`
	// NeedCount is this Mac's counted needs: its Needs and its waiting
	// connections, the needs its popover shows. The per-source NeedCount
	// fields are the shared contract: the header sums the selected
	// sources in the page, the icon sums all sources (iconNeeds).
	NeedCount int `json:"needCount"`
	// NeedsFresh: a need the icon counts (all machines) comes from a fresh
	// source (this Mac's read, or a paired Mac fresh by its actual read);
	// the mark's need hops only then.
	NeedsFresh bool `json:"-"`
	// Counted are the needs the icon counts, in Home's order: the number on
	// the island's ear, whose click opens the popover at the first.
	Counted []NeedRef `json:"counted,omitempty"`
	// working: an agent of this read works (the icon's working state
	// before needs).
	working bool
	// approvals are this read's approvals, those that wait and then those
	// that ended lately: the status item's plays.
	approvals []approvalNow
	// asks are this read's questions and tasks with an unknown end, for the
	// island.
	asks []NeedFact
	// readAt is when the status was read (this process's monotonic clock):
	// a model published again with the same status keeps it.
	readAt time.Time
	Online bool `json:"online"`
	// ReadFault is why the last status read failed while the daemon still
	// answers: FaultSlow, FaultFailed, or FaultOlderDaemon or
	// FaultNewerDaemon for a daemon of another build; empty after a good
	// read and while the daemon is stopped (Online false).
	ReadFault string `json:"readFault,omitempty"`
	// Unread names the parts (Part*) whose last read failed; each keeps
	// its last values.
	Unread   []string         `json:"unread,omitempty"`
	Settings service.Settings `json:"settings"`
	// SettingsRead marks Settings as a good read, now or before; a
	// failed read keeps the last good one.
	SettingsRead    bool             `json:"settingsRead,omitempty"`
	Version         string           `json:"version"`
	Service         string           `json:"service"`
	ServiceControls *ServiceControls `json:"serviceControls,omitempty"`
	Setup           service.Setup    `json:"setup"`
	// Start is the first-start page, else nil.
	Start        *StartView             `json:"start,omitempty"`
	Detail       any                    `json:"detail,omitempty"`
	Presentation ownerview.Presentation `json:"presentation"`
	// NoPhoneApp: this build has no phone app (service.PhoneApp), so the page
	// offers none. A page without the member offers it.
	NoPhoneApp bool `json:"noPhoneApp,omitempty"`
	// DirectAddress is the owner web listener as a paired phone's app
	// reaches it, from the settings; "" when it is not configured.
	DirectAddress string `json:"directAddress,omitempty"`
	// MCP is the Settings section of client configurations; it is fixed
	// for the menu bar's lifetime.
	MCP MCPSection `json:"mcp"`
	// Pairing is the pairing code the owner made here, until it expires
	// or the owner closes it.
	Pairing *PairingView `json:"pairing,omitempty"`
	// PairingError is why the last request made no code.
	PairingError string `json:"pairingError,omitempty"`
	// Invitation is the table invitation the owner made here, until it
	// expires or the owner closes it.
	Invitation *InvitationView `json:"invitation,omitempty"`
	// Machines are the paired machines, one row each in the machine
	// filter; Host is in this machine's row title and Here
	// is its display name.
	Machines []MachinePresentation `json:"machines,omitempty"`
	Host     string                `json:"host,omitempty"`
	Here     string                `json:"here,omitempty"`
	// Grants are this Mac's connected agents.
	Grants  []GrantPresentation  `json:"grants,omitempty"`
	Devices []DevicePresentation `json:"devices,omitempty"`
	// Kept is the kept worktree whose detail is open, from one owner read
	// when it opened.
	Kept *KeptView `json:"kept,omitempty"`
	// Finished is the open line of an orchestrator's finished workspaces.
	Finished *FinishedView `json:"finished,omitempty"`
	// Tokens is the Tokens card and page of the Usage tab, nil until the
	// page asked for it.
	Tokens *TokensView `json:"tokens,omitempty"`
	// Limits is the limit cards of the Usage tab, nil until the tab asked.
	Limits *LimitsView `json:"limits,omitempty"`
	// Macs is Settings › Macs and phones, empty without a pairing; Conflicts are
	// the settings that sync changed.
	Macs      []MacPresentation `json:"macs,omitempty"`
	Conflicts []SyncConflict    `json:"conflicts,omitempty"`
}

// DevicePresentation is the paired device identity, without channel keys.
type DevicePresentation struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
}

// MachinePresentation is one paired machine as the filter and the merged list
// show it: its line, its needs and, with a view, its tree through the one
// presentation path. Its rows are read-only.
type MachinePresentation struct {
	// Name is the display name.
	Name      string `json:"name"`
	MachineID string `json:"machineId"`
	Reachable bool   `json:"reachable,omitempty"`
	Reading   bool   `json:"reading,omitempty"`
	// Agents counts its live agents, as the header counts this machine's.
	Agents int `json:"agents,omitempty"`
	// Line is the filter row's second line: "N agents · updated N s
	// ago", "last seen T", "connecting" or "no view".
	Line string `json:"line"`
	// Stale marks the last view of an unreachable machine: shown muted.
	Stale bool `json:"stale,omitempty"`
	// Needs are the view's owner needs, listed without
	// actions; their count is the filter row's badge.
	Needs []ownerview.Need        `json:"needs,omitempty"`
	Tree  *ownerview.Presentation `json:"tree,omitempty"`
	// Complete is the view's Status.Complete: nothing was left out of
	// the tree, on that machine or by the fit of its view.
	Complete bool `json:"complete,omitempty"`
	// DoneToday is the view's done count of its own day.
	DoneToday int `json:"doneToday,omitempty"`
	// NeedCount is the machine's counted needs: its Needs, the lines the
	// popover shows.
	NeedCount int `json:"needCount"`
	// working and executors are the view's working agents and executors,
	// for the menu bar icon.
	working   bool
	executors int
	// approvals are the view's, as Model.approvals.
	approvals []approvalNow
	asks      []NeedFact
	// live is the actual read's reachability. Reachable is for showing:
	// a gap's grace (machineMute) keeps it true; motion never uses it.
	live bool
	// pairing is the pairing whose reads these are: motion's source.
	pairing string
	// reads counts its answers (service.MachineView.Reads).
	reads int64
}

// fresh reports whether the machine's view is current evidence: the
// actual read reached it, not the muted last view, with a tree. The
// display grace does not count.
func (mp MachinePresentation) fresh() bool {
	return mp.live && !mp.Stale && mp.Tree != nil
}

// NeedRef names one counted need: its Mac (Source, a paired machine's id; ""
// is this Mac), its kind (attention's) and its id there.
type NeedRef struct {
	Source string `json:"source,omitempty"`
	Kind   string `json:"kind"`
	ID     string `json:"id"`
}

// iconNeeds is the icon's needs, as Home orders them: this Mac's needs and
// then its waiting connections (together its NeedCount), then each paired
// machine's (the popover's machine filter is a view of the list, not the Mac's
// state). fresh: a counted need comes from this Mac or from a fresh paired
// machine.
func iconNeeds(m Model) (all []NeedRef, fresh bool) {
	for _, n := range m.Needs {
		all = append(all, NeedRef{Kind: n.Kind, ID: n.ID})
	}
	for _, c := range m.Status.Connections {
		all = append(all, NeedRef{Kind: attention.Connection, ID: c.Code})
	}
	fresh = len(all) > 0
	for _, mp := range m.Machines {
		for _, n := range mp.Needs {
			all = append(all, NeedRef{Source: mp.MachineID, Kind: n.Kind, ID: n.ID})
			fresh = fresh || mp.fresh()
		}
	}
	return all, fresh
}

// PairingView is one pairing code as the menu bar shows it: the code, the
// pairing text for the iOS app and its QR code as rows of modules ("1" dark),
// without the quiet zone; no QR when the text does not fit one.
type PairingView struct {
	Code      string   `json:"code"`
	ExpiresAt string   `json:"expiresAt"`
	Text      string   `json:"text"`
	QR        []string `json:"qr,omitempty"`
	// Relay is the host of the relay that the code names; "" without one.
	Relay string `json:"relay,omitempty"`
}

// InvitationView is a table invitation as the menu bar shows it: its table,
// the code and its QR code, as PairingView.
type InvitationView struct {
	TableID   string   `json:"tableId"`
	Table     string   `json:"table"`
	Code      string   `json:"code"`
	ExpiresAt string   `json:"expiresAt"`
	QR        []string `json:"qr,omitempty"`
}

// MCPSection is what `cuejack integrate mcp --print` prints, for Settings.
type MCPSection struct {
	Note    string             `json:"note"`
	Clients []mcp.ClientConfig `json:"clients"`
	// Command is how a terminal runs this cuejack, also without a link on PATH.
	Command string `json:"command,omitempty"`
}

// DirectAddress is the owner web listener through the first HTTPS host that a
// phone can reach, as a pairing text names it: "" while the listener is off or
// has no such host.
func DirectAddress(s service.Settings) string {
	routes, _ := federation.Routes(s.OwnerWebHosts)
	if s.OwnerWebPort <= 0 || len(routes) == 0 {
		return ""
	}
	return strings.TrimPrefix(routes[0], "wss://")
}

// Shape is the model of a good read of the status s; the harnesses are named
// by plugins.
func Shape(plugins *harness.Registry, s service.Status) Model {
	return shapeAt(plugins, s, time.Now())
}

// The grace of a paired machine's gap, as the phone's: nothing shows for
// machineGrace, then the machine's spinner; its last view is muted only from
// machineMute.
const (
	machineGrace = 2 * time.Second
	machineMute  = 30 * time.Second
)

// shapeMachines presents the status's paired machines, named by the settings'
// display names (self is this machine's id), and leaves their raw views out
// of the model's status: the page reads only the presentation.
func shapeMachines(plugins *harness.Registry, m *Model, self string, now time.Time) {
	names := m.Settings.MachineNames
	// This Mac's name also without a pairing; Host is its default.
	m.Machines, m.Host = nil, service.HostName()
	m.Here = service.DisplayName(names, self, m.Host)
	if len(m.Status.Machines) == 0 {
		return
	}
	machines := append([]service.MachineView(nil), m.Status.Machines...)
	for i, v := range machines {
		mp := MachinePresentation{Name: service.DisplayName(names, v.MachineID, v.Name), MachineID: v.MachineID, Reachable: v.Reachable, Reading: v.Reconnecting, live: v.Reachable, pairing: v.PairingID, reads: v.Reads}
		// A short gap after an answer keeps the machine as it was.
		if !v.Reachable && v.ObservedAt != "" {
			if since, err := time.Parse(time.RFC3339Nano, v.UnreachableSince); err == nil && now.Sub(since) < machineMute {
				v.Reachable = true
				mp.Reachable, mp.Reading = true, now.Sub(since) >= machineGrace
			}
		}
		switch {
		// Only an answer is a sighting: a failed first read sets
		// UnreachableSince without one.
		case !v.Reachable && v.ObservedAt != "":
			mp.Line, mp.Stale = "last seen "+sinceLabel(v.ObservedAt, now), v.View != nil
		case !v.Reachable && v.Reconnecting && v.ObservedAt == "":
			mp.Line = "connecting"
		case !v.Reachable && v.UnreachableSince != "":
			mp.Line = "No read yet"
		case !v.Reachable:
			mp.Line = "connecting"
		case v.View == nil:
			mp.Line = "no view"
		}
		if v.View != nil {
			view := *v.View
			// A view never carries another.
			view.Machines = nil
			shaped := shapeFrom(plugins, view, mp.live, now)
			mp.Tree, mp.Needs, mp.Agents, mp.DoneToday, mp.Complete = &shaped.Presentation, shaped.Needs, shaped.Agents, view.DoneToday, view.Complete
			mp.working, mp.executors, mp.approvals, mp.NeedCount = shaped.working, shaped.ExecutorsWorking, shaped.approvals, len(shaped.Needs)
			mp.asks = shaped.asks
			if v.Reachable {
				mp.Line = ownerview.Plural(shaped.Agents, "agent")
				if v.UpdatedSecondsAgo != nil {
					mp.Line += fmt.Sprintf(" · updated %d s ago", *v.UpdatedSecondsAgo)
				}
			}
		}
		machines[i].View = nil
		m.Machines = append(m.Machines, mp)
		// The fresh paired machines' working agents turn the icon's star.
		if mp.fresh() {
			m.ExecutorsWorking += mp.executors
		}
	}
	m.Status.Machines = machines
	// The icon's needs are the header's count over all machines.
	m.countNeeds()
}

// Shown is what the page shows of m, to tell whether a read changed it: without
// the instants and ages that move at each read. The status is in it by its
// revision, which leaves them out too, and its run, which the setup is of.
func (m Model) Shown() string {
	m.LastRead, m.Status = "", service.Status{Revision: m.Status.Revision, Run: m.Status.Run}
	m.Machines = slices.Clone(m.Machines)
	for i := range m.Machines {
		if m.Machines[i].Reachable {
			m.Machines[i].Line = "" // its agents, and "updated N s ago"
		}
	}
	if page, ok := m.Detail.(TaskPage); ok {
		page.ReadAt = ""
		m.Detail = page
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// countNeeds sets the counts of the needs and the icon, from every source.
func (m *Model) countNeeds() {
	m.NeedCount = len(m.Needs) + len(m.Status.Connections)
	m.Counted, m.NeedsFresh = iconNeeds(*m)
	switch {
	case len(m.Counted) > 0:
		m.Icon = "needs-you"
	case m.working || slices.ContainsFunc(m.Machines, func(mp MachinePresentation) bool { return mp.fresh() && mp.working }):
		m.Icon = "working"
	default:
		m.Icon = "idle"
	}
}

// needOver takes a need of this Mac whose answer is recorded out of the needs,
// whatever the last status said: the next good status no longer has it, and
// one that fails keeps these. The slices are shared with published models.
func (m *Model) needOver(kind, id string) {
	m.Needs = slices.DeleteFunc(slices.Clone(m.Needs), func(n ownerview.Need) bool { return n.Kind == kind && n.ID == id })
	if kind == attention.Connection {
		m.Status.Connections = slices.DeleteFunc(slices.Clone(m.Status.Connections), func(c service.Connection) bool { return c.Code == id })
	}
	m.countNeeds()
}

// sinceLabel is a past instant as local clock time, with the date when
// it is not today; an invalid time stays as given.
func sinceLabel(raw string, now time.Time) string {
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return raw
	}
	at = at.In(now.Location())
	if y, m, d := at.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return at.Format("15:04")
	}
	return at.Format("Jan 2 15:04")
}

func shapeAt(plugins *harness.Registry, s service.Status, now time.Time) Model {
	return shapeFrom(plugins, s, true, now)
}

// shapeFrom is shapeAt of a status whose machine answers now, or not (live).
func shapeFrom(plugins *harness.Registry, s service.Status, live bool, now time.Time) Model {
	v := ownerview.ShapeAt(plugins, s, live, now)
	m := Model{Status: v.Status, StatusRead: true, Online: true, Needs: v.Needs, Agents: v.Agents, ExecutorsWorking: v.ExecutorsWorking,
		Presentation: v.Presentation, working: v.Working, approvals: approvalsOf(s), asks: needFacts(v.Selected, s.Questions), readAt: now}
	m.countNeeds()
	return m
}
