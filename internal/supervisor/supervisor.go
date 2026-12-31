// Package supervisor runs the daemon as a user service of the operating
// system's service manager: a launchd user agent on macOS, a systemd --user
// unit on Linux. It writes the unit and drives launchctl or systemctl, found
// on PATH. It never touches the daemon's state directory beyond creating it
// for the log.
package supervisor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/atomicfile"
)

// Label is the launchd label of the service (the systemd unit is
// cuejack.service). It does not depend on the version or the binary path,
// so a re-install replaces the unit and never adds a second one.
const Label = "dev.cuejack.daemon"

// Unit is what the service runs: Binary --state-dir StateDir daemon serve,
// with HOME, PATH and CUEJACK_SERVICE=1 set, logging to
// <StateDir>/daemon.log. It holds nothing secret; the daemon resolves the
// owner's full environment from the login shell at start.
type Unit struct {
	Binary, StateDir, Home, Path string
}

func (u Unit) args() []string {
	return []string{u.Binary, "--state-dir", u.StateDir, "daemon", "serve"}
}

// LogPath is where the service writes the daemon's stdout and stderr.
func (u Unit) LogPath() string { return filepath.Join(u.StateDir, "daemon.log") }

func (u Unit) check() error {
	for _, v := range []string{u.Binary, u.StateDir, u.Home, u.Path} {
		if strings.ContainsAny(v, "\x00\n\r") {
			return fmt.Errorf("a unit value contains a line break: %q", v)
		}
	}
	if !filepath.IsAbs(u.Binary) || !filepath.IsAbs(u.StateDir) {
		return errors.New("the binary and the state directory must be absolute paths")
	}
	return nil
}

// Manager drives one platform's service manager for the current user.
type Manager struct {
	OS      string // "darwin" (launchd) or "linux" (systemd)
	UnitDir string // ~/Library/LaunchAgents, or $XDG_CONFIG_HOME/systemd/user
	UID     int
}

// New returns the manager for goos, with the unit directory under home (or
// configHome, $XDG_CONFIG_HOME, on Linux when it is set).
func New(goos, home, configHome string, uid int) (Manager, error) {
	switch goos {
	case "darwin":
		return Manager{OS: goos, UnitDir: filepath.Join(home, "Library", "LaunchAgents"), UID: uid}, nil
	case "linux":
		if configHome == "" {
			configHome = filepath.Join(home, ".config")
		}
		return Manager{OS: goos, UnitDir: filepath.Join(configHome, "systemd", "user"), UID: uid}, nil
	}
	return Manager{}, fmt.Errorf("cuejack service supports macOS (launchd) and Linux (systemd), not %s", goos)
}

// Kind names the service manager and the service install writes.
func (m Manager) Kind() string {
	if m.OS == "darwin" {
		return "launchd user agent " + Label
	}
	return "systemd user unit " + unitName
}

// UnitPath is the unit file install writes. Status names the installed one.
func (m Manager) UnitPath() string {
	if m.OS == "darwin" {
		return m.plistPath(Label)
	}
	return filepath.Join(m.UnitDir, unitName)
}

// Render is the unit file for u.
func (m Manager) Render(u Unit) []byte {
	if m.OS == "darwin" {
		return plist(u)
	}
	return systemdUnit(u)
}

// State is what the service manager reports about the service.
type State struct {
	Installed bool   // the unit file exists
	Loaded    bool   // the service manager has the service
	PID       int    // the running daemon's pid, 0 when it does not run
	LastExit  string // the last exit as the manager reports it, or ""
	Linger    string // Linux: "yes" or "no" (loginctl), "" when unknown
	// Service and Unit name the service and its file.
	Service, Unit string
	StateDir      string // the unit's state directory, "" when it cannot be read
}

