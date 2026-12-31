package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func init() {
	register(
		command{"task", "delegate", "Start a task (--provider or --profile, --model, --effort, --mode, --speed, --cwd, --brief or --brief-file; or --context; --ref; --key; --name; --base or --no-worktree, or --workspace; or --to an agent and --brief; --members and --finalizer make a swarm; --every or --cron makes it a routine)", taskDelegate},
		command{"task", "message", "Send input to a task that has not ended (--task, --text, --delivery, --key)", taskMessage},
		command{"task", "list", "List open tasks (--state, --waiting; --all; --cursor; --assigned for tasks other agents gave you)", taskList},
		command{"task", "show", "Read one task with its report, attempts and activity (TASK; --activity)", taskShow},
		command{"task", "cancel", "Cancel a task (TASK; --reason)", taskCancel},
		command{"task", "accept", "Accept a task's report (TASK; --close also closes its context)", taskAccept},
		command{"inbox", "list", "Read pending notices; reading never acknowledges (--wait)", inboxList},
		command{"inbox", "ack", "Acknowledge notices (--notice, repeatable)", inboxAck},
		command{"inbox", "digest", "Read one pushed digest by its id as typed data; reading changes nothing (DIGEST)", inboxDigest},
	)
}

func taskDelegate(ctx context.Context, e *env, args []string) error {
	f := e.flags("task delegate", agentOnly)
	to := f.String("to", "", "give the task to this live agent session (a handle or a name) instead of an executor")
	profile := f.String("profile", "", "profile name")
	provider := f.String("provider", "", "provider to run the task, from cuejack provider list; a call names a provider or a profile")
	model := f.String("model", "", "model, within the owner's allowed values")
	effort := f.String("effort", "", "reasoning effort (thought level), within the owner's allowed values")
	mode := f.String("mode", "", "session mode, within the owner's allowed values")
	speed := f.String("speed", "", "speed tier, from the provider's tiers for the model (default normal)")
	cwd := f.String("cwd", "", "absolute working directory")
	brief := f.String("brief", "", "task brief")
	briefFile := f.String("brief-file", "", "read the brief from this file")
	title := f.String("title", "", "short title for the task, shown by cuejack status (default: --name, else the brief's first line)")
	contextID := f.String("context", "", "continue in this context's executor session")
	key := f.String("key", "", "request key; without one, the same request within 10 minutes returns the original")
	var refs, attach list
	f.Var(&refs, "ref", "referenced task id (repeatable)")
	f.Var(&attach, "file", "absolute path of a file to attach to the brief (repeatable; at most 8, 8 MiB each, 16 MiB in all)")
	base := f.String("base", "", "branch or commit a new context's worktree starts from (default: the repository's default base, else cwd's current branch)")
	branch := f.String("branch", "", "git branch a new context's new worktree creates (default: cuejack/ and the workspace name)")
	defaultBase := f.Bool("default-base", false, "make --base the default base of cwd's repository for later new worktrees")
	noWorktree := f.Bool("no-worktree", false, "run a new context in cwd itself; by default it gets a git worktree of cwd's repository, or works in cwd outside git")
	name := f.String("name", "", "the agent's (task's) name, in any language; it also names a workspace this call creates")
	workspace := f.String("workspace", "", "run a new context in this existing workspace (an id, name or display name; see cuejack workspace)")
	start := f.String("start", "", "now (default), or workspaceIdle: start once no executor turn runs in the task's workspace")
	var keepSession optBool
	f.Var(&keepSession, "keep-session", "keep a new context's harness session when the context closes; --keep-session=false deletes it (default: the profile's choice, else the owner's setting)")
	every := f.String("every", "", "make the task a routine: the brief is its first run, then Cuejack sends it a run every duration (30m, 1h, 1d; at least 5m); it ends with task_done")
	cron := f.String("cron", "", `make the task a routine that runs at the times of a five-field cron expression in --tz: "0 9 * * 1-5"`)
	tz := f.String("tz", "", "with --every or --cron: IANA time zone of --cron and of --until without an offset (default: this computer's zone)")
	until := f.String("until", "", "with --every or --cron: admit no run at or after this time; then one summary turn asks for task_done")
	maxRuns := f.Int("max-runs", 0, "with --every or --cron: end after this many runs, the first one included")
	grace := f.String("grace", "", "with --every or --cron: how late a missed run may still start (default: half the gap to the next run, at most 12h)")
	var members, finalizer optString
	f.Var(&members, "members", `a swarm: several executors on one task, as a JSON list of members, each with name, role, count, provider or profile, `+
		`model, effort, mode and speed: '[{"name":"a","provider":"codex"},{"name":"b","profile":"claude-impl","count":2}]'; `+
		"without --workspace, --base or --branch they work in --cwd itself")
	f.Var(&finalizer, "finalizer", "with --members: the member whose report is the swarm's result (default: the first)")
	if err := f.parse(args); err != nil {
		return err
	}
	var routine *service.RoutineRequest
	switch {
	case *every != "" || *cron != "":
		routine = &service.RoutineRequest{Every: *every, Cron: *cron, Zone: *tz, Until: *until, MaxRuns: *maxRuns, Grace: *grace}
	case *tz != "" || *until != "" || *maxRuns != 0 || *grace != "":
		return fmt.Errorf("--tz, --until, --max-runs and --grace go with --every or --cron")
	}
	if *briefFile != "" {
		if *brief != "" {
			return fmt.Errorf("--brief and --brief-file are exclusive")
		}
		b, err := os.ReadFile(*briefFile)
		if err != nil {
			return err
		}
		*brief = string(b)
	}
	if err := need(*brief, "brief"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	tokens, err := c.UploadFiles(ctx, attach)
	if err != nil {
		return err
	}
	in := service.DelegateRequest{Files: tokens, Originator: f.originator, Key: *key, Profile: *profile, Provider: *provider, Model: *model,
		Effort: *effort, Mode: *mode, Speed: *speed, Brief: *brief, Title: *title, Cwd: *cwd,
		ContextID: *contextID, ReferenceTaskIDs: refs, Base: *base, Branch: *branch, DefaultBase: *defaultBase, Name: *name, Workspace: *workspace, To: *to, Start: *start,
		KeepSession: keepSession.v, Routine: routine}
	if *noWorktree {
		in.Worktree = new(bool)
	}
	// Only an omitted flag takes its default: a given one is never empty.
	switch {
	case members.set && strings.TrimSpace(members.v) == "":
		return fmt.Errorf("--members is empty: give a JSON list of members, or omit it")
	case finalizer.set && finalizer.v == "":
		return fmt.Errorf("--finalizer is empty: name a member, or omit it for the first")
	case finalizer.set && !members.set:
		return fmt.Errorf("--finalizer goes with --members")
	case members.set:
		if err := json.Unmarshal([]byte(members.v), &in.Members); err != nil {
			return fmt.Errorf("--members: %w", err)
		}
		if finalizer.set {
			in.Finalizer = service.Of(finalizer.v)
		}
	}
	t, err := c.Delegate(ctx, in)
	if err != nil {
		return recoverable(e, err, *key, "task")
	}
	return f.print(t, func(w io.Writer) {
		fmt.Fprintf(w, "task %s  context %s  %s  key %s\n", t.ID, t.ContextID, state(t), t.Key)
		if wt := t.Workspace; wt != nil {
			switch {
			case wt.Kind == task.DirectoryKind:
				on := ""
				if wt.Branch != "" {
					on = " on branch " + oneSafeLine(wt.Branch)
				}
				fmt.Fprintf(w, "workspace %s  %s  directory%s%s\n", workspaceName(*wt), wt.Path, on, directoryWhy(wt.DirectoryWhy))
			default:
				fmt.Fprintf(w, "workspace %s  %s  branch %s from %s (%s)%s\n", workspaceName(*wt), wt.Path, wt.Branch, wt.Base, shortCommit(wt.BaseCommit),
					baseSource(wt.BaseSource))
			}
		}
		if o := service.OptionsLine(t.Options); o != "" {
			fmt.Fprintf(w, "options %s\n", o)
		}
		if t.Limit != "" {
			fmt.Fprintf(w, "limit %s\n", oneSafeLine(t.Limit))
		}
		referenceCuts(w, t)
		if r := t.Routine; r != nil {
			fmt.Fprintf(w, "routine %s\n", routineLine(*r))
		}
		for _, m := range t.Members {
			fmt.Fprintf(w, "member %s\n", memberLine(m))
		}
		deduplicated(w, t.Deduplicated, "task")
	})
}

// memberLine is one member of a swarm: its name, the finalizer mark, its
// handle and provider; the owner's line also names its task and state.
func memberLine(m service.SwarmMember) string {
	line := oneSafeLine(m.Name)
	if m.Finalizer {
		line += " (finalizer)"
	}
	line += "  " + m.Handle
	if m.Provider != "" {
		line += "  " + m.Provider
	}
	if m.TaskID != "" {
		line += "  task " + m.TaskID + "  " + m.State
	}
	if m.Role != "" {
		line += "  " + oneSafeLine(m.Role)
	}
	return line
}

// referenceCuts prints the delegate answer's reference lines and, after a
// cut, what to do; nothing when there are none.
func referenceCuts(w io.Writer, t service.Task) {
	for _, l := range service.ReferenceLines(t) {
		fmt.Fprintf(w, "references %s\n", l)
	}
	if len(t.ReferenceCuts) > 0 {
		fmt.Fprintln(w, "To give the executor more of a cut report, send that part with cuejack task message.")
	}
	if l := service.NewerTaskLine(t, "with --ref %s"); l != "" {
		fmt.Fprintln(w, l+".")
	}
}

func taskMessage(ctx context.Context, e *env, args []string) error {
	f := e.flags("task message", agentOnly)
	id := f.String("task", "", "task id")
	text := f.String("text", "", "message text")
	deliveryMode := f.String("delivery", "", "steer (default: into the running turn, else queued), queue (the next turn), interrupt (end the running turn, then run the message) or reject")
	key := f.String("key", "", "request key; without one, the same request within 10 minutes returns the original")
	var attach list
	f.Var(&attach, "file", "absolute path of a file to attach (repeatable; at most 8, 8 MiB each, 16 MiB in all)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := errors.Join(need(*id, "task"), need(*text, "text")); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	tokens, err := c.UploadFiles(ctx, attach)
	if err != nil {
		return err
	}
	m, err := c.Message(ctx, *id, service.MessageRequest{Originator: f.originator, Key: *key, Text: *text, Delivery: *deliveryMode, Files: tokens})
	if err != nil {
		return recoverable(e, err, *key, "message")
	}
	return f.print(m, func(w io.Writer) {
		fmt.Fprintf(w, "message %s  task %s  %s  key %s\n", m.ID, m.TaskID, m.State, m.Key)
		if m.Delivery != "" {
			delivery := m.Delivery
			if m.Steer != "" {
				delivery += " (" + m.Steer + ")"
			}
			fmt.Fprintf(w, "delivery %s: %s\n", delivery, oneSafeLine(m.DeliveryNote))
		}
		deduplicated(w, m.Deduplicated, "message")
	})
}

// recoverable explains how to repeat a delegate or message whose outcome may
// be unknown without creating a second one.
func recoverable(e *env, err error, key, what string) error {
	var se *service.Error
	switch {
	case errors.As(err, &se) && se.Code != service.Unavailable && se.Code != service.Internal:
	case key != "":
		fmt.Fprintf(e.stderr, "cuejack: the outcome may be unknown; re-run the same command with --key %s to recover it without a second %s\n", key, what)
	default:
		fmt.Fprintf(e.stderr, "cuejack: the outcome may be unknown; re-run the same command within 10 minutes to recover it without a second %s\n", what)
	}
	return err
}

func deduplicated(w io.Writer, dedup bool, what string) {
	if dedup {
		fmt.Fprintf(w, "(the same request without a key was recorded in the last 10 minutes; this is that %s, not a new one)\n", what)
	}
}

func taskList(ctx context.Context, e *env, args []string) error {
	f := e.flags("task list", agentOrOwner)
	st := f.String("state", "", "A2A state: submitted, working, input-required, completed, failed, canceled, rejected")
	waiting := f.String("waiting", "", "input-required reason: approval, no-report, owner-resolution")
	all := f.Bool("all", false, "include accepted, canceled and other closed tasks; lists newest first")
	assigned := f.Bool("assigned", false, "list the tasks other agents assigned to your session")
	cursor := f.String("cursor", "", "continue from a previous page's next cursor")
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	page, err := c.Tasks(ctx, service.TasksQuery{Originator: f.originator, State: *st, Reason: *waiting, All: *all, Cursor: *cursor, Assigned: *assigned})
	if err != nil {
		return err
	}
	return f.print(page, func(w io.Writer) {
		if len(page.Tasks) == 0 {
			fmt.Fprintln(w, "no tasks")
			return
		}
		tw := table(w, "TASK", "CONTEXT", "PROFILE", "STATE", "SUMMARY")
		for _, t := range page.Tasks {
			row(tw, t.ID, t.ContextID, runs(t), state(t), summary(t))
		}
		tw.Flush()
		more(w, page.NextCursor)
	})
}

func taskShow(ctx context.Context, e *env, args []string) error {
	f := e.flags("task show", agentOrOwner)
	id := f.idFlag("task", "task id")
	activity := f.Int("activity", 0, "activity lines (default 20, at most 200)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "task"); err != nil {
		return err
	}
	if *activity < 0 {
		return fmt.Errorf("--activity must be nonnegative")
	}
	c := f.client()
	defer c.Close()
	d, err := c.Task(ctx, *id, service.TaskQuery{Originator: f.originator, Activity: *activity, Prewake: true})
	if err != nil {
		return err
	}
	return f.print(d, func(w io.Writer) { showTask(w, d) })
}

func taskCancel(ctx context.Context, e *env, args []string) error {
	f := e.flags("task cancel", agentOrOwner)
	id := f.idFlag("task", "task id")
	reason := f.String("reason", "", "why, for the record (optional)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "task"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	t, err := c.Cancel(ctx, *id, service.CancelRequest{Originator: f.originator, Reason: *reason})
	if err != nil {
		return err
	}
	return f.print(t, func(w io.Writer) {
		if t.State == task.Canceled {
			fmt.Fprintf(w, "task %s canceled\n", t.ID)
		} else {
			fmt.Fprintf(w, "task %s: cancel requested; it ends once the executor's turn stops (%s)\n", t.ID, state(t))
		}
	})
}

func taskAccept(ctx context.Context, e *env, args []string) error {
	f := e.flags("task accept", agentOrOwner)
	id := f.idFlag("task", "task id")
	closing := f.Bool("close", false, "then close the task's context if no task in it is open or waits, also for a task accepted before or one that ended without a report; "+
		"when no open context uses its worktree, the cleanup removes the worktree with its ignored files; uncommitted files keep it, and unmerged commits stay on their branch")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "task"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	if *closing {
		return acceptClose(ctx, f, c, *id)
	}
	t, err := c.Accept(ctx, *id, service.OriginatorRequest{Originator: f.originator})
	if err != nil {
		return err
	}
	return f.print(t, func(w io.Writer) { fmt.Fprintf(w, "task %s: report accepted\n", t.ID) })
}

// acceptClose is task accept --close: the accept and the close of the
// task's context, as the MCP accept does them.
func acceptClose(ctx context.Context, f *flags, c *local.Client, id string) error {
	out, err := c.AcceptTasks(ctx, service.AcceptRequest{Originator: f.originator, TaskIDs: []string{id}, Close: true})
	if err != nil {
		return err
	}
	a := out.Tasks[0]
	if a.Error != nil && len(out.Contexts) == 0 {
		return a.Error
	}
	if err := f.print(out, func(w io.Writer) { printAcceptances(w, out) }); err != nil {
		return err
	}
	closed := slices.ContainsFunc(out.Contexts, func(x service.ContextClose) bool { return x.Error == nil && x.Context.Closed })
	if a.Error != nil && !closed {
		return a.Error
	}
	return nil
}

// printAcceptances prints each task's line, then each context's close.
func printAcceptances(w io.Writer, out service.Acceptances) {
	for _, a := range out.Tasks {
		switch {
		case a.Error != nil:
			fmt.Fprintf(w, "task %s: %s\n", a.TaskID, oneSafeLine(a.Error.Error()))
		case a.Outcome == service.AlreadyAccepted:
			fmt.Fprintf(w, "task %s: report accepted before\n", a.TaskID)
		default:
			fmt.Fprintf(w, "task %s: report accepted\n", a.TaskID)
		}
	}
	for _, x := range out.Contexts {
		switch {
		case x.Error != nil:
			fmt.Fprintf(w, "context %s: %s\n", x.Context.ID, oneSafeLine(x.Error.Error()))
		case len(x.OpenTaskIDs) > 0:
			fmt.Fprintf(w, "context %s stays open: open tasks %s; settle them, then accept or cancel again\n", x.Context.ID, strings.Join(x.OpenTaskIDs, ", "))
		default:
			closedContext(w, x.Context)
		}
	}
}

func inboxList(ctx context.Context, e *env, args []string) error {
	f := e.flags("inbox list", agentOnly)
	wait := f.Duration("wait", 0, "wait up to this long for the first notice (at most 1m)")
	if err := f.parse(args); err != nil {
		return err
	}
	if *wait < 0 || *wait > service.MaxNoticeWait {
		return fmt.Errorf("--wait must be between 0s and 1m")
	}
	c := f.client()
	defer c.Close()
	n, err := c.Notices(ctx, service.NoticesRequest{Originator: f.originator}, *wait)
	if err != nil {
		return err
	}
	return f.print(n, func(w io.Writer) {
		if len(n.Notices) == 0 {
			fmt.Fprintln(w, "no pending notices")
			return
		}
		tw := table(w, "NOTICE", "TASK", "KIND", "OUTCOME", "SUMMARY")
		for _, x := range n.Notices {
			row(tw, x.ID, x.TaskID, x.Kind, x.Outcome, noticeSummary(x))
		}
		tw.Flush()
	})
}

// inboxDigest reads one digest by the id that ends its pushed text,
// on the owner socket.
func inboxDigest(ctx context.Context, e *env, args []string) error {
	f := e.flags("inbox digest", ownerOnly)
	id := f.idFlag("digest", "digest id (dgt_...), the last line of a pushed digest")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "digest"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	d, err := c.Digest(ctx, *id)
	if err != nil {
		return err
	}
	return f.print(d, func(w io.Writer) {
		fmt.Fprintf(w, "digest %s (%s) for %s, %s\n", d.DigestID, d.Phase, cmp.Or(d.OriginatorHandle, d.Originator), d.CreatedAt)
		if d.Omitted > 0 {
			fmt.Fprintf(w, "%d older notice(s) left out by the size bound; the newest follow\n", d.Omitted)
		}
		tw := table(w, "NOTICE", "TASK", "KIND", "EVIDENCE", "OUTCOME", "SUMMARY")
		for _, x := range d.Items {
			row(tw, x.Notice.ID, x.Notice.TaskID, x.Notice.Kind, x.Evidence, x.Notice.Outcome, noticeSummary(x.Notice))
		}
		tw.Flush()
	})
}

// noticeSummary is a notice's one line in inbox list. A peer message
// names how to reply: an executor sender takes a task message (or a
// delegate to its context when its task ended); its full text is in --json.
func noticeSummary(x service.Notice) string {
	m := x.Message
	if x.Kind == task.NoticeSchedule {
		return "schedule " + x.ScheduleName + ": " + firstLine(x.Detail)
	}
	if m == nil {
		if x.Kind == task.NoticeDropped {
			return firstLine(x.Detail)
		}
		return firstLine(x.Summary)
	}
	md := m.Metadata
	if sc := md.Schedule; sc != nil {
		summary := "from schedule " + sc.Name + " (set by " + sc.SetBy + "): "
		for _, p := range m.Parts {
			summary += firstLine(p.Text)
		}
		return summary
	}
	if x.Kind == task.NoticeUndeliverable {
		if x.MessageEnd == task.MessageNotDelivered {
			// Held for another machine and never sent.
			return "message " + m.MessageID + " to " + md.To + " was not sent: " + md.Note
		}
		if md.Note != "" {
			// Its pairing ended.
			return "message " + m.MessageID + " to " + md.To + " was not acknowledged: " + md.Note
		}
		return "message " + m.MessageID + " to " + md.To + " was not acknowledged before the session ended; it may have been read"
	}
	summary := "from " + md.From + ": "
	switch {
	case md.FromTask != "":
		summary = "from executor " + md.From + " of task " + md.FromTask + " (reply with task message): "
	case md.Reply != nil && md.Reply.Tool == "delegate" && md.Reply.Arguments.ContextID == "":
		summary = "from executor " + md.From + ", its context is closed (reply with task delegate --ref " + strings.Join(md.Reply.Arguments.ReferenceTaskIDs, " --ref ") + "): "
	case md.FromContext != "":
		summary = "from executor " + md.From + ", its task ended (reply with task delegate --context " + md.FromContext + "): "
	}
	files := 0
	for _, p := range m.Parts {
		summary += firstLine(p.Text)
		if p.File != nil {
			files++
		}
	}
	if files > 0 {
		summary += fmt.Sprintf(" (%d files; --json has them)", files)
	}
	return summary
}

// showFiles is an item's files as rows: name, type and size, then its
// copy's path or why it was removed.
func showFiles(tw io.Writer, label string, l *service.FileList) {
	if l == nil {
		return
	}
	if l.Note != "" {
		row(tw, label, l.Note)
		label = ""
	}
	for _, f := range l.Items {
		line := f.Name + ", " + f.Type + ", " + task.FileSize(f.Size)
		switch {
		case f.Path != "":
			line += ": " + f.Path
		case f.Removed != "":
			line += ": removed (" + f.Removed + ")"
		}
		row(tw, label, oneSafeLine(line))
		label = ""
	}
}

func inboxAck(ctx context.Context, e *env, args []string) error {
	f := e.flags("inbox ack", agentOnly)
	var ids list
	f.Var(&ids, "notice", "notice id (repeatable)")
	if err := f.parse(args); err != nil {
		return err
	}
	if len(ids) == 0 {
		return fmt.Errorf("--notice is required")
	}
	c := f.client()
	defer c.Close()
	out, err := c.Ack(ctx, service.AckRequest{Originator: f.originator, IDs: ids})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) { fmt.Fprintf(w, "acknowledged %d\n", out["acknowledged"]) })
}

// state is a task's A2A state with its waiting reason and cancel request.
func state(t service.Task) string {
	s := t.State
	if t.Reason != "" {
		s += "/" + t.Reason
	}
	if t.Refused {
		s += " (provider refused the turn)"
	}
	if t.CancelRequested {
		s += " (cancel requested)"
	}
	if t.State == task.Canceled && t.CancelBasis != "" {
		s += " (" + strings.ReplaceAll(t.CancelBasis, "-", " ") + ")"
	}
	if t.HighPermission {
		s += " " + highPermission
	}
	return s
}

// highPermission marks a task or agent whose session runs in a mode that
// skips the owner's approvals.
const highPermission = "[HIGH-PERMISSION]"

func summary(t service.Task) string {
	if t.Report == nil {
		return firstLine(t.Brief)
	}
	return lateReport(t) + t.Report.Outcome + ": " + firstLine(t.Report.Summary)
}

// lateReport labels the report of a canceled task: it arrived after the
// task ended (a peer's report after a close), so it is secondary
// and changes nothing.
func lateReport(t service.Task) string {
	if t.State == task.Canceled {
		return "late report: "
	}
	return ""
}

// firstLine is s's first line, cut to 80 characters for a table column (a
// title may have 160).
func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(s); len(r) > 80 {
		return string(r[:79]) + "…"
	}
	return s
}

