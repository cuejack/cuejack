package push

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The worker's bounds.
const (
	// Grace is how long a need waits before it becomes a push: one that an
	// agent or the owner at the Mac settles sooner sends nothing.
	Grace = 20 * time.Second
	// Delivery is how long Apple keeps a push for a phone that is away.
	Delivery = 24 * time.Hour
	// Lifetime is how long a queued row is tried.
	Lifetime = time.Hour
	// MaxPerHour is a device's hourly budget: the alerts Apple took for
	// it in the last hour. A row that is due over the budget is dropped,
	// with one summary push an hour.
	MaxPerHour = 30
	// Retention is how long a row is kept.
	Retention = 30 * 24 * time.Hour
	// ReplyWindow is how long after an owner input its reply still pushes.
	ReplyWindow = 24 * time.Hour
	// maxBackoff bounds the wait between two tries of a row; it is also
	// the wait after Apple refused the key.
	maxBackoff = 5 * time.Minute
	// idleWait is how often a worker with no key or no device looks
	// again; a registration or a key import wakes it at once.
	idleWait = 30 * time.Second
	// minWait is the least wait of a status read.
	minWait = 200 * time.Millisecond
	// errorWait is the wait after a failed read.
	errorWait = 5 * time.Second
	// reloadWait bounds how long Reload waits for the loop.
	reloadWait = 3 * time.Second
)

// Source is what the worker reads: the owner status, with its long
// poll, and this machine's name. *service.Service is one.
type Source interface {
	Status(ctx context.Context, role service.Role, in service.StatusRequest) (service.Status, error)
	PushMachine(ctx context.Context) (id, name string, err error)
}

// Options configure a worker.
type Options struct {
	// StateDir is the daemon's state directory; the key is under it.
	StateDir string
	// Log takes the worker's lines, "cuejack push: ..." in fixed words.
	Log io.Writer
	// Grace replaces the default Grace when not 0 (tests).
	Grace time.Duration
	// NewSender replaces NewSender (tests: a fake Apple).
	NewSender func(*Key) *Sender
	// ReloadWait replaces reloadWait when not 0 (tests).
	ReloadWait time.Duration
	// Now replaces time.Now (tests).
	Now func() time.Time
	// Zone is the zone of a limit's reset time in a payload;
	// nil is the Mac's local zone.
	Zone *time.Location
}

// zone is the zone of a payload's clock time.
func (o Options) zone() *time.Location {
	if o.Zone == nil {
		return time.Local
	}
	return o.Zone
}

// Worker is the daemon's push loop: at each status revision it
// selects what waits for the owner, records one row per device and item,
// and sends the rows that are due. It reads the ledger's status and
// writes only device tokens that Apple ended and its own rows, so no
// failure of it reaches the work it tells about.
type Worker struct {
	store *task.Store
	src   Source
	opt   Options
	kick  chan struct{}
	// reloads numbers the requests to read the key file (the first is
	// the start's); loaded is the newest request that a finished read
	// served: a read serves the requests made before it began.
	reloads atomic.Int64
	loaded  atomic.Int64

	mu     sync.Mutex
	health service.PushHealth

	// The loop's own state.
	sender    *Sender
	holdUntil time.Time
	// firstSeen is when the loop first saw an item whose own time the
	// status does not give.
	firstSeen map[string]time.Time
	// queued marks the device and item pairs that have a row, so a step
	// does not ask the ledger again; an entry goes when its item stops
	// waiting.
	queued  map[rowKey]bool
	lastLog string
	purged  time.Time
	// activities is the loop's memory of each device's Live Activity;
	// activityGrace when a grace on another machine ends (zero: none),
	// and lastActivity whether the last send was an activity's
	// (activity_worker.go).
	activities    map[string]*activityState
	activityGrace time.Time
	lastActivity  bool
}

