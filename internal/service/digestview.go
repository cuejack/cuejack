package service

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/task"
)

// Bounds of one digest read. The answer, as the route writes it
// (EncodeJSON, with its final newline), is at most DigestViewBytes; every
// string an item copies is cut to digestTextRunes (fewer when the newest
// item alone is too large), and a report names at most digestFindings
// findings.
const (
	DigestViewBytes = 64 << 10
	digestTextRunes = 2000
	digestFindings  = 20
)

// Item evidence: what the read saw of the thing a notice is
// about.
const (
	// EvidenceVisible: the read saw it.
	EvidenceVisible = "visible"
	// EvidenceGone: the ledger has the notice, but no longer what it is
	// about (its task or its peer message).
	EvidenceGone = "gone"
	// EvidenceUnreadable: the read of it failed; it is unknown, not absent.
	EvidenceUnreadable = "unreadable"
)

// Cut marks of an item: the JSON name of each string member the read cut
// ("branch", "title", "scenario", ...), "message" for any member of the
// peer message, and "findings" for findings left out.
const (
	CutSummary  = "summary"
	CutText     = "text"
	CutMessage  = "message"
	CutFindings = "findings"
)

// DigestView is one digest as typed data: what its pushed
// text shows, read from the ledger.
type DigestView struct {
	DigestID string `json:"digestId"`
	// Phase is the push send's state, or "handed" for a digest with no
	// push send; HandedAt is when a pull read was first given its text,
	// whatever its phase.
	Phase      string `json:"phase"`
	HandedAt   string `json:"handedAt,omitempty"`
	Detail     string `json:"detail,omitempty"`
	CreatedAt  string `json:"createdAt"`
	Originator string `json:"originator"`
	// OriginatorHandle is the handle of the originator's newest session,
	// "" when the roster has none.
	OriginatorHandle string `json:"originatorHandle,omitempty"`
	// Items are the digest's notices in its order. Omitted counts the
	// oldest ones the size bound left out.
	Items   []DigestItem `json:"items"`
	Omitted int          `json:"omitted,omitempty"`
	// ItemsDeleted counts the digest's notices the ledger deleted with
	// their table after the digest was made: the text showed
	// them, the read cannot. It is not the size cut (Omitted).
	ItemsDeleted int `json:"itemsDeleted,omitempty"`
}

// DigestItem is one notice of a digest: the notice view that notices
// gives, and for a task of this machine the task's facts.
type DigestItem struct {
	Evidence string      `json:"evidence"`
	Notice   Notice      `json:"notice"`
	Task     *DigestTask `json:"task,omitempty"`
	// Harness runs the agent that did the work, "" unknown (a message has
	// none); Finalizer says that agent is its swarm's finalizer. The
	// result of a swarm is its finalizer's.
	Harness   string `json:"harness,omitempty"`
	Finalizer bool   `json:"finalizer,omitempty"`
	// Request is how the request of an approval, question or uncertain
	// notice of this machine stands now; nil for any other notice.
	Request *DigestRequest `json:"request,omitempty"`
	Cut     []string       `json:"cut,omitempty"`
}

// DigestRequest says how a request stands, only what the ledger knows.
type DigestRequest struct {
	// Wait is, while nothing is decided, whom it waits for: WaitOwner,
	// WaitCaller or WaitUnknown, by the rule that alerts the owner.
	Wait string `json:"wait,omitempty"`
	// Choice is the recorded answer, and By who made it, agent or owner: ""
	// when the ledger names neither (a policy, an unknown source). A request
	// that ended otherwise than by its recorded answer has none.
	Choice string `json:"choice,omitempty"`
	By     string `json:"by,omitempty"`
	// End is how the request ended, "" while its host has not said.
	End string `json:"end,omitempty"`
}

const (
	// Choices.
	RequestAllowedOnce   = "allowed-once"
	RequestAllowedAlways = "allowed-always"
	RequestRejected      = "rejected"
	RequestAnswered      = "answered"
	RequestDeclined      = "declined"
	// RequestChosen: an option whose kind Cuejack does not know.
	RequestChosen = "chosen"

	// Ends. Completed: its link flow finished outside Cuejack; closed: the
	// executor's session closed first; resolved: the owner resolved the
	// uncertain work.
	EndAnswered  = "answered"
	EndCompleted = "completed"
	EndCanceled  = "canceled"
	EndWithdrawn = "withdrawn"
	EndLost      = "lost"
	EndClosed    = "closed"
	EndRefused   = "refused"
	EndResolved  = "resolved"
)

