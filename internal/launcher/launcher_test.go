package launcher

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// chain is a synthetic process table: claude (pid 100) under a shell
// (99) under each launcher row (98), under launchd (1).
func chain(launcher string) Table {
	return Table{
		1:   {PPID: 0, Name: "/sbin/launchd"},
		98:  {PPID: 1, Name: launcher},
		99:  {PPID: 98, Name: "-/bin/zsh"},
		100: {PPID: 99, Name: "/opt/homebrew/bin/claude"},
	}
}

func TestLauncherFromTheParentChain(t *testing.T) {
	for name, want := range map[string]string{
		// Names as ps prints them on macOS and Linux.
		"Paseo Daemon": "Paseo",
		"/Applications/Dev/Paseo.app/Contents/Frameworks/Paseo Helper.app/Contents/MacOS/Paseo Helper":                          "Paseo",
		"/System/Applications/Utilities/Terminal.app/Contents/MacOS/Terminal":                                                   "Terminal",
		"/Applications/iTerm.app/Contents/MacOS/iTerm2":                                                                         "iTerm2",
		"/Applications/Dev/Ghostty.app/Contents/MacOS/ghostty":                                                                  "Ghostty",
		"/Applications/WezTerm.app/Contents/MacOS/wezterm-gui":                                                                  "WezTerm",
		"/Applications/Warp.app/Contents/MacOS/stable":                                                                          "Warp",
		"/Applications/Visual Studio Code.app/Contents/Frameworks/Code Helper (Plugin).app/Contents/MacOS/Code Helper (Plugin)": "VS Code",
		"/Applications/Cursor.app/Contents/Frameworks/Cursor Helper (Plugin).app/Contents/MacOS/Cursor Helper (Plugin)":         "Cursor",
		"/Applications/Dev/cmux.app/Contents/MacOS/cmux":                                                                        "cmux",
		"/Users/u/.local/bin/cmux-tui":                                                                                          "cmux",
		"tmux":                                                                                                                  "tmux",
		"tmux: server":                                                                                                          "tmux",
		"sshd-session: robin@ttys001":                                                                                           "ssh",
		"sshd: robin@pts/0":                                                                                                     "ssh",
		"/usr/sbin/sshd":                                                                                                        "ssh",
		"ghostty":                                                                                                               "Ghostty",
		"gnome-terminal-":                                                                                                       "GNOME Terminal",
		"konsole":                                                                                                               "Konsole",
		// Not launchers: the walk goes on to launchd and finds none.
		"/usr/bin/login": "",
		"node":           "",
		"/Applications/Cuejack.app/Contents/MacOS/cuejack": "",
		"Paseo": "",
	} {
		if got := Of(chain(name), 100); got != want {
			t.Errorf("launcher under %q = %q, want %q", name, got, want)
		}
	}
}

func TestLauncherIsTheNearestKnownApp(t *testing.T) {
	// claude in tmux, whose client ran in Ghostty: the tmux server is the
	// parent (it detached), so tmux, not Ghostty.
	tb := Table{
		1:   {Name: "/sbin/launchd"},
		50:  {PPID: 1, Name: "/Applications/Ghostty.app/Contents/MacOS/ghostty"},
		60:  {PPID: 1, Name: "tmux"},
		61:  {PPID: 60, Name: "-zsh"},
		100: {PPID: 61, Name: "claude"},
	}
	if got := Of(tb, 100); got != "tmux" {
		t.Fatalf("launcher = %q, want tmux", got)
	}
}

func TestUnknownLauncher(t *testing.T) {
	cases := map[string]struct {
		t   Table
		pid int
	}{
		"missing pid":    {chain("tmux"), 7},
		"broken chain":   {Table{100: {PPID: 99, Name: "claude"}}, 100},
		"loop":           {Table{100: {PPID: 101, Name: "claude"}, 101: {PPID: 100, Name: "zsh"}}, 100},
		"launchd":        {chain("tmux"), 1},
		"no pid":         {chain("tmux"), 0},
		"daemon service": {Table{1: {Name: "/sbin/launchd"}, 100: {PPID: 1, Name: "claude"}}, 100},
	}
	long := Table{}
	for pid := 2; pid < 2+maxHops+5; pid++ {
		long[pid] = Proc{PPID: pid + 1, Name: "sh"}
	}
	long[2+maxHops+5] = Proc{PPID: 1, Name: "tmux"}
	cases["past the hop bound"] = struct {
		t   Table
		pid int
	}{long, 2}
	for name, c := range cases {
		if got := Of(c.t, c.pid); got != "" {
			t.Errorf("%s: launcher = %q, want unknown", name, got)
		}
	}
}

func TestParseKeepsNamesWithSpaces(t *testing.T) {
	tb, err := Parse("    1     0 /sbin/launchd\n95354 95006 Paseo Daemon     \n  700   1 /Applications/Visual Studio Code.app/Contents/MacOS/Electron\n")
	if err != nil {
		t.Fatal(err)
	}
	if tb[95354] != (Proc{PPID: 95006, Name: "Paseo Daemon"}) || tb[700].Name != "/Applications/Visual Studio Code.app/Contents/MacOS/Electron" {
		t.Fatalf("parsed %#v", tb)
	}
	for _, bad := range []string{"", "\n\n", "x 1 name\n"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) succeeded", bad)
		}
	}
}

// A failed or cut listing is unknown: a ps that fails, and one whose
// output passes the bound.
func TestFailedReadIsUnknown(t *testing.T) {
	dir := t.TempDir()
	write := func(script string) {
		if err := os.WriteFile(dir+"/ps", []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	write(fmt.Sprintf("echo '  1 0 /sbin/launchd'; echo '%d 1 tmux'; exit 1\n", os.Getpid()))
	if got := Find(context.Background(), os.Getpid()); got != "" {
		t.Fatalf("failed ps gave %q", got)
	}
	write(fmt.Sprintf("echo \"%d 1 tmux\"\n", os.Getpid()))
	if got := Find(context.Background(), os.Getpid()); got != "tmux" {
		t.Fatalf("stub ps gave %q, want tmux", got)
	}
	old := maxBytes
	maxBytes = 8
	defer func() { maxBytes = old }()
	if got := Find(context.Background(), os.Getpid()); got != "" {
		t.Fatalf("oversized ps gave %q", got)
	}
	maxBytes = old
	write("exec /bin/sleep 5\n")
	oldTimeout := readTimeout
	readTimeout = 50 * time.Millisecond
	defer func() { readTimeout = oldTimeout }()
	if got := Find(context.Background(), os.Getpid()); got != "" {
		t.Fatalf("slow ps gave %q", got)
	}
}