// Install writes the unit when it differs and makes the service run it:
// load it, or reload it when it was loaded with other content. An unchanged
// unit whose service runs is left alone. A unit for another binary or state
// directory is replaced only with replace: there is one service per user.
// It reports whether it wrote.
func (m Manager) Install(ctx context.Context, u Unit, replace bool) (bool, error) {
	if err := u.check(); err != nil {
		return false, err
	}
	// A unit the install replaces must be for this binary and state
	// directory, or replace must say so.
	there, err := present(m.UnitPath())
	if err != nil {
		return false, err
	}
	if there && !replace {
		old, err := readUnit(m.OS, m.UnitPath())
		switch {
		case err != nil:
			return false, fmt.Errorf("%v; run cuejack service install --replace to replace it", err)
		case old.Binary != u.Binary || old.StateDir != u.StateDir:
			return false, fmt.Errorf("the service already runs %s for the state directory %s; run cuejack service install --replace to replace it (that daemon stops)", old.Binary, old.StateDir)
		}
	}
	if err := os.MkdirAll(u.StateDir, 0o700); err != nil {
		return false, err
	}
	previous, readErr := os.ReadFile(m.UnitPath())
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return false, readErr
	}
	changed, writeErr := writeIfChanged(m.UnitPath(), m.Render(u))
	if writeErr != nil && !changed {
		return false, writeErr
	}
	if m.OS == "darwin" {
		err = m.launchdInstall(ctx, Label, changed)
	} else {
		err = m.systemdInstall(ctx, changed)
	}
	if err != nil && changed {
		// The manager did not take the new unit. Put the file back as it
		// was, so a retry sees a change and redoes the whole step; the
		// file's content is never taken as proof the manager applied it.
		if restoreErr := restore(m.UnitPath(), previous, readErr == nil); restoreErr != nil {
			return false, fmt.Errorf("%w; restoring the previous unit also failed: %v", err, restoreErr)
		}
	}
	return changed, errors.Join(err, writeErr)
}

// restore puts back the unit file that existed before Install, or removes
// the new one when there was none.
func restore(path string, previous []byte, existed bool) error {
	if !existed {
		return os.Remove(path)
	}
	_, err := writeIfChanged(path, previous)
	return err
}

