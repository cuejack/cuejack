package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

type Options struct {
	// Interval is the least time between two passes, and the time to the next
	// one while a step or a session's answer is awaited; zero is one second.
	Interval time.Duration
	// Timeout bounds one originator's step (connect, reconcile, send); zero
	// is ten seconds.
	Timeout time.Duration
	// MaxBackoff caps the wait before retrying an originator whose session
	// was unreachable or not ready; zero is thirty seconds.
	MaxBackoff time.Duration
	Log        io.Writer
	// Push shapes the channels' pusher (channels.go), which runs when
	// Webhook is set: MCP Events by webhook (events.md).
	Push    PushOptions
	Webhook Webhook
}

// Webhook sends MCP Events to webhook subscribers (events.Webhook).
type Webhook interface {
	Push(ctx context.Context, p events.Push) error
	Terminate(ctx context.Context, sub events.Subscription, messageID, reason string) error
}

// Run delivers digests through the registry's push plugins until ctx ends,
// then waits for in-flight steps. Each step first reconciles the
// originator's open digests (read-only, even while delivery is held), then,
// when delivery is allowed and the session is ready, commits the send intent
// for one digest of everything pending and sends it. A sent digest is
// delivered only when the session shows its receipt; it is never sent again.
func Run(ctx context.Context, store *task.Store, registry *harness.Registry, opt Options) {
	if opt.Interval == 0 {
		opt.Interval = time.Second
	}
	if opt.Timeout == 0 {
		opt.Timeout = 10 * time.Second
	}
	if opt.MaxBackoff == 0 {
		opt.MaxBackoff = 30 * time.Second
	}
	if opt.Log == nil {
		opt.Log = io.Discard
	}
	d := &dispatcher{store: store, opt: opt, pushers: registry.Pushers(), busy: map[string]bool{}, retry: map[string]backoff{}}
	if opt.Webhook != nil {
		d.subscribed = newChannels(ctx, store, opt.Webhook, opt.Push, opt.Log)
		d.pushers[d.subscribed.Name()] = d.subscribed
	}
	if len(d.pushers) == 0 {
		return
	}
	if d.subscribed != nil {
		// Deferred first, so it runs after the steps end: a step may still
		// hand the outbox a digest.
		defer d.subscribed.pushes.Wait()
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	wait := task.Wait{Key: task.WakeCommit, Urgent: task.WakeDelivery, Gap: opt.Interval}
	_, _ = task.Await(ctx, store, wait, func(l *task.Look) (_ struct{}, done bool, _ error) {
		l.Again = d.pass(ctx, &wg)
		if d.subscribed != nil && d.subscribed.terminations() {
			l.Again = task.Soonest(l.Again, time.Now().Add(opt.Interval))
		}
		return
	})
}

// waitIdle is the status while notices wait for a running turn to end.
// NoAddress is the status of a session whose Cuejack MCP server reported
// no delivery address. The integration's own command depends on the
// harness; integrate status names it for each one.
const NoAddress = "no delivery address registered: the session's Cuejack MCP server has not reported one. " +
	"To see why, give your user this command: cuejack integrate status. Meanwhile read notices with the notices tool."

const waitIdle = "notices wait for the session to be idle"

type backoff struct {
	next    time.Time
	delay   time.Duration
	address string // the address used by the step that could not proceed
}

type dispatcher struct {
	store   *task.Store
	opt     Options
	pushers map[string]harness.Pusher
	mu      sync.Mutex
	busy    map[string]bool
	retry   map[string]backoff
	// subscribed is the channels' pusher, nil without a webhook.
	subscribed *channels
	logged     sync.Map // originator -> last logged status
}

func (d *dispatcher) prefixes() []string {
	out := make([]string, 0, len(d.pushers))
	for name := range d.pushers {
		out = append(out, name+":")
	}
	return out
}

// pass starts one step for every originator with an open digest or pending
// notices that is neither busy nor backing off. It returns when to look again
// at what no commit shows (a session, a failed read); zero is never.
func (d *dispatcher) pass(ctx context.Context, wg *sync.WaitGroup) (next time.Time) {
	soon := time.Now().Add(d.opt.Interval)
	prefixes := d.prefixes()
	open, err := d.store.OpenDigests(ctx, prefixes)
	if err != nil {
		d.log("digests", err.Error())
		return soon
	}
	candidates, err := d.store.PushCandidates(ctx, prefixes)
	if err != nil {
		d.log("candidates", err.Error())
		return soon
	}
	watched, err := d.store.PeerTurnOriginators(ctx, prefixes)
	if err != nil {
		d.log("peer turns", err.Error())
		return soon
	}
	work := map[string]*step{}
	for _, o := range watched {
		work[o] = &step{originator: o, turns: true}
	}
	for _, dg := range open {
		s := work[dg.Originator]
		if s == nil {
			s = &step{originator: dg.Originator}
			work[dg.Originator] = s
		}
		s.open = append(s.open, dg)
	}
	for _, o := range candidates {
		if work[o] == nil {
			work[o] = &step{originator: o}
		}
		work[o].pending = true
	}
	// An originator with nothing left to deliver (its held notices were
	// acknowledged meanwhile) gets no step, so its status is cleared here.
	d.logged.Range(func(o, last any) bool {
		if last != "" && work[o.(string)] == nil {
			d.status(ctx, o.(string), "")
		}
		return true
	})
	now := time.Now()
	for o, s := range work {
		rec, err := d.store.OriginatorByID(ctx, o)
		if err != nil && !errors.Is(err, task.ErrNotFound) {
			d.log(o, err.Error())
			next = task.Soonest(next, soon)
			continue
		}
		s.address = string(rec.Address)
		if d.subscribed != nil && !registered(rec.Address) && strings.HasPrefix(o, task.JoinedPrefix) {
			continue
		}
		d.mu.Lock()
		if b, ok := d.retry[o]; ok && b.address != string(rec.Address) {
			delete(d.retry, o)
		}
		if at := d.retry[o].next; !d.busy[o] && now.Before(at) {
			d.mu.Unlock()
			next = task.Soonest(next, at)
			continue
		}
		next = task.Soonest(next, soon)
		if d.busy[o] {
			d.mu.Unlock()
			continue
		}
		d.busy[o] = true
		d.mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			stepCtx, cancel := context.WithTimeout(ctx, d.opt.Timeout)
			ok := d.step(stepCtx, s)
			cancel()
			d.mu.Lock()
			defer d.mu.Unlock()
			delete(d.busy, o)
			if ok {
				delete(d.retry, o)
				return
			}
			b := d.retry[o]
			b.address = s.address
			b.delay = min(max(2*b.delay, d.opt.Interval), d.opt.MaxBackoff)
			b.next = time.Now().Add(b.delay)
			d.retry[o] = b
		}()
	}
	return next
}

