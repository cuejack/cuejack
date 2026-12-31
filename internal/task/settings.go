package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/harness"
)

// Settings are daemon-owned admission controls. They hold new turns back; they
// never stop a running turn, and controls (cancel, decisions, resolution,
// close) are still relayed while they hold.
type Settings struct {
	// PriceRefresh controls daily public reference-price checks. Nil is true. Read at start.
	PriceRefresh *bool `json:"priceRefresh,omitempty"`
	Revision     int64 `json:"revision"`
	// Profiles overrides per-profile enablement; a missing profile is enabled.
	Profiles map[string]bool `json:"profiles"`
	// Originators overrides push delivery per originator plugin (by name, such
	// as "codex"); a missing plugin delivers. Pull reads are never held.
	Originators map[string]bool `json:"originators"`
	// NestedDelegation lets a Cuejack executor session use the originator
	// tools. Off by default: the originator MCP server refuses every tool
	// inside an executor session.
	NestedDelegation bool `json:"nestedDelegation"`
	// KeepExecutorSessions keeps an executor's harness session when its
	// context closes; off (the default) deletes it, unless the profile or the
	// delegation says otherwise.
	KeepExecutorSessions bool `json:"keepExecutorSessions,omitempty"`
	// ExecutorSleepAfter is how many minutes an idle executor with nothing
	// owed keeps its adapter running before it sleeps; nil is
	// DefaultExecutorSleepAfter and 0 is off.
	ExecutorSleepAfter *int `json:"executorSleepAfter,omitempty"`
	// ActivityRetentionDays is how many days a closed context keeps its
	// activity lines after it closed; nil is DefaultActivityRetentionDays and
	// 0 keeps them forever.
	ActivityRetentionDays *int `json:"activityRetentionDays,omitempty"`
	// KeepAwake is KeepAwakeOnPower ("" is it too) or KeepAwakeOff: whether
	// the daemon keeps the Mac awake while it runs on power.
	KeepAwake string `json:"keepAwake,omitempty"`
	// Orbit shows executors as planets around their caller's logo in this
	// Mac's menu bar. Nil is true.
	Orbit *bool `json:"orbit,omitempty"`
	// MenuBarMotion is how this Mac's menu bar icon moves:
	// MenuBarMotionIsland ("" reads as it; a stored "panel" of the removed
	// Panel mode is read as "island"),
	// MenuBarMotionStrip or MenuBarMotionOff.
	MenuBarMotion string `json:"menuBarMotion,omitempty"`
	// DefaultModes is the owner's default mode per provider: what a
	// delegation that names no mode runs in. A missing provider uses its
	// plugin's Cuejack default.
	DefaultModes map[string]string `json:"defaultModes"`
	// HostedLeaveOut is the owner's leave-out list per provider: what
	// hosted sessions of that harness do not load (harness.LeavesOut). The
	// ledger keeps each list opaque; the provider's plugin checks it.
	HostedLeaveOut map[string]json.RawMessage `json:"hostedLeaveOut"`
	// LeaveOutNotApplied is filled by the service for the owner only; the
	// ledger never stores it.
	LeaveOutNotApplied map[string][]harness.NotApplied `json:"-"`
	// RemoteMCPPort is the loopback TCP port of the remote MCP endpoint
	// (remote.md); 0 is off, the default. The daemon reads it when it
	// starts.
	RemoteMCPPort int `json:"remoteMCPPort,omitempty"`
	// OwnerWebPort is the loopback TCP port of the owner web listener
	// (rc.md); 0 is off, the default. OwnerWebHosts are the Host names it
	// accepts besides its loopback authority. The daemon reads both when it
	// starts.
	OwnerWebPort  int      `json:"ownerWebPort,omitempty"`
	OwnerWebHosts []string `json:"ownerWebHosts,omitempty"`
	// RelayURL is the owner's relay: the relay service's base URL; "" is the
	// default, DefaultRelayURL. Read it with Relay. The tables' rooms read it
	// and the rooms of the Mac's phones and paired Macs read it at each use,
	// the ingress when the daemon starts.
	RelayURL string `json:"relayURL,omitempty"`
	// DefaultRelay is the relay setting's default on this Mac: the
	// store's (Store.SetDefaultRelay), DefaultRelayURL unless a test set
	// one. The store fills it at each read; it is never stored.
	DefaultRelay string `json:"-"`
	// CloudIngress turns on the Mac's ingress at the relay of RelayURL: cloud
	// agents then reach the remote MCP endpoint at a public HTTPS URL. The
	// daemon reads it when it starts.
	CloudIngress bool `json:"cloudIngress,omitempty"`
	// MachineNames are the owner's display names of machines by machine id,
	// this machine's own id included: presentation only, never an identity.
	MachineNames map[string]string `json:"machineNames,omitempty"`
}

