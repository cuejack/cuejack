package menubar

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/display"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/limitsview"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/permissions"
	"github.com/cuejack/cuejack/internal/qr"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// UI is implemented by AppKit; tests can record every effect.
type UI interface {
	IsOpen() bool
	// Ask shows a question in the popover and waits for its answer; false
	// is Cancel, also when the popover closes. Callers use ask.
	Ask(Sheet) bool
	OpenURL(string) bool
	// Guide shows, at the window of System Settings, that Cuejack is to be
	// turned on there, until the daemon has the grant or the window is gone.
	Guide(grant string)
	RequestNotifications()
	Quit()
	Handoff()
}
type Controller struct {
	Client *local.Client
	// Themes keeps the dark theme (ThemeStore).
	Themes ThemeStore
	// Plugins name the harnesses on the screens.
	Plugins *harness.Registry
	// Service uses the same preflight and supervisor path as the CLI.
	Service func(context.Context, string) error
	// InstallPlan says what an install writes and runs, for its question.
	InstallPlan      func(context.Context) (string, error)
	ServiceStatus    func(context.Context) (ServiceSnapshot, error)
	Version          string
	QuitAfterInstall bool
	// FirstStart is the setup of this Mac; without Look there is none.
	FirstStart FirstStart
	// Connect connects one installed agent, or updates it, and nothing else.
	Connect       func(ctx context.Context, harness string) error
	CancelHandoff func()
	// Replaced says that another build stands at this program's path: the menu
	// bar ends with ErrReplaced once its popover is closed and no action runs.
	// nil: it follows none.
	Replaced func() bool
	// Published is called after each update of the worker is out; nil: nobody waits.
	Published func()
	Model     Model
	// Log takes the menu bar's play log; nil writes none.
	Log         *LineLog
	policy      Policy
	observed    observed
	setupAt     time.Time
	setupUnread bool
	start       firstStart
	// asked is the grant the owner is turning on in System Settings, since then.
	asked        string
	askedAt      time.Time
	selectedTask string
	// machineID is this machine's id, for its display name.
	machineID string
	pairing   *PairingView
	// pairingError is why the last request made no code.
	pairingError string
	invitation   *InvitationView
	// questions are the form questions shown here; show publishes the model
	// while an action runs (the worker's), nil in tests.
	questions []*QuestionCard
	show      func()
	// The Tokens page's asked selection and its read times; clock replaces
	// time.Now for the days in tests.
	tokenSel    TokenSelection
	tokenSeq    int64
	tokensAsked bool
	tokensNow   bool
	tokensAt    time.Time
	// The limits document of the Usage tab: the last good one, the number of
	// its last ask and the state of the last read.
	limits       *limitsview.View
	limitsSeq    int64
	limitsNow    bool
	limitsFailed bool
	limitsAt     time.Time
	clock        func() time.Time
	// tablePerson replaces service.PersonName in tests.
	tablePerson func() string
}

// ErrReplaced ends the menu bar and the daemon for another build, with an exit
// code of its own: as a failure, so that the service manager starts that one. A
// Quit and a stop are none.
var ErrReplaced = errors.New("another Cuejack is installed; the service starts it")

// A poll reads the status within statusTimeout; after a failed read, a
// health read within healthTimeout says whether the daemon runs. Every
// later read has its own bound (partTimeout; setupTimeout covers the
// setup read's own 7 s budget), so a slow read never leaves the next ones
// no time. Tests shorten them.
var statusTimeout, healthTimeout, partTimeout, setupTimeout = 12 * time.Second, 3 * time.Second, 5 * time.Second, 10 * time.Second

// Parts of the model a poll reads after the status; a failed read keeps
// the part's last values and names it in Model.Unread.
const (
	PartSettings = "settings"
	PartMacs     = "macs"
	PartGrants   = "grants"
	PartDevices  = "devices"
	PartSetup    = "setup"
	PartService  = "service"
)

// Read faults of a failed status read while the daemon still answers.
const (
	FaultSlow   = "slow"
	FaultFailed = "failed"
	// FaultOlderDaemon and FaultNewerDaemon: the daemon is of another
	// build; nothing of its answer was read.
	FaultOlderDaemon = "older daemon"
	FaultNewerDaemon = "newer daemon"
)

// within runs read with its own bound under parent.
func within[T any](parent context.Context, d time.Duration, read func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(parent, d)
	defer cancel()
	return read(ctx)
}

// errSkipped is a read the poll did not start because a click waits.
var errSkipped = errors.New("not read: a click waits")

// pollSkip is one poll's skip state: from the first check that finds a
// waiting click on, every later read and page is skipped.
type pollSkip struct {
	waiting func() bool
	skipped bool
}

