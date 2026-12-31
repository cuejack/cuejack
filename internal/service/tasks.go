package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// KeylessWindow is how long a delegate or message sent without a key is
// matched against an identical earlier one, so a client that lost the reply
// and repeats the call gets the original back instead of new work.
const KeylessWindow = 10 * time.Minute

// Delegate records a task for an executor session. Without contextId it
// opens a new context (and executor session) from a provider or a profile,
// with the call's options on top, and records the resolved configuration;
// with one it continues that context, whose configuration and cwd it
// inherits. Retry and rework after a
// terminal task are new tasks in the same context with referenceTaskIds.
// Without a key, an identical request of the originator within KeylessWindow
// returns the original task, marked deduplicated; a new key is new work.
func (s *Service) Delegate(ctx context.Context, role Role, in DelegateRequest) (answer Task, retErr error) {
	// Continuing or referencing work can accept reports in the delegation's
	// transaction, including peer work and exact repeats. Cleanup follows
	// only a successful call and uses the caller's typed identity.
	defer func() {
		if retErr == nil && (in.ContextID != "" || len(in.ReferenceTaskIDs) > 0) {
			s.withdrawIfSettled(ctx, in.Originator)
		}
	}()
	if err := require(role, Agent, "delegate"); err != nil {
		return Task{}, err
	}
	if in.Originator == "" {
		return Task{}, fail(InvalidArgument, "originator is required: notices for the task go to it")
	}
	// A revoked grant's chain, or an unknown executor session, starts nothing.
	if _, err := s.callerOrigin(ctx, role, in.Originator); err != nil {
		return Task{}, err
	}
	if in.Members.Set || in.Finalizer.Set {
		return s.delegateSwarm(ctx, role, in)
	}
	// Fields that go only with a new context of this machine: each one given
	// with what excludes it is named.
	var causes []task.Cause
	newOnly := func(field string, others ...string) {
		value, ok := in.given(field)
		if !ok {
			return
		}
		for _, o := range others {
			if in.gives(o) {
				causes = append(causes, task.Cause{Field: field, Rule: task.RuleNotWith, Given: value, With: o})
			}
		}
	}
	newOnly("branch", "contextId", "workspace", "to", "machine", "worktree false")
	newOnly("defaultBase", "contextId", "workspace", "to", "machine", "worktree false")
	newOnly("keepSession", "contextId", "to", "machine")
	newOnly("routine", "to", "machine")
	if len(causes) > 0 {
		return Task{}, refused(causes)
	}
	if in.DefaultBase && in.Base == "" {
		return Task{}, fail(InvalidArgument, "defaultBase needs base: the branch or commit to make the repository's default. "+
			"Only the owner clears a default; give your user this command: cuejack admin repo-bases --clear PATH")
	}
	if in.Machine != "" {
		return s.delegateRemote(ctx, role, in)
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title != "" && !task.CheckTitle(in.Title) {
		return Task{}, badTitle(in.Title)
	}
	opts := host.Options{Model: in.Model, Effort: in.Effort, Mode: in.Mode, Speed: in.Speed}
	var recent time.Duration
	key := in.Key // as the caller gave it: "" is keyless
	if in.Key == "" {
		in.Key, recent = task.NewKey(), KeylessWindow
	}
	switch in.Start {
	case "", task.StartNow, task.StartWorkspaceIdle:
	default:
		return Task{}, fail(InvalidArgument, "start is now or workspaceIdle.")
	}
	req := task.Delegate{Originator: in.Originator, Key: in.Key, Recent: recent, Profile: in.Profile, Provider: in.Provider,
		Options: task.Options(opts), Brief: in.Brief, Title: in.Title, Cwd: in.Cwd, ContextID: in.ContextID, ReferenceTaskIDs: in.ReferenceTaskIDs,
		WorktreeOption: in.Worktree, Base: in.Base, Branch: in.Branch, DefaultBase: in.DefaultBase, Name: in.Name, Workspace: in.Workspace, Owner: role == Owner, Start: in.Start,
		Receipt: in.receipt, KeepSession: in.KeepSession}
	fs, release, err := s.requestFiles(in.Files, in.linked)
	if err != nil {
		return Task{}, err
	}
	defer release()
	req.Files = fs
	if in.Routine != nil {
		// Only the routine as written goes into the lookup: a retry finds its
		// task whatever the clock says now.
		given, err := routineGiven(*in.Routine)
		if err != nil {
			return Task{}, err
		}
		req.Routine = &task.RoutineIn{Given: given}
	}
	// A retry finds its task first, compared as requested: it returns the
	// original even after the owner changed or removed its profile. Only a
	// new request is resolved.
	if in.To != "" {
		req.To = in.To
		if err := checkPeerDelegate(in); err != nil {
			return Task{}, err
		}
	}
	// A machine's request is judged by its receipt alone, in the transaction of
	// its effect, never by this repeat.
	if in.receipt == nil {
		switch out, outcome, err := s.store.Existing(ctx, req); {
		case err == nil:
			return s.delegateAnswer(ctx, in.Originator, wireTask(out, role), outcome, nil), nil
		case !errors.Is(err, task.ErrNotFound):
			return Task{}, translate(err, delegateMessages)
		}
	}
	if in.Routine != nil {
		// A new routine is resolved at now and checked for a due.
		r, err := s.routineIn(ctx, role, in)
		if err != nil {
			return Task{}, err
		}
		req.Routine = r
	}
	// name is the agent's name, checked only for new work: a retry from before,
	// when it named a workspace, finds its task above.
	if in.Name != "" && !task.CheckLabel(in.Name) {
		return Task{}, fail(InvalidArgument, "name is the agent's name: one line of at most 80 characters, without control characters.")
	}
	if in.To != "" && in.ContextID == "" {
		// A task to another machine's session is found by its forward, before
		// to resolves.
		if f, ok, err := s.peerForward(ctx, in, key, fs); err != nil || ok {
			if err != nil {
				return Task{}, err
			}
			if err := remotePeerArgs(in, s.machineName(ctx, f.PairingID)); err != nil {
				return Task{}, err
			}
			return s.delegateOutcome(ctx, f, callPeer, true, nil)
		}
	}
	if in.To != "" {
		return s.delegatePeer(ctx, role, in, req, "", key)
	}
	if in.ContextID != "" {
		// Follow-up work in a peer context goes to the same peer.
		c, err := s.store.Context(ctx, in.ContextID)
		if err == nil && c.Kind == task.ContextPeer && c.Originator == in.Originator {
			if err := checkPeerDelegate(in); err != nil {
				return Task{}, err
			}
			return s.delegatePeer(ctx, role, in, req, c.Assignee, key)
		}
		if errors.Is(err, task.ErrNotFound) {
			if p, err := s.store.RemoteContext(ctx, in.Originator, in.ContextID); err == nil {
				return Task{}, fail(InvalidArgument, "Context "+in.ContextID+" is on machine "+s.machineName(ctx, p)+
					". delegate does not continue it. While its task runs, use send with its task id; after that, delegate new work with machine.")
			}
		}
		if err == nil && c.Originator == in.Originator {
			if in.Start == task.StartWorkspaceIdle && c.Workspace == nil {
				return Task{}, fail(InvalidArgument, "The context has no workspace, so start workspaceIdle does not apply. Omit start.")
			}
			if req.Targets, err = s.continuedTargets(ctx, c, opts); err != nil {
				return Task{}, err
			}
			// A continuation runs in the mode it names, else the context's.
			o, err := s.contextOrigin(ctx, c.ID)
			if err != nil {
				return Task{}, err
			}
			if p, ok := s.contextProfile(c); ok {
				mode := opts.Mode
				if mode == "" {
					mode = contextMode(c, p)
				}
				if err := admitMode(o, p.HighPermission(mode)); err != nil {
					return Task{}, err
				}
			}
		}
	} else if in.Start == task.StartWorkspaceIdle && in.Workspace == "" {
		return Task{}, fail(InvalidArgument, "start workspaceIdle needs an existing workspace: give workspace, or contextId of a context that has one.")
	}
	plan, err := s.resolveDelegate(ctx, role, in, opts, &req)
	if err != nil {
		return Task{}, err
	}
	var out task.Task
	var outcome task.DelegateOutcome
	// A new workspace takes the first free name from its stem; when another
	// delegation took it meanwhile, the next one.
	stem := ""
	if plan != nil {
		stem = plan.Name
	}
	for try := 0; ; try++ {
		if plan != nil {
			if err := s.freeName(ctx, plan, stem); err != nil {
				return Task{}, err
			}
		}
		out, outcome, err = s.store.Delegate(ctx, req)
		if !errors.Is(err, task.ErrNameTaken) || try == 3 {
			break
		}
	}
	if err != nil {
		return wireTask(out, role), translate(err, delegateMessages)
	}
	if in.receipt != nil {
		// A machine's request reads only the task id: its receipt is the
		// answer, so no local answer is built.
		return Task{ID: out.ID}, nil
	}
	return s.delegateAnswer(ctx, in.Originator, wireTask(out, role), outcome, plan), nil
}

// delegateAnswer completes a local delegate's answer from what the store did,
// the one place that tells a new task from a repeat, for the early lookup and
// for the transaction alike. deduplicated is the keyless match alone
// (KeylessWindow). plan is the workspace it made, nil for none; who is the
// caller.
func (s *Service) delegateAnswer(ctx context.Context, who string, w Task, outcome task.DelegateOutcome, plan *task.WorkspacePlan) Task {
	if s.answerBuilt != nil {
		s.answerBuilt()
	}
	w.Deduplicated = outcome == task.DelegateFoundRecent
	if outcome.Repeat() {
		w.ReferenceCutsNotRepeated = len(w.ReferenceTaskIDs) > 0
		return s.sharedWith(ctx, w)
	}
	w.Limit = s.limitWarning(ctx, w.ContextID)
	if plan != nil && w.Workspace != nil {
		w.Workspace.BaseSource, w.Workspace.DirectoryWhy = plan.BaseSource, plan.DirectoryWhy
		// A directory workspace in a git checkout shows the branch checked out
		// there now.
		if plan.Kind == task.DirectoryKind {
			w.Workspace.Branch, _, _ = worktree.DirectoryHead(ctx, plan.Directory)
		}
	}
	w.ReferenceCuts, w.ReferencesWaiting = s.referenceCuts(ctx, w)
	w = s.sharedWith(ctx, w)
	if plan != nil {
		// One more workspace: say when idle ones pile up. A failed or late
		// read says nothing.
		read, cancel := context.WithTimeout(ctx, idleWait)
		defer cancel()
		if n, err := s.store.CountIdleWorkspaces(read, who); err == nil && n >= idleLeast {
			w.IdleWorkspaces = n
		}
	}
	return w
}

// referenceCuts names the referenced reports of t that its brief turn will not
// carry whole (executor.ReferenceCuts), and the referenced tasks that have no
// report yet but may still report. A read failure leaves both out, as
// sharedWith does.
func (s *Service) referenceCuts(ctx context.Context, t Task) (cuts []ReferenceCut, waiting []string) {
	if len(t.ReferenceTaskIDs) == 0 {
		return nil, nil
	}
	refs, err := s.store.References(ctx, t.ID)
	if err != nil {
		return nil, nil
	}
	for _, c := range executor.ReferenceCuts(refs) {
		cuts = append(cuts, ReferenceCut{TaskID: c.TaskID, Bytes: c.Bytes, Sent: c.Sent})
	}
	for _, r := range refs {
		if !r.Unavailable && r.Result == nil && !task.Terminal(r.State) {
			waiting = append(waiting, r.TaskID)
		}
	}
	return cuts, waiting
}

// resolveDelegate resolves a delegation's configuration and workspace into req
// (Delegate's stages after the retry lookup): a new context's snapshot and
// roster repository, the workspace plan it creates or the workspace it joins. A
// schedule's run resolves its template the same way.
func (s *Service) resolveDelegate(ctx context.Context, role Role, in DelegateRequest, opts host.Options, req *task.Delegate) (*task.WorkspacePlan, error) {
	// Stage 1: the owner's policy. A new context resolves its configuration now
	// (provider defaults < profile < call options; the mode always set: call <
	// profile < owner setting < Cuejack default), refuses a model the
	// provider's catalog does not offer, and records the snapshot; its session
	// checks the options against what the adapter offers before the first work
	// prompt (stage 2).
	var snapshot *task.Snapshot
	var root string
	if in.ContextID == "" {
		settings, err := s.store.Settings(ctx)
		if err != nil {
			return nil, translate(err, messages{})
		}
		o, err := s.callerOrigin(ctx, role, in.Originator)
		if err != nil {
			return nil, err
		}
		// An origin that allows no high-permission mode gets the plugin's
		// limited default for a mode the call did not name; a named high mode
		// is refused.
		p, err := s.cfg().ResolveLimited(s.plugins, in.Profile, in.Provider, opts, settings.DefaultModes, admitMode(o, true) != nil)
		if err != nil {
			return nil, fail(InvalidArgument, err.Error())
		}
		if err := admitMode(o, p.HighPermission(p.Mode)); err != nil {
			return nil, err
		}
		req.Origin = recorded(o)
		config, err := json.Marshal(p)
		if err != nil {
			return nil, translate(err, messages{})
		}
		// The harness session's fate is chosen now: call > profile > owner
		// setting.
		keep := settings.KeepExecutorSessions
		for _, v := range []*bool{p.KeepSession, in.KeepSession} {
			if v != nil {
				keep = *v
			}
		}
		snapshot, root = &task.Snapshot{Provider: p.Provider, Config: config, KeepSession: keep}, p.WorktreeRoot
	}
	// A reused context is compared only with its stored identity and snapshot,
	// never with the live profiles: the owner may have changed or removed its
	// profile since.
	if in.Cwd != "" {
		if st, err := os.Stat(in.Cwd); err != nil || !st.IsDir() {
			return nil, notDirectory(in.Cwd)
		}
	}
	plan, join, err := s.workspacePlan(ctx, role, in, root)
	if err != nil {
		return nil, err
	}
	// A new context's executor joins the roster in the workspace of cwd
	// (its context worktree shares the repository's key).
	if in.ContextID == "" && in.Cwd != "" {
		req.RosterRepository = worktree.Repository(ctx, in.Cwd)
		if in.DefaultBase {
			req.DefaultRepository = req.RosterRepository
		}
	}
	req.Worktree, req.Join, req.Snapshot = plan, join, snapshot
	return plan, nil
}

// continuedTargets checks the options a continuation names as adjust checks
// them and returns the targets of the context's snapshot, with the speed its
// first setup cleared, which the ledger compares them with; nil when it names
// none.
func (s *Service) continuedTargets(ctx context.Context, c task.Context, opts host.Options) (*task.Adjustment, error) {
	if opts == (host.Options{}) {
		return nil, nil
	}
	p, ok := s.contextProfile(c)
	if !ok {
		return nil, fail(Unavailable, "the context has no configuration snapshot")
	}
	if err := s.checkAdjust(ctx, c, p, AdjustRequest{Mode: opts.Mode, Model: opts.Model, Effort: opts.Effort, Speed: opts.Speed}); err != nil {
		return nil, err
	}
	// The normal tier of a snapshot from before the speed tier is not a
	// target until the session's next setup, so a named normal is sent.
	o := snapshotOptions(task.OptionFacts{Launch: c.Launch}, p)
	return &task.Adjustment{Mode: o.Mode, Model: o.Model, Effort: o.Effort, Speed: o.Speed}, nil
}

// sharedWith adds to a delegated task's workspace the other open contexts
// that use it, so the caller knows to run their turns one after another.
// A read failure leaves them out.
func (s *Service) sharedWith(ctx context.Context, t Task) Task {
	if t.Workspace == nil {
		return t
	}
	if c, err := s.store.Context(ctx, t.ContextID); err == nil && c.Workspace != nil {
		t.Workspace.Others = c.Workspace.Others
	}
	return t
}

// gives reports whether the request gives a field, by the name the tools
// use ("worktree false" for a worktree turned off).
func (in DelegateRequest) gives(field string) bool {
	_, ok := in.given(field)
	return ok
}

// given is a field the request gives, by the name the tools use, and its
// value as a refusal may show it: "" for a flag or a routine.
func (in DelegateRequest) given(field string) (string, bool) {
	text := func(v string) (string, bool) { return v, v != "" }
	flag := func(v *bool) (string, bool) {
		if v == nil {
			return "", false
		}
		return strconv.FormatBool(*v), true
	}
	switch field {
	case "contextId":
		return text(in.ContextID)
	case "workspace":
		return text(in.Workspace)
	case "to":
		return text(in.To)
	case "machine":
		return text(in.Machine)
	case "worktree false":
		return "", in.Worktree != nil && !*in.Worktree
	case "profile":
		return text(in.Profile)
	case "provider":
		return text(in.Provider)
	case "model":
		return text(in.Model)
	case "effort":
		return text(in.Effort)
	case "mode":
		return text(in.Mode)
	case "speed":
		return text(in.Speed)
	case "cwd":
		return text(in.Cwd)
	case "worktree":
		return flag(in.Worktree)
	case "base":
		return text(in.Base)
	case "name":
		return text(in.Name)
	case "start":
		return text(in.Start)
	case "branch":
		return text(in.Branch)
	case "keepSession":
		return flag(in.KeepSession)
	case "defaultBase":
		return "", in.DefaultBase
	case "routine":
		return "", in.Routine != nil
	}
	return "", false
}

// delegateMessages: a delegate's own refusals name their causes
// (task.Invalid, refused); invalid is for a field only Cuejack sets.
var delegateMessages = messages{
	invalid:  "The request is not valid.",
	notFound: "contextId or a referenceTaskId does not name one of this originator's contexts or tasks. If you delegated it before /bg or a fork, claim its task first.",
	conflict: "the key was already used for a different request, the context is closed, or the workspace can no longer be joined; " +
		"reuse every field to recover, or choose a new key",
}

func quote(s string) string { return "\"" + s + "\"" }

// Message sends input to a non-terminal task as its next turn.
func (s *Service) Message(ctx context.Context, role Role, taskID string, in MessageRequest) (Message, error) {
	if err := require(role, Agent, "message"); err != nil {
		return Message{}, err
	}
	if in.Originator == "" {
		return Message{}, fail(InvalidArgument, "originator is required")
	}
	// A revoked grant's chain takes no new turns.
	if _, err := s.callerOrigin(ctx, role, in.Originator); err != nil {
		return Message{}, err
	}
	whenBusy, ok := messageModes[in.Delivery]
	if !ok {
		return Message{}, fail(InvalidArgument, "delivery is steer, queue, interrupt or reject.")
	}
	if in.Text == "" {
		return Message{}, fail(InvalidArgument, "Give text: the message to send.")
	}
	if in.fence == nil {
		if r, ok, err := s.remoteRef(ctx, in.Originator, taskID); ok || err != nil {
			if err != nil {
				return Message{}, err
			}
			// That machine admits the mode against the origin its context
			// recorded (admitMode there).
			if err := s.checkMachines(ctx, role, in.Originator); err != nil {
				return Message{}, err
			}
			return s.messageRemote(ctx, in, whenBusy, r)
		}
	}
	var recent time.Duration
	if in.Key == "" {
		in.Key, recent = task.NewKey(), KeylessWindow
	}
	fs, release, err := s.requestFiles(in.Files, in.linked)
	if err != nil {
		return Message{}, err
	}
	defer release()
	req := task.MessageIn{Originator: in.Originator, TaskID: taskID, Key: in.Key, Recent: recent, Text: in.Text, WhenBusy: whenBusy, Files: fs}
	if in.fence != nil {
		req.Receipt, req.AttemptID, req.Generation = in.receipt, in.fence.attempt, &in.fence.generation
	}
	// A repeat finds the original before anything is checked or changed. A
	// machine's request is judged by its receipt alone, never by this repeat.
	out, dedup, err := task.Message{}, false, task.ErrNotFound
	if in.receipt == nil {
		out, dedup, err = s.store.FindMessage(ctx, req)
	}
	if errors.Is(err, task.ErrNotFound) {
		if req.Peer, err = s.peerDelivery(ctx, taskID, in.Originator, whenBusy); err != nil {
			return Message{}, translate(err, messages{})
		}
		out, dedup, err = s.store.Message(ctx, req)
	}
	var hold followUpHold
	if err == nil && out.WhenBusy == task.FollowUp && out.State == "queued" && out.ID != "" {
		out, hold = s.holdFollowUp(ctx, out)
	}
	if err == nil && out.Steer == task.SteerPending {
		if out = s.awaitSteer(ctx, out); out.Steer == task.SteerPending {
			out.DeliveryNote = "Bound to the running turn of attempt " + out.SteerAttempt + ". The executor's adapter has not confirmed " +
				"delivery yet (steer pending). Read the task later: its messages show the outcome."
		}
	}
	w := wireMessage(out)
	w.Deduplicated = dedup
	if out.ToParent {
		w = swarmReceipt(w, hold)
	}
	switch {
	case errors.Is(err, task.ErrMovedOn):
		return w, movedOn
	case errors.Is(err, task.ErrPeerMode):
		return w, fail(InvalidArgument, "A peer task takes messages with delivery steer or queue only. To end the peer's running turn first, "+
			"use send with delivery interrupt to its handle.")
	case errors.Is(err, task.ErrRecipientEnded):
		return w, refuse(Conflict, "The peer of this task ended. Its tasks are never sent again. Close the task's context with cancel and close, "+
			"or find an agent that runs:", delivery.Action{Tool: "agents"})
	case errors.Is(err, task.ErrTaskEnded):
		return w, s.endedTask(ctx, taskID)
	case errors.Is(err, task.ErrAwaitsOwner):
		return w, fail(Conflict, "The task waits for owner resolution. Only the human owner can resolve it; then send to it.")
	case errors.Is(err, task.ErrCancelRequested):
		return w, fail(Conflict, "The task has a cancel request, so it takes no more messages.")
	case errors.Is(err, task.ErrKeyReused):
		return w, fail(Conflict, "The key was used for a different message. Give the same task, text and delivery to get the original, or use a new key.")
	case errors.Is(err, task.ErrPeerNotWaiting):
		return w, fail(Conflict, "A peer task takes a message only while it works or waits for a report.")
	}
	return w, translate(err, messages{
		invalid:  "The message request is not valid.",
		notFound: taskNotFound,
	})
}

// messageModes maps a message's delivery, as the agent tools and the CLI name
// it after a send's, to the ledger's mode for input to a busy task
// (task.Message), which the federation control and its stored forwards also
// carry; "" is the default, steer. messageDelivery is the way back. This is the
// one place the two names meet.
var messageModes = map[string]string{"": "", task.DeliverySteer: task.Steer, task.DeliveryQueue: task.FollowUp,
	task.DeliveryInterrupt: task.Interrupt, task.Reject: task.Reject}

// messageDelivery is the delivery of a ledger mode (messageModes).
func messageDelivery(whenBusy string) (string, bool) {
	for delivery, mode := range messageModes {
		if mode == whenBusy {
			return delivery, true
		}
	}
	return "", false
}

// contextMode is the mode a context's next turn runs in: its standing
// adjustment, else its snapshot's.
func contextMode(c task.Context, p host.Profile) string {
	if c.Adjust.Mode != "" {
		return c.Adjust.Mode
	}
	return p.Mode
}

// swarmReceipt is a receipt of the caller's message to a swarm's parent:
// it names the parent and no member task or attempt, and its delivery text
// comes from the typed state alone (the message's state and steer, and the
// host's answer to the hold), never from the finalizer's own note.
func swarmReceipt(w Message, hold followUpHold) Message {
	w.AttemptID = ""
	switch {
	case w.State == "dropped":
		w.DeliveryNote = "Not delivered: the swarm's finalizer ended before it took the message."
	case w.Steer == task.SteerPending:
		w.DeliveryNote = "Bound to the finalizer's running turn. Its adapter has not confirmed delivery yet (steer pending). " +
			"Read the parent task later: its messages show the outcome."
	case w.Steer == task.SteerUnknown:
		w.DeliveryNote = "Delivery is unconfirmed: Cuejack does not know whether the finalizer got the message in its running turn. It is not sent again."
	case w.Steer == task.SteerSteered:
		w.DeliveryNote = "Steered into the finalizer's running turn."
	case w.Steer == task.SteerNewTurn:
		w.DeliveryNote = "The finalizer's turn ended before the steer landed. The finalizer got the message in a new turn."
	case w.State == "sent":
		w.DeliveryNote = "Given to a turn of the finalizer."
	case hold.outcome == holdHeld:
		w.DeliveryNote = "Held for the finalizer's running turn: if the finalizer reports in that turn, it gets the message first and its report is recorded only after that. " +
			"If the turn ends without a report, the finalizer's next turn takes the message."
	case hold.outcome == holdReportedFirst:
		w.DeliveryNote = "Not held: the finalizer's running turn reported before the message reached it. The finalizer's task ends with that report and the message is dropped."
	case hold.outcome == holdNotHeld:
		w.DeliveryNote = "Not held: " + hold.reason + ". The finalizer's next turn takes the message; if its task ends first, the message is dropped."
	case hold.outcome == holdUnconfirmed:
		w.DeliveryNote = "Cuejack could not confirm that the finalizer's host holds the message. It is queued for the finalizer's next turn. " +
			"If the host does not hold it and the finalizer reports first, the message is dropped."
	default:
		w.DeliveryNote = "Queued for the finalizer's next turn."
	}
	return w
}

// endedTask is the error for a message to a task that ended, with the call that
// continues its work (continuation).
func (s *Service) endedTask(ctx context.Context, taskID string) error {
	t, err := s.store.Get(ctx, taskID)
	if err != nil {
		return fail(Conflict, "The task ended. Delegate with its contextId and referenceTaskIds ["+quote(taskID)+"] to continue.")
	}
	if t.Swarm != nil && !task.Terminal(t.State) {
		return fail(Conflict, "The swarm is ending: its finalizer's task ended. Its result comes as a notice.")
	}
	why, next := s.continuation(ctx, t)
	return refuse(Conflict, "The task ended"+why, next)
}

// continuation is the call that continues the work of ended task t, chosen from
// the current facts of its context, and the words that lead to it.
func (s *Service) continuation(ctx context.Context, t task.Task) (string, delivery.Action) {
	fresh := delivery.Action{Tool: "delegate", Arguments: delivery.ActionArgs{ReferenceTaskIDs: []string{t.ID}}}
	c, err := s.store.Context(ctx, t.ContextID)
	switch {
	case err != nil:
		return ". To continue in a new context,", fresh
	case c.Closed:
		return " and its context is closed. To continue in a new context,", fresh
	case c.Kind == task.ContextSwarm:
		return ". A swarm's context takes no new task. To follow up,", fresh
	case c.Kind == task.ContextPeer:
		if a, err := s.store.AgentByHandle(ctx, c.Assignee); err != nil || a.State != task.AgentActive {
			return " and its agent ended, so its context takes no more tasks. To find an agent that runs, use", delivery.Action{Tool: "agents"}
		}
	}
	return ". To continue,", delivery.Continue(t.ContextID, t.ID)
}

// taskNotFound is the error for a task id the caller does not hold.
const taskNotFound = "task not found for this originator. If you delegated it before /bg or a fork, claim it first."

// peerDelivery observes, before the ledger transaction, the peer session of a
// working peer task the caller holds, for a steer. nil when it does not apply;
// the ledger decides the rest.
func (s *Service) peerDelivery(ctx context.Context, taskID, originator, whenBusy string) (*task.PeerDelivery, error) {
	if whenBusy != "" && whenBusy != task.Steer {
		return nil, nil
	}
	t, err := s.store.Get(ctx, taskID)
	if err != nil || t.Assignee == "" || t.State != task.Working || t.Originator != originator {
		return nil, nil
	}
	peer, err := s.store.AgentByHandle(ctx, t.Assignee)
	if err != nil {
		return nil, nil
	}
	mode, turn, why, err := s.deliveryMode(ctx, peer, task.DeliverySteer)
	if err != nil {
		return nil, err
	}
	return &task.PeerDelivery{Mode: mode, TurnID: turn, Note: why, AttemptID: t.AttemptID}, nil
}

// FollowUpHolder hands a followUp to the host of its task's running turn
// (executor.Holder).
type FollowUpHolder interface {
	HoldFollowUp(ctx context.Context, messageID string) (executor.FollowUpHold, bool, error)
}

// SetFollowUpHolder sets the hand-over of followUps at admission; without
// it (a daemon that drives no sessions) a followUp only queues.
func (s *Service) SetFollowUpHolder(h FollowUpHolder) { s.holder = h }

// FollowUpHoldWait bounds how long message waits for the host to hold a
// followUp before it acknowledges the message.
const FollowUpHoldWait = 5 * time.Second

// followUpHold is what became of handing a queued followUp to the host of
// its task's running turn at admission (holdFollowUp): not asked (no turn of
// the task runs), held, not held and why, or unconfirmed and why.
type followUpHold struct {
	outcome holdOutcome
	reason  string
}

type holdOutcome int

const (
	holdNotAsked holdOutcome = iota
	holdHeld
	holdNotHeld
	holdReportedFirst
	holdUnconfirmed
)

// note is the hold's delivery note on the message.
func (h followUpHold) note() string {
	switch h.outcome {
	case holdUnconfirmed:
		return "Cuejack could not confirm that the executor's host holds the message (" + h.reason + "). It is queued for the task's next turn. " +
			"If the host does not hold it and the executor reports first, the task ends and the message is dropped; you get a dropped notice."
	case holdHeld:
		return "Held for the running turn of the task: if the executor calls task_done in that turn, it gets the message first and its report is recorded only after that. " +
			"If the turn ends without a report, the task's next turn takes the message."
	case holdReportedFirst:
		return "Not held: the running turn reported before the message reached it. The task ends with that report and the message is dropped; you get a dropped notice."
	default:
		return "Not held: " + h.reason + ". The task's next turn takes the message; if the task ends first, it is dropped and you get a dropped notice."
	}
}

// holdFollowUp hands a queued followUp, already durable, to the host of its
// task's running turn before message acknowledges it: the host's lock orders it
// before or after the turn's report. It returns the message, read again, and
// the host's answer; the message's note says which. A repeat asks again: the
// host answers held again for a message it holds.
func (s *Service) holdFollowUp(ctx context.Context, m task.Message) (task.Message, followUpHold) {
	if s.holder == nil {
		return m, followUpHold{}
	}
	hctx, cancel := context.WithTimeout(ctx, FollowUpHoldWait)
	v, ok, err := s.holder.HoldFollowUp(hctx, m.ID)
	cancel()
	var h followUpHold
	switch {
	case !ok && err == nil:
		return m, h // no turn of the task runs: the note already says where it goes
	case err != nil:
		h = followUpHold{outcome: holdUnconfirmed, reason: err.Error()}
	case v.Held:
		h.outcome = holdHeld
	case v.Reason == "the turn reported first":
		h.outcome = holdReportedFirst
	default:
		h = followUpHold{outcome: holdNotHeld, reason: v.Reason}
	}
	if e := s.store.NoteFollowUp(ctx, m.ID, h.note()); e != nil {
		return m, h
	}
	m, _ = s.reread(ctx, m)
	return m, h
}

// awaitSteer waits, at most steerWait, for the host to answer a steer, so
// the receipt says what happened; past it the message is returned with the
// steer still pending, and the task view shows the outcome later.
func (s *Service) awaitSteer(ctx context.Context, m task.Message) task.Message {
	if m.Steer != task.SteerPending {
		return m
	}
	wait := task.Wait{Key: task.WakeCommit, Gap: 50 * time.Millisecond, Until: time.Now().Add(s.steerWait)}
	_, _ = task.Await(ctx, s.store, wait, func(*task.Look) (_ struct{}, done bool, err error) {
		m, err = s.reread(ctx, m)
		return struct{}{}, m.Steer != task.SteerPending, err
	})
	return m
}

// reread is message m read again, named as the caller's request named it: a
// swarm's parent for its finalizer's message. On an error it is m.
func (s *Service) reread(ctx context.Context, m task.Message) (task.Message, error) {
	next, err := s.store.MessageByID(ctx, m.ID)
	if err != nil {
		return m, err
	}
	next.Key, next.TaskID, next.ToParent = m.Key, m.TaskID, m.ToParent
	return next, nil
}

var taskMessages = messages{invalid: "task id, state, reason and cursor must be valid", notFound: taskNotFound}

// Tasks lists the caller's tasks a page at a time, optionally by state and
// waiting reason. Unless q.All, only open tasks are listed: not ended, or
// ended with a report that is not accepted.
func (s *Service) Tasks(ctx context.Context, role Role, q TasksQuery) (TaskPage, error) {
	if err := require(role, Agent, "listing tasks"); err != nil {
		return TaskPage{}, err
	}
	who, err := originator(role, q.Originator)
	if err != nil {
		return TaskPage{}, err
	}
	switch q.View {
	case "":
	case ViewBranches:
		if q.State != "" || q.Reason != "" || q.All || q.Cursor != "" || q.Assigned || q.Limit != 0 {
			return TaskPage{}, fail(InvalidArgument, "view branches takes no state, reason, all, cursor, assigned or limit")
		}
		return s.branches(ctx, who)
	default:
		return TaskPage{}, fail(InvalidArgument, "view must be branches")
	}
	if q.Limit < 0 || q.Limit > 100 {
		return TaskPage{}, fail(InvalidArgument, "limit must be 1 to 100")
	}
	if q.State != "" && !validState(q.State) {
		return TaskPage{}, fail(InvalidArgument, "state must be an A2A task state: submitted, working, input-required, completed, failed, canceled or rejected")
	}
	switch q.Reason {
	case "", task.ReasonApproval, task.ReasonQuestion, task.ReasonNoReport, task.ReasonOwnerResolution:
	default:
		return TaskPage{}, fail(InvalidArgument, "reason must be approval, question, no-report or owner-resolution")
	}
	// all lists newest first, with its own cursor.
	kind := taskCursor
	if q.All {
		kind = allTasksCursor
	}
	after, err := decodeCursor(kind, q.Cursor)
	if err != nil {
		return TaskPage{}, err
	}
	f := task.TaskFilter{Originator: who, State: q.State, Reason: q.Reason, Open: !q.All, Asking: q.Asking, Newest: q.All, After: after, Limit: q.Limit}
	if q.Assigned {
		// The peer tasks assigned to the caller's session.
		if f.Assignees, err = s.handles(ctx, who); err != nil {
			return TaskPage{}, err
		}
		f.Originator = ""
	}
	list, more, err := s.store.List(ctx, f)
	out := TaskPage{Tasks: make([]Task, 0, len(list))}
	waiting, asking := s.waitingApprovals(ctx, who, list), s.waitingQuestions(ctx, who, list)
	own := func(t task.Task) bool { return role == Agent && t.Originator == who && !task.IsLink(who) }
	activity := s.activityTimes(ctx, list, own)
	now := s.now()
	for _, t := range list {
		w := wireTask(t, role)
		w.ApprovalID, w.QuestionID = waiting[t.ID].First(), asking[t.ID].First()
		w.Cursor = encodeCursor(kind, t.Sequence)
		if own(t) {
			withAges(&w, t, activity, now)
			w.ApprovalAgo, w.QuestionAgo = ago(waiting[t.ID].At, now), ago(asking[t.ID].At, now)
		}
		out.Tasks = append(out.Tasks, w)
	}
	switch over, known := s.publicNeeds(ctx, list, out.Tasks); {
	case !q.Asking:
	case known:
		out.Tasks = slices.DeleteFunc(out.Tasks, func(t Task) bool { return over[t.ID] })
	default:
		// Not known is no evidence that a task has no request.
		for i := range out.Tasks {
			out.Tasks[i].Wait = WaitUnknown
		}
	}
	if more {
		out.NextCursor = encodeCursor(kind, list[len(list)-1].Sequence)
	}
	if q.Cursor == "" && len(list) > 0 {
		out.LocalStart = encodeCursor(kind, 0)
	}
	// Other machines' lines come on the first page only: a cursor, also
	// LocalStart's, lists this machine's rows alone.
	if err == nil && q.Cursor == "" && !q.Assigned {
		out.Tasks, out.RemoteMore, err = s.remoteLines(ctx, who, q, out.Tasks)
	}
	return out, translate(err, taskMessages)
}

// remoteLines adds to the first page of a task list the caller's references,
// newest first, at most the page size (100 unless the query's limit), as their
// last confirmed detail shows them, with the machine named; with state or
// reason, only those that match. more says that references were left out.
func (s *Service) remoteLines(ctx context.Context, who string, q TasksQuery, lines []Task) (_ []Task, more bool, _ error) {
	limit := q.Limit
	if limit == 0 {
		limit = 100
	}
	refs, err := s.store.OriginatorRemoteTasks(ctx, who, !q.All, limit+1)
	if err != nil {
		return lines, false, err
	}
	if more = len(refs) > limit; more {
		refs = refs[:limit]
	}
	for _, r := range refs {
		d := remoteDetail(r, s.machineName(ctx, r.PairingID), nil)
		t := d.Task
		remoteNeed(&t, d)
		switch {
		case q.State != "" && t.State != q.State:
		case q.Reason != "" && t.Reason != q.Reason && !(q.Reason == task.ReasonApproval && t.ApprovalID != "") &&
			!(q.Reason == task.ReasonQuestion && t.QuestionID != ""):
		default:
			lines = append(lines, t)
		}
	}
	return lines, more, nil
}

// remoteNeed gives a remote task's line the request its last confirmed detail
// names, the older of its approval and its question: this machine does not
// know whom they wait for.
func remoteNeed(t *Task, d TaskDetail) {
	var n taskNeed
	count := len(d.OtherApprovals) + d.OtherApprovalsOmitted
	if d.ApprovalID != "" {
		r := TaskRequest{Kind: task.NoticeApproval, ID: d.ApprovalID}
		if d.Approval != nil && d.Approval.ID == r.ID {
			r.CreatedAt = d.Approval.CreatedAt
		}
		n, count = n.or(WaitUnknown, r), count+1
	}
	if d.QuestionID != "" {
		r := TaskRequest{Kind: task.NoticeQuestion, ID: d.QuestionID}
		if d.Question != nil && d.Question.ID == r.ID {
			r.CreatedAt = d.Question.CreatedAt
		}
		n, count = n.or(WaitUnknown, r), count+1
	}
	if n.wait != "" {
		t.Wait, t.Request, t.RequestsMore = n.wait, &n.request, count-1
	}
}

// waitingApprovals maps each listed task to its first permission request
// the caller can still decide (pending, not escalated), whatever the
// task's state, so its line names the approval. A read failure leaves
// them out.
func (s *Service) waitingApprovals(ctx context.Context, who string, list []task.Task) map[string]task.Waiting {
	ids := make([]string, 0, len(list))
	for _, t := range list {
		ids = append(ids, t.ID)
	}
	out, err := s.store.WaitingApprovals(ctx, who, ids)
	if err != nil {
		return nil
	}
	return out
}

// waitingQuestions maps each listed task to its first question the caller can
// still answer (pending, not escalated), whatever the task's state: a form of
// an ended turn waits too, also after the task ended. A read failure leaves
// them out.
func (s *Service) waitingQuestions(ctx context.Context, who string, list []task.Task) map[string]task.Waiting {
	ids := make([]string, 0, len(list))
	for _, t := range list {
		ids = append(ids, t.ID)
	}
	out, err := s.store.WaitingQuestions(ctx, who, ids)
	if err != nil {
		return nil
	}
	return out
}

// Cursors are opaque to callers. Each list has its own prefix, so a cursor
// from one list is refused by another.
const (
	taskCursor     = "t"
	allTasksCursor = "n"
	approvalCursor = "a"
	questionCursor = "q"
)

func encodeCursor(kind string, sequence int64) string {
	return kind + strconv.FormatInt(sequence, 10)
}

func decodeCursor(kind, cursor string) (int64, error) {
	if cursor == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(cursor, kind), 10, 64)
	if !strings.HasPrefix(cursor, kind) || err != nil || n < 0 {
		return 0, fail(InvalidArgument, "cursor is not a nextCursor this list returned")
	}
	return n, nil
}

