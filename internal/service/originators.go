package service

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Claim takes over the originator role of the tasks the caller names: their
// pending and future notices come to the caller, under a new routing version
// that rejects late acknowledgements from the previous holder, and the caller
// reads, accepts, cancels and messages them and delegates follow-up work in
// their contexts. A task id is the capability.
func (s *Service) Claim(ctx context.Context, role Role, in ClaimRequest) (Claims, error) {
	if err := require(role, Agent, "claiming tasks"); err != nil {
		return Claims{}, err
	}
	if in.Originator == "" {
		return Claims{}, fail(InvalidArgument, "originator is required")
	}
	// One comparison of origins, in the claim's transaction: work in a
	// connected agent's chain claims only tasks of that chain.
	o, err := s.callerOrigin(ctx, role, in.Originator)
	if err != nil {
		return Claims{}, err
	}
	list, err := s.store.ClaimFrom(ctx, in.Originator, o.Key(), in.TaskIDs)
	if err != nil {
		return Claims{}, translate(err, messages{invalid: "claim needs an originator and 1 to 100 distinct task ids", notFound: "no such task"})
	}
	out := Claims{Claimed: make([]Claimed, 0, len(list))}
	for _, c := range list {
		out.Claimed = append(out.Claimed, Claimed{TaskID: c.TaskID, RouteVersion: c.RouteVersion, Moved: c.Moved})
	}
	return out, nil
}

// RegisterOriginator records where the caller's session takes push
// deliveries. The originator's prefix must name a plugin, which validates the
// address; an originator without one reads its notices itself.
func (s *Service) RegisterOriginator(ctx context.Context, role Role, in RegisterRequest) (Registration, error) {
	if err := require(role, Agent, "registering an originator"); err != nil {
		return Registration{}, err
	}
	if in.Originator == "" {
		return Registration{}, fail(InvalidArgument, "originator is required")
	}
	p, ok := s.plugins.For(in.Originator)
	if !ok {
		return Registration{}, fail(InvalidArgument, "originator "+quote(in.Originator)+" belongs to no delivery plugin; read notices with the notices tool")
	}
	if err := p.CheckAddress(in.Address); err != nil {
		return Registration{}, fail(InvalidArgument, err.Error())
	}
	o, err := s.store.RegisterOriginator(ctx, in.Originator, in.Address)
	if err != nil {
		return Registration{}, translate(err, messages{invalid: "the address must be a JSON object of at most 4 KiB"})
	}
	return Registration{Originator: ownerOnly(role, o.ID), Plugin: p.Name(), Kind: string(p.Kind()), Address: o.Address, Status: o.Status, UpdatedAt: o.UpdatedAt}, nil
}

// Originators lists delivery records, optionally of one plugin, with the
// digests whose receipt is not confirmed and why. Owner only: it names every
// session's binding.
func (s *Service) Originators(ctx context.Context, role Role, plugin, cursor string) (RegistrationPage, error) {
	if err := require(role, Owner, "listing originators"); err != nil {
		return RegistrationPage{}, err
	}
	prefix := ""
	if plugin != "" {
		if !s.plugins.Has(plugin) {
			return RegistrationPage{}, fail(InvalidArgument, "unknown originator plugin "+quote(plugin))
		}
		prefix = plugin + ":"
	}
	list, err := s.store.Originators(ctx, prefix, cursor)
	if err != nil {
		return RegistrationPage{}, translate(err, messages{})
	}
	open, err := s.store.OpenDigests(ctx, []string{prefix})
	if err != nil {
		return RegistrationPage{}, translate(err, messages{})
	}
	digests := map[string][]Digest{}
	for _, d := range open {
		digests[d.Originator] = append(digests[d.Originator], Digest{ID: d.ID, Phase: d.Phase, Detail: d.Detail, Notices: len(d.Notices), CreatedAt: d.CreatedAt})
	}
	out := RegistrationPage{Originators: make([]Registration, 0, len(list))}
	at := time.Now()
	for _, o := range list {
		r := Registration{Originator: o.ID, Address: nonEmpty(o.Address), Status: o.Status, UpdatedAt: o.UpdatedAt, Digests: digests[o.ID],
			Live: o.Live(at), SeenAt: o.SeenAt, ReleasedAt: o.ReleasedAt, HookAt: o.HookAt}
		if p, native, ok := s.nativeOf(ctx, o.ID); ok {
			r.Plugin, r.Kind, r.Native = p.Name(), string(p.Kind()), native
		}
		out.Originators = append(out.Originators, r)
	}
	if len(list) == 100 {
		out.NextCursor = list[len(list)-1].ID
	}
	return out, nil
}

func nonEmpty(address json.RawMessage) json.RawMessage {
	if string(address) == "{}" {
		return nil
	}
	return address
}