type SettingsPatch struct {
	PriceRefresh         *bool           `json:"priceRefresh,omitempty"`
	Revision             *int64          `json:"revision"`
	Profiles             map[string]bool `json:"profiles,omitempty"`
	Originators          map[string]bool `json:"originators,omitempty"`
	NestedDelegation     *bool           `json:"nestedDelegation,omitempty"`
	KeepExecutorSessions *bool           `json:"keepExecutorSessions,omitempty"`
	// ExecutorSleepAfter sets the minutes an idle executor keeps its
	// adapter, 0 (off) to MaxExecutorSleepAfter.
	ExecutorSleepAfter *int `json:"executorSleepAfter,omitempty"`
	// ActivityRetentionDays sets the days a closed context keeps its
	// activity, 0 (forever) to MaxActivityRetentionDays.
	ActivityRetentionDays *int `json:"activityRetentionDays,omitempty"`
	// KeepAwake sets KeepAwakeOnPower or KeepAwakeOff.
	KeepAwake *string `json:"keepAwake,omitempty"`
	// Orbit turns the menu bar's orbit on or off.
	Orbit *bool `json:"orbit,omitempty"`
	// MenuBarMotion sets MenuBarMotionStrip, MenuBarMotionIsland or
	// MenuBarMotionOff.
	MenuBarMotion *string `json:"menuBarMotion,omitempty"`
	// DefaultModes sets a provider's default mode; "" removes it.
	DefaultModes map[string]string `json:"defaultModes,omitempty"`
	// HostedLeaveOut sets a provider's leave-out list, a JSON object of at
	// most MaxLeaveOutBytes; the JSON string "" removes it.
	HostedLeaveOut map[string]json.RawMessage `json:"hostedLeaveOut,omitempty"`
	// RemoteMCPPort sets the remote MCP endpoint's port, 1024 to 65535; 0
	// turns it off.
	RemoteMCPPort *int `json:"remoteMCPPort,omitempty"`
	// OwnerWebPort sets the owner web listener's port, 1024 to 65535; 0
	// turns it off.
	OwnerWebPort *int `json:"ownerWebPort,omitempty"`
	// OwnerWebHosts replaces the owner web listener's Host names (an
	// empty list clears them): at most 16, each a lower-case host name
	// with an optional port.
	OwnerWebHosts *[]string `json:"ownerWebHosts,omitempty"`
	// RelayURL sets the owner's relay (RelayURLValid); "" restores the
	// default.
	RelayURL *string `json:"relayURL,omitempty"`
	// CloudIngress turns the Mac's ingress on or off.
	CloudIngress *bool `json:"cloudIngress,omitempty"`
	// MachineNames sets a machine's display name by machine id
	// (DisplayNameValid); "" removes it.
	MachineNames map[string]string `json:"machineNames,omitempty"`
}

// The executor sleep window, in minutes.
const (
	DefaultExecutorSleepAfter = 10
	MaxExecutorSleepAfter     = 7 * 24 * 60
)

// ActivityRetention is the activity retention in days (0 is forever).
func (s Settings) ActivityRetention() int {
	if s.ActivityRetentionDays == nil {
		return DefaultActivityRetentionDays
	}
	return *s.ActivityRetentionDays
}

// The keepAwake setting's values.
const (
	KeepAwakeOnPower = "onPower"
	KeepAwakeOff     = "off"
)