func validState(s string) bool {
	switch s {
	case task.Submitted, task.Working, task.InputRequired, task.Completed, task.Failed, task.Canceled, task.Rejected:
		return true
	}
	return false
}

// MaxActivity bounds the activity lines one task read returns.
const MaxActivity = 200

// Task reads one task with its report, attempts, messages, its executor's
// sends and the last N activity lines (default 20).
func (s *Service) Task(ctx context.Context, role Role, id string, q TaskQuery) (TaskDetail, error) {
	if err := require(role, Agent, "reading a task"); err != nil {
		return TaskDetail{}, err
	}
	if q.ExecutorIncarnation != "" {
		// The snapshot holds the ledger's one connection, so the head, which
		// runs git, is read after it ends.
		var out TaskDetail
		var w *task.Workspace
		inside := q
		inside.Head = false
		err := s.store.ReadTaskSnapshot(ctx, func(r task.TaskReader) error {
			var err error
			out, err = s.taskDetail(ctx, role, id, inside, r)
			if err == nil && q.Head {
				var t task.Task
				if t, err = r.Get(ctx, id); err == nil {
					w = t.Workspace
				}
			}
			return err
		})
		if err != nil {
			return TaskDetail{}, translate(err, taskMessages)
		}
		fillHead(ctx, &out, w)
		return out, nil
	}
	return s.taskDetail(ctx, role, id, q, s.store)
}