var waiterMessages = messages{
	invalid:  "a waiter call needs the originator and a waiter id of at most 128 bytes",
	notFound: "this session has no registered waiter: the session released it or it never registered; register again",
	conflict: "a newer waiter registered for this session; this one should stop",
}

// pull returns the pull plugin of an originator id, or an error naming why
// it has none.
func (s *Service) pull(originator string) (harness.Attached, error) {
	if originator == "" {
		return nil, fail(InvalidArgument, "originator is required")
	}
	p, ok := s.plugins.For(originator)
	if !ok || p.Kind() != harness.Pull {
		return nil, fail(InvalidArgument, "originator "+quote(originator)+" belongs to no pull delivery plugin")
	}
	return p, nil
}

// RegisterWaiter makes the caller's waiter the one that serves its session,
// replacing any earlier one (the newest load wins), and marks the session live.
// Registering again after a release (a resumed session) revives it. The session
// joins the roster under its handle in the same transaction, with the cwd and
// surface the waiter reports.
//
// The originator a waiter registers is its own session key, an identity entry:
// the answer names the role the session serves, which the waiter gives in every
// later call.
func (s *Service) RegisterWaiter(ctx context.Context, role Role, in WaiterRequest) (Liveness, error) {
	if err := require(role, Agent, "registering a waiter"); err != nil {
		return Liveness{}, err
	}
	p, err := s.pull(in.Originator)
	if err != nil {
		return Liveness{}, err
	}
	agent, err := sessionAgent(ctx, p, harness.SessionNative(in.Originator), in)
	if err != nil {
		return Liveness{}, err
	}
	// Each registration reads the launcher anew: a resume in another
	// terminal is a new process.
	at := s.launcherOf(ctx)
	agent.Launcher = &at
	o, served, ok, err := s.linkWaiter(ctx, p, in.Originator, in, agent)
	if err != nil {
		return Liveness{}, err
	}
	if !ok {
		// The ledger resolves the role in the registration's own write
		// transaction: a session retired meanwhile writes nothing.
		register := s.store.RegisterSessionWaiter
		if in.Reclaim {
			register = s.store.ReclaimSessionWaiter
		}
		o, served, err = register(ctx, in.Originator, in.Waiter, agent)
		if errors.Is(err, task.ErrRetired) {
			return Liveness{}, s.retired(ctx, in.Originator)
		}
		if err != nil {
			return Liveness{}, translate(err, waiterMessages)
		}
	}
	l := liveness(o, time.Now())
	l.Originator = served
	return l, nil
}

// ReleaseWaiter records that the waiter's session ended (a /clear or an
// exit). Its notices stay with the session id until a session with that id
// registers again. A release from a replaced waiter changes nothing.
func (s *Service) ReleaseWaiter(ctx context.Context, role Role, in WaiterRequest) (map[string]bool, error) {
	if err := require(role, Agent, "releasing a waiter"); err != nil {
		return nil, err
	}
	if _, err := s.pull(in.Originator); err != nil {
		return nil, err
	}
	released, err := s.store.ReleaseWaiter(ctx, in.Originator, in.Waiter)
	return map[string]bool{"released": released}, translate(err, waiterMessages)
}

