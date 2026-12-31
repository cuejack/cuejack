package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/schedule"
	"github.com/cuejack/cuejack/internal/task"
)

// ScheduleRequest creates a schedule. Originator is the caller on the agent
// socket, whose schedule it is; the owner names Route (the originator that gets
// its runs and notices).
type ScheduleRequest struct {
	Originator string            `json:"originator,omitempty"`
	Route      string            `json:"route,omitempty"`
	Name       string            `json:"name"`
	Delegate   *ScheduleTemplate `json:"delegate,omitempty"`
	Agent      string            `json:"agent,omitempty"`
	Task       string            `json:"task,omitempty"`
	Text       string            `json:"text,omitempty"`
	Every      string            `json:"every,omitempty"`
	Cron       string            `json:"cron,omitempty"`
	At         string            `json:"at,omitempty"`
	Zone       string            `json:"tz,omitempty"`
	Start      string            `json:"start,omitempty"`
	Until      string            `json:"until,omitempty"`
	MaxRuns    int               `json:"maxRuns,omitempty"`
	Grace      string            `json:"grace,omitempty"`
	Retain     string            `json:"retain,omitempty"`
	Machine    string            `json:"machine,omitempty"`
	// Routine makes a task target a Routine: each run is a routine run of the
	// task.
	Routine bool `json:"routine,omitempty"`
}

// ScheduleTemplate is a new-task schedule's delegate request, as
// DelegateRequest names its fields.
type ScheduleTemplate struct {
	Profile          string   `json:"profile,omitempty"`
	Provider         string   `json:"provider,omitempty"`
	Model            string   `json:"model,omitempty"`
	Effort           string   `json:"effort,omitempty"`
	Mode             string   `json:"mode,omitempty"`
	Speed            string   `json:"speed,omitempty"`
	Brief            string   `json:"brief"`
	Title            string   `json:"title,omitempty"`
	Cwd              string   `json:"cwd"`
	Worktree         *bool    `json:"worktree,omitempty"`
	Base             string   `json:"base,omitempty"`
	Branch           string   `json:"branch,omitempty"`
	Name             string   `json:"name,omitempty"`
	KeepSession      *bool    `json:"keepSession,omitempty"`
	ReferenceTaskIDs []string `json:"referenceTaskIds,omitempty"`
}

// ScheduleEditRequest changes a schedule from its next due on. Empty
// fields stay; Unset names fields to remove (until, maxRuns, grace).
type ScheduleEditRequest struct {
	Originator string            `json:"originator,omitempty"`
	Name       string            `json:"name,omitempty"`
	Delegate   *ScheduleTemplate `json:"delegate,omitempty"`
	Agent      string            `json:"agent,omitempty"`
	Text       string            `json:"text,omitempty"`
	Every      string            `json:"every,omitempty"`
	Cron       string            `json:"cron,omitempty"`
	At         string            `json:"at,omitempty"`
	Zone       string            `json:"tz,omitempty"`
	Until      string            `json:"until,omitempty"`
	MaxRuns    int               `json:"maxRuns,omitempty"`
	Grace      string            `json:"grace,omitempty"`
	Retain     string            `json:"retain,omitempty"`
	Unset      []string          `json:"unset,omitempty"`
}

// ScheduleQuery lists schedules: the caller's (Originator), or for the
// owner every route's; All adds ended ones.
type ScheduleQuery struct {
	Originator string
	All        bool
}

// ScheduleView is a schedule as the CLI shows it.
type ScheduleView struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
	// EndReason says why an ended schedule ended.
	EndReason string `json:"endReason,omitempty"`
	// Route is the originator its runs and notices go to; "" for none.
	Route string `json:"route,omitempty"`
	// SetBy is who set it: "the owner", or an agent by handle and name.
	SetBy  string `json:"setBy"`
	Target string `json:"target"`
	// TargetText names the target: the template's profile and cwd, a
	// session, or a task.
	TargetText string `json:"targetText"`
	// Delivery says how a run reaches its target (a pull-only session is
	// not woken).
	Delivery string `json:"delivery"`
	Cadence  string `json:"cadence"`
	Zone     string `json:"tz"`
	Start    string `json:"start"`
	Until    string `json:"until,omitempty"`
	MaxRuns  int    `json:"maxRuns,omitempty"`
	// Grace is the fixed grace, "" for the default.
	Grace   string `json:"grace,omitempty"`
	Retain  string `json:"retain,omitempty"`
	NextDue string `json:"nextDue,omitempty"`
	// LastRun is the newest occurrence; InFlight the run that has not
	// settled.
	LastRun    *ScheduleOccurrence `json:"lastRun,omitempty"`
	InFlight   *ScheduleOccurrence `json:"inFlight,omitempty"`
	Runs       int                 `json:"runs"`
	Skips      int                 `json:"skips"`
	ManualRuns int                 `json:"manualRuns,omitempty"`
	// OpenRuns lists the ended runs whose context is still open, with
	// whether each report was accepted: accept and close them.
	OpenRuns []ScheduleOpenRun `json:"openRuns,omitempty"`
	// Routine: a task target with routine semantics.
	Routine bool `json:"routine,omitempty"`
	// Warnings: what the caller should know, from create and edit, and a route
	// stored as a handle.
	Warnings []string `json:"warnings,omitempty"`
	// Occurrences and Events: show only, newest first.
	Occurrences []ScheduleOccurrence `json:"occurrences,omitempty"`
	Events      []ScheduleEvent      `json:"events,omitempty"`
}

