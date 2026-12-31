package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/procrun"
	"github.com/cuejack/cuejack/internal/redact"
)

// discoveryTimeout bounds one discovery run.
const discoveryTimeout = 2 * time.Minute

// Discover reads what the provider's adapter offers. It runs initialize and
// session/new, then sets each listed model in turn with set_config_option
// and reads the options again, because the efforts and speeds depend on
// the model (a model without the plugin's speed option has the normal
// tier only, harness.SpeedOption). It
// sends no prompt. The
// adapter runs in a new temporary home and working directory with a minimal
// environment, so the owner's home, harness configuration and projects are
// not used or changed; the profile's harness settings (Config) do not apply,
// and the provider's plugin prepares the home (harness.Hosted.HomeEnv,
// PrepareDiscovery).
// On return the adapter's process group and every descendant seen are
// stopped and the temporary directory is removed, also after an error.
func DiscoverCatalog(ctx context.Context, plugins *harness.Registry, p Profile) (cat harness.Catalog, err error) {
	root, err := os.MkdirTemp("", "cuejack-discovery-")
	if err != nil {
		return harness.Catalog{}, err
	}
	defer os.RemoveAll(root)
	home, work := filepath.Join(root, "home"), filepath.Join(root, "work")
	dirs := []string{work, filepath.Join(root, "tmp")}
	for _, kv := range homeEnv(plugins, home) {
		_, dir, _ := strings.Cut(kv, "=")
		dirs = append(dirs, dir)
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return harness.Catalog{}, err
		}
	}
	p.Config = nil
	if p, err = p.Effective(plugins); err != nil {
		return harness.Catalog{}, err
	}
	if h, ok := plugins.Hosted(p.Provider); ok {
		if err := h.PrepareDiscovery(home); err != nil {
			return harness.Catalog{}, err
		}
	}
	env, err := discoveryEnv(plugins, p, root, home, os.Environ())
	if err != nil {
		return harness.Catalog{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	var out harness.Catalog
	if p.Path != "" {
		out.Harness = binaryVersion(ctx, p.Path, env, work)
	}
	cmd := exec.Command(p.Adapter.Command[0], p.Adapter.Command[1:]...)
	cmd.Dir, cmd.Env = work, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return harness.Catalog{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return harness.Catalog{}, err
	}
	if err := cmd.Start(); err != nil {
		return harness.Catalog{}, err
	}
	run := newDiscoveryRun(cmd, stdin, stdout)
	// Cancellation does not wait for a blocked write: it closes the pipes
	// and kills the group, which ends the write (the Link.Call pattern).
	stopAbort := context.AfterFunc(ctx, run.abort)
	defer func() {
		stopAbort()
		if cerr := run.stop(); cerr != nil {
			err = errors.Join(err, cerr)
		}
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			cat = harness.Catalog{}
		}
	}()
	c := acp.NewClient(stdout, stdin, nil)
	// An adapter's answer is named by its stage and code only: the discovery
	// log and the stored failure never get its text, nor a listed model's id.
	init, err := c.Initialize(ctx, clientInfo)
	if err != nil {
		return harness.Catalog{}, redact.Op("initialize", err)
	}
	if init.AgentInfo != nil {
		out.Adapter = init.AgentInfo.Name + "@" + init.AgentInfo.Version
	}
	s, err := c.NewSession(ctx, acp.NewSessionRequest{Cwd: work, McpServers: []acp.StdioServer{}})
	if err != nil {
		return harness.Catalog{}, redact.Op("session/new", err)
	}
	run.observe()
	offered := offeredCatalog(s.ConfigOptions, s.Modes)
	out.DefaultMode, out.Modes, out.DefaultModel = offered.DefaultMode, offered.Modes, offered.DefaultModel
	model := category(s.ConfigOptions, "model")
	if model == nil {
		return out, nil
	}
	for _, m := range offered.Models {
		m.Efforts = []string{}
		raw, err := c.SetConfigOption(ctx, acp.SetConfigOptionRequest{SessionID: s.SessionID, ConfigID: model.ID, Value: m.ID}, nil)
		if err != nil {
			return harness.Catalog{}, redact.Op("set model", err)
		}
		var answer struct {
			ConfigOptions []acp.ConfigOption `json:"configOptions"`
		}
		if err := json.Unmarshal(raw, &answer); err != nil {
			return harness.Catalog{}, redact.Op("set model", err)
		}
		if e := category(answer.ConfigOptions, "thought_level"); e != nil {
			m.Efforts = e.Values()
			m.DefaultEffort = currentValue(*e)
		}
		if speed := speedOption(plugins, p.Provider); speed != nil {
			m.Speeds = []string{harness.SpeedNormal}
			if o := category(present(answer.ConfigOptions, speed), "speed"); o != nil {
				for _, tier := range o.Values() {
					if tier != harness.SpeedNormal {
						m.Speeds = append(m.Speeds, tier)
					}
				}
			}
		}
		out.Models = append(out.Models, m)
		run.observe()
	}
	return out, nil
}

