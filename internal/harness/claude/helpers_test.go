package claude

import (
	"slices"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

func TestHelpersAreTheWholeFileWatcherOnly(t *testing.T) {
	// The arguments of Claude Code 2.1.358, some of its hook options left out.
	git := []string{"/opt/homebrew/bin/git", "-c", "protocol.ext.allow=never", "-c", "hook.pre-commit.enabled=false",
		"--literal-pathspecs", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=", "fsmonitor--daemon", "run"}
	shell := append([]string{"/bin/sh", "-c",
		`exec 3<&0; "$@" & watcher=$!; (read -r _ <&3; kill 0) & stopper=$!; wait $watcher; kill $stopper`, "sh"}, git...)
	watcher := func() []harness.Process {
		return []harness.Process{
			{PID: 10, PPID: 2, PGID: 10, Direct: true, Args: shell},
			{PID: 11, PPID: 10, PGID: 10, Args: git},
			{PID: 12, PPID: 10, PGID: 10, Args: shell},
		}
	}
	all := []int{10, 11, 12}
	job := harness.Process{PID: 20, PPID: 2, PGID: 20, Direct: true, Args: []string{"/bin/zsh", "-c", "npm run dev"}}
	for _, c := range []struct {
		name string
		edit func([]harness.Process) []harness.Process
		want []int
	}{
		{"the watcher", func(l []harness.Process) []harness.Process { return l }, all},
		{"its git ended", func(l []harness.Process) []harness.Process { return []harness.Process{l[0], l[2]} }, []int{10, 12}},
		{"beside a job", func(l []harness.Process) []harness.Process { return append(l, job) }, all},
		{"two of them", func(l []harness.Process) []harness.Process {
			for _, p := range watcher() {
				p.PID, p.PGID = p.PID+20, 30
				if p.PPID == 10 {
					p.PPID = 30
				}
				l = append(l, p)
			}
			return l
		}, []int{10, 11, 12, 30, 31, 32}},
		{"the agent's shell above it", func(l []harness.Process) []harness.Process { l[0].Direct = false; return l }, nil},
		{"in another's group", func(l []harness.Process) []harness.Process { l[0].PGID = 9; return l }, nil},
		{"a job under its shell", func(l []harness.Process) []harness.Process {
			return append(l, harness.Process{PID: 13, PPID: 10, PGID: 13, Args: []string{"sleep", "60"}})
		}, nil},
		{"a job under its git", func(l []harness.Process) []harness.Process {
			return append([]harness.Process{{PID: 13, PPID: 11, PGID: 13, Args: []string{"sleep", "60"}}}, l...)
		}, nil},
		{"a job in its group", func(l []harness.Process) []harness.Process {
			return append(l, harness.Process{PID: 13, PPID: 1, PGID: 10, Args: []string{"sleep", "60"}})
		}, nil},
		{"arguments not read", func(l []harness.Process) []harness.Process { l[1].Args = nil; return l }, nil},
		{"git alone", func(l []harness.Process) []harness.Process {
			return []harness.Process{{PID: 11, PPID: 2, PGID: 11, Direct: true, Args: git}}
		}, nil},
		{"another script", func(l []harness.Process) []harness.Process {
			l[0].Args = slices.Clone(shell)
			l[0].Args[2] += "; make"
			return l
		}, nil},
		{"another git command", func(l []harness.Process) []harness.Process {
			l[0].Args = append(slices.Clone(shell[:len(shell)-1]), "start")
			return l
		}, nil},
	} {
		got := (Plugin{}).Helpers(c.edit(watcher()))
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
