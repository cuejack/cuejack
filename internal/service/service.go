// Package service owns Cuejack's operations and their authority. Transports
// (the HTTP sockets today, MCP later) decode requests, pass the role their
// connection carries and encode results; they hold no operation policy.
package service

import (
	"cmp"
	"context"
	"crypto/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/awake"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/permissions"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/table"
	"github.com/cuejack/cuejack/internal/task"
)

// Role is the authority of a caller. A transport assigns it from the socket a
// request arrived on; no request field can raise it.
type Role int

const (
	Agent Role = iota + 1
	Owner
)

func (r Role) String() string {
	switch r {
	case Agent:
		return "agent"
	case Owner:
		return "owner"
	}
	return "unknown"
}

// require rejects callers below min. The owner role includes every agent
// operation. An unset role is a transport bug and is denied.
func require(role, min Role, operation string) error {
	if role != Agent && role != Owner {
		return fail(PermissionDenied, "caller role is unknown")
	}
	if role < min {
		return fail(PermissionDenied, operation+" is owner-only; use the owner socket")
	}
	return nil
}

type Service struct {
	// run names this run of the daemon (Status.Run).
	run string
	// cleanupWait bounds newCleanupWait.
	cleanupWait time.Duration
	// afterRows, set only by tests, runs in the branches view after its rows
	// are read and before the contexts are.
	afterRows func()
	// budgetNow, set only by tests, is the monotonic clock of operation budgets
	// (monotonic, budget); beforeFit, set only by tests, runs in the session
	// view before it fits its answer.
	budgetNow func() time.Time
	beforeFit func()
	// afterHandoffKeyMiss runs after a handoff's first key lookup found
	// nothing (tests hold a request there).
	afterHandoffKeyMiss func()
	// streamOpened, set only by tests, runs after a stream is registered,
	// before its first read.
	streamOpened func()
	store        *task.Store
	// streams are the open MCP Events push streams (events.go).
	streams streams
	// held are the uploads and the files other machines pushed, for the
	// request that names them (files.go).
	held heldFiles
	// waits are the pairings whose import waits for room for files.
	waits waits
	// clock is the wall clock of schedule operations; nil reads the
	// system's (now).
	clock func() time.Time
	// profiles is the owner's executor configuration (provider envelopes
	// and effective profiles), loaded again when its file changes; read it
	// once per operation with cfg.
	profiles *host.ProfilesFile
	plugins  *harness.Registry
	cards    CardDrawer // SetCards
	// worktreeRoot holds context worktrees for profiles that name no root.
	worktreeRoot string
	// reports holds the pull sessions asked to report their activity now:
	// originator -> when. It lives in memory; a request lost on restart
	// only leaves a show with the last report.
	reports sync.Map
	// memory counts the changes of the status that no commit shows.
	memory memoryRevision
	// catalogs refreshes provider catalogs; nil when the daemon runs no
	// discovery (tests), and listings show what the ledger has.
	catalogs Catalogs
	// builds shares one build of the status among the owner's readers,
	// machineBuilds one among the paired machines'.
	builds, machineBuilds statusBuilds
	// steerWait bounds how long message waits for its steer's outcome
	// before it answers with the steer still pending.
	steerWait time.Duration
	// remoteWait, viewPoll, reportWait, linkReport, statusBuild,
	// statusRebuild, inputTimeout and viewWait are the product bounds of
	// the same names unless a test shortened them (SetWaits).
	remoteWait, viewPoll, reportWait, linkReport time.Duration
	statusBuild, statusRebuild, inputTimeout     time.Duration
	viewWait                                     int
	// mcp is the MCP era of each originator's last call.
	mcp mcpUses
	// replies are the conversations' last known replies.
	replies lastReplies
	// giving are the owner inputs on their way to their sessions.
	giving givingInputs
	// calls are the sessions of tool calls that are on their way.
	calls callSessions
	// repositories caches the repository key of a workspace's repository
	// path (repositoryOf).
	repositories sync.Map
	// setup is the composition root's part of the setup read; folders
	// checks its folders, one check per folder at a time.
	setup   SetupOptions
	folders *permissions.Checker
	probes  *flight[SetupIntegration]
	// usage is the daemon's usage table, in memory only.
	usage  *usageTable
	prices *price.Manager
	// localZone replaces the process's local zone in usage reads
	// (SetLocalZone); nil: the process's.
	localZone atomic.Pointer[usageZone]
	// fed is the daemon's federation setup (federation.md).
	fed Federation
	// links are the pairings' kept transports.
	linkMu sync.Mutex
	links  map[string]*fedLink
	// reached orders the outcomes that link records: pairing id -> start of the
	// newest call whose health answered. Calls in flight end with the process,
	// so memory holds it.
	reachedMu sync.Mutex
	reached   map[string]time.Time
	// deviceChannels is the RC server's record of the devices' channels; nil
	// lists none.
	deviceChannels DeviceChannels
	// outbox runs the drains of the held sends and messages.
	outbox outbox
	// tables is the daemon's Tables runtime (tables.md); nil answers
	// unavailable.
	tables *table.Runtime
	// phones is how the daemon serves its paired devices.
	phones Phones
	// views is the owner's view of each paired machine, in memory only.
	views machineViews
	// pairWake wakes the pairing loop (RunPairings).
	pairWake chan struct{}
	// retentionWake asks the activity retention loop for a run now
	// (RunActivityRetention).
	retentionWake chan struct{}
	// retentionRun is the last finished run of the retention (Runtime).
	retentionMu  sync.Mutex
	retentionRun *RetentionRun
	// activityBudget is task.ActivityBudget; a test sets a small one.
	activityBudget  int64
	runningSettings *Settings
	// beforeMachineNameWrite runs after name resolution and before the
	// owner write (tests).
	beforeMachineNameWrite func()
	// afterExecutorScope runs after the caller's scope is read in the
	// task snapshot (tests interleave claims through a second connection).
	afterExecutorScope func()
	// afterTaskRows runs in a task view's snapshot after its attempts and
	// their usage rows are read, before its usage total (tests commit a
	// turn end through a second connection).
	afterTaskRows func()
	// pollRead runs before each read of a poll (tests count them).
	pollRead func()
	// answerBuilt runs when a local delegate answer is built (tests count
	// them).
	answerBuilt func()
	// findLauncher reads a process's launcher; nil is launcher.Find
	// (tests replace it).
	findLauncher func(context.Context, int) string
	// withdrawals holds the originators with a withdrawal running; the
	// value asks it to withdraw once more (hooks.go).
	withdrawMu  sync.Mutex
	withdrawals map[string]bool
	// loads are the open loads of Loader relay connections (loads.go).
	loads loads
	// purger runs session purges (purge.go); nil without an executor.
	purger Purger
	// holder hands a followUp to its host at admission (tasks.go); nil
	// without an executor.
	holder FollowUpHolder
	// sleepers says whether a context's executor adapter sleeps and takes
	// pre-wakes; nil without an executor.
	sleepers Sleepers
	// hosts is the driver's view of the executor hosts for the runtime
	// health (runtime.go); nil without an executor.
	hosts Hosts
	// pusher is the push worker (push.go); nil without one.
	pusher PushRuntime
	// prompts are the attached sessions' open prompts, in memory only
	// (prompts.go).
	prompts promptBook
	// approvalsSeen: the monotonic end of each pending approval's
	// AgentWindow.
	approvalsSeen approvalsSeen
	// connections are the agents' consents that wait for the owner,
	// in memory only (connections.go).
	connections connectionBook
	// cloudURL is the cloud ingress's connector URL; "" while it is off.
	cloudURL string
	// keepAwake reports the daemon's keep-awake state; nil without a keeper.
	keepAwake func() awake.View
	// portsTaken reads the saved ports that another program has (SetPortsTaken).
	portsTaken func() []PortTaken
}