// offeredCatalog is what one session/new answer (or a later report of
// the session's options) lists: its modes, the mode and model in effect,
// and the models without their efforts.
func offeredCatalog(options []acp.ConfigOption, modes *acp.ModeState) harness.Catalog {
	var out harness.Catalog
	if m := category(options, "mode"); m != nil {
		out.DefaultMode = currentValue(*m)
		for _, ch := range choices(m.Options) {
			out.Modes = append(out.Modes, harness.Choice{ID: ch.Value, Name: ch.Name, Description: ch.Description})
		}
	} else if modes != nil {
		out.DefaultMode = modes.CurrentModeID
		for _, m := range modes.AvailableModes {
			out.Modes = append(out.Modes, harness.Choice{ID: m.ID, Name: m.Name, Description: m.Description})
		}
	}
	if model := category(options, "model"); model != nil {
		out.DefaultModel = currentValue(*model)
		for _, ch := range choices(model.Options) {
			out.Models = append(out.Models, harness.CatalogModel{ID: ch.Value, Name: ch.Name, Description: ch.Description})
		}
	}
	return out
}

// SessionCatalog is the catalog of a session's recorded configuration
// ({"configOptions": [...], "modes": {...}}, as the ledger keeps it): what
// the adapter offered that session, with no discovery run. Only the model in
// effect has its efforts; another model's are not known (nil), as efforts can
// depend on the model. ok is false when the configuration lists no model and
// no mode.
func SessionCatalog(config []byte) (cat harness.Catalog, ok bool) {
	var raw struct {
		ConfigOptions []acp.ConfigOption `json:"configOptions"`
		Modes         *acp.ModeState     `json:"modes"`
	}
	if json.Unmarshal(config, &raw) != nil {
		return harness.Catalog{}, false
	}
	cat = offeredCatalog(raw.ConfigOptions, raw.Modes)
	if e := category(raw.ConfigOptions, "thought_level"); e != nil {
		for i := range cat.Models {
			if cat.Models[i].ID == cat.DefaultModel {
				cat.Models[i].Efforts, cat.Models[i].DefaultEffort = e.Values(), currentValue(*e)
			}
		}
	}
	return cat, len(cat.Models) > 0 || len(cat.Modes) > 0
}

func category(options []acp.ConfigOption, name string) *acp.ConfigOption {
	for i := range options {
		if options[i].Category == name {
			return &options[i]
		}
	}
	return nil
}

func currentValue(o acp.ConfigOption) string {
	var v string
	_ = json.Unmarshal(o.CurrentValue, &v)
	return v
}

// discoveryAllowed are the daemon variables a discovery run keeps, with any
// LC_* locale variable.
var discoveryAllowed = []string{"PATH", "LANG", "TZ", "TERM", "USER", "LOGNAME", "SHELL"}