// runs names what runs a task: its profile, or its provider without one.
func runs(t service.Task) string {
	if t.Profile == "" && t.Provider != "" {
		return "provider " + t.Provider
	}
	return t.Profile
}

// showOptions prints what the task's call requested, what its latest turn
// ran with, and its context's settings now: resolved, sources and
// effective; effective values come only from the session's reports
// (service.TaskOptions).
func showOptions(tw io.Writer, o service.TaskOptions) {
	row(tw, "requested", settings(o.Requested))
	if r := o.Ran; r != nil {
		ran := settings(r.Effective)
		if len(r.Unverified) > 0 {
			ran += " (unverified: " + strings.Join(r.Unverified, ", ") + ")"
		}
		row(tw, "ran", ran)
	}
	if c := o.Context; c != nil {
		if c.Resolved != nil {
			row(tw, "resolved", settings(c.Resolved))
		}
		var sources []string
		for _, k := range []string{"mode", "model", "effort", "speed"} {
			if src := c.Sources[k]; src != "" {
				sources = append(sources, k+" "+src)
			}
		}
		if len(sources) > 0 {
			row(tw, "sources", strings.Join(sources, ", "))
		}
		switch c.Status {
		case service.OptionsApplied:
			row(tw, "context", settings(c.Effective))
		case service.OptionsFailed:
			row(tw, "context", settings(c.Effective)+" (failed)")
			row(tw, "", host.OneLine(c.Error, 400))
		default:
			row(tw, "context", c.Status)
		}
		if len(c.Unverified) > 0 {
			row(tw, "unverified", strings.Join(c.Unverified, ", "))
		}
		if len(c.Unmet) > 0 {
			row(tw, "unmet", strings.Join(c.Unmet, ", "))
		}
		for _, fx := range c.SideEffects {
			row(tw, "side effect", fx)
		}
	}
	if o.HighPermission {
		row(tw, "permission", highPermission+" the mode skips your approvals")
	}
}

