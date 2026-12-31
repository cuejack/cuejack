package procrun

import (
	"context"
	"os/exec"
	"syscall"
)

// signalGroup signals a process group; tests record its calls.
var signalGroup = func(pgid int, sig syscall.Signal) error { return syscall.Kill(-pgid, sig) }

// RunGroup runs cmd, made with exec.CommandContext(ctx, ...), in its own
// process group, and kills that whole group on every end: through
// Cmd.Cancel when ctx ends (the command is unreaped then, so its group
// exists), and once more as soon as the command is reaped, before the rest
// of its output is read (StartDrained), so a helper of the group that held
// an output pipe is gone and the read ends. A group id is not reused while
// a member lives, so the signal after the reap reaches only what is left of
// this group; it needs no identity lookup, so nothing on this path waits
// for ps. Residual: a descendant that left the group (setsid) outlives it
// and, holding a pipe, makes the output incomplete at ctx's deadline; once
// every member is gone the id could in principle be taken by a new group in
// the instant before the final signal.
func RunGroup(ctx context.Context, cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return signalGroup(cmd.Process.Pid, syscall.SIGKILL) }
	d, err := StartDrained(cmd)
	if err != nil {
		return err
	}
	return d.Wait(ctx, func() { _ = signalGroup(cmd.Process.Pid, syscall.SIGKILL) })
}
