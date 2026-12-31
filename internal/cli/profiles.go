package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
)

func init() {
	register(
		command{"profile", "check", "Load profiles.json as the daemon would and report errors (--profiles FILE; default <state>/profiles.json)", profileCheck},
		command{"profile", "list", "List the profiles the daemon runs with", profileList},
		command{"profile", "create", "Add a profile to profiles.json through the daemon, in effect at once (NAME, --purpose, --provider, --model, --effort, --mode, --speed, --keep-session, --adapter, --env, --path, --config, --auto-allow)", profileCreate},
		command{"profile", "edit", "Change a profile through the daemon, in effect at once (NAME, the create flags, --unset FIELD)", profileEdit},
		command{"profile", "remove", "Remove a profile through the daemon; contexts it started keep their settings (NAME)", profileRemove},
		command{"provider", "set", "Create or change a providers entry: adapter, binary, defaults and limits (NAME, --adapter, --env, --path, --model, --effort, --speed, --models, --efforts, --modes, --unset FIELD)", providerSet},
		command{"provider", "remove", "Remove a providers entry (NAME)", providerRemove},
	)
}

// profileCheck loads the profiles file through the daemon's own load path
// (serveProfiles), so it fails exactly when daemon serve would. A missing
// default file is reported, not an error, as at serve.
func profileCheck(_ context.Context, e *env, args []string) error {
	f := e.flags("profile check", unscoped)
	file := f.String("profiles", "", "profiles file (default <state>/profiles.json, the only file the service reads)")
	if err := f.parse(args); err != nil {
		return err
	}
	if _, err := serveProfiles(e.plugins, e.stdout, e.dir, *file); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, "the profiles load")
	return nil
}

// profileList prints the daemon's profiles.
func profileList(ctx context.Context, e *env, args []string) error {
	f := e.flags("profile list", ownerOnly)
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	list, err := c.Providers(ctx, "")
	if err != nil {
		return err
	}
	return f.print(list.Profiles, func(w io.Writer) {
		if list.ProfilesError != "" {
			fmt.Fprintf(w, "the profiles file does not load now; the daemon runs with the profiles it loaded last: %s\n", list.ProfilesError)
		}
		if len(list.Profiles) == 0 {
			fmt.Fprintln(w, "no profiles; create one with cuejack profile create NAME")
			return
		}
		tw := table(w, "PROFILE", "PROVIDER", "AVAILABLE", "PREFILL", "PURPOSE")
		for _, p := range list.Profiles {
			available := yes(p.Available && p.Enabled)
			if p.Unavailable != "" {
				available = "no: " + p.Unavailable
			} else if !p.Enabled {
				available = "no: turned off"
			}
			row(tw, p.Name, cmp.Or(p.Provider, "generic"), available, settings(p.Prefill), firstLine(p.Purpose))
		}
		tw.Flush()
		// The tools each profile allows without asking, and what a generic
		// profile's agent offered its last session.
		for _, p := range list.Profiles {
			if len(p.AutoAllow) > 0 {
				fmt.Fprintf(w, "%s allows without asking: %s\n", p.Name, strings.Join(p.AutoAllow, ", "))
			}
			if c := p.Catalog; c != nil {
				fmt.Fprintf(w, "%s offered at its last session (%s): %s\n", p.Name, c.ProbedAt, offeredLine(c))
			}
		}
	})
}

// offeredLine lists a generic profile's catalog: models (the one in effect
// marked), the efforts of that model, and modes.
func offeredLine(c *service.AdapterCatalog) string {
	var models, efforts, modes []string
	for _, m := range c.Models {
		if m.ID == c.DefaultModel {
			models = append(models, m.ID+" (in effect)")
			efforts = m.Efforts
		} else {
			models = append(models, m.ID)
		}
	}
	for _, m := range c.Modes {
		modes = append(modes, m.ID)
	}
	return "models " + cmp.Or(strings.Join(models, ", "), "-") + "; efforts " + cmp.Or(strings.Join(efforts, ", "), "-") +
		"; modes " + cmp.Or(strings.Join(modes, ", "), "-")
}

// profileFlags are the fields of profile create and edit.
type profileFlags struct {
	purpose, provider, model, effort, mode, speed, path, config *string
	keepSession                                                 optBool
	adapter, env, unset, autoAllow                              list
}

func addProfileFlags(f *flags, edit bool) *profileFlags {
	p := &profileFlags{
		purpose:  f.String("purpose", "", "what the profile is for (required at create)"),
		provider: f.String("provider", "", "provider name, from cuejack provider list; omit for a generic ACP profile"),
		model:    f.String("model", "", "model"),
		effort:   f.String("effort", "", "effort (the thought level)"),
		mode:     f.String("mode", "", "mode"),
		speed:    f.String("speed", "", "speed tier"),
		path:     f.String("path", "", "the harness binary"),
		config:   f.String("config", "", "harness settings as a JSON object"),
	}
	f.Var(&p.keepSession, "keep-session", "keep the harness session of a context the profile starts when it closes; --keep-session=false deletes it")
	f.Var(&p.adapter, "adapter", "the adapter command, one argument per flag (repeatable)")
	f.Var(&p.env, "env", "an adapter environment variable NAME=VALUE, with --adapter; alone only for a provider that is its own adapter (repeatable)")
	f.Var(&p.autoAllow, "auto-allow", "a tool name, exactly as the adapter sends it, whose permission requests the profile's sessions allow without asking (repeatable; on edit the names replace the list)")
	if edit {
		f.Var(&p.unset, "unset", "remove a field: "+strings.Join([]string{"provider", "model", "effort", "mode", "speed", "keepSession", "adapter", "path", "config", "autoAllow"}, ", ")+" (repeatable)")
	}
	return p
}