func (p *pollSkip) now() bool {
	if p == nil {
		return false
	}
	if !p.skipped && p.waiting != nil && p.waiting() {
		p.skipped = true
	}
	return p.skipped
}

// gate is checked before each outbound read and page: errSkipped when the
// poll skips.
func (p *pollSkip) gate() error {
	if p.now() {
		return errSkipped
	}
	return nil
}

// Sample visibility when applying an observation, after all blocking reads.
// When waiting says so (a click waits), no further read or page is started:
// each skipped part keeps its last view, including its "not read" mark, and a
// poll with a skipped part makes no item observation. A poll skipped before
// its status read changes nothing.
func (c *Controller) pollVisible(parent context.Context, visible, waiting func() bool) (Model, []Notification) {
	skip := &pollSkip{waiting: waiting}
	if skip.now() {
		return c.Model, nil
	}
	s, err := within(parent, statusTimeout, func(ctx context.Context) (service.Status, error) {
		return c.Client.Status(ctx, service.StatusRequest{Usage: true})
	})
	if err != nil {
		_, healthErr := within(parent, healthTimeout, c.Client.Health)
		// A reachable daemon with a failed snapshot is not a stopping event,
		// nor is a slow one: only a refused connection or a missing socket
		// is offline, and the fresh health read says which.
		var we *local.WireError
		build := errors.As(err, &we)
		online := healthErr == nil || errors.Is(healthErr, local.ErrSlow) || build
		m := c.Model
		m.StatusRead, m.Reading, m.Loading, m.Stale = false, false, false, true
		m.Online, m.Version, m.ReadFault = online, c.Version, ""
		// The words come from the typed fault, never from the error's text.
		switch {
		case build && we.DaemonOlder():
			m.ReadFault = FaultOlderDaemon
		case build:
			m.ReadFault = FaultNewerDaemon
		case online:
			m.ReadFault = FaultFailed
			if errors.Is(err, local.ErrSlow) || errors.Is(healthErr, local.ErrSlow) {
				m.ReadFault = FaultSlow
			}
		}
		c.readServiceStatus(parent, &m, skip.now())
		m.Detail = c.Model.Detail
		m.Conversation = c.Model.Conversation
		m.MCP = c.Model.MCP
		m.Pairing, m.PairingError = c.livePairing(time.Now()), c.pairingError
		m.Invitation = c.liveInvitation(time.Now())
		c.readStart(parent, &m)
		c.Model, c.observed = m, observed{}
		notes := c.policy.Connection(online, visible())
		return m, notes
	}
	c.readQuestions(parent, skip, &s)
	m := Shape(c.Plugins, s)
	c.showQuestions(&m)
	m.LastRead = time.Now().UTC().Format(time.RFC3339)
	m.Version = c.Version
	m.Kept, m.Finished, m.Tokens = c.Model.Kept, followFinished(c.Model.Finished, m.Presentation), c.Model.Tokens
	// The cards' times are worded again at each poll.
	m.Limits = c.presentLimits(c.now())
	unread := func(part string) { m.Unread = append(m.Unread, part) }
	kept := func(part string) {
		if slices.Contains(c.Model.Unread, part) {
			unread(part)
		}
	}
	// The service manager's read starts two children, so a closed popover keeps
	// the last good one: the poll after the opening's "tokens" action reads it.
	c.readServiceStatus(parent, &m, skip.now() || !visible() && c.Model.StatusRead && c.Model.ServiceControls != nil)
	// A failed settings read keeps the last good settings and their
	// revision, never zero values that read as off.
	if skip.now() {
		m.Settings, m.SettingsRead = c.Model.Settings, c.Model.SettingsRead
		kept(PartSettings)
	} else if settings, err := within(parent, partTimeout, c.Client.Settings); err == nil {
		m.Settings, m.SettingsRead = settings, true
	} else {
		m.Settings, m.SettingsRead = c.Model.Settings, c.Model.SettingsRead
		unread(PartSettings)
	}
	// The machine list gives this machine's id, for its name also without a
	// pairing, and each pairing's owner sync state for Settings › Macs and phones.
	if skip.now() {
		if len(s.Machines) > 0 {
			m.Macs, m.Conflicts = c.Model.Macs, c.Model.Conflicts
			kept(PartMacs)
		}
	} else if len(s.Machines) > 0 || c.machineID == "" {
		if list, err := within(parent, partTimeout, c.Client.Machines); err == nil {
			c.machineID = list.Identity.MachineID
			if len(s.Machines) > 0 {
				m.Macs, m.Conflicts = presentMacs(list, time.Now()), presentConflicts(list, time.Now())
			}
		} else if len(s.Machines) > 0 {
			m.Macs, m.Conflicts = c.Model.Macs, c.Model.Conflicts
			unread(PartMacs)
		}
	}
	shapeMachines(c.Plugins, &m, c.machineID, time.Now())
	// The connected agents for Settings: the status has none.
	if skip.now() {
		m.Grants = c.Model.Grants
		kept(PartGrants)
	} else if list, err := within(parent, partTimeout, c.Client.Grants); err == nil {
		m.Grants = presentGrants(list.Grants, time.Now())
	} else {
		m.Grants = c.Model.Grants
		unread(PartGrants)
	}
	// Settings keeps paired devices after their one-time home confirmation.
	if skip.now() {
		m.Devices = c.Model.Devices
		kept(PartDevices)
	} else if list, err := within(parent, partTimeout, c.Client.Devices); err == nil {
		for _, d := range list.Devices {
			if d.RevokedAt == "" {
				m.Devices = append(m.Devices, DevicePresentation{ID: d.ID, Name: d.Name, CreatedAt: d.CreatedAt})
			}
		}
	} else {
		m.Devices = c.Model.Devices
		unread(PartDevices)
	}
	m.DirectAddress = DirectAddress(m.Settings)
	// The task, originator and agent reads feed only the notifications:
	// a failed or skipped one makes the poll incomplete, which notifies
	// nothing.
	complete := c.observed.of(s) || c.readObservations(parent, skip, s)
	// The setup read runs once, then at most once a minute while the popover
	// shows it, for it starts each harness's CLI; its failure stays until the
	// next one answers.
	m.Setup = c.Model.Setup
	if !skip.now() && (c.setupAt.IsZero() || visible() && time.Since(c.setupAt) >= time.Minute || foldersIn(c.Model.Setup, permissions.Waiting) != nil || c.asking() || s.Run != c.Model.Setup.Run && !c.setupUnread) {
		c.setupAt = time.Now()
		setup, err := within(parent, setupTimeout, func(ctx context.Context) (service.Setup, error) {
			return c.Client.Setup(ctx, service.SetupRequest{})
		})
		if c.setupUnread = err != nil; err == nil {
			m.Setup = setup
		}
	}
	if c.setupUnread {
		unread(PartSetup)
	}
	c.readStart(parent, &m)
	m.Detail = c.Model.Detail
	m.Conversation = c.Model.Conversation
	m.MCP = c.Model.MCP
	m.Pairing, m.PairingError = c.livePairing(time.Now()), c.pairingError
	m.Invitation = c.liveInvitation(time.Now())
	if c.selectedTask != "" {
		// A failed read keeps the last detail and marks it; a skipped one
		// changes nothing.
		if detail, err := within(parent, partTimeout, func(ctx context.Context) (TaskPage, error) { return c.readDetail(ctx, c.selectedTask, skip) }); err == nil {
			m.Detail = detail
		} else if kept, ok := m.Detail.(TaskPage); ok && !skip.skipped {
			kept.Unread = true
			m.Detail = kept
		}
	}
	c.Model = m
	open := visible()
	notes := c.policy.Connection(true, open)
	// Any skipped part, also one after the observation reads (setup, the
	// detail), makes the poll incomplete.
	if complete && !skip.skipped {
		notes = c.policy.Observe(s, true, open, c.observed.tasks, c.observed.live)
	} else {
		c.observed = observed{} // nobody was told of them
	}
	return m, notes
}