// DigestTask is the part of a task's view that a digest card shows; its
// outcome, verdict, head and summary are the notice's.
type DigestTask struct {
	Title     string `json:"title,omitempty"`
	State     string `json:"state"`
	Profile   string `json:"profile,omitempty"`
	Executor  string `json:"executor,omitempty"`
	CreatedAt string `json:"createdAt"`
	// Settings are what the notice's own attempt runs with.
	Settings *WorkerSettings `json:"settings,omitempty"`
	// Report is the report of the notice's attempt, nil for none.
	Report *DigestReport `json:"report,omitempty"`
}

// DigestReport is the part of a report that a digest card shows.
type DigestReport struct {
	Branch      string `json:"branch,omitempty"`
	CommitCount int    `json:"commitCount"`
	// Findings are the first findings, each scenario on one line;
	// FindingsOmitted counts the rest.
	Findings        []DigestFinding `json:"findings,omitempty"`
	FindingsOmitted int             `json:"findingsOmitted,omitempty"`
	CreatedAt       string          `json:"createdAt"`
	AcceptedAt      string          `json:"acceptedAt,omitempty"`
}

// DigestFinding is one reviewer finding, its scenario on one line.
type DigestFinding struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Location string `json:"location,omitempty"`
	Scenario string `json:"scenario"`
}

var digestMessages = messages{invalid: "give a digest id (dgt_...)", notFound: "no digest has this id"}

// Digest reads one digest by its id. The owner reads any; an agent names
// its originator (who) and reads only that originator's digests: another's
// is not found. It writes nothing: no acknowledgement, no delivery mark, no
// wake.
func (s *Service) Digest(ctx context.Context, role Role, who, id string) (DigestView, error) {
	if err := require(role, Agent, "reading a digest"); err != nil {
		return DigestView{}, err
	}
	who, err := originator(role, who)
	if err != nil {
		return DigestView{}, err
	}
	// The agent read is an identity entry: the caller names its session key
	// and reads its role's digests (a linked session's, its parent's role).
	if role != Owner {
		if who, err = s.ResolveCaller(ctx, who); err != nil {
			return DigestView{}, err
		}
	}
	if id == "" || len(id) > 256 {
		return DigestView{}, fail(InvalidArgument, digestMessages.invalid)
	}
	d, entries, err := s.store.DigestEntries(ctx, id)
	if err != nil {
		return DigestView{}, translate(err, digestMessages)
	}
	if role != Owner && d.Originator != who {
		return DigestView{}, fail(NotFound, digestMessages.notFound)
	}
	out := DigestView{DigestID: d.ID, Phase: d.Phase, HandedAt: d.HandedAt, ItemsDeleted: d.Removed, Detail: d.Detail, CreatedAt: d.CreatedAt, Originator: d.Originator, Items: []DigestItem{}}
	current, err := s.store.CurrentAgent(ctx, d.Originator)
	if err != nil {
		return DigestView{}, translate(err, digestMessages)
	}
	if current != nil {
		out.OriginatorHandle = current.Handle
	}
	out.Items = append(out.Items, s.digestItems(ctx, entries)...)
	if err := fitDigest(&out); err != nil {
		return DigestView{}, err
	}
	return out, nil
}

// digestItems are the items of entries, in their order, for a digest and for the
// session view: their tasks in one snapshot, their requests in one statement
// for each kind, and the settings once, when an approval needs them.
func (s *Service) digestItems(ctx context.Context, entries []task.DigestEntry) []DigestItem {
	tasks, settings := s.digestTasks(ctx, entries), s.settingsOnce(ctx)
	out := make([]DigestItem, len(entries))
	var approvals, questions []string
	for i, e := range entries {
		out[i] = digestItem(e, tasks)
		if out[i].Evidence != EvidenceVisible || e.Notice.LocalTaskID == "" {
			continue
		}
		switch e.Notice.Kind {
		case task.NoticeApproval:
			approvals = append(approvals, e.Notice.ApprovalID)
		case task.NoticeQuestion:
			questions = append(questions, e.Notice.QuestionID)
		}
	}
	rows := s.store.RequestRowsOf(ctx, approvals, questions)
	for i, e := range entries {
		if out[i].Evidence == EvidenceVisible {
			out[i].Request = s.digestRequest(*e.Notice, tasks[e.Notice.LocalTaskID].task, rows, settings)
		}
	}
	return out
}

// taskRead is one task as the digest read saw it: what an item shows of
// it (task.NoticeTask), the reports of its notices' attempts, or the error
// of its read.
type taskRead struct {
	task    task.Task
	reports map[string]task.Result
	// settings are, by attempt id, the settings a notice's attempt
	// reported (nil: none yet), or the error of their read.
	settings map[string]attemptSettingsRead
	err      error
}