// ownerSpecific reports whether a variable names an account or the owner's
// own configuration: credentials, a home, a configuration or data path, or
// a provider's or cloud's settings. A discovery run never passes one on.
func ownerSpecific(plugins *harness.Registry, name string) bool {
	u := strings.ToUpper(name)
	switch u {
	case "HOME", "TMPDIR", "TMP", "TEMP", "USERPROFILE", "PWD":
		return true
	}
	for _, suffix := range []string{"_HOME", "_CONFIG_DIR"} {
		if strings.HasSuffix(u, suffix) {
			return true
		}
	}
	prefixes := []string{"XDG_", "AWS_", "AZURE_", "GOOGLE_", "GCLOUD_", "CLOUDSDK_", "GH_", "GITHUB_"}
	for _, name := range plugins.HostedNames() {
		h, _ := plugins.Hosted(name)
		prefixes = append(prefixes, h.OwnerEnvPrefixes()...)
	}
	for _, prefix := range prefixes {
		if strings.HasPrefix(u, prefix) {
			return true
		}
	}
	for _, part := range []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "AUTH", "CREDENTIAL", "COOKIE"} {
		if strings.Contains(u, part) {
			return true
		}
	}
	return false
}

// discoveryEnv is a discovery run's environment, built from an allow-list:
// the daemon's PATH, locale and terminal variables; the profile's adapter
// env without any owner-specific variable (ownerSpecific); the variables
// Cuejack sets itself (the role marker, each plugin's LaunchEnvNames); and,
// last, the temporary HOME, every plugin's HomeEnv under it, TMPDIR and
// every plugin's TempEnv at that TMPDIR, which nothing before them can set.
func discoveryEnv(plugins *harness.Registry, p Profile, root, home string, daemon []string) ([]string, error) {
	var base []string
	for _, kv := range daemon {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(discoveryAllowed, name) || strings.HasPrefix(name, "LC_") {
			base = append(base, kv)
		}
	}
	adapter := map[string]string{}
	for k, v := range p.Adapter.Env {
		if !ownerSpecific(plugins, k) {
			adapter[k] = v
		}
	}
	p.Adapter.Env = adapter
	env, err := p.AdapterEnv(plugins, root, base, nil)
	if err != nil {
		return nil, err
	}
	tmp := filepath.Join(root, "tmp")
	last := append(append(append([]string{"HOME=" + home}, homeEnv(plugins, home)...), "TMPDIR="+tmp), tempEnv(plugins, tmp)...)
	own := map[string]bool{harness.EnvRole: true}
	for _, name := range plugins.HostedNames() {
		h, _ := plugins.Hosted(name)
		for _, v := range h.LaunchEnvNames() {
			own[v] = true
		}
	}
	out := env[:0:0]
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if own[name] || slices.Contains(discoveryAllowed, name) || strings.HasPrefix(name, "LC_") || hasKey(adapter, name) {
			out = append(out, kv)
		}
	}
	return override(out, last), nil
}

// tempEnv points every hosted plugin's harness that has a temporary
// directory variable of its own (harness.TempEnver) at tmp.
func tempEnv(plugins *harness.Registry, tmp string) []string {
	var out []string
	for _, name := range plugins.HostedNames() {
		h, _ := plugins.Hosted(name)
		if t, ok := h.(harness.TempEnver); ok {
			out = append(out, t.TempEnv(tmp)...)
		}
	}
	return out
}

// homeEnv points every hosted plugin's harness at its configuration under
// home (harness.Hosted.HomeEnv), whichever provider runs.
func homeEnv(plugins *harness.Registry, home string) []string {
	var out []string
	for _, name := range plugins.HostedNames() {
		h, _ := plugins.Hosted(name)
		out = append(out, h.HomeEnv(home)...)
	}
	return out
}

func hasKey(m map[string]string, k string) bool {
	_, ok := m[k]
	return ok
}