// Sleepers is the driver's view of sleeping executors: whether a context's
// adapter sleeps, the pre-wake counts by signal, and the pre-wake of a sleeping
// one. Prewake leaves an executor not marked asleep alone. Awake is why an idle
// one past its window stays awake, or nil.
type Sleepers interface {
	Asleep(contextID string) bool
	Awake(contextID string) *host.AwakeReason
	Prewake(contextID, signal string)
	Prewakes() map[string]host.PrewakeCount
}

// awake is why an idle executor past its sleep window stays awake, or nil for
// any other agent or state.
func (s *Service) awake(a task.Agent, status string) *host.AwakeReason {
	if a.Kind != task.KindExecutor || status != task.StatusIdle || s.sleepers == nil {
		return nil
	}
	return s.sleepers.Awake(a.NativeKey)
}

// SetSleepers sets where the status learns which executors' adapters sleep, the
// driver's last observation, and where pre-wakes go.
func (s *Service) SetSleepers(sl Sleepers) { s.sleepers = sl }

// prewake asks the driver to pre-wake the context's executor when it sleeps.
func (s *Service) prewake(contextID, signal string) {
	if s.sleepers != nil {
		s.sleepers.Prewake(contextID, signal)
	}
}

// SetKeepAwake sets where the status learns whether the daemon keeps the Mac
// awake.
func (s *Service) SetKeepAwake(view func() awake.View) { s.keepAwake = view }

// DefaultSteerWait is how long message waits for the host to answer a
// steer before its receipt says the steer is still pending.
const DefaultSteerWait = 5 * time.Second

// SetSteerWait sets how long message waits for a steer's outcome.
func (s *Service) SetSteerWait(d time.Duration) { s.steerWait = d }