// Poll records that the waiter is alive, then returns the session's pending
// notices as one digest with its text, waiting up to wait for the first. It
// never acknowledges: the waiter acks what it showed, with the routing
// versions it read. A driver whose harness refuses notices now (Refused) gets
// their count. While the plugin's disabled delivery
// holds delivery, it returns no notices and says why. A waiter replaced or
// released meanwhile gets the conflict or not-found error at once.
func (s *Service) Poll(ctx context.Context, role Role, in WaiterRequest, wait time.Duration) (Poll, error) {
	if err := require(role, Agent, "polling notices"); err != nil {
		return Poll{}, err
	}
	p, err := s.pull(in.Originator)
	if err != nil {
		return Poll{}, err
	}
	if wait < 0 || wait > MaxNoticeWait {
		return Poll{}, fail(InvalidArgument, "wait must be between 0s and 1m")
	}
	if len(in.Previewed) > delivery.MaxPreviewed {
		return Poll{}, fail(InvalidArgument, "previewed has at most "+strconv.Itoa(delivery.MaxPreviewed)+" notices")
	}
	previewed := delivery.Previewed{}
	for _, m := range in.Previewed {
		previewed[m.ID] = m.At
	}
	tools := delivery.ToolsFor(s.plugins, in.Originator)
	// The poll steps on its originator's ledger wakes. Its first read records that
	// the waiter polls, each later one checks that it still serves.
	check := s.store.TouchWaiter
	poll, err := task.Await(ctx, s.store, task.Wait{Key: task.OriginatorWake(in.Originator), Until: time.Now().Add(wait)}, func(l *task.Look) (Poll, bool, error) {
		if err := check(ctx, in.Originator, in.Waiter); err != nil {
			return Poll{}, false, err
		}
		check = s.store.CheckWaiter
		if s.pollRead != nil {
			s.pollRead()
		}
		settings, err := s.store.Settings(ctx)
		if err != nil {
			return Poll{}, false, err
		}
		var list []task.Notice
		var control *PollControl
		var handed *task.Digest // the digest the text names, recorded
		var input *PollInput
		held, waiting := "", 0
		// The owner's input is not a delivery: the plugin's delivery
		// setting does not hold it.
		for look := in.Inputs; look; {
			look = false
			next, err := s.store.NextInput(ctx, in.Originator, in.TimedInputs)
			if err != nil {
				return Poll{}, false, err
			}
			if next != nil {
				given, err := s.userInput(ctx, *next, false)
				switch {
				case errors.Is(err, errInputFileLost):
					if _, err := s.store.RefuseInput(ctx, next.ID, inputFileLost); err != nil {
						return Poll{}, false, err
					}
					look = true // the next input, if any
				case errors.Is(err, errInputUnread): // it waits for the next look
				case err != nil:
					return Poll{}, false, err
				default:
					input = &PollInput{ID: next.ID, Text: given.Text, Timing: next.Timing, TurnID: next.TurnID}
				}
			}
		}
		var stop *PollStop
		if in.Stops {
			next, err := s.store.NextStop(ctx, in.Originator)
			if err != nil {
				return Poll{}, false, err
			}
			if next != nil {
				stop = &PollStop{ID: next.ID, TurnID: next.TurnID}
			}
		}
		if !settings.Delivers(p.Name()) {
			held = "delivery is disabled for " + p.Name() + " originators"
		} else {
			// A steer or interrupt message goes alone, before any queue digest.
			var err error
			if handed, err = s.store.HandControl(ctx, in.Originator, in.Waiter); err != nil {
				return Poll{}, false, handError(err)
			}
			if in.Refused {
				// One of an ended turn waits like a queued one.
				if handed != nil && handed.Notices[0].Message.Control == task.ControlEnded {
					handed, waiting = nil, 1
				}
				n, err := s.store.PendingNotices(ctx, in.Originator)
				if err != nil {
					return Poll{}, false, translate(err, noticeMessages)
				}
				waiting += n
			}
			if handed != nil {
				m := handed.Notices[0].Message
				control = &PollControl{MessageID: m.ID, Mode: m.Mode, TurnID: m.TurnID, State: m.Control}
			} else if in.Refused {
				// The driver cannot show a digest now.
			} else if handed, err = s.store.HandNotices(ctx, in.Originator, task.ReadOptions{Fit: tools.FitWith(previewed), QueueOnly: true, Automatic: true, Waiter: in.Waiter}); err != nil {
				return Poll{}, false, handError(err)
			}
			if handed != nil {
				list = handed.Notices
			}
		}
		report := s.pendingReport(in.Originator, in.Waiter)
		if len(list) > 0 || waiting != in.Waiting || report || input != nil || stop != nil || l.Last {
			out := Poll{Notices: make([]Notice, 0, len(list)), Held: held, Waiting: waiting, Report: report, Control: control, Input: input, Stop: stop}
			for _, n := range list {
				out.Notices = append(out.Notices, wireNotice(n, false))
			}
			if handed != nil {
				out.Digest, out.Text = handed.ID, tools.TextWith(*handed, previewed)
			}
			return out, true, nil
		}
		return Poll{}, false, nil
	})
	return poll, translate(err, waiterMessages)
}

// handError is a poll's failed hand: a waiter that no longer serves the
// session (replaced by a handoff or a newer load, or released, checked in
// the hand's transaction) gets the waiter errors, so it stops or registers
// again as after its own poll's check.
func handError(err error) error {
	if errors.Is(err, task.ErrSuperseded) || errors.Is(err, task.ErrNotFound) {
		return translate(err, waiterMessages)
	}
	return translate(err, noticeMessages)
}

