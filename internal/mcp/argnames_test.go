package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
)

// argumentConcepts gives each argument name of the agent tools the one
// concept it names. Two names with one concept, or a name that
// is not here, fail TestOneConceptOneArgumentName: a new argument either
// reuses the name of its concept or adds a new concept.
var argumentConcepts = map[string]string{
	// Ids: the name of the field a result shows them under; plural for an array.
	"taskId":           "one task",
	"taskIds":          "many tasks",
	"referenceTaskIds": "tasks whose reports go with a brief",
	"files":            "local file paths to attach",
	"contextId":        "one context",
	"attemptId":        "one attempt",
	"approvalId":       "one permission request",
	"optionId":         "one option of a permission request",
	"questionId":       "one executor question",
	"handle":           "the caller's own joined handle",
	"key":              "the request key of a repeat",
	"note":             "why a turn ends with nothing for the user",
	"ack":              "notices the caller handled",
	"cursor":           "the next page",
	// Roles: who or what a call addresses.
	"to":      "the agent a call goes to",
	"replyTo": "the message a send replies to",
	"agent":   "the agent to read",
	// Text and its delivery.
	"text":     "message text",
	"brief":    "a task's brief",
	"title":    "a task's title",
	"name":     "an agent's name",
	"delivery": "what a busy recipient does with a message",
	// Settings and places.
	"provider":    "a harness provider",
	"profile":     "an owner's profile",
	"model":       "a model",
	"effort":      "a reasoning effort",
	"mode":        "a session mode",
	"speed":       "a speed",
	"cwd":         "a working directory",
	"machine":     "a paired machine",
	"workspace":   "a workspace",
	"worktree":    "a new git worktree or none",
	"base":        "the start of a new worktree",
	"branch":      "a git branch",
	"defaultBase": "the repository default base",
	"start":       "when a task starts",
	"keepSession": "keep the harness session at close",
	"members":     "a swarm's executors",
	"finalizer":   "the member that hands in a swarm's result",
	"role":        "what a swarm member does",
	"count":       "how many members of one kind",
	// Reading and listing.
	"view":        "the tasks branches view",
	"assigned":    "tasks other agents gave",
	"reason":      "why, for the record; in tasks the line's reason",
	"all":         "also accepted and canceled tasks",
	"gone":        "also agents that ended",
	"scope":       "which agents",
	"wholeReport": "the whole report",
	"detail":      "message texts, activity and settings",
	"activity":    "activity lines",
	"waitSeconds": "how long a read waits",
	"inputFrom":   "a request's input from a byte",
	"since":       "usage since",
	"by":          "usage groups",
	// Answers and closing.
	"close":    "also close the contexts",
	"content":  "a question's form values",
	"decline":  "no answer to a question",
	"escalate": "leave it to the owner",
	// Reports (report and task_done).
	"outcome":      "a report's outcome",
	"summary":      "a report's summary",
	"commits":      "commits made",
	"checks":       "checks run",
	"questions":    "open questions",
	"verdict":      "a reviewer's verdict",
	"head":         "the commit a report is about",
	"findings":     "a reviewer's findings",
	"run":          "checks run, typed",
	"notRun":       "checks not run, typed",
	"toolFeedback": "tool feedback",
}

// argumentTypes are names whose JSON type differs between tools on
// purpose: brief is a text in delegate and asks for that text in task.
var argumentTypes = map[string]bool{"brief": true}

// The hook tool, called by harness hooks, takes the harness's own payload
// names.
func TestOneConceptOneArgumentName(t *testing.T) {
	t.Parallel()
	tools := append(OriginatorTools(nil, &Joined{}), taskDone("", ""), ask("", ""), send("", ""), executorTask(nil, ""))
	byConcept := map[string]string{}
	for name, concept := range argumentConcepts {
		if other, ok := byConcept[concept]; ok {
			t.Errorf("%s and %s name one concept (%s)", name, other, concept)
		}
		byConcept[concept] = name
	}
	types := map[string]string{}
	for _, tool := range tools {
		for name, prop := range tool.InputSchema["properties"].(map[string]any) {
			if _, ok := argumentConcepts[name]; !ok {
				t.Errorf("%s: argument %s has no concept in argumentConcepts: reuse the name of its concept or add one", tool.Name, name)
			}
			typ, _ := prop.(map[string]any)["type"].(string)
			if was, ok := types[name]; ok && was != typ && !argumentTypes[name] {
				t.Errorf("%s: argument %s is %s here and %s in another tool", tool.Name, name, typ, was)
			}
			types[name] = typ
		}
	}
}

