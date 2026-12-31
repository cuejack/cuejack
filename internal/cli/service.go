package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/supervisor"
)

func init() {
	register(
		command{"service", "install", "Install and start the daemon as a user service (launchd on macOS, systemd on Linux)", serviceInstall},
		command{"service", "uninstall", "Stop the service and remove its unit; the state directory stays", serviceUninstall},
		command{"service", "start", "Start the installed service", serviceStart},
		command{"service", "stop", "Stop the service until the next start or login", serviceStop},
		command{"service", "restart", "Restart the daemon with SIGTERM (after a binary upgrade); hosts keep running", serviceRestart},
		command{"service", "status", "Show the service, its unit and the daemon's health", serviceStatus},
	)
}

// manager is the service manager of this platform for the owner.
func (e *env) manager() (supervisor.Manager, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return supervisor.Manager{}, err
	}
	return supervisor.New(runtime.GOOS, home, os.Getenv("XDG_CONFIG_HOME"), os.Getuid())
}

// unit is what this binary would install for this state directory, with
// this shell's PATH, which the adapters need.
func (e *env) unit() (supervisor.Unit, error) {
	bin, err := integration.Self()
	if err != nil {
		return supervisor.Unit{}, err
	}
	if bin, err = filepath.Abs(bin); err != nil {
		return supervisor.Unit{}, err
	}
	if runtime.GOOS == "darwin" {
		bin, _ = supervisor.BundleBinary(bin)
	}
	home, err := os.UserHomeDir()
	return supervisor.Unit{Binary: bin, StateDir: e.dir, Home: home, Path: os.Getenv("PATH")}, err
}

// health asks the daemon of this state directory on the owner socket, briefly.
func (e *env) health(ctx context.Context) (map[string]string, error) { return health(ctx, e.dir) }

// health asks the daemon of dir on the owner socket, briefly. An answer
// means a daemon holds dir's lock: it opens its sockets only after.
func health(ctx context.Context, dir string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c := local.NewClient(dir, service.Owner)
	defer c.Close()
	return c.Health(ctx)
}

// daemonLine says why the daemon of dir gave no answer.
func daemonLine(dir string, err error) string {
	var we *local.WireError
	switch {
	case errors.Is(err, local.ErrSlow):
		return "slow to answer at " + dir + "; try again"
	case errors.As(err, &we):
		// It answered: a daemon of another build.
		return "running, of another build: " + we.Error()
	}
	return "not reachable at " + dir + "; start it with cuejack daemon serve"
}

// refuseUnmanaged fails when a daemon answers for this state directory but
// the service runs none for it: it was started by hand, holds the daemon lock, and
// the service's daemon could not start beside it. The daemon lock is not
// probed: a probe could make a daemon that is starting fail.
func (e *env) refuseUnmanaged(ctx context.Context, m supervisor.Manager) error {
	s, err := m.Status(ctx)
	if err != nil {
		return err
	}
	if s.PID != 0 && s.StateDir == e.dir {
		return nil // the service runs this state directory's daemon
	}
	_, err = e.health(ctx)
	var we *local.WireError
	switch {
	case err == nil, errors.As(err, &we):
		return fmt.Errorf("a daemon that the service did not start is serving %s; stop it first (Ctrl-C in its terminal), then run this again", e.dir)
	case errors.Is(err, local.ErrSlow):
		return fmt.Errorf("a daemon that the service did not start is serving %s and is slow to answer; stop it first (Ctrl-C in its terminal), then run this again", e.dir)
	case local.NoDaemon(err):
		return nil
	}
	return fmt.Errorf("cannot tell whether a daemon serves %s: its socket gave no usable answer; check it with cuejack daemon status, then run this again", e.dir)
}