// Waits shortens product bounds for tests whose claim does not depend on their
// length; a zero field keeps the product value.
type Waits struct {
	// Remote replaces remoteWait (8 s), the bound of one call that
	// reaches another machine and of the usage peers' answers.
	Remote time.Duration
	// ViewPoll replaces viewPoll (10 s), how often a pairing without the
	// view scope reads health.
	ViewPoll time.Duration
	// Report replaces reportWait (2 s), how long a read waits for a pull
	// session to report its activity; LinkReport replaces linkReport
	// (1 s), the same wait in a paired machine's read.
	Report, LinkReport time.Duration
	// StatusBuild replaces StatusBuild (3 s), the bound of a status
	// read's live reads; StatusRebuild replaces statusRebuild (5 s), how
	// often a waiting status read builds the snapshot without a change.
	StatusBuild, StatusRebuild time.Duration
	// Input replaces inputTimeout (10 s), how long a push session is
	// given to take an owner's input or stop.
	Input time.Duration
	// ViewWait replaces viewWait (20 s), how long one status read of a
	// paired machine waits for a new revision; whole seconds.
	ViewWait time.Duration
}

// SetWaits sets the bounds that w names (tests).
func (s *Service) SetWaits(w Waits) {
	s.remoteWait = cmp.Or(w.Remote, s.remoteWait)
	s.viewPoll = cmp.Or(w.ViewPoll, s.viewPoll)
	s.reportWait = cmp.Or(w.Report, s.reportWait)
	s.linkReport = cmp.Or(w.LinkReport, s.linkReport)
	s.statusBuild = cmp.Or(w.StatusBuild, s.statusBuild)
	s.statusRebuild = cmp.Or(w.StatusRebuild, s.statusRebuild)
	s.inputTimeout = cmp.Or(w.Input, s.inputTimeout)
	if w.ViewWait > 0 {
		s.viewWait = max(1, int(w.ViewWait/time.Second))
	}
}

// Catalogs keeps provider catalogs fresh (internal/discovery). Ensure starts
// a refresh when one is due, without waiting, and says the catalog's state.
type Catalogs interface {
	Ensure(provider string) (refreshing, stale bool)
}

// SetCatalogs sets the daemon's catalog refresher.
func (s *Service) SetCatalogs(c Catalogs) { s.catalogs = c }

// SetWorktreeRoot sets the default directory for context worktrees, normally
// <state>/worktrees. Without it, only profiles with a worktreeRoot can
// create worktrees.
func (s *Service) SetWorktreeRoot(dir string) { s.worktreeRoot = dir }

// New serves operations over store with the owner's executor configuration
// and the daemon's originator plugins (nil for none).
func New(store *task.Store, config host.Config, plugins *harness.Registry) *Service {
	s := &Service{run: rand.Text(), store: store, profiles: host.StaticProfiles(config), plugins: plugins, steerWait: DefaultSteerWait, usage: &usageTable{},
		cleanupWait: 2 * time.Second, remoteWait: remoteWait, viewPoll: viewPoll, reportWait: reportWait, linkReport: linkReport, viewWait: viewWait,
		statusBuild: StatusBuild, statusRebuild: statusRebuild, inputTimeout: inputTimeout,
		pairWake: make(chan struct{}, 1), retentionWake: make(chan struct{}, 1), activityBudget: task.ActivityBudget}
	s.memory.wake = func() { store.Signal(task.WakeCommit) }
	s.mcp.rev, s.views.rev, s.loads.rev, s.connections.rev = &s.memory, &s.memory, &s.memory, &s.memory
	s.prompts.rev = &memoryRevision{wake: s.memory.wake} // its number is sent (PromptsRevision)
	s.watchUsage()
	return s
}

func (s *Service) profile(name string) (host.Profile, bool) { return s.cfg().Profile(name) }

// SetProfiles makes f the source of the owner's executor configuration in place
// of the one New was given: the daemon's profiles file.
func (s *Service) SetProfiles(f *host.ProfilesFile) { s.profiles = f }

// cfg is the owner's executor configuration now. An operation reads it
// once, so it sees one configuration throughout.
func (s *Service) cfg() host.Config { return s.profiles.Config() }

// Config is the owner's executor configuration now, for the daemon's
// loops (discovery, the executor driver).
func (s *Service) Config() host.Config { return s.cfg() }

// originator scopes a call: an agent must name itself, and the owner may name
// an originator or act on everyone's. The value is same-account routing
// metadata, not an authenticated identity.
func originator(role Role, value string) (string, error) {
	if value == "" && role != Owner {
		return "", fail(InvalidArgument, "originator is required on the agent socket")
	}
	if len(value) > 256 {
		return "", fail(InvalidArgument, "originator must be at most 256 bytes")
	}
	return value, nil
}
