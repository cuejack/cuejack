package service

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// Providers lists what a delegation can name. For each provider: whether it
// is available, the owner's optional defaults and limits, and its catalog
// (default model, models with descriptions and efforts, modes with
// high-permission marks): as discovery last read it from the adapter, with
// when, else the provider plugin's seed. A due refresh starts in the
// background and the listing says so; it never waits for it. Then each
// profile with its purpose, pre-filled values and the mode a delegation
// with it runs in, and the harness capabilities it turns off. A listed value can still fail when the session starts.
func (s *Service) Providers(ctx context.Context, role Role) (ProviderList, error) {
	if err := require(role, Agent, "listing providers"); err != nil {
		return ProviderList{}, err
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return ProviderList{}, translate(err, messages{})
	}
	cfg := s.cfg()
	out := ProviderList{Providers: []ProviderView{}, Profiles: []Profile{}}
	if err := s.profiles.Err(); err != nil {
		out.ProfilesError = host.OneLine(err.Error(), 400)
	}
	for _, name := range s.plugins.HostedNames() {
		v := ProviderView{Name: name, Adapter: AdapterCatalog{Source: SourceUnknown}}
		v.Owner, v.DefaultMode = ownerPolicy(cfg, name, settings.DefaultModes)
		if h, ok := cfg.Providers[name]; ok {
			v.Configured, v.Derived = true, h.Derived
			if p, ok := cfg.ProviderProfile(s.plugins, name); !ok {
				v.Unavailable = "its configuration is not valid"
			} else {
				v.Unavailable = p.Unavailable()
			}
		} else {
			v.Unavailable = "not configured. " + cfg.Underived[name]
		}
		v.Available = v.Unavailable == ""
		if v.Adapter, err = s.adapterCatalog(ctx, cfg, name, v.Available); err != nil {
			return ProviderList{}, translate(err, messages{})
		}
		if v.Steer, err = s.store.Steering(ctx, "", name); err != nil {
			return ProviderList{}, translate(err, messages{})
		}
		if v.Limits, err = s.providerLimits(ctx, name); err != nil {
			return ProviderList{}, translate(err, messages{})
		}
		v.Usage = s.providerUsage(name)
		v.Speed = speedView(s.plugins, cfg, name)
		out.Providers = append(out.Providers, v)
	}
	for _, p := range cfg.Profiles {
		v := Profile{Name: p.Name, Purpose: p.Purpose, Provider: p.Provider, Permissions: p.Permissions, KeepSession: p.KeepSession, AutoAllow: p.AutoAllow,
			Enabled: settings.Enabled(p.Name), Prefill: optionNames(host.Options{Model: p.Model, Effort: p.Effort, Mode: p.Mode, Speed: p.Speed}.Values())}
		if p.Provider == "" {
			v.Speed = &SpeedView{Unsupported: host.SpeedError(s.plugins, "", harness.SpeedNormal).Error()}
			if v.Catalog, err = s.sessionCatalog(ctx, p.Name); err != nil {
				return ProviderList{}, translate(err, messages{})
			}
		}
		v.Unavailable = p.Unavailable()
		v.Available = v.Unavailable == ""
		v.Without = p.Without(s.plugins)
		caps, err := s.store.ProfileCapabilities(ctx, p.Name)
		if err != nil {
			return ProviderList{}, translate(err, messages{})
		}
		v.Capabilities = caps
		if v.Steer, err = s.store.Steering(ctx, p.Name, ""); err != nil {
			return ProviderList{}, translate(err, messages{})
		}
		v.ResolvedMode = profileMode(s.plugins, cfg, p.Name, settings.DefaultModes)
		v.Adapter = adapterView(s.plugins, cfg, p, settings.DefaultModes)
		out.Profiles = append(out.Profiles, v)
	}
	return out, nil
}

