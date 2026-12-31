package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/display"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/harness"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// MaxNoticeWait bounds one waiting notices call below Codex's default 60 s
// MCP tool timeout, so the client never abandons a wait the daemon still holds.
const MaxNoticeWait = 50

// MaxTaskWait bounds the task tool's wait in seconds: one watch read.
const MaxTaskWait = int(service.MaxWatchWait / time.Second)

// waitForStep joins the task's watch now and waits for its next delta: a new
// activity line or a state change. A task that already ended returns at once.

func waitForStep(ctx context.Context, c Service, who, taskID string, wait time.Duration) error {
	snap, err := c.Watch(ctx, service.WatchRequest{Originator: who, TaskID: taskID})
	if e := (*service.Error)(nil); errors.As(err, &e) && e.Code == service.NotFound {
		return waitRemote(ctx, c, who, taskID, wait)
	}
	if err != nil || snap.Snapshot == nil || len(snap.Snapshot.Tasks) == 0 || task.Terminal(snap.Snapshot.Tasks[0].State) {
		return err
	}
	_, err = c.Watch(ctx, service.WatchRequest{Originator: who, TaskID: taskID, Cursor: snap.Cursor, Wait: wait})
	return err
}

// remotePoll is how often a wait for a task on another machine reads it
// again.
const remotePoll = 2 * time.Second

// waitRemote waits for a task another machine runs to change: it reads
// the task again until its version moves, it ends, or wait passes. Any
// other answer is left to the read that follows.
func waitRemote(ctx context.Context, c Service, who, taskID string, wait time.Duration) error {
	first, err := c.Task(ctx, taskID, service.TaskQuery{Originator: who})
	if err != nil || first.Machine == "" || task.Terminal(first.State) {
		return nil
	}
	deadline := time.Now().Add(wait)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(remotePoll, left)):
		}
		d, err := c.Task(ctx, taskID, service.TaskQuery{Originator: who})
		if err != nil || d.Version != first.Version || task.Terminal(d.State) {
			return nil
		}
	}
}

const instructions = `Cuejack runs tasks on executor agents in the background.
Delegate a task and keep working: its result comes to you as a notice. providers lists what you can delegate to.
For each notice: read the task if you need its report, then accept a good result, or follow up:
send to a task that has not ended, or delegate with its contextId after it ended.
After /bg or a fork, your tasks usually follow you. Claim a task only if Cuejack offers it or does not find it.
To talk to another agent session, find it with agents and use send.`

// joinInstructions lead the instructions where calls bind by a joined handle.
const joinInstructions = `First call join once for this conversation. Pass the handle that it returns in every other Cuejack call.
Each conversation needs its own handle. Messages and results for you wait until you read them with notices.
`

// originatorServer is the originator server of binder b, its bound calls'
// eras going to reports.
func originatorServer(ctx context.Context, c Service, b Binder, version string, log *onceLog, reports *eras) Server {
	text, tools := instructions, listTools(c, b, reports)
	if _, ok := joinedOf(b); ok {
		text = joinInstructions + text
	}
	hidden := false
	if n, ok := b.(Nested); ok {
		if why := n.Hidden(ctx); why != "" {
			log.print("cuejack mcp: no originator tools are listed: " + why)
			text, tools, hidden = "", []Tool{}, true
		}
	}
	if _, executor := b.(Nested); executor {
		tools = slices.DeleteFunc(tools, func(t Tool) bool { return t.Name == delivery.NoReplyTool })
	}
	s := Server{Info: acp.Implementation{Name: "cuejack", Version: version}, Instructions: text, Tools: tools,
		Unlisted: []Tool{hookTool(c, b)}, Log: log}
	s.extend(eventMethods(c, b, nil, "", false))
	if !hidden {
		// The skill teaches the tools: where they are hidden, so is it.
		s.extend(skillMethods())
	}
	return s
}

// OriginatorToolNames names the originator tools, in OriginatorTools' order;
// Claude Code's plugin pre-approves them by name.
func OriginatorToolNames() []string {
	tools := OriginatorTools(nil, nil) // building the list calls nothing
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	return names
}

// OriginatorTools lists the originator tools. Where calls bind by a joined
// handle (Joined), join and leave come first and every other tool takes
// the handle.
func OriginatorTools(c Service, b Binder) []Tool {
	return listTools(c, b, nil)
}

// listTools is OriginatorTools, reporting the era of bound calls to e (nil
// reports nothing).
func listTools(c Service, b Binder, e *eras) []Tool {
	tools := originatorTools(c, b, e)
	j, ok := joinedOf(b)
	if !ok {
		return tools
	}
	for _, t := range tools {
		t.InputSchema["properties"].(map[string]any)[HandleField] = str("Your handle from join. Give it in every call.")
		required, _ := t.InputSchema["required"].([]string)
		t.InputSchema["required"] = append(required, HandleField)
	}
	return append(joinTools(c, j), tools...)
}