type step struct {
	originator string
	address    string
	open       []task.Digest
	pending    bool
	// turns: the session has peer task turns whose end Cuejack watches.
	turns bool
}

// step reconciles and delivers for one originator. It reports false when
// the originator should back off: its session was unreachable or not ready,
// or an open digest still shows no receipt.
func (d *dispatcher) step(ctx context.Context, s *step) bool {
	name := d.pluginOf(s.originator)
	p := d.pushers[name]
	settings, err := d.store.Settings(ctx)
	if err != nil {
		d.log(s.originator, err.Error())
		return false
	}
	deliver := s.pending && settings.Delivers(name)
	if s.pending && !deliver {
		d.status(ctx, s.originator, "push delivery is disabled for "+name+" originators")
	}
	if len(s.open) == 0 && !deliver && !s.turns {
		return true
	}
	rec, err := d.store.OriginatorByID(ctx, s.originator)
	s.address = string(rec.Address)
	if err != nil && !errors.Is(err, task.ErrNotFound) {
		d.log(s.originator, err.Error())
		return false
	}
	if !registered(rec.Address) {
		return d.wait(ctx, s, NoAddress)
	}
	// The native session that serves the role now.
	native, err := d.store.NativeOf(ctx, s.originator)
	if err != nil {
		d.log(s.originator, err.Error())
		return false
	}
	target := harness.Target{Originator: s.originator, Native: native, Address: rec.Address}
	sess, err := p.Open(ctx, target)
	if err != nil {
		return d.wait(ctx, s, d.unreachable(ctx, p, target, err, deliver))
	}
	defer sess.Close()
	if s.turns {
		// After the delivery, with a budget of its own: watching turns never
		// keeps a new task from going out.
		defer d.peerTurns(ctx, sess, s.originator)
	}
	settled := true
	for _, dg := range s.open {
		settled = d.reconcile(ctx, sess, dg) && settled
	}
	if !deliver {
		// The session is reachable now, so an earlier reason (an Open
		// failure) no longer holds; an open digest's detail says why it still
		// waits.
		if !s.pending {
			d.status(ctx, s.originator, "")
		}
		// A session visited only to watch its peer turns backs off like a
		// busy one, so a running turn is not read every pass.
		return settled && !s.turns
	}
	idle, err := sess.Ready(ctx)
	if err != nil {
		d.status(ctx, s.originator, d.unreachable(ctx, p, target, err, true))
		return false
	}
	// A steer or interrupt message goes first, alone.
	c, err := d.store.NextControl(ctx, s.originator)
	if err != nil {
		d.log(s.originator, err.Error())
		return false
	}
	if c != nil {
		if next, ok := d.control(ctx, sess, s.originator, name, *c, idle); !next {
			return ok
		}
	}
	if !idle {
		// Queue delivery: notices and messages wait until no
		// turn runs. Back off rather than read the session every pass.
		d.status(ctx, s.originator, waitIdle)
		return false
	}
	dg, err := d.store.BeginDigest(ctx, s.originator, name, task.DigestOptions{Fit: ToolsOf(p).Fit})
	if err != nil {
		d.log(s.originator, err.Error())
		return false
	}
	if dg == nil {
		d.status(ctx, s.originator, "")
		return settled
	}
	return d.push(ctx, sess, *dg)
}