// taskDetail builds the same view from either live reads or one snapshot.
func (s *Service) taskDetail(ctx context.Context, role Role, id string, q TaskQuery, r task.TaskReader) (TaskDetail, error) {
	// A bridge supplies its host incarnation, never an originator chosen by
	// the model. The same Task path builds the view after this scope check.
	var scope *task.Context
	if q.ExecutorIncarnation != "" {
		id, err := r.ContextOfIncarnation(ctx, q.ExecutorIncarnation)
		if errors.Is(err, task.ErrNotFound) {
			return TaskDetail{}, unknownExec
		}
		if err != nil {
			return TaskDetail{}, translate(err, taskMessages)
		}
		c, err := r.Context(ctx, id)
		if err != nil {
			return TaskDetail{}, translate(err, contextMessages)
		}
		scope = &c
		if s.afterExecutorScope != nil {
			s.afterExecutorScope()
		}
		q.Originator = c.Originator
		q.Prewake = false // a sibling read must not start or wake work
		role = Agent      // executor output never carries owner-only data
	}
	who, err := originator(role, q.Originator)
	if err != nil {
		return TaskDetail{}, err
	}
	if q.Activity == 0 {
		q.Activity = 20
	}
	if q.Activity < 0 || q.Activity > MaxActivity {
		return TaskDetail{}, fail(InvalidArgument, "activity must be between 1 and 200 lines")
	}
	t, err := r.Get(ctx, id)
	if scope != nil {
		// Beside its originator's tasks in its workspace, an executor reads
		// in any workspace a task that the brief of its current turn carries
		// as a reference, held by the holder that brief checked it against.
		if err == nil && (t.Originator != who || !sameWorkspace(scope.Workspace, t.Workspace) && !swarmMates(ctx, r, who)) {
			var holder string
			var named bool
			if holder, named, err = r.BriefReference(ctx, scope.ID, id); err == nil && (!named || t.Originator != holder) {
				err = task.ErrNotFound
			}
		}
		if errors.Is(err, task.ErrNotFound) {
			return TaskDetail{}, executorTaskOutsideScope
		}
	} else if err == nil && who != "" && t.Originator != who && !s.assignedTo(ctx, t, who) {
		err = task.ErrNotFound
	}
	if scope == nil && errors.Is(err, task.ErrNotFound) && who != "" {
		if d, ok, err := s.remoteTask(ctx, who, id, q.Head); ok {
			if err == nil && q.ApprovalID != "" {
				return TaskDetail{}, approvalElsewhere
			}
			return d, err
		}
	}
	if err != nil {
		return TaskDetail{}, translate(err, taskMessages)
	}
	if q.Prewake {
		s.prewake(t.ContextID, host.PrewakeRead)
	}
	out := TaskDetail{Task: wireTask(t, role), Attempts: []Attempt{}, Messages: []Message{}}
	// The ages are the originator's: an executor's, an assignee's and a
	// paired machine's reads have none.
	own := role == Agent && scope == nil && t.Originator == who && !task.IsLink(who)
	if own {
		// Not a snapshot read: only an executor's read is one.
		activity := s.activityTimes(ctx, []task.Task{t}, func(task.Task) bool { return true })
		withAges(&out.Task, t, activity, s.now())
	}
	out.Turn = "" // from the attempts read below
	if q.Head {
		fillHead(ctx, &out, t.Workspace)
	}
	// The attempts, their usage rows and the task's usage total come from
	// one ledger snapshot. The owner's view and the
	// originator's view of a task it holds have the total, the one read
	// (the owner's with no holder); an executor's, a reference's or an
	// assignee's has none, and a paired machine's read of its task
	// (linkTask) has none: usage stays on this machine. Only the owner's
	// view has the per-attempt rows.
	var attempts []task.Attempt
	var results map[string]task.Result
	var usage map[string][]task.TurnUsage
	read := func(r task.TaskReader) error {
		var err error
		if attempts, err = r.Attempts(ctx, id); err != nil {
			return err
		}
		if results, err = r.AttemptResults(ctx, id); err != nil {
			return err
		}
		if role == Owner {
			usage, err = r.AttemptUsage(ctx, id)
		}
		return err
	}
	if role == Owner || own {
		holder := who
		if role == Owner {
			holder = ""
		}
		// The time and the identity are read before the snapshot: its read
		// time precedes it, and it holds the ledger's one
		// connection.
		at := time.Now()
		ident, err := s.store.Identity(ctx)
		if err != nil {
			return TaskDetail{}, translate(err, machineMessages)
		}
		rows := read
		read = func(r task.TaskReader) error {
			if err := rows(r); err != nil {
				return err
			}
			if s.afterTaskRows != nil {
				s.afterTaskRows()
			}
			u, err := s.taskUsage(ctx, id, holder, at, r, ident)
			out.Usage = u
			return err
		}
	}
	if r == task.TaskReader(s.store) {
		err = s.store.ReadTaskSnapshot(ctx, read)
	} else {
		err = read(r)
	}
	if err != nil {
		return TaskDetail{}, translate(err, taskMessages)
	}
	for _, a := range attempts {
		v := Attempt{ID: a.ID, Generation: a.Generation, MessageID: a.MessageID, Phase: a.Phase, StopReason: a.StopReason, Error: a.Error,
			Idle: a.Idle, Resolution: a.Resolution, ResolutionRefused: a.ResolutionError, ResolutionBasis: a.ResolutionBasis, CreatedAt: a.CreatedAt, EndedAt: a.EndedAt,
			Settings: attemptSettings(t.OptionFacts, a.Settings), Usage: usage[a.ID]}
		// The note comes from the phase this read returns, for the attempt and
		// the task alike: the task's own note was read before the head and may
		// be older.
		if a.ID == t.AttemptID {
			v.Note = task.TurnNote(t.State, a.Phase)
			out.Turn = v.Note
		}
		// The task's own report is shown once, on the task.
		if r, ok := results[a.ID]; ok && (out.Report == nil || out.Report.AttemptID != a.ID) {
			v.Report = wireReport(r)
		}
		out.Attempts = append(out.Attempts, v)
	}
	msgs, err := r.Messages(ctx, id)
	if err != nil {
		return TaskDetail{}, translate(err, taskMessages)
	}
	for _, m := range msgs {
		out.Messages = append(out.Messages, wireMessage(m))
	}
	// Paths go to the reader that received the item: the executor of the
	// task's own context (or the assignee of a peer task) its brief and
	// messages, the originator or the owner its reports; any other reader
	// sees names.
	self := scope != nil && scope.ID == t.ContextID
	assignee := scope == nil && who != "" && t.Originator != who
	if err := taskFiles(ctx, r, &out, self || assignee, scope == nil && !assignee); err != nil {
		return TaskDetail{}, translate(err, taskMessages)
	}
	sends, counts, err := r.Sends(ctx, []string{id})
	if err != nil {
		return TaskDetail{}, translate(err, taskMessages)
	}
	out.Sends, out.SendCount = wireSends(sends[id]), counts[id]
	c, err := r.Context(ctx, t.ContextID)
	if err != nil {
		return TaskDetail{}, translate(err, taskMessages)
	}
	if c.AdjustRevision > 0 || len(c.AdjustEffective) > 0 {
		a := wireContext(c).Adjustment
		out.Adjustment = &a
	}
	if role == Agent && scope == nil {
		if err := s.pending(ctx, who, t, q.ApprovalID, own, &out); err != nil {
			return TaskDetail{}, err
		}
	} else if q.ApprovalID != "" {
		return TaskDetail{}, fail(InvalidArgument, "approvalId reads only an originator's own request.")
	}
	if role == Owner {
		if out.Page, err = s.pageFacts(ctx, t); err != nil {
			return TaskDetail{}, translate(err, taskMessages)
		}
	}
	head, err := r.ActivityHead(ctx, task.Scope{TaskID: id})
	if err != nil {
		return TaskDetail{}, translate(err, taskMessages)
	}
	lines, cut, err := tailWire(ctx, r, task.Scope{TaskID: id}, head, q.Activity)
	if err != nil {
		return TaskDetail{}, translate(err, taskMessages)
	}
	out.Activity = make([]string, 0, len(lines))
	for _, l := range lines {
		out.Activity = append(out.Activity, l.Text)
	}
	out.DeletedActivity = deletedActivity(cut)
	return out, nil
}