// New makes the worker; Run runs it.
func New(store *task.Store, src Source, opt Options) *Worker {
	if opt.Log == nil {
		opt.Log = io.Discard
	}
	if opt.Grace == 0 {
		opt.Grace = Grace
	}
	if opt.NewSender == nil {
		opt.NewSender = NewSender
	}
	if opt.ReloadWait == 0 {
		opt.ReloadWait = reloadWait
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	w := &Worker{store: store, src: src, opt: opt, kick: make(chan struct{}, 1), firstSeen: map[string]time.Time{}, queued: map[rowKey]bool{}, activities: map[string]*activityState{},
		health: service.PushHealth{State: service.PushNoKey}}
	w.reloads.Store(1)
	return w
}

// rowKey names a row: a device and an item.
type rowKey struct{ device, item string }

// clock is the time now. Each decision reads it when it is made: a time
// read before a ledger read, a status read or a request is not used
// after it.
func (w *Worker) clock() time.Time { return w.opt.Now() }

// Health is the worker's health now.
func (w *Worker) Health() service.PushHealth {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.health
}

// Kick makes the loop look again now.
func (w *Worker) Kick() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// Reload makes the loop read the key file again and waits until it has,
// at most reloadWait: the loop does not leave a send or a ledger call
// for it. It reports whether a read that began after this call has
// finished: a read that was already under way when the call began, and
// so may have read the file as it was before, does not answer it. False
// is "not yet"; the health is then what the worker still holds.
func (w *Worker) Reload() bool {
	request := w.reloads.Add(1)
	w.Kick()
	for deadline := time.Now().Add(w.opt.ReloadWait); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if w.loaded.Load() >= request {
			return true
		}
	}
	return w.loaded.Load() >= request
}

func (w *Worker) setHealth(change func(*service.PushHealth)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	change(&w.health)
}

// logf writes one line; a line equal to the last one is not repeated.
func (w *Worker) logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if line == w.lastLog {
		return
	}
	w.lastLog = line
	fmt.Fprintf(w.opt.Log, "cuejack push: %s\n", line)
}

// loadKey reads the key file and replaces the sender. A missing key or
// one that fails its checks leaves no sender; the health says which.
func (w *Worker) loadKey() {
	// The requests this read serves are those made before it begins.
	serves := w.reloads.Load()
	defer func() { w.loaded.Store(serves) }()
	if w.sender != nil {
		w.sender.Close()
		w.sender = nil
	}
	w.holdUntil = time.Time{}
	key, err := LoadKey(w.opt.StateDir)
	switch {
	case errors.Is(err, ErrNoKey):
		w.setHealth(func(h *service.PushHealth) { h.State, h.KeyID, h.Reason = service.PushNoKey, "", "" })
	case err != nil:
		// The error names the file and the check, never its content.
		w.setHealth(func(h *service.PushHealth) { h.State, h.KeyID, h.Reason = service.PushKeyUnreadable, "", err.Error() })
		w.logf("the key is not used: %v", err)
	default:
		w.sender = w.opt.NewSender(key)
		w.setHealth(func(h *service.PushHealth) { h.State, h.KeyID, h.Reason = service.PushReady, key.ID(), "" })
		w.logf("ready with key %s", key.ID())
	}
}

// pause waits for d, a kick or the end of ctx.
func (w *Worker) pause(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-w.kick:
	case <-timer.C:
	}
}