// ownerPolicy is a provider's owner limits (its providers entry's defaults
// and lists) and its default mode, marked when it skips the owner's
// approvals; nil when it has none.
func ownerPolicy(cfg host.Config, name string, ownerModes map[string]string) (OwnerLimits, *ModeView) {
	owner := OwnerLimits{Source: SourceOwner}
	if h, ok := cfg.Providers[name]; ok {
		owner.Defaults = optionNames(host.Options{Model: h.Model, Effort: h.Effort, Speed: h.Speed}.Values())
		owner.Models, owner.Efforts, owner.Modes = h.Models, h.Efforts, h.Modes
	}
	var mode *ModeView
	if m, source := cfg.DefaultMode(name, ownerModes); m != "" {
		mode = &ModeView{Mode: m, Source: source, HighPermission: slices.Contains(cfg.HighPermissionModes(name), m)}
	}
	return owner, mode
}

// profileMode is the mode a delegation that names the profile and no mode
// runs in, resolved as delegate resolves it (host.Config.Resolve), or why
// such a call is refused. A generic profile without a mode has none.
func profileMode(plugins *harness.Registry, cfg host.Config, profile string, ownerModes map[string]string) *ModeView {
	p, err := cfg.Resolve(plugins, profile, "", host.Options{}, ownerModes)
	switch {
	case err != nil:
		return &ModeView{Error: host.OneLine(err.Error(), 400)}
	case p.Mode == "":
		return nil
	}
	return &ModeView{Mode: p.Mode, Source: p.ModeSource, HighPermission: p.HighPermission(p.Mode)}
}

// adapterView is how a delegation with the profile and no options starts its
// adapter.
func adapterView(plugins *harness.Registry, cfg host.Config, p host.Profile, ownerModes map[string]string) *AdapterView {
	a := p.Adapter
	if r, err := cfg.Resolve(plugins, p.Name, "", host.Options{}, ownerModes); err == nil {
		a.Command = r.Adapter.Command
	}
	return &AdapterView{Command: slices.Clone(a.Command), Env: slices.Sorted(maps.Keys(a.Env))}
}

// speedView is a provider's speed setting: its tiers and the default a
// session gets (the owner's providers entry, source profile as for a
// model or effort default, else normal, the Cuejack default), or why it
// has none.
func speedView(plugins *harness.Registry, cfg host.Config, provider string) SpeedView {
	tiers := host.SpeedTiers(plugins, provider)
	if tiers == nil {
		return SpeedView{Unsupported: host.SpeedError(plugins, provider, harness.SpeedNormal).Error()}
	}
	v := SpeedView{Tiers: tiers, Default: harness.SpeedNormal, Source: host.ModeFromCuejack}
	if h, ok := cfg.Providers[provider]; ok && h.Speed != "" {
		v.Default, v.Source = h.Speed, host.ModeFromProfile
	}
	return v
}

// adapterCatalog is a provider's last good catalog, labelled with its source
// and time, its freshness and the last failure; for an available provider a
// due refresh is started first.
func (s *Service) adapterCatalog(ctx context.Context, cfg host.Config, provider string, available bool) (AdapterCatalog, error) {
	out := AdapterCatalog{Source: SourceUnknown}
	seed, seeded := cfg.Seeds[provider]
	var c harness.Catalog
	if !host.Discovers(s.plugins, provider) {
		// No discovery: the provider's last session, else the seed.
		config, at, err := s.store.ProviderConfig(ctx, provider)
		if err != nil {
			return out, err
		}
		if sc, ok := host.SessionCatalog(config); ok {
			c, out.Source, out.ProbedAt, out.Note = sc, SourceSession, at, ProviderSessionNote
		} else if seeded {
			c, out.Source = seed, SourceSeed
		} else {
			return out, nil
		}
	} else {
		if available && s.catalogs != nil {
			out.Refreshing, out.Stale = s.catalogs.Ensure(provider)
		}
		rec, err := s.store.Catalog(ctx, provider)
		if err != nil {
			return out, err
		}
		if rec.Error != "" {
			out.Error = "the last read failed at " + rec.FailedAt + ": " + host.OneLine(rec.Error, 400)
		}
		if rec.Catalog == nil || json.Unmarshal(rec.Catalog, &c) != nil {
			// A failed decode can leave part of the value: drop it. Without
			// a seed this is the zero catalog.
			out.Stale, c = false, seed
			if seeded {
				out.Source = SourceSeed
			}
		} else {
			out.Source, out.ProbedAt = SourceAdapter, rec.ProbedAt
		}
	}
	// An adapter never lists a launch mode; the seed of a plugin that is its
	// own adapter gives them.
	if host.OwnAdapter(s.plugins, provider) {
		c = c.WithLaunchModes(seed)
	}
	out.AdapterVersion, out.HarnessVersion = c.Adapter, c.Harness
	out.DefaultModel, out.Models = c.DefaultModel, modelViews(c.Models)
	// Only the plugin knows which modes skip approvals: its marks apply to
	// the adapter's modes by id.
	high := cfg.HighPermissionModes(provider)
	out.Modes = make([]harness.Choice, len(c.Modes))
	for i, m := range c.Modes {
		m.HighPermission = slices.Contains(high, m.ID)
		out.Modes[i] = m
	}
	if out.Stale || out.Refreshing || out.Error != "" {
		out.Note = CatalogNote
	}
	if host.Discovers(s.plugins, provider) {
		added, err := s.sessionModels(ctx, provider, &out)
		if err != nil {
			return out, err
		}
		if added {
			out.catalogNote = out.Note
			out.Note = strings.TrimSpace(out.Note + " " + SessionModelsNote)
		}
	}
	return out, nil
}