// afterIdle is one plain line on activity after an idle turn end.
func afterIdle(a service.AfterIdle) string {
	lines := "1 activity line"
	if a.Count != 1 {
		lines = fmt.Sprintf("%d activity lines", a.Count)
	}
	return lines + " arrived after the turn ended, the latest at " + a.LatestAt
}

// harnessSession says what the context does, or did, with its executor's
// harness session at close.
func harnessSession(h service.HarnessSession) string {
	switch h.Outcome() {
	case task.CleanupDeleted:
		if h.Detail != "" {
			// What the delete left, such as harness files.
			return host.OneLine("deleted at close: "+h.Detail, 400)
		}
		return "deleted at close"
	case task.CleanupKept:
		return host.OneLine("kept: "+h.Detail, 400)
	}
	if h.Cleanup == task.CleanupPending {
		// A recorded state that is still pending.
		return "pending: the delete runs in the background"
	}
	if h.Keep != nil && *h.Keep {
		return "kept when the context closes"
	}
	return "deleted when the context closes"
}

// taskCutLine is what the task view says of a task read that a paired
// machine cut to fit its answer.
const taskCutLine = "This view is not complete: the task's machine cut text to fit its answer. The whole text is on that machine."

func showTask(w io.Writer, d service.TaskDetail) {
	tw := table(w)
	row(tw, "task", d.ID)
	row(tw, "context", d.ContextID)
	row(tw, "profile", runs(d.Task))
	if o := d.Options; o != nil {
		showOptions(tw, *o)
	}
	row(tw, "cwd", d.Cwd)
	row(tw, "state", state(d.Task))
	showFiles(tw, "brief files", d.BriefFiles)
	for _, m := range d.Members {
		row(tw, "member", memberLine(m))
	}
	if d.Cut {
		// A paired machine's answer that left text out says so.
		row(tw, "cut", taskCutLine)
	}
	if d.Waiting != "" {
		row(tw, "waiting", d.Waiting)
	}
	if r := d.Routine; r != nil {
		row(tw, "routine", routineLine(*r))
		if r.LastRun != nil {
			row(tw, "", "last: "+occurrenceLine(*r.LastRun))
		}
	}
	if d.ReasonDetail != "" {
		row(tw, "", d.ReasonDetail)
	}
	if a := d.ActivityAfterIdle; a != nil {
		row(tw, "after idle", afterIdle(*a))
	}
	if h := d.HostUnreachable; h != nil {
		row(tw, "host", host.OneLine("unreachable since "+h.Since+": "+h.Reason, 400))
	}
	if h := d.HarnessSession; h != nil {
		row(tw, "harness", harnessSession(*h))
	}
	if p := d.LatestPlan; p != nil {
		label := "plan"
		if task.Terminal(d.State) {
			label = "last reported plan"
		}
		switch {
		case p.Unavailable && p.Total == 0:
			row(tw, label, "Unavailable: "+host.OneLine(p.Diagnostic, 160))
		case p.Total == 0:
			row(tw, label, "No steps.")
		default:
			row(tw, label, fmt.Sprintf("%d/%d steps completed; %d in progress", p.Completed, p.Total, p.InProgress))
			if p.Unavailable {
				row(tw, "", "Unavailable: "+host.OneLine(p.Diagnostic, 160))
			}
		}
		for _, e := range p.Entries {
			text := fmt.Sprintf("%s [%s]: %s", e.Status, e.Priority, host.OneLine(e.Content, 1200))
			if e.TextCut > 0 {
				text += fmt.Sprintf(" (%d bytes cut)", e.TextCut)
			}
			row(tw, "", text)
		}
		if p.Omitted > 0 {
			row(tw, "", fmt.Sprintf("%d entries omitted", p.Omitted))
		}
	}
	row(tw, "generation", fmt.Sprint(d.Generation))
	if len(d.ReferenceTaskIDs) > 0 {
		row(tw, "references", strings.Join(d.ReferenceTaskIDs, ", "))
	}
	row(tw, "brief", firstLine(d.Brief))
	if wt := d.Workspace; wt != nil {
		row(tw, "workspace", wt.Name+"  "+wt.Path+" ("+wt.State+")")
		row(tw, "branch", wt.Branch+" from "+wt.Base+" "+shortCommit(wt.BaseCommit))
		if wt.Detail != "" {
			row(tw, "", wt.Detail)
		}
		if wt.Setup != "" {
			row(tw, "setup", oneSafeLine(wt.Setup))
		}
	}
	if a := d.Adjustment; a != nil {
		showAdjustment(tw, *a)
	}
	if r := d.Report; r != nil {
		if d.State == task.Canceled {
			row(tw, "late report", "it arrived after the task was canceled; it does not change the task")
		}
		showReport(tw, r)
	}
	if u := d.Usage; u != nil {
		for i, line := range taskUsageLines(*u) {
			name := ""
			if i == 0 {
				name = "usage"
			}
			row(tw, name, line)
		}
	}
	tw.Flush()
	if len(d.Attempts) > 0 {
		fmt.Fprintln(w, "\nattempts")
		tw = table(w)
		for _, a := range d.Attempts {
			detail := []string{a.Phase}
			for _, s := range []string{a.StopReason, a.Error, a.Resolution, a.ResolutionBasis} {
				if s != "" {
					detail = append(detail, s)
				}
			}
			if a.Idle {
				detail = append(detail, "idle")
			}
			if a.ResolutionRefused != "" {
				detail = append(detail, "resolution refused: "+a.ResolutionRefused)
			}
			// The task's report is the governing attempt's; it shows once, above.
			if r := a.Report; r != nil || (d.Report != nil && d.Report.AttemptID == a.ID) {
				if r == nil {
					r = d.Report
				}
				detail = append(detail, "report "+r.Outcome)
			}
			row(tw, "  "+a.ID, fmt.Sprintf("gen %d", a.Generation), strings.Join(detail, ", "))
		}
		tw.Flush()
	}
	if len(d.Messages) > 0 {
		fmt.Fprintln(w, "\nmessages")
		tw = table(w)
		for _, m := range d.Messages {
			// The delivery in effect, with a steer's state: steer/steered.
			delivery := m.Delivery
			if m.Steer != "" {
				delivery += "/" + m.Steer
			}
			row(tw, "  "+m.ID, m.State, delivery, firstLine(m.Text))
		}
		tw.Flush()
	}
	if len(d.Sends) > 0 {
		// The executor's sends, newest last; the daemon made each
		// text one line.
		if n := d.SendCount - len(d.Sends); n > 0 {
			fmt.Fprintf(w, "\nsends (the last %d of %d)\n", len(d.Sends), d.SendCount)
		} else {
			fmt.Fprintln(w, "\nsends")
		}
		tw = table(w)
		for _, v := range d.Sends {
			row(tw, "  "+v.At, host.OneLine(sendTarget(v), 80), v.AttemptID, v.State, host.OneLine(v.Text, host.LineLimit))
		}
		tw.Flush()
	}
	if len(d.Activity) > 0 {
		fmt.Fprintln(w, "\nactivity")
		for _, a := range d.Activity {
			fmt.Fprintln(w, "  "+a)
		}
	}
}

