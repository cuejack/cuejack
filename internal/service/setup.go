package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/permissions"
)

// SetupOptions are what the composition root knows of the daemon for the
// setup read: its build, how it runs, and the reads that name harnesses or
// the platform, which the service does not.
type SetupOptions struct {
	Version  string
	Binary   string
	StateDir string
	// UnderService: the daemon runs as the owner's user service.
	UnderService bool
	// ServiceName names that service ("launchd user agent dev.cuejack.daemon").
	ServiceName string
	Environment string
	// Held says why the build now at the service's path does not take over, ""
	// when none waits there; nil for a daemon that follows nothing.
	Held func() string
	// Updates is what this daemon did to Cuejack's own files after an upgrade; nil
	// for a daemon that updates none.
	Updates func() *PartUpdates
	// Integrations read each harness integration as `integrate status`
	// does; nil shows none.
	Integrations []SetupProbe
	// Folders, set on macOS only, is the file system the folder check
	// reads, with the owner's home.
	Folders permissions.FS
	// Grants reads the macOS grants for the whole of Cuejack as the daemon's
	// agents get them, and asks macOS for ask when it is one of them; a grant
	// that is not in the answer is unknown.
	Grants func(ctx context.Context, ask string) map[string]bool
	Home   string
	// Adapters reads the adapter set in use and the harness CLIs beside it
	// within ctx; nil shows none.
	Adapters func(ctx context.Context) adapters.Status
	// SaysSignedOut asks a harness's CLI (host.Profile.SaysSignedOut); nil
	// runs none.
	SaysSignedOut func(ctx context.Context, p host.Profile) bool
	// Budget bounds one read (zero: setupBudget); tests shorten it.
	Budget time.Duration
}

// SetupProbe reads one harness integration within ctx. Uses names, without
// reading anything, the configuration it reads (its Codex home, Claude
// Code's configuration root): the daemon reads it in normal work too, so
// a setup read reads it ungated, and the folder it lies in shows it.
type SetupProbe struct {
	Harness, Name string
	Read          func(ctx context.Context) SetupIntegration
	Uses          func() []permissions.Use
}

// SetSetup sets the setup read's daemon facts and reads.
func (s *Service) SetSetup(o SetupOptions) {
	s.setup = o
	s.probes = &flight[SetupIntegration]{}
	s.folders = nil
	if o.Folders != nil {
		s.folders = permissions.NewChecker(o.Folders)
	}
}

// SetupRequest asks for a setup read. A read can make macOS ask the owner, so
// it reads a protected folder only when Check names its path.
type SetupRequest struct {
	Check []string
}

// Setup is the owner's setup view: the daemon, each harness integration,
// the macOS permissions (macOS only) and the policy in force (read-only).
type Setup struct {
	// Run is the daemon run that answered (Status.Run).
	Run          string             `json:"run,omitempty"`
	Daemon       SetupDaemon        `json:"daemon"`
	Integrations []SetupIntegration `json:"integrations"`
	Permissions  *SetupPermissions  `json:"permissions,omitempty"`
	Policy       SetupPolicy        `json:"policy"`
	Adapters     *adapters.Status   `json:"adapters,omitempty"`
	// NotSignedIn are the hosted harnesses, configured or not, whose CLI says
	// that it is not signed in. One that is not here may be signed out too.
	NotSignedIn []SetupSignIn `json:"notSignedIn"`
	Updates     *PartUpdates  `json:"updates,omitempty"`
}

// PartUpdates is what the daemon did, once at its start, to the parts that are only
// Cuejack's: a harness's plugin files by its name, "skill" and "adapters". Done says
// that it has tried each.
type PartUpdates struct {
	Done  bool                  `json:"done"`
	Parts map[string]PartUpdate `json:"parts"`
}

// PartUpdate is one part: absent, current, updating, updated, or, with the Reason,
// failed or left.
type PartUpdate struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// clearSolved drops the reason of a part that this read finds current: a person may
// have pressed Update since the daemon tried.
func (s *Setup) clearSolved() {
	current := map[string]bool{"adapters": s.Adapters != nil && s.Adapters.Current == s.Adapters.Build}
	for _, in := range s.Integrations {
		current[in.Harness] = in.State == "current"
		current["skill"] = current["skill"] || in.Skill == "current"
	}
	for id, u := range s.Updates.Parts {
		if u.Reason != "" && current[id] {
			s.Updates.Parts[id] = PartUpdate{State: "current"}
		}
	}
}