// DeliveryReport records what a pull session's driver did with a steer or
// interrupt message that a poll handed it, under its current waiter (a
// replaced one is conflict and changes nothing): sending before it acts on
// the bound turn, then ended when that turn ended, or stale when it was not
// the running turn (the message then waits as queue). It reports whether
// the state moved; a stale report moves nothing.
func (s *Service) DeliveryReport(ctx context.Context, role Role, in DeliveryReportRequest) (map[string]bool, error) {
	if err := require(role, Agent, "reporting a delivery"); err != nil {
		return nil, err
	}
	if _, err := s.pull(in.Originator); err != nil {
		return nil, err
	}
	if err := s.store.CheckWaiter(ctx, in.Originator, in.Waiter); err != nil {
		return nil, translate(err, waiterMessages)
	}
	m, err := s.store.PeerMessageByID(ctx, in.MessageID)
	if err != nil {
		return nil, translate(err, messages{notFound: "no message has this id"})
	}
	if a, err := s.store.AgentByHandle(ctx, m.To); err != nil || a.Originator != in.Originator {
		return nil, fail(NotFound, "no message to this session has this id")
	}
	var from []string
	mode := ""
	switch in.Outcome {
	case task.ControlSending:
		from = []string{task.ControlPending, task.ControlSending}
	case task.ControlEnded:
		from = []string{task.ControlPending, task.ControlSending}
	case task.ControlStale:
		from, mode = []string{"", task.ControlPending, task.ControlSending}, task.DeliveryQueue
	default:
		return nil, fail(InvalidArgument, "outcome must be sending, ended or stale")
	}
	moved, err := s.store.SetControl(ctx, in.MessageID, from, in.Outcome, mode)
	return map[string]bool{"recorded": moved}, translate(err, waiterMessages)
}

// Liveness reports whether an originator's session has a live waiter: one
// that registered, was not released and polled within task.WaiterTimeout.
// An MCP server checks it before serving a call bound to that session. The
// originator is a role: the caller's entry resolved its session key
// (ResolveCaller).
func (s *Service) Liveness(ctx context.Context, role Role, originator string) (Liveness, error) {
	if err := require(role, Agent, "reading liveness"); err != nil {
		return Liveness{}, err
	}
	if _, err := s.pull(originator); err != nil {
		return Liveness{}, err
	}
	o, err := s.store.OriginatorByID(ctx, originator)
	if errors.Is(err, task.ErrNotFound) || (err == nil && o.Waiter == "") {
		return Liveness{Reason: "no waiter ever registered for this session", Originator: originator}, nil
	}
	if err != nil {
		return Liveness{}, translate(err, waiterMessages)
	}
	l := liveness(o, time.Now())
	l.Originator = originator
	return l, nil
}

func liveness(o task.Originator, at time.Time) Liveness {
	switch {
	case o.Live(at):
		return Liveness{Live: true}
	case o.Waiter == "":
		return Liveness{Reason: "no waiter ever registered for this session"}
	case o.ReleasedAt != "":
		return Liveness{Registered: true, Reason: "the session ended (a /clear or an exit) and released its waiter at " + o.ReleasedAt}
	}
	return Liveness{Registered: true, Reason: "the session's waiter has not polled since " + o.SeenAt}
}

// ReleaseDigest withdraws a push digest whose receipt never showed, on the
// owner's confirmation (the reason) that its session did not receive it. Its
// pending notices go into the next digest; the ledger records the release on
// each task it carried. Owner only: an agent cannot make Cuejack send again.
func (s *Service) ReleaseDigest(ctx context.Context, role Role, id string, in ReleaseDigestRequest) (ReleasedDigest, error) {
	if err := require(role, Owner, "releasing a digest"); err != nil {
		return ReleasedDigest{}, err
	}
	d, err := s.store.OwnerReleaseDigest(ctx, id, in.Reason)
	if err != nil {
		return ReleasedDigest{}, translate(err, messages{
			invalid:  "release needs the reason (the owner's confirmation that the session never received the digest), up to 4096 bytes",
			notFound: "digest not found",
			conflict: "only a digest still sending (receipt not confirmed) can be released",
		})
	}
	return ReleasedDigest{ID: d.ID, Originator: d.Originator, Notices: len(d.Notices)}, nil
}

// Offers returns the tasks the caller's session may claim, each offered to
// it at most once: tasks of the same plugin's other sessions that have no
// live waiter and are still running or have unacknowledged notices. The
// caller must be the session's current waiter. The list names tasks only,
// never another session's originator id; it is a hint, and the session
// claims the ones it delegated.
func (s *Service) Offers(ctx context.Context, role Role, in WaiterRequest) (Offers, error) {
	if err := require(role, Agent, "reading claim offers"); err != nil {
		return Offers{}, err
	}
	p, err := s.pull(in.Originator)
	if err != nil {
		return Offers{}, err
	}
	list, err := s.store.Offer(ctx, in.Originator, in.Waiter, p.Name()+":")
	if err != nil {
		return Offers{}, translate(err, waiterMessages)
	}
	out := Offers{Tasks: make([]Offer, 0, len(list))}
	for _, o := range list {
		out.Tasks = append(out.Tasks, Offer{TaskID: o.TaskID, State: o.State, Reason: o.Reason})
	}
	return out, nil
}
