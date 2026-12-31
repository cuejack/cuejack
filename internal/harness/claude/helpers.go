package claude

import (
	"path/filepath"
	"slices"

	"github.com/cuejack/cuejack/internal/harness"
)

// Claude Code 2.1.358 can list the files that a Bash command changed (its
// setting bashEditDiffEnabled, or Anthropic's gradual rollout). For that it
// runs git's file watcher for the rest of the session: a shell in a group of
// its own, with this script, "sh" and the git command as its arguments, the
// git command under it, and a second shell that ends both when the CLI does.
const watcherScript = `exec 3<&0; "$@" & watcher=$!; (read -r _ <&3; kill 0) & stopper=$!; wait $watcher; kill $stopper`

// Helpers gives the groups of that file watcher. A shell that
// the agent started, or a group with anything else in it, is not one.
func (Plugin) Helpers(list []harness.Process) []int {
	var out []int
	for _, shell := range list {
		if !shell.Direct || shell.PID != shell.PGID || !isWatcherShell(shell.Args) {
			continue
		}
		if pids := watcherGroup(shell, list); pids != nil {
			out = append(out, pids...)
		}
	}
	return out
}

// isWatcherShell compares the script and the git command's two ends. The options
// between them are not checked: Claude Code sets one for each hook it knows.
func isWatcherShell(args []string) bool {
	n := len(args)
	return n >= 7 && args[0] == "/bin/sh" && args[1] == "-c" && args[2] == watcherScript && args[3] == "sh" &&
		filepath.Base(args[4]) == "git" && args[n-2] == "fsmonitor--daemon" && args[n-1] == "run"
}

// watcherGroup gives shell and all that runs in its group or under it, or nil
// when one of them is neither its git command nor a copy of the shell.
func watcherGroup(shell harness.Process, list []harness.Process) []int {
	in := map[int]bool{shell.PID: true}
	for grew := true; grew; {
		grew = false
		for _, p := range list {
			if in[p.PID] || (p.PGID != shell.PGID && !in[p.PPID]) {
				continue
			}
			if !slices.Equal(p.Args, shell.Args) && !slices.Equal(p.Args, shell.Args[4:]) {
				return nil
			}
			in[p.PID], grew = true, true
		}
	}
	pids := make([]int, 0, len(in))
	for pid := range in {
		pids = append(pids, pid)
	}
	return pids
}