// MaxSessionModels bounds the models a provider's last session adds to its
// listing: far above any real list, so a paired machine's
// providers answer stays within its body bound.
const MaxSessionModels = 256

// sessionModels adds to a discovered provider's listing each model that the
// provider's last session offered and the listing lacks, in the session's
// order, with source session and that session's time; past
// MaxSessionModels it counts those left out. The read is the one a
// provider without discovery uses (host.SessionCatalog): a configuration it cannot read
// at all, or one over the catalog bound, adds nothing.
func (s *Service) sessionModels(ctx context.Context, provider string, out *AdapterCatalog) (bool, error) {
	config, at, err := s.store.ProviderConfig(ctx, provider)
	if err != nil || len(config) > task.MaxCatalog {
		return false, err
	}
	sc, ok := host.SessionCatalog(config)
	if !ok {
		return false, nil
	}
	listed := map[string]bool{}
	for _, m := range out.Models {
		listed[m.ID] = true
	}
	added := 0
	for _, m := range sc.Models {
		if m.ID == "" || listed[m.ID] {
			continue
		}
		listed[m.ID] = true
		if added == MaxSessionModels {
			out.SessionModelsLeftOut++
			continue
		}
		out.Models = append(out.Models, ModelView{CatalogModel: m, Source: SourceSession, OfferedAt: at})
		added++
	}
	return added > 0, nil
}

// modelViews are catalog models as listed, without a source of their own.
func modelViews(models []harness.CatalogModel) []ModelView {
	if models == nil {
		return nil
	}
	out := make([]ModelView, len(models))
	for i, m := range models {
		out[i] = ModelView{CatalogModel: m}
	}
	return out
}

// sessionCatalog is a generic profile's catalog: what its adapter offered the
// profile's last session, as the ledger recorded it. No session starts for a
// read.
func (s *Service) sessionCatalog(ctx context.Context, profile string) (*AdapterCatalog, error) {
	config, at, err := s.store.ProfileConfig(ctx, profile)
	if err != nil || config == nil {
		return nil, err
	}
	c, ok := host.SessionCatalog(config)
	if !ok {
		return nil, nil
	}
	return &AdapterCatalog{Source: SourceSession, ProbedAt: at, Note: SessionCatalogNote,
		DefaultModel: c.DefaultModel, DefaultMode: c.DefaultMode, Models: modelViews(c.Models), Modes: c.Modes}, nil
}

// SessionCatalogNote is said with a generic profile's catalog.
const SessionCatalogNote = "Values are from the last session of this profile at probedAt. They can be old. Efforts are known only for the model of that session. A value that the agent does not offer now fails before the turn, with the valid values."

// ProviderSessionNote is said with the catalog of a provider without discovery
// once a session of it reported its options.
const ProviderSessionNote = "Values are from the last session of this provider at probedAt. They can be old. Efforts are known only for the model of that session. A value that the agent does not offer now fails before the turn, with the valid values."

