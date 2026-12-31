package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

func init() {
	register(
		command{"schedule", "create", "Start a task or send a message on a timer (NAME; a message to your session, or --delegate with task flags, --agent or --task [--routine]; --every, --cron or --at; --text, --tz, --start, --until, --max-runs, --grace, --retain)", scheduleCreate},
		command{"schedule", "list", "List schedules: target, cadence, state, next and last run, skips, unaccepted runs (--all adds ended ones)", scheduleList},
		command{"schedule", "show", "Read one schedule with its recent runs, skips and events (NAME or ID)", scheduleShow},
		command{"schedule", "edit", "Change a schedule from its next due on (NAME; the create flags; --unset until|maxRuns|grace)", scheduleEdit},
		command{"schedule", "pause", "Stop a schedule's runs until resume (NAME)", scheduleChange("pause")},
		command{"schedule", "resume", "Run a paused schedule again from its next due; the dues it passed are one missed record (NAME)", scheduleChange("resume")},
		command{"schedule", "delete", "End a schedule; runs that started go on, and its records stay (NAME)", scheduleChange("delete")},
		command{"schedule", "run", "Run a schedule once now, if no run of it is in flight; it counts in --max-runs (NAME)", scheduleRun},
		command{"schedule", "claim", "Take over a schedule: its later runs and notices go to you, or to --originator (ID; the owner also by name, with --owner)", scheduleChange("claim")},
	)
}

// scheduleFlags are the fields of schedule create and edit.
type scheduleFlags struct {
	delegate, noWorktree, routine                                           *bool
	agent, taskID, text, textFile                                           *string
	every, cron, at, tz, start, until, grace, retain, route, machine, title *string
	profile, provider, model, effort, mode, speed, cwd, brief, briefFile    *string
	base                                                                    *string
	maxRuns                                                                 *int
	keepSession                                                             optBool
	refs, unset                                                             list
}

func addScheduleFlags(f *flags, edit bool) *scheduleFlags {
	p := &scheduleFlags{
		delegate:   f.Bool("delegate", false, "each run is a new task from the task flags (--profile or --provider, --cwd, --brief or --brief-file, ...)"),
		agent:      f.String("agent", "", "each run sends --text to this session: a handle, or a name resolved once now (cuejack agent list); create without a target takes the session of this shell"),
		text:       f.String("text", "", "the message of each run, to --agent or --task"),
		textFile:   f.String("text-file", "", "read --text from this file"),
		every:      f.String("every", "", "run every duration from the start: 30m, 1h, 1d (at least 5m)"),
		cron:       f.String("cron", "", `run at the times of a five-field cron expression in --tz: "0 9 * * 1-5" (values, ranges, steps, lists)`),
		at:         f.String("at", "", "run once: from now (+30m, +2h, +1d), at 2026-10-27T09:00 in --tz, or at an RFC 3339 time with an offset"),
		tz:         f.String("tz", "", "IANA time zone of --cron and of times without an offset (default: this computer's zone)"),
		until:      f.String("until", "", "admit no run at or after this time"),
		maxRuns:    f.Int("max-runs", 0, "end after this many runs, manual runs included"),
		grace:      f.String("grace", "", "how late a missed due may still run (default: half the gap to the next due, at most 12h; 12h for --at)"),
		retain:     f.String("retain", "", "with --delegate: untilAccepted (default: a run's context stays until you accept and close it) or closeOnEnd"),
		profile:    f.String("profile", "", "with --delegate: profile name"),
		provider:   f.String("provider", "", "with --delegate: provider, from cuejack provider list"),
		model:      f.String("model", "", "with --delegate: model"),
		effort:     f.String("effort", "", "with --delegate: reasoning effort"),
		mode:       f.String("mode", "", "with --delegate: session mode"),
		speed:      f.String("speed", "", "with --delegate: speed tier"),
		cwd:        f.String("cwd", "", "with --delegate: absolute working directory"),
		brief:      f.String("brief", "", "with --delegate: the brief of each run"),
		briefFile:  f.String("brief-file", "", "with --delegate: read the brief from this file"),
		title:      f.String("title", "", "with --delegate: the runs' title (default: the schedule's name); the due follows it"),
		base:       f.String("base", "", "with --delegate: branch or commit each run's worktree starts from"),
		noWorktree: f.Bool("no-worktree", false, "with --delegate: run in cwd itself, not a new worktree per run"),
	}
	f.Var(&p.keepSession, "keep-session", "with --delegate: keep each run's harness session when its context closes")
	f.Var(&p.refs, "ref", "with --delegate: referenced task id (repeatable)")
	if edit {
		f.Var(&p.unset, "unset", "remove a field: until, maxRuns or grace (repeatable)")
		return p
	}
	p.taskID = f.String("task", "", "each run sends --text to this executor task as a followUp message")
	p.routine = f.Bool("routine", false, "with --task: make the task a routine; each run asks for one check, the task waits between runs, and it ends with task_done (--text is optional)")
	p.start = f.String("start", "", "when the cadence starts (default now); the first due is the first cadence time after it")
	p.route = f.String("route", "", "owner only: the originator that gets the runs and the notices (needed with --delegate)")
	p.machine = f.String("machine", "", "not supported: schedules run on this machine only")
	return p
}

