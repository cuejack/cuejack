package redact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"syscall"
)

// A Described error states itself in fixed words; Cause uses its
// Describe.
type Described interface {
	Describe() string
}

// Cause is err for a log line or a stored status: fixed words and codes
// only. It never copies an error's text, which can hold a URL, a peer's
// message or a process's output.
func Cause(err error) string {
	var (
		d    Described
		exit *exec.ExitError
		syn  *json.SyntaxError
		typ  *json.UnmarshalTypeError
		op   *net.OpError
		path *os.PathError
		no   syscall.Errno
		tmo  interface{ Timeout() bool }
	)
	switch {
	case err == nil:
		return ""
	case errors.As(err, &d):
		return d.Describe()
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded),
		errors.As(err, &tmo) && tmo.Timeout():
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &exit):
		return exit.ProcessState.String()
	case errors.Is(err, exec.ErrNotFound):
		return "executable not found"
	case errors.As(err, &syn), errors.As(err, &typ):
		return "decode error"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "truncated"
	case errors.Is(err, io.EOF), errors.Is(err, net.ErrClosed), errors.Is(err, os.ErrClosed):
		return "closed"
	case errors.As(err, &op):
		return "network " + op.Op + errnoOf(err)
	case errors.As(err, &path):
		return path.Op + errnoOf(err)
	case errors.As(err, &no):
		return no.Error()
	}
	return fmt.Sprintf("%T", innermost(err))
}

// errnoOf is ": " and err's operating system error number's fixed text,
// or "".
func errnoOf(err error) string {
	var no syscall.Errno
	if errors.As(err, &no) {
		return ": " + no.Error()
	}
	return ""
}

func innermost(err error) error {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return err
		}
		err = next
	}
}

// Op names the operation or stage an error failed in. Err stays in the
// chain for errors.Is and errors.As, never in the text.
func Op(name string, err error) error {
	if err == nil {
		return nil
	}
	return &OpError{Name: name, Err: err}
}

// OpError is an error of a named operation; see Op.
type OpError struct {
	Name string
	Err  error
}

func (e *OpError) Error() string    { return e.Describe() }
func (e *OpError) Describe() string { return e.Name + ": " + Cause(e.Err) }
func (e *OpError) Unwrap() error    { return e.Err }

// Fixed is an error whose text is fixed by Cuejack: it is its own
// description.
type Fixed string

func (e Fixed) Error() string    { return string(e) }
func (e Fixed) Describe() string { return string(e) }