// fillHead adds workspace w's head, read now with git, to a task view.
func fillHead(ctx context.Context, out *TaskDetail, w *task.Workspace) {
	if w != nil && out.Workspace != nil && w.State != task.WorkspacePending && w.State != task.WorkspaceRemoved {
		if branch, head, unknown, from := headNow(ctx, w); branch != "" || head != "" || unknown != "" {
			out.Workspace.Branch, out.Workspace.Head, out.Workspace.HeadUnknown, out.Workspace.HeadFrom = branch, head, unknown, from
		}
	}
}

// sameWorkspace reports whether two contexts work in one workspace.
func sameWorkspace(a, b *task.Workspace) bool { return a != nil && b != nil && a.ID == b.ID }

// swarmMates reports whether holder is a swarm's parent: the tasks it holds
// are its members', which read each other's tasks and parts with or
// without a workspace (swarm.md).
func swarmMates(ctx context.Context, r task.TaskReader, holder string) bool {
	p, err := r.Get(ctx, holder)
	return err == nil && p.Swarm != nil
}

var executorTaskOutsideScope = fail(PermissionDenied,
	"You can read only tasks on this machine that your brief references, or tasks of your originator in your workspace; your originator can add it to referenceTaskIds or forward it. "+
		"A task on a paired Mac cannot be a reference: your originator can only forward what you need.")