func (p *scheduleFlags) template() (*service.ScheduleTemplate, error) {
	brief := *p.brief
	if *p.briefFile != "" {
		if brief != "" {
			return nil, fmt.Errorf("--brief and --brief-file are exclusive")
		}
		b, err := os.ReadFile(*p.briefFile)
		if err != nil {
			return nil, err
		}
		brief = string(b)
	}
	t := &service.ScheduleTemplate{Profile: *p.profile, Provider: *p.provider, Model: *p.model, Effort: *p.effort, Mode: *p.mode, Speed: *p.speed,
		Brief: brief, Title: *p.title, Cwd: *p.cwd, Base: *p.base, KeepSession: p.keepSession.v, ReferenceTaskIDs: p.refs}
	if *p.noWorktree {
		t.Worktree = new(bool)
	}
	return t, nil
}

// taskFlagsGiven reports whether any task flag was given, which only
// --delegate takes.
func (p *scheduleFlags) taskFlagsGiven() bool {
	for _, v := range []*string{p.profile, p.provider, p.model, p.effort, p.mode, p.speed, p.cwd, p.brief, p.briefFile, p.title, p.base} {
		if *v != "" {
			return true
		}
	}
	return *p.noWorktree || p.keepSession.v != nil || len(p.refs) > 0
}

func (p *scheduleFlags) messageText() (string, error) {
	if *p.textFile == "" {
		return *p.text, nil
	}
	if *p.text != "" {
		return "", fmt.Errorf("--text and --text-file are exclusive")
	}
	b, err := os.ReadFile(*p.textFile)
	return string(b), err
}

func scheduleCreate(ctx context.Context, e *env, args []string) error {
	f := e.flags("schedule create", agentOrOwner)
	name := f.idFlag("name", "the schedule's name, unique among yours")
	p := addScheduleFlags(f, false)
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*name, "name"); err != nil {
		return err
	}
	if *p.machine != "" {
		return fmt.Errorf("%s", service.RemoteSchedule)
	}
	text, err := p.messageText()
	if err != nil {
		return err
	}
	in := service.ScheduleRequest{Route: *p.route, Name: *name, Agent: *p.agent, Task: *p.taskID, Text: text,
		Every: *p.every, Cron: *p.cron, At: *p.at, Zone: *p.tz, Start: *p.start, Until: *p.until, MaxRuns: *p.maxRuns, Grace: *p.grace, Retain: *p.retain,
		Routine: *p.routine}
	switch {
	case *p.delegate:
		if in.Delegate, err = p.template(); err != nil {
			return err
		}
	case p.taskFlagsGiven():
		return fmt.Errorf("the task flags (--profile, --cwd, --brief, ...) go with --delegate")
	}
	return scheduleCall(ctx, f, func(c *local.Client, session string) (service.ScheduleView, error) {
		in.Originator = f.originator
		if !f.given("agent") && !f.given("task") && !f.given("delegate") {
			in.Agent = session
		}
		return c.CreateSchedule(ctx, in)
	}, scheduleSummary)
}