// serves says why this build cannot serve stateDir: it makes the start of
// `daemon serve` on a copy, and changes nothing there.
func (e *env) serves(ctx context.Context, stateDir string) error {
	if _, err := serveProfiles(e.plugins, io.Discard, stateDir, ""); err != nil {
		return fmt.Errorf("the profiles do not load, so the service would not start; fix the file and run cuejack profile check: %w", err)
	}
	if err := local.CheckState(stateDir); err != nil {
		return err
	}
	return local.Rehearse(ctx, stateDir, local.Options{Harnesses: e.plugins})
}

// preflightWait bounds a start on a copy: a large ledger is copied and migrated.
const preflightWait = 5 * time.Minute

// preflight asks binary, before the service starts it, whether it can serve
// stateDir: one that cannot would exit at once, and launchd or systemd would
// start it again and again. This binary answers in-process; another, or the
// file at the path of a resident process, runs `__serves`. Its words can hold
// the owner's own text: they are for a terminal, never for a log.
func (e *env) preflight(ctx context.Context, binary, stateDir string) error {
	self, err := integration.Self()
	if err != nil {
		return err
	}
	if self, err = filepath.Abs(self); err != nil {
		return err
	}
	if binary == self && !e.resident {
		return e.serves(ctx, stateDir)
	}
	ctx, cancel := context.WithTimeout(ctx, preflightWait)
	defer cancel()
	if out, err := exec.CommandContext(ctx, binary, "--state-dir", stateDir, "__serves").CombinedOutput(); err != nil {
		why := strings.TrimPrefix(strings.TrimSpace(string(out)), "cuejack: ")
		return errors.New(host.OneLine(cmp.Or(why, binary+" gave no reason: "+err.Error()), 2000))
	}
	return nil
}

func (e *env) serviceFlags(name string, args []string) (*flags, supervisor.Manager, error) {
	f := e.flags("service "+name, unscoped)
	if err := f.parse(args); err != nil {
		return nil, supervisor.Manager{}, err
	}
	m, err := e.manager()
	return f, m, err
}

func serviceInstall(ctx context.Context, e *env, args []string) error {
	f := e.flags("service install", unscoped)
	replace := f.Bool("replace", false, "replace a service installed for another binary or state directory (its daemon stops)")
	if err := f.parse(args); err != nil {
		return err
	}
	_, err := e.installService(ctx, *replace, true)
	return err
}

// installService installs the daemon's service (and on macOS, with menuBar, the
// menu bar job) and reports whether the daemon's unit changed.
func (e *env) installService(ctx context.Context, replace, menuBar bool) (bool, error) {
	m, err := e.manager()
	if err != nil {
		return false, err
	}
	u, err := e.unit()
	if err != nil {
		return false, err
	}
	if runtime.GOOS == "darwin" {
		if _, bundled := supervisor.BundleBinary(u.Binary); bundled {
			if err := m.CheckMenuBarInstall(u, replace); err != nil {
				return false, err
			}
		}
	}
	if err := e.refuseUnmanaged(ctx, m); err != nil {
		return false, err
	}
	if err := e.preflight(ctx, u.Binary, u.StateDir); err != nil {
		return false, err
	}
	changed, err := m.Install(ctx, u, replace)
	if err != nil {
		return false, err
	}
	if runtime.GOOS == "darwin" && menuBar {
		if _, bundled := supervisor.BundleBinary(u.Binary); bundled {
			if _, err := m.InstallMenuBar(ctx, u, replace); err != nil {
				return changed, fmt.Errorf("daemon installed; menu bar install failed (retry service install): %w", err)
			}
			fmt.Fprintf(e.stdout, "menu bar: %s\n", m.MenuBarPath())
		} else {
			fmt.Fprintln(e.stdout, "menu bar: not installed; it is a part of Cuejack.app, and this cuejack runs outside the app")
		}
	}
	if changed {
		fmt.Fprintf(e.stdout, "installed the %s: %s\n", m.Kind(), m.UnitPath())
	} else {
		fmt.Fprintf(e.stdout, "the %s is current: %s\n", m.Kind(), m.UnitPath())
	}
	fmt.Fprintf(e.stdout, "runs %s --state-dir %s daemon serve\nlog: %s\ncheck it with: cuejack service status\n", u.Binary, u.StateDir, u.LogPath())
	return changed, nil
}