// KeepsAwake reports whether the daemon keeps the Mac awake on power.
func (s Settings) KeepsAwake() bool { return s.KeepAwake != KeepAwakeOff }

// ShowsOrbit reports whether the menu bar draws the orbit, default true.
func (s Settings) ShowsOrbit() bool { return s.Orbit == nil || *s.Orbit }

// Menu bar icon motion: the mark's own motion with the plays in an island
// at the top of the screen (the default), with the item widened to a
// strip, or none.
const (
	MenuBarMotionStrip  = "strip"
	MenuBarMotionIsland = "island"
	MenuBarMotionOff    = "off"
)

// ValidMenuBarMotion reports whether m is a menu bar motion word.
func ValidMenuBarMotion(m string) bool {
	return m == MenuBarMotionStrip || m == MenuBarMotionIsland || m == MenuBarMotionOff
}

// menuBarMotionPanel is the removed Panel mode's word: a stored one reads
// as Island (readSettings).
const menuBarMotionPanel = "panel"

// MenuBarMotionMode is the menu bar icon motion: MenuBarMotionIsland when
// unset.
func (s Settings) MenuBarMotionMode() string {
	switch s.MenuBarMotion {
	case MenuBarMotionStrip, MenuBarMotionOff:
		return s.MenuBarMotion
	}
	return MenuBarMotionIsland
}

// SleepAfter is the executor sleep window in minutes (0 is off).
func (s Settings) SleepAfter() int {
	if s.ExecutorSleepAfter == nil {
		return DefaultExecutorSleepAfter
	}
	return *s.ExecutorSleepAfter
}

// RefreshesPrices reports the machine-local start setting, default true.
func (s Settings) RefreshesPrices() bool { return s.PriceRefresh == nil || *s.PriceRefresh }

// DefaultRelayURL is the relay setting's default value: Cuejack's public
// relay, which the project's owner runs. Its rooms are open to any
// Cuejack. A TestMain may point it at a
// closed port once before any test; a test gives its daemon a local relay with
// Store.SetDefaultRelay (local.Options.DefaultRelay), never by changing this
// variable.
var DefaultRelayURL = "wss://relay.cuejack.dev"

// DefaultRelayOperator runs DefaultRelayURL; the consent page of the agents'
// OAuth names it.
const DefaultRelayOperator = "the Cuejack project"

// Relay is the relay setting's value: RelayURL, or the default when the owner
// set none: DefaultRelay, or DefaultRelayURL for settings that no store
// filled.
func (s Settings) Relay() string {
	if s.RelayURL != "" {
		return s.RelayURL
	}
	if s.DefaultRelay != "" {
		return s.DefaultRelay
	}
	return DefaultRelayURL
}

// SetDefaultRelay sets the relay setting's default for this store's
// reads (Settings.DefaultRelay); "" is DefaultRelayURL. Call it before
// the store is in use.
func (s *Store) SetDefaultRelay(url string) { s.defaultRelay = url }

// RelayURLValid reports whether raw is a relay service's base URL: wss
// with any host, or ws with a loopback host (127.0.0.1, ::1, localhost)
// for development; no credentials, query or fragment; a path that is
// empty or a prefix; at most 512 bytes.
func RelayURLValid(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 512 || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || u.Opaque != "" ||
		u.Hostname() == "" || strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return false
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	switch u.Scheme {
	case "wss":
		return true
	case "ws":
		h := u.Hostname()
		return h == "127.0.0.1" || h == "::1" || h == "localhost"
	}
	return false
}

// maxMachineNames bounds the display names.
const maxMachineNames = 64

var machineIDPattern = regexp.MustCompile(`^mch_[0-9a-f]{32}$`)

// DisplayNameValid reports whether name is a display name: 1 to 40
// characters on one line, without control characters or space at either
// end.
func DisplayNameValid(name string) bool {
	n := utf8.RuneCountInString(name)
	return n >= 1 && n <= 40 && utf8.ValidString(name) && !strings.ContainsFunc(name, lineBreakOrControl) && strings.TrimSpace(name) == name
}

// lineBreakOrControl refuses what breaks a one-line name: control
// characters and the Unicode line and paragraph separators.
func lineBreakOrControl(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
}

