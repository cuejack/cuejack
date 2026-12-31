package procrun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// ErrOutputIncomplete reports that a command's deadline ended before its
// output was read to the end: what was read is a truncated prefix, never a
// result.
var ErrOutputIncomplete = errors.New("output not read to the end before the deadline")

// Drained is a started command whose output this package reads through
// pipes of its own.
//
// exec.Cmd's WaitDelay gives reading the output a bound of its own that
// starts when the command exits. Under load the copy can run late: a short
// bound closed the pipe on a command that had succeeded (ps failed with
// exec.ErrWaitDelay), and a bound as long as the deadline added to it (a
// listing bounded at 3 s returned at 6 s). Here reading shares
// the command's one deadline: output still unread when it ends is
// ErrOutputIncomplete.
type Drained struct {
	cmd    *exec.Cmd
	reads  []*os.File
	dsts   []io.Writer
	copied chan copyEnd
}

// copyEnd is how one stream's copy ended: at EOF or a failure (the pipe
// closed), or stopped by WaitExit (the pipe stays open to be read).
type copyEnd struct {
	i       int
	err     error
	stopped bool
}

// StartDrained starts cmd, made with exec.CommandContext, and copies its
// stdout and stderr into the writers cmd names, each through a pipe whose
// write end only the command holds. A nil writer or an *os.File is left to
// exec.
func StartDrained(cmd *exec.Cmd) (*Drained, error) {
	d := &Drained{cmd: cmd}
	var writes []*os.File
	closeAll := func() {
		for _, f := range append(writes, d.reads...) {
			f.Close()
		}
	}
	for _, out := range []*io.Writer{&cmd.Stdout, &cmd.Stderr} {
		if *out == nil {
			continue
		}
		if _, isFile := (*out).(*os.File); isFile {
			continue
		}
		r, w, err := os.Pipe()
		if err != nil {
			closeAll()
			return nil, err
		}
		d.reads, writes, d.dsts = append(d.reads, r), append(writes, w), append(d.dsts, *out)
		*out = w
	}
	err := cmd.Start()
	for _, w := range writes {
		w.Close() // the command holds its own copy
	}
	if err != nil {
		for _, r := range d.reads {
			r.Close()
		}
		return nil, err
	}
	d.copied = make(chan copyEnd, len(d.reads))
	for i, r := range d.reads {
		go func() {
			_, err := io.Copy(d.dsts[i], r)
			if errors.Is(err, os.ErrDeadlineExceeded) {
				d.copied <- copyEnd{i: i, stopped: true}
				return
			}
			// A writer that refused (an output cap) closes the pipe, so the
			// command gets EPIPE instead of blocking until the deadline.
			r.Close()
			d.copied <- copyEnd{i: i, err: err}
		}()
	}
	return d, nil
}

// Wait waits for the command, calls exited (if not nil) once it is reaped,
// and then for the rest of its output, until ctx, the context the command
// was made with, ends. It returns ErrOutputIncomplete when ctx ended first,
// else the error of a copy, else the command's.
func (d *Drained) Wait(ctx context.Context, exited func()) error {
	err := d.cmd.Wait()
	if exited != nil {
		exited()
	}
	var copyErr error
	for pending := len(d.reads); pending > 0; pending-- {
		var end copyEnd
		select {
		case end = <-d.copied: // output read whole counts even at the deadline
		default:
			select {
			case end = <-d.copied:
			case <-ctx.Done():
				return d.incomplete(ctx, pending)
			}
		}
		if copyErr == nil {
			copyErr = end.err
		}
	}
	if copyErr != nil {
		return copyErr
	}
	return err
}

// WaitExit waits for the command and then reads only what it left in its
// pipes, without waiting for the end of a pipe that a process it left
// behind still holds: the command, reaped, can write no more. What is read
// is all the command wrote, not proof that it wrote all it meant to; the
// caller needs its own proof of completeness (an end marker). A deadline
// that ends first is ErrOutputIncomplete.
func (d *Drained) WaitExit(ctx context.Context) error {
	err := d.cmd.Wait()
	if ctx.Err() != nil {
		return d.incomplete(ctx, len(d.reads))
	}
	// A past deadline ends the copies' wait on a pipe without losing what
	// the pipe holds.
	for _, r := range d.reads {
		r.SetReadDeadline(time.Unix(1, 0))
	}
	var copyErr error
	open := make([]bool, len(d.reads))
	for pending := len(d.reads); pending > 0; pending-- {
		select {
		case end := <-d.copied:
			open[end.i] = end.stopped
			if copyErr == nil {
				copyErr = end.err
			}
		case <-ctx.Done():
			return d.incomplete(ctx, pending)
		}
	}
	for i, r := range d.reads {
		if !open[i] {
			continue
		}
		if e := d.readAvailable(ctx, i); e != nil && copyErr == nil {
			copyErr = e
		}
		r.Close()
	}
	if copyErr != nil {
		return copyErr
	}
	return err
}

// readAvailable reads stream i until its pipe is empty or ends, never
// waiting for more.
func (d *Drained) readAvailable(ctx context.Context, i int) error {
	r := d.reads[i]
	if err := r.SetReadDeadline(time.Time{}); err != nil {
		return err
	}
	rc, err := r.SyscallConn()
	if err != nil {
		return err
	}
	buf := make([]byte, 32<<10)
	for ctx.Err() == nil {
		var n int
		var rerr error
		// The pipe is nonblocking: a read that would wait answers EAGAIN.
		if err := rc.Read(func(fd uintptr) bool { n, rerr = syscall.Read(int(fd), buf); return true }); err != nil {
			return err
		}
		switch {
		case n > 0:
			if _, err := d.dsts[i].Write(buf[:n]); err != nil {
				return err
			}
		case rerr == syscall.EINTR:
		case rerr == syscall.EAGAIN, n == 0 && rerr == nil:
			return nil // empty, or ended
		default:
			return rerr
		}
	}
	return fmt.Errorf("%w: %v", ErrOutputIncomplete, ctx.Err())
}

// incomplete ends the copies still reading (pending of them) when ctx
// ended first.
func (d *Drained) incomplete(ctx context.Context, pending int) error {
	for _, r := range d.reads {
		r.Close()
	}
	for ; pending > 0; pending-- {
		<-d.copied
	}
	return fmt.Errorf("%w: %v", ErrOutputIncomplete, ctx.Err())
}