// Uninstall stops the service and removes the unit. Without a unit it
// does nothing. It returns the files it removed.
func (m Manager) Uninstall(ctx context.Context) ([]string, error) {
	if ok, err := present(m.UnitPath()); err != nil || !ok {
		return nil, err
	}
	if m.OS == "linux" {
		if err := systemctl(ctx, "disable", "--now", unitName); err != nil {
			return nil, err
		}
	} else if err := m.launchdStop(ctx, Label); err != nil {
		return nil, err
	}
	if err := os.Remove(m.UnitPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if m.OS == "linux" {
		return []string{m.UnitPath()}, systemctl(ctx, "daemon-reload")
	}
	return []string{m.UnitPath()}, nil
}

// UninstallOwn removes the service whose daemon is this process. launchd ends the
// daemon during its last command, so the file goes first; it comes back when
// launchd refuses, so that a repeat finds the service. systemd does not start a
// daemon again that ends without a failure, so there the caller ends it. No
// daemon-reload: systemd would forget KillMode=process and end the executors too.
func (m Manager) UninstallOwn(ctx context.Context) error {
	// The end of this process must not stop the command that causes it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopWait)
	defer cancel()
	if m.OS == "linux" {
		if err := systemctl(ctx, "disable", unitName); err != nil {
			return err
		}
		return os.Remove(m.UnitPath())
	}
	previous, err := os.ReadFile(m.UnitPath())
	if err != nil {
		return err
	}
	if err := os.Remove(m.UnitPath()); err != nil {
		return err
	}
	if _, err := launchctl(ctx, "bootout", m.service(Label)); err != nil {
		return errors.Join(err, restore(m.UnitPath(), previous, true))
	}
	return nil
}

// Start runs the installed service.
func (m Manager) Start(ctx context.Context) error {
	if err := m.requireUnit(); err != nil {
		return err
	}
	if m.OS == "darwin" {
		return m.launchdStart(ctx, Label)
	}
	return systemctl(ctx, "start", unitName)
}

// Stop stops the service until the next Start or login. It keeps the unit.
func (m Manager) Stop(ctx context.Context) error {
	if err := m.requireUnit(); err != nil {
		return err
	}
	if m.OS == "darwin" {
		return m.launchdStop(ctx, Label)
	}
	return systemctl(ctx, "stop", unitName)
}

// Restart ends the running daemon with SIGTERM and starts it again, so a
// replaced binary takes over. Session hosts are outside the service's kill
// scope and outlive it.
func (m Manager) Restart(ctx context.Context) error {
	if err := m.requireUnit(); err != nil {
		return err
	}
	if m.OS == "darwin" {
		return m.launchdRestart(ctx, Label)
	}
	return systemctl(ctx, "restart", unitName)
}

// Status reads the state of the installed service. An unreadable unit
// folder is an error.
func (m Manager) Status(ctx context.Context) (State, error) {
	installed, err := present(m.UnitPath())
	if err != nil {
		return State{}, err
	}
	s := State{Installed: installed, Service: m.Kind(), Unit: m.UnitPath()}
	if m.OS == "linux" {
		if s, err = m.systemdStatus(ctx, s); err != nil {
			return s, err
		}
		s.Linger = m.linger(ctx)
	} else if s, err = m.launchdStatus(ctx, Label, s); err != nil {
		return State{}, err
	}
	if u, err := readUnit(m.OS, s.Unit); err == nil {
		s.StateDir = u.StateDir
	}
	return s, nil
}

// Current compares the installed unit with the one Install would write for
// u. The PATH is compared apart: it comes from the installing shell, so a
// shell with another PATH does not make the unit outdated.
func (m Manager) Current(installed []byte, u Unit) (current, samePath bool) {
	want := string(m.Render(u))
	strip := func(s string) (rest, path string) {
		var lines []string
		for _, l := range strings.Split(s, "\n") {
			if strings.Contains(l, pathMarker(m.OS)) {
				path = l
				continue
			}
			lines = append(lines, l)
		}
		return strings.Join(lines, "\n"), path
	}
	gotRest, gotPath := strip(string(installed))
	wantRest, wantPath := strip(want)
	return gotRest == wantRest, gotPath == wantPath
}

// pathMarker finds the one line of a unit that holds the PATH.
func pathMarker(goos string) string {
	if goos == "darwin" {
		return "<key>PATH</key>"
	}
	return `Environment="PATH=`
}

// Installed reads the binary and state directory of the installed unit. It
// fails with os.ErrNotExist when there is none, and with an error when the
// file holds no command it can read.
func (m Manager) Installed() (Unit, error) {
	return readUnit(m.OS, m.UnitPath())
}

// InstalledMenuBar is Installed for the menu bar's job.
func (m Manager) InstalledMenuBar() (Unit, error) { return readUnit(m.OS, m.MenuBarPath()) }

// readUnit reads the binary and state directory of a unit file.
func readUnit(goos, path string) (Unit, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Unit{}, err
	}
	var args []string
	if goos == "darwin" {
		args = plistArgs(data)
	} else {
		args = execStartArgs(data)
	}
	for i := 1; i+1 < len(args); i++ {
		if args[i] == "--state-dir" {
			return Unit{Binary: args[0], StateDir: args[i+1]}, nil
		}
	}
	return Unit{}, fmt.Errorf("%s runs no cuejack command with --state-dir", path)
}

func (m Manager) requireUnit() error {
	there, err := present(m.UnitPath())
	if err != nil {
		return err
	}
	if !there {
		return fmt.Errorf("the service is not installed (%s is missing); run cuejack service install", m.UnitPath())
	}
	return nil
}

// writeIfChanged writes data to path atomically unless the file already holds
// it. It reports whether path changed: with atomicfile.ErrNotDurable it did,
// and returns the error too.
func writeIfChanged(path string, data []byte) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	if err := writeUnit(path, data, 0o600); err != nil {
		// A committed replacement is a change, also when it may not be
		// durable yet: the manager must still apply it.
		return errors.Is(err, atomicfile.ErrNotDurable), err
	}
	return true, nil
}

// writeUnit is atomicfile.Write; tests replace it.
var writeUnit = atomicfile.Write

// command runs a service manager command found on PATH and returns its
// output; a failure carries the output. A test binary runs only a script, as
// every stub is: the label and the user id of the owner's real service do not
// follow a test's HOME.
func command(ctx context.Context, name string, args ...string) (string, error) {
	if testing.Testing() && !isScript(name) {
		return "", fmt.Errorf("%s: refused: a test has no stub of it on PATH", name)
	}
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func isScript(name string) bool {
	path, err := exec.LookPath(name)
	if err != nil {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && strings.HasPrefix(string(b), "#!")
}