// SessionModelsNote is said with a discovered provider's catalog when its
// last session offered models the catalog lacks.
const SessionModelsNote = "Models with source session are from the last session of this provider at offeredAt: the owner's account or configuration adds them. A later session that does not offer one removes it. Efforts are known only for the model of that session."

// CatalogNote is said with a catalog that is stale, being read again, or
// whose last read failed.
const CatalogNote = "Values may be old; call providers again later."

// optionNames renames ACP categories to option names (thought_level is
// effort).
func optionNames(byCategory map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range byCategory {
		out[optionName(k)] = v
	}
	return out
}

// optionName is a category's option name (thought_level is effort).
func optionName(category string) string {
	if category == "thought_level" {
		return "effort"
	}
	return category
}

// contextProfile is the configuration a context's session runs: its snapshot,
// if it has one.
func (s *Service) contextProfile(c task.Context) (host.Profile, bool) {
	var p host.Profile
	return p, c.Config != nil && json.Unmarshal(c.Config, &p) == nil
}

var contextMessages = messages{notFound: "context not found for this originator"}

// AdjustPending is the status of an accepted adjustment: the executor session
// applies it before the context's next turn and verifies the value in effect.
// The outcome is the context's (and task's) adjustment: applied, or an error
// that also failed the turn it was meant for.
const AdjustPending = "pending: applied and verified before the next turn"

// Adjust records a next-turn mode, model, effort or speed change for a
// context. A value outside the owner's limits recorded in the context's
// snapshot is an explicit error, and so is one the executor session is
// known not to offer (a speed: also one the provider lacks). The executor driver
// applies it before the session's next turn, which fails visibly if it
// cannot (see Context.Adjustment).
func (s *Service) Adjust(ctx context.Context, role Role, contextID string, in AdjustRequest) (Context, error) {
	if err := require(role, Agent, "adjust"); err != nil {
		return Context{}, err
	}
	who, err := originator(role, in.Originator)
	if err != nil {
		return Context{}, err
	}
	c, err := s.store.Context(ctx, contextID)
	if err == nil && who != "" && c.Originator != who {
		err = task.ErrNotFound
	}
	if err != nil {
		return Context{}, translate(err, contextMessages)
	}
	p, ok := s.contextProfile(c)
	if !ok {
		return Context{}, fail(Unavailable, "the context has no configuration snapshot")
	}
	if in.Mode == "" && in.Model == "" && in.Effort == "" && in.Speed == "" {
		return Context{}, fail(InvalidArgument, "adjust needs a mode, model, effort or speed value")
	}
	o, err := s.contextOrigin(ctx, c.ID)
	if err != nil {
		return Context{}, err
	}
	if err := admitMode(o, p.HighPermission(in.Mode)); err != nil {
		return Context{}, err
	}
	if err := s.checkAdjust(ctx, c, p, in); err != nil {
		return Context{}, err
	}
	out, err := s.store.Adjust(ctx, who, contextID, task.Adjustment{Mode: in.Mode, Model: in.Model, Effort: in.Effort, Speed: in.Speed})
	w := wireContext(out)
	w.AdjustStatus = AdjustPending
	return w, translate(err, messages{notFound: contextMessages.notFound, conflict: "the context is closed"})
}

// checkAdjust refuses values outside the owner's limits recorded in the
// context's snapshot p, and values its session is known not to offer.
func (s *Service) checkAdjust(ctx context.Context, c task.Context, p host.Profile, in AdjustRequest) error {
	// The snapshot's lists are the owner's limits; an empty list does not
	// restrict (an older snapshot may carry a profile's list).
	for _, o := range []struct {
		name, value string
		allowed     []string
	}{{"mode", in.Mode, p.Adjust.Modes}, {"model", in.Model, p.Adjust.Models}, {"effort", in.Effort, p.Adjust.Efforts}} {
		if o.value != "" && len(o.allowed) > 0 && !slices.Contains(o.allowed, o.value) {
			return fail(InvalidArgument, "The owner does not allow "+o.name+" "+quote(o.value)+" for this session. It allows: "+strings.Join(o.allowed, ", ")+".")
		}
	}
	if err := host.SpeedError(s.plugins, p.Provider, in.Speed); err != nil {
		return fail(InvalidArgument, err.Error()+".")
	}
	if err := host.LaunchModeChange(s.plugins, p.Provider, p.Mode, in.Mode); err != nil {
		return fail(InvalidArgument, err.Error()+".")
	}
	if host.IsLaunchMode(s.plugins, p.Provider, in.Mode) {
		// The context's own launch mode: the session lists only the ACP mode
		// under it.
		in.Mode = ""
	}
	return s.offered(ctx, c.SessionID, p.Provider, in)
}