// unreachable is the status for a session that Open or Ready could not
// reach: a Ringer's, while notices are pending and delivery is allowed;
// else the error.
func (d *dispatcher) unreachable(ctx context.Context, p harness.Pusher, t harness.Target, cause error, pending bool) string {
	r, ok := p.(harness.Ringer)
	if !ok || !pending {
		return cause.Error()
	}
	// Read now: the session's own hook may have taken the notices since the
	// pass read them. A hook that takes them after this read costs one empty
	// turn at most.
	newest, err := d.store.NewestUnsent(ctx, t.Originator)
	if err != nil || newest == 0 {
		return cause.Error()
	}
	return r.Ring(ctx, t, cause, newest)
}

// push sends a digest whose send intent is committed, never twice.
func (d *dispatcher) push(ctx context.Context, sess harness.Session, dg task.Digest) bool {
	err := sess.Send(ctx, harness.Delivery{ID: dg.ID, Text: d.tools(dg.Originator).Text(dg)})
	switch {
	case errors.Is(err, harness.ErrRejected):
		if rerr := d.store.ReleaseDigest(ctx, dg.ID, dg.Sequence); rerr != nil {
			d.log(dg.Originator, rerr.Error())
		}
		d.status(ctx, dg.Originator, "the session rejected the digest; it will be offered again: "+err.Error())
		return false
	case err != nil:
		d.detail(ctx, dg, "send outcome unknown ("+err.Error()+"); it is never sent again, and its notices stay readable with the notices tool")
		// A peer task it carries stays unknown: never sent again unless its
		// receipt shows (reconcile).
		d.status(ctx, dg.Originator, "a digest's send outcome is unknown: "+err.Error())
		return false
	}
	if err := d.store.DigestSent(ctx, dg.ID, dg.Sequence); err != nil {
		d.log(dg.Originator, err.Error())
	}
	d.status(ctx, dg.Originator, "")
	// The receipt may show only after the session records the input; the
	// next pass reconciles it.
	d.reconcile(ctx, sess, dg)
	return true
}

