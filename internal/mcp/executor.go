package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/service"
)

// callTimeout bounds one delivery try: connect, write and the answer.
var callTimeout = 30 * time.Second

// DeliveryWindow bounds the bridge's retries while its host is unreachable.
var DeliveryWindow = 30 * time.Second

// outputWait bounds each write of an answer to the harness; tests set less.
var outputWait = local.WriteWait

// ServeExecutor runs the executor bridge (`cuejack mcp --executor`). Its
// host socket and session incarnation come from the environment the host
// passed in session/new; the attempt comes from the task_done arguments.
// Reports and sends use the detached host. Task reads use the local daemon.
// The bridge never looks up a "current" attempt. Its answers go through the
// bounded writer of the relay streams.
func ServeExecutor(ctx context.Context, r io.Reader, w io.Writer, getenv func(string) string) error {
	socket, incarnation := getenv(harness.EnvHostSocket), getenv(harness.EnvIncarnation)
	if socket == "" || incarnation == "" {
		return fmt.Errorf("executor bridge needs %s and %s from its host", harness.EnvHostSocket, harness.EnvIncarnation)
	}
	// host.Dir fixes this layout: <state>/hosts/<session>/host.sock.
	// Use that state, independent of HOME and the adapter's working directory.
	client := local.NewClient(filepath.Dir(filepath.Dir(filepath.Dir(socket))), service.Agent)
	defer client.Close()
	out := local.BoundedWriter(w, outputWait, ctx.Done(), func(error) {
		if c, ok := w.(io.Closer); ok {
			c.Close()
		}
	})
	return Serve(ctx, r, out, Server{Info: acp.Implementation{Name: "cuejack_executor", Version: "0"},
		Tools: []Tool{taskDone(socket, incarnation), ask(socket, incarnation), send(socket, incarnation), executorTask(client, incarnation)}})
}

// taskReader gives the read tool no control operations.
type taskReader interface {
	Task(context.Context, string, service.TaskQuery) (service.TaskDetail, error)
}

func executorTask(reader taskReader, incarnation string) Tool {
	inputSchema := schema(map[string]any{
		"taskId":   str("The task."),
		"brief":    alsoBrief,
		"activity": integer("Return this many activity lines (default 20).", 1, service.MaxActivity),
	}, "taskId")
	return Tool{
		Name: "task",
		Description: "Read a task's state, report, messages and activity. " +
			"Set brief to read also what the task was asked to do. " +
			"The task must be on this machine: a task your brief references, or one in your workspace that your originator holds. " +
			"For another task, your originator can add it to referenceTaskIds or forward it.",
		InputSchema: inputSchema,
		Call: func(ctx context.Context, c Call) Result {
			var a struct {
				TaskID   string
				Brief    bool
				Activity int
			}
			if err := decodeArgs(c.Arguments, &a, inputSchema); err != nil {
				return failure(err)
			}
			if err := need("taskId", a.TaskID); err != nil {
				return failure(err)
			}
			d, err := reader.Task(ctx, a.TaskID, service.TaskQuery{ExecutorIncarnation: incarnation, Activity: a.Activity})
			if err != nil {
				return failure(err)
			}
			return structured(detail(d, a.Brief, true, true))
		},
	}
}