// Close closes a context and its executor session. It is refused while a task
// in the context is active or uncertain.
func (s *Service) Close(ctx context.Context, role Role, contextID string, in OriginatorRequest) (Context, error) {
	if err := require(role, Agent, "close"); err != nil {
		return Context{}, err
	}
	who, err := originator(role, in.Originator)
	if err != nil {
		return Context{}, err
	}
	out, err := s.store.CloseContext(ctx, who, contextID)
	if err != nil {
		return Context{}, translate(err, messages{notFound: contextMessages.notFound,
			conflict: "a task in the context is still active or uncertain; cancel it or wait for it to end"})
	}
	return s.closedContext(ctx, who, out, s.newCleanupWait()), nil
}

// Settings reads the admission controls.
func (s *Service) Settings(ctx context.Context, role Role) (Settings, error) {
	if err := require(role, Agent, "reading settings"); err != nil {
		return Settings{}, err
	}
	out, err := s.store.Settings(ctx)
	if role != Owner {
		// Display names are the owner's presentation, and keeping the Mac awake
		// the owner's setting.
		out.MachineNames, out.KeepAwake, out.PriceRefresh, out.Orbit, out.MenuBarMotion = nil, "", nil, nil, ""
		// The leave-out list names the owner's own setup.
		out.HostedLeaveOut = nil
	} else if err == nil {
		out.LeaveOutNotApplied, err = s.leaveOutNotApplied(ctx)
	}
	return Settings(out), translate(err, messages{})
}

// UpdateSettings changes per-profile enablement, push
// delivery per originator plugin, nested delegation, or a provider's
// default mode. Only the owner changes settings.
func (s *Service) UpdateSettings(ctx context.Context, role Role, in SettingsPatch) (Settings, error) {
	if err := require(role, Owner, "changing settings"); err != nil {
		return Settings{}, err
	}
	for name := range in.Profiles {
		if _, ok := s.profile(name); !ok {
			return Settings{}, fail(InvalidArgument, "unknown profile "+quote(name))
		}
	}
	for name := range in.Originators {
		if !s.plugins.Has(name) {
			return Settings{}, fail(InvalidArgument, "unknown originator plugin "+quote(name))
		}
	}
	for provider, mode := range in.DefaultModes {
		if err := s.checkDefaultMode(ctx, provider, mode); err != nil {
			return Settings{}, err
		}
	}
	leaveOut, err := leaveOutPatch(s.plugins, in.HostedLeaveOut)
	if err != nil {
		return Settings{}, err
	}
	out, err := s.store.UpdateSettings(ctx, task.SettingsPatch{HostedLeaveOut: leaveOut, PriceRefresh: in.PriceRefresh, Revision: in.Revision, Profiles: in.Profiles,
		Originators: in.Originators, NestedDelegation: in.NestedDelegation, KeepExecutorSessions: in.KeepExecutorSessions, ExecutorSleepAfter: in.ExecutorSleepAfter, ActivityRetentionDays: in.ActivityRetentionDays, KeepAwake: in.KeepAwake, Orbit: in.Orbit, MenuBarMotion: in.MenuBarMotion, DefaultModes: in.DefaultModes, RemoteMCPPort: in.RemoteMCPPort,
		OwnerWebPort: in.OwnerWebPort, OwnerWebHosts: in.OwnerWebHosts,
		RelayURL: in.RelayURL, CloudIngress: in.CloudIngress})
	if err == nil && in.ActivityRetentionDays != nil {
		// A shorter period deletes now, not at the next daily run.
		s.wakeRetention()
	}
	if err == nil && in.RelayURL != nil {
		// The hosted rooms move to it now.
		s.phonesChanged()
		s.hosting()
	}
	if err == nil {
		out.LeaveOutNotApplied, err = s.leaveOutNotApplied(ctx)
	}
	return Settings(out), translate(err, messages{
		invalid:  "settings patch needs the current revision and at least one change; executorSleepAfter is 0 (off) to 10080 minutes; activityRetentionDays is 0 (forever) to 3650; keepAwake is onPower or off; remoteMCPPort and ownerWebPort are 0 (off) or 1024 to 65535; ownerWebHosts holds at most 16 lower-case host names, each with an optional port; relayURL is a wss URL (ws only on a loopback host) without credentials, query or fragment",
		conflict: "settings revision is stale; read settings and apply the change again",
	})
}

