package harness

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// processStart reads the start from the kernel's process table, which ps
// prints: a status read checks each Claude Code session's process every few
// seconds, and a ps for each cost more than the read.
func processStart(_ context.Context, pid int) (string, error) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return "", fmt.Errorf("kern.proc.pid of %d: %w", pid, err)
	}
	if int(k.Proc.P_pid) != pid {
		return "", fmt.Errorf("kern.proc.pid of %d: no such process", pid)
	}
	return time.Unix(k.Proc.P_starttime.Unix()).UTC().Format("Mon Jan _2 15:04:05 2006"), nil
}