// pending adds to an agent's read of task t the first permission request and
// question that wait for the caller, in full (TaskDetail), and the ids of the
// other requests that wait. approvalID, when given, names the request to show
// instead of the first: one of t's for this caller in any state, else not
// found. A read failure of the waiting requests leaves them out, as in a task
// list.
func (s *Service) pending(ctx context.Context, who string, t task.Task, approvalID string, ages bool, out *TaskDetail) error {
	list := []task.Task{t}
	waiting := s.waitingApprovals(ctx, who, list)[t.ID]
	question := s.waitingQuestions(ctx, who, list)[t.ID]
	out.QuestionID = question.First()
	now := s.now()
	if ages {
		out.QuestionAgo = ago(question.At, now)
	}
	show := approvalID
	if show == "" {
		show = waiting.First()
	}
	out.ApprovalID = show
	for _, id := range waiting.IDs {
		if id != show {
			out.OtherApprovals = append(out.OtherApprovals, id)
		}
	}
	out.OtherApprovalsOmitted = waiting.Omitted
	if show != "" {
		a, err := s.store.Approval(ctx, who, show)
		switch {
		case err == nil && (a.TaskID == t.ID || a.Parent == t.ID):
			w := wireApproval(a, Agent)
			out.Approval = &w
			if ages && a.Waits() {
				out.ApprovalAgo = ago(a.CreatedAt, now)
			}
		case approvalID != "" && (err == nil || errors.Is(err, task.ErrNotFound)):
			return fail(NotFound, "This approval is not a request of this task for you.")
		case approvalID != "":
			return translate(err, approvalMessages)
		}
	}
	if out.QuestionID != "" {
		if q, err := s.store.Question(ctx, who, out.QuestionID); err == nil {
			w := wireQuestion(q, Agent, true)
			out.Question = &w
		}
	}
	return nil
}