// offered rejects values the executor session is known not to offer, from
// the configuration its adapter last reported. Before the session has
// started nothing is known, and the value is checked when it is applied. A
// effort adjusted together with a model is left to the host, which
// checks it against what the new model offers.
func (s *Service) offered(ctx context.Context, sessionID, provider string, in AdjustRequest) error {
	ses, err := s.store.Session(ctx, sessionID)
	if err != nil {
		return translate(err, contextMessages)
	}
	offered := host.Offered(ses.Config)
	if offered == nil {
		return nil
	}
	// A speed alone is checked against what the session's model offers; with
	// a model, the host checks it against what the new model offers.
	if speeds := host.OfferedSpeeds(s.plugins, provider, ses.Config); in.Speed != "" && in.Model == "" && speeds != nil && !slices.Contains(speeds, in.Speed) {
		return fail(InvalidArgument, "the executor session's model does not offer speed "+quote(in.Speed)+"; it offers "+strings.Join(speeds, ", "))
	}
	for _, c := range []struct{ name, category, value string }{{"mode", "mode", in.Mode}, {"model", "model", in.Model}, {"effort", "thought_level", in.Effort}} {
		values, ok := offered[c.category]
		switch {
		case c.value == "":
		case c.category == "thought_level" && in.Model != "":
			// The levels offered depend on the model; the host checks them
			// against what the new model offers.
		case !ok:
			return fail(InvalidArgument, "the executor session offers no "+c.name+" setting")
		case c.category == "model" && host.ResolvesModels(s.plugins, provider) && !slices.Contains(values, c.value):
			// The adapter may resolve a value the session does not list; the
			// session decides when it applies the model.
		case !slices.Contains(values, c.value):
			return fail(InvalidArgument, "the executor session does not offer "+c.name+" "+quote(c.value)+"; it offers "+strings.Join(values, ", "))
		}
	}
	return nil
}

// checkDefaultMode refuses a default mode for an unknown provider, one its
// catalog (as discovery read it, else the plugin's seed) does not list, or
// one outside the owner's modes. "" (back to the Cuejack default) passes.
func (s *Service) checkDefaultMode(ctx context.Context, provider, mode string) error {
	if !slices.Contains(s.plugins.HostedNames(), provider) {
		return fail(InvalidArgument, "unknown provider "+quote(provider)+"; providers are "+strings.Join(s.plugins.HostedNames(), ", "))
	}
	if mode == "" {
		return nil
	}
	cfg := s.cfg()
	if h, ok := cfg.Providers[provider]; ok && !h.Derived && len(h.Modes) > 0 && !slices.Contains(h.Modes, mode) {
		return fail(InvalidArgument, "mode "+quote(mode)+" is not in the owner's modes for "+provider+": "+strings.Join(h.Modes, ", "))
	}
	c, err := s.adapterCatalog(ctx, cfg, provider, false)
	if err != nil {
		return translate(err, messages{})
	}
	var ids []string
	for _, m := range c.Modes {
		ids = append(ids, m.ID)
	}
	if len(ids) > 0 && !slices.Contains(ids, mode) {
		return fail(InvalidArgument, "The provider "+provider+" does not offer mode "+quote(mode)+". It offers: "+strings.Join(ids, ", ")+".")
	}
	return nil
}
