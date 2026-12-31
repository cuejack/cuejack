package supervisor

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

const unitName = "cuejack.service"

// systemdUnit is the systemd user unit. Restart=on-failure restarts a
// daemon that failed, not one that exited cleanly after SIGTERM.
// KillMode=process sends SIGTERM to the daemon alone: the default kills the
// whole control group, which holds the session hosts even though they call
// setsid.
func systemdUnit(u Unit) []byte {
	var args []string
	for _, a := range u.args() {
		args = append(args, quote(strings.ReplaceAll(a, "$", "$$")))
	}
	log := escape(u.LogPath())
	return []byte(`[Unit]
Description=Cuejack daemon

[Service]
Type=simple
ExecStart=` + strings.Join(args, " ") + `
Environment=` + quote("HOME="+u.Home) + `
Environment=` + quote("PATH="+u.Path) + `
Environment=` + ServiceEnv + `=1
Restart=on-failure
RestartSec=10
KillMode=process
TimeoutStopSec=30
StandardOutput=append:` + log + `
StandardError=append:` + log + `

[Install]
WantedBy=default.target
`)
}

// escape doubles %, a specifier in every setting. Only ExecStart expands
// $, so only its words double it.
func escape(s string) string { return strings.ReplaceAll(s, "%", "%%") }

// quote is one double-quoted unit word.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(escape(s)) + `"`
}

// execStartArgs reads the quoted words of the ExecStart line systemdUnit
// writes, or nil.
func execStartArgs(data []byte) []string {
	var line string
	for _, l := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(l, "ExecStart="); ok {
			line = rest
		}
	}
	unescape := strings.NewReplacer("%%", "%", "$$", "$")
	var args []string
	for line = strings.TrimSpace(line); line != ""; line = strings.TrimSpace(line) {
		if line[0] != '"' {
			return nil
		}
		var word strings.Builder
		i := 1
		for ; i < len(line) && line[i] != '"'; i++ {
			if line[i] == '\\' && i+1 < len(line) {
				i++
			}
			word.WriteByte(line[i])
		}
		if i == len(line) {
			return nil
		}
		args = append(args, unescape.Replace(word.String()))
		line = line[i+1:]
	}
	return args
}

func systemctl(ctx context.Context, args ...string) error {
	_, err := command(ctx, "systemctl", append([]string{"--user"}, args...)...)
	return err
}

// systemdInstall reloads systemd's view of a changed unit, enables it for
// the next login, and starts it, or restarts it when it ran the old unit.
func (m Manager) systemdInstall(ctx context.Context, changed bool) error {
	s, err := m.systemdStatus(ctx, State{})
	if err != nil || (!changed && s.PID != 0) {
		return err
	}
	if changed {
		if err := systemctl(ctx, "daemon-reload"); err != nil {
			return err
		}
	}
	if err := systemctl(ctx, "enable", unitName); err != nil {
		return err
	}
	if changed && s.PID != 0 {
		return systemctl(ctx, "restart", unitName)
	}
	return systemctl(ctx, "start", unitName)
}

func (m Manager) systemdStatus(ctx context.Context, s State) (State, error) {
	out, err := command(ctx, "systemctl", "--user", "show", unitName,
		"--property=LoadState,ActiveState,MainPID,ExecMainStatus,ExecMainCode")
	if err != nil {
		return s, fmt.Errorf("%w; the service needs a systemd user session; without one, keep cuejack daemon serve running in a terminal", err)
	}
	v := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			v[key] = strings.TrimSpace(value)
		}
	}
	s.Loaded = v["LoadState"] == "loaded"
	if v["ActiveState"] == "active" || v["ActiveState"] == "deactivating" {
		s.PID, _ = strconv.Atoi(v["MainPID"])
	}
	if v["ExecMainCode"] != "" && v["ExecMainCode"] != "0" {
		s.LastExit = v["ExecMainStatus"]
	}
	return s, nil
}

// linger reads whether the owner's user manager outlives their logout;
// without it the service stops at logout. An unknown answer is "".
func (m Manager) linger(ctx context.Context) string {
	out, err := command(ctx, "loginctl", "show-user", strconv.Itoa(m.UID), "--property=Linger")
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(out), "Linger=")
}