// ownerWebHost is one accepted Host value: a lower-case DNS name with an
// optional port.
var ownerWebHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?(:[0-9]{1,5})?$`)

// Enabled reports whether new turns may start for a profile.
func (s Settings) Enabled(profile string) bool {
	on, set := s.Profiles[profile]
	return !set || on
}

// Delivers reports whether a push plugin may send digests now.
func (s Settings) Delivers(plugin string) bool {
	on, set := s.Originators[plugin]
	return !set || on
}

// readSettings reads the settings row with the owner document's values: Owner
// fields live there, not in the row.
func readSettings(ctx context.Context, q querier) (Settings, error) {
	var revision int64
	var body string
	if err := q.QueryRowContext(ctx, `SELECT revision,body FROM settings WHERE id=1`).Scan(&revision, &body); err != nil {
		return Settings{}, err
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		return Settings{}, err
	}
	for key := range ownerFields {
		delete(fields, key)
	}
	entries, err := ownerEntries(ctx, q)
	if err != nil {
		return Settings{}, err
	}
	maps := map[string]map[string]json.RawMessage{}
	for key, e := range entries {
		if e.Value == nil {
			continue
		}
		field, name, isMap := strings.Cut(key, "/")
		f, known := ownerFields[field]
		if !known {
			continue
		}
		if f.name != nil && isMap {
			if maps[field] == nil {
				maps[field] = map[string]json.RawMessage{}
			}
			maps[field][name] = e.Value
		} else if f.name == nil && !isMap {
			fields[field] = e.Value
		}
	}
	for field, values := range maps {
		fields[field], err = json.Marshal(values)
		if err != nil {
			return Settings{}, err
		}
	}
	merged, err := json.Marshal(fields)
	if err != nil {
		return Settings{}, err
	}
	var out Settings
	if err := json.Unmarshal(merged, &out); err != nil {
		return out, err
	}
	out.Revision = revision
	// The removed Panel mode's stored word reads as Island here, the one
	// read every surface shares; a change still refuses it.
	if out.MenuBarMotion == menuBarMotionPanel {
		out.MenuBarMotion = MenuBarMotionIsland
	}
	if out.Profiles == nil {
		out.Profiles = map[string]bool{}
	}
	if out.Originators == nil {
		out.Originators = map[string]bool{}
	}
	if out.DefaultModes == nil {
		out.DefaultModes = map[string]string{}
	}
	if out.MachineNames == nil {
		out.MachineNames = map[string]string{}
	}
	if out.HostedLeaveOut == nil {
		out.HostedLeaveOut = map[string]json.RawMessage{}
	}
	return out, nil
}

// Settings reads the settings in one read transaction: a deferred one, not the
// write transaction of inTx, since each pull poll reads them on every wake.
func (s *Store) Settings(ctx context.Context) (Settings, error) {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return Settings{}, err
	}
	defer tx.Rollback()
	out, err := readSettings(ctx, tx)
	if err != nil {
		return Settings{}, err
	}
	out.DefaultRelay = s.defaultRelay
	return out, tx.Commit()
}

// UpdateSettings applies a patch at the current revision; a stale revision
// conflicts. The caller validates profile and plugin names.
func (s *Store) UpdateSettings(ctx context.Context, p SettingsPatch) (Settings, error) {
	if p.Revision == nil || *p.Revision < 0 || (p.PriceRefresh == nil && p.NestedDelegation == nil && p.KeepExecutorSessions == nil && p.ExecutorSleepAfter == nil && p.ActivityRetentionDays == nil && p.KeepAwake == nil && p.Orbit == nil && p.MenuBarMotion == nil && p.RemoteMCPPort == nil &&
		p.OwnerWebPort == nil && p.OwnerWebHosts == nil &&
		p.RelayURL == nil && p.CloudIngress == nil &&
		len(p.Profiles)+len(p.Originators)+len(p.DefaultModes)+len(p.MachineNames)+len(p.HostedLeaveOut) == 0) ||
		len(p.Profiles) > 128 || len(p.Originators) > 128 || len(p.DefaultModes) > 16 || len(p.MachineNames) > maxMachineNames || len(p.HostedLeaveOut) > 16 {
		return Settings{}, ErrInvalid
	}
	for id, name := range p.MachineNames {
		if !machineIDPattern.MatchString(id) || name != "" && !DisplayNameValid(name) {
			return Settings{}, ErrInvalid
		}
	}
	if m := p.ExecutorSleepAfter; m != nil && (*m < 0 || *m > MaxExecutorSleepAfter) {
		return Settings{}, ErrInvalid
	}
	if d := p.ActivityRetentionDays; d != nil && (*d < 0 || *d > MaxActivityRetentionDays) {
		return Settings{}, ErrInvalid
	}
	if p.KeepAwake != nil && *p.KeepAwake != KeepAwakeOnPower && *p.KeepAwake != KeepAwakeOff {
		return Settings{}, ErrInvalid
	}
	if m := p.MenuBarMotion; m != nil && !ValidMenuBarMotion(*m) {
		return Settings{}, ErrInvalid
	}
	for _, port := range []*int{p.RemoteMCPPort, p.OwnerWebPort} {
		if port != nil && *port != 0 && (*port < 1024 || *port > 65535) {
			return Settings{}, ErrInvalid
		}
	}
	if p.RelayURL != nil && *p.RelayURL != "" && !RelayURLValid(*p.RelayURL) {
		return Settings{}, ErrInvalid
	}
	if p.OwnerWebHosts != nil {
		if len(*p.OwnerWebHosts) > 16 {
			return Settings{}, ErrInvalid
		}
		for _, h := range *p.OwnerWebHosts {
			if !ownerWebHost.MatchString(h) {
				return Settings{}, ErrInvalid
			}
		}
	}
	for provider, mode := range p.DefaultModes {
		if !profileName.MatchString(provider) || len(mode) > 128 || strings.ContainsFunc(mode, unicode.IsControl) {
			return Settings{}, ErrInvalid
		}
	}
	for provider, list := range p.HostedLeaveOut {
		if !profileName.MatchString(provider) || string(list) != `""` && !leaveOutShape(list) {
			return Settings{}, ErrInvalid
		}
	}
	for _, names := range []map[string]bool{p.Profiles, p.Originators} {
		for name := range names {
			if !profileName.MatchString(name) {
				return Settings{}, ErrInvalid
			}
		}
	}
	var out Settings
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		cur, err := readSettings(ctx, tx)
		if err != nil {
			return err
		}
		if cur.Revision != *p.Revision {
			return ErrConflict
		}
		if p.PriceRefresh != nil {
			v := *p.PriceRefresh
			cur.PriceRefresh = &v
		}
		if p.KeepAwake != nil {
			cur.KeepAwake = *p.KeepAwake
		}
		if p.Orbit != nil {
			v := *p.Orbit
			cur.Orbit = &v
		}
		if p.MenuBarMotion != nil {
			cur.MenuBarMotion = *p.MenuBarMotion
		}
		if p.RemoteMCPPort != nil {
			cur.RemoteMCPPort = *p.RemoteMCPPort
		}
		if p.OwnerWebPort != nil {
			cur.OwnerWebPort = *p.OwnerWebPort
		}
		if p.CloudIngress != nil {
			cur.CloudIngress = *p.CloudIngress
		}
		if p.OwnerWebHosts != nil {
			cur.OwnerWebHosts = append([]string(nil), *p.OwnerWebHosts...)
		}
		for name, on := range p.Originators {
			cur.Originators[name] = on
		}
		values, err := ownerPatch(p)
		if err != nil {
			return err
		}
		if err := dropUnchanged(ctx, tx, values); err != nil {
			return err
		}
		if len(values) > 0 {
			if err := writeOwner(ctx, tx, values); err != nil {
				return err
			}
		}
		cur.Revision++
		body, err := localSettingsBody(cur)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE settings SET revision=?,body=? WHERE id=1`, cur.Revision, string(body)); err != nil {
			return err
		}
		out, err = readSettings(ctx, tx)
		if err != nil {
			return err
		}
		out.DefaultRelay = s.defaultRelay
		return nil
	})
	return out, err
}