// Run runs the loop until ctx ends. Without a key or without a device
// that takes pushes it reads no status: it looks again every idleWait
// and at a kick.
func (w *Worker) Run(ctx context.Context) {
	defer func() {
		if w.sender != nil {
			w.sender.Close()
		}
	}()
	revision := ""
	for ctx.Err() == nil {
		if w.loaded.Load() != w.reloads.Load() {
			w.loadKey()
		}
		if now := w.clock(); now.Sub(w.purged) >= 24*time.Hour {
			w.purged = now
			if n, err := w.store.PurgePushes(ctx, now.Add(-Retention)); err != nil {
				w.logf("the old rows were not deleted: %s", redact.Cause(err))
			} else if n > 0 {
				w.logf("deleted %d rows older than 30 days", n)
			}
		}
		devices, err := w.store.PushDevices(ctx, w.clock(), service.DeviceIdle)
		if err != nil {
			w.logf("the devices were not read: %s", redact.Cause(err))
			w.pause(ctx, errorWait)
			continue
		}
		w.setHealth(func(h *service.PushHealth) { h.Devices = len(devices) })
		// A device with a Live Activity and no alert token is read too.
		activities, bound, err := w.liveActivities(ctx)
		if err != nil {
			w.logf("the activities were not read: %s", redact.Cause(err))
			w.pause(ctx, errorWait)
			continue
		}
		if w.sender == nil || len(devices)+len(activities) == 0 {
			w.setHealth(func(h *service.PushHealth) { h.Activities = len(activities) })
			revision = ""
			// Without a sender no step runs: the loop itself wakes for the
			// next bound of an activity.
			idle := idleWait
			if d := bound.Sub(w.clock()); !bound.IsZero() && d < idle {
				idle = max(d, minWait)
			}
			w.pause(ctx, idle)
			continue
		}
		st, kicked, err := w.read(ctx, service.StatusRequest{Since: revision, Wait: w.wait(ctx)})
		if kicked {
			// Something changed that the status does not show (a device,
			// the key): the next read answers at once.
			revision = ""
			continue
		}
		if err != nil {
			if ctx.Err() == nil {
				w.logf("the status was not read: %s", redact.Cause(err))
				w.pause(ctx, errorWait)
			}
			continue
		}
		revision = st.Revision
		if !w.step(ctx, st) && ctx.Err() == nil {
			// A read or a write of the step failed: do not spin on it.
			w.pause(ctx, errorWait)
		}
	}
}

// read is one status read that a kick ends at once (kicked): a key
// import or a registration does not wait for the long poll.
func (w *Worker) read(ctx context.Context, in service.StatusRequest) (_ service.Status, kicked bool, _ error) {
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	hit := make(chan bool, 1)
	go func() {
		select {
		case <-w.kick:
			cancel()
			hit <- true
		case <-done:
			hit <- false
		}
	}()
	st, err := w.src.Status(readCtx, service.Owner, in)
	close(done)
	if <-hit && err != nil {
		return service.Status{}, true, nil
	}
	return st, false, err
}

// wait is how long the next status read may wait for a change: until
// the next grace ends or the next row is due, at most the status read's
// bound, and not at all while a row is due.
func (w *Worker) wait(ctx context.Context) time.Duration {
	next, queued, err := w.store.NextPush(ctx)
	// The clock is read after the ledger read.
	now := w.clock()
	wait := service.MaxStatusWait
	closer := func(at time.Time) {
		if d := at.Sub(now); d < wait {
			wait = d
		}
	}
	for _, seen := range w.firstSeen {
		closer(seen.Add(w.opt.Grace))
	}
	due := func(next time.Time) bool {
		if next.Before(w.holdUntil) {
			next = w.holdUntil
		}
		closer(next)
		return !next.After(now)
	}
	// A row or an activity is due: the next read does not wait, so the
	// send that follows it decides on a snapshot made for it.
	if err == nil && queued && due(next) {
		return 0
	}
	send, bound := w.activityAlarms()
	if !send.IsZero() && due(send) {
		return 0
	}
	// An activity's own bound (its quiet end, its life, its deadline) is
	// no send: a held key does not delay the wake for it.
	if !bound.IsZero() {
		closer(bound)
		if !bound.After(now) {
			return 0
		}
	}
	return max(wait, minWait)
}

// candidate is one item that waits now.
type candidate struct {
	alert Alert
	// since is when it began to wait; device is the one device it goes
	// to, "" for every device.
	since  time.Time
	device string
}