// peerTurns checks the native turns that carry peer tasks of this session
// against the session itself (Codex: thread/turns/list at reconcile time):
// a bound turn that is no longer in progress has ended. An unknown status
// changes nothing.
func (d *dispatcher) peerTurns(parent context.Context, sess harness.Session, o string) {
	turns, ok := sess.(harness.Turns)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), d.opt.Timeout)
	defer cancel()
	list, err := d.store.PeerTurns(ctx, o)
	if err != nil || len(list) == 0 {
		if err != nil {
			d.log(o, err.Error())
		}
		return
	}
	// One read per session and pass, shared by every bound attempt.
	recent, err := turns.RecentTurns(ctx)
	if err != nil || len(recent) == 0 {
		return
	}
	for _, p := range list {
		// A turn among the last ones ended unless it is in progress; one that
		// is not among them is older than all of them, so it ended too.
		if status, listed := recent[p.TurnID]; listed && status == "inProgress" {
			continue
		}
		if err := d.store.PeerTurnEnded(ctx, p.AttemptID, p.TurnID); err != nil {
			d.log(o, err.Error())
		}
	}
}

// control acts on one steer or interrupt message, bound to its turn. Each
// session call names that turn, so a stale one is refused (ErrRejected)
// and never reaches a newer turn; the message then falls back to queue. An
// interrupt whose outcome is unknown stays sending, and the next pass
// checks the same turn again. next reports that the pass may go on to the
// queue digest; ok, as for step, that the originator need not back off.
func (d *dispatcher) control(ctx context.Context, sess harness.Session, o, plugin string, n task.Notice, idle bool) (next, ok bool) {
	m := n.Message
	fallback := func() (bool, bool) {
		_, err := d.store.SetControl(ctx, m.ID, []string{"", task.ControlPending, task.ControlSending}, task.ControlStale, task.DeliveryQueue)
		if err != nil {
			d.log(o, err.Error())
			return false, false
		}
		return true, true
	}
	turns, can := sess.(harness.Turns)
	if !can {
		return fallback()
	}
	switch {
	case m.Mode == task.DeliverySteer:
		dg, err := d.store.BeginSolo(ctx, o, plugin, n.ID)
		if err != nil || dg == nil {
			return dg == nil && err == nil, err == nil
		}
		err = turns.Steer(ctx, m.TurnID, harness.Delivery{ID: dg.ID, Text: d.tools(o).Text(*dg)})
		switch {
		case err == nil:
			// The app-server accepted it into that turn: the answer is its
			// receipt.
			if _, _, err := d.store.DeliverDigest(ctx, dg.Originator, dg.ID, ""); err != nil {
				d.log(dg.Originator, err.Error())
				return false, false
			}
			return true, true
		case errors.Is(err, harness.ErrRejected):
			if err := d.store.ReleaseDigest(ctx, dg.ID, dg.Sequence); err != nil {
				d.log(dg.Originator, err.Error())
				return false, false
			}
			return fallback()
		}
		d.detail(ctx, *dg, "steer outcome unknown ("+err.Error()+"); it is never sent again, and its notice stays readable with the notices tool")
		return false, false
	case m.Control == task.ControlSending:
		// Recovery: the earlier interrupt's outcome is unknown. Check that
		// turn, never the running one.
		status, err := turns.TurnStatus(ctx, m.TurnID)
		switch {
		case err != nil:
			return false, false
		case status == "interrupted":
			_, err := d.store.SetControl(ctx, m.ID, []string{task.ControlSending}, task.ControlEnded, "")
			return false, err == nil
		case status != "inProgress":
			return fallback()
		}
		fallthrough
	case m.Control == task.ControlPending:
		// Act on the turn only when this pass moved the control from the
		// state it read: an ack, a fallback or another pass that moved it
		// first leaves the turn alone, and the next pass reads it again.
		moved, err := d.store.SetControl(ctx, m.ID, []string{m.Control}, task.ControlSending, "")
		if err != nil {
			d.log(o, err.Error())
			return false, false
		}
		if !moved {
			return false, true
		}
		err = turns.Interrupt(ctx, m.TurnID)
		switch {
		case err == nil:
			_, err := d.store.SetControl(ctx, m.ID, []string{task.ControlSending}, task.ControlEnded, "")
			// The message goes alone once the session reads idle.
			return false, err == nil
		case errors.Is(err, harness.ErrRejected):
			return fallback()
		}
		return false, false
	case m.Control == task.ControlEnded:
		if !idle {
			d.status(ctx, o, waitIdle)
			return false, false
		}
		dg, err := d.store.BeginSolo(ctx, o, plugin, n.ID)
		if err != nil || dg == nil {
			return false, err == nil
		}
		return false, d.push(ctx, sess, *dg)
	}
	return fallback()
}

