// Package launcher names the app a session was started from: the first known
// app in the parent chain of its process, read once from the process table.
// An unknown launcher is "", never a guess.
package launcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Proc is one row of the process table: the parent pid and the command
// name as ps prints it (macOS: the executable's path or a name the process
// set, such as "Paseo Daemon"; Linux: up to 15 characters).
type Proc struct {
	PPID int
	Name string
}

// Table is a process table snapshot by pid.
type Table map[int]Proc

// maxHops bounds the walk; parent chains of interactive sessions are a
// few processes deep.
const maxHops = 64

// Of is the launcher of pid: the first known app from pid up its parent
// chain, else "". A pid missing from the table, a loop or a chain longer
// than maxHops is unknown.
func Of(t Table, pid int) string {
	seen := map[int]bool{}
	for hop := 0; pid > 1 && hop < maxHops && !seen[pid]; hop++ {
		seen[pid] = true
		p, ok := t[pid]
		if !ok {
			return ""
		}
		if app := Known(p.Name); app != "" {
			return app
		}
		pid = p.PPID
	}
	return ""
}

// bundles maps a macOS app bundle's name (the outermost "<name>.app" of
// the path, so helpers count for their app) to the word shown.
var bundles = map[string]string{
	"Paseo":              "Paseo",
	"Terminal":           "Terminal",
	"iTerm":              "iTerm2",
	"iTerm2":             "iTerm2",
	"Ghostty":            "Ghostty",
	"WezTerm":            "WezTerm",
	"Warp":               "Warp",
	"Visual Studio Code": "VS Code",
	"Cursor":             "Cursor",
	"cmux":               "cmux",
	"kitty":              "kitty",
	"Alacritty":          "Alacritty",
}

// commands maps an executable's base name or a process's own name to the
// word shown. Linux names are cut to 15 characters ("gnome-terminal-").
var commands = map[string]string{
	"Paseo Daemon":          "Paseo",
	"Paseo Supervisor":      "Paseo",
	"tmux":                  "tmux",
	"cmux-tui":              "cmux",
	"sshd":                  "ssh",
	"ghostty":               "Ghostty",
	"wezterm-gui":           "WezTerm",
	"wezterm-mux-server":    "WezTerm",
	"wezterm-mux-ser":       "WezTerm",
	"kitty":                 "kitty",
	"alacritty":             "Alacritty",
	"gnome-terminal-":       "GNOME Terminal",
	"gnome-terminal-server": "GNOME Terminal",
	"konsole":               "Konsole",
}

// Known is the word for a process name that is a known launcher, else "".
func Known(name string) string {
	if i := strings.Index(name, ".app/"); i >= 0 {
		return bundles[filepath.Base(name[:i])]
	}
	// A tmux server and an sshd session name themselves, with a colon
	// ("tmux: server", "sshd-session: user@pts/0"); the rest is no path.
	switch {
	case strings.HasPrefix(name, "tmux:"):
		return "tmux"
	case strings.HasPrefix(name, "sshd-session"), strings.HasPrefix(name, "sshd:"):
		return "ssh"
	}
	return commands[filepath.Base(name)]
}

// Bounds of one process table read. It runs at a session's registration:
// a slow or oversized listing gives no launcher, never a delay past this.
var (
	readTimeout = 2 * time.Second
	maxBytes    = 8 << 20
)

type capped struct {
	b   bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if c.b.Len()+len(p) > c.max {
		return 0, errors.New("ps output exceeds limit")
	}
	return c.b.Write(p)
}

// Read lists the process table with one bounded ps. Any failure, including
// a nonzero exit, is an error: a partial table is not read.
func Read(ctx context.Context) (Table, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	out := &capped{max: maxBytes}
	cmd := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,comm=")
	cmd.Stdout = out
	cmd.WaitDelay = 100 * time.Millisecond
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return Parse(out.b.String())
}

// Parse reads ps lines of pid, ppid and the command name, which may hold
// spaces and so comes last.
func Parse(s string) (Table, error) {
	t := Table{}
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("ps: unreadable line %q", line)
		}
		rest := strings.TrimSpace(line)
		for range 2 {
			rest = strings.TrimSpace(rest[strings.IndexAny(rest, " \t"):])
		}
		t[pid] = Proc{PPID: ppid, Name: rest}
	}
	if len(t) == 0 {
		return nil, errors.New("ps listed no processes")
	}
	return t, nil
}

// Find is the launcher of a live process: pid must be a process that holds
// a connection to the daemon while it is asked, so it is not a reused pid.
// A failed read is unknown.
func Find(ctx context.Context, pid int) string {
	if pid <= 1 {
		return ""
	}
	t, err := Read(ctx)
	if err != nil {
		return ""
	}
	return Of(t, pid)
}
