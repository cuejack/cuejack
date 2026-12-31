package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/host"
)

// ProfileWrite creates or changes one profile in the daemon's profiles file. An
// empty field is not changed; Unset removes keys.
type ProfileWrite struct {
	Name        string `json:"name"`
	Purpose     string `json:"purpose,omitempty"`
	Provider    string `json:"provider,omitempty"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Speed       string `json:"speed,omitempty"`
	KeepSession *bool  `json:"keepSession,omitempty"`
	// AutoAllow, when given, replaces the profile's list of tool names
	// whose permission requests its sessions answer without asking.
	AutoAllow []string `json:"autoAllow,omitempty"`
	// The adapter (command, env), the harness binary and the harness
	// settings.
	Adapter *host.AdapterCommand `json:"adapter,omitempty"`
	Path    string               `json:"path,omitempty"`
	Config  json.RawMessage      `json:"config,omitempty"`
	Unset   []string             `json:"unset,omitempty"`
}

// ProviderWrite creates or changes one providers entry. An empty field or
// nil list is not changed; Unset removes keys.
type ProviderWrite struct {
	Name    string               `json:"name"`
	Adapter *host.AdapterCommand `json:"adapter,omitempty"`
	Path    string               `json:"path,omitempty"`
	Model   string               `json:"model,omitempty"`
	Effort  string               `json:"effort,omitempty"`
	Speed   string               `json:"speed,omitempty"`
	Models  []string             `json:"models,omitempty"`
	Efforts []string             `json:"efforts,omitempty"`
	Modes   []string             `json:"modes,omitempty"`
	Unset   []string             `json:"unset,omitempty"`
}

// ProfilesChange is the result of a write: what changed and the digest of
// the file the daemon now runs with.
type ProfilesChange struct {
	Profile  string `json:"profile,omitempty"`
	Provider string `json:"provider,omitempty"`
	Removed  bool   `json:"removed,omitempty"`
	Digest   string `json:"profilesDigest"`
}

// The keys a write sets on a profile and on a providers entry. Other keys
// (permissions, worktreeRoot) stay hand edits, kept as written.
var (
	profileKeys  = []string{"purpose", "provider", "model", "effort", "mode", "speed", "keepSession", "adapter", "path", "config", "autoAllow"}
	providerKeys = []string{"adapter", "path", "model", "effort", "speed", "models", "efforts", "modes"}
)

// CreateProfile adds a profile to the daemon's profiles file.
func (s *Service) CreateProfile(ctx context.Context, role Role, in ProfileWrite) (ProfilesChange, error) {
	if len(in.Unset) > 0 {
		return ProfilesChange{}, fail(InvalidArgument, "unset applies only to an edit")
	}
	return s.writeProfile(ctx, role, in, true)
}

// EditProfile changes a profile of the daemon's profiles file.
func (s *Service) EditProfile(ctx context.Context, role Role, in ProfileWrite) (ProfilesChange, error) {
	return s.writeProfile(ctx, role, in, false)
}

// RemoveProfile removes a profile from the daemon's profiles file. Contexts
// it started keep their configuration snapshot.
func (s *Service) RemoveProfile(ctx context.Context, role Role, name string) (ProfilesChange, error) {
	if err := require(role, Owner, "changing profiles"); err != nil {
		return ProfilesChange{}, err
	}
	c := host.EntryChange{Name: name, Remove: true}
	digest, err := s.updateProfiles(func(old []byte) ([]byte, error) { return host.ChangeProfile(old, c) })
	if err != nil {
		return ProfilesChange{}, err
	}
	return ProfilesChange{Profile: name, Removed: true, Digest: digest}, nil
}

func (s *Service) writeProfile(ctx context.Context, role Role, in ProfileWrite, create bool) (ProfilesChange, error) {
	if err := require(role, Owner, "changing profiles"); err != nil {
		return ProfilesChange{}, err
	}
	if in.Provider != "" && !slices.Contains(s.plugins.HostedNames(), in.Provider) {
		return ProfilesChange{}, fail(InvalidArgument, "unknown provider "+quote(in.Provider)+"; providers are "+strings.Join(s.plugins.HostedNames(), ", "))
	}
	set := map[string]any{"purpose": in.Purpose, "provider": in.Provider, "model": in.Model, "effort": in.Effort,
		"mode": in.Mode, "speed": in.Speed, "path": in.Path}
	if in.KeepSession != nil {
		set["keepSession"] = *in.KeepSession
	}
	if in.Adapter != nil {
		set["adapter"] = in.Adapter
	}
	if in.Config != nil {
		set["config"] = in.Config
	}
	if in.AutoAllow != nil {
		set["autoAllow"] = in.AutoAllow
	}
	change, err := entryChange(in.Name, set, in.Unset, profileKeys)
	if err != nil {
		return ProfilesChange{}, err
	}
	change.Create = create
	st, err := s.store.Settings(ctx)
	if err != nil {
		return ProfilesChange{}, translate(err, messages{})
	}
	digest, err := s.updateProfiles(func(old []byte) ([]byte, error) {
		next, err := host.ChangeProfile(old, change)
		if err != nil {
			return nil, err
		}
		if err := host.CheckAdapterWhole(s.plugins, next, in.Name, ""); err != nil {
			return nil, fail(InvalidArgument, err.Error())
		}
		return next, s.checkProfile(next, in.Name, st.DefaultModes)
	})
	if err != nil {
		return ProfilesChange{}, err
	}
	return ProfilesChange{Profile: in.Name, Digest: digest}, nil
}

// SetProvider creates or changes a providers entry.
func (s *Service) SetProvider(ctx context.Context, role Role, in ProviderWrite) (ProfilesChange, error) {
	if err := require(role, Owner, "changing a providers entry"); err != nil {
		return ProfilesChange{}, err
	}
	if !slices.Contains(s.plugins.HostedNames(), in.Name) {
		return ProfilesChange{}, fail(InvalidArgument, "unknown provider "+quote(in.Name)+"; providers are "+strings.Join(s.plugins.HostedNames(), ", "))
	}
	set := map[string]any{"path": in.Path, "model": in.Model, "effort": in.Effort, "speed": in.Speed}
	for k, v := range map[string][]string{"models": in.Models, "efforts": in.Efforts, "modes": in.Modes} {
		if v != nil {
			set[k] = v
		}
	}
	if in.Adapter != nil {
		set["adapter"] = in.Adapter
	}
	change, err := entryChange(in.Name, set, in.Unset, providerKeys)
	if err != nil {
		return ProfilesChange{}, err
	}
	digest, err := s.updateProfiles(func(old []byte) ([]byte, error) {
		next, err := host.ChangeProvider(old, change)
		if err != nil {
			return nil, err
		}
		if err := host.CheckAdapterWhole(s.plugins, next, "", in.Name); err != nil {
			return nil, fail(InvalidArgument, err.Error())
		}
		return next, nil
	})
	if err != nil {
		return ProfilesChange{}, err
	}
	return ProfilesChange{Provider: in.Name, Digest: digest}, nil
}

// RemoveProvider removes a providers entry. Profiles that take their
// adapter from it then fail to load, and the file stays as it is.
func (s *Service) RemoveProvider(ctx context.Context, role Role, name string) (ProfilesChange, error) {
	if err := require(role, Owner, "removing a providers entry"); err != nil {
		return ProfilesChange{}, err
	}
	change := host.EntryChange{Name: name, Remove: true}
	digest, err := s.updateProfiles(func(old []byte) ([]byte, error) { return host.ChangeProvider(old, change) })
	if err != nil {
		return ProfilesChange{}, err
	}
	return ProfilesChange{Provider: name, Removed: true, Digest: digest}, nil
}

// ProfilesDigest is the digest of the profiles the daemon runs with, after a
// load of a changed file; empty for a configuration given in memory.
func (s *Service) ProfilesDigest() string { return s.profiles.Config().Digest }

// ReloadsProfiles reports whether the daemon loads its profiles file again when
// it changes: it has one, not a configuration in memory.
func (s *Service) ReloadsProfiles() bool { return s.profiles.Path() != "" }

// entryChange turns the given fields into an entry change, refusing an
// unknown key.
func entryChange(name string, set map[string]any, unset, allowed []string) (host.EntryChange, error) {
	if name == "" {
		return host.EntryChange{}, fail(InvalidArgument, "name is required")
	}
	c := host.EntryChange{Name: name, Set: map[string]json.RawMessage{}}
	check := func(key string) error {
		if slices.Contains(allowed, key) {
			return nil
		}
		return fail(InvalidArgument, "unknown field "+quote(key)+"; the fields are "+strings.Join(allowed, ", "))
	}
	for k, v := range set {
		if s, ok := v.(string); ok && s == "" {
			continue
		}
		if err := check(k); err != nil {
			return host.EntryChange{}, err
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return host.EntryChange{}, fail(InvalidArgument, k+": "+err.Error())
		}
		c.Set[k] = raw
	}
	for _, k := range unset {
		if err := check(k); err != nil {
			return host.EntryChange{}, err
		}
		if _, ok := c.Set[k]; ok {
			return host.EntryChange{}, fail(InvalidArgument, k+" is both set and unset")
		}
		if k == "purpose" {
			return host.EntryChange{}, fail(InvalidArgument, "purpose is required, so it cannot be unset")
		}
		c.Unset = append(c.Unset, k)
	}
	return c, nil
}

// checkProfile checks the changed profile in the file next as delegate checks a
// call that names it and nothing else.
func (s *Service) checkProfile(next []byte, name string, ownerModes map[string]string) error {
	cfg, err := host.ParseConfig(s.plugins, next, s.profiles.Path())
	if err != nil {
		return fail(InvalidArgument, err.Error())
	}
	cfg.Seeds = s.cfg().Seeds
	if _, err := cfg.Resolve(s.plugins, name, "", host.Options{}, ownerModes); err != nil {
		return fail(InvalidArgument, err.Error())
	}
	return nil
}

// updateProfiles writes the daemon's profiles file and returns the digest
// it runs with afterwards, mapping the file's errors to service errors.
func (s *Service) updateProfiles(edit func(old []byte) ([]byte, error)) (string, error) {
	if s.profiles.Path() == "" {
		return "", fail(Unavailable, "the daemon has no profiles file, so it cannot change profiles")
	}
	_, err := s.profiles.Update(edit)
	var e *Error
	switch {
	case errors.Is(err, atomicfile.ErrNotDurable):
		// The edit is in place and loaded; a retry would conflict with it. Only
		// a crash can still lose it.
		s.logf("profiles: %v", err)
		return s.profiles.Config().Digest, nil
	case err == nil:
		return s.profiles.Config().Digest, nil
	case errors.As(err, &e):
		return "", e
	case errors.Is(err, host.ErrProfilesChanged):
		return "", fail(Conflict, err.Error())
	case errors.Is(err, host.ErrNoProfile), errors.Is(err, host.ErrNoProvider):
		return "", fail(NotFound, err.Error())
	case errors.Is(err, host.ErrProfileExists):
		return "", fail(Conflict, err.Error()+". Edit it, or choose another name")
	}
	return "", fail(InvalidArgument, err.Error())
}