// withAges adds to the originator's view w of t the age of its newest
// activity while it is working, and of its open ask, at now, the daemon's
// clock. activity is activityTimes' answer: nil, a failed read, gives no
// activity age; a working task without a timed line counts from its last
// update.
func withAges(w *Task, t task.Task, activity map[string]string, now time.Time) {
	if t.State == task.Working && activity != nil {
		at, ok := activity[t.ID]
		if !ok {
			at = t.UpdatedAt
		}
		w.LastActivityAgo = ago(at, now)
	}
	w.AskedAgo = ago(t.AskedAt, now)
}

// activityTimes reads the newest activity time of each working task of list
// that shows ages (own); nil when the read fails, so no age is guessed.
func (s *Service) activityTimes(ctx context.Context, list []task.Task, own func(task.Task) bool) map[string]string {
	var ids []string
	for _, t := range list {
		if t.State == task.Working && own(t) {
			ids = append(ids, t.ID)
		}
	}
	out, err := s.store.ActivityTimes(ctx, ids)
	if err != nil {
		return nil
	}
	return out
}

// ago is Ago of the recorded time at, "" when at is empty or no time.
func ago(at string, now time.Time) string {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return ""
	}
	return Ago(t, now)
}

var approvalElsewhere = fail(InvalidArgument, "approvalId reads a request of a task on this machine; this task runs on a paired machine.")

