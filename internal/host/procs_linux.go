package host

import (
	"fmt"
	"os"
	"strings"
)

// watchedTable is the process table of observeProcesses, which looks each
// second while an adapter runs and once at a report. It stays ps on Linux: /proc gives a start as clock ticks
// since boot, and procps makes the time from it with a boot time and a rounding
// of its own, so a second reader could give one process two identities.
func watchedTable() (map[int]psRow, error) { return psTable() }

// processArgs reads pid's argument list.
func processArgs(pid int) ([]string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return nil, fmt.Errorf("/proc/%d/cmdline is empty", pid)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"), nil
}