func serviceUninstall(ctx context.Context, e *env, args []string) error {
	_, m, err := e.serviceFlags("uninstall", args)
	if err != nil {
		return err
	}
	if err := m.UninstallMenuBar(ctx); err != nil {
		return err
	}
	removed, err := m.Uninstall(ctx)
	if err != nil {
		return err
	}
	if len(removed) == 0 {
		fmt.Fprintf(e.stdout, "the service is not installed (%s is missing)\n", m.UnitPath())
		return nil
	}
	fmt.Fprintf(e.stdout, "stopped the service and removed %s; the state directory %s is unchanged\n", strings.Join(removed, ", "), e.dir)
	return nil
}

func serviceStart(ctx context.Context, e *env, args []string) error {
	_, m, err := e.serviceFlags("start", args)
	if err != nil {
		return err
	}
	if err := e.refuseUnmanaged(ctx, m); err != nil {
		return err
	}
	if err := m.Start(ctx); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, "started the service; check it with: cuejack service status")
	return nil
}

func serviceStop(ctx context.Context, e *env, args []string) error {
	_, m, err := e.serviceFlags("stop", args)
	if err != nil {
		return err
	}
	if err := m.Stop(ctx); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, "stopped the service; it starts again at the next login or with: cuejack service start")
	return nil
}

func serviceRestart(ctx context.Context, e *env, args []string) error {
	_, m, err := e.serviceFlags("restart", args)
	if err != nil {
		return err
	}
	// The daemon that starts is the unit's binary with the unit's state
	// directory, so those two check the file.
	// Only a unit that is not there falls back to this binary and state
	// directory; one that cannot be read stops the restart before any
	// service manager command.
	u, err := m.Installed()
	switch {
	case errors.Is(err, os.ErrNotExist):
		if u.Binary, err = integration.Self(); err != nil {
			return err
		}
		if u.Binary, err = filepath.Abs(u.Binary); err != nil {
			return err
		}
		u.StateDir = e.dir
	case err != nil:
		return fmt.Errorf("cannot read the installed unit, so the restart stops: %w", err)
	}
	bin, dir := u.Binary, u.StateDir
	if err := e.preflight(ctx, bin, dir); err != nil {
		return err
	}
	if err := m.Restart(ctx); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, "restarted the daemon; session hosts keep running and reconnect. Check it with: cuejack service status")
	return nil
}

// ServiceJob is the menu bar's unit and job.
type ServiceJob struct {
	Label  string `json:"label"`
	Unit   string `json:"unit"`
	Loaded bool   `json:"loaded"`
	PID    int    `json:"pid,omitempty"`
}

// ServiceStatus is the JSON view of service status.
type ServiceStatus struct {
	MenuBar   *ServiceJob `json:"menuBar,omitempty"`
	Manager   string      `json:"manager"`
	Unit      string      `json:"unit"`
	Installed bool        `json:"installed"`
	// Current: the unit runs this binary for this state directory.
	Current  bool   `json:"current"`
	SamePath bool   `json:"samePath"`
	Binary   string `json:"binary"`
	StateDir string `json:"stateDir"`
	Loaded   bool   `json:"loaded"`
	PID      int    `json:"pid,omitempty"`
	LastExit string `json:"lastExit,omitempty"`
	Linger   string `json:"linger,omitempty"`
	Daemon   string `json:"daemon"`
	// DaemonBuild is the build version the running daemon answered with;
	// "" for none. An installer waits for it to be its own build.
	DaemonBuild string `json:"daemonBuild,omitempty"`
	// Environment says where the daemon's environment came from, without
	// values; EnvironmentNames lists the names, with --env-names only.
	Environment      string   `json:"environment,omitempty"`
	EnvironmentNames []string `json:"environmentNames,omitempty"`
	// Adapters is the adapter line (adapter status).
	Adapters string `json:"adapters"`
	// Runtime is the daemon's runtime health; RuntimeError says
	// why a reachable daemon did not give it.
	Runtime      *service.RuntimeHealth `json:"runtime,omitempty"`
	RuntimeError string                 `json:"runtimeError,omitempty"`
}