func taskDone(socket, incarnation string) Tool {
	list := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	var inputSchema map[string]any
	tool := Tool{
		Name: "task_done",
		// What a structure decides is not said here: the attempt fence
		// refuses a wrong attemptId, and a waiting followUp refuses the
		// call with its own next action.
		Description: "Report the result of the Cuejack task you were given. Call it once, when the task is finished " +
			"or cannot be finished. Keep your turn until then, except to wait for an answer to ask: a turn that ends " +
			"without task_done shows your originator that the task stopped. " +
			"Give the typed fields (head, run, notRun, verdict, findings) only when the brief asks for them. " +
			"A field you leave out is unknown. " +
			"toolFeedback: optional; a tool or step that got in your way, the problem, and a suggestion. " +
			"files: optional; absolute paths of up to 8 files (8 MiB each, 16 MiB in all) for your originator, such as screenshots. " +
			"Cuejack stores a copy now; later changes to a file do not reach it.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"attemptId": map[string]any{"type": "string", "description": "The attempt id from the task prompt."},
				"outcome":   map[string]any{"type": "string", "enum": []string{"succeeded", "failed"}},
				"summary":   map[string]any{"type": "string", "description": "What was done and the result."},
				"branch":    map[string]any{"type": "string"},
				"commits":   list,
				"checks":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Checks run and their results."},
				"questions": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Open questions for the requester."},
				"verdict": map[string]any{"type": "string", "enum": []string{outputs.GO, outputs.NOGO},
					"description": "Reviewer only: GO or NOGO for the commit in head. Leave it out when the task asks for no merge decision."},
				"head": map[string]any{"type": "string", "description": "Git work only: the full sha of the commit you reviewed or left the branch at (git rev-parse HEAD). It must be a commit in your repository."},
				"findings": map[string]any{"type": "array", "description": "Reviewer only: each finding, most severe first.",
					"items": map[string]any{"type": "object", "required": []string{"id", "severity", "location", "scenario"},
						"properties": map[string]any{
							"id":       map[string]any{"type": "string", "description": "A short id. Keep the same id for the same finding in a later round."},
							"severity": map[string]any{"type": "string", "enum": []string{"P1", "P2", "P3"}},
							"location": map[string]any{"type": "string", "description": "file:line"},
							"scenario": map[string]any{"type": "string", "description": "Input and state that cause the wrong result."},
							"evidence": map[string]any{"type": "string", "description": "What you ran or read that shows it."},
							"cause":    map[string]any{"type": "string", "description": "The rule behind it."},
							"fix":      map[string]any{"type": "string", "description": "Optional: a suggested fix. The worker still fixes by the cause."},
						}}},
				"run": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Each check you ran (a test, a build, a source you verified), with its result."},
				"notRun": map[string]any{"type": "array", "description": "Each check you did not run, with the reason. It shows what the result does not prove.",
					"items": map[string]any{"type": "object", "required": []string{"check", "reason"},
						"properties": map[string]any{"check": map[string]any{"type": "string"}, "reason": map[string]any{"type": "string"}}}},
				"files": filesSchema(),
				"toolFeedback": map[string]any{"type": "array", "maxItems": outputs.MaxToolFeedback,
					"items": map[string]any{"type": "object", "required": []string{"tool", "problem", "suggestion"},
						"properties": map[string]any{"tool": map[string]any{"type": "string"}, "problem": map[string]any{"type": "string"},
							"suggestion": map[string]any{"type": "string"}}}},
			},
			"required":             []string{"attemptId", "outcome", "summary"},
			"additionalProperties": false,
		},
		Call: func(ctx context.Context, c Call) Result {
			// files are paths here and spool descriptors on the link.
			var a struct {
				host.Report
				Files []string `json:"files"`
			}
			if err := decodeArgs(c.Arguments, &a, inputSchema); err != nil {
				return failure(err)
			}
			r := a.Report
			if r.AttemptID == "" {
				return Result{Text: "attemptId is required: use the attempt id stated in the task prompt", IsError: true}
			}
			local, err := files.ReadLocal(a.Files)
			if err != nil {
				return Result{Text: err.Error(), IsError: true}
			}
			var res host.ReportResult
			err = spooled(ctx, socket, incarnation, local, func(fs []files.Spooled) error {
				r.Files = fs
				return deliver(ctx, socket, host.MethodReport, host.ReportParams{Incarnation: incarnation, Report: r}, &res, "report for attempt "+r.AttemptID)
			})
			var rpc *acp.RPCError
			switch {
			case errors.As(err, &rpc) && rpc.Code == host.CodeFollowUp:
				// Messages that wait for the task, in place of the report.
				return Result{Text: rpc.Message, IsError: true}
			case errors.As(err, &rpc):
				return Result{Text: "report rejected: " + rpc.Message, IsError: true}
			case err != nil:
				return Result{Text: "report not delivered: " + err.Error(), IsError: true}
			case res.Duplicate:
				return Result{Text: fmt.Sprintf("A report for attempt %s was already recorded; the original is kept.", r.AttemptID), Structured: res}
			}
			if res.TypedUnknown != "" {
				return Result{Text: fmt.Sprintf("Report recorded for attempt %s without the typed fields (%s): they are unknown.", r.AttemptID, res.TypedUnknown),
					Structured: res}
			}
			if res.HeadUnverified != "" {
				return Result{Text: fmt.Sprintf("Report recorded for attempt %s. Its head is not verified: %s.", r.AttemptID, res.HeadUnverified),
					Structured: res}
			}
			return Result{Text: fmt.Sprintf("Report recorded for attempt %s.", r.AttemptID), Structured: res}
		},
	}
	inputSchema = tool.InputSchema
	return tool
}