func originatorTools(c Service, b Binder, e *eras) []Tool {
	ts := toolset{b: b, eras: e, resolve: func(ctx context.Context, who string) (string, error) { return c.Resolve(ctx, who) }}
	shown := newShownReports()
	// The key's contract: a repeat with the same key and arguments is safe.
	// How to retry after a failure is said by the error (failure).
	keyArg := str("The same key and arguments return the original. New work: a new key.")
	return []Tool{
		op(ts, "delegate", "Start a task on an executor. New context: cwd, brief, and a provider or profile (see providers). "+
			"Continue one: contextId and brief. For an agent session: to and brief. "+
			"model, effort, mode and speed each set or replace the profile's.",
			schema(map[string]any{
				"to":               str("An agent session's handle or name. Give only brief and title."),
				"provider":         str("From providers. Give it or profile."),
				"profile":          str("Owner's suggested settings, from providers. Give it or provider."),
				"model":            str("From providers."),
				"effort":           str("From providers."),
				"mode":             str("From providers."),
				"speed":            str("From providers. Default: normal."),
				"cwd":              str("Absolute directory. Needed for a new context."),
				"brief":            str("The task instructions."),
				"title":            str(fmt.Sprintf("One line; cut to %d characters. Default: name.", task.MaxTitle)),
				"contextId":        str("Continue a local context (remote: use send)."),
				"referenceTaskIds": strs(referencesText),
				"key":              keyArg,
				"worktree":         boolean("Default: a new git worktree; cwd outside git. false: cwd."),
				"base":             str("Start of a new worktree. Default: the repository default, else the current branch."),
				"branch":           str("New git branch for a new worktree. Default: cuejack/<name>."),
				"defaultBase":      boolean("Also make base the repository default base."),
				"name":             str("The agent's name. It also names a new workspace."),
				"workspace":        str("Workspace name or id, e.g. a reviewer in its worker's. Agents in one workspace must not edit at once."),
				"start": enum("workspaceIdle: start once no executor turn runs in the workspace. Default: now.",
					task.StartNow, task.StartWorkspaceIdle),
				"machine":     str("A paired machine to run it on (see providers); cwd is there."),
				"keepSession": boolean("Keep its harness session after close. Default: the owner's choice."),
				"members": map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "A swarm: several executors, " +
					"one task and result. Each: name, role, count (NAME-1…), provider or profile, model, effort, mode, speed. " +
					"Without workspace, worktree, base or branch they share cwd."},
				"finalizer": str("The member whose report is the result. Default: first."),
				"files":     filesList(filesText),
			}, "brief"),
			func(ctx context.Context, who string, a struct {
				To, Provider, Profile, Model, Effort, Mode, Speed, Cwd, Brief, Title, ContextID, Key, Base, Branch, Name, Workspace, Start, Machine string
				ReferenceTaskIDs, Files                                                                                                             []string
				Worktree, KeepSession                                                                                                               *bool
				DefaultBase                                                                                                                         bool
				Members                                                                                                                             service.MemberList
				Finalizer                                                                                                                           service.Given[string]
			}) (any, error) {
				title, titleCut := cutTitle(a.Title)
				t, err := c.Delegate(ctx, service.DelegateRequest{Originator: who, Key: a.Key, To: a.To, Profile: a.Profile, Provider: a.Provider,
					Model: a.Model, Effort: a.Effort, Mode: a.Mode, Speed: a.Speed, Brief: a.Brief, Title: title,
					Cwd: a.Cwd, ContextID: a.ContextID, ReferenceTaskIDs: a.ReferenceTaskIDs, Worktree: a.Worktree, Base: a.Base,
					Branch: a.Branch, DefaultBase: a.DefaultBase, Name: a.Name, Workspace: a.Workspace, Start: a.Start, Machine: a.Machine,
					KeepSession: a.KeepSession, Members: a.Members, Finalizer: a.Finalizer, Files: a.Files})
				if err != nil {
					return nil, retry{err: err, key: a.Key}
				}
				out := delegation(t)
				if titleCut {
					out.TitleCut = title
				}
				out.PushDelivery = pushDelivery(ctx, b, who)
				return out, nil
			}),
		op(ts, "tasks", "List your open tasks: not ended, with a report not accepted, or with a request that waits for you.",
			schema(map[string]any{
				"view":     enum("branches: each open workspace's heads, reviews, merged state, who acts next. Use it to resume, and to close finished workspaces: closable.closeTaskIds.", service.ViewBranches),
				"assigned": boolean("Tasks other agents gave you."),
				"reason":   enum("Only tasks waiting for this.", task.ReasonApproval, task.ReasonQuestion, task.ReasonNoReport, task.ReasonOwnerResolution),
				"all":      boolean("Also accepted and canceled tasks. Lists newest first."),
				"cursor":   str("From nextCursor."),
			}),
			func(ctx context.Context, who string, a struct {
				Reason, Cursor, View string
				All, Assigned        bool
			}) (any, error) {
				q := service.TasksQuery{Originator: who, Reason: a.Reason, All: a.All, Cursor: a.Cursor, Assigned: a.Assigned, View: a.View}
				if a.View == "" {
					q.Limit = tasksPage
				}
				page, err := c.Tasks(ctx, q)
				if a.View != "" {
					if err != nil {
						return nil, err
					}
					out := branchesView{Closable: closableNote(page.Closable), Branches: page.Branches, Omitted: page.Omitted, More: page.More}
					if out.Branches == nil {
						out.Branches = []service.Branch{}
					}
					return out, nil
				}
				if err != nil {
					return nil, err
				}
				return fitTasks(page, a.Assigned), nil
			}),
		op(ts, "task", "Read one task: state, report, workspace, attempts and messages.",
			schema(map[string]any{
				"taskId":      str("The task."),
				"brief":       alsoBrief,
				"wholeReport": boolean("Return the whole report."),
				"detail":      boolean("Also return message texts, activity and settings."),
				"activity":    integer("Return this many activity lines (detail: 20).", 1, service.MaxActivity),
				"waitSeconds": integer("Wait up to this many seconds for a change (default 0).", 0, MaxTaskWait),
				"approvalId":  str("Show this request, not the first waiting."),
				"inputFrom":   integer("With approvalId: input from this byte.", 0, maxInputFrom),
			}, "taskId"),
			func(ctx context.Context, who string, a struct {
				TaskID      string
				Brief       bool
				WholeReport bool
				Detail      bool
				Activity    int
				WaitSeconds int
				ApprovalID  string
				InputFrom   int
			}) (any, error) {
				if err := need("taskId", a.TaskID); err != nil {
					return nil, err
				}
				if a.InputFrom > 0 && a.ApprovalID == "" {
					return nil, invalid("inputFrom needs approvalId")
				}
				if a.WaitSeconds > 0 {
					if err := waitForStep(ctx, c, who, a.TaskID, time.Duration(a.WaitSeconds)*time.Second); err != nil {
						return nil, err
					}
				}
				d, err := c.Task(ctx, a.TaskID, service.TaskQuery{Originator: who, Activity: a.Activity, Head: true, Prewake: true, ApprovalID: a.ApprovalID})
				if err != nil {
					return nil, err
				}
				v := detail(d, a.Brief, a.Detail, a.Detail || a.Activity > 0)
				if v.Approval != nil && a.InputFrom > v.Approval.InputBytes {
					return nil, invalid(fmt.Sprintf("inputFrom must be at most %d, the input's size", v.Approval.InputBytes))
				}
				if v.Approval != nil {
					v.Approval.from(a.InputFrom)
				}
				// Only a read that succeeds shows its report: a refused one
				// leaves the repeat memory as it was. Nothing after this can
				// refuse the read (taskView.fit cuts, it does not fail).
				if d.Report != nil {
					r, cut := shown.show(who, d.ID, *d.Report, a.WholeReport, time.Now())
					v.Report, v.ReportCut = &r, cut
					// Failed, the notice only comes once more.
					_ = c.ReportRead(ctx, who, d.ID, *d.Report)
				}
				if a.WholeReport && !a.Detail && !a.Brief && a.Activity == 0 && v.plain() {
					return reportView{TaskID: d.ID, ContextID: d.ContextID, State: d.State, Report: v.Report}, nil
				}
				return v, nil
			}),
		op(ts, "notices", "Read pending notices: task events, and messages and tasks from other agents. Ack the ids you handled.",
			schema(map[string]any{
				"ack":         strs("Ids of notices you handled from an earlier call. A pushed digest needs no ack."),
				"waitSeconds": integer("Wait up to this many seconds for one (default 0).", 0, MaxNoticeWait),
			}),
			func(ctx context.Context, who string, a struct {
				Ack         []string
				WaitSeconds int
			}) (any, error) {
				if a.WaitSeconds < 0 || a.WaitSeconds > MaxNoticeWait {
					return nil, invalid(fmt.Sprintf("waitSeconds must be between 0 and %d", MaxNoticeWait))
				}
				n, err := c.Notices(ctx, service.NoticesRequest{Originator: who, Ack: a.Ack}, time.Duration(a.WaitSeconds)*time.Second)
				out := make([]noticeLine, 0, len(n.Notices))
				result := map[string]any{}
				for _, x := range n.Notices {
					out = append(out, noticeItem(x, n.Tools))
					if x.Kind == task.NoticeMessage && x.Message != nil && x.Message.Metadata.Table != nil && x.Message.Metadata.Table.Direction == task.RemoteFrom {
						result["tableNote"] = delivery.TableNote
					} else if delivery.FromAgent(x.Kind) {
						result["note"] = delivery.AgentNote
					}
				}
				result["notices"] = out
				if len(out) > 0 {
					result["next"] = ackNext
				}
				if err == nil {
					if why := pushDelivery(ctx, b, who); why != "" {
						result["pushDelivery"] = why
					}
				}
				return result, err
			}),
		op(ts, "accept", "Accept task reports. With close, also close their contexts when done, also for tasks accepted before.",
			schema(map[string]any{
				"taskIds": strs("The tasks."),
				"close":   boolean("Then close each context in which no task is open or waits. To close finished workspaces, give closable.closeTaskIds of tasks view branches. A worktree that no open context uses is removed with its ignored files; uncommitted files keep it, and unmerged commits stay on their branch."),
			}, "taskIds"),
			func(ctx context.Context, who string, a struct {
				TaskIDs []string
				Close   bool
			}) (any, error) {
				if len(a.TaskIDs) == 0 {
					return nil, invalid("taskIds is required")
				}
				x, err := c.AcceptTasks(ctx, service.AcceptRequest{Originator: who, TaskIDs: a.TaskIDs, Close: a.Close})
				if err != nil {
					return nil, err
				}
				return acceptances(x), nil
			}),
		op(ts, "cancel", "Cancel a task you delegated.",
			schema(map[string]any{
				"taskId": str("The task."),
				"reason": str("Optional: why."),
				"close":  boolean("Then close its context if no task in it is open. A clean worktree no other context uses is removed; a branch with commits not on its base stays."),
			}, "taskId"),
			func(ctx context.Context, who string, a struct {
				TaskID, Reason string
				Close          bool
			}) (any, error) {
				if err := need("taskId", a.TaskID); err != nil {
					return nil, err
				}
				t, err := c.Cancel(ctx, a.TaskID, service.CancelRequest{Originator: who, Reason: a.Reason, Close: a.Close})
				if err != nil {
					return nil, err
				}
				return cancellation(t), nil
			}),
		op(ts, "claim", "Take tasks you delegated before /bg or a fork that Cuejack offers or does not find.",
			schema(map[string]any{"taskIds": strs("Ids of tasks you delegated.")}, "taskIds"),
			func(ctx context.Context, who string, a struct{ TaskIDs []string }) (any, error) {
				return c.Claim(ctx, service.ClaimRequest{Originator: who, TaskIDs: a.TaskIDs})
			}),
		op(ts, "respond", "Answer a permission request or an executor question that waits for you, or escalate it to the owner. "+
			"task shows the request ids, options and form fields.",
			schema(map[string]any{
				"approvalId": str("The permission request."),
				"optionId":   str("approvalId: a one-time optionId from task."),
				"questionId": str("The question."),
				"content":    obj("questionId: values for the form fields that task shows."),
				"decline":    boolean("questionId: no answer. The executor gets no reason; to steer it, accept with a note."),
				"escalate":   boolean("Leave it to the owner. Only the owner accepts a question to open a link."),
				"reason":     str("Optional: why."),
			}),
			func(ctx context.Context, who string, a struct {
				ApprovalID, QuestionID, OptionID, Reason string
				Content                                  json.RawMessage
				Decline, Escalate                        bool
			}) (any, error) {
				switch {
				case (a.ApprovalID == "") == (a.QuestionID == ""):
					return nil, invalid("give approvalId or questionId")
				case a.ApprovalID != "" && (len(a.Content) > 0 || a.Decline):
					return nil, invalid("content and decline answer a question; a permission request takes optionId or escalate")
				case a.QuestionID != "" && a.OptionID != "":
					return nil, invalid("optionId answers a permission request; a question takes content, decline or escalate")
				case a.ApprovalID != "":
					x, err := c.Decide(ctx, a.ApprovalID, service.DecideRequest{Originator: who, Option: a.OptionID, Escalate: a.Escalate, Reason: a.Reason})
					return approvalItem(x), err
				}
				x, err := c.Answer(ctx, a.QuestionID, service.AnswerRequest{Originator: who, Content: a.Content, Decline: a.Decline, Escalate: a.Escalate, Reason: a.Reason})
				return questionItem(x), err
			}),
		op(ts, "providers", "List profiles, providers and paired machines to delegate with. "+
			"Profiles are the owner's suggested settings. You may instead give a provider with your own model, effort, mode and speed, "+
			"or change a profile's values with those arguments. A value that none gives: the owner's default, else the provider's. The owner's limits still apply. "+
			"With provider: its models, efforts, speeds and modes. Any listed value is allowed, high-permission modes too.",
			schema(map[string]any{
				"machine":  str("A paired machine: what it offers and its projects. Default: this computer."),
				"provider": str("List this one in full."),
			}),
			func(ctx context.Context, _ string, a struct{ Machine, Provider string }) (any, error) {
				list, err := c.Providers(ctx, a.Machine)
				if err != nil {
					return nil, err
				}
				list = agentList(list)
				if a.Provider == "" {
					return compactProviders(list), nil
				}
				return providerDetail(list, a.Provider)
			}),
		op(ts, "usage", "Show task tokens and reference USD on this machine. Null is unknown. "+
			"If `partial` is true, the sum lacks data: read `unknownRecords`, `partialRecords`, `notCounted`, `amount`.",
			schema(map[string]any{
				"since": str("RFC 3339 time, or a duration back, e.g. 7d. Default: all."),
				"by": enum("Also 50 groups: newest days (local zone), else largest.",
					service.UsageByDay, service.UsageByRepository, service.UsageByHarness, service.UsageByModel, service.UsageByUse, service.UsageByTask, service.UsageBySession),
			}),
			func(ctx context.Context, who string, a struct{ Since, By string }) (any, error) {
				out, err := c.Usage(ctx, service.UsageQuery{Prices: true, Originator: who, Since: a.Since, By: a.By})
				return usageResult(out), err
			}),
		op(ts, "agents", "List agent sessions you can reach, or read one: status, open tasks, activity. A handle addresses one.",
			schema(map[string]any{
				"agent": str("Read this one: a handle or a name."),
				"scope": enum("repository (default): yours. machine: this computer. all: every machine. table: others' agents at your tables.",
					service.ScopeRepository, service.ScopeMachine, service.ScopeAll, service.ScopeTable),
				"cwd":  str("Give it only when an error asks for it."),
				"gone": boolean("Also agents that ended."),
			}),
			func(ctx context.Context, who string, a struct {
				Agent, Scope, Cwd string
				Gone              bool
			}) (any, error) {
				in := service.AgentsRequest{Originator: who, Scope: a.Scope, Cwd: a.Cwd, Gone: a.Gone}
				if a.Agent != "" {
					if a.Gone {
						return nil, invalid("gone lists agents; give it without agent")
					}
					return c.Agent(ctx, service.AgentRequest{Agent: a.Agent, AgentsRequest: in})
				}
				list, err := c.Agents(ctx, in)
				out := make([]agentLine, 0, len(list.Agents))
				var names []task.ShownName
				for _, x := range list.Agents {
					names = append(names, x.Name)
				}
				shared := display.SharedNames(names)
				for _, x := range list.Agents {
					out = append(out, agentItem(x, shared[x.Name]))
				}
				result := map[string]any{"scope": list.Scope, "agents": out}
				if len(list.NotCovered) > 0 {
					result["notCovered"] = list.NotCovered
				}
				return result, err
			}),
		op(ts, "send", "Send to another agent: a task's executor, or an agent session. Replies come as notices. "+
			"A task that has not ended gets it in its running turn, or in a new turn if none runs.",
			schema(map[string]any{
				"to":      str("A task id, for its executor. Else an agent's unique name (NAME@MACHINE elsewhere), or a handle: it can change."),
				"text":    str("The message."),
				"replyTo": str("The messageId you reply to."),
				"delivery": enum("steer (default): into the running turn; it can stop current output. "+
					"queue: after that turn. interrupt: end the turn first; read a session with agents before.",
					task.DeliverySteer, task.DeliveryQueue, task.DeliveryInterrupt),
				"key":   keyArg,
				"files": filesList("As delegate's files."),
			}, "to", "text"),
			func(ctx context.Context, who string, a struct {
				To, Text, ReplyTo, Delivery, Key string
				Files                            []string
			}) (any, error) {
				if err := need("to", a.To); err != nil {
					return nil, err
				}
				if err := need("text", a.Text); err != nil {
					return nil, err
				}
				if a.Delivery == task.Reject {
					return nil, invalid("delivery is steer, queue or interrupt")
				}
				if task.IsTaskID(a.To) {
					// replyTo has no effect: any message to a task reaches its
					// executor and answers its open ask.
					m, err := c.Message(ctx, a.To, service.MessageRequest{Originator: who, Key: a.Key, Text: a.Text, Delivery: a.Delivery, Files: a.Files})
					if err != nil {
						return nil, retry{err: err, key: a.Key}
					}
					return sent{MessageID: m.ID, TaskID: m.TaskID, Key: m.Key, State: m.State, Deduplicated: m.Deduplicated,
						Delivery: m.Delivery, DeliveryNote: m.DeliveryNote, Steer: m.Steer}, nil
				}
				r, err := c.Send(ctx, service.SendRequest{Originator: who, To: a.To, Text: a.Text, ReplyTo: a.ReplyTo, Delivery: a.Delivery, Key: a.Key, Files: a.Files})
				if err != nil {
					return nil, retry{err: err, key: a.Key}
				}
				return r, nil
			}),
		op(ts, "report", "Finish a task that another agent gave this session, with its result. Or decline it.",
			schema(map[string]any{
				"taskId":    str("From the task notice."),
				"attemptId": str("From the task notice."),
				"outcome":   enum("succeeded, failed, or declined: you refuse the task.", "succeeded", "failed", "declined"),
				"summary":   str("The result, or why you decline."),
				"branch":    str("Branch with the work."),
				"commits":   strs("Commits made."),
				"checks":    strs("Checks run, with results."),
				"questions": strs("Open questions."),
			}, "taskId", "attemptId", "outcome", "summary"),
			func(ctx context.Context, who string, a struct {
				TaskID, AttemptID, Outcome, Summary, Branch string
				Commits, Checks, Questions                  []string
			}) (any, error) {
				out, err := c.Report(ctx, service.PeerReportRequest{Originator: who, TaskID: a.TaskID, AttemptID: a.AttemptID, Outcome: a.Outcome,
					Summary: a.Summary, Branch: a.Branch, Commits: a.Commits, Checks: a.Checks, Questions: a.Questions})
				if err != nil {
					return nil, retry{err: err, values: true}
				}
				return out, nil
			}),
		noReply(op(ts, delivery.NoReplyTool, "End a notice's turn without a message to your user: call it alone, last. Not when they wrote in this turn.",
			schema(map[string]any{
				"note": map[string]any{"type": "string", "maxLength": MaxNoReplyNote, "description": "Optional: one line for your user, in their language."},
			}),
			func(ctx context.Context, who string, a struct{ Note string }) (any, error) {
				if utf8.RuneCountInString(a.Note) > MaxNoReplyNote {
					return nil, invalid(fmt.Sprintf("note has at most %d characters", MaxNoReplyNote))
				}
				asked, err := c.Asked(ctx, who)
				if err != nil {
					return nil, err
				}
				if asked {
					return noReplyAnswer{"Not ended. Answer what your user wrote, or else tell them in short what happened.", true}, nil
				}
				return noReplyAnswer{"Noted.", false}, nil
			})),
	}
}