// reconcile confirms an open digest's receipt and records it, never sending
// again. A digest whose notices were all handled elsewhere closes. It reports
// whether the digest is settled (delivered or closed).
func (d *dispatcher) reconcile(ctx context.Context, sess harness.Session, dg task.Digest) bool {
	received, err := sess.Received(ctx, dg.ID)
	if err != nil {
		d.detail(ctx, dg, "receipt unknown: "+err.Error())
		return false
	}
	if received {
		turn := ""
		if r, ok := sess.(harness.ReceiptTurner); ok {
			turn = r.ReceiptTurn(dg.ID)
		}
		if _, _, err := d.store.DeliverDigest(ctx, dg.Originator, dg.ID, turn); err != nil {
			d.log(dg.Originator, err.Error())
			return false
		}
		return true
	}
	// The receipt check found none: a peer task whose send outcome is
	// unknown cannot be confirmed, and waits for the owner.
	if err := d.store.DigestUnconfirmed(ctx, dg.ID, dg.Sequence); err != nil {
		d.log(dg.Originator, err.Error())
	}
	closed, err := d.store.CloseSettledDigest(ctx, dg.ID, "its notices were handled without a confirmed receipt")
	if err != nil {
		d.log(dg.Originator, err.Error())
		return false
	}
	if !closed {
		d.detail(ctx, dg, "sent; the session shows no receipt yet. It is never sent again; its notices stay readable with the notices tool")
	}
	return closed
}

// wait records why an originator's session cannot be reached and marks its
// open digests' receipts unknown.
func (d *dispatcher) wait(ctx context.Context, s *step, reason string) bool {
	d.status(ctx, s.originator, reason)
	for _, dg := range s.open {
		d.detail(ctx, dg, "receipt unknown: "+reason)
	}
	return false
}

func (d *dispatcher) status(ctx context.Context, originator, status string) {
	if len(status) > 1024 {
		status = status[:1024]
	}
	if err := d.store.SetOriginatorStatus(ctx, originator, status); err != nil {
		d.log(originator, err.Error())
		return
	}
	if last, ok := d.logged.Load(originator); (ok && last != status) || (!ok && status != "") {
		d.logged.Store(originator, status)
		if status == "" {
			status = "delivering"
		}
		d.log(originator, status)
	}
}

func (d *dispatcher) detail(ctx context.Context, dg task.Digest, detail string) {
	if len(detail) > 1024 {
		detail = detail[:1024]
	}
	if err := d.store.DigestDetail(ctx, dg.ID, dg.Sequence, detail); err != nil {
		d.log(dg.Originator, err.Error())
	}
}

func (d *dispatcher) log(subject, message string) {
	fmt.Fprintf(d.opt.Log, "cuejack originator %s: %s\n", subject, message)
}

// pluginOf is the name of the push plugin an originator is bound under,
// by its prefix (as harness.Registry.For); "" for none.
func (d *dispatcher) pluginOf(originator string) string {
	for name := range d.pushers {
		if strings.HasPrefix(originator, name+":") {
			return name
		}
	}
	return ""
}

// tools is the tool spelling of the push plugin an originator is bound
// under.
func (d *dispatcher) tools(originator string) Tools {
	return ToolsOf(d.pushers[d.pluginOf(originator)])
}

// registered reports whether an address holds anything; a status-only record
// has the empty object.
func registered(address json.RawMessage) bool {
	var m map[string]any
	return json.Unmarshal(address, &m) == nil && len(m) > 0
}