// attemptSettingsRead is one attempt's settings as a read saw them.
type attemptSettingsRead struct {
	turn *task.TurnSettings
	err  error
}

// digestTasks reads, in one snapshot, each task of this ledger that a read
// notice is about, only what an item shows: the task's row and option
// facts, the settings of each notice's attempt and the result of a result
// or update notice's attempt. A failed snapshot leaves every task
// unreadable.
func (s *Service) digestTasks(ctx context.Context, entries []task.DigestEntry) map[string]taskRead {
	out := map[string]taskRead{}
	err := s.store.ReadTaskSnapshot(ctx, func(r task.TaskReader) error {
		for _, e := range entries {
			if e.Notice == nil || e.Notice.LocalTaskID == "" {
				continue
			}
			id := e.Notice.LocalTaskID
			x, ok := out[id]
			if !ok {
				x.settings, x.reports = map[string]attemptSettingsRead{}, map[string]task.Result{}
				x.task, x.err = r.NoticeTask(ctx, id)
			}
			// The settings of the notice's own attempt, once per attempt.
			if a := e.Notice.AttemptID; x.err == nil && a != "" {
				if _, read := x.settings[a]; !read {
					var s attemptSettingsRead
					s.turn, s.err = r.AttemptSettings(ctx, a)
					x.settings[a] = s
				}
			}
			// Only a result or update item shows its attempt's report, so
			// only its attempt's result is read.
			if a, k := e.Notice.AttemptID, e.Notice.Kind; x.err == nil && (k == task.NoticeResult || k == task.NoticeUpdate) {
				if _, read := x.reports[a]; !read {
					var rep *task.Result
					// A notice without an attempt is a swarm parent's: its
					// report is the publication's (task.PublishedReport).
					if a == "" {
						rep, x.err = r.PublishedReport(ctx, id)
					} else {
						rep, x.err = r.AttemptResult(ctx, a)
					}
					if rep != nil {
						x.reports[a] = *rep
					}
				}
			}
			out[id] = x
		}
		return nil
	})
	if err != nil {
		for _, e := range entries {
			if e.Notice != nil && e.Notice.LocalTaskID != "" {
				out[e.Notice.LocalTaskID] = taskRead{err: err}
			}
		}
	}
	return out
}

// digestItem classifies one entry on one path for every payload: its notice
// read failed (unreadable) or found nothing (gone); the task or peer
// message it is about is gone, or its task read failed; else visible. An
// unreadable or gone notice keeps its id.
func digestItem(e task.DigestEntry, tasks map[string]taskRead) DigestItem {
	if e.Err != nil {
		return DigestItem{Evidence: EvidenceUnreadable, Notice: Notice{ID: e.NoticeID}}
	}
	if e.Notice == nil {
		return DigestItem{Evidence: EvidenceGone, Notice: Notice{ID: e.NoticeID}}
	}
	n := *e.Notice
	item := DigestItem{Evidence: EvidenceVisible, Notice: wireNotice(n, true), Harness: n.Provider, Finalizer: n.Finalizer}
	item.Notice.Findings, item.Notice.InTask = nil, "" // the task's report has them typed
	item.Notice.Text = n.Text                          // a dropped message's too: cutItem bounds it
	switch {
	case (n.Kind == task.NoticeMessage || n.Kind == task.NoticeUndeliverable) && n.Message == nil:
		item.Evidence = EvidenceGone
	case n.LocalTaskID != "":
		x := tasks[n.LocalTaskID]
		switch {
		case errors.Is(x.err, task.ErrNotFound):
			item.Evidence = EvidenceGone
		case x.err != nil:
			item.Evidence = EvidenceUnreadable
		default:
			item.Task = digestTask(x, n.AttemptID, &item)
		}
	}
	cutItem(&item, digestTextRunes)
	return item
}