// step is one pass over snapshot st: record a row for what is due, then
// send at most one queued row. It reports false when a read or a write
// fails.
func (w *Worker) step(ctx context.Context, st service.Status) bool {
	id, name, err := w.src.PushMachine(ctx)
	if err != nil {
		w.logf("the machine's name was not read: %s", redact.Cause(err))
		return false
	}
	machine := Machine{ID: id, Name: name}
	devices, err := w.store.PushDevices(ctx, w.clock(), service.DeviceIdle)
	if err != nil {
		w.logf("the devices were not read: %s", redact.Cause(err))
		return false
	}
	inputs, cut, err := w.store.ReplyInputs(ctx, w.clock().Add(-ReplyWindow), KindReply+itemSeparator)
	if err != nil {
		w.logf("the owner inputs were not read: %s", redact.Cause(err))
		return false
	}
	if cut {
		w.logf("more than %d owner inputs wait for a reply; the newest %d are read", task.MaxReplyInputs, task.MaxReplyInputs)
	}
	names := agentNames(st)

	// What waits now, after the reads above. A need goes to every device
	// after its grace; a reply goes at once, to the device that sent the
	// input.
	now := w.clock()
	waiting := map[string]candidate{}
	// The needs: gracedNeeds is the one reading of their wait times, for
	// the alerts here and for the Live Activity.
	past, pending := gracedNeeds(st, w.firstSeen, now, w.opt.Grace)
	for _, n := range past {
		if !n.need.Alerts() {
			continue
		}
		c := candidate{alert: needAlert(n.need, names), since: n.since}
		waiting[c.alert.Item] = c
	}
	for _, n := range attention.Needs(st) {
		if at, ok := pending[itemKey(n)]; ok && n.Alerts() {
			waiting[itemKey(n)] = candidate{alert: needAlert(n, names), since: at}
		}
	}
	// waits adds an item that is no need and waits since its own time
	// (since, else when the loop first saw it), in its grace or past it.
	waits := func(c candidate, since string) {
		at, err := time.Parse(time.RFC3339Nano, since)
		if seen, ok := w.firstSeen[c.alert.Item]; ok && (err != nil || seen.Before(at)) {
			at, err = seen, nil
		}
		if err != nil || at.After(now) {
			at = now
		}
		c.since = at
		waiting[c.alert.Item] = c
		if now.Sub(at) < w.opt.Grace {
			pending[c.alert.Item] = at
		}
	}
	// The usage limits that the provider set.
	for _, l := range st.Limits {
		if l.Kind != task.LimitUsage || l.State != service.LimitActive {
			continue
		}
		// Rows of one item (another model) go once: the newest first.
		if c := (candidate{alert: limitAlert(l, w.opt.zone(), now)}); waiting[c.alert.Item].alert.Item == "" {
			waits(c, l.SeenAt)
		}
	}
	// firstSeen keeps only the items whose grace still runs: wait reads
	// it for the next wake.
	w.firstSeen = pending
	replies := map[string]task.OwnerInput{}
	for _, in := range inputs {
		replies[replyItem(in)] = in
		if delivered, ok := replied(st, in); ok {
			// A reply has waited since its input was delivered.
			waiting[replyItem(in)] = candidate{alert: replyAlert(in, names), since: delivered, device: in.DeviceID}
		}
	}
	for key := range w.queued {
		if _, ok := waiting[key.item]; !ok {
			delete(w.queued, key)
		}
	}
	// Each row keeps its item's wait time, which is the order of the
	// sends; the order of these writes is none.
	for _, c := range waiting {
		if _, graced := pending[c.alert.Item]; graced {
			continue
		}
		for _, d := range devices {
			if c.device != "" && c.device != d.ID {
				continue
			}
			if !w.queue(ctx, d, c) {
				return false
			}
		}
	}

	// The activities are planned at every step, also while the key is
	// held, so their times are known to wait.
	unit, ok := w.planActivities(ctx, st, past, machine)
	if !ok {
		return false
	}
	if w.clock().Before(w.holdUntil) {
		return true
	}
	rows, err := w.store.DuePushes(ctx, w.clock(), 1)
	if err != nil {
		w.logf("the queued rows were not read: %s", redact.Cause(err))
		return false
	}
	if ctx.Err() != nil {
		return true
	}
	// One send a step. When an alert and an activity are both due, the
	// kind that was not sent last goes.
	if unit != nil && (len(rows) == 0 || !w.lastActivity) {
		w.lastActivity = true
		return w.sendActivity(ctx, *unit)
	}
	if len(rows) == 0 {
		return true
	}
	w.lastActivity = false
	return w.send(ctx, rows[0], machine, waiting, replies, names)
}