func shortCommit(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

// showAdjustment prints the settings in effect, those the last applied
// adjustment changed besides its request, and the state of the
// context's next-turn adjustment.
func showAdjustment(tw io.Writer, a service.Adjustment) {
	in := settings(a.Effective)
	if len(a.Unverified) > 0 {
		in += " (unverified: " + strings.Join(a.Unverified, ", ") + ")"
	}
	row(tw, "settings", in)
	for i, e := range a.SideEffects {
		name := ""
		if i == 0 {
			name = "side effects"
		}
		row(tw, name, e)
	}
	switch {
	case a.Revision == 0:
	case a.Blocking:
		row(tw, "adjustment", fmt.Sprintf("revision %d failed: %s", a.Revision, a.Error))
		row(tw, "", "new turns wait until session adjust replaces it")
	case a.Applied < a.Revision:
		row(tw, "adjustment", fmt.Sprintf("revision %d pending: applied before the next turn", a.Revision))
	default:
		row(tw, "adjustment", fmt.Sprintf("revision %d applied", a.Revision))
	}
}

func showReport(tw io.Writer, r *service.Report) {
	row(tw, "outcome", r.Outcome)
	row(tw, "summary", r.Summary)
	if r.Branch != "" {
		row(tw, "branch", r.Branch)
	}
	if r.AcceptedAt != "" {
		row(tw, "accepted", r.AcceptedAt)
	}
	for _, l := range []struct {
		name   string
		values []string
	}{{"commits", r.Commits}, {"checks", r.Checks}, {"questions", r.Questions}} {
		for i, v := range l.values {
			name := ""
			if i == 0 {
				name = l.name
			}
			row(tw, name, v)
		}
	}
	if r.Late {
		row(tw, "late", "reported after its turn ended")
	}
	showFiles(tw, "files", r.Files)
}

// directoryWhy says why a new workspace is a directory, not a worktree,
// when the result says it.
func directoryWhy(why string) string {
	if why == "" {
		return ""
	}
	return ", not a worktree: " + why
}

// baseSource says where a new worktree's base came from, when the result
// says it.
func baseSource(source string) string {
	if source == "" {
		return ""
	}
	return ", base: " + source
}