// ScheduleOccurrence is one decided due.
type ScheduleOccurrence struct {
	Due       string `json:"due"`
	LastDue   string `json:"lastDue,omitempty"`
	Count     int    `json:"count,omitempty"`
	Outcome   string `json:"outcome"`
	Reason    string `json:"reason,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Run       int    `json:"run,omitempty"`
	Settled   string `json:"settled,omitempty"`
	TaskID    string `json:"taskId,omitempty"`
	MessageID string `json:"messageId,omitempty"`
	AttemptID string `json:"attemptId,omitempty"`
	CreatedAt string `json:"createdAt"`
}

// ScheduleOpenRun is an ended run whose context stays open.
type ScheduleOpenRun struct {
	TaskID    string `json:"taskId"`
	ContextID string `json:"contextId"`
	Accepted  bool   `json:"accepted"`
}

// ScheduleEvent is one recorded fact about a schedule.
type ScheduleEvent struct {
	Kind      string `json:"kind"`
	Detail    string `json:"detail,omitempty"`
	CreatedAt string `json:"createdAt"`
}

// ScheduleList is the schedules a query selects.
type ScheduleList struct {
	Schedules []ScheduleView `json:"schedules"`
}

// ScheduleRef names a schedule (its id or name) for an operation of the
// caller.
type ScheduleRef struct {
	Originator string `json:"originator,omitempty"`
}

// ScheduleRun is the answer of a manual run: the run's occurrence and the
// schedule after it.
type ScheduleRun struct {
	Run      ScheduleOccurrence `json:"run"`
	Schedule ScheduleView       `json:"schedule"`
}

// RemoteSchedule is the refusal of a schedule for another machine.
const RemoteSchedule = "Schedules run on this machine only."

var scheduleMessages = messages{
	invalid:  "The schedule is not valid. Give a name of one line, one target (delegate, agent or task) and one of every, cron or at.",
	notFound: "No schedule of yours has this id or name. cuejack schedule list shows them.",
	conflict: "A schedule of yours has this name. Choose another name, or edit that schedule.",
}

// now is the service's wall clock (SetClock), without a monotonic reading.
func (s *Service) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now().Round(0)
}

// SetClock sets the wall clock that schedule operations read (tests).
func (s *Service) SetClock(now func() time.Time) { s.clock = now }

// scheduleCaller is the route a request acts for: the agent socket's
// originator, or "" for the owner.
func scheduleCaller(role Role, originator string) (string, bool, error) {
	if err := require(role, Agent, "schedule"); err != nil {
		return "", false, err
	}
	if role == Owner && originator == "" {
		return "", true, nil
	}
	if originator == "" {
		return "", false, fail(InvalidArgument, "originator is required")
	}
	return originator, role == Owner, nil
}

// CreateSchedule records a schedule; the target is checked now and the answer
// carries warnings.
func (s *Service) CreateSchedule(ctx context.Context, role Role, in ScheduleRequest) (ScheduleView, error) {
	route, owner, err := scheduleCaller(role, in.Originator)
	if err != nil {
		return ScheduleView{}, err
	}
	if in.Machine != "" {
		return ScheduleView{}, fail(InvalidArgument, RemoteSchedule)
	}
	// A run is resolved later by its route alone (prepareRun), which an
	// executor's work under a connected agent's origin does not carry.
	if _, executor := ctx.Value(executorKey{}).(string); executor && !owner {
		o, err := s.callerOrigin(ctx, role, in.Originator)
		if err != nil {
			return ScheduleView{}, err
		}
		if o.Risky != "" {
			return ScheduleView{}, fail(PermissionDenied, "An executor started by a connected agent cannot make schedules. Its originator can.")
		}
	}
	in.Name = strings.TrimSpace(in.Name)
	if !task.CheckLabel(in.Name) || in.Name == "" {
		return ScheduleView{}, fail(InvalidArgument, "Give the schedule a name: one line of at most 80 characters, without control characters.")
	}
	targets := 0
	for _, set := range []bool{in.Delegate != nil, in.Agent != "", in.Task != ""} {
		if set {
			targets++
		}
	}
	if targets != 1 {
		return ScheduleView{}, fail(InvalidArgument, "Give exactly one target: delegate (a new task for each run), agent (a session) or task (an executor task).")
	}
	if in.Route != "" && role != Owner {
		return ScheduleView{}, fail(InvalidArgument, "route is for the owner. On the agent socket the schedule is yours: give originator only.")
	}
	if role == Owner {
		// The owner sets it; its route is the originator named, if any.
		route, owner = cmp.Or(in.Route, in.Originator), true
	}
	zone, err := schedule.Zone(in.Zone)
	if err != nil {
		return ScheduleView{}, fail(InvalidArgument, err.Error())
	}
	now := s.now()
	cadence, err := parseCadence(in.Every, in.Cron, in.At, zone, now)
	if err != nil {
		return ScheduleView{}, err
	}
	start, until := now, time.Time{}
	if in.Start != "" {
		if start, err = schedule.ParseTime(in.Start, zone); err != nil {
			return ScheduleView{}, fail(InvalidArgument, "start: "+err.Error())
		}
	}
	if in.Until != "" {
		if until, err = schedule.ParseTime(in.Until, zone); err != nil {
			return ScheduleView{}, fail(InvalidArgument, "until: "+err.Error())
		}
		if !until.After(now) {
			return ScheduleView{}, fail(InvalidArgument, "until must be in the future.")
		}
	}
	if in.MaxRuns < 0 {
		return ScheduleView{}, fail(InvalidArgument, "maxRuns must be at least 1.")
	}
	grace, err := parseGrace(in.Grace)
	if err != nil {
		return ScheduleView{}, err
	}
	setBy, err := s.setBy(ctx, route, role == Owner)
	if err != nil {
		return ScheduleView{}, err
	}
	req := task.ScheduleIn{Name: in.Name, Route: route, SetBy: setBy, Text: in.Text, Cadence: cadence, Zone: schedule.ZoneName(zone),
		Start: start, Until: until, MaxRuns: in.MaxRuns, Grace: grace, Retain: in.Retain, Owner: owner, Routine: in.Routine}
	if in.Routine && (in.Task == "" || in.At != "") {
		return ScheduleView{}, fail(InvalidArgument, "routine is for a task target with every or cron: give task, and every or cron.")
	}
	var warnings []string
	switch {
	case in.Delegate != nil:
		if route == "" {
			return ScheduleView{}, fail(InvalidArgument, "A schedule that delegates needs a route: the originator that gets its tasks and notices. Give route.")
		}
		if in.Text != "" {
			return ScheduleView{}, fail(InvalidArgument, "text is for a session or task target. A new task takes its brief from delegate.")
		}
		req.Target, req.KeyOwner, req.Template = task.TargetDelegate, route, templateOf(*in.Delegate)
		probe := task.Schedule{Name: in.Name, KeyOwner: route, Route: route, Template: req.Template, Zone: req.Zone}
		if _, err := s.prepareRun(ctx, probe, now); err != nil {
			return ScheduleView{}, err
		}
	case in.Agent != "":
		if in.Retain != "" {
			return ScheduleView{}, fail(InvalidArgument, "retain is for a schedule that delegates.")
		}
		if err := checkText(in.Text); err != nil {
			return ScheduleView{}, err
		}
		a, err := s.scheduleTarget(ctx, route, in.Agent)
		if err != nil {
			return ScheduleView{}, err
		}
		req.Target, req.Handle = task.TargetAgent, a.Handle
		if a.Kind == task.KindJoined {
			warnings = append(warnings, pullWarning(a))
		}
	default:
		if in.Retain != "" {
			return ScheduleView{}, fail(InvalidArgument, "retain is for a schedule that delegates.")
		}
		if strings.TrimSpace(in.Text) == "" && !in.Routine {
			return ScheduleView{}, fail(InvalidArgument, "Give text: the message each run sends to the task.")
		}
		req.Target, req.TaskID = task.TargetTask, in.Task
	}
	spec, err := schedule.New(cadence, req.Zone, start, until)
	if err != nil {
		return ScheduleView{}, fail(InvalidArgument, err.Error())
	}
	if w := spec.Warning(); w != "" {
		warnings = append(warnings, w)
	}
	sc, err := s.store.CreateSchedule(ctx, req)
	if err != nil {
		return ScheduleView{}, scheduleError(err)
	}
	v := s.scheduleView(ctx, sc, false)
	v.Warnings = append(warnings, v.Warnings...)
	return v, nil
}

func pullWarning(a task.Agent) string {
	return "Session " + agentLabel(a) + " reads messages only when its model calls notices. " +
		"A run does not wake it: the message waits until then, and later dues are skipped while it waits."
}

// parseCadence reads exactly one of every, cron and at; at must be in the
// future.
func parseCadence(every, cron, at string, zone *time.Location, now time.Time) (schedule.Cadence, error) {
	var c schedule.Cadence
	n := 0
	if every != "" {
		d, err := schedule.ParseDuration(every)
		if err != nil {
			return c, fail(InvalidArgument, "every: "+err.Error())
		}
		c.Every, n = d, n+1
	}
	if cron != "" {
		c.Cron, n = cron, n+1
	}
	if at != "" {
		t, err := schedule.ParseTime(at, zone)
		if after, ok := strings.CutPrefix(at, "+"); ok {
			var d time.Duration
			d, err = schedule.ParseDuration(after)
			t = now.Add(d)
		}
		if err != nil {
			return c, fail(InvalidArgument, "at: "+err.Error()+". A time from now is +2h.")
		}
		if !t.After(now) {
			return c, fail(InvalidArgument, "at must be in the future.")
		}
		c.At, n = t, n+1
	}
	if n != 1 {
		return c, fail(InvalidArgument, "Give exactly one of every (30m, 1h, 1d), cron (five fields) and at (a time).")
	}
	return c, nil
}

func parseGrace(text string) (*time.Duration, error) {
	if text == "" {
		return nil, nil
	}
	d, err := schedule.ParseDuration(text)
	if err != nil {
		return nil, fail(InvalidArgument, "grace: "+err.Error())
	}
	return &d, nil
}

// setBy names who sets a schedule: the caller's roster handle, else its
// originator id; "" for the owner.
func (s *Service) setBy(ctx context.Context, originator string, owner bool) (string, error) {
	if owner || originator == "" {
		return "", nil
	}
	mine, err := s.store.AgentsOf(ctx, originator)
	if err != nil {
		return "", translate(err, agentMessages)
	}
	for _, a := range mine {
		if a.State == task.AgentActive {
			return a.Handle, nil
		}
	}
	if len(mine) > 0 {
		return mine[0].Handle, nil
	}
	return originator, nil
}

// scheduleTarget resolves an agent target once, as send resolves to.
func (s *Service) scheduleTarget(ctx context.Context, route, to string) (task.Agent, error) {
	if strings.TrimSpace(to) == "" || len(to) > 256 {
		return task.Agent{}, fail(InvalidArgument, "Give agent: the handle or the name of the session. cuejack agent list shows them.")
	}
	role := Owner
	if route != "" {
		role = Agent
	}
	t, err := s.target(ctx, role, route, to)
	if err != nil {
		return task.Agent{}, err
	}
	if t.remote != nil {
		return task.Agent{}, fail(InvalidArgument, RemoteSchedule)
	}
	a := t.agent
	switch {
	case a.Kind == task.KindExecutor:
		return task.Agent{}, fail(InvalidArgument, "Agent "+agentLabel(a)+" is an executor. To send its task a message on a timer, give task with its task id.")
	case a.State != task.AgentActive:
		return task.Agent{}, fail(Conflict, "Agent "+agentLabel(a)+" ended. cuejack agent list shows the sessions that run.")
	}
	return a, nil
}

func templateOf(t ScheduleTemplate) *task.Template {
	return &task.Template{Profile: t.Profile, Provider: t.Provider, Options: task.Options{Model: t.Model, Effort: t.Effort, Mode: t.Mode, Speed: t.Speed},
		Brief: t.Brief, Title: strings.TrimSpace(t.Title), Cwd: t.Cwd, Worktree: t.Worktree, Base: t.Base, Branch: t.Branch, Name: t.Name,
		KeepSession: t.KeepSession, References: t.ReferenceTaskIDs}
}

// runTitle is a run's title: the template's title, else the schedule's
// name, then the due in the schedule's zone, within the title limit.
func runTitle(sc task.Schedule, due time.Time) string {
	zone, err := schedule.Zone(sc.Zone)
	if err != nil {
		zone = time.UTC
	}
	stamp := " · " + due.In(zone).Format("2006-01-02 15:04")
	name := sc.Name
	if sc.Template != nil && sc.Template.Title != "" {
		name = sc.Template.Title
	}
	for len([]rune(name+stamp)) > task.MaxTitle {
		r := []rune(name)
		name = string(r[:len(r)-1])
	}
	return strings.TrimSpace(name) + stamp
}

// prepareRun resolves a new-task schedule's template into the delegation of a
// run due at due; the ledger sets its key and brief line in the fire's
// transaction.
func (s *Service) prepareRun(ctx context.Context, sc task.Schedule, due time.Time) (*task.Delegate, error) {
	t := sc.Template
	if t == nil {
		return nil, fail(InvalidArgument, "the schedule has no template")
	}
	in := DelegateRequest{Originator: sc.KeyOwner, Profile: t.Profile, Provider: t.Provider, Model: t.Options.Model, Effort: t.Options.Effort,
		Mode: t.Options.Mode, Speed: t.Options.Speed, Brief: t.Brief, Title: runTitle(sc, due), Cwd: t.Cwd, Worktree: t.Worktree, Base: t.Base,
		Branch: t.Branch, Name: t.Name, KeepSession: t.KeepSession, ReferenceTaskIDs: t.References}
	if in.Name != "" && !task.CheckLabel(in.Name) {
		return nil, fail(InvalidArgument, "name is the agent's name: one line of at most 80 characters, without control characters.")
	}
	opts := host.Options{Model: in.Model, Effort: in.Effort, Mode: in.Mode, Speed: in.Speed}
	req := task.Delegate{Originator: in.Originator, Key: "schedule", Profile: in.Profile, Provider: in.Provider, Options: task.Options(opts),
		Brief: in.Brief, Title: in.Title, Cwd: in.Cwd, ReferenceTaskIDs: in.ReferenceTaskIDs, WorktreeOption: in.Worktree, Base: in.Base,
		Branch: in.Branch, Name: in.Name, KeepSession: in.KeepSession}
	plan, err := s.resolveDelegate(ctx, Agent, in, opts, &req)
	if err != nil {
		return nil, err
	}
	if plan != nil {
		if err := s.freeName(ctx, plan, plan.Name); err != nil {
			return nil, err
		}
	}
	return &req, nil
}

func scheduleError(err error) error {
	var refused *task.RunRefused
	switch {
	case errors.As(err, &refused):
		return fail(Conflict, "The run was not started: "+refused.Detail+".")
	case errors.Is(err, task.ErrScheduleEnded):
		return fail(Conflict, "The schedule ended. Create a new one to run it again.")
	case errors.Is(err, task.ErrSummaryPending):
		return fail(Conflict, "The routine ended. Its final summary turn is pending; only delete changes it (and drops the summary).")
	case errors.Is(err, task.ErrHasRoutine):
		return fail(Conflict, "The task has a routine. Edit that schedule, or delete it first.")
	case errors.Is(err, task.ErrNoDue):
		return fail(InvalidArgument, "The cadence has no due after start and before until. Change the cadence, start or until.")
	case errors.Is(err, task.ErrScheduleName):
		return fail(Conflict, scheduleMessages.conflict)
	case errors.Is(err, task.ErrTaskEnded):
		return fail(Conflict, "The task ended. A schedule targets a task that has not ended.")
	case errors.Is(err, task.ErrNotTarget):
		return fail(InvalidArgument, "The target takes no scheduled messages: a peer task or an executor. Give task for an executor task.")
	case errors.Is(err, task.ErrRecipientEnded):
		return fail(Conflict, "The session ended. cuejack agent list shows the sessions that run.")
	case errors.Is(err, task.ErrOtherGrant):
		return fail(NotFound, scheduleMessages.notFound)
	}
	return translate(err, scheduleMessages)
}

// findSchedule finds the caller's schedule by id or name (the owner's: any).
func (s *Service) findSchedule(ctx context.Context, role Role, ref, originator string) (task.Schedule, string, bool, error) {
	route, owner, err := scheduleCaller(role, originator)
	if err != nil {
		return task.Schedule{}, "", false, err
	}
	if strings.TrimSpace(ref) == "" {
		return task.Schedule{}, "", false, fail(InvalidArgument, "Give the schedule's id or name.")
	}
	sc, err := s.store.FindSchedule(ctx, route, ref, owner && originator == "")
	if errors.Is(err, task.ErrConflict) {
		return sc, route, owner, fail(Conflict, "More than one route has a schedule of this name. Give its id: cuejack schedule list shows it.")
	}
	if err != nil {
		return sc, route, owner, scheduleError(err)
	}
	return sc, route, owner && originator == "", nil
}

// Schedules lists the caller's schedules, or for the owner every route's.
func (s *Service) Schedules(ctx context.Context, role Role, q ScheduleQuery) (ScheduleList, error) {
	route, owner, err := scheduleCaller(role, q.Originator)
	if err != nil {
		return ScheduleList{}, err
	}
	_ = s.store.SettleSchedules(ctx)
	list, err := s.store.Schedules(ctx, task.ScheduleFilter{Route: route, Owner: owner && q.Originator == "", Ended: q.All})
	if err != nil {
		return ScheduleList{}, translate(err, scheduleMessages)
	}
	out := ScheduleList{Schedules: make([]ScheduleView, 0, len(list))}
	for _, sc := range list {
		out.Schedules = append(out.Schedules, s.scheduleView(ctx, sc, false))
	}
	return out, nil
}

// ScheduleShow shows one schedule with its newest occurrences and events.
func (s *Service) ScheduleShow(ctx context.Context, role Role, ref string, in ScheduleRef) (ScheduleView, error) {
	sc, _, _, err := s.findSchedule(ctx, role, ref, in.Originator)
	if err != nil {
		return ScheduleView{}, err
	}
	_ = s.store.SettleSchedules(ctx)
	if sc, err = s.store.Schedule(ctx, sc.ID); err != nil {
		return ScheduleView{}, translate(err, scheduleMessages)
	}
	return s.scheduleView(ctx, sc, true), nil
}

// PauseSchedule, ResumeSchedule and DeleteSchedule change a schedule's state.
func (s *Service) PauseSchedule(ctx context.Context, role Role, ref string, in ScheduleRef) (ScheduleView, error) {
	return s.changeSchedule(ctx, role, ref, in, s.store.PauseSchedule)
}

func (s *Service) ResumeSchedule(ctx context.Context, role Role, ref string, in ScheduleRef) (ScheduleView, error) {
	return s.changeSchedule(ctx, role, ref, in, s.store.ResumeSchedule)
}

func (s *Service) DeleteSchedule(ctx context.Context, role Role, ref string, in ScheduleRef) (ScheduleView, error) {
	return s.changeSchedule(ctx, role, ref, in, s.store.DeleteSchedule)
}

func (s *Service) changeSchedule(ctx context.Context, role Role, ref string, in ScheduleRef,
	op func(context.Context, task.ScheduleChange) (task.Schedule, error)) (ScheduleView, error) {
	sc, route, owner, err := s.findSchedule(ctx, role, ref, in.Originator)
	if err != nil {
		return ScheduleView{}, err
	}
	out, err := op(ctx, task.ScheduleChange{ID: sc.ID, Route: route, Owner: owner, At: s.now()})
	if err != nil {
		return ScheduleView{}, scheduleError(err)
	}
	return s.scheduleView(ctx, out, false), nil
}

// EditSchedule changes a schedule from its next due on.
func (s *Service) EditSchedule(ctx context.Context, role Role, ref string, in ScheduleEditRequest) (ScheduleView, error) {
	sc, route, owner, err := s.findSchedule(ctx, role, ref, in.Originator)
	if err != nil {
		return ScheduleView{}, err
	}
	e := task.ScheduleEdit{ScheduleChange: task.ScheduleChange{ID: sc.ID, Route: route, Owner: owner, At: s.now()}}
	zoneName := sc.Zone
	if in.Zone != "" {
		zoneName = in.Zone
	}
	zone, err := schedule.Zone(zoneName)
	if err != nil {
		return ScheduleView{}, fail(InvalidArgument, err.Error())
	}
	if in.Zone != "" {
		z := schedule.ZoneName(zone)
		e.Zone = &z
	}
	var warnings []string
	if in.Name != "" {
		name := strings.TrimSpace(in.Name)
		if !task.CheckLabel(name) || name == "" {
			return ScheduleView{}, fail(InvalidArgument, "The name must be one line of at most 80 characters, without control characters.")
		}
		e.Name = &name
	}
	if sc.Routine && in.At != "" {
		return ScheduleView{}, fail(InvalidArgument, "A routine runs on every or cron.")
	}
	if in.Every != "" || in.Cron != "" || in.At != "" {
		c, err := parseCadence(in.Every, in.Cron, in.At, zone, e.At)
		if err != nil {
			return ScheduleView{}, err
		}
		// A new cadence needs a due after the start, as at creation; until may
		// still end it.
		spec, err := schedule.New(c, schedule.ZoneName(zone), sc.Start, time.Time{})
		if err != nil {
			return ScheduleView{}, fail(InvalidArgument, err.Error())
		}
		if _, ok := spec.First(); !ok {
			return ScheduleView{}, scheduleError(task.ErrNoDue)
		}
		e.Cadence = &c
	}
	if in.Until != "" {
		u, err := schedule.ParseTime(in.Until, zone)
		if err != nil {
			return ScheduleView{}, fail(InvalidArgument, "until: "+err.Error())
		}
		e.Until = &u
	}
	if in.MaxRuns < 0 {
		return ScheduleView{}, fail(InvalidArgument, "maxRuns must be at least 1.")
	}
	if in.MaxRuns > 0 {
		e.MaxRuns = &in.MaxRuns
	}
	if in.Grace != "" {
		if e.Grace, err = parseGrace(in.Grace); err != nil {
			return ScheduleView{}, err
		}
	}
	for _, f := range in.Unset {
		switch f {
		case "until":
			e.ClearUntil = true
		case "maxRuns", "max-runs":
			zero := 0
			e.MaxRuns = &zero
		case "grace":
			e.ClearGrace = true
		default:
			return ScheduleView{}, fail(InvalidArgument, "unset takes until, maxRuns or grace.")
		}
	}
	if in.Text != "" {
		if sc.Target == task.TargetDelegate {
			return ScheduleView{}, fail(InvalidArgument, "text is for a session or task target. A new task takes its brief from delegate.")
		}
		if sc.Target == task.TargetAgent {
			if err := checkText(in.Text); err != nil {
				return ScheduleView{}, err
			}
		}
		e.Text = &in.Text
	}
	if in.Retain != "" {
		e.Retain = &in.Retain
	}
	if in.Agent != "" {
		if sc.Target != task.TargetAgent {
			return ScheduleView{}, fail(InvalidArgument, "agent changes the session of a schedule that sends to a session. Delete this one and create a new one.")
		}
		a, err := s.scheduleTarget(ctx, sc.Route, in.Agent)
		if err != nil {
			return ScheduleView{}, err
		}
		e.Handle = &a.Handle
		if a.Kind == task.KindJoined {
			warnings = append(warnings, pullWarning(a))
		}
	}
	if in.Delegate != nil {
		if sc.Target != task.TargetDelegate {
			return ScheduleView{}, fail(InvalidArgument, "delegate changes the template of a schedule that delegates. Delete this one and create a new one.")
		}
		e.Template = templateOf(*in.Delegate)
		probe := sc
		probe.Template = e.Template
		if _, err := s.prepareRun(ctx, probe, e.At); err != nil {
			return ScheduleView{}, err
		}
	}
	out, err := s.store.EditSchedule(ctx, e)
	if err != nil {
		return ScheduleView{}, scheduleError(err)
	}
	v := s.scheduleView(ctx, out, false)
	if spec, err := out.Spec(); err == nil && spec.Warning() != "" {
		warnings = append(warnings, spec.Warning())
	}
	v.Warnings = append(warnings, v.Warnings...)
	return v, nil
}

// RunSchedule makes a manual run now, under admission but the minimum gap,
// counted in the budget.
func (s *Service) RunSchedule(ctx context.Context, role Role, ref string, in ScheduleRef) (ScheduleRun, error) {
	sc, _, _, err := s.findSchedule(ctx, role, ref, in.Originator)
	if err != nil {
		return ScheduleRun{}, err
	}
	at := s.now()
	f := task.FireIn{ScheduleID: sc.ID, At: at, Manual: true, Revision: sc.Revision}
	if sc.Target == task.TargetDelegate {
		run, err := s.prepareRun(ctx, sc, at)
		if err != nil {
			return ScheduleRun{}, err
		}
		f.Run = run
	}
	out, err := s.store.FireSchedule(ctx, f)
	if err != nil {
		return ScheduleRun{}, scheduleError(err)
	}
	r := ScheduleRun{Schedule: s.scheduleView(ctx, out.Schedule, false)}
	if len(out.Decided) > 0 {
		r.Run = wireOccurrence(out.Decided[len(out.Decided)-1])
	}
	return r, nil
}

// ClaimSchedule moves a schedule to the caller's route (the owner names the
// route with originator), with its pending notices.
func (s *Service) ClaimSchedule(ctx context.Context, role Role, ref string, in ScheduleRef) (ScheduleView, error) {
	if err := require(role, Agent, "schedule claim"); err != nil {
		return ScheduleView{}, err
	}
	if in.Originator == "" {
		return ScheduleView{}, fail(InvalidArgument, "originator is required: the schedule moves to it.")
	}
	// The id is the capability, as a task's for its claim; the owner may
	// also name a schedule.
	sc, err := s.store.Schedule(ctx, ref)
	if errors.Is(err, task.ErrNotFound) && role == Owner {
		if sc, err = s.store.FindSchedule(ctx, "", ref, true); errors.Is(err, task.ErrConflict) {
			return ScheduleView{}, fail(Conflict, "More than one route has a schedule of this name. Give its id: cuejack schedule list shows it.")
		}
	}
	if err != nil {
		return ScheduleView{}, scheduleError(err)
	}
	if sc.Target == task.TargetTask {
		return ScheduleView{}, fail(InvalidArgument, "This schedule sends to task "+sc.TaskID+" and follows that task's claim. Claim the task instead.")
	}
	out, err := s.store.ClaimSchedule(ctx, sc.ID, in.Originator)
	if err != nil {
		return ScheduleView{}, scheduleError(err)
	}
	return s.scheduleView(ctx, out, false), nil
}

func wireOccurrence(o task.Occurrence) ScheduleOccurrence {
	out := ScheduleOccurrence{Due: o.Due, Outcome: o.Outcome, Reason: o.Reason, Detail: o.Detail, Run: o.Run, Settled: o.Settled,
		TaskID: o.TaskID, MessageID: o.MessageID + o.PeerMessageID, AttemptID: o.AttemptID, CreatedAt: o.CreatedAt}
	if o.Count > 1 {
		out.Count, out.LastDue = o.Count, o.LastDue
	}
	if out.Outcome == task.Admitted && out.Settled == "" {
		out.Settled = "in flight"
	}
	return out
}

// scheduleView is a schedule's view; full adds its occurrences and events.
func (s *Service) scheduleView(ctx context.Context, sc task.Schedule, full bool) ScheduleView {
	v := ScheduleView{ID: sc.ID, Name: sc.Name, State: sc.State, EndReason: sc.EndReason, Route: sc.Route, Target: sc.Target,
		Zone: sc.Zone, MaxRuns: sc.MaxRuns, Runs: sc.Runs, Skips: sc.Skips, ManualRuns: sc.ManualRuns, Start: task.Stamp(sc.Start)}
	v.SetBy = delivery.ScheduleSetBy(sc.SetBy, sc.SetByName)
	if w := s.handleRoute(ctx, sc); w != "" {
		v.Warnings = append(v.Warnings, w)
	}
	if spec, err := sc.Spec(); err == nil {
		v.Cadence = spec.Describe()
	}
	if !sc.Until.IsZero() {
		v.Until = task.Stamp(sc.Until)
	}
	if sc.Grace != nil {
		v.Grace = sc.Grace.String()
	}
	if !sc.NextDue.IsZero() && sc.State != task.ScheduleFinalPending {
		v.NextDue = task.Stamp(sc.NextDue)
	}
	switch sc.Target {
	case task.TargetDelegate:
		v.Retain = sc.Retain
		who := sc.Template.Profile
		if who == "" {
			who = "provider " + sc.Template.Provider
		} else {
			who = "profile " + who
		}
		v.TargetText, v.Delivery = "a new task ("+who+", cwd "+sc.Template.Cwd+")", "a new task for each run"
	case task.TargetAgent:
		v.TargetText = "session " + delivery.Label(sc.Handle, sc.HandleName)
		switch {
		case sc.HandleState != task.AgentActive:
			v.Delivery = "the session ended (" + sc.HandleState + "); runs are skipped"
		case sc.HandleKind == task.KindJoined:
			v.Delivery = "pull: the session reads it when its model calls notices; it is not woken"
		default:
			v.Delivery = "push: the message is given to the session when it is idle"
		}
	case task.TargetTask:
		v.TargetText, v.Delivery = "task "+sc.TaskID, "a message to the task (followUp)"
		if sc.Routine {
			v.TargetText, v.Delivery, v.Routine = "routine of task "+sc.TaskID, "a routine run of the task (followUp); the task waits between runs", true
		}
	}
	list, err := s.store.Occurrences(ctx, sc.ID, 20)
	if err == nil && len(list) > 0 {
		last := wireOccurrence(list[0])
		v.LastRun = &last
	}
	// The run in flight is read on its own: the history above is for
	// display, and the run may be older than its newest 20 rows.
	if o, err := s.store.OpenOccurrence(ctx, sc.ID); err == nil && o != nil {
		w := wireOccurrence(*o)
		v.InFlight = &w
	}
	if sc.Target == task.TargetDelegate {
		runs, _ := s.store.OpenRuns(ctx, sc.ID)
		for _, r := range runs {
			v.OpenRuns = append(v.OpenRuns, ScheduleOpenRun{TaskID: r.TaskID, ContextID: r.ContextID, Accepted: r.Accepted})
		}
	}
	if full {
		for _, o := range list {
			v.Occurrences = append(v.Occurrences, wireOccurrence(o))
		}
		if events, err := s.store.ScheduleEvents(ctx, sc.ID, 20); err == nil {
			for _, e := range events {
				v.Events = append(v.Events, ScheduleEvent{Kind: e.Kind, Detail: e.Detail, CreatedAt: e.CreatedAt})
			}
		}
	}
	return v
}

// handleRoute reports a route stored as a roster handle, not as that entry's
// originator.
func (s *Service) handleRoute(ctx context.Context, sc task.Schedule) string {
	if sc.Route == "" {
		return ""
	}
	a, err := s.store.AgentByHandle(ctx, sc.Route)
	if err != nil || a.Originator == sc.Route {
		return ""
	}
	w := "Route " + quote(sc.Route) + " is a handle, not an originator: no session gets the runs or their notices. "
	if a.Originator == "" {
		return w + "To claim it for the originator that must get them, give your user this command: cuejack schedule claim " + sc.ID + " --owner --originator ORIGINATOR"
	}
	return w + "The handle's originator is " + quote(a.Originator) + ". To claim it, give your user this command: cuejack schedule claim " + sc.ID + " --owner --originator " + a.Originator
}

// Clock is the schedule timer's clock: Now reads the wall clock, After waits a
// duration.
type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

// SystemClock is the wall clock without its monotonic reading, and the
// runtime's timers.
type SystemClock struct{}

func (SystemClock) Now() time.Time                         { return time.Now().Round(0) }
func (SystemClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// ScheduleInterval bounds the timer's sleep, so a suspend, a resume or a change
// of the wall clock is seen within it.
const ScheduleInterval = time.Minute

// RunSchedules is the schedule timer. Each evaluation reads the wall clock
// again, so lateness is wall time minus the due.
func (s *Service) RunSchedules(ctx context.Context, clock Clock, log func(error)) {
	wake, stop := s.store.Wake(task.WakeSchedules)
	defer stop()
	for {
		now := clock.Now()
		if err := s.EvaluateSchedules(ctx, now); err != nil && ctx.Err() == nil {
			log(err)
		}
		sleep := ScheduleInterval
		if next, ok, err := s.store.NextDue(ctx); err == nil && ok {
			sleep = min(sleep, max(next.Sub(clock.Now()), time.Second))
		}
		if lead, err := s.prewakeRoutines(ctx, clock.Now()); err != nil && ctx.Err() == nil {
			log(err)
		} else if !lead.IsZero() {
			sleep = min(sleep, max(lead.Sub(clock.Now()), time.Second))
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-clock.After(sleep):
		}
	}
}

// PrewakeLead is how long before a routine's next due its sleeping executor is
// pre-woken.
const PrewakeLead = 10 * time.Second

// prewakeRoutines pre-wakes the sleeping executor of each active routine whose
// next due is less than PrewakeLead after now. It returns the earliest lead
// time still to come, zero for none.
func (s *Service) prewakeRoutines(ctx context.Context, now time.Time) (time.Time, error) {
	if s.sleepers == nil {
		return time.Time{}, nil
	}
	dues, err := s.store.RoutineDues(ctx)
	if err != nil {
		return time.Time{}, err
	}
	var next time.Time
	for _, d := range dues {
		switch lead := d.Due.Add(-PrewakeLead); {
		case now.Before(lead):
			if next.IsZero() || lead.Before(next) {
				next = lead
			}
		case now.Before(d.Due):
			s.prewake(d.ContextID, host.PrewakeRoutine)
		}
	}
	return next, nil
}

// EvaluateSchedules settles the runs in flight, then evaluates each schedule
// due at now. A new-task target's run is prepared first; a schedule changed
// meanwhile is read again.
func (s *Service) EvaluateSchedules(ctx context.Context, now time.Time) error {
	var errs []error
	if err := s.store.SettleSchedules(ctx); err != nil {
		errs = append(errs, err)
	}
	due, err := s.store.DueSchedules(ctx, now)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, sc := range due {
		for try := 0; try < 3; try++ {
			f := task.FireIn{ScheduleID: sc.ID, At: now, Revision: sc.Revision}
			if sc.Target == task.TargetDelegate {
				// The run's title names the due the fire decides: the
				// latest that passed.
				due := sc.NextDue
				if spec, err := sc.Spec(); err == nil {
					due, _, _, _, _ = spec.Passed(sc.NextDue, now)
				}
				run, err := s.prepareRun(ctx, sc, due)
				if err != nil {
					f.PrepareError = errorText(err)
				}
				f.Run = run
			}
			_, err := s.store.FireSchedule(ctx, f)
			if errors.Is(err, task.ErrScheduleStale) || errors.Is(err, task.ErrNameTaken) {
				if sc, err = s.store.Schedule(ctx, sc.ID); err != nil {
					break
				}
				continue
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("schedule %s: %w", sc.ID, err))
			}
			break
		}
	}
	return errors.Join(errs...)
}

// errorText is a service error's message, else the error's text.
func errorText(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Message
	}
	return err.Error()
}