// send decides and sends the one due row. The snapshot behind waiting,
// replies and names was read for this step: an item that is settled
// since is still sent. A request that has started cannot be recalled.
func (w *Worker) send(ctx context.Context, due task.Push, machine Machine, waiting map[string]candidate, replies map[string]task.OwnerInput, names names) bool {
	created, err := time.Parse(time.RFC3339Nano, due.CreatedAt)
	if now := w.clock(); err != nil || now.Sub(created) > Lifetime {
		return w.move(ctx, now, due, task.PushExpired, due.Reason)
	}
	alert, ok := w.alertOf(ctx, due, created, waiting, replies, names)
	if !ok {
		return w.move(ctx, w.clock(), due, task.PushSettled, "")
	}
	// The hourly budget counts what Apple took, at the send.
	if due.Kind != KindSummary {
		now := w.clock()
		sent, err := w.store.SentPushes(ctx, due.DeviceID, KindSummary, now.Add(-time.Hour))
		if err != nil {
			w.logf("the sent rows were not counted: %s", redact.Cause(err))
			return false
		}
		if sent >= MaxPerHour {
			now = w.clock()
			if !w.move(ctx, now, due, task.PushDropped, "HourlyBudget") {
				return false
			}
			if _, _, err := w.store.QueuePush(ctx, due.DeviceID, summaryItem(now), KindSummary, now, now); err != nil && !errors.Is(err, task.ErrNotFound) {
				w.logf("a row was not recorded: %s", redact.Cause(err))
				return false
			}
			return true
		}
	}
	now := w.clock()
	row, d, err := w.store.DuePush(ctx, due.DeviceID, due.Item, now, service.DeviceIdle)
	if errors.Is(err, task.ErrNotFound) {
		// The device takes no pushes now, or the row is not queued now
		// (then nothing moves).
		return w.move(ctx, w.clock(), due, task.PushSettled, "NoToken")
	}
	if err != nil {
		w.logf("the queued row was not read: %s", redact.Cause(err))
		return false
	}
	req, err := alert.Encode(machine, d.Token, d.Env, w.clock())
	if err != nil {
		return w.move(ctx, w.clock(), row, task.PushFailed, "PayloadTooLarge")
	}
	res := w.sender.Send(ctx, req)
	if ctx.Err() != nil {
		return true // the daemon stops: the row stays queued
	}
	// The answer is in: its time is now, not the step's start.
	done := w.clock()
	row.Attempts++
	row.Status, row.Reason, row.APNsID = res.Status, res.Reason, res.APNsID
	switch res.Outcome {
	case Sent:
		row.State = task.PushSent
		w.setHealth(func(h *service.PushHealth) {
			h.State, h.Reason, h.LastSentAt = service.PushReady, "", task.Stamp(done)
		})
	case Retry:
		row.NextAt = task.Stamp(done.Add(backoff(row.Attempts)))
		w.failed(row, res, done, "")
	case KeyRefused:
		// Nothing is wrong with the row: it stays due, and no row is
		// sent until the hold ends or the key is imported again.
		w.holdUntil = done.Add(maxBackoff)
		w.setHealth(func(h *service.PushHealth) { h.State, h.Reason = service.PushKeyRefused, res.Reason })
		w.failed(row, res, done, "")
	case TokenGone:
		row.State = task.PushFailed
		if _, err := w.store.EndPushToken(ctx, d.ID, d.Token); err != nil {
			w.failed(row, res, done, "; the token was not deleted: "+redact.Cause(err))
		} else {
			w.failed(row, res, done, "; the token was deleted")
		}
	default:
		row.State = task.PushFailed
		w.failed(row, res, done, "")
	}
	if _, err := w.store.MovePush(ctx, row, done); err != nil {
		w.logf("a result was not recorded: %s", redact.Cause(err))
		return false
	}
	return true
}

