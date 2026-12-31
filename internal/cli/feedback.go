package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
)

func init() {
	register(
		command{"feedback", "list", "List the tool feedback executors reported in task_done, newest first (--since DATE)", feedbackList},
	)
}

func feedbackList(ctx context.Context, e *env, args []string) error {
	f := e.flags("feedback list", ownerOnly)
	since := f.String("since", "", "only reports recorded on or after this UTC date (YYYY-MM-DD)")
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.ToolFeedback(ctx, *since)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		if len(out.Reports) == 0 {
			fmt.Fprintln(w, "no tool feedback")
			return
		}
		// Executor text is shown on one line each, without terminal controls.
		line := func(s string) string { return strings.Join(strings.Fields(safeText(s)), " ") }
		for _, r := range out.Reports {
			fmt.Fprintf(w, "%s %s %s/%s", r.RecordedAt, r.TaskID, line(r.Profile), line(r.Provider))
			for _, s := range [][2]string{{"model", r.Model}, {"effort", r.Effort}, {"speed", r.Speed}} {
				if s[1] != "" {
					fmt.Fprintf(w, " %s=%s", s[0], line(s[1]))
				}
			}
			fmt.Fprintf(w, " adapter=%s harness=%s\n", known(line(r.AdapterVersion)), known(line(r.HarnessVersion)))
			for _, x := range r.ToolFeedback {
				fmt.Fprintf(w, "  %s: %s\n    suggestion: %s\n", line(x.Tool), line(x.Problem), line(x.Suggestion))
			}
		}
		if out.More {
			fmt.Fprintln(w, "Older reports are left out; use --since.")
		}
	})
}

func known(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