func scheduleEdit(ctx context.Context, e *env, args []string) error {
	f := e.flags("schedule edit", agentOrOwner)
	ref := f.idFlag("name", "the schedule's name or id")
	rename := f.String("rename", "", "a new name")
	p := addScheduleFlags(f, true)
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*ref, "name"); err != nil {
		return err
	}
	text, err := p.messageText()
	if err != nil {
		return err
	}
	in := service.ScheduleEditRequest{Name: *rename, Agent: *p.agent, Text: text, Every: *p.every, Cron: *p.cron, At: *p.at,
		Zone: *p.tz, Until: *p.until, MaxRuns: *p.maxRuns, Grace: *p.grace, Retain: *p.retain, Unset: p.unset}
	switch {
	case *p.delegate:
		if in.Delegate, err = p.template(); err != nil {
			return err
		}
	case p.taskFlagsGiven():
		return fmt.Errorf("the task flags (--profile, --cwd, --brief, ...) go with --delegate, which replaces the whole template")
	}
	return scheduleCall(ctx, f, func(c *local.Client, _ string) (service.ScheduleView, error) {
		in.Originator = f.originator
		return c.EditSchedule(ctx, *ref, in)
	}, scheduleSummary)
}

func scheduleList(ctx context.Context, e *env, args []string) error {
	f := e.flags("schedule list", agentOrOwner)
	all := f.Bool("all", false, "also list ended schedules")
	if err := f.parse(args); err != nil {
		return err
	}
	return scheduleCall(ctx, f, func(c *local.Client, _ string) (service.ScheduleList, error) {
		return c.Schedules(ctx, service.ScheduleQuery{Originator: f.originator, All: *all})
	}, func(w io.Writer, list service.ScheduleList) {
		if len(list.Schedules) == 0 {
			fmt.Fprintln(w, "no schedules; create one with cuejack schedule create NAME")
			return
		}
		tw := table(w, "NAME", "ID", "TARGET", "CADENCE", "STATE", "ROUTE", "NEXT", "LAST", "RUNS", "SKIPS", "OPEN RUNS")
		for _, v := range list.Schedules {
			row(tw, oneSafeLine(v.Name), v.ID, oneSafeLine(v.TargetText), v.Cadence, scheduleState(v), cmp.Or(v.Route, "-"), when(v.NextDue),
				lastRun(v.LastRun), strconv.Itoa(v.Runs), strconv.Itoa(v.Skips), openRuns(v.OpenRuns, ","))
		}
		tw.Flush()
		for _, v := range list.Schedules {
			for _, warning := range v.Warnings {
				fmt.Fprintf(w, "warning: %s: %s\n", oneSafeLine(v.Name), oneSafeLine(warning))
			}
		}
	})
}

func scheduleShow(ctx context.Context, e *env, args []string) error {
	f := e.flags("schedule show", agentOrOwner)
	ref := f.idFlag("name", "the schedule's name or id")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*ref, "name"); err != nil {
		return err
	}
	return scheduleCall(ctx, f, func(c *local.Client, _ string) (service.ScheduleView, error) {
		return c.Schedule(ctx, *ref, f.originator)
	}, func(w io.Writer, v service.ScheduleView) {
		scheduleSummary(w, v)
		if len(v.Occurrences) > 0 {
			fmt.Fprintln(w, "runs and skips, newest first:")
			for _, o := range v.Occurrences {
				fmt.Fprintf(w, "  %s\n", occurrenceLine(o))
			}
		}
		if len(v.Events) > 0 {
			fmt.Fprintln(w, "events, newest first:")
			for _, ev := range v.Events {
				fmt.Fprintf(w, "  %s %s %s\n", when(ev.CreatedAt), ev.Kind, oneSafeLine(ev.Detail))
			}
		}
	})
}