// binaryVersion is the first line of `bin --version`, or "" (unknown) when it
// fails or is cut off. It runs through RunGroup: its group is killed at the
// deadline and again when it is reaped, so a helper it left behind does not
// outlive the check, and its output is read within the same deadline. A
// helper outside the group that still holds the output at the deadline
// leaves the version unknown, and one line says so. An unknown version only
// makes the fingerprint differ next time.
func binaryVersion(ctx context.Context, bin string, env []string, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env, cmd.Dir, cmd.Stdout = env, dir, &out
	err := procrun.RunGroup(ctx, cmd)
	if errors.Is(err, procrun.ErrOutputIncomplete) {
		fmt.Fprintf(os.Stderr, "cuejack discovery: the output of %s --version was not read to the end in time; the version is unknown\n", bin)
	}
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(out.String()), "\n")
	return line
}

// discoveryRun is one discovery adapter and every descendant seen while it
// ran, recorded by pid and start time.
type discoveryRun struct {
	cmd    *exec.Cmd
	pipes  []io.Closer
	mu     sync.Mutex
	seen   []Proc
	missed error // a snapshot that failed: a descendant may be unseen
	done   chan struct{}
}

func newDiscoveryRun(cmd *exec.Cmd, pipes ...io.Closer) *discoveryRun {
	r := &discoveryRun{cmd: cmd, pipes: pipes, done: make(chan struct{})}
	go func() {
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-r.done:
				return
			case <-tick.C:
				r.observe()
			}
		}
	}()
	return r
}

// observe records the adapter's descendants as they are now.
func (r *discoveryRun) observe() {
	list, err := descendants(r.cmd.Process.Pid)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.missed = errors.Join(r.missed, err)
		return
	}
	for _, d := range list {
		if !slices.Contains(r.seen, d) {
			r.seen = append(r.seen, d)
		}
	}
}

// abort ends the run at once: the pipes close and the adapter's group is
// killed, so a write the adapter does not read returns. The adapter is not
// reaped yet, so its group id still belongs to it.
func (r *discoveryRun) abort() {
	for _, c := range r.pipes {
		_ = c.Close()
	}
	_ = syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL)
}

// stop kills the adapter, its group and every descendant seen (identity
// checked before each signal), reaps it, and confirms they are gone: a
// process is gone only when kill(pid, 0) answers ESRCH (psPIDs). Anything it
// cannot confirm is an error saying why.
func (r *discoveryRun) stop() error {
	r.observe()
	close(r.done)
	pid := r.cmd.Process.Pid
	r.abort()
	r.mu.Lock()
	seen, missed := slices.Clone(r.seen), r.missed
	r.mu.Unlock()
	var problems []error
	if missed != nil {
		problems = append(problems, fmt.Errorf("a descendant snapshot failed, so a process may be unseen: %w", missed))
	}
	if skipped, err := SignalIdentified(seen, syscall.SIGKILL, true); err != nil || skipped > 0 {
		problems = append(problems, fmt.Errorf("%d descendants could not be checked before the kill: %v", skipped, err))
	}
	exited := make(chan struct{})
	go func() { _ = r.cmd.Wait(); close(exited) }()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		problems = append(problems, fmt.Errorf("the adapter (pid %d) did not exit", pid))
	}
	if !waitGroupGone(pid, 5*time.Second) {
		problems = append(problems, fmt.Errorf("the adapter's process group %d is still running", pid))
	}
	left, err := waitGone(seen, 5*time.Second)
	if err != nil {
		problems = append(problems, fmt.Errorf("its descendants cannot be checked: %w", err))
	} else if len(left) > 0 {
		problems = append(problems, fmt.Errorf("%d descendants are still running (first pid %d)", len(left), left[0].PID))
	}
	if len(problems) > 0 {
		return fmt.Errorf("cleanup could not be confirmed: %w", errors.Join(problems...))
	}
	return nil
}
