package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func init() {
	register(
		command{"input", "send", "Owner only: send text to a session the user started, as the user's own input (HANDLE --text; --key)", inputSend},
		command{"input", "show", "Owner only: show an input's state: recorded, unknown, delivered or refused (INPUT)", inputShow},
	)
}

func inputSend(ctx context.Context, e *env, args []string) error {
	f := e.flags("input send", ownerOnly)
	to := f.idFlag("agent", "the session's handle")
	text := f.String("text", "", "the text, as the user would type it")
	key := f.String("key", "", "request key; a retry with the same key returns the original and sends nothing again (default: a new key)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := errors.Join(need(*to, "agent"), need(*text, "text")); err != nil {
		return err
	}
	if *key == "" {
		*key = task.NewKey()
	}
	c := f.client()
	defer c.Close()
	out, err := c.SendInput(ctx, service.InputRequest{To: *to, Text: *text, Key: *key})
	if err != nil {
		return recoverable(e, err, *key, "input")
	}
	return f.print(out, func(w io.Writer) { showInput(w, out) })
}

func inputShow(ctx context.Context, e *env, args []string) error {
	f := e.flags("input show", ownerOnly)
	id := f.idFlag("input", "the input's id")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "input"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Input(ctx, *id)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) { showInput(w, out) })
}

func showInput(w io.Writer, in service.InputView) {
	fmt.Fprintf(w, "input %s  to %s  %s  key %s\n", in.ID, in.To, in.State, in.Key)
	if in.Reason != "" {
		fmt.Fprintf(w, "reason: %s\n", oneSafeLine(in.Reason))
	}
	if in.ItemAt != "" {
		fmt.Fprintf(w, "conversation item seen: %s\n", in.ItemAt)
	}
	if in.Deduplicated {
		fmt.Fprintln(w, "(this key was used before; this is that input, not a new one)")
	}
}