func scheduleChange(verb string) func(context.Context, *env, []string) error {
	return func(ctx context.Context, e *env, args []string) error {
		f := e.flags("schedule "+verb, agentOrOwner)
		usage := "the schedule's name or id"
		if verb == "claim" {
			usage = "the schedule's id (the owner, with --owner: also its name)"
		}
		ref := f.idFlag("name", usage)
		if err := f.parse(args); err != nil {
			return err
		}
		if err := need(*ref, "name"); err != nil {
			return err
		}
		return scheduleCall(ctx, f, func(c *local.Client, _ string) (service.ScheduleView, error) {
			if verb == "claim" && f.originator == "" {
				return service.ScheduleView{}, fmt.Errorf("--originator is required: the schedule moves to it")
			}
			return c.ChangeSchedule(ctx, verb, *ref, f.originator)
		}, scheduleSummary)
	}
}

func scheduleRun(ctx context.Context, e *env, args []string) error {
	f := e.flags("schedule run", agentOrOwner)
	ref := f.idFlag("name", "the schedule's name or id")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*ref, "name"); err != nil {
		return err
	}
	return scheduleCall(ctx, f, func(c *local.Client, _ string) (service.ScheduleRun, error) {
		return c.RunSchedule(ctx, *ref, f.originator)
	}, func(w io.Writer, r service.ScheduleRun) {
		fmt.Fprintf(w, "run %d: %s\n", r.Run.Run, occurrenceLine(r.Run))
		scheduleSummary(w, r.Schedule)
	})
}

// scheduleCall does a verb's request, after the verb's own checks. With neither
// --originator nor --owner it acts for the session of this shell, whose handle
// call gets. The answer's text and a refusal end with whom it acted for.
func scheduleCall[T any](ctx context.Context, f *flags, call func(c *local.Client, session string) (T, error), text func(io.Writer, T)) error {
	if f.given("originator") && f.originator == "" {
		return errors.New("--originator is empty")
	}
	var who service.Caller
	session := ""
	if f.originator == "" && !f.given("owner") {
		var err error
		if session, err = shellSession(f.e.plugins); err != nil {
			return err
		}
	}
	if session != "" {
		agent := local.NewClient(f.e.dir, service.Agent)
		defer agent.Close()
		var err error
		if who, err = agent.Caller(ctx, session); err != nil {
			return err
		}
	}
	acting := "acting as originator " + f.originator
	switch {
	case who.Originator != "":
		f.originator, f.e.originator, f.owner = who.Originator, who.Originator, false
		acting = "acting as session " + strings.TrimSpace(cmp.Or(who.Handle, who.Originator)+" "+who.Name)
	case f.originator != "" && f.owner:
		acting = "acting as the owner"
	case f.owner:
		acting = "acting as the owner, on every originator's schedules"
		if session != "" {
			acting += "; Cuejack does not know the session of this shell, " + session
		}
	}
	acting = oneSafeLine(acting)
	c := f.client()
	defer c.Close()
	v, err := call(c, who.Handle)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, acting)
	}
	return f.print(v, func(w io.Writer) {
		text(w, v)
		fmt.Fprintln(w, acting)
	})
}

// shellSession is the key of the session whose shell this is, "" for none.
func shellSession(plugins *harness.Registry) (string, error) {
	if os.Getenv(harness.EnvRole) == harness.RoleExecutor {
		return "", errors.New("this shell is in an executor session of Cuejack, which has no schedules of its own; ask your originator to make one")
	}
	keys := plugins.ShellSessions(os.Getenv)
	if len(keys) > 1 {
		return "", errors.New(oneSafeLine("this shell names more than one session: " + strings.Join(keys, ", ") + "; give --originator with the id of yours, or --owner"))
	}
	return strings.Join(keys, ""), nil
}