const longReason = "a reason is at most 4096 bytes"

// reasonOf is a reason as it was written, or "" for a blank one: none given.
func reasonOf(given string) string {
	if strings.TrimSpace(given) == "" {
		return ""
	}
	return given
}

// Cancel asks to cancel a task the caller originated. It completes at once when
// no turn runs, after stop evidence when one does, and after owner resolution
// when the turn is uncertain. With a generation, it acts only while the task is
// at that attempt and generation. Its workspace says what closing the context
// would do to it now; with Close, the context is closed when no task in it is
// open, as accept's close does.
func (s *Service) Cancel(ctx context.Context, role Role, id string, in CancelRequest) (Task, error) {
	if err := require(role, Agent, "cancel"); err != nil {
		return Task{}, err
	}
	in.Reason = reasonOf(in.Reason)
	who, err := originator(role, in.Originator)
	if err != nil {
		return Task{}, err
	}
	if r, ok, err := s.remoteRef(ctx, who, id); ok || err != nil {
		if err != nil {
			return Task{}, err
		}
		if len(in.Reason) > 4096 {
			return Task{}, fail(InvalidArgument, longReason)
		}
		return s.cancelRemote(ctx, who, in, r)
	}
	t, err := s.store.Cancel(ctx, task.CancelRequest{Originator: who, TaskID: id, Reason: in.Reason, AttemptID: in.AttemptID, Generation: in.Generation,
		DeviceID: in.DeviceID, Close: in.Close})
	if errors.Is(err, task.ErrMovedOn) {
		return Task{}, movedOn
	}
	if err != nil {
		return Task{}, translate(err, messages{
			invalid:  longReason,
			notFound: taskNotFound,
			conflict: "the task already ended with another state",
		})
	}
	out := wireTask(t, role)
	left := s.newCleanupWait()
	if in.Close && t.CancelClosed != "" && who != "" && who == t.CancelBy && task.SameReason(t.CancelClose, in.Reason) {
		// A repeat of the deferred close (recordedClose): the same
		// requester, task, close and reason, or no reason. It is answered from its record
		// only, never with a close or a context read now.
		x := recordedClose(t)
		out.Closing = &x
	} else if in.Close {
		x := s.closeIfSettled(ctx, who, t.ContextID, left)
		out.Closing = &x
		if w := x.Context.Workspace; x.Context.Closed && w != nil && out.Workspace != nil {
			out.Workspace.Others, out.Workspace.CleanupNow = w.Others, w.CleanupNow
			return out, nil
		}
	}
	// The task's own read lists no other contexts of its workspace; the
	// context's does.
	if c, err := s.store.Context(ctx, t.ContextID); err == nil && out.Workspace != nil && c.Workspace != nil {
		out.Workspace.Others = c.Workspace.Others
		out.Workspace.CleanupNow, _ = s.cleanupNow(ctx, who, c.ID, c.Workspace, left)
	}
	return out, nil
}

// recordedClose is the deferred close of a cancel with close, as the
// ledger recorded it when the cancel completed (task.CloseOutcome): the
// context's id, whether that close closed it, and the reason it kept it.
// It reads no live state: what the context is now is the task's and the
// context's own reads.
func recordedClose(t task.Task) ContextClose {
	out := ContextClose{Context: Context{ID: t.ContextID, Closed: t.CancelClosed == task.CloseDone}, Recorded: true}
	if t.CancelClosed != task.CloseDone {
		out.Kept = string(t.CancelClosed)
	}
	return out
}

// movedOn answers a fenced control whose task moved to another attempt or
// generation.
var movedOn = fail(Conflict, "The task moved on.")

// closeIfSettled closes a context when no task in it is open and says what its
// cleanup would do now; else it returns the open tasks or the error.
func (s *Service) closeIfSettled(ctx context.Context, who, id string, left *time.Duration) ContextClose {
	c, open, err := s.store.CloseIfSettled(ctx, who, id)
	if err != nil {
		return ContextClose{Context: Context{ID: id}, Error: translate(err, messages{notFound: contextMessages.notFound,
			conflict: "another session holds a task in this context, so it was not closed; the owner can close it with cuejack session close CONTEXT"}).(*Error)}
	}
	return ContextClose{Context: s.closedContext(ctx, who, c, left), OpenTaskIDs: open}
}

// closedContext is a context's view after a close: its workspace says what the
// cleanup would do now, after the turn it waits for.
func (s *Service) closedContext(ctx context.Context, who string, c task.Context, left *time.Duration) Context {
	out := wireContext(c)
	if c.Closed && out.Workspace != nil {
		out.Workspace.CleanupNow = afterTurn(s.cleanupNow(ctx, who, c.ID, c.Workspace, left))
	}
	return out
}