// observedFor bounds how long one complete read of the lists serves, for what
// only time changes (a waiter that falls silent).
const observedFor = time.Minute

// observed is the last complete read of the lists behind the notifications,
// with the status that it followed; the zero value is none.
type observed struct {
	run, revision string
	commits       int64
	at            time.Time
	tasks         []service.Task
	live          map[string]bool
}

// of says whether the lists still hold with status s: the same daemon run,
// ledger and revision, and not too old.
func (o observed) of(s service.Status) bool {
	return o.revision != "" && o.run == s.Run && o.commits == s.Commits && o.revision == s.Revision && time.Since(o.at) < observedFor
}

// readObservations reads the tasks, the pull originators and the agents for
// the notifications into c.observed; false when one read failed or was skipped
// (each read and page is checked first).
func (c *Controller) readObservations(parent context.Context, skip *pollSkip, s service.Status) bool {
	complete, at := true, time.Now()
	observations := livenessEvidence{}
	tasks, err := within(parent, partTimeout, func(ctx context.Context) ([]service.Task, error) {
		var out []service.Task
		for cursor := ""; ; {
			if err := skip.gate(); err != nil {
				return nil, err
			}
			page, err := c.Client.Tasks(ctx, service.TasksQuery{Cursor: cursor})
			if err != nil {
				return nil, err
			}
			out = append(out, page.Tasks...)
			if cursor = page.NextCursor; cursor == "" {
				return out, nil
			}
		}
	})
	if err != nil {
		complete = false
	}
	// Pull liveness is explicit. Push session observations are authoritative
	// only when the roster reports a known status; missing is unknown.
	if _, err := within(parent, partTimeout, func(ctx context.Context) (struct{}, error) {
		for cursor := ""; ; {
			if err := skip.gate(); err != nil {
				return struct{}{}, err
			}
			regs, err := c.Client.Originators(ctx, "", cursor)
			if err != nil {
				return struct{}{}, err
			}
			for _, r := range regs.Originators {
				if r.Kind == "pull" {
					observations.add(r.Originator, r.Live, true)
				}
			}
			if cursor = regs.NextCursor; cursor == "" {
				return struct{}{}, nil
			}
		}
	}); err != nil {
		complete = false
	}
	if agents, e := within(parent, partTimeout, func(ctx context.Context) (service.AgentList, error) {
		if err := skip.gate(); err != nil {
			return service.AgentList{}, err
		}
		return c.Client.Agents(ctx, service.AgentsRequest{Scope: service.ScopeMachine, Gone: true})
	}); e == nil {
		observations.agents(agents.Agents)
	} else {
		complete = false
	}
	c.observed = observed{}
	if complete {
		c.observed = observed{run: s.Run, commits: s.Commits, revision: s.Revision, at: at, tasks: tasks, live: observations.known()}
	}
	return complete
}

