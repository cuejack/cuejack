package supervisor

import (
	"context"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const MenuBarLabel = "dev.cuejack.menubar"

// BundleBinary identifies the canonical binary inside Cuejack.app. An
// existing unbundled service is still controlled through its installed unit.
func BundleBinary(binary string) (string, bool) {
	original := binary
	resolved, err := filepath.EvalSymlinks(binary)
	if err == nil {
		binary = resolved
	}
	if filepath.Base(binary) == "cuejack" && filepath.Base(filepath.Dir(binary)) == "MacOS" && filepath.Base(filepath.Dir(filepath.Dir(binary))) == "Contents" && filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(binary)))) == "Cuejack.app" {
		return binary, true
	}
	// make app beside make build is useful before installing the bundle.
	candidate := filepath.Join(filepath.Dir(binary), "Cuejack.app", "Contents", "MacOS", "cuejack")
	if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
		return candidate, true
	}
	return original, false
}
func (m Manager) MenuBarPath() string { return m.plistPath(MenuBarLabel) }
func (m Manager) RenderMenuBar(u Unit) []byte {
	data := string(plist(u))
	data = strings.Replace(data, "<string>"+Label+"</string>", "<string>"+MenuBarLabel+"</string>", 1)
	data = strings.Replace(data, "\t\t<string>daemon</string>\n\t\t<string>serve</string>", "\t\t<string>menubar</string>\n\t\t<string>--wait-for-instance</string>", 1)
	data = strings.Replace(data, "<key>KeepAlive</key>\n\t<true/>", "<key>KeepAlive</key>\n\t<dict><key>SuccessfulExit</key><false/></dict>", 1)
	data = strings.Replace(data, "\t<key>RunAtLoad</key>", "\t<key>LimitLoadToSessionType</key>\n\t<string>Aqua</string>\n\t<key>RunAtLoad</key>", 1)
	data = strings.ReplaceAll(data, html.EscapeString(u.LogPath()), html.EscapeString(filepath.Join(u.StateDir, "menubar.log")))
	data = strings.Replace(data, "\t\t<key>"+ServiceEnv+"</key>\n\t\t<string>1</string>\n", "", 1)
	return []byte(data)
}

// CheckMenuBarInstall reads all menu bar replacement evidence before
// either job is changed. Only an absent plist is absence.
func (m Manager) CheckMenuBarInstall(u Unit, replace bool) error {
	if m.OS != "darwin" {
		return nil
	}
	if err := u.check(); err != nil {
		return err
	}
	_, err := os.ReadFile(m.MenuBarPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	old, err := readUnit("darwin", m.MenuBarPath())
	if !replace && (err != nil || old.Binary != u.Binary || old.StateDir != u.StateDir) {
		return fmt.Errorf("menu bar unit differs; run cuejack service install --replace: %v", err)
	}
	return nil
}

// InstallMenuBar is separate from the daemon install. A failure is explicit
// and restores this plist; it never rolls back an already installed daemon.
// Retrying service install finishes both jobs without adding another label.
func (m Manager) InstallMenuBar(ctx context.Context, u Unit, replace bool) (bool, error) {
	if m.OS != "darwin" {
		return false, nil
	}
	if err := m.CheckMenuBarInstall(u, replace); err != nil {
		return false, err
	}
	if _, ok := BundleBinary(u.Binary); !ok {
		return false, errors.New("the menu bar job needs Cuejack.app; run make app and install the bundle")
	}
	path := m.MenuBarPath()
	previous, readErr := os.ReadFile(path)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return false, readErr
	}
	if readErr == nil {
		old, err := readUnit("darwin", path)
		if !replace && (err != nil || old.Binary != u.Binary || old.StateDir != u.StateDir) {
			return false, fmt.Errorf("menu bar unit differs; run cuejack service install --replace: %v", err)
		}
	}
	changed, writeErr := writeIfChanged(path, m.RenderMenuBar(u))
	if writeErr != nil && !changed {
		return false, writeErr
	}
	err := m.launchdInstall(ctx, MenuBarLabel, changed)
	if err == nil {
		// A prior Quit leaves the job loaded with no process. Install promises
		// to start it; kickstart without -k cannot kill an existing instance.
		var state State
		state, err = m.MenuBarStatus(ctx)
		if err == nil && state.Loaded && state.PID == 0 {
			err = m.launchdStart(ctx, MenuBarLabel)
		}
	}
	if err != nil && changed {
		if restoreErr := restore(path, previous, readErr == nil); restoreErr != nil {
			return false, fmt.Errorf("%w; restoring menu bar unit: %v", err, restoreErr)
		}
	}
	return changed, errors.Join(err, writeErr)
}
func (m Manager) MenuBarStatus(ctx context.Context) (State, error) {
	if m.OS != "darwin" {
		return State{}, nil
	}
	installed, err := present(m.MenuBarPath())
	if err != nil {
		return State{}, err
	}
	s := State{Installed: installed, Service: MenuBarLabel, Unit: m.MenuBarPath()}
	if !installed {
		return s, nil
	}
	return m.launchdStatus(ctx, MenuBarLabel, s)
}

// menuBarSettle is how long a started job must run to count as running.
var menuBarSettle = time.Second

// menuBarLook bounds RunMenuBar.
var menuBarLook = 5 * time.Second

// RunMenuBar starts the installed menu bar job when it runs binary for state,
// and reports whether it runs then. Only the job that launchd has loaded, with
// the same process at two looks, counts; a disabled job stays disabled.
func (m Manager) RunMenuBar(ctx context.Context, binary, state string) bool {
	if old, err := readUnit("darwin", m.MenuBarPath()); err != nil || old.Binary != binary || old.StateDir != state {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, menuBarLook)
	defer cancel()
	pid := func() int {
		loaded, out, err := m.loaded(ctx, MenuBarLabel)
		if err != nil || !loaded || !strings.Contains(out, "\t\t"+binary+"\n\t\t--state-dir\n\t\t"+state+"\n\t\tmenubar\n") {
			return -1
		}
		return printedState(out, State{}).PID
	}
	if loaded, _, err := m.loaded(ctx, MenuBarLabel); err == nil && !loaded {
		_, _ = launchctl(ctx, "bootstrap", m.domain(), m.MenuBarPath())
	}
	settle := func() bool {
		select {
		case <-time.After(menuBarSettle):
			return true
		case <-ctx.Done():
			return false
		}
	}
	first := pid()
	if first > 0 {
		if !settle() {
			return false
		}
		now := pid()
		if now == first {
			return true
		}
		first = now // it was at its end, as at macOS's Quit & Reopen
	}
	if first == 0 {
		_, _ = launchctl(ctx, "kickstart", m.service(MenuBarLabel))
		first = pid()
	}
	return first > 0 && settle() && pid() == first
}
func (m Manager) UninstallMenuBar(ctx context.Context) error {
	if m.OS != "darwin" {
		return nil
	}
	exists, err := present(m.MenuBarPath())
	if err != nil || !exists {
		return err
	}
	if err = m.launchdStop(ctx, MenuBarLabel); err != nil {
		return err
	}
	return os.Remove(m.MenuBarPath())
}