func serviceStatus(ctx context.Context, e *env, args []string) error {
	f := e.flags("service status", unscoped)
	names := f.Bool("env-names", false, "also list the names (never the values) of the variables the daemon took from the login shell")
	if err := f.parse(args); err != nil {
		return err
	}
	m, err := e.manager()
	if err != nil {
		return err
	}
	u, err := e.unit()
	if err != nil {
		return err
	}
	s, err := m.Status(ctx)
	if err != nil {
		return err
	}
	v := ServiceStatus{Manager: s.Service, Unit: s.Unit, Installed: s.Installed,
		Binary: u.Binary, StateDir: u.StateDir, Loaded: s.Loaded, PID: s.PID, LastExit: s.LastExit, Linger: s.Linger}
	if runtime.GOOS == "darwin" {
		ms, err := m.MenuBarStatus(ctx)
		if err != nil {
			return err
		}
		v.MenuBar = &ServiceJob{Label: supervisor.MenuBarLabel, Unit: ms.Unit, Loaded: ms.Loaded, PID: ms.PID}
	}
	if data, err := os.ReadFile(s.Unit); err == nil {
		v.Current, v.SamePath = m.Current(data, u)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if h, err := e.health(ctx); err != nil {
		v.Daemon = daemonLine(e.dir, err)
	} else {
		v.Daemon = "running (api " + h["api"] + ")"
		v.DaemonBuild = h["build"]
		v.Environment = h["environment"]
		if *names && h["environmentNames"] != "" {
			v.EnvironmentNames = strings.Fields(h["environmentNames"])
		}
		if rt, err := e.runtime(ctx); err != nil {
			v.RuntimeError = err.Error()
		} else {
			v.Runtime = &rt
		}
	}
	if st, err := readAdapterStatus(ctx, e.plugins); err != nil {
		v.Adapters = "the adapter set cannot be read: " + err.Error()
	} else {
		v.Adapters = st.Line
	}
	return f.print(v, func(w io.Writer) { printServiceStatus(w, v) })
}

// lingerOff is what a systemd user manager without lingering does.
const lingerOff = "At your last logout, the service and the running executors end. To keep them, run: loginctl enable-linger"

func printServiceStatus(w io.Writer, v ServiceStatus) {
	if v.MenuBar != nil {
		fmt.Fprintf(w, "menu bar: %s, loaded: %s\n", v.MenuBar.Unit, loadedText(v.MenuBar.Loaded, v.MenuBar.PID))
	}
	fmt.Fprintf(w, "service: %s\n", v.Manager)
	switch {
	case !v.Installed:
		fmt.Fprintf(w, "unit: absent (%s); install it with: cuejack service install\n", v.Unit)
	case !v.Current:
		fmt.Fprintf(w, "unit: outdated, it does not run this binary for this state directory: %s\n", v.Unit)
		fmt.Fprintln(w, "  run cuejack service install with the binary and --state-dir it should use")
	default:
		fmt.Fprintf(w, "unit: current: %s\n", v.Unit)
	}
	if v.Installed && !v.SamePath {
		fmt.Fprintln(w, "  its PATH differs from this shell's; service install writes this shell's PATH")
	}
	fmt.Fprintf(w, "binary: %s\nstate: %s\n", v.Binary, v.StateDir)
	fmt.Fprintf(w, "loaded: %s\n", loadedText(v.Loaded, v.PID))
	if v.LastExit != "" {
		fmt.Fprintf(w, "last exit: %s\n", v.LastExit)
	}
	if v.Linger == "no" {
		fmt.Fprintln(w, "linger: off. "+lingerOff)
	}
	fmt.Fprintf(w, "daemon: %s\n", v.Daemon)
	if v.Environment != "" {
		fmt.Fprintf(w, "environment: %s\n", v.Environment)
	}
	if len(v.EnvironmentNames) > 0 {
		fmt.Fprintf(w, "environment names: %s\n", strings.Join(v.EnvironmentNames, " "))
	}
	if v.Adapters != "" {
		fmt.Fprintf(w, "adapters: %s\n", v.Adapters)
	}
	if v.RuntimeError != "" {
		fmt.Fprintf(w, "runtime: not available: %s\n", v.RuntimeError)
	}
	if v.Runtime != nil {
		printRuntime(w, *v.Runtime)
	}
}

// printRuntime writes the daemon's runtime health: one line for
// the process, one for the hosts, and one line for each mismatch.
func printRuntime(w io.Writer, r service.RuntimeHealth) {
	files := fmt.Sprintf("%d open files", r.OpenFiles)
	if r.OpenFiles < 0 {
		files = "open files unknown"
	}
	fmt.Fprintf(w, "runtime: up %s, %d goroutines, heap %s in use of %s from the OS (%s in all), %s\n",
		(time.Duration(r.UptimeSeconds) * time.Second).String(), r.Goroutines,
		megabytes(int64(r.HeapInUse)), megabytes(int64(r.HeapFromOS)), megabytes(int64(r.TotalFromOS)), files)
	if h := r.Hosts; h != nil {
		fmt.Fprintf(w, "hosts: %d linked, %d open sessions; %d host directories, %d of closed sessions (kept)\n",
			h.Linked, h.OpenSessions, h.Directories, h.Closed)
	}
	fmt.Fprintln(w, ledgerLine(r.Ledger, time.Local))
	printChannels(w, r, time.Now())
	if line := pushLine(r.Push); line != "" {
		fmt.Fprintln(w, line)
	}
	for _, p := range r.PortsTaken {
		fmt.Fprintf(w, "port %d: %s\n", p.Port, portTakenLine(p))
	}
	for _, m := range r.Mismatches {
		fmt.Fprintf(w, "mismatch: %s\n", m)
	}
}

// portTakenLine says what does not serve because another program has its port,
// and what to do.
func portTakenLine(p service.PortTaken) string {
	what, flag := "the remote MCP endpoint", "--remote-mcp-port"
	if p.Setting == service.PortOwnerWeb {
		what, flag = "the owner web listener", "--owner-web-port"
	}
	return "another program has it, so " + what + " does not serve. End that program, and it starts by itself in some seconds; or use another port: cuejack admin settings " +
		flag + " PORT, then cuejack service restart"
}

// ledgerLine is the ledger and its kept activity in one line; loc is the
// owner's time zone.
func ledgerLine(l service.LedgerHealth, loc *time.Location) string {
	period := "forever"
	if l.RetentionDays > 0 {
		period = fmt.Sprintf("%d days after the work closed", l.RetentionDays)
	}
	kept := "kept activity not measured yet"
	if !l.Measured.IsZero() {
		kept = fmt.Sprintf("%d lines (%s) kept", l.KeptLines, megabytes(l.KeptBytes))
		if l.OverBudget {
			kept += ", over the limit with lines of open work only"
		}
	}
	cut := "nothing deleted yet"
	if !l.LastCut.IsZero() {
		cut = "last deleted on " + l.LastCut.In(loc).Format(time.DateOnly)
	}
	return fmt.Sprintf("ledger: %s, %s free; activity: %s, at most %s; %s; %s", megabytes(l.FileBytes), megabytes(l.FreeBytes),
		period, megabytes(l.BudgetBytes), kept, cut)
}

// pushLine is the push worker's health in one line. A daemon without a
// worker has no line.
func pushLine(p service.PushHealth) string {
	var line string
	switch p.State {
	case service.PushOff:
		return ""
	case service.PushReady:
		line = "push: ready (key " + p.KeyID + ")"
	case service.PushKeyRefused:
		line = "push: key refused by Apple"
		if p.Reason != "" {
			line += " (" + p.Reason + ")"
		}
	case service.PushKeyUnreadable:
		line = "push: key not usable (" + p.Reason + ")"
	default:
		line = "push: " + p.State
	}
	if p.State != service.PushNoKey {
		line += fmt.Sprintf(", %d devices", p.Devices)
	}
	if p.LastSentAt != "" {
		line += ", last sent " + p.LastSentAt
	}
	if p.LastError != "" {
		line += "; last error " + p.LastErrorAt + ": " + p.LastError
	}
	return line
}

// printChannels writes one line for each paired machine's kept channel
// and each phone's channel.
func printChannels(w io.Writer, r service.RuntimeHealth, now time.Time) {
	if len(r.Machines) == 0 && len(r.Devices) == 0 {
		fmt.Fprintln(w, "channels: none since the daemon started")
		return
	}
	fmt.Fprintf(w, "channels: in memory since the daemon started; p50 and p95 of the newest %d calls\n", r.Window)
	for _, m := range r.Machines {
		line := channelState(m, now)
		if len(m.Known) > 0 {
			// A direct route known, not in use.
			line = m.Route + ", direct known (" + strings.Join(m.Known, ", ") + ")" + strings.TrimPrefix(line, m.Route)
		}
		if m.Connects > 1 {
			line += fmt.Sprintf(", %d connects", m.Connects)
		}
		if m.Calls == 0 {
			line += "; no calls yet"
		} else {
			line += fmt.Sprintf("; %d calls, last %s, p50 %s, p95 %s", m.Calls, ms(m.LastMS), ms(m.P50MS), ms(m.P95MS))
		}
		if o := m.Other; o != nil {
			// The other route kind's window.
			line += fmt.Sprintf("; %s: %d calls, last %s, p50 %s, p95 %s", o.Route, o.Calls, ms(o.LastMS), ms(o.P50MS), ms(o.P95MS))
		}
		fmt.Fprintf(w, "machine %s: %s\n", m.Name, line)
	}
	for _, d := range r.Devices {
		fmt.Fprintf(w, "device %s: %s\n", d.Name, channelState(d, now))
	}
}

// channelState is the route and the newest channel's open or end.
func channelState(c service.ChannelHealth, now time.Time) string {
	route := c.Route
	if c.Host != "" {
		// A machine's direct route names its address.
		route += " (" + c.Host + ")"
	}
	switch {
	case !c.Ended.IsZero():
		return fmt.Sprintf("%s, ended %s ago", route, ago(now.Sub(c.Ended)))
	case !c.Connected.IsZero():
		return fmt.Sprintf("%s, connected %s ago", route, ago(now.Sub(c.Connected)))
	default:
		return route + ", not connected yet"
	}
}

// ago is d in whole seconds under a minute, else in whole minutes.
func ago(d time.Duration) string {
	if d < time.Minute {
		return max(d, 0).Truncate(time.Second).String()
	}
	return strings.TrimSuffix(d.Truncate(time.Minute).String(), "0s")
}

func ms(n int64) string { return (time.Duration(n) * time.Millisecond).String() }

// runtime asks the daemon of this state directory for its runtime health
// on the owner socket, briefly.
func (e *env) runtime(ctx context.Context) (service.RuntimeHealth, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c := local.NewClient(e.dir, service.Owner)
	defer c.Close()
	return c.Runtime(ctx)
}

func loadedText(loaded bool, pid int) string {
	switch {
	case !loaded:
		return "no"
	case pid != 0:
		return fmt.Sprintf("yes, running, pid %d", pid)
	}
	return "yes, not running"
}