func (c *Controller) Handle(ctx context.Context, raw []byte, ui UI) error {
	a, err := DecodeAction(raw)
	if err != nil {
		return err
	}
	// A hide or its undo asks nothing more: the press in the open popover is enough.
	if a.Action != "hide" && a.Action != "unhide" && !ui.IsOpen() {
		return errors.New("open the popover before using its controls")
	}
	reason := a.Reason
	if reason == "" {
		reason = "Owner decision in Cuejack menu bar"
	}
	switch a.Action {
	case "dismiss":
		c.selectedTask = ""
		c.Model.Detail, c.Model.Kept = nil, nil
		return nil
	case "refresh":
		// An explicit Retry reads a failed Setup now; routine polls keep its
		// once a minute.
		if c.setupUnread {
			c.setupAt = time.Time{}
		}
		c.tokensNow = c.tokensAsked
		c.limitsNow = c.limitsNow || c.limitsFailed
		return nil
	case "tokens":
		return c.askTokens(a)
	case "quit":
		ui.Quit()
		return nil
	case "notifications":
		ui.RequestNotifications()
		return nil
	case "start-look", "start-run", "start-leave", "start-open", "start-continue":
		return c.startAction(ctx, a.Action, ui)
	case "connect":
		err := c.Connect(ctx, a.ID)
		c.setupAt = time.Time{}
		return err
	case "service-install", "service-start", "service-restart":
		if c.start.work == StartRunning {
			return errors.New("the setup of this Mac runs; wait for its end")
		}
		verb := a.Action[len("service-"):]
		if c.Service == nil || verb == "install" && c.InstallPlan == nil {
			return errors.New("service controls are unavailable")
		}
		if verb == "install" {
			plan, err := c.InstallPlan(ctx)
			if err != nil {
				return err
			}
			if !ask(ui, installSheet(plan)) {
				return nil
			}
		}
		runCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		err := c.Service(runCtx, verb)
		if err == nil && verb == "install" && c.QuitAfterInstall {
			ui.Handoff()
		}
		return err
	case "hide", "unhide":
		return c.Client.HideSessions(ctx, service.HideSessionsRequest{Agents: a.IDs, Undo: a.Action == "unhide"})
	case "agent-remove":
		// A connected agent's handle hides with no confirmation: the
		// section offers Undo, and its next call shows it again.
		_, err := c.Client.ForgetAgent(ctx, service.ForgetAgentRequest{Agent: a.ID, Scope: service.ScopeMachine})
		return err
	case "agent-unhide":
		_, err := c.Client.UnhideAgent(ctx, service.AgentRequest{Agent: a.ID})
		return err
	case "conversation":
		page, err := c.Client.Conversation(ctx, a.ID, a.Text)
		if err != nil {
			return err
		}
		c.Model.Conversation = &page
		return nil
	case "task":
		detail, err := c.readDetail(ctx, a.ID, nil)
		if err != nil {
			return err
		}
		c.selectedTask = a.ID
		c.Model.Detail = detail
		return nil
	case "approve":
		approval, err := c.Client.Approval(ctx, "", a.ID)
		if err != nil {
			return err
		}
		if approval.State != "pending" {
			return errors.New("the approval is no longer pending")
		}
		var options []service.StatusOption
		if err := json.Unmarshal(approval.Options, &options); err != nil {
			return errors.New("cannot read the current approval options")
		}
		i := slices.IndexFunc(options, func(o service.StatusOption) bool { return o.ID == a.Option })
		if i < 0 {
			return errors.New("the option is not offered by this approval")
		}
		// A one-time refusal runs nothing and lasts for nothing: it asks
		// nothing. Every other option shows the full request first, never
		// the status summary alone.
		if options[i].Kind != "reject_once" {
			record, err := wholeRecord(approval, "cuejack approval show")
			if err != nil {
				return err
			}
			if !ask(ui, approvalSheet(approval, options, options[i], c.executorOf(approval.TaskID), record)) {
				return nil
			}
		}
		_, err = c.Client.Decide(ctx, a.ID, service.DecideRequest{Option: a.Option, Reason: reason})
		return c.recorded(attention.Approval, a.ID, err)
	case "question-open":
		return c.openQuestion(a.ID, *a.Value)
	case "question-answer":
		return c.answerQuestion(ctx, a, false)
	case "question-accept", "question-decline":
		if a.Action == "question-decline" && c.question(a.ID) != nil {
			return c.answerQuestion(ctx, a, true)
		}
		q, err := c.Client.Question(ctx, "", a.ID)
		if err != nil {
			return err
		}
		if q.Mode != "url" {
			return errors.New("a form question is answered in its card")
		}
		u, err := url.Parse(q.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return errors.New("the question URL is invalid")
		}
		link := u.String()
		if ReviewText(link) != link {
			return errors.New("the question URL contains control characters")
		}
		if a.Action == "question-accept" {
			if !ask(ui, linkSheet(c.executorOf(q.TaskID), q.Message, link)) {
				return nil
			}
			if !ui.OpenURL(link) {
				return errors.New("cannot open the question URL")
			}
		}
		_, err = c.Client.Answer(ctx, a.ID, service.AnswerRequest{Decline: a.Action == "question-decline", Reason: reason})
		return c.recorded(attention.Question, a.ID, err)
	case "task-stop":
		// Read the task again: it must still be open in the generation the
		// page showed.
		t, err := c.Client.Task(ctx, a.ID, service.TaskQuery{})
		if err != nil {
			return err
		}
		switch t.State {
		case "completed", "failed", "canceled", "rejected":
			return errors.New("the task already ended")
		}
		if t.Generation != *a.Generation {
			return errors.New("the task changed; review it again")
		}
		title := t.Title
		if title == "" {
			title = t.ID
		}
		// A swarm's parent stops the whole swarm.
		reason := "Owner stopped the task in the Cuejack menu bar."
		if len(t.Members) > 0 {
			reason = "Owner stopped the swarm in the Cuejack menu bar."
		}
		if !ask(ui, stopSheet(title, len(t.Members))) {
			return nil
		}
		_, err = c.Client.Cancel(ctx, a.ID, service.CancelRequest{Reason: reason, AttemptID: t.AttemptID, Generation: a.Generation})
		return err
	case "accept":
		// Only a swarm's parent is accepted here: read it
		// again; it must have its report, not yet accepted, in the
		// generation the page showed.
		t, err := c.Client.Task(ctx, a.ID, service.TaskQuery{})
		if err != nil {
			return err
		}
		if len(t.Members) == 0 || t.Report == nil || t.Report.AcceptedAt != "" || t.Generation != *a.Generation {
			return errors.New("the swarm changed; review it again")
		}
		title := t.Title
		if title == "" {
			title = t.ID
		}
		if !ask(ui, acceptSheet(title, len(t.Members))) {
			return nil
		}
		_, err = c.Client.Accept(ctx, a.ID, service.OriginatorRequest{})
		return err
	case "resolve":
		t, err := c.Client.Task(ctx, a.ID, service.TaskQuery{Activity: 20})
		if err != nil {
			return err
		}
		// The fact that offers it: the current attempt has no known end, also
		// after its report. The assignee's session has no host to resolve with.
		unresolved := slices.ContainsFunc(t.Attempts, func(x service.Attempt) bool { return x.ID == t.AttemptID && x.Phase == task.PhaseUncertain })
		if !unresolved || t.Assignee != "" || t.Generation != *a.Generation {
			return errors.New("the uncertain task changed; review it again")
		}
		record, err := wholeRecord(t, "cuejack task show")
		if err != nil {
			return err
		}
		if !ask(ui, resolveSheet(cmp.Or(t.Title, t.ID), a.Reason, a.ConfirmStopped, record)) {
			return nil
		}
		_, err = c.Client.Resolve(ctx, a.ID, service.ResolveRequest{Generation: a.Generation, Reason: a.Reason, ConfirmStopped: a.ConfirmStopped})
		return c.recorded(attention.Resolve, a.ID, err)
	case "relay-key":
		// Read the request again: it must still wait, with the key shown.
		list, err := c.Client.RelayKeyRequests(ctx)
		if err != nil {
			return err
		}
		var found *service.RelayKeyRequest
		for i := range list {
			if list[i].ID == a.ID && list[i].Key == a.Key {
				found = &list[i]
			}
		}
		if found == nil {
			return errors.New("this relay key no longer waits; refresh the list")
		}
		if !ask(ui, relayKeySheet(*found)) {
			return nil
		}
		_, err = c.Client.ConfirmRelayKey(ctx, found.ID, found.Key)
		return err
	case "enroll":
		// The device names itself when it pairs.
		en, err := c.Client.EnrollDevice(ctx, service.EnrollRequest{})
		c.pairingError = ""
		if refused, ok := errors.AsType[*service.Error](err); ok && refused.Code == service.Unavailable {
			// No route to this Mac, so no code: the row says why.
			c.pairingError = refused.Message
		}
		c.Model.PairingError = c.pairingError
		if c.pairingError != "" {
			return nil
		}
		if err != nil {
			return err
		}
		c.pairing = NewPairingView(en)
		c.Model.Pairing = c.pairing
		return nil
	case "device-revoke":
		// Read the list again: the device must still be paired.
		list, err := c.Client.Devices(ctx)
		if err != nil {
			return err
		}
		var found *service.Device
		var names []string
		for i, d := range list.Devices {
			if d.RevokedAt != "" {
				continue
			}
			if names = append(names, d.Name); d.ID == a.ID {
				found = &list.Devices[i]
			}
		}
		if found == nil {
			return errors.New("this device is no longer paired; refresh the list")
		}
		if !ask(ui, revokeSheet(found.Name, dated("paired", found.CreatedAt), "pair it with a new code", idAmong(names, found.Name, found.ID))) {
			return nil
		}
		_, err = c.Client.RevokeDevice(ctx, found.ID)
		return err
	case "pairing-done":
		c.pairing = nil
		c.Model.Pairing = nil
		return nil
	case "open-to-agents":
		// The reach switch: read when the daemon starts.
		if *a.Value && !ask(ui, openSheet()) {
			return nil
		}
		_, err = c.Client.UpdateSettings(ctx, service.SettingsPatch{Revision: a.Revision, CloudIngress: a.Value})
		return err
	case "keep-activity":
		// A shorter retention deletes more, at once: confirm it.
		old := c.Model.Settings.ActivityRetention()
		if *a.Days != 0 && (old == 0 || *a.Days < old) && !ask(ui, activitySheet(*a.Days)) {
			return nil
		}
		_, err = c.Client.UpdateSettings(ctx, service.SettingsPatch{Revision: a.Revision, ActivityRetentionDays: a.Days})
		return err
	case "keep-awake":
		// The keeper follows the setting within 2 s.
		v := "off"
		if *a.Value {
			v = "onPower"
		}
		_, err = c.Client.UpdateSettings(ctx, service.SettingsPatch{Revision: a.Revision, KeepAwake: &v})
		return err
	case "orbit":
		// This Mac's menu bar only; nothing else reads it.
		_, err = c.Client.UpdateSettings(ctx, service.SettingsPatch{Revision: a.Revision, Orbit: a.Value})
		return err
	case "menubar-motion":
		// This Mac's menu bar only.
		_, err = c.Client.UpdateSettings(ctx, service.SettingsPatch{Revision: a.Revision, MenuBarMotion: &a.Text})
		return err
	case "setup-check":
		return c.checkFolders(ctx)
	case "setup-ask":
		return c.askGrant(ctx, a.Text, ui)
	case "open-pane":
		// Only a pane the last setup read named opens.
		if !slices.Contains(setupPanes(c.Model.Setup), a.Text) {
			return errors.New("this System Settings pane is not in the setup read")
		}
		if !ui.OpenURL(a.Text) {
			return errors.New("cannot open System Settings")
		}
		return nil
	case "workspace-kept":
		c.openKept(ctx, a.ID)
		return nil
	case "workspace-remove":
		return c.removeKept(ctx, a.ID, ui)
	case "finished":
		c.openFinished(ctx, a.ID, a.Path, *a.Value)
		return nil
	case "finished-close":
		return c.closeFinished(ctx, ui)
	case "keep":
		// Only contexts created later take the change.
		_, err = c.Client.UpdateSettings(ctx, service.SettingsPatch{Revision: a.Revision, KeepExecutorSessions: a.Value})
		return err
	case "nested":
		_, err = c.Client.UpdateSettings(ctx, service.SettingsPatch{Revision: a.Revision, NestedDelegation: a.Value})
		return err
	case "invitation-done":
		c.invitation = nil
		c.Model.Invitation = nil
		return nil
	case "table-create", "table-join", "table-invite", "table-seat", "table-close", "table-leave":
		return c.tableAction(ctx, a, ui)
	case "connection-decide", "grant-scope", "grant-revoke":
		return c.connectionAction(ctx, a, ui)
	case "sync-use-mine", "sync-dismiss":
		return c.resolveConflict(ctx, a)
	case "machine-rename":
		return c.rename(ctx, a.ID, a.Text)
	case "workspace":
		no := false
		_, err = c.Client.CreateWorkspace(ctx, service.WorkspaceCreateRequest{Cwd: a.Path, Name: filepath.Base(a.Path), Worktree: &no})
		return err
	}
	return errors.New("unsupported action")
}

