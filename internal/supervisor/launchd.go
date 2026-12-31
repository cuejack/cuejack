package supervisor

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// plist is the launchd user agent. KeepAlive restarts the daemon after any
// exit; bootout is the deliberate stop. ThrottleInterval spaces relaunches
// of a daemon that cannot start. ProcessType Interactive: without it the
// daemon and every agent it starts run at a lower priority than a terminal's
// commands; they run the work that the owner asked for. ExitTimeOut is how
// long a stop waits after SIGTERM before SIGKILL. Session hosts call setsid,
// so the job's process group kill at exit does not reach them.
func plist(u Unit) []byte {
	s := html.EscapeString
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + Label + `</string>
	<key>ProgramArguments</key>
	<array>
`)
	for _, a := range u.args() {
		b.WriteString("\t\t<string>" + s(a) + "</string>\n")
	}
	b.WriteString(`	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>HOME</key>
		<string>` + s(u.Home) + `</string>
		<key>PATH</key><string>` + s(u.Path) + `</string>
		<key>` + ServiceEnv + `</key>
		<string>1</string>
	</dict>
	<key>ProcessType</key>
	<string>Interactive</string>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>10</integer>
	<key>ExitTimeOut</key>
	<integer>30</integer>
	<key>StandardOutPath</key>
	<string>` + s(u.LogPath()) + `</string>
	<key>StandardErrorPath</key>
	<string>` + s(u.LogPath()) + `</string>
</dict>
</plist>
`)
	return []byte(b.String())
}

// plistArgs is the ProgramArguments array of a plist, or nil.
func plistArgs(data []byte) []string {
	d := xml.NewDecoder(bytes.NewReader(data))
	var key string
	var args []string
	inArgs := false
	for {
		tok, err := d.Token()
		if err != nil {
			return nil
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "key" || (inArgs && t.Name.Local == "string") {
				var text string
				if d.DecodeElement(&text, &t) != nil {
					return nil
				}
				if t.Name.Local == "key" {
					key = text
				} else {
					args = append(args, text)
				}
			} else if t.Name.Local == "array" && key == "ProgramArguments" {
				inArgs = true
			}
		case xml.EndElement:
			if inArgs && t.Name.Local == "array" {
				return args
			}
		}
	}
}

func (m Manager) domain() string { return "gui/" + strconv.Itoa(m.UID) }

// service is the launchd service target of label.
func (m Manager) service(label string) string { return m.domain() + "/" + label }

// plistPath is the user agent file of label.
func (m Manager) plistPath(label string) string { return filepath.Join(m.UnitDir, label+".plist") }

// present reports whether path exists. Only os.ErrNotExist is absence; any
// other error (an unreadable folder) is returned, so no command reports
// success over a unit it cannot see.
func present(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func launchctl(ctx context.Context, args ...string) (string, error) {
	return command(ctx, "launchctl", args...)
}

// loaded reports whether launchd has the service label, with its print
// output. Only exit 113 (no such service) means not loaded; any other
// failure, such as no GUI session over SSH, is an error, so uninstall never
// removes the plist of a service it could not see.
func (m Manager) loaded(ctx context.Context, label string) (bool, string, error) {
	out, err := launchctl(ctx, "print", m.service(label))
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 113 {
		return false, "", nil
	}
	return err == nil, out, err
}

// launchdInstall loads a new unit of label. launchd never rereads a loaded
// plist, so a changed unit is booted out and bootstrapped again.
func (m Manager) launchdInstall(ctx context.Context, label string, changed bool) error {
	loaded, _, err := m.loaded(ctx, label)
	if err != nil || (loaded && !changed) {
		return err
	}
	if loaded {
		if err := m.launchdStop(ctx, label); err != nil {
			return err
		}
	}
	return m.bootstrap(ctx, label)
}

// bootstrap enables the label first: a label disabled earlier stays
// disabled across bootout and would refuse to load.
func (m Manager) bootstrap(ctx context.Context, label string) error {
	if _, err := launchctl(ctx, "enable", m.service(label)); err != nil {
		return err
	}
	_, err := launchctl(ctx, "bootstrap", m.domain(), m.plistPath(label))
	return err
}

func (m Manager) launchdStart(ctx context.Context, label string) error {
	loaded, _, err := m.loaded(ctx, label)
	if err != nil {
		return err
	}
	if loaded {
		_, err = launchctl(ctx, "kickstart", m.service(label))
		return err
	}
	return m.bootstrap(ctx, label)
}

// launchdStop boots the service out, which launchd does not undo by itself,
// and waits until it is gone (the daemon got SIGTERM, then SIGKILL after
// ExitTimeOut).
func (m Manager) launchdStop(ctx context.Context, label string) error {
	loaded, _, err := m.loaded(ctx, label)
	if err != nil || !loaded {
		return err
	}
	if _, err := launchctl(ctx, "bootout", m.service(label)); err != nil {
		return err
	}
	for deadline := time.Now().Add(stopWait); ; time.Sleep(100 * time.Millisecond) {
		loaded, _, err := m.loaded(ctx, label)
		if err != nil || !loaded {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("launchd still has %s %v after bootout", label, stopWait)
		}
	}
}

// stopWait covers ExitTimeOut and launchd's own unloading.
var stopWait = 45 * time.Second

// launchdRestart sends the daemon SIGTERM; KeepAlive starts it again once
// it exits. kickstart -k is not used: launchctl does not document which
// signal it sends. A loaded service whose daemon does not run is started.
func (m Manager) launchdRestart(ctx context.Context, label string) error {
	s, err := m.launchdStatus(ctx, label, State{})
	if err != nil {
		return err
	}
	if !s.Loaded {
		return errors.New("the service is not loaded; run cuejack service start")
	}
	if s.PID == 0 {
		_, err = launchctl(ctx, "kickstart", m.service(label))
		return err
	}
	_, err = launchctl(ctx, "kill", "SIGTERM", m.service(label))
	return err
}

func (m Manager) launchdStatus(ctx context.Context, label string, s State) (State, error) {
	loaded, out, err := m.loaded(ctx, label)
	if err != nil || !loaded {
		return s, err
	}
	return printedState(out, s), nil
}

// printedState is s with what launchctl print says of a loaded service.
func printedState(out string, s State) State {
	s.Loaded = true
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), " = ")
		switch {
		case !ok:
		case key == "pid":
			s.PID, _ = strconv.Atoi(value)
		case key == "last exit code":
			s.LastExit = value
		}
	}
	return s
}