// Accept records the originator's acceptance of a task's report.
func (s *Service) Accept(ctx context.Context, role Role, id string, in OriginatorRequest) (Task, error) {
	if err := require(role, Agent, "accept"); err != nil {
		return Task{}, err
	}
	who, err := originator(role, in.Originator)
	if err != nil {
		return Task{}, err
	}
	out, _, err := s.store.Accept(ctx, who, id)
	if err == nil {
		s.withdrawIfSettled(ctx, out.Originator)
	}
	return wireTask(out, role), translate(err, acceptMessages)
}

// AcceptAt accepts the report of task id for the owner only while the
// task is at the attempt and generation the caller shows, in the
// acceptance's transaction (a paired device's Accept, fenced as its
// cancel). An exact repeat finds the task accepted and returns it.
func (s *Service) AcceptAt(ctx context.Context, role Role, id, attemptID string, generation int64) (Task, error) {
	if err := require(role, Owner, "accept"); err != nil {
		return Task{}, err
	}
	who, err := originator(role, "")
	if err != nil {
		return Task{}, err
	}
	out, _, err := s.store.AcceptTask(ctx, task.AcceptIn{Originator: who, TaskID: id, AttemptID: attemptID, Generation: &generation})
	if errors.Is(err, task.ErrMovedOn) {
		return Task{}, movedOn
	}
	if err == nil {
		s.withdrawIfSettled(ctx, out.Originator)
	}
	return wireTask(out, role), translate(err, acceptMessages)
}

var acceptMessages = messages{
	notFound: taskNotFound,
	conflict: "the task has no report to accept yet",
}

// AcceptTasks accepts each task's report on its own, so one id that fails does
// not stop the others. With Close it then closes each context of an accepted
// task in which no task is still open; the check and the close are one
// transaction.
func (s *Service) AcceptTasks(ctx context.Context, role Role, in AcceptRequest) (Acceptances, error) {
	if err := require(role, Agent, "accept"); err != nil {
		return Acceptances{}, err
	}
	who, err := originator(role, in.Originator)
	if err != nil {
		return Acceptances{}, err
	}
	if len(in.TaskIDs) == 0 || len(in.TaskIDs) > 100 {
		return Acceptances{}, fail(InvalidArgument, "accept needs 1 to 100 task ids")
	}
	out := Acceptances{Tasks: make([]Acceptance, 0, len(in.TaskIDs))}
	var contexts []string
	var settled []string
	// unreported are the tasks that ended without a report, by their line.
	unreported := map[int]task.Task{}
	for _, id := range in.TaskIDs {
		if r, ok, err := s.remoteRef(ctx, who, id); ok {
			// A task another machine runs for the caller: accepted, and its
			// context closed, there.
			a, c := Acceptance{TaskID: id, Error: asError(err)}, (*ContextClose)(nil)
			if err == nil {
				a, c = s.acceptRemote(ctx, who, in.Close, r)
			}
			out.Tasks = append(out.Tasks, a)
			if c != nil {
				out.Contexts = append(out.Contexts, *c)
			}
			continue
		}
		t, already, err := s.store.Accept(ctx, who, id)
		if err == nil && !slices.Contains(settled, t.Originator) {
			settled = append(settled, t.Originator)
		}
		a := Acceptance{TaskID: id, Outcome: Accepted}
		switch {
		case err != nil:
			a.Outcome, a.Error = "", translate(err, acceptMessages).(*Error)
		case already:
			a.Outcome = AlreadyAccepted
		}
		if errors.Is(err, task.ErrConflict) {
			// A task the caller holds that ended without a report has
			// nothing to accept, but its context can still close.
			if e, getErr := s.store.Get(ctx, id); getErr == nil && task.Terminal(e.State) {
				t, err = e, nil
				// Its next call is chosen after any close below.
				unreported[len(out.Tasks)] = e
			}
		}
		if err == nil {
			a.ContextID = t.ContextID
			if !slices.Contains(contexts, t.ContextID) {
				contexts = append(contexts, t.ContextID)
			}
		}
		out.Tasks = append(out.Tasks, a)
	}
	if in.Close {
		start := len(out.Contexts)
		left := s.newCleanupWait()
		for _, id := range contexts {
			out.Contexts = append(out.Contexts, s.closeIfSettled(ctx, who, id, left))
		}
		sharedOnce(out.Contexts[start:])
	}
	for i, e := range unreported {
		// From the context as it is now, after any close.
		why, next := s.continuation(ctx, e)
		out.Tasks[i].Error = refuse(Conflict, "The task ended without a report, so there is nothing to accept"+why, next).(*Error)
	}
	for _, originator := range settled {
		s.withdrawIfSettled(ctx, originator)
	}
	return out, nil
}

// sharedOnce gives a workspace that one call closed several contexts of in the
// line of its last close only. The closes run in order, so that line says the
// state after the call: its cleanup names no context the call closed. Each
// earlier line names that context instead.
func sharedOnce(list []ContextClose) {
	last := map[string]int{}
	for i, c := range list {
		if c.Context.Closed && c.Context.Workspace != nil {
			last[c.Context.Workspace.ID] = i
		}
	}
	for i := range list {
		c := &list[i]
		if c.Context.Closed && c.Context.Workspace != nil && last[c.Context.Workspace.ID] != i {
			c.WorkspaceWith, c.Context.Workspace = list[last[c.Context.Workspace.ID]].Context.ID, nil
		}
	}
}

// Resolve asks the host to resolve a task's uncertain attempt on the owner's
// verification that its work stopped, and returns the host's answer: the task
// waiting for a message (or canceled, if a cancel was requested), a conflict
// while execution processes still run, or unavailable while the host has not
// answered. It is owner-only: nothing an agent sends can clear it.
func (s *Service) Resolve(ctx context.Context, role Role, id string, in ResolveRequest) (Task, error) {
	m := messages{
		invalid:  "resolve needs the task's current generation and evidence (reason) up to 4096 bytes",
		notFound: "task not found",
		conflict: "the task has no uncertain attempt in this generation, or a resolution with different evidence is pending or done",
	}
	if err := require(role, Owner, "resolve"); err != nil {
		return Task{}, err
	}
	if in.Generation == nil {
		return Task{}, translate(task.ErrInvalid, m)
	}
	if t, err := s.store.Get(ctx, id); err == nil && t.Assignee != "" {
		return Task{}, fail(InvalidArgument, "A peer task has no host to resolve with. Close its context to cancel it "+
			"(closed-without-stop-evidence), or, if you know the peer never got it, release its digest (admin release-digest); "+
			"the originator can also delegate again.")
	}
	if _, err := s.store.Resolve(ctx, id, *in.Generation, in.Reason, in.ConfirmStopped); err != nil {
		return Task{}, translate(err, m)
	}
	// The host confirms only once the turn's execution processes are gone;
	// wait briefly for its answer rather than declaring success first.
	wait := task.Wait{Key: task.WakeCommit, Gap: 100 * time.Millisecond, Until: time.Now().Add(resolveWait)}
	confirmed, err := task.Await(ctx, s.store, wait, func(*task.Look) (bool, bool, error) {
		done, refused, err := s.store.ResolutionOutcome(ctx, id, *in.Generation)
		if err == nil && refused != "" {
			err = fail(Conflict, "the host refused the resolution: "+refused)
		}
		return done, done, err
	})
	switch {
	case err != nil:
		return Task{}, translate(err, m)
	case !confirmed:
		return Task{}, fail(Unavailable, "the resolution is recorded but the executor host has not confirmed it yet; repeat the same resolve to read the outcome")
	}
	out, err := s.store.Get(ctx, id)
	return wireTask(out, role), translate(err, m)
}

// resolveWait bounds how long resolve waits for the host, within the
// transport's write deadline.
var resolveWait = 8 * time.Second

// Events pages the ledger's event log, optionally for one task. It spans every
// originator, so it is an owner read.
func (s *Service) Events(ctx context.Context, role Role, taskID string, after int64) ([]Event, error) {
	if err := require(role, Owner, "reading events"); err != nil {
		return nil, err
	}
	list, err := s.store.Events(ctx, taskID, after)
	out := make([]Event, 0, len(list))
	for _, e := range list {
		out = append(out, Event{Sequence: e.Sequence, TaskID: e.TaskID, AttemptID: e.AttemptID, Generation: e.Generation, Kind: e.Kind, Detail: e.Detail, DeviceID: e.DeviceID,
			CreatedAt: e.CreatedAt})
	}
	return out, translate(err, messages{invalid: "cursor must be nonnegative"})
}
