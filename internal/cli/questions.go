package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/cuejack/cuejack/internal/service"
)

func init() {
	register(
		command{"question", "list", "List executor questions awaiting an answer (--all includes answered and ended ones; --cursor)", questionList},
		command{"question", "show", "Read one question with its form, field by field (QUESTION)", questionShow},
		command{"question", "answer", "Answer with --field NAME=VALUE (repeat) or --content JSON, or --decline, or --escalate (--question, --reason); " +
			"accept a URL question with neither", questionAnswer},
	)
}

func questionList(ctx context.Context, e *env, args []string) error {
	f := e.flags("question list", agentOrOwner)
	all := f.Bool("all", false, "include answered and ended questions")
	cursor := f.String("cursor", "", "continue from a previous page's next cursor")
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	page, err := c.Questions(ctx, f.originator, *cursor, *all)
	if err != nil {
		return err
	}
	return f.print(page, func(w io.Writer) {
		if len(page.Questions) == 0 {
			fmt.Fprintln(w, "no questions")
			return
		}
		tw := table(w, "QUESTION", "TASK", "STATE", "MODE", "MESSAGE")
		for _, q := range page.Questions {
			row(tw, q.ID, q.TaskID, questionState(q), q.Mode, safeText(firstLine(q.Message)))
		}
		tw.Flush()
		more(w, page.NextCursor)
	})
}

func questionShow(ctx context.Context, e *env, args []string) error {
	f := e.flags("question show", agentOrOwner)
	id := f.idFlag("question", "question id")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "question"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	q, err := c.Question(ctx, f.originator, *id)
	if err != nil {
		return err
	}
	return f.print(q, func(w io.Writer) {
		tw := table(w)
		row(tw, "question", q.ID)
		row(tw, "task", q.TaskID)
		row(tw, "attempt", q.AttemptID)
		row(tw, "state", questionState(q))
		row(tw, "mode", q.Mode)
		if q.URL != "" {
			row(tw, "url", safeText(q.URL))
		}
		if q.Refusal != "" {
			row(tw, "refused", safeText(q.Refusal))
		}
		if q.Action != "" {
			row(tw, "answer", q.Action+" by "+q.AnsweredBy)
		}
		if len(q.Content) > 0 {
			row(tw, "content", safeText(string(q.Content)))
		}
		if q.Reason != "" {
			row(tw, "reason", q.Reason)
		}
		tw.Flush()
		// The message and form are executor output, made terminal-safe.
		fmt.Fprintf(w, "\n%s\n", safeText(q.Message))
		if len(q.Fields) > 0 {
			fmt.Fprintln(w)
			tw = table(w, "FIELD", "TITLE", "ACCEPTS")
			for _, x := range q.Fields {
				name := x.Name
				if x.Required {
					name += " (required)"
				}
				row(tw, name, safeText(firstLine(x.Title)), safeText(x.Hint))
			}
			tw.Flush()
		}
	})
}

func questionAnswer(ctx context.Context, e *env, args []string) error {
	f := e.flags("question answer", agentOrOwner)
	id := f.String("question", "", "question id")
	content := f.String("content", "", "the answer as a JSON object, one value per form field")
	var fields list
	f.Var(&fields, "field", "NAME=VALUE for one form field (repeatable); a list is comma-separated; VALUE - reads one line from stdin, for a secret")
	decline := f.Bool("decline", false, "do not answer; the executor continues without an answer")
	escalate := f.Bool("escalate", false, "leave the answer to the owner")
	reason := f.String("reason", "", "why, for the record (optional)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "question"); err != nil {
		return err
	}
	if *content != "" && len(fields) > 0 {
		return fmt.Errorf("give --content or --field, not both")
	}
	c := f.client()
	defer c.Close()
	in := service.AnswerRequest{Originator: f.originator, Decline: *decline, Escalate: *escalate, Reason: *reason}
	switch {
	case *content != "":
		in.Content = json.RawMessage(*content)
	case len(fields) > 0:
		q, err := c.Question(ctx, f.originator, *id)
		if err != nil {
			return err
		}
		if in.Content, err = formContent(q, fields, os.Stdin); err != nil {
			return err
		}
	}
	q, err := c.Answer(ctx, *id, in)
	if err != nil {
		return err
	}
	return f.print(q, func(w io.Writer) { fmt.Fprintf(w, "question %s: %s\n", q.ID, questionState(q)) })
}

// formContent builds an answer from NAME=VALUE pairs, typed by the form:
// numbers and booleans are parsed, a list is comma-separated, and "-"
// reads the value from one line of stdin, so a secret stays out of argv.
func formContent(q service.Question, pairs []string, stdin io.Reader) (json.RawMessage, error) {
	types := map[string]string{}
	for _, x := range q.Fields {
		types[x.Name] = x.Type
	}
	in := bufio.NewReader(stdin)
	values := map[string]any{}
	for _, p := range pairs {
		name, value, ok := strings.Cut(p, "=")
		if !ok {
			return nil, fmt.Errorf("--field %q: give NAME=VALUE", p)
		}
		kind, known := types[name]
		if !known {
			return nil, fmt.Errorf("--field %q: the form has no field %q", p, name)
		}
		if value == "-" {
			line, err := in.ReadString('\n')
			if err != nil && line == "" {
				return nil, fmt.Errorf("--field %s=-: no line on stdin", name)
			}
			value = strings.TrimRight(line, "\r\n")
		}
		switch kind {
		case "number", "integer":
			// The text itself: a float would change its last digits.
			if _, err := strconv.ParseFloat(value, 64); err != nil || !json.Valid([]byte(value)) {
				return nil, fmt.Errorf("--field %s: give a %s", name, kind)
			}
			values[name] = json.Number(value)
		case "boolean":
			b, err := strconv.ParseBool(value)
			if err != nil {
				return nil, fmt.Errorf("--field %s: give true or false", name)
			}
			values[name] = b
		case "array":
			items := []string{}
			for _, s := range strings.Split(value, ",") {
				if s = strings.TrimSpace(s); s != "" {
					items = append(items, s)
				}
			}
			values[name] = items
		default:
			values[name] = value
		}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(values); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}

func questionState(q service.Question) string {
	s := q.Shown()
	switch {
	case q.Action != "":
		s += " (" + q.Action + " by " + q.AnsweredBy + ")"
	case q.Escalated:
		s += " (escalated to the owner)"
	}
	return s
}