// fencer is a binder that puts on ctx what the daemon checks inside the
// operation: a joined binding (Joined) or an executor's session (Nested).
type fencer interface {
	Fence(ctx context.Context, originator string) context.Context
}

// MaxNoReplyNote bounds the note of no_reply_needed, in characters.
const MaxNoReplyNote = 200

// noReplyAnswer is the answer of no_reply_needed: one short text, since the
// model reads it when there is nothing more to do. A refusal is an error
// result, so a reader tells it from a quiet end without its text.
type noReplyAnswer struct {
	text    string
	refused bool
}

// noReply marks the tool as one that changes nothing, and asks Claude Code to
// load it at the start: a session calls it without a search for it first.
func noReply(t Tool) Tool {
	t.Annotations = map[string]any{"readOnlyHint": true}
	t.Meta = map[string]any{"anthropic/alwaysLoad": true}
	return t
}

// toolset is what every originator tool shares: the binder, and where the
// era of the bound calls is recorded (nil records nothing).
type toolset struct {
	b    Binder
	eras *eras
	// resolve is the MCP call entry's resolution of the bound caller.
	resolve func(context.Context, string) (string, error)
}

// op builds a tool that binds the caller, decodes its arguments strictly and
// returns the operation's result as structured content.
func op[A any](ts toolset, name, description string, inputSchema map[string]any, run func(context.Context, string, A) (any, error)) Tool {
	b := ts.b
	return Tool{Name: name, Description: description, InputSchema: inputSchema, Call: func(ctx context.Context, c Call) Result {
		calledAt := time.Now()
		who, args, err := b.Bind(ctx, harness.Call{Arguments: c.Arguments, Meta: c.Meta})
		if err != nil {
			return failure(err)
		}
		// The call's entry: the binder named the caller's session key; the
		// operation runs as the role it serves. A resolved role is never
		// resolved again.
		if who, err = ts.resolve(ctx, who); err != nil {
			return failure(err)
		}
		if f, ok := b.(fencer); ok {
			ctx = f.Fence(ctx, who)
		}
		ts.eras.record(ctx, who, c.Session, calledAt)
		var a A
		if err := decodeArgs(args, &a, inputSchema); err != nil {
			return failure(err)
		}
		out, err := run(ctx, who, a)
		if err != nil {
			return failure(err)
		}
		if a, ok := out.(noReplyAnswer); ok {
			return Result{Text: a.text, IsError: a.refused}
		}
		// A result with a size bound fits what this connection sends.
		if f, ok := out.(fitted); ok {
			out = f.fit(func(v any) int { return c.size(structured(v)) })
			if err, ok := out.(error); ok {
				return failure(err)
			}
		}
		return structured(out)
	}}
}

// eras reports the MCP era of each bound call to the daemon, in the background,
// so a call never waits for it. Reports go one at a time, in call order,
// keeping only the latest pending one per originator and at most maxPendingEras
// originators (the oldest is dropped), so the daemon's record follows the last
// call. A report that fails is dropped: the next call reports again. The
// reporter lives as long as its server (stop).
type eras struct {
	// relay and catalog go with every report of a relayed server.
	relay   int
	catalog string
	ctx     context.Context
	cancel  context.CancelFunc
	report  func(context.Context, service.MCPRequest) error
	mu      sync.Mutex
	pending map[string]eraReport
	order   []string
	running bool
	stopped bool
	done    sync.WaitGroup
}

// eraReport is one report, with the joined binding of its call, if any:
// the daemon checks it as for every joined call.
type eraReport struct {
	in     service.MCPRequest
	joined *service.BindRequest
}

const (
	// eraWait bounds one report.
	eraWait = 3 * time.Second
	// maxPendingEras bounds the originators waiting for a report.
	maxPendingEras = 64
)

func newEras(ctx context.Context, report func(context.Context, service.MCPRequest) error) *eras {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	return &eras{ctx: ctx, cancel: cancel, report: report, pending: map[string]eraReport{}}
}