// digestRequest is how the request of notice n of task t stands, from rows. A
// request that could not be read waits for an unknown one. It observes no session and
// keeps no window end, as the session view.
func (s *Service) digestRequest(n task.Notice, t task.Task, rows task.RequestRows, settings settingsRead) *DigestRequest {
	if n.LocalTaskID == "" {
		return nil
	}
	switch n.Kind {
	case task.NoticeUncertain:
		// The notice is of one attempt: a later one's uncertainty is another
		// notice's.
		switch {
		case t.EndUnknown && (n.AttemptID == "" || n.AttemptID == t.AttemptID):
			return &DigestRequest{Wait: WaitOwner}
		case t.State == "":
			return &DigestRequest{Wait: WaitUnknown}
		}
		return &DigestRequest{End: EndResolved}
	case task.NoticeApproval:
		a, ok := rows.Approvals[n.ApprovalID]
		if !ok {
			return &DigestRequest{Wait: WaitUnknown}
		}
		out := approvalStands(a)
		if out == (DigestRequest{}) {
			ended := s.approvalsSeen.peek([]pending{{a.ID, a.CreatedAt}}, s.now())
			out.Wait = s.approvalWait(a, nil, settings, ended[a.ID])
		}
		return &out
	case task.NoticeQuestion:
		q, ok := rows.Questions[n.QuestionID]
		if !ok {
			return &DigestRequest{Wait: WaitUnknown}
		}
		out := questionStands(q)
		if out == (DigestRequest{}) {
			out.Wait = questionWait(q)
		}
		return &out
	}
	return nil
}

// approvalStands is a's choice and end; the zero value for an open request.
func approvalStands(a task.Approval) DigestRequest {
	switch a.State {
	case "pending":
		if a.Decision == "" {
			return DigestRequest{}
		}
		return DigestRequest{Choice: optionAnswer(a, a.Decision), By: a.DecidedBy}
	case "resolved":
		if a.Outcome == "cancelled" {
			return DigestRequest{End: EndCanceled}
		}
		return answered(a.Decision, a.DecidedBy, a.Outcome, a.OutcomeBy, optionAnswer(a, a.Outcome))
	case "withdrawn":
		return DigestRequest{End: EndWithdrawn}
	}
	return DigestRequest{End: EndLost}
}

// answered is a request that its host says was answered with outcome, which
// means choice, by outcomeBy. It names who recorded that answer only when
// the host took it from Cuejack (link), and shows no choice when another
// one was recorded.
func answered(recorded, by, outcome, outcomeBy, choice string) DigestRequest {
	out := DigestRequest{End: EndAnswered}
	if recorded == "" || recorded == outcome {
		out.Choice = choice
	}
	if recorded == outcome && outcomeBy == "link" {
		out.By = by
	}
	return out
}