// SetupSignIn names a harness and the Command that the owner runs in a
// terminal to sign it in.
type SetupSignIn struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Command  string `json:"command"`
}

type SetupDaemon struct {
	Version     string `json:"version"`
	Binary      string `json:"binary"`
	StateDir    string `json:"stateDir"`
	Service     string `json:"service"`
	Environment string `json:"environment,omitempty"`
	// Held says why an installed upgrade does not run.
	Held string `json:"held,omitempty"`
}

// SetupIntegration is one harness integration as the setup read shows it, and
// Fact one of its lines.
type (
	SetupIntegration = integration.SetupIntegration
	Fact             = integration.Fact
)

// SetupPermissions are the macOS grants the daemon's agents need.
type SetupPermissions struct {
	Background Grant                `json:"background"`
	Folders    []permissions.Folder `json:"folders"`
	// Grants are for the whole of Cuejack: every agent it starts gets them.
	Grants []SystemGrant `json:"grants"`
}

// SystemGrant is one of permissions.Screen, Control and AllFiles.
type SystemGrant struct {
	ID string `json:"id"`
	// State is allowed, not allowed, or unknown when macOS did not say.
	State string `json:"state"`
	Pane  string `json:"pane"`
}

// Allows says that macOS gives the daemon's agents the grant id.
func (p *SetupPermissions) Allows(id string) bool {
	return slices.ContainsFunc(p.Grants, func(g SystemGrant) bool { return g.ID == id && g.State == GrantAllowed })
}

type Grant struct {
	State  string `json:"state"`
	Detail string `json:"detail"`
	Pane   string `json:"pane"`
}

// States of the background item and the grants.
const (
	GrantAllowed    = "allowed"
	GrantNotUsed    = "not used"
	GrantNotAllowed = "not allowed"
	GrantUnknown    = "unknown"
)

// SetupPolicy is the policy in force, read-only until the policy store.
type SetupPolicy struct {
	Providers []SetupProvider `json:"providers"`
	Profiles  []SetupProfile  `json:"profiles"`
	// ExecutorTools are the bridge tools every executor session runs
	// without asking.
	ExecutorTools    []string `json:"executorTools"`
	NestedDelegation bool     `json:"nestedDelegation"`
}

type SetupProvider struct {
	Name string `json:"name"`
	// DisplayName is the harness's name on the owner's screens.
	DisplayName string    `json:"displayName"`
	DefaultMode *ModeView `json:"defaultMode,omitempty"`
	// Unset: no providers entry and no profile says how to start it.
	Unset bool        `json:"unset,omitempty"`
	Owner OwnerLimits `json:"owner"`
}

type SetupProfile struct {
	Name     string `json:"name"`
	Provider string `json:"provider,omitempty"`
	Enabled  bool   `json:"enabled"`
	// Approvals is relay (the owner answers) or reject (refused at once).
	Approvals string    `json:"approvals"`
	AutoAllow []string  `json:"autoAllow,omitempty"`
	Mode      *ModeView `json:"mode,omitempty"`
}

// setupBudget bounds every read of one setup read (integrations, status,
// folder checks), inside the server's 10 s write deadline: a claude child
// is killed at it and drained for 0.5 s more.
const setupBudget = 7 * time.Second