func (e *eras) record(ctx context.Context, who string, s *Session, calledAt time.Time) {
	if e == nil {
		return
	}
	if s == nil {
		return
	}
	r := eraReport{in: service.MCPRequest{Originator: who, CalledAt: calledAt.UTC().Format(time.RFC3339Nano), Client: s.ClientLabel(), Relay: e.relay, Catalog: e.catalog}}
	r.in.Era, r.in.Protocol = s.Era()
	if j, ok := service.JoinedFrom(ctx); ok {
		r.joined = &j
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopped {
		return
	}
	if _, queued := e.pending[who]; !queued {
		if len(e.order) >= maxPendingEras {
			delete(e.pending, e.order[0])
			e.order = e.order[1:]
		}
		e.order = append(e.order, who)
	}
	e.pending[who] = r
	if !e.running {
		e.running = true
		e.done.Add(1)
		go e.send()
	}
}

// send reports until nothing is pending or the reporter stops.
func (e *eras) send() {
	defer e.done.Done()
	for {
		e.mu.Lock()
		if len(e.order) == 0 || e.stopped {
			e.running = false
			e.mu.Unlock()
			return
		}
		who := e.order[0]
		e.order = e.order[1:]
		r := e.pending[who]
		delete(e.pending, who)
		e.mu.Unlock()
		ctx := e.ctx
		if r.joined != nil {
			ctx = service.WithJoined(ctx, *r.joined)
		}
		ctx, cancel := context.WithTimeout(ctx, eraWait)
		_ = e.report(ctx, r.in)
		cancel()
	}
}

// stop ends the reporter with its server: it takes no more reports, drops
// the pending ones, cancels the one in flight and waits for it to end.
func (e *eras) stop() {
	e.mu.Lock()
	e.stopped = true
	e.pending, e.order = nil, nil
	e.mu.Unlock()
	e.cancel()
	e.done.Wait()
}

// fitted is a tool answer with a size bound: fit cuts it until size, the
// size of the completed result this connection sends, is within the bound.
type fitted interface {
	fit(size func(any) int) any
}

// usageResult is the usage answer: its groups are cut until the completed
// result, which carries the answer twice, is at most UsageAnswerMax.
type usageResult service.UsageAnswer

func (u usageResult) fit(size func(any) int) any {
	a := service.UsageAnswer(u)
	if err := service.FitUsage(&a, service.UsageAnswerMax, func(a service.UsageAnswer) int { return size(a) }); err != nil {
		return err
	}
	return a
}

// structured is a successful result: out as structured content, mirrored
// as compact JSON text.
func structured(out any) Result {
	text, _ := json.Marshal(out)
	return Result{Text: string(text), Structured: out}
}

// retry marks a failed call the model may repeat when its outcome is
// unknown: a delegate or send with its key when it gave one, or
// identically within the keyless window; a report or decline (values) with
// the same values, which the ledger records once.
type retry struct {
	err    error
	key    string
	values bool
}

func (r retry) Error() string { return r.err.Error() }
func (r retry) Unwrap() error { return r.err }

// sent is the result of a send to a task.
type sent struct {
	MessageID    string `json:"messageId,omitempty"`
	TaskID       string `json:"taskId"`
	Key          string `json:"key,omitempty"`
	State        string `json:"state,omitempty"`
	Deduplicated bool   `json:"deduplicated,omitempty"`
	Delivery     string `json:"delivery,omitempty"`
	DeliveryNote string `json:"deliveryNote,omitempty"`
	// Steer is a steer's outcome: steered, queued, new_turn, unknown, or
	// pending while the executor's adapter has not answered.
	Steer string `json:"steer,omitempty"`
}

// delegated is the result of delegate: the ids, why it waits, the
// workspace and the options the task runs with (the settings in effect
// with the context's targets on top; the targets until the session
// reports), where each came from, and the requested ones only where they
// differ.
type delegated struct {
	TaskID       string `json:"taskId"`
	ContextID    string `json:"contextId"`
	Key          string `json:"key"`
	State        string `json:"state"`
	Waiting      string `json:"waiting,omitempty"`
	Deduplicated bool   `json:"deduplicated,omitempty"`
	// Accepted names the caller's tasks whose reports the call accepted.
	Accepted       []string          `json:"accepted,omitempty"`
	Assignee       string            `json:"assignee,omitempty"`
	Provider       string            `json:"provider,omitempty"`
	Workspace      *workspaceLine    `json:"workspace,omitempty"`
	Options        map[string]string `json:"options,omitempty"`
	Sources        map[string]string `json:"sources,omitempty"`
	HighPermission bool              `json:"highPermission,omitempty"`
	Requested      map[string]string `json:"requested,omitempty"`
	OptionsError   string            `json:"optionsError,omitempty"`
	PushDelivery   string            `json:"pushDelivery,omitempty"`
	// ReferencesCut names each referenced report the brief carries only
	// in part, then what to do.
	ReferencesCut []string `json:"referencesCut,omitempty"`
	// NewerTask says that an open task in the workspace is newer than
	// every referenced task.
	NewerTask string `json:"newerTask,omitempty"`
	// Limit warns of an active limit of the task's provider.
	Limit string `json:"limit,omitempty"`
	// TitleCut is the title used when the given one was too long.
	TitleCut string `json:"titleCut,omitempty"`
	// Machine names the paired machine the task runs on; Note an effect
	// of the request not done there (yet).
	Machine string `json:"machine,omitempty"`
	Note    string `json:"note,omitempty"`
	// Members is a swarm's roster: name, role, handle, provider or
	// profile, the finalizer marked.
	Members []service.SwarmMember `json:"members,omitempty"`
	// IdleWorkspaces says, after a call that made a workspace, how many of
	// the caller's workspaces have no open task, when they pile up.
	IdleWorkspaces string `json:"idleWorkspaces,omitempty"`
}

// workspaceLine is a context's workspace as an agent uses it: its name,
// where it is, its branch, and after a close what cleanup did, or the other
// open contexts that keep it.
type workspaceLine struct {
	ID string `json:"id,omitempty"`
	// Kind is directory for a directory workspace, else omitted (a
	// worktree); Why says why a new one is a directory when the caller did
	// not choose it.
	Kind   string `json:"kind,omitempty"`
	Why    string `json:"why,omitempty"`
	Name   string `json:"name"`
	Path   string `json:"path,omitempty"`
	Branch string `json:"branch,omitempty"`
	// Base is a new worktree's base: the ref, its short commit and its
	// source.
	Base   string   `json:"base,omitempty"`
	State  string   `json:"state,omitempty"`
	Detail string   `json:"detail,omitempty"`
	UsedBy []string `json:"usedBy,omitempty"`
	// CleanupNow and Next: on cancel and close, what the cleanup would do
	// now, and the owner's way to remove work it keeps.
	CleanupNow string `json:"cleanupNow,omitempty"`
	Next       string `json:"next,omitempty"`
}

// directoryKind is kind for a directory workspace, else "": a worktree
// is the default and its branch shows it.
func directoryKind(kind string) string {
	if kind == task.DirectoryKind {
		return kind
	}
	return ""
}

// sharedNote goes with a delegated task that does not wait for the workspace
// that other contexts use (no lock: a decision).
const sharedNote = "Shared: run one turn at a time in it (start workspaceIdle)."

// filesText describes the files argument of delegate and send.
// The local MCP server reads each path and sends the bytes.
var filesText = "Absolute local paths to attach: at most 8, 8 MiB each, 16 MiB in all. This computer only."

// referencesText states the bound of the referenced reports.
var referencesText = fmt.Sprintf("Tasks it follows up; their reports are accepted and go with the brief, %d KiB in all. "+
	"start workspaceIdle also waits for the report of one in its workspace.", executor.MaxReferenceText>>10)

// cutTitle is a title within task.MaxTitle, cut at a word with "…", and
// whether it was cut: a long title is no reason to send a brief again.
func cutTitle(title string) (string, bool) {
	r := []rune(title)
	if len(r) <= task.MaxTitle {
		return title, false
	}
	cut := string(r[:task.MaxTitle-1])
	if i := strings.LastIndexByte(cut, ' '); i > 0 {
		cut = strings.TrimRight(cut[:i], " ")
	}
	return cut + "…", true
}

// cutAdvice follows the referenced reports a brief carries only in part:
// a message sent before the brief turn goes with it.
const cutAdvice = "To give the executor more of a cut report, send it that part."

func delegation(t service.Task) delegated {
	out := delegated{TaskID: t.ID, ContextID: t.ContextID, Key: t.Key, State: t.State, Waiting: t.Waiting, Deduplicated: t.Deduplicated, Accepted: t.Accepted,
		Assignee: t.Assignee, Provider: t.Provider, Limit: t.Limit, Machine: t.Machine, Note: t.Note, Members: t.Members}
	if t.IdleWorkspaces > 0 {
		out.IdleWorkspaces = fmt.Sprintf("You have no open task in %d workspaces. Read tasks with view branches.", t.IdleWorkspaces)
	}
	for _, l := range service.ReferenceLines(t) {
		out.ReferencesCut = append(out.ReferencesCut, l+".")
	}
	if len(t.ReferenceCuts) > 0 {
		out.ReferencesCut = append(out.ReferencesCut, cutAdvice)
	}
	if l := service.NewerTaskLine(t, "with %s in referenceTaskIds"); l != "" {
		out.NewerTask = l + "."
	}
	if w := t.Workspace; w != nil {
		out.Workspace = &workspaceLine{ID: w.ID, Kind: directoryKind(w.Kind), Why: w.DirectoryWhy, Name: w.Name, Path: w.Path, Branch: w.Branch,
			UsedBy: w.Others}
		// The base of a worktree this call created.
		if w.BaseSource != "" {
			out.Workspace.Base = w.Base + " " + shortHex(w.BaseCommit) + " (" + w.BaseSource + ")"
		}
		if len(w.Others) > 0 && t.Start != task.StartWorkspaceIdle {
			out.Workspace.Detail = sharedNote
		}
	}
	if o := t.Options; o != nil && o.Context != nil {
		c := o.Context
		out.Options, out.HighPermission, out.OptionsError = maps.Clone(c.Effective), o.HighPermission, c.Error
		if out.Options == nil {
			out.Options = map[string]string{}
		}
		maps.Copy(out.Options, c.Resolved)
		out.Sources = map[string]string{}
		for k := range out.Options {
			if src := c.Sources[k]; src != "" {
				out.Sources[k] = src
			}
		}
		if differs(o.Requested, out.Options) {
			out.Requested = o.Requested
		}
	}
	return out
}

// differs reports whether some value in a is not the same in b.
func differs(a, b map[string]string) bool {
	for k, v := range a {
		if b[k] != v {
			return true
		}
	}
	return false
}

// closed is the result of close: the context is closed. Its workspace and
// its executor's harness session are named only when something of them
// stays that a close normally removes (leftover, sessionKept).
func closed(x service.Context) map[string]any {
	out := map[string]any{"contextId": x.ID, "closed": x.Closed}
	if line := leftover(x.Workspace); line != nil {
		out["workspace"] = line
	}
	if h := x.HarnessSession; h != nil && x.Closed {
		if kept := sessionKept(*h); kept != "" {
			out["harnessSession"] = kept
		}
	}
	return out
}

// sessionKept says why a closed context's harness session stays although
// the context asked for its delete; "" when it is deleted, never was, or the
// delete has not ended yet (task with detail shows what became of it).
func sessionKept(h service.HarnessSession) string {
	if h.Outcome() != task.CleanupKept || h.Detail == host.KeptNoSession || (h.Keep != nil && *h.Keep) {
		return ""
	}
	return delivery.OneLine("kept: " + h.Detail)
}

// leftover is a workspace whose cleanup does not remove all of it, or that
// other open contexts use; nil for one that goes, or went, whole.
func leftover(w *service.Workspace) *workspaceLine {
	if w == nil {
		return nil
	}
	line := cleanupLine(w)
	switch n := w.CleanupNow; {
	case len(w.Others) > 0:
		return &workspaceLine{Name: w.Name, State: "in use", UsedBy: w.Others}
	case w.State == task.WorkspaceKept:
		return &line
	case w.Kind == task.DirectoryKind || n == nil:
		return nil
	case n.Removed && n.BranchKept == "":
		return nil
	case n.Removed:
		return &workspaceLine{Name: w.Name, Branch: w.Branch, Detail: "branch " + n.BranchKept}
	}
	line.State = "cleanup pending"
	return &line
}

// cleanupLine is a workspace as cancel and close return it: what its cleanup
// would do now, and, when work in it keeps it, the owner's way to remove it. An
// agent has no way to force it.
func cleanupLine(w *service.Workspace) workspaceLine {
	line := workspaceLine{Name: w.Name, Path: w.Path, Branch: w.Branch, State: w.State, Detail: w.Detail, UsedBy: w.Others}
	if n := w.CleanupNow; n != nil {
		line.CleanupNow = n.Detail
		if n.OwnerForce {
			line.Next = "The cleanup keeps this worktree. Only the owner can remove it, with the work in it: " +
				"cuejack workspace close " + w.Name + " --force"
		}
	}
	return line
}

// keptNext is the next step for a context that open tasks keep;
// stoppingNext for one that the canceled task keeps while it stops.
const (
	keptNext     = "Tasks in this context are open: not ended, with a report not accepted, or with a request that waits for you or the owner. Settle them, then accept or cancel with close."
	stoppingNext = "The task stops first. When it is canceled, Cuejack closes this context if no other task in it is open, and tells you only if it could not."
)

// canceledTask is the cancel result: the task's line, its workspace with
// what closing the context would do to it now, and with close the context's
// close.
type canceledTask struct {
	taskLine
	Workspace *workspaceLine `json:"workspace,omitempty"`
	Context   map[string]any `json:"context,omitempty"`
}

func cancellation(t service.Task) canceledTask {
	out := canceledTask{taskLine: line(t)}
	if x := t.Closing; x != nil {
		next := keptNext
		if !task.Terminal(t.State) && slices.Equal(x.OpenTaskIDs, []string{t.ID}) {
			next = stoppingNext
		}
		out.Context = contextLine(*x, next)
		// A live closed line carries the workspace; a recorded one is the
		// record only, so the task's workspace now is its own line.
		if x.Context.Closed && !x.Recorded {
			return out
		}
	}
	out.Workspace = leftover(t.Workspace)
	return out
}

// contextLine is one context's close: closed (as close returns it), kept
// by open tasks with what to do next, a cancel's recorded close as
// history, or its error.
func contextLine(c service.ContextClose, next string) map[string]any {
	switch {
	case c.Error != nil:
		return map[string]any{"contextId": c.Context.ID, "error": c.Error.Error()}
	case len(c.OpenTaskIDs) > 0:
		return map[string]any{"contextId": c.Context.ID, "closed": false, "openTaskIds": c.OpenTaskIDs, "next": next}
	case c.Kept != "":
		// The recorded close of a cancel with close that kept the context:
		// history only, why it kept it then; no claim about now and no next
		// step, which only a live close gives.
		return map[string]any{"contextId": c.Context.ID, "recorded": true, "closed": false, "kept": c.Kept,
			"keptWhy": task.CloseOutcome(c.Kept).Was()}
	case c.Recorded:
		return map[string]any{"contextId": c.Context.ID, "recorded": true, "closed": c.Context.Closed}
	}
	return closed(c.Context)
}

// acceptances is the accept result for several ids or close: one line per
// id, then, with close, one per context in the shape of close's result.
func acceptances(x service.Acceptances) map[string]any {
	tasks := make([]map[string]any, 0, len(x.Tasks))
	for _, a := range x.Tasks {
		line := map[string]any{"taskId": a.TaskID}
		if a.Machine != "" {
			line["machine"] = a.Machine
		}
		if a.Error != nil {
			line["error"] = a.Error.Error()
		} else {
			line["outcome"] = a.Outcome
		}
		tasks = append(tasks, line)
	}
	out := map[string]any{"tasks": tasks}
	if x.Contexts != nil {
		contexts := make([]map[string]any, 0, len(x.Contexts))
		for _, c := range x.Contexts {
			contexts = append(contexts, contextLine(c, keptNext))
		}
		out["contexts"] = contexts
	}
	return out
}

// pushDelivery is why notices cannot be pushed into the caller's session
// now, for a binder whose sessions take pushes (harness.PushChecker), or "".
// The delegate and notices tools return it as pushDelivery, so a session
// that would otherwise wait silently is told.
func pushDelivery(ctx context.Context, b Binder, who string) string {
	if p, ok := b.(harness.PushChecker); ok {
		return p.PushDelivery(ctx, who)
	}
	return ""
}

// tasksPage is the row limit of a tasks page; tasksPageBytes bounds its
// text, as the result's encoder writes it (structured), below a harness's
// tool output limit.
const (
	tasksPage      = 20
	tasksPageBytes = 20_000
)

// Notes of a tasks page that its byte bound changed (fitTasks).
const (
	pageCut  = "This page ends at its byte bound; nextCursor lists the rest."
	pageOver = "This page is larger than its byte bound: it keeps every task of other machines, which only the first page lists."
	rowOver  = "This page is larger than its byte bound: its one row does not fit in it."
)

// fitTasks is a tasks page within tasksPageBytes where it can be. Other
// machines' lines, on the first page only, all stay: no cursor reaches
// them later. This machine's rows fill what remains in the service's
// order; the page ends at the last that fits, with that row's cursor, or
// with the service's LocalStart when none fits, so the next page goes on
// from there. note states a cut, or why the page is larger than the bound.
func fitTasks(page service.TaskPage, assigned bool) listing {
	var local, remote []taskLine
	var cursors []string
	for _, t := range page.Tasks {
		if t.Machine != "" {
			remote = append(remote, nextStep(line(t), t, assigned))
			continue
		}
		local = append(local, nextStep(line(t), t, assigned))
		cursors = append(cursors, t.Cursor)
	}
	size := func(l listing) int { return len(structured(l).Text) }
	shown := func(n int) listing {
		out := listing{name: "tasks", items: append(append([]taskLine{}, local[:n]...), remote...), cursor: page.NextCursor}
		var notes []string
		if n < len(local) {
			out.cursor = page.LocalStart
			if n > 0 {
				out.cursor = cursors[n-1]
			}
			notes = append(notes, pageCut)
		}
		if out.note = strings.Join(notes, " "); size(out) > tasksPageBytes {
			over := rowOver
			if len(remote) > 0 {
				over = pageOver
			}
			out.note = strings.Join(append([]string{over}, notes...), " ")
		}
		return out
	}
	// The most local rows that fit with every remote line; one alone when
	// none fits and no remote line is there, so a page always moves on.
	n := len(local)
	for n > 0 && size(shown(n)) > tasksPageBytes {
		n--
	}
	if n == 0 && len(remote) == 0 && len(local) > 0 {
		n = 1
	}
	return shown(n)
}

// listing is one page of a list under its name, with the next page's cursor.
// branchesView is the branches view of tasks (service.ViewBranches).
type branchesView struct {
	// Closable comes first, so the text starts with its note.
	Closable *closableView    `json:"closable,omitempty"`
	Branches []service.Branch `json:"branches"`
	Omitted  int              `json:"omitted,omitempty"`
	More     bool             `json:"more,omitempty"`
}

// closableView is service.Closable with a note in plain words before it.
type closableView struct {
	Note string `json:"note"`
	*service.Closable
}

// closableNote is c with its note, nil when c is nil.
func closableNote(c *service.Closable) *closableView {
	if c == nil {
		return nil
	}
	noun := "workspaces"
	if len(c.Workspaces) == 1 {
		noun = "workspace"
	}
	note := fmt.Sprintf("%d finished %s can close. Accept only closable.closeTaskIds with close: true, unless you keep a context for a follow-up. "+
		service.ClosingDeletes+" "+service.RemovingDeletes, len(c.Workspaces), noun)
	if len(c.Kept) > 0 {
		if len(c.Kept) == 1 {
			note += " 1 more workspace does not fit. Read branches again after you accept."
		} else {
			note += fmt.Sprintf(" %d more workspaces do not fit. Read branches again after you accept.", len(c.Kept))
		}
	}
	return &closableView{Note: note, Closable: c}
}

type listing struct {
	name   string
	items  any
	cursor string
	// note says what a tasks page's byte bound did (fitTasks).
	note string
}

func (l listing) MarshalJSON() ([]byte, error) {
	out := map[string]any{l.name: l.items}
	if l.cursor != "" {
		out["nextCursor"] = l.cursor
	}
	if l.note != "" {
		out["pageNote"] = l.note
	}
	return json.Marshal(out)
}

// failure is a tool error with the service code and message, in the text and
// as structured content. A transport error means the daemon is unreachable.
func failure(err error) Result {
	var e *service.Error
	if b := (*harness.BindError)(nil); errors.As(err, &b) {
		e = &service.Error{Code: service.PermissionDenied, Message: b.Message}
		if b.Invalid {
			e.Code = service.InvalidArgument
		}
	} else if !errors.As(err, &e) {
		e = &service.Error{Code: service.Unavailable, Message: "cannot reach the Cuejack daemon: " + err.Error()}
	}
	out := map[string]any{"code": string(e.Code), "message": e.Message}
	if e.Next != nil {
		// The call that works next, as typed data.
		out["next"] = e.Next
	}
	text := string(e.Code) + ": " + e.Message
	var r retry
	if errors.As(err, &r) {
		if r.key != "" {
			out["key"] = r.key
		}
		// The request may have been recorded when no answer came back.
		switch unknown := e.Code == service.Unavailable || e.Code == service.Internal; {
		case !unknown:
		case r.values:
			text += " (to retry, call again with the same values; a repeat is recorded once)"
		case r.key != "":
			text += " (to retry, call again with key " + r.key + ")"
		default:
			text += " (to retry, repeat the identical call within 10 minutes; it returns the original if this one was recorded)"
		}
	}
	return Result{Text: text, IsError: true, Structured: map[string]any{"error": out}}
}

func invalid(message string) error {
	return &service.Error{Code: service.InvalidArgument, Message: message}
}

func need(name, value string) error {
	if value == "" {
		return invalid(name + " is required")
	}
	return nil
}

// decodeArgs decodes tool arguments into a struct whose fields match the
// schema's camelCase names case-insensitively. The keys it accepts are the
// schema's, at every level: a key the schema does not list is refused before
// anything is decoded, also when the Go type has a field for it (a wider type
// such as host.Report). Messages name arguments as the schema does, never Go
// fields or types.
func decodeArgs(raw json.RawMessage, v any, inputSchema map[string]any) error {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		raw = json.RawMessage("{}")
	}
	if err := schemaKeys("", raw, inputSchema); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	err := d.Decode(v)
	var typeErr *json.UnmarshalTypeError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &typeErr) && typeErr.Field != "":
		name := typeErr.Field
		for p := range inputSchema["properties"].(map[string]any) {
			if strings.EqualFold(p, name) {
				name = p
			}
		}
		return invalid("argument " + name + " has the wrong type; see the tool's input schema")
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		name, uerr := strconv.Unquote(strings.TrimPrefix(err.Error(), "json: unknown field "))
		if uerr != nil {
			name = strings.TrimPrefix(err.Error(), "json: unknown field ")
		}
		return unknownArgument("", name, inputSchema)
	}
	return invalid("arguments must be a JSON object")
}