// optionAnswer is what a's option id means, by its kind.
func optionAnswer(a task.Approval, id string) string {
	var options []struct {
		ID   string `json:"optionId"`
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(a.Options, &options)
	for _, o := range options {
		if o.ID == id {
			switch o.Kind {
			case "allow_once":
				return RequestAllowedOnce
			case "allow_always":
				return RequestAllowedAlways
			case "reject_once", "reject_always":
				return RequestRejected
			}
		}
	}
	return RequestChosen
}

// questionStands is q's answer and end; the zero value for an open request.
func questionStands(q task.Question) DigestRequest {
	switch q.State {
	case "pending":
		switch q.Action {
		case "":
			return DigestRequest{}
		case "cancel":
			// A canceled task's question is canceled before its host says so.
			return DigestRequest{End: EndCanceled}
		}
		return DigestRequest{Choice: actionAnswer(q.Action), By: q.AnsweredBy}
	case "answered":
		if q.Outcome == "cancel" {
			return DigestRequest{End: EndCanceled}
		}
		return answered(q.Action, q.AnsweredBy, q.Outcome, q.OutcomeBy, actionAnswer(q.Outcome))
	case "completed":
		return DigestRequest{End: EndCompleted}
	case "withdrawn":
		return DigestRequest{End: EndWithdrawn}
	case "refused":
		return DigestRequest{End: EndRefused}
	}
	if q.OutcomeBy == "close" {
		return DigestRequest{End: EndClosed}
	}
	return DigestRequest{End: EndLost}
}

func actionAnswer(action string) string {
	switch action {
	case "accept":
		return RequestAnswered
	case "decline":
		return RequestDeclined
	}
	return RequestChosen
}

func digestTask(x taskRead, attempt string, item *DigestItem) *DigestTask {
	v := wireTask(x.task, Owner)
	out := &DigestTask{Title: shownTitle(v), State: v.State, Profile: v.Profile, Executor: v.Executor, CreatedAt: v.CreatedAt}
	// A past attempt shows only what the ledger recorded for it: its own
	// reported settings, else none. The context's targets now are what
	// the task's current attempt is asked, never a past one's.
	if s := x.settings[attempt]; s.turn != nil || s.err != nil || attempt == x.task.AttemptID {
		out.Settings = workerSettings(v, x.task.OptionFacts, s.turn, s.err)
	}
	// Only a result or update item carries its attempt's report: an
	// earlier item of that attempt keeps its own facts.
	r, ok := x.reports[attempt]
	if k := item.Notice.Kind; !ok || (k != task.NoticeResult && k != task.NoticeUpdate) {
		return out
	}
	rep := wireReport(r)
	out.Report = &DigestReport{Branch: rep.Branch, CommitCount: len(rep.Commits), CreatedAt: rep.CreatedAt, AcceptedAt: rep.AcceptedAt}
	for i, f := range rep.Findings {
		if i == digestFindings {
			out.Report.FindingsOmitted = len(rep.Findings) - i
			item.Cut = appendCut(item.Cut, CutFindings)
			break
		}
		out.Report.Findings = append(out.Report.Findings, DigestFinding{ID: f.ID, Severity: f.Severity, Location: delivery.OneLine(f.Location), Scenario: delivery.OneLine(f.Scenario)})
	}
	return out
}

// identity are the notice members no cut touches: what the item is.
var identity = map[string]bool{"id": true, "kind": true, "taskId": true, "outcome": true, "verdict": true}

// cutItem is the one cut of an item's strings: every string it holds, in
// any member, slice or map, beyond limit runes is cut to limit, and the
// item's cut names the member (CutMessage for any member of the peer
// message). The notice's identity stays whole.
func cutItem(item *DigestItem, limit int) {
	for _, v := range []reflect.Value{reflect.ValueOf(&item.Notice).Elem(), reflect.ValueOf(item.Task)} {
		boundValue(v, "", limit, &item.Cut)
	}
}

func boundValue(v reflect.Value, mark string, limit int, cut *[]string) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			boundValue(v.Elem(), mark, limit, cut)
		}
	case reflect.Struct:
		t := v.Type()
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if !f.IsExported() || name == "-" {
				continue
			}
			child := mark // an embedded struct's members, and all of the message, keep it
			if !f.Anonymous && mark != CutMessage {
				child = cmp.Or(name, f.Name)
			}
			if mark == "" && identity[child] {
				continue
			}
			boundValue(v.Field(i), child, limit, cut)
		}
	case reflect.Slice:
		for i := range v.Len() {
			boundValue(v.Index(i), mark, limit, cut)
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			if e := v.MapIndex(k); e.Kind() == reflect.String {
				if s, ok := cutRunes(e.String(), limit); ok {
					v.SetMapIndex(k, reflect.ValueOf(s).Convert(e.Type()))
					*cut = appendCut(*cut, mark)
				}
			}
		}
	case reflect.String:
		if s, ok := cutRunes(v.String(), limit); ok {
			v.SetString(s)
			*cut = appendCut(*cut, mark)
		}
	}
}

// cutRunes cuts s to limit runes; ok says it cut.
func cutRunes(s string, limit int) (string, bool) {
	if utf8.RuneCountInString(s) <= limit {
		return s, false
	}
	return string([]rune(s)[:limit]), true
}

func appendCut(cut []string, mark string) []string {
	for _, c := range cut {
		if c == mark {
			return cut
		}
	}
	return append(cut, mark)
}

// answerSize is the size of v as the route writes it (EncodeJSON, with
// its final newline).
func answerSize(v any) (int, error) {
	var b bytes.Buffer
	err := EncodeJSON(&b, v)
	return b.Len(), err
}

// shrink are the tighter text bounds for a newest item that alone does
// not fit; at 0 only the identity and the typed members stay.
var shrink = []int{500, 100, 20, 0}

// fitDigest makes the view fit DigestViewBytes as the route writes it: it
// leaves out the oldest items first; when the newest alone is too large, it
// leaves out its findings, then cuts its strings tighter, keeping the
// notice's identity.
func fitDigest(v *DigestView) error {
	for {
		size, err := answerSize(v)
		if err != nil {
			return err
		}
		if size <= DigestViewBytes {
			return nil
		}
		if len(v.Items) > 1 {
			v.Items = v.Items[1:]
			v.Omitted++
			continue
		}
		if len(v.Items) == 0 {
			return fail(Internal, "the digest does not fit one answer")
		}
		break
	}
	item := &v.Items[0]
	if t := item.Task; t != nil && t.Report != nil && len(t.Report.Findings) > 0 {
		t.Report.FindingsOmitted += len(t.Report.Findings)
		t.Report.Findings = nil
		item.Cut = appendCut(item.Cut, CutFindings)
	}
	for _, limit := range shrink {
		if size, err := answerSize(v); err != nil || size <= DigestViewBytes {
			return err
		}
		cutItem(item, limit)
	}
	if size, err := answerSize(v); err != nil || size <= DigestViewBytes {
		return err
	}
	return fail(Internal, "the digest does not fit one answer")
}