// recorded ends the need (needOver) whose answer the daemon took; with an error
// it still waits.
func (c *Controller) recorded(kind, id string, err error) error {
	if err == nil {
		c.Model.needOver(kind, id)
	}
	return err
}

// TaskPage is the menu bar's task detail: the task, its raw A2A state for the
// page's controls, and its Now lines.
type TaskPage struct {
	service.TaskDetail
	RawState string               `json:"rawState"`
	Now      []service.StatusLine `json:"now"`
	// ReadAt is when the page was read. Unread: a later read failed, so the
	// page shows what it had and offers no action.
	ReadAt string `json:"readAt"`
	Unread bool   `json:"unread,omitempty"`
	// PageValue is the page's cards, Link its own in its branch's chain;
	// Swarm, on a swarm's parent, its members and their cards (decide).
	ownerview.PageValue
	Link  ownerview.TaskCard           `json:"link"`
	Swarm *ownerview.SwarmPresentation `json:"swarm,omitempty"`
}

// decide gives page d its cards.
func (d *TaskPage) decide(plugins *harness.Registry) {
	d.Title = cmp.Or(d.Title, service.Title(d.Brief))
	d.PageValue, d.Link, d.Swarm = ownerview.PageCards(plugins, d.TaskDetail, d.RawState)
}