// failed notes a send that did not pass, in the log and the health.
func (w *Worker) failed(row task.Push, res Result, now time.Time, note string) {
	line := res.Describe() + note
	w.setHealth(func(h *service.PushHealth) { h.LastError, h.LastErrorAt = line, task.Stamp(now) })
	w.logf("%s for device %s: %s", row.Kind, row.DeviceID, line)
}

// queue records candidate c's row for device d once, with the time its
// item began to wait; false when the ledger failed.
func (w *Worker) queue(ctx context.Context, d task.PushDevice, c candidate) bool {
	key := rowKey{d.ID, c.alert.Item}
	if w.queued[key] {
		return true
	}
	if _, _, err := w.store.QueuePush(ctx, d.ID, c.alert.Item, c.alert.Kind, c.since, w.clock()); err != nil {
		if errors.Is(err, task.ErrNotFound) { // the token went since the list
			return true
		}
		w.logf("a row was not recorded: %s", redact.Cause(err))
		return false
	}
	w.queued[key] = true
	return true
}

// alertOf is the alert of a queued row now; ok is false when its item no
// longer waits. A need must still wait. A reply stays true while its
// input is in the window. A summary counts what was dropped since the
// start of the hour its row was made in (created).
func (w *Worker) alertOf(ctx context.Context, row task.Push, created time.Time, waiting map[string]candidate, replies map[string]task.OwnerInput, names names) (Alert, bool) {
	switch row.Kind {
	case KindSummary:
		n, err := w.store.DroppedPushes(ctx, row.DeviceID, created.UTC().Truncate(time.Hour))
		if err != nil || n == 0 {
			return Alert{}, false
		}
		return summaryAlert(created, n), true
	case KindReply:
		in, ok := replies[row.Item]
		if !ok || in.DeviceID != row.DeviceID {
			return Alert{}, false
		}
		return replyAlert(in, names), true
	}
	c, ok := waiting[row.Item]
	return c.alert, ok
}

// move ends a row without a send; false when the ledger failed.
func (w *Worker) move(ctx context.Context, now time.Time, row task.Push, state, reason string) bool {
	row.State, row.Reason = state, reason
	if _, err := w.store.MovePush(ctx, row, now); err != nil {
		w.logf("a result was not recorded: %s", redact.Cause(err))
		return false
	}
	return true
}

// replied reports whether the session that took owner input in has
// answered it, and when the input was delivered: the session is idle
// now, and its last turn start or end is after that time. A session that
// the snapshot does not show, or whose times cannot be read, has not.
func replied(st service.Status, in task.OwnerInput) (delivered time.Time, _ bool) {
	delivered, err := time.Parse(time.RFC3339Nano, in.UpdatedAt)
	if err != nil {
		return time.Time{}, false
	}
	for _, r := range st.Repositories {
		for _, ws := range r.Workspaces {
			for _, a := range ws.Agents {
				if a.Handle != in.To || a.Unbound {
					continue
				}
				active, err := time.Parse(time.RFC3339Nano, a.LastActive)
				return delivered, err == nil && a.Status == task.StatusIdle && active.After(delivered)
			}
		}
	}
	return delivered, false
}

// backoff is the wait before try attempts+1: 1 s, doubled, at most
// maxBackoff.
func backoff(attempts int) time.Duration {
	d := time.Second
	for i := 1; i < attempts && d < maxBackoff; i++ {
		d *= 2
	}
	return min(d, maxBackoff)
}