// schemaKeys refuses a key of raw, an object at path, that the object
// schema s does not list, then checks the objects inside it the same way.
// What is not an object where the schema says one is left to the decode.
func schemaKeys(path string, raw json.RawMessage, s map[string]any) error {
	props, ok := s["properties"].(map[string]any)
	if !ok {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		if path == "" {
			return invalid("arguments must be a JSON object")
		}
		return nil
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p, listed := props[k].(map[string]any)
		if !listed {
			return unknownArgument(path, k, s)
		}
		at := k
		if path != "" {
			at = path + "." + k
		}
		if err := schemaKeys(at, fields[k], p); err != nil {
			return err
		}
		if err := listBounds(at, fields[k], p); err != nil {
			return err
		}
		if items, ok := p["items"].(map[string]any); ok {
			var list []json.RawMessage
			if json.Unmarshal(fields[k], &list) == nil {
				for n, item := range list {
					if err := schemaKeys(fmt.Sprintf("%s[%d]", at, n), item, items); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// listBounds refuses a list argument outside the minItems and maxItems its
// schema s declares. A list with a lower bound given as null is refused
// too: only an omitted argument means none.
func listBounds(at string, raw json.RawMessage, s map[string]any) error {
	minItems, hasMin := s["minItems"].(int)
	maxItems, hasMax := s["maxItems"].(int)
	if !hasMin && !hasMax {
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil // the decode refuses a value that is not a list
	}
	switch {
	case list == nil && hasMin:
		return invalid(fmt.Sprintf("argument %s is null: omit it, or give %d to %d items", at, minItems, maxItems))
	case hasMin && len(list) < minItems:
		return invalid(fmt.Sprintf("argument %s has %d items: give at least %d, or omit it", at, len(list), minItems))
	case hasMax && len(list) > maxItems:
		return invalid(fmt.Sprintf("argument %s has %d items: give at most %d", at, len(list), maxItems))
	}
	return nil
}

// unknownArgument refuses a key the schema s of the object at path does not
// list and names the right one: the key with the same stem (taskId and taskIds,
// option and optionId), else every key s lists.
func unknownArgument(path, name string, s map[string]any) error {
	props, _ := s["properties"].(map[string]any)
	names := make([]string, 0, len(props))
	for p := range props {
		names = append(names, p)
	}
	sort.Strings(names)
	shown, takes := name, "this tool takes"
	if path != "" {
		shown, takes = path+"."+name, path+" takes"
	}
	for _, p := range names {
		if argumentStem(p) == argumentStem(name) {
			return invalid(fmt.Sprintf("unknown argument %q: %s %s; see its input schema", shown, takes, p))
		}
	}
	return invalid(fmt.Sprintf("unknown argument %q: %s %s", shown, takes, strings.Join(names, ", ")))
}

// argumentStem is a name without case, a plural s and an id suffix.
func argumentStem(name string) string {
	s := strings.ToLower(name)
	s = strings.TrimSuffix(s, "s")
	return strings.TrimSuffix(s, "id")
}

// taskLine is the compact task view for lists and task-changing calls; read
// one task for its brief, attempts and activity.
type taskLine struct {
	TaskID    string `json:"taskId"`
	ContextID string `json:"contextId"`
	Machine   string `json:"machine,omitempty"`
	Profile   string `json:"profile"`
	// Executor is the nickname of the task's executor: the same one on each
	// task of the same worker. It is no address.
	Executor       string `json:"executor,omitempty"`
	Provider       string `json:"provider,omitempty"`
	Options        string `json:"options,omitempty"`
	HighPermission bool   `json:"highPermission,omitempty"`
	State          string `json:"state"`
	Reason         string `json:"reason,omitempty"`
	// Refused: the task waits no-report because the provider refused its
	// turn (service.Task.Refused).
	Refused bool   `json:"refused,omitempty"`
	Waiting string `json:"waiting,omitempty"`
	// AskedAt: the executor asked at this time and no message to the task
	// came after it.
	AskedAt string `json:"askedAt,omitempty"`
	// The ages at the read (service.Task): of the last activity, the open
	// ask, and the approval and question the line names (nextStep).
	LastActivityAgo string `json:"lastActivityAgo,omitempty"`
	AskedAgo        string `json:"askedAgo,omitempty"`
	ApprovalAgo     string `json:"approvalAgo,omitempty"`
	QuestionAgo     string `json:"questionAgo,omitempty"`
	Turn            string `json:"turn,omitempty"`
	CancelRequested bool   `json:"cancelRequested,omitempty"`
	Outcome         string `json:"outcome,omitempty"`
	Summary         string `json:"summary,omitempty"`
	Accepted        bool   `json:"accepted,omitempty"`
	UpdatedAt       string `json:"updatedAt"`
	// In a task list: the approval to decide, the question to answer
	// (both when both wait), an assigned task's attempt to answer with, and
	// what to do next.
	ApprovalID string `json:"approvalId,omitempty"`
	QuestionID string `json:"questionId,omitempty"`
	AttemptID  string `json:"attemptId,omitempty"`
	Next       string `json:"next,omitempty"`
}

func line(t service.Task) taskLine {
	out := taskLine{TaskID: t.ID, ContextID: t.ContextID, Machine: t.Machine, Profile: t.Profile, Executor: t.Executor, Provider: t.Provider, Options: service.OptionsLine(t.Options), State: t.State, Reason: t.Reason, Refused: t.Refused,
		Waiting: t.Waiting, AskedAt: t.AskedAt, LastActivityAgo: t.LastActivityAgo, AskedAgo: t.AskedAgo, Turn: t.Turn, CancelRequested: t.CancelRequested, UpdatedAt: t.UpdatedAt, HighPermission: t.HighPermission}
	if r := t.Report; r != nil {
		out.Outcome, out.Summary, out.Accepted = r.Outcome, delivery.OneLine(r.Summary), r.AcceptedAt != ""
	}
	return out
}

// nextStep adds to a listed task's line what to do with it (nextIDs), with
// the age of each request it names.
func nextStep(l taskLine, t service.Task, assigned bool) taskLine {
	l = nextIDs(l, t, assigned)
	if l.ApprovalID == t.ApprovalID && l.ApprovalID != "" {
		l.ApprovalAgo = t.ApprovalAgo
	}
	if l.QuestionID == t.QuestionID && l.QuestionID != "" {
		l.QuestionAgo = t.QuestionAgo
	}
	return l
}

// nextIDs adds to a listed task's line what to do with it, as a notice
// of its state would say it (delivery.Next): an input-required task's way
// on, and for a task another agent gave the caller (assigned), its attempt
// and how to answer.
func nextIDs(l taskLine, t service.Task, assigned bool) taskLine {
	switch {
	case assigned:
		if !task.Terminal(t.State) {
			l.AttemptID, l.Next = t.AttemptID, delivery.Next(task.NoticeAssigned)
		}
	case t.Reason == task.ReasonApproval:
		l.ApprovalID, l.QuestionID, l.Next = t.ApprovalID, t.QuestionID, delivery.Next(task.NoticeApproval)
		if t.ApprovalID == "" {
			l.Next = "Its permission request was escalated and waits for the owner."
		}
	case t.Reason == task.ReasonQuestion:
		l.QuestionID, l.Next = t.QuestionID, delivery.Next(task.NoticeQuestion)
		if t.QuestionID == "" {
			l.Next = "Its question was escalated and waits for the owner."
		}
	case t.Reason == task.ReasonNoReport:
		// No advice: the facts are in the task's reasonDetail and its idle
		// notice; a line of them would take a full page past the page bound.
		if t.QuestionID != "" {
			// A form of its ended turn waits.
			l.Next = "A question of the task waits: " + delivery.Next(task.NoticeQuestion)
		}
	case t.Reason == task.ReasonOwnerResolution:
		l.Next = delivery.Next(task.NoticeUncertain)
	}
	if t.Machine != "" && (t.ApprovalID != "" || t.QuestionID != "" || t.Reason == task.ReasonApproval || t.Reason == task.ReasonQuestion) {
		// Another machine's request is answered there.
		l.ApprovalID, l.QuestionID, l.Next = t.ApprovalID, t.QuestionID, "Answer it on machine "+t.Machine+"."
		return l
	}
	if !assigned {
		// Every line names the request the caller can answer, whatever the
		// task's state or reason: a form of an ended turn can outlive its task.
		l.QuestionID = t.QuestionID
		switch {
		case l.Next != "":
		case t.ApprovalID != "":
			l.ApprovalID, l.Next = t.ApprovalID, delivery.Next(task.NoticeApproval)
		case t.QuestionID != "":
			l.Next = delivery.Next(task.NoticeQuestion)
		}
	}
	return l
}

// taskView is the task tool's view of a task, report first. A turn that
// still runs after the report is said once, by its attempt's note.
type taskView struct {
	service.TaskDetail
	// Turn hides the task's own turn field: the attempt's note says it.
	Turn       string          `json:"turn,omitempty"`
	Brief      string          `json:"brief,omitempty"`
	BriefBytes int             `json:"briefBytes"`
	Options    *optionsView    `json:"options,omitempty"`
	Adjustment *adjustmentView `json:"adjustment,omitempty"`
	Attempts   []attemptView   `json:"attempts"`
	// Messages are []messageState, or with detail []service.Message;
	// Workspace is a *workspaceHead, or with detail a *service.Workspace.
	Messages  any      `json:"messages"`
	Activity  []string `json:"activity,omitempty"`
	Workspace any      `json:"workspace,omitempty"`
	// Report hides the task's own field: without wholeReport a read shows
	// it cut to ReportShownMax, or as a repeat, and ReportCut says so.
	Report    *service.Report `json:"report,omitempty"`
	ReportCut *reportCut      `json:"reportCut,omitempty"`
	// AttemptCount is the task's number of attempts when the view leaves
	// out some.
	AttemptCount int `json:"attemptCount,omitempty"`
	// HarnessSession hides the task's own field unless detail asks for
	// it: routine, so not report first.
	HarnessSession *service.HarnessSession `json:"harnessSession,omitempty"`
	// Usage hides the task's token usage unless detail asks for it:
	// ordinary detail, not report first.
	Usage *service.UsageAnswer `json:"usage,omitempty"`
	// Approval hides the task's own field: the request with its input.
	Approval *approvalView `json:"approval,omitempty"`
}

// reportView is a read of the whole report of a task with nothing else to
// say (taskView.plain).
type reportView struct {
	TaskID    string          `json:"taskId"`
	ContextID string          `json:"contextId"`
	State     string          `json:"state"`
	Report    *service.Report `json:"report"`
}

// plain reports whether the task ended with its report and nothing in the
// view failed, waits or is unknown.
func (v taskView) plain() bool {
	d := v.TaskDetail
	if v.Report == nil || (d.State != task.Completed && d.State != task.Failed) || d.Reason != "" || d.Cut ||
		v.Adjustment != nil || d.HostUnreachable != nil || d.Approval != nil || d.Question != nil || len(d.OtherApprovals) > 0 || d.AskedAt != "" {
		return false
	}
	if w := d.Workspace; w != nil && (w.Detail != "" || w.HeadUnknown != "") {
		return false
	}
	for _, m := range d.Messages {
		if m.Steer == task.SteerPending || m.Steer == task.SteerUnknown {
			return false
		}
	}
	for _, a := range v.Attempts {
		// An earlier attempt that ended is history: its notice told it.
		if a.Phase != task.PhaseEnded || a.ID == d.AttemptID && (a.Error != "" || a.ResolutionRefused != "") {
			return false
		}
	}
	return true
}

// approvalView is a permission request in a task read: its tool call and
// options; Input, the exact JSON text of what it asks (exactInput), from
// InputFrom, cut to fit ApprovalInputMax; and Summary, a short display text
// that is never what an answer approves.
type approvalView struct {
	service.Approval
	// Input is a JSON text carried as one string: decode it only after
	// every page is joined. InputOf names the value it is.
	Input   string `json:"input,omitempty"`
	InputOf string `json:"inputOf,omitempty"`
	// InputFrom is the byte the shown input starts at, when not 0;
	// InputBytes is the size of the whole input.
	InputFrom  int       `json:"inputFrom,omitempty"`
	InputBytes int       `json:"inputBytes"`
	InputCut   *inputCut `json:"inputCut,omitempty"`
	// InputReplacedBytes counts the bytes of the raw input that are not
	// valid UTF-8: each is shown as one U+FFFD, and InputNote says so.
	InputReplacedBytes int    `json:"inputReplacedBytes,omitempty"`
	InputNote          string `json:"inputNote,omitempty"`
	// InputRule says how to read a cut input; every page carries it.
	InputRule string `json:"inputRule,omitempty"`
	Summary   string `json:"summary,omitempty"`
	whole     string
}

// inputCut says that a request's input is cut: how many bytes of it are
// not shown, and the one way to read them.
type inputCut struct {
	MissingBytes int    `json:"missingBytes"`
	Next         string `json:"next"`
}

// ApprovalInputMax bounds what a request's input adds to a task read's
// completed result, measured with the wire's encoder (Call.size). The result
// carries it twice and the text mirror escapes it again: up to 16 KiB of JSON
// text fit, less when it has many quotes or escapes. Commands and edits of real
// requests are whole.
const ApprovalInputMax = 32 << 10

// summaryLimit bounds an approval's display summary.
const summaryLimit = 1 << 10

// maxInputFrom is the largest input a request can have: the host journals
// at most this much of a request.
const maxInputFrom = 1 << 20

// Kinds of exact input (approvalView.InputOf).
const (
	inputRaw      = "rawInput" // the tool call's rawInput
	inputToolCall = "toolCall" // the tool call, which has no rawInput
	inputRequest  = "request"  // the request, which has no tool call
)

// notUTF8 is the note of an input with bytes that are not valid UTF-8: no
// JSON string can carry them exactly.
const notUTF8 = "Some bytes of the input are not valid UTF-8 and cannot be shown as text; each one is shown as U+FFFD."

// pagesRule is the rule of a cut input, on each of its pages.
const pagesRule = "input is JSON text: join its pages in order, then decode it."

// exactInput is the JSON text of what a request asks, as the ledger holds
// it: its tool call's rawInput, else its tool call when that has no
// rawInput, else the whole request. Each is all that the request says
// about the operation. The text keeps every token, key order and repeated
// key (a later repeat wins, as the adapter's JSON does); Cuejack's
// encoders may only drop white space between tokens and write <, >, & and
// U+2028/2029 as \u escapes, which decode to the same value.
func exactInput(request json.RawMessage) (text, of string) {
	var r struct {
		ToolCall json.RawMessage `json:"toolCall"`
	}
	if json.Unmarshal(request, &r) != nil || isNull(r.ToolCall) {
		return string(request), inputRequest
	}
	var c struct {
		RawInput json.RawMessage `json:"rawInput"`
	}
	if json.Unmarshal(r.ToolCall, &c) == nil && !isNull(c.RawInput) {
		return string(c.RawInput), inputRaw
	}
	return string(r.ToolCall), inputToolCall
}

func isNull(v json.RawMessage) bool {
	return len(v) == 0 || string(bytes.TrimSpace(v)) == "null"
}

func newApprovalView(a service.Approval) *approvalView {
	whole, of := exactInput(a.Request)
	v := &approvalView{Approval: a, Summary: clipText(host.RequestInput(a.Request), summaryLimit)}
	v.Request = nil
	if len(a.Request) == 0 {
		return v
	}
	if whole, v.InputReplacedBytes = validText(whole); v.InputReplacedBytes > 0 {
		v.InputNote = notUTF8
	}
	v.Input, v.InputOf, v.InputBytes, v.whole = whole, of, len(whole), whole
	return v
}

// validText shows s as valid UTF-8: each byte that does not start a valid
// rune becomes one U+FFFD. It returns how many bytes it replaced.
func validText(s string) (string, int) {
	if utf8.ValidString(s) {
		return s, 0
	}
	var b strings.Builder
	n := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			n++
		} else {
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String(), n
}

// from shows the input from byte n, moved back to a rune's start.
func (v *approvalView) from(n int) {
	n = runeStart(v.whole, n)
	v.InputFrom, v.Input = n, v.whole[n:]
	if n > 0 {
		v.InputRule = pagesRule
	}
}

// fit cuts the shown request's input so that it adds at most ApprovalInputMax
// to the completed result; a cut says how much is not shown and how to read it.
func (v taskView) fit(size func(any) int) any {
	a := v.Approval
	if a == nil || a.Input == "" {
		return v
	}
	shown := a.Input
	a.Input = ""
	base := size(v)
	cost := func(n int) int {
		a.Input = shown[:n]
		return size(v) - base
	}
	if cost(len(shown)) <= ApprovalInputMax {
		a.Input = shown
		return v
	}
	// cost(0) fits and cost(len) does not: the largest n that fits.
	lo, hi := 0, len(shown)
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		if cost(runeStart(shown, mid)) <= ApprovalInputMax {
			lo = mid
		} else {
			hi = mid
		}
	}
	n := runeStart(shown, lo)
	a.Input = shown[:n]
	next := a.InputFrom + n
	a.InputRule = pagesRule
	a.InputCut = &inputCut{MissingBytes: a.InputBytes - next,
		Next: fmt.Sprintf("Call task with approvalId %s and inputFrom %d for the rest.", a.ID, next)}
	return v
}

// clipText cuts s to at most n bytes on a rune boundary, ending a cut one
// in "…".
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:runeStart(s, n-len("…"))] + "…"
}

// runeStart moves n back to the start of a rune of s.
func runeStart(s string, n int) int {
	for n > 0 && n < len(s) && !utf8.RuneStart(s[n]) {
		n--
	}
	return n
}

// workspaceHead is where the task's work is: its path, branch and the
// branch's commit now, and the workspace's state.
type workspaceHead struct {
	ID          string `json:"id"`
	Kind        string `json:"kind,omitempty"` // as workspaceLine's
	Path        string `json:"path"`
	Branch      string `json:"branch,omitempty"`
	Head        string `json:"head,omitempty"`
	HeadUnknown string `json:"headUnknown,omitempty"`
	HeadFrom    string `json:"headFrom,omitempty"`
	State       string `json:"state"`
	Detail      string `json:"detail,omitempty"`
	// Include is what .worktreeinclude copied and skipped.
	Include string `json:"include,omitempty"`
	// Setup is the outcome of its setup script.
	Setup string `json:"setup,omitempty"`
}

// adjustmentView is the context's adjustment; Next says how to go on
// while it blocks new turns.
type adjustmentView struct {
	service.Adjustment
	Next string `json:"next,omitempty"`
}

// messageState is a message without its text: its state and what became
// of its delivery (a steer pending or unknown, and why).
type messageState struct {
	ID           string            `json:"messageId"`
	State        string            `json:"state"`
	Delivery     string            `json:"delivery,omitempty"`
	Steer        string            `json:"steer,omitempty"`
	DeliveryNote string            `json:"deliveryNote,omitempty"`
	Files        *service.FileList `json:"files,omitempty"`
}

// optionsView is a task's options for an agent: what its call requested,
// when it named any, and its context's settings now, with the resolved
// targets only where they differ from the settings in effect. What each
// turn ran with is on its attempt. The task line says highPermission once.
type optionsView struct {
	Requested map[string]string `json:"requested,omitempty"`
	Context   *contextView      `json:"context,omitempty"`
}

type contextView struct {
	Resolved    map[string]string `json:"resolved,omitempty"`
	Effective   map[string]string `json:"effective,omitempty"`
	Status      string            `json:"status"`
	Sources     map[string]string `json:"sources,omitempty"`
	Unverified  []string          `json:"unverified,omitempty"`
	Unmet       []string          `json:"unmet,omitempty"`
	SideEffects []string          `json:"sideEffects,omitempty"`
	Error       string            `json:"error,omitempty"`
}

// optionsOf is o as an agent reads it.
func optionsOf(o *service.TaskOptions) *optionsView {
	if o == nil {
		return nil
	}
	out := &optionsView{}
	if len(o.Requested) > 0 {
		out.Requested = o.Requested
	}
	if c := o.Context; c != nil {
		v := &contextView{Status: c.Status, Sources: c.Sources, Effective: c.Effective, Unverified: c.Unverified, Unmet: c.Unmet,
			SideEffects: c.SideEffects, Error: c.Error}
		if len(c.Effective) == 0 || differs(c.Resolved, c.Effective) {
			v.Resolved = c.Resolved
		}
		out.Context = v
	}
	return out
}

// addsNothing reports whether the context's adjustment says nothing the
// options do not: no adjust was ever asked or answered, and its settings in
// effect are the ones the options show.
func addsNothing(a *service.Adjustment, o *optionsView) bool {
	if o == nil || o.Context == nil {
		return false
	}
	c := o.Context
	return a.Revision == 0 && a.Answered == 0 && a.Applied == 0 && a.Error == "" && !a.Blocking && len(a.SideEffects) == 0 &&
		!differs(a.Effective, c.Effective) && !differs(c.Effective, a.Effective) && slices.Equal(a.Unverified, c.Unverified)
}

type attemptView struct {
	service.Attempt
	Report   *attemptReport        `json:"report,omitempty"`
	Settings *service.TurnSettings `json:"settings,omitempty"`
}

type attemptReport struct {
	Outcome string `json:"outcome"`
	Verdict string `json:"verdict,omitempty"`
	Head    string `json:"head,omitempty"`
	// HeadUnverified says why the head is not verified.
	HeadUnverified string `json:"headUnverified,omitempty"`
	Summary        string `json:"summary"`
	Late           bool   `json:"late,omitempty"`
	// Files are the report's files, or why each was removed.
	Files *service.FileList `json:"files,omitempty"`
}

// compactSends is how many of a task's newest sends a view without
// detail shows.
const compactSends = 1

// telling reports whether a view without detail shows attempt a: the
// task's current attempt, and each other one that has not ended or says
// something besides a plain end (an error, idle, a resolution, a note or
// a report of its own).
func telling(a service.Attempt, current string) bool {
	return a.ID == current || a.Phase != task.PhaseEnded || a.Error != "" || a.Idle || a.Resolution != "" ||
		a.ResolutionRefused != "" || a.ResolutionBasis != "" || a.Note != "" || a.Report != nil
}

// alsoBrief is the brief argument of both task tools; detail answers it.
var alsoBrief = boolean("Also return the brief.")

func detail(d service.TaskDetail, brief, full, activity bool) taskView {
	out := taskView{TaskDetail: d, Report: d.Report, BriefBytes: len(d.Brief), Attempts: make([]attemptView, 0, len(d.Attempts))}
	if full {
		out.Options, out.Messages = optionsOf(d.Options), d.Messages
		out.HarnessSession, out.Usage = d.HarnessSession, d.Usage
		if d.Workspace != nil {
			out.Workspace = d.Workspace
		}
	} else {
		states := make([]messageState, 0, len(d.Messages))
		for _, m := range d.Messages {
			states = append(states, messageState{ID: m.ID, State: m.State, Delivery: m.Delivery, Steer: m.Steer, DeliveryNote: m.DeliveryNote, Files: m.Files})
		}
		out.Messages = states
		if w := d.Workspace; w != nil {
			out.Workspace = &workspaceHead{ID: w.ID, Kind: directoryKind(w.Kind), Path: w.Path, Branch: w.Branch, Head: w.Head, HeadUnknown: w.HeadUnknown, HeadFrom: w.HeadFrom,
				State: w.State, Detail: w.Detail, Include: w.Include, Setup: w.Setup}
		}
	}
	// The lines start with a retention cut's statement when the task has
	// one; its type goes with the lines.
	if activity {
		out.Activity = d.Activity
	} else {
		out.DeletedActivity = nil
	}
	// A failed adjustment shows without detail: the context's new turns
	// may wait for new settings.
	if a := d.Adjustment; a != nil && (a.Error != "" || a.Blocking || full && !addsNothing(a, out.Options)) {
		out.Adjustment = &adjustmentView{Adjustment: *a}
		if a.Blocking {
			out.Adjustment.Next = task.AdjustHeld
		}
	}
	if brief {
		out.Brief = d.Brief
	}
	// Without detail only the newest send shows; sendCount says how many there
	// are.
	if !full && len(d.Sends) > compactSends {
		out.Sends = d.Sends[len(d.Sends)-compactSends:]
	}
	// A request shows the whole of what it asks (its input) in place of the
	// executor's raw request; a form's fields say what it asks.
	if a := d.Approval; a != nil {
		out.Approval = newApprovalView(*a)
	}
	if q := d.Question; q != nil {
		v := *q
		v.Request = nil
		out.Question = &v
	}
	for _, a := range d.Attempts {
		if !full && !telling(a, d.AttemptID) {
			out.AttemptCount = len(d.Attempts)
			continue
		}
		v := attemptView{Attempt: a}
		if full {
			v.Settings = a.Settings
		}
		if r := a.Report; r != nil {
			v.Report = &attemptReport{Outcome: r.Outcome, Verdict: r.Verdict, Head: r.Head, HeadUnverified: r.HeadUnverified, Summary: delivery.OneLine(r.Summary), Late: r.Late, Files: r.Files}
		}
		out.Attempts = append(out.Attempts, v)
	}
	return out
}

// ackNext is the step after handling pulled notices. A pushed digest
// needs no ack.
const ackNext = "Ack the ids you handled: give them in ack on your next notices call."

// noticeLine is one digest entry: about a task, with a one-line summary, or
// about a peer message, with its full text.
type noticeLine struct {
	// Ask marks an executor's ask: it needs an answer.
	Ask    bool   `json:"ask,omitempty"`
	ID     string `json:"id"`
	TaskID string `json:"taskId,omitempty"`
	// Executor is the nickname of the task's executor and Profile the
	// task's profile, as a pushed digest says them.
	Executor string `json:"executor,omitempty"`
	Profile  string `json:"profile,omitempty"`
	Kind     string `json:"kind"`
	Outcome  string `json:"outcome,omitempty"`
	Verdict  string `json:"verdict,omitempty"`
	Head     string `json:"head,omitempty"`
	// HeadUnverified says why the head is not verified.
	HeadUnverified string `json:"headUnverified,omitempty"`
	ApprovalID     string `json:"approvalId,omitempty"`
	QuestionID     string `json:"questionId,omitempty"`
	Summary        string `json:"summary,omitempty"`
	// Findings and InTask are the report's, as a digest shows them.
	Findings []string `json:"findings,omitempty"`
	InTask   string   `json:"inTask,omitempty"`
	// Options names an approval's one-time options as a digest does.
	Options string `json:"options,omitempty"`
	// Form names a form question's fields as a digest does.
	Form   string `json:"form,omitempty"`
	Detail string `json:"detail,omitempty"`
	// Machine names the paired machine that runs the task.
	Machine   string         `json:"machine,omitempty"`
	AttemptID string         `json:"attemptId,omitempty"`
	MessageID string         `json:"messageId,omitempty"`
	From      string         `json:"from,omitempty"`
	FromName  task.ShownName `json:"fromName,omitempty"`
	// FromTask and FromContext are set when the sender is an executor:
	// the reply goes with send to FromTask, or with delegate and
	// FromContext when its task ended.
	FromTask    string `json:"fromTask,omitempty"`
	FromContext string `json:"fromContext,omitempty"`
	To          string `json:"to,omitempty"`
	Thread      string `json:"thread,omitempty"`
	ReplyTo     string `json:"replyTo,omitempty"`
	Text        string `json:"text,omitempty"`
	Hop         int64  `json:"hop,omitempty"`
	Note        string `json:"note,omitempty"`
	// Schedule names the schedule a message or a schedule notice is from.
	Schedule string `json:"schedule,omitempty"`
	// Next is what to do with the notice, as a pushed digest says it
	// (delivery.Next, Tools.Reply).
	Next string `json:"next,omitempty"`
	// Reply is the call that answers a message, its tool spelled for the
	// caller's harness.
	Reply *delivery.Action `json:"reply,omitempty"`
	// Files are the files of the report, the task text or the message.
	Files *service.FileList `json:"files,omitempty"`
}

func noticeItem(n service.Notice, tools delivery.Tools) noticeLine {
	out := noticeLine{ID: n.ID, TaskID: n.TaskID, Executor: n.Executor, Profile: n.Profile, Kind: n.Kind, Outcome: n.Outcome, Verdict: n.Verdict, Head: n.Head, HeadUnverified: n.HeadUnverified, ApprovalID: n.ApprovalID, QuestionID: n.QuestionID,
		Summary: delivery.Summary(n.Summary), Findings: n.Findings, InTask: n.InTask, Detail: n.Detail, Machine: n.Machine, Next: delivery.Next(delivery.Guided(task.Notice{Kind: n.Kind, CarriesReport: n.CarriesReport})),
		Files: n.Files}
	if n.Kind == task.NoticeApproval {
		out.Summary = delivery.OneLine(delivery.DetailLine(n.Summary))
	}
	if n.Kind == task.NoticeQuestion {
		out.Summary = delivery.OneLine(n.Summary)
	}
	if n.Kind == task.NoticeQuestion && n.Detail != "" {
		out.Next = "" // the detail says what to do
	}
	if n.Kind == task.NoticeIdle {
		// Facts only, as the digest entry.
		out.Detail, out.Next = task.IdleText(n.Detail), ""
	}
	out.Options, out.Form = n.Options, n.Form
	switch n.Kind {
	case task.NoticeSchedule:
		out.Schedule = n.ScheduleID + " '" + n.ScheduleName + "'"
		return out
	case task.NoticeAssigned:
		// A task for the reader: the full text, never cut, and the ids to answer with.
		out.AttemptID, out.From, out.FromName, out.Text = n.AttemptID, n.From, n.FromName, n.Text
		return out
	case task.NoticeCancelling:
		out.AttemptID, out.From, out.FromName = n.AttemptID, n.From, n.FromName
		return out
	}
	if m := n.Message; m != nil {
		md := m.Metadata
		out.Ask = md.AskTask != ""
		out.MessageID, out.Thread, out.Hop, out.Note = m.MessageID, m.ContextID, md.Hop, md.Note
		if n.Kind == task.NoticeUndeliverable {
			out.To = md.To
			out.Summary = "Your message to agent " + md.To + " was not acknowledged before the session ended."
			if md.Note != "" {
				// Its pairing ended; the note says so.
				out.Summary = "Your message to agent " + md.To + " was not acknowledged."
			}
			if n.MessageEnd == task.MessageNotDelivered {
				// Held for another machine and never sent.
				out.Summary = "Your message to agent " + md.To + " was not sent."
			}
			return out
		}
		out.From, out.FromName, out.ReplyTo = md.From, md.FromName, md.ReplyTo
		out.FromTask, out.FromContext = md.FromTask, md.FromContext
		if md.Reply != nil {
			reply := tools.Spell(*md.Reply)
			out.Reply = &reply
		}
		out.Next = tools.Reply(md.Reply)
		if sc := md.Schedule; sc != nil {
			// A schedule's message: from a timer, not live input.
			out.From, out.FromName = "", ""
			out.Schedule = "'" + sc.Name + "' (set by " + sc.SetBy + ")"
			out.Next = "Scheduled message. Cuejack sends it on a timer. It is not live input from your user. " + tools.ScheduleReply(md.Reply)
		}
		var fs []service.File
		for _, p := range m.Parts {
			out.Text += p.Text
			if f := p.File; f != nil {
				path, _ := url.Parse(f.URI)
				fs = append(fs, service.File{Name: f.Name, Type: f.MimeType, Size: f.Size, Path: path.Path, Removed: f.Removed})
			}
		}
		if len(fs) > 0 {
			out.Files = &service.FileList{Note: md.FilesNote, Items: fs}
		}
	}
	return out
}

// agentLine is one roster entry, the fields an agent decides on first.
type agentLine struct {
	Handle string `json:"handle"`
	Name   string `json:"name,omitempty"`
	// NameSource is owner, user, task, auto or preview (service.AgentView).
	NameSource string `json:"nameSource,omitempty"`
	Status     string `json:"status"`
	Why        string `json:"why,omitempty"`
	Kind       string `json:"kind"`
	Harness    string `json:"harness,omitempty"`
	Profile    string `json:"profile,omitempty"`
	Cwd        string `json:"cwd,omitempty"`
	// Machine names the paired machine of a remote session; Person and
	// Table a table teammate's owner and table.
	Machine string `json:"machine,omitempty"`
	Person  string `json:"person,omitempty"`
	Table   string `json:"table,omitempty"`
	You     bool   `json:"you,omitempty"`
	// HighPermission marks an executor whose session runs in a mode that
	// skips the owner's approvals.
	HighPermission bool `json:"highPermission,omitempty"`
	// LastActive is the age of the agent's last turn start or end that
	// Cuejack saw, such as "3m ago".
	LastActive string `json:"lastActive,omitempty"`
	// Step is a working agent's current step: its latest tool call's title.
	Step string `json:"step,omitempty"`
	// Awake says why an idle executor stays awake past its sleep window,
	// such as "1 background process".
	Awake string `json:"awake,omitempty"`
}

// agentItem is one agent of a list; a name another listed agent shares is
// followed by the short id of the handle (display.NameLabel).
func agentItem(a service.AgentView, shared bool) agentLine {
	out := agentLine{Handle: a.Handle, Status: a.Status, Why: a.Why, Kind: a.Kind, Harness: a.Harness, Profile: a.Profile, Cwd: a.Cwd, Machine: a.Machine, Person: a.Person, Table: a.Table, You: a.You, LastActive: a.LastActiveAgo, HighPermission: a.HighPermission, Step: a.Step}
	out.Name, out.NameSource = display.NameLabel(a.Handle, a.Name, "", shared), a.NameSource
	if a.Awake != nil {
		out.Awake = a.Awake.String()
	}
	return out
}

// approvalLine and questionLine are what respond did, not the request again.
type approvalLine struct {
	ID        string `json:"approvalId"`
	TaskID    string `json:"taskId"`
	State     string `json:"state"`
	Escalated bool   `json:"escalated,omitempty"`
	Decision  string `json:"decision,omitempty"`
}

func approvalItem(a service.Approval) approvalLine {
	return approvalLine{ID: a.ID, TaskID: a.TaskID, State: a.State, Escalated: a.Escalated, Decision: a.Decision}
}

type questionLine struct {
	ID        string `json:"questionId"`
	TaskID    string `json:"taskId"`
	State     string `json:"state"`
	Refusal   string `json:"refusal,omitempty"`
	Escalated bool   `json:"escalated,omitempty"`
	Action    string `json:"action,omitempty"`
	Outcome   string `json:"outcome,omitempty"`
}

func questionItem(q service.Question) questionLine {
	return questionLine{ID: q.ID, TaskID: q.TaskID, State: q.Shown(), Refusal: q.Refusal, Escalated: q.Escalated, Action: q.Action, Outcome: q.Outcome}
}

func schema(properties map[string]any, required ...string) map[string]any {
	out := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func str(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

// filesList is the schema of a files argument: 1 to MaxFiles paths, or
// omitted.
func filesList(description string) map[string]any {
	l := strs(description)
	l["minItems"], l["maxItems"] = 1, files.MaxFiles
	return l
}

func strs(description string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": description}
}

func enum(description string, values ...string) map[string]any {
	return map[string]any{"type": "string", "enum": values, "description": description}
}

func integer(description string, minimum, maximum int) map[string]any {
	return map[string]any{"type": "integer", "minimum": minimum, "maximum": maximum, "description": description}
}

func obj(description string) map[string]any {
	return map[string]any{"type": "object", "description": description}
}

func boolean(description string) map[string]any {
	return map[string]any{"type": "boolean", "description": description}
}

// shortHex is a commit's first 12 hex digits.
func shortHex(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