func (p *profileFlags) write(name string) (service.ProfileWrite, error) {
	in := service.ProfileWrite{Name: name, Purpose: *p.purpose, Provider: *p.provider, Model: *p.model,
		Effort: *p.effort, Mode: *p.mode, Speed: *p.speed, KeepSession: p.keepSession.v, Path: *p.path, Unset: p.unset, AutoAllow: p.autoAllow}
	adapter, err := adapterFlags(p.adapter, p.env)
	if err != nil {
		return in, err
	}
	in.Adapter = adapter
	if *p.config != "" {
		if !json.Valid([]byte(*p.config)) {
			return in, fmt.Errorf("--config is not valid JSON")
		}
		in.Config = json.RawMessage(*p.config)
	}
	return in, nil
}

// adapterFlags is the adapter --adapter and --env give, or nil.
func adapterFlags(command, env list) (*host.AdapterCommand, error) {
	if len(command) == 0 && len(env) == 0 {
		return nil, nil
	}
	a := &host.AdapterCommand{Command: command}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("--env %q: give NAME=VALUE", kv)
		}
		if a.Env == nil {
			a.Env = map[string]string{}
		}
		a.Env[k] = v
	}
	return a, nil
}

func profileCreate(ctx context.Context, e *env, args []string) error {
	return profileWrite(ctx, e, args, "profile create", false)
}

func profileEdit(ctx context.Context, e *env, args []string) error {
	return profileWrite(ctx, e, args, "profile edit", true)
}

// profileWrite creates or edits a profile through the daemon, on the owner
// socket.
func profileWrite(ctx context.Context, e *env, args []string, name string, edit bool) error {
	f := e.flags(name, ownerOnly)
	profile := f.idFlag("name", "the profile's name")
	p := addProfileFlags(f, edit)
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*profile, "name"); err != nil {
		return err
	}
	in, err := p.write(*profile)
	if err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	var out service.ProfilesChange
	if edit {
		out, err = c.EditProfile(ctx, in)
	} else {
		out, err = c.CreateProfile(ctx, in)
	}
	if err != nil {
		return err
	}
	verb := map[bool]string{false: "created", true: "changed"}[edit]
	return f.print(out, func(w io.Writer) { showChange(w, "profile "+out.Profile+" "+verb, out) })
}

func profileRemove(ctx context.Context, e *env, args []string) error {
	f := e.flags("profile remove", ownerOnly)
	profile := f.idFlag("name", "the profile's name")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*profile, "name"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.RemoveProfile(ctx, *profile)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		showChange(w, "profile "+out.Profile+" removed; contexts it started keep their settings", out)
	})
}

// showChange says what a write did and that the daemon runs with it.
func showChange(w io.Writer, what string, out service.ProfilesChange) {
	fmt.Fprintln(w, what)
	fmt.Fprintf(w, "the daemon runs with it now (%s); new delegations use it, running sessions keep their settings\n", out.Digest)
}

func providerSet(ctx context.Context, e *env, args []string) error {
	f := e.flags("provider set", ownerOnly)
	name := f.idFlag("name", "the provider, from cuejack provider list")
	path := f.String("path", "", "the harness binary")
	model := f.String("model", "", "default model")
	effort := f.String("effort", "", "default effort")
	speed := f.String("speed", "", "default speed tier")
	models := f.String("models", "", "allowed models, comma-separated")
	efforts := f.String("efforts", "", "allowed efforts, comma-separated")
	modes := f.String("modes", "", "allowed modes, comma-separated; they are also the mode ceiling")
	var adapter, env, unset list
	f.Var(&adapter, "adapter", "the adapter command, one argument per flag (repeatable)")
	f.Var(&env, "env", "an adapter environment variable NAME=VALUE, with --adapter; alone only for a provider that is its own adapter (repeatable)")
	f.Var(&unset, "unset", "remove a field: adapter, path, model, effort, speed, models, efforts, modes (repeatable)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*name, "name"); err != nil {
		return err
	}
	a, err := adapterFlags(adapter, env)
	if err != nil {
		return err
	}
	in := service.ProviderWrite{Name: *name, Adapter: a, Path: *path, Model: *model, Effort: *effort, Speed: *speed,
		Models: commaList(*models), Efforts: commaList(*efforts), Modes: commaList(*modes), Unset: unset}
	c := f.client()
	defer c.Close()
	out, err := c.SetProvider(ctx, in)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) { showChange(w, "providers entry "+out.Provider+" written", out) })
}

func providerRemove(ctx context.Context, e *env, args []string) error {
	f := e.flags("provider remove", ownerOnly)
	name := f.idFlag("name", "the provider, from cuejack provider list")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*name, "name"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.RemoveProvider(ctx, *name)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) { showChange(w, "providers entry "+out.Provider+" removed", out) })
}

// commaList splits a comma-separated flag; empty is nil (not changed).
func commaList(v string) []string {
	if v == "" {
		return nil
	}
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