// send is the executor's way to tell another agent something: a sibling
// executor of the same originator, or that originator. The host journals
// the message under the turn that runs now; the daemon binds it at import.
// The tool returns that receipt only, never delivery.
func send(socket, incarnation string) Tool {
	sendSchema := schema(map[string]any{
		"to":    str("A handle from your task prompt: from the siblings list or the line \"Your originator\"."),
		"text":  str("The message, at most 16 KiB."),
		"files": filesSchema(),
	}, "to", "text")
	return Tool{
		Name: "send",
		Description: "Send information to a sibling executor or to your originator. Use a handle from your task prompt: the siblings list or the line \"Your originator\". " +
			"When you need an answer or an action from your originator, use ask, not send. " +
			"A sibling gets the message as input to its task: steered into its running turn when its adapter can steer, else queued: " +
			"it gets the message before its task_done is recorded or in its next turn, unless its task ends first. " +
			"Your originator gets it now: Cuejack wakes it when it is idle. " +
			"Do not send progress or status: Cuejack shows your activity. Do not send a copy of your final report: give it with task_done. " +
			"Cuejack stores the message and returns at once. If Cuejack refuses the send, a message to your task tells you why; " +
			"your originator is told instead when your task cannot receive it. " +
			"If the recipient task ends before taking a queued message, your originator gets a notice. " +
			"An identical send to the same agent within 10 minutes is stored once, so a retry after a lost reply is safe. " +
			"files: optional; absolute paths of up to 8 files (8 MiB each, 16 MiB in all); recipients share one read-only file.",
		InputSchema: sendSchema,
		Call: func(ctx context.Context, c Call) Result {
			var a struct {
				To, Text string
				Files    []string
			}
			if err := decodeArgs(c.Arguments, &a, sendSchema); err != nil {
				return failure(err)
			}
			if a.To == "" || a.Text == "" {
				return Result{Text: "to and text are required", IsError: true}
			}
			local, err := files.ReadLocal(a.Files)
			if err != nil {
				return Result{Text: err.Error(), IsError: true}
			}
			return journalSend(ctx, socket, incarnation, local, host.MethodSend, host.SendParams{Incarnation: incarnation, To: a.To, Text: a.Text}, "message to "+a.To,
				fmt.Sprintf("Stored for delivery to %s. If Cuejack refuses the send, a message to your task tells you why. "+
					"If the recipient task ends before taking a queued message, your originator gets a notice.", a.To))
		},
	}
}

// ask is the executor's way to ask its originator for an answer or an
// action: immediate, and never blocking.
func ask(socket, incarnation string) Tool {
	askSchema := schema(map[string]any{"text": str("The question, with the choices you see, at most 16 KiB.")}, "text")
	return Tool{
		Name: "ask",
		Description: "Ask your originator for an answer or an action that you need. Cuejack delivers it at once. " +
			"The call does not wait for the answer. Continue with the work that does not need it. " +
			"If you cannot continue, end your turn: the answer comes as your next input. " +
			"Do not wait with a background sleep or loop: Cuejack then shows the task as waiting for its own work. " +
			"Ask once: Cuejack shows your originator that the question is open until it answers. " +
			"Put the question and the choices you see in text. For information that needs no answer, use send.",
		InputSchema: askSchema,
		Call: func(ctx context.Context, c Call) Result {
			var a struct{ Text string }
			if err := decodeArgs(c.Arguments, &a, askSchema); err != nil {
				return failure(err)
			}
			if a.Text == "" {
				return Result{Text: "text is required", IsError: true}
			}
			return journalSend(ctx, socket, incarnation, nil, host.MethodAsk, host.SendParams{Incarnation: incarnation, Text: a.Text}, "ask",
				"Asked. Cuejack delivers it to your originator at once; the answer comes as input to your task. If Cuejack refuses the ask, a message to your task tells you why.")
		},
	}
}