// scheduleSummary is a schedule's view as text.
func scheduleSummary(w io.Writer, v service.ScheduleView) {
	fmt.Fprintf(w, "schedule %s  %s  %s\n", oneSafeLine(v.Name), v.ID, scheduleState(v))
	fmt.Fprintf(w, "target %s; %s\n", oneSafeLine(v.TargetText), v.Delivery)
	fmt.Fprintf(w, "cadence %s; set by %s; route %s\n", v.Cadence, oneSafeLine(v.SetBy), cmp.Or(v.Route, "none"))
	limits := []string{}
	if v.Until != "" {
		limits = append(limits, "until "+when(v.Until))
	}
	if v.MaxRuns > 0 {
		limits = append(limits, fmt.Sprintf("at most %d runs", v.MaxRuns))
	}
	if v.Grace != "" {
		limits = append(limits, "grace "+v.Grace)
	}
	if v.Retain != "" {
		limits = append(limits, "retain "+v.Retain)
	}
	if len(limits) > 0 {
		fmt.Fprintf(w, "%s\n", strings.Join(limits, "; "))
	}
	fmt.Fprintf(w, "next %s; runs %d (manual %d); skips %d\n", when(v.NextDue), v.Runs, v.ManualRuns, v.Skips)
	if v.LastRun != nil {
		fmt.Fprintf(w, "last %s\n", occurrenceLine(*v.LastRun))
	}
	if v.InFlight != nil {
		fmt.Fprintf(w, "in flight %s\n", occurrenceLine(*v.InFlight))
	}
	if len(v.OpenRuns) > 0 {
		fmt.Fprintf(w, "open runs (accept and close them): %s\n", openRuns(v.OpenRuns, " "))
	}
	for _, warning := range v.Warnings {
		fmt.Fprintf(w, "warning: %s\n", oneSafeLine(warning))
	}
}

// openRuns names the ended runs whose context is open, marking the
// accepted ones, which only need closing.
func openRuns(runs []service.ScheduleOpenRun, sep string) string {
	var out []string
	for _, r := range runs {
		if r.Accepted {
			out = append(out, r.TaskID+" (accepted)")
		} else {
			out = append(out, r.TaskID)
		}
	}
	return strings.Join(out, sep)
}

// routineLine is a task's routine in one line: its schedule, cadence,
// state, next run and runs.
func routineLine(r service.RoutineView) string {
	line := fmt.Sprintf("'%s' (%s)  %s  %s", oneSafeLine(r.Name), r.ScheduleID, r.Cadence, r.State)
	if r.EndReason != "" {
		line += " (" + r.EndReason + ")"
	}
	if r.NextRun != "" {
		line += "  next run " + when(r.NextRun)
	}
	runs := strconv.Itoa(r.Runs)
	if r.MaxRuns > 0 {
		runs += " of " + strconv.Itoa(r.MaxRuns)
	}
	line += "  runs " + runs
	if r.Until != "" {
		line += "  until " + when(r.Until)
	}
	return line
}

func scheduleState(v service.ScheduleView) string {
	if v.EndReason != "" {
		return v.State + " (" + v.EndReason + ")"
	}
	return v.State
}

func lastRun(o *service.ScheduleOccurrence) string {
	if o == nil {
		return "-"
	}
	if o.Outcome == "admitted" {
		return when(o.Due) + " run " + strconv.Itoa(o.Run)
	}
	return when(o.Due) + " " + o.Reason
}

func occurrenceLine(o service.ScheduleOccurrence) string {
	due := when(o.Due)
	if o.Count > 1 {
		due = fmt.Sprintf("%s to %s (%d dues)", due, when(o.LastDue), o.Count)
	}
	if o.Outcome == "admitted" {
		what := cmp.Or(o.TaskID, o.MessageID)
		return fmt.Sprintf("%s run %d %s %s", due, o.Run, what, o.Settled)
	}
	line := due + " skipped " + o.Reason
	if o.Detail != "" {
		line += ": " + oneSafeLine(o.Detail)
	}
	return line
}

// when is a ledger time in this computer's zone; a manual run's due as it
// is; "-" for none.
func when(stamp string) string {
	if stamp == "" {
		return "-"
	}
	t, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return stamp
	}
	return t.Local().Format("2006-01-02 15:04 MST")
}