// A poll's skip (nil outside a poll) is checked before each of its reads.
func (c *Controller) readDetail(ctx context.Context, id string, skip *pollSkip) (TaskPage, error) {
	if err := skip.gate(); err != nil {
		return TaskPage{}, err
	}
	detail, err := c.Client.Task(ctx, id, service.TaskQuery{Activity: 20})
	if err != nil {
		return TaskPage{}, err
	}
	if err := skip.gate(); err != nil {
		return TaskPage{}, err
	}
	now, err := c.Client.TaskNow(ctx, id)
	if err != nil {
		return TaskPage{}, err
	}
	page := TaskPage{TaskDetail: detail, RawState: detail.State, Now: now, ReadAt: time.Now().UTC().Format(time.RFC3339)}
	accepted := detail.Report != nil && detail.Report.AcceptedAt != ""
	page.State = display.WithTurn(display.TaskState(detail.State, detail.Reason, accepted), detail.Turn)
	page.decide(c.Plugins)
	return page, nil
}

// readServiceStatus reads the service manager. A failed read keeps the last
// summary and names PartService in Unread; its error text never reaches the
// model, and Install and Start stay unknown. A skipped read keeps the last
// view and its mark.
func (c *Controller) readServiceStatus(parent context.Context, m *Model, skip bool) {
	m.ServiceControls = nil
	m.Unread = slices.DeleteFunc(slices.Clone(m.Unread), func(p string) bool { return p == PartService })
	if c.ServiceStatus == nil {
		return
	}
	if skip {
		m.Service, m.ServiceControls = c.Model.Service, c.Model.ServiceControls
		if slices.Contains(c.Model.Unread, PartService) {
			m.Unread = append(m.Unread, PartService)
		}
		return
	}
	snapshot, err := within(parent, partTimeout, c.ServiceStatus)
	if err != nil {
		m.Service = c.Model.Service
		m.Unread = append(m.Unread, PartService)
		return
	}
	m.Service = snapshot.Summary
	controls := snapshot.Controls()
	m.ServiceControls = &controls
}

