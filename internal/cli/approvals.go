package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/service"
)

func init() {
	register(
		command{"approval", "list", "List requests awaiting review (--all includes decided ones; --cursor)", approvalList},
		command{"approval", "show", "Read one request verbatim (APPROVAL)", approvalShow},
		command{"approval", "decide", "Answer with --option ID or --escalate to the owner (--approval, --reason)", approvalDecide},
	)
}

func approvalList(ctx context.Context, e *env, args []string) error {
	f := e.flags("approval list", agentOrOwner)
	all := f.Bool("all", false, "include decided requests")
	cursor := f.String("cursor", "", "continue from a previous page's next cursor")
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	page, err := c.Approvals(ctx, f.originator, *cursor, *all)
	if err != nil {
		return err
	}
	return f.print(page, func(w io.Writer) {
		if len(page.Approvals) == 0 {
			fmt.Fprintln(w, "no approvals")
			return
		}
		tw := table(w, "APPROVAL", "TASK", "STATE", "OPTIONS", "REQUEST")
		for _, a := range page.Approvals {
			row(tw, a.ID, a.TaskID, approvalState(a), strings.Join(optionIDs(a.Options), ","), title(a.ToolCall))
		}
		tw.Flush()
		more(w, page.NextCursor)
	})
}

func approvalShow(ctx context.Context, e *env, args []string) error {
	f := e.flags("approval show", agentOrOwner)
	id := f.idFlag("approval", "approval id")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "approval"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	a, err := c.Approval(ctx, f.originator, *id)
	if err != nil {
		return err
	}
	return f.print(a, func(w io.Writer) {
		tw := table(w)
		row(tw, "approval", a.ID)
		row(tw, "task", a.TaskID)
		row(tw, "attempt", a.AttemptID)
		row(tw, "state", approvalState(a))
		row(tw, "options", strings.Join(optionIDs(a.Options), ", "))
		if a.Decision != "" {
			row(tw, "decision", a.Decision+" by "+a.DecidedBy)
		}
		if a.Reason != "" {
			row(tw, "reason", a.Reason)
		}
		tw.Flush()
		var b bytes.Buffer
		// JSON strings may hold C1 and format characters verbatim; the
		// request is executor output, made terminal-safe like a transcript.
		if json.Indent(&b, a.Request, "  ", "  ") == nil {
			fmt.Fprintf(w, "\nrequest\n  %s\n", safeText(b.String()))
		}
	})
}

func approvalDecide(ctx context.Context, e *env, args []string) error {
	f := e.flags("approval decide", agentOrOwner)
	id := f.String("approval", "", "approval id")
	option := f.String("option", "", "an offered option id")
	escalate := f.Bool("escalate", false, "leave the decision to the owner")
	reason := f.String("reason", "", "why, for the record (optional)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "approval"); err != nil {
		return err
	}
	if *escalate == (*option != "") {
		return fmt.Errorf("give exactly one of --option or --escalate")
	}
	c := f.client()
	defer c.Close()
	a, err := c.Decide(ctx, *id, service.DecideRequest{Originator: f.originator, Option: *option, Escalate: *escalate, Reason: *reason})
	if err != nil {
		return err
	}
	return f.print(a, func(w io.Writer) { fmt.Fprintf(w, "approval %s: %s\n", a.ID, approvalState(a)) })
}

func approvalState(a service.Approval) string {
	s := a.State
	switch {
	case a.Decision != "":
		s += " (" + a.Decision + " by " + a.DecidedBy + ")"
	case a.Escalated:
		s += " (escalated to the owner)"
	}
	return s
}

func optionIDs(raw json.RawMessage) []string {
	var options []struct {
		OptionID  string `json:"optionId"`
		OwnerOnly bool   `json:"ownerOnly"`
	}
	_ = json.Unmarshal(raw, &options)
	out := []string{}
	for _, o := range options {
		// Marked in an agent's view only.
		if o.OwnerOnly {
			o.OptionID += " (owner only)"
		}
		out = append(out, o.OptionID)
	}
	return out
}

// title is what a tool call will do: its detail, else its
// title.
func title(raw json.RawMessage) string {
	var call struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(raw, &call)
	if call.Detail != "" {
		return firstLine(delivery.DetailLine(call.Detail))
	}
	return firstLine(call.Title)
}