func TestUnknownArgumentNamesTheRightOne(t *testing.T) {
	t.Parallel()
	tools := map[string]Tool{}
	for _, tool := range append(OriginatorTools(nil, Explicit("me")), ask("", "")) {
		tools[tool.Name] = tool
	}
	for _, c := range []struct{ tool, args, want string }{
		{"accept", `{"taskId":"t"}`, `unknown argument "taskId": this tool takes taskIds; see its input schema`},
		{"cancel", `{"taskIds":["t"]}`, `unknown argument "taskIds": this tool takes taskId;`},
		{"respond", `{"option":"allow"}`, `unknown argument "option": this tool takes optionId;`},
		{"send", `{"whenBusy":"steer"}`, `unknown argument "whenBusy": this tool takes delivery, files, key, replyTo, text, to`},
		{"tasks", `{"state":"working"}`, `unknown argument "state": this tool takes all, assigned, cursor, reason, view`},
		{"ask", `{"question":"A or B?"}`, `unknown argument "question": this tool takes text`},
	} {
		// Every field is unknown to an empty struct; the schema names the right one.
		err := decodeArgs(json.RawMessage(c.args), &struct{}{}, tools[c.tool].InputSchema)
		var e *service.Error
		if !errors.As(err, &e) || e.Code != service.InvalidArgument || !strings.Contains(e.Message, c.want) {
			t.Errorf("%s %s = %v, want %q", c.tool, c.args, err, c.want)
		}
	}
}

// resolveOnly resolves a caller to itself; any other call panics, which
// TestToolsAcceptOnlySchemaKeys counts as a call that got past decoding.
type resolveOnly struct{ Service }

func (resolveOnly) Resolve(_ context.Context, who string) (string, error) { return who, nil }

func TestToolsAcceptOnlySchemaKeys(t *testing.T) {
	t.Parallel()
	c := resolveOnly{}
	tools := append(OriginatorTools(c, Explicit("me")), joinTools(c, &Joined{})...)
	tools = append(tools, hookTool(c, Explicit("me")), taskDone("", ""), ask("", ""), send("", ""), executorTask(nil, ""))
	probes := map[string]bool{"headUnverified": true, "id": true}
	for _, tool := range tools {
		for name := range tool.InputSchema["properties"].(map[string]any) {
			probes[name] = true
		}
	}
	for _, tool := range tools {
		props := tool.InputSchema["properties"].(map[string]any)
		keys := []string{}
		for name := range probes {
			if _, ok := props[name]; !ok {
				keys = append(keys, name)
			}
		}
		for name := range props {
			keys = append(keys, strings.ToUpper(name[:1])+name[1:])
		}
		for _, key := range keys {
			args, _ := json.Marshal(map[string]any{key: "x"})
			text := func() (text string) {
				defer func() {
					if r := recover(); r != nil {
						text = fmt.Sprint("called past decoding: ", r)
					}
				}()
				return tool.Call(context.Background(), Call{Arguments: args}).Text
			}()
			if !strings.Contains(text, "unknown argument") {
				t.Errorf("%s accepts %s: %s", tool.Name, key, text)
			}
		}
	}
	// A nested key is the schema's too.
	r := taskDone("", "").Call(context.Background(), Call{Arguments: json.RawMessage(
		`{"attemptId":"a","outcome":"failed","summary":"s","findings":[{"id":"F","severity":"P1","location":"x","scenario":"y","extra":"z"}]}`)})
	if !strings.Contains(r.Text, `unknown argument "findings[0].extra": findings[0] takes cause, evidence, fix, id, location, scenario, severity`) {
		t.Error(r.Text)
	}
}
