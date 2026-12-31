package harness

import (
	"context"
	"errors"
	"syscall"
)

// ProcessState is what the OS says of a pid against a process start time.
type ProcessState int

const (
	// ProcessUnknown: the check failed or did not finish; no evidence.
	ProcessUnknown ProcessState = iota
	// ProcessSame: the pid is alive and started at that time.
	ProcessSame
	// ProcessGone: the pid is dead, or a process that started at another
	// time holds it (the pid was reused).
	ProcessGone
)

// lstart is the form of a start time that `ps -o lstart=` prints in the C
// locale.
const lstart = "Mon Jan _2 15:04:05 2006"

// ProcessStart returns what `LC_ALL=C TZ=UTC ps -o lstart= -p <pid>` prints,
// trimmed (the format Claude Code writes as procStart). Any failure is an
// error: a pid that is not listed, a read that failed or whose ctx ended.
func ProcessStart(ctx context.Context, pid int) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return processStart(ctx, pid)
}

// CheckProcess compares a pid's process with a start time, string-equal; it
// never parses the time. Gone needs proof: kill(pid, 0) says no such
// process, or its start time read now is another (the pid was reused). Any
// failed check is unknown.
func CheckProcess(ctx context.Context, pid int, start string) ProcessState {
	if pid <= 0 || start == "" {
		return ProcessUnknown
	}
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return ProcessGone
	}
	got, err := ProcessStart(ctx, pid)
	switch {
	case err != nil:
		return ProcessUnknown
	case got == start:
		return ProcessSame
	}
	return ProcessGone
}