// journalSend gives a send or an ask its id and has the host journal it.
func journalSend(ctx context.Context, socket, incarnation string, local []files.Local, method string, p host.SendParams, what, stored string) Result {
	// One id per call: the bridge's own retries record the message once.
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return Result{Text: "not stored: " + err.Error(), IsError: true}
	}
	p.SendID = "snd_" + hex.EncodeToString(id)
	var res host.SendResult
	err := spooled(ctx, socket, incarnation, local, func(fs []files.Spooled) error {
		p.Files = fs
		return deliver(ctx, socket, method, p, &res, what)
	})
	var rpc *acp.RPCError
	switch {
	case errors.As(err, &rpc):
		return Result{Text: "message refused: " + rpc.Message, IsError: true}
	case err != nil:
		// No answer: the host may have journaled it before the reply
		// was lost.
		return Result{Text: "The result is unknown (" + err.Error() + "): the message may have been stored. " +
			"Check before you send it again. An identical message within 10 minutes is stored once.", IsError: true}
	}
	return Result{Text: stored, Structured: res}
}

// deliver calls the host with the identity it was given, retrying only
// while the host cannot be reached. A host answer, success or rejection,
// ends the retries. The host journals the record before it answers success.
func deliver(ctx context.Context, socket, method string, params, out any, what string) error {
	deadline := time.Now().Add(DeliveryWindow)
	wait := 100 * time.Millisecond
	for {
		// Connect, write and the answer share one deadline, so a host that
		// accepts and never reads cannot hold the call past it.
		callCtx, cancel := context.WithTimeout(ctx, callTimeout)
		link, err := host.DialContext(callCtx, socket)
		if err == nil {
			err = link.Call(callCtx, method, params, out)
			link.Close()
		}
		cancel()
		var rpc *acp.RPCError
		if err == nil || errors.As(err, &rpc) {
			return err
		}
		if time.Now().Add(wait).After(deadline) || ctx.Err() != nil {
			return err
		}
		// The harness keeps the server's stderr: a stalled call shows why.
		fmt.Fprintf(os.Stderr, "cuejack executor bridge: %s not delivered yet, retrying: %v\n", what, err)
		// The server stops at once: the call ends with this error, its
		// outcome unknown to the caller.
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return err
		}
		if wait < 2*time.Second {
			wait *= 2
		}
	}
}

// filesSchema is the files argument of the executor's tools.
func filesSchema() map[string]any {
	return filesList("Absolute paths of local files to attach, in order: at most 8, 8 MiB each and 16 MiB in all.")
}

// spooled stores a call's files in the session's spool (host.MethodSpool),
// then makes the call that names them. A host that lost them (it restarted
// between the two) refuses the call with CodeSpoolLost: the files are
// stored again and the call made once more.
func spooled(ctx context.Context, socket, incarnation string, local []files.Local, call func([]files.Spooled) error) error {
	for try := 0; ; try++ {
		fs := make([]files.Spooled, 0, len(local))
		for _, l := range local {
			var sp files.Spooled
			if err := deliver(ctx, socket, host.MethodSpool, host.SpoolParams{Incarnation: incarnation, Name: l.Name, Data: l.Data}, &sp, "file "+l.Name); err != nil {
				return err
			}
			fs = append(fs, sp)
		}
		err := call(fs)
		var rpc *acp.RPCError
		if try == 0 && errors.As(err, &rpc) && rpc.Code == host.CodeSpoolLost {
			continue
		}
		return err
	}
}