// Setup reads the setup view. Owner only: it shows the owner's files,
// grants and policy.
func (s *Service) Setup(ctx context.Context, role Role, in SetupRequest) (Setup, error) {
	if err := require(role, Owner, "reading setup"); err != nil {
		return Setup{}, err
	}
	o := s.setup
	out := Setup{Run: s.run, Daemon: SetupDaemon{Version: o.Version, Binary: o.Binary, StateDir: o.StateDir, Environment: o.Environment,
		Service: "started by hand"}, Integrations: []SetupIntegration{}}
	if o.UnderService {
		out.Daemon.Service = "user service (" + o.ServiceName + ")"
	}
	if o.Held != nil {
		out.Daemon.Held = o.Held()
	}
	if o.Updates != nil {
		out.Updates = o.Updates()
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return Setup{}, translate(err, messages{})
	}
	budget := o.Budget
	if budget == 0 {
		budget = setupBudget
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var wg sync.WaitGroup
	if len(o.Integrations) > 0 {
		out.Integrations = make([]SetupIntegration, len(o.Integrations))
		for i, p := range o.Integrations {
			wg.Go(func() { out.Integrations[i] = s.probe(ctx, p) })
		}
	}
	names, cfg := s.plugins.HostedNames(), s.cfg()
	signedOut := make([]bool, len(names))
	for i, name := range names {
		if o.SaysSignedOut == nil {
			break
		}
		p, ok := cfg.ProviderProfile(s.plugins, name)
		if !ok {
			p = host.Profile{Provider: name} // its CLI on PATH
		}
		wg.Go(func() { signedOut[i] = o.SaysSignedOut(ctx, p) })
	}
	if o.Adapters != nil {
		wg.Go(func() {
			st := o.Adapters(ctx)
			out.Adapters = &st
		})
	}
	var folders []permissions.Folder
	var statusErr error
	if s.folders != nil {
		wg.Go(func() {
			var uses []permissions.Use
			if uses, statusErr = s.folderUses(ctx); statusErr == nil {
				for _, p := range o.Integrations {
					if p.Uses != nil {
						for _, u := range p.Uses() {
							u.Harness = p.Name
							uses = append(uses, u)
						}
					}
				}
				folders = s.folders.Check(ctx, o.Home, uses, in.Check)
			}
		})
	}
	grants := []SystemGrant{{permissions.Screen, GrantUnknown, permissions.PaneScreen}, {permissions.Control, GrantUnknown, permissions.PaneControl}, {permissions.AllFiles, GrantUnknown, permissions.PaneFullDisk}}
	if s.folders != nil && o.Grants != nil {
		wg.Go(func() {
			ask := ""
			for _, g := range grants {
				if slices.Contains(in.Check, g.ID) {
					ask = g.ID
				}
			}
			got := o.Grants(ctx, ask)
			for i := range grants {
				if yes, ok := got[grants[i].ID]; ok {
					grants[i].State = map[bool]string{true: GrantAllowed, false: GrantNotAllowed}[yes]
				}
			}
		})
	}
	wg.Wait()
	if statusErr != nil {
		return Setup{}, statusErr
	}
	out.NotSignedIn = []SetupSignIn{}
	for i, name := range names {
		if signedOut[i] {
			out.NotSignedIn = append(out.NotSignedIn, SetupSignIn{name, s.plugins.DisplayName(name), s.plugins.SignIn(name).Command})
		}
	}
	if out.Updates != nil {
		out.clearSolved()
	}
	for i, in := range out.Integrations {
		out.Integrations[i].Delivery, out.Integrations[i].DeliveryDetail = s.delivery(in.Harness, settings.Originators)
	}
	if s.folders != nil {
		out.Permissions = &SetupPermissions{
			Background: Grant{State: GrantNotUsed, Pane: permissions.PaneBackground,
				Detail: "The daemon was started by hand. cuejack service install runs it in the background at login."},
			Folders: folders, Grants: grants,
		}
		if o.UnderService {
			out.Permissions.Background = Grant{State: GrantAllowed, Pane: permissions.PaneBackground,
				Detail: "The daemon runs as " + o.ServiceName + ", so macOS allows it in the background (Login Items)."}
		}
	}
	out.Policy = s.policy(settings.NestedDelegation, settings.DefaultModes, settings.Enabled)
	return out, nil
}

// delivery says how notices reach a harness's sessions, by its plugin's
// kind: a push plugin's dispatcher sends them into the session, and a pull
// plugin's session runs a waiter that fetches them and starts a turn. Both
// are held by the harness's push setting (Settings.Delivers),
// and a session reads its notices on its next Cuejack tool call meanwhile.
// A harness with no plugin only pulls. The roster says the same for one
// session (sessionDelivery).
func (s *Service) delivery(name string, push map[string]bool) (string, string) {
	p, ok := s.plugins.Get(name)
	return classifyDelivery(p, ok, push, nil)
}

// classifyDelivery is the one classification of delivery that setup and
// the roster share. waiter is a pull plugin's session's liveness; nil for
// a harness as a whole, whose waiters setup does not read.
func classifyDelivery(p harness.Attached, ok bool, push map[string]bool, waiter *Liveness) (string, string) {
	const next = "sessions read notices on their next Cuejack tool call"
	if !ok {
		return "pull", next
	}
	if on, set := push[p.Name()]; set && !on {
		return "pull", "push is disabled (cuejack admin settings --enable-push " + p.Name() + "); " + next
	}
	switch {
	case p.Kind() == harness.Push:
		return "push", "the daemon pushes notices into the session that delegated"
	case waiter == nil:
		return "push", "the session's waiter fetches notices from the daemon and starts a turn with them"
	case waiter.Live:
		return "push", "the session's waiter fetches notices from the daemon and starts a turn with them"
	}
	return "pull", "no live waiter (" + waiter.Reason + "); the session reads notices on its next Cuejack tool call"
}

// folderUses are the paths agents work in: each shown repository and
// workspace (the status snapshot), each profile's worktree root, and the
// daemon's PATH, which every command lookup reads. The integrations' own
// configuration comes from their probes.
func (s *Service) folderUses(ctx context.Context) ([]permissions.Use, error) {
	st, err := s.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		return nil, err
	}
	var uses []permissions.Use
	for _, r := range st.Repositories {
		if r.Repository != "" {
			uses = append(uses, permissions.Use{Path: r.Repository, Why: "repository"})
		}
		for _, ws := range r.Workspaces {
			if ws.Path != "" {
				uses = append(uses, permissions.Use{Path: ws.Path, Why: "workspace"})
			}
		}
	}
	for _, p := range s.cfg().Profiles {
		if p.WorktreeRoot != "" {
			uses = append(uses, permissions.Use{Path: filepath.Clean(p.WorktreeRoot), Why: "profile worktree root"})
		}
	}
	return append(uses, permissions.PathUses(os.Getenv("PATH"))...), nil
}

