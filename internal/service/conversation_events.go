package service

import (
	"cmp"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// Cuejack's own items in a conversation: a call of a Cuejack tool and a
// notice digest Cuejack delivered show as what they are, not as a tool card or
// the user's words: a short line the daemon builds, and the typed values of
// conversation_cards.go. The session's plugin
// marks them; this file knows only Cuejack's tool names, their input and
// the ledger.

// eventLabelLimit bounds a name in an event line, in bytes; eventNoteLimit the
// note of a quiet end, which has at most 200 characters.
const (
	eventLabelLimit = 48
	eventNoteLimit  = 800
)

// events describes one read's Cuejack items: the originator whose
// notices a delivered digest carried, the hosted plugin that finds an
// executor's bridge calls (nil: none), and the task names read so far.
type events struct {
	s          *Service
	ctx        context.Context
	originator string
	hosted     harness.CuejackCalls
	stepKind   func(tool, acpKind string) harness.StepKind
	names      map[string]string
}

// sessionEvents describes a session's items, which its plugin marked.
func (s *Service) sessionEvents(ctx context.Context, originator string) *events {
	return &events{s: s, ctx: ctx, originator: originator, names: map[string]string{}}
}

// executorEvents describes an executor's items by its harness's hosted
// plugin.
func (s *Service) executorEvents(ctx context.Context, harnessName string) *events {
	p, _ := s.plugins.CuejackCalls(harnessName)
	kind := func(tool, acpKind string) harness.StepKind { return s.plugins.StepKind(harnessName, tool, acpKind) }
	return &events{s: s, ctx: ctx, hosted: p, stepKind: kind, names: map[string]string{}}
}

// marked gives a session's item its event line: a call its plugin marked
// as a Cuejack tool, or a user item its plugin marked as a digest Cuejack
// delivered.
func (e *events) marked(it *ConversationItem, in harness.ConversationItem) {
	if e == nil {
		return
	}
	if t := in.Tool; t != nil && t.Cuejack != "" && it.Tool != nil {
		e.call(it, t.Cuejack, t.Input, t.Result)
	}
	if in.Digest != "" && it.Kind == "user" && !it.Owner {
		e.notice(it, in.Digest)
	}
}

// line gives an executor's tool item its step's kind, and its event line when
// its hosted plugin finds a bridge call in it; its lines keep no input.
func (e *events) line(it *ConversationItem) {
	if e == nil || it.Tool == nil {
		return
	}
	if e.stepKind != nil {
		t := it.Tool
		step := harness.ToolStep{Kind: e.stepKind(t.adapter, t.acpKind)}
		if t.edit != nil && t.edit.More == 0 {
			for _, f := range t.edit.Files {
				step.On = append(step.On, f.Path)
			}
		}
		t.Step = toolStep(step)
		if t.Status == "completed" {
			t.changed(t.edit)
		}
	}
	if e.hosted == nil {
		return
	}
	if t, ok := e.hosted.CuejackCall(it.Tool.adapter); ok {
		e.call(it, t, "", "")
	}
}

// Steps of the calls that keep Cuejack's own books, beside the harnesses' kinds
// (harness.StepKind): a reader folds them into its line of steps.
const (
	StepTask     harness.StepKind = "task"     // read a task
	StepAccept   harness.StepKind = "accept"   // accepted tasks
	StepClaim    harness.StepKind = "claim"    // claimed tasks
	StepCancel   harness.StepKind = "cancel"   // asked to cancel a task
	StepNotices  harness.StepKind = "notices"  // checked for notices
	StepRespond  harness.StepKind = "respond"  // answered a request
	StepEscalate harness.StepKind = "escalate" // gave a request to the owner
	StepQuiet    harness.StepKind = "quiet"    // ended a notice's turn without a text
	StepCuejack  harness.StepKind = "cuejack"  // any other call, and one whose result does not say what it did
)

// callStep is what a housekeeping call did, by its own result r; failed counts
// its items that failed. ok is false for a call that gives another agent work
// or words, which is a row of its own.
func callStep(name string, in map[string]any, r callResult) (step harness.ToolStep, failed int, ok bool) {
	kind := StepCuejack
	var on []string
	did := func(k harness.StepKind, ids ...string) {
		if len(ids) > 0 && ids[0] != "" {
			kind, on = k, append(on, ids...)
		}
	}
	switch name {
	case "delegate", "ask":
		return harness.ToolStep{}, 0, false
	case "send":
		// Without a text, a call of the old tool message changed settings.
		if _, ok := in["text"]; ok || in == nil {
			return harness.ToolStep{}, 0, false
		}
	case "task":
		id, _ := in["taskId"].(string)
		did(StepTask, id)
	case "accept":
		for _, t := range r.Tasks {
			switch {
			case t.Error != "":
				failed++
			case t.Outcome != "":
				did(StepAccept, t.TaskID)
			default:
				return harness.ToolStep{Kind: StepCuejack}, 0, true
			}
		}
	case "claim":
		for _, t := range r.Claimed {
			did(StepClaim, t.TaskID)
		}
	case "cancel":
		if r.CancelRequested || r.State == task.Canceled {
			did(StepCancel, r.TaskID)
		}
	case "notices":
		kind = StepNotices
	case "respond":
		id := firstOf(r.ApprovalID, r.QuestionID)
		switch {
		case id != "" && r.Refusal != "":
			failed = 1
		case r.Escalated:
			did(StepEscalate, id)
		case r.Decision != "" || r.Action != "":
			did(StepRespond, id)
		}
	}
	return harness.ToolStep{Kind: kind, On: on}, failed, true
}

// call describes a call of the Cuejack tool name: input and result are the
// call's input and result as JSON, "" when not read. Its line takes the place
// of its summary. A housekeeping call is a step; any other has the line as its
// event, and what it gave to whom when its input was read.
func (e *events) call(it *ConversationItem, name, input, result string) {
	var in map[string]any
	_ = json.Unmarshal([]byte(input), &in)
	if name == "message" { // a call in an old transcript: what send to a task is now
		name = "send"
		if in != nil {
			in["to"] = in["taskId"]
		}
	}
	var r callResult
	if json.Unmarshal([]byte(result), &r) != nil {
		r = callResult{} // part of a result is no evidence
	}
	agent := func(to string) string { return e.agentName(to, r) }
	line := host.OneLine(toolEvent(name, in, e.taskName, agent), convSummaryLimit)
	if step, failed, ok := callStep(name, in, r); ok {
		it.Tool.Summary, it.Tool.Step = line, toolStep(step)
		it.Tool.Step.Failed = failed
		switch name {
		case "no_reply_needed":
			// Only a call that succeeded has a result: a refused one, or one that
			// runs, ended nothing and stays Cuejack's step.
			if result != "" {
				note, _ := in["note"].(string)
				it.Tool.Step.Kind, it.Tool.Summary = string(StepQuiet), host.OneLine(note, eventNoteLimit)
			}
		case "accept", "claim", "cancel", "respond":
			if failed > 0 && name == "accept" {
				it.Tool.Summary = "Accepted " + strconv.Itoa(len(step.On)) + " of " + strconv.Itoa(len(step.On)+failed) + " tasks"
			} else if step.Kind == StepCuejack {
				it.Tool.Summary = "Cuejack: " + name // not what it did: nothing says it
			}
		}
		return
	}
	it.Tool.Summary, it.Tool.Step, it.Event = line, nil, line
	if in == nil {
		return
	}
	str := func(k string) string { v, _ := in[k].(string); return v }
	c := &ConversationCall{Do: name}
	switch name {
	case "delegate":
		c.Title = host.OneLine(firstOf(str("title"), str("name")), convSummaryLimit)
		if r.TaskID == "" || r.Machine != "" { // another machine's task is not in this ledger
			break
		}
		c.TaskID = r.TaskID
		if t, err := e.s.Task(e.ctx, Owner, r.TaskID, TaskQuery{}); err == nil {
			c.Name, c.Title = e.worker(t.Task), host.OneLine(firstOf(t.Title, c.Title), convSummaryLimit)
			if e.s.cards != nil {
				c.Card = e.s.cards.Delegation(t)
			}
		}
	case "send":
		if !task.IsTaskID(str("to")) {
			break
		}
		if t, err := e.s.store.Get(e.ctx, str("to")); err == nil {
			c.Name, c.Title = e.worker(wireTask(t, Owner)), host.OneLine(t.Title, convSummaryLimit)
		}
	}
	if to := str("to"); to != "" && c.Name == "" && !task.IsTaskID(to) {
		c.Name = agent(to)
	}
	if name != "delegate" {
		c.Text, _ = joinText("", 0, strings.TrimSpace(str("text")), 0, convCallTextBytes)
	}
	it.Call = c
}

// worker is who works on t: its assignee, else its executor, else its profile.
func (e *events) worker(t Task) string {
	if t.Assignee != "" {
		return e.handleName(t.Assignee)
	}
	return label(firstOf(t.Executor, t.Profile))
}

// notice makes a delivered digest its notices, read from the ledger. Its
// line, one plain sentence, is all that a digest has that the ledger cannot
// give back.
func (e *events) notice(it *ConversationItem, id string) {
	line := "Cuejack delivered notices"
	if notices, ok, err := e.digest(id); err == nil && ok {
		it.Notices, line = notices, notices.Items[0].Line
		if more := len(notices.Items) - 1 + notices.Omitted; more > 0 {
			line += " · +" + strconv.Itoa(more) + " more"
		}
	}
	it.TaskID, it.Event = "", host.OneLine(line, convSummaryLimit)
	it.Text, it.Cut = it.Event, 0
}

// taskName is a task's name as the roster shows it (task.TaskName), else
// its short id.
func (e *events) taskName(id string) string {
	if n, ok := e.names[id]; ok {
		return n
	}
	n := ""
	if t, err := e.s.store.Get(e.ctx, id); err == nil {
		n = label(task.TaskName(t))
	}
	if n == "" {
		n = shortID(id)
	}
	e.names[id] = n
	return n
}

// callResult is the part of a Cuejack call's result that names its agent
// (send's recipient and message, the agent read, a task's assignee) and that
// says what a call did: the task, what it did with each, the request.
type callResult struct {
	TaskID string `json:"taskId"`
	Tasks  []struct {
		TaskID  string `json:"taskId"`
		Outcome string `json:"outcome"`
		Error   string `json:"error"`
	} `json:"tasks"`
	Claimed []struct {
		TaskID string `json:"taskId"`
	} `json:"claimed"`
	ApprovalID string `json:"approvalId"`
	QuestionID string `json:"questionId"`
	Escalated  bool   `json:"escalated"`
	Refusal    string `json:"refusal"`
	Decision   string `json:"decision"`
	Action     string `json:"action"`

	State           string `json:"state"`
	CancelRequested bool   `json:"cancelRequested"`

	To        string `json:"to"`
	ToName    string `json:"toName"`
	MessageID string `json:"messageId"`
	Handle    string `json:"handle"`
	Name      string `json:"name"`
	Machine   string `json:"machine"`
	Assignee  string `json:"assignee"`
}

// agentName names the agent of one call whose "to" or "agent" is to, by
// that call's own result: its recipient's name (send), else the
// name of the message it gives (one read by id), else the agent it read,
// with " · <machine>" for another machine's session. Without a name, a
// handle of this machine (the result's assignee, or to) is its roster
// name, as a handle is a stable identity; anything else stays as written.
func (e *events) agentName(to string, r callResult) string {
	name, machine := "", ""
	switch {
	case r.ToName != "": // the call's own result: shown text
		name = r.ToName
		_, machine, _ = qualifiedHandle(r.To)
	case r.MessageID != "":
		if m, err := e.s.store.PeerMessageByID(e.ctx, r.MessageID); err == nil {
			name = string(shown(m.ToName, m.To))
			if m.Remote == task.RemoteTo {
				machine = m.Machine
			}
		}
	case r.Name != "" && r.Name != r.Handle:
		name, machine = r.Name, r.Machine
	}
	if name != "" {
		if machine != "" {
			return label(name) + " · " + machine
		}
		return label(name)
	}
	return e.handleName(cmp.Or(r.Assignee, to))
}

// handleName is the roster name of a handle of this machine, else h as
// written. A name is never looked up: it may name another agent now.
func (e *events) handleName(h string) string {
	key := "agent:" + h
	if n, ok := e.names[key]; ok {
		return n
	}
	n := label(h)
	if a, err := e.s.store.AgentByHandle(e.ctx, h); err == nil {
		n = label(string(shown(a.Name, a.Handle)))
	}
	e.names[key] = n
	return n
}

// shortID is a task id cut to its kind and 8 characters.
func shortID(id string) string {
	if len(id) > 13 {
		return id[:13] + "…"
	}
	return id
}

// label is a name for an event line: one line, at most eventLabelLimit.
func label(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= eventLabelLimit {
		return s
	}
	cut := eventLabelLimit - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// toolEvent is the event line of a call of the Cuejack tool name with its
// input (nil when not read), naming tasks by taskName and agents by
// agentName; a tool without its own line is "Cuejack: <tool>".
func toolEvent(name string, in map[string]any, taskName, agentName func(string) string) string {
	raw := func(k string) string { v, _ := in[k].(string); return v }
	str := func(k string) string { return label(raw(k)) }
	ids := func(k string) []string {
		list, _ := in[k].([]any)
		var out []string
		for _, v := range list {
			if s, ok := v.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	tasks := func(verb, k string) string {
		switch list := ids(k); len(list) {
		case 0:
			return verb + " tasks"
		case 1:
			return verb + " " + taskName(list[0])
		default:
			return verb + " " + strconv.Itoa(len(list)) + " tasks"
		}
	}
	oneTask := func(verb, none string) string {
		if id := str("taskId"); id != "" {
			return verb + " " + taskName(id)
		}
		return none
	}
	switch name {
	case "delegate":
		what := firstOf(str("name"), str("title"), "a task")
		if to := raw("to"); to != "" {
			return "Sent task " + what + " to " + agentName(to)
		}
		verb := "Delegated"
		if str("start") == task.StartWorkspaceIdle {
			verb = "Queued"
		}
		line := verb + " " + what
		if who := firstOf(provider(str("provider")), str("profile")); who != "" {
			line += " · " + who
		}
		return line
	case "task":
		return oneTask("Read task", "Read a task")
	case "cancel":
		return oneTask("Canceled", "Canceled a task")
	case "tasks":
		return "Listed tasks"
	case "notices":
		return "Checked notices"
	case "accept":
		return tasks("Accepted", "taskIds")
	case "claim":
		return tasks("Claimed", "taskIds")
	case "respond":
		switch {
		case in["escalate"] == true:
			return "Gave a request to the owner"
		case str("approvalId") != "":
			return "Answered a permission request"
		case str("questionId") != "":
			return "Answered a question"
		}
		return "Answered a request"
	case "providers":
		return "Listed providers"
	case "agents":
		if a := raw("agent"); a != "" {
			return "Read agent " + agentName(a)
		}
		return "Listed agents"
	case "send":
		to, verb := raw("to"), "Messaged "
		if _, ok := in["text"]; !ok && in != nil {
			verb = "Changed the settings of "
		}
		switch {
		case task.IsTaskID(to):
			return verb + taskName(to)
		case to != "":
			return "Sent to " + agentName(to)
		}
		return "Sent a message"
	case "ask":
		return "Asked its originator"
	case "report", "task_done":
		if o := str("outcome"); o != "" {
			return "Reported · " + o
		}
		return "Reported"
	case "join":
		return "Joined Cuejack"
	case "leave":
		return "Left Cuejack"
	}
	return "Cuejack: " + name
}

// provider is a provider's name as an event line shows it: its first
// letter upper-cased.
func provider(p string) string {
	r, n := utf8.DecodeRuneInString(p)
	if n == 0 {
		return ""
	}
	return string(unicode.ToUpper(r)) + p[n:]
}

// noticeEvent is the event line of a delivered notice.
func noticeEvent(n task.Notice, taskName func(string) string) string {
	name := ""
	if n.TaskID != "" {
		name = taskName(n.TaskID)
	}
	switch n.Kind {
	case task.NoticeResult, task.NoticeUpdate:
		if s := firstOf(n.Outcome, n.State); s != "" {
			return name + " reported · " + s
		}
		return name + " reported"
	case task.NoticeIdle:
		return name + " stopped without a report"
	case task.NoticeInterrupted:
		return name + " was interrupted"
	case task.NoticeResolved:
		return name + " was resolved"
	case task.NoticeApproval:
		return name + " asks for a permission"
	case task.NoticeQuestion:
		return name + " asks a question"
	case task.NoticeUncertain:
		return name + " needs the owner"
	case task.NoticeAssigned:
		if n.From == "" {
			return "Task from an agent"
		}
		return "Task from " + label(string(shown(n.FromName, n.From)))
	case task.NoticeSchedule:
		if n.Detail != "" {
			return n.Detail // a sentence that names the schedule
		}
	case task.NoticeMessage:
		if m := n.Message; m != nil && m.Schedule != "" {
			return "Message from schedule " + label(m.ScheduleName)
		} else if m != nil && m.From != "" {
			return "Message from " + label(string(shown(m.FromName, m.From)))
		}
		return "Message from an agent"
	case task.NoticeUndeliverable, task.NoticeDropped:
		to := ""
		if n.Message != nil {
			to = label(string(shown(n.Message.ToName, n.Message.To)))
		} else if n.Executor != "" {
			to = label(task.Nickname(n.Executor))
		}
		line := "Message to " + firstOf(to, "an agent")
		if n.MessageEnd() == task.MessageNotDelivered {
			return line + " was not delivered"
		}
		return line + " was not acknowledged. It may have been read."
	}
	if name != "" {
		return name + " · " + n.Kind
	}
	return "Cuejack notice · " + n.Kind
}