// NewPairingView is an enrollment as the menu bar shows it.
func NewPairingView(en service.Enrollment) *PairingView {
	return &PairingView{Code: en.Code, ExpiresAt: en.ExpiresAt, Text: en.Pairing, QR: qrRows(en.Pairing), Relay: en.Relay}
}

// qrRows is text's QR code as rows of modules ("1" dark), without the
// quiet zone; nil when the text does not fit one.
func qrRows(text string) []string {
	symbol, err := qr.Encode([]byte(text))
	if err != nil {
		return nil
	}
	var out []string
	for _, row := range symbol {
		b := make([]byte, len(row))
		for i, dark := range row {
			b[i] = '0'
			if dark {
				b[i] = '1'
			}
		}
		out = append(out, string(b))
	}
	return out
}

// livePairing is the pairing view while its code works: at its expiry,
// or with an expiry that cannot be read, it goes.
func (c *Controller) livePairing(now time.Time) *PairingView {
	if c.pairing == nil {
		return nil
	}
	if at, err := time.Parse(time.RFC3339Nano, c.pairing.ExpiresAt); err != nil || !now.Before(at) {
		c.pairing = nil
	}
	return c.pairing
}

// setupPanes are the System Settings panes the setup read names: each
// used folder's and the background item's.
func setupPanes(s service.Setup) []string {
	if s.Permissions == nil {
		return nil
	}
	out := []string{s.Permissions.Background.Pane}
	for _, f := range s.Permissions.Folders {
		out = append(out, f.Pane)
	}
	return out
}