// policy is the policy in force: each provider's default mode (marked
// when it skips the owner's approvals) and owner limits, and each
// profile's approvals and the mode a delegation with it runs in.
func (s *Service) policy(nested bool, ownerModes map[string]string, enabled func(string) bool) SetupPolicy {
	out := SetupPolicy{Providers: []SetupProvider{}, Profiles: []SetupProfile{}, ExecutorTools: host.BridgeTools(),
		NestedDelegation: nested}
	cfg := s.cfg()
	for _, name := range s.plugins.HostedNames() {
		v := SetupProvider{Name: name, DisplayName: s.plugins.DisplayName(name), Unset: cfg.Underived[name] != ""}
		v.Owner, v.DefaultMode = ownerPolicy(cfg, name, ownerModes)
		out.Providers = append(out.Providers, v)
	}
	for _, p := range cfg.Profiles {
		approvals := p.Permissions
		if approvals == "" {
			approvals = host.PermissionsRelay
		}
		out.Profiles = append(out.Profiles, SetupProfile{Name: p.Name, Provider: p.Provider, Enabled: enabled(p.Name),
			Approvals: approvals, AutoAllow: p.AutoAllow, Mode: profileMode(s.plugins, cfg, p.Name, ownerModes)})
	}
	return out
}

// probe reads one integration within ctx. A read that is still running
// when ctx ends shows as unreadable and keeps running; a later setup read
// waits for it rather than start another, so at most one read per
// integration is outstanding.
func (s *Service) probe(ctx context.Context, p SetupProbe) SetupIntegration {
	in, ok := s.probes.do(ctx, p.Harness, func() SetupIntegration { return p.Read(ctx) })
	if !ok {
		return SetupIntegration{Harness: p.Harness, Name: p.Name, State: "unreadable",
			Facts: []Fact{{Label: p.Harness, Value: "the check did not finish in time"}}}
	}
	return in
}

// flight runs one call per key at a time: a caller joins the call in
// flight for its key, and stops waiting when its context ends.
type flight[T any] struct {
	mu    sync.Mutex
	calls map[string]*flightCall[T]
}

type flightCall[T any] struct {
	done chan struct{}
	val  T
}

func (f *flight[T]) do(ctx context.Context, key string, fn func() T) (T, bool) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]*flightCall[T]{}
	}
	c := f.calls[key]
	if c == nil {
		c = &flightCall[T]{done: make(chan struct{})}
		f.calls[key] = c
		go func() {
			c.val = fn()
			f.mu.Lock()
			delete(f.calls, key)
			f.mu.Unlock()
			close(c.done)
		}()
	}
	f.mu.Unlock()
	select {
	case <-c.done:
		return c.val, true
	case <-ctx.Done():
		var zero T
		return zero, false
	}
}