// foldersIn are the paths of the folders the setup read gives in one of
// states.
func foldersIn(s service.Setup, states ...string) []string {
	if s.Permissions == nil {
		return nil
	}
	var out []string
	for _, f := range s.Permissions.Folders {
		if slices.Contains(states, f.State) && f.Path != "" {
			out = append(out, f.Path)
		}
	}
	return out
}

// checkFolders is Settings' Check: the setup read with a check of each folder that
// the last read gives as used and not checked, and again of one that was refused or
// could not be read; only those paths, never one from the page. A check can make
// macOS ask the owner on screen; one still
// running past the read's budget is waiting, and the next polls read Setup
// until none waits.
func (c *Controller) checkFolders(ctx context.Context) error {
	return c.checkSetup(ctx, foldersIn(c.Model.Setup, permissions.NotChecked, permissions.Denied, permissions.Unreadable))
}

// checkSetup is the setup read with check, when there is any.
func (c *Controller) checkSetup(ctx context.Context, check []string) error {
	if len(check) == 0 {
		return nil
	}
	setup, err := within(ctx, setupTimeout, func(ctx context.Context) (service.Setup, error) {
		return c.Client.Setup(ctx, service.SetupRequest{Check: check})
	})
	c.setupAt = time.Now()
	if err == nil && setup.Permissions == nil {
		err = errors.New("the daemon gave none")
	}
	if c.setupUnread = err != nil; err != nil {
		return fmt.Errorf("the permissions were not read: %w", err)
	}
	c.Model.Setup = setup
	return nil
}

// askGrant has the daemon ask macOS for a permission: what counts is what its
// agents get. The folders' answer is a dialog; every other one, a grant of the
// setup read, is a switch in System Settings, which opens there with the guide.
func (c *Controller) askGrant(ctx context.Context, id string, ui UI) error {
	if id == "folders" {
		return c.checkSetup(ctx, foldersIn(c.Model.Setup, permissions.NotUsed, permissions.NotChecked, permissions.Denied, permissions.Unreadable))
	}
	if err := c.checkSetup(ctx, []string{id}); err != nil {
		return err
	}
	grants := c.Model.Setup.Permissions.Grants
	i := slices.IndexFunc(grants, func(g service.SystemGrant) bool { return g.ID == id })
	if i < 0 {
		return errors.New("no such permission")
	}
	if grants[i].State == service.GrantAllowed {
		return nil
	}
	c.asked, c.askedAt = id, time.Now()
	if !ui.OpenURL(grants[i].Pane) {
		return errors.New("cannot open System Settings")
	}
	ui.Guide(id)
	return nil
}

// asking: the owner may be turning a grant on now, so each poll reads it.
func (c *Controller) asking() bool {
	p := c.Model.Setup.Permissions
	return c.asked != "" && time.Since(c.askedAt) < 3*time.Minute && (p == nil || !p.Allows(c.asked))
}
