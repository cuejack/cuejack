package push

import (
	"context"
	"errors"
	"time"

	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The worker's Live Activity pass. activityFate decides an end,
// finishActivity takes an activity out of the Mac's hands, and
// sendActivity sends.

// The activity's bounds.
const (
	// ActivityCoalesce is the least time between two updates of one
	// activity: changes in between go as one.
	ActivityCoalesce = 15 * time.Second
	// ActivityRefresh is how long after an update the same content is
	// sent again, so the activity does not go stale while the Mac lives.
	ActivityRefresh = 10 * time.Minute
	// ActivityStale is how long after an update iOS marks the activity
	// stale when no other update came.
	ActivityStale = 15 * time.Minute
	// ActivityIdleEnd is how long nothing works and nothing waits before
	// the Mac ends the activity.
	ActivityIdleEnd = 5 * time.Minute
	// ActivityDismiss is how long an ended activity stays on the Lock
	// Screen.
	ActivityDismiss = 15 * time.Minute
)

// activityState is what the loop remembers of one device's activity.
type activityState struct {
	activity string
	// ending is the end that was started and is not settled yet: its
	// request went to Apple at least once. It stays until the activity
	// is finished, replaced or past its deadline (activityFate).
	ending ending
	// finish is the finish that was decided and whose ledger write has
	// not succeeded yet: the token it is for, and why. While it is set
	// for the row's token the activity is over (activityFate): nothing
	// is sent for it, and each pass tries the write again.
	finish *pendingFinish
	// digest and sentAt are the last content Apple took and when; needs
	// its needs count.
	digest string
	sentAt time.Time
	needs  int
	// idleSince is when the loop first saw nothing work and nothing wait.
	idleSince time.Time
	// tries counts the sends in a row that did not pass; retryAt is the
	// earliest next one.
	tries   int
	retryAt time.Time
	// The activity's two alarms, set by each plan: due, when its next
	// send is due, and bound, when the clock alone changes its fate
	// (zero: none). They go with this memory: a finished activity wakes
	// nothing.
	due   time.Time
	bound time.Time
}

// pendingFinish is a finish whose ledger write failed.
type pendingFinish struct {
	// token is the update token the finish removes: the fence. Another
	// token on the row is another registration, which this finish does
	// not touch.
	token redact.Secret
	why   string
}

// activityUnit is one send that is due: for which device, what the
// status shows, and whether an update of it is urgent. It does not say
// whether the send is an update or an end: sendActivity decides that
// from the row and the clock when it sends.
type activityUnit struct {
	device  task.ActivityDevice
	content service.ActivityContent
	urgent  bool
	due     time.Time
}

// Activity is what a Live Activity shows now, from a status read for
// this call (service.PushRuntime). It keeps no memory of the loop: a
// need whose time the status does not give counts after its grace from
// this read.
func (w *Worker) Activity(ctx context.Context) (service.ActivityContent, error) {
	st, err := w.src.Status(ctx, service.Owner, service.StatusRequest{})
	if err != nil {
		return service.ActivityContent{}, err
	}
	id, name, err := w.src.PushMachine(ctx)
	if err != nil {
		return service.ActivityContent{}, err
	}
	now := w.clock()
	own, _ := gracedNeeds(st, nil, now, w.opt.Grace)
	c, _ := buildActivity(st, own, Machine{ID: id, Name: name}, now, w.opt.Grace)
	return c, nil
}

// ending is why an activity ends; notEnding: it does not.
type ending int

const (
	notEnding ending = iota
	// endQuiet: nothing worked and nothing waited for ActivityIdleEnd.
	// Its final update says ended.
	endQuiet
	// endLife: ActivityLife after its start. Its final update has the
	// content as it is.
	endLife
	// endOver: at or past its deadline, or its start cannot be read.
	// No final update can be sent any more.
	endOver
)

// fate is the decision about an activity's end at one moment: whether
// it ends and why, and bound, the next moment at which the clock alone
// changes the decision (zero: none).
type fate struct {
	end   ending
	bound time.Time
}

// activityFate decides whether the activity of row d ends at now, and
// why. quiet says that nothing works and nothing waits now. s is the
// loop's memory of the activity, nil when the caller has none;
// then only the row's own bounds decide.
func activityFate(d task.ActivityDevice, s *activityState, quiet bool, now time.Time) fate {
	started, err := time.Parse(time.RFC3339Nano, d.StartedAt)
	if err != nil {
		return fate{end: endOver}
	}
	life := started.Add(service.ActivityLife)
	deadline := life.Add(Lifetime)
	mine := s != nil && s.activity == d.Activity
	switch {
	case !now.Before(deadline):
		return fate{end: endOver}
	case mine && s.finish != nil && s.finish.token.Equal(d.Token):
		return fate{end: endOver}
	case mine && s.ending != notEnding:
		return fate{s.ending, deadline}
	case !now.Before(life):
		return fate{endLife, deadline}
	}
	if s != nil && quiet && !s.idleSince.IsZero() {
		if at := s.idleSince.Add(ActivityIdleEnd); !now.Before(at) {
			return fate{endQuiet, deadline}
		} else if at.Before(life) {
			return fate{notEnding, at}
		}
	}
	return fate{notEnding, life}
}

// finishActivity takes the activity of row d out of this Mac's hands.
// It reports false when the ledger write failed; the memory then keeps
// the decision (s.finish) for the next pass (liveActivities).
func (w *Worker) finishActivity(ctx context.Context, d task.ActivityDevice, why string) bool {
	s := w.activities[d.ID]
	if s != nil && s.activity != d.Activity {
		s = nil
	}
	if s != nil && s.finish != nil && s.finish.token.Equal(d.Token) {
		// The retry of a finish says why the finish was decided.
		why = s.finish.why
	}
	if _, err := w.store.EndActivityToken(ctx, d.ID, d.Token); err != nil {
		if s != nil {
			s.finish = &pendingFinish{token: d.Token, why: why}
		}
		w.logf("activity for device %s: %s; the token was not removed: %s", d.ID, why, redact.Cause(err))
		return false
	}
	if s != nil {
		delete(w.activities, d.ID)
		w.setHealth(func(h *service.PushHealth) { h.Activities = len(w.activities) })
	}
	w.logf("activity for device %s: %s; the token was removed", d.ID, why)
	return true
}

// liveActivities lists the devices whose activity takes updates, after
// it finished each one that is over (activityFate). The loop calls it
// also without a sender, where no step runs. bound is the earliest
// moment at which the clock alone changes an activity's fate.
func (w *Worker) liveActivities(ctx context.Context) (live []task.ActivityDevice, bound time.Time, _ error) {
	devices, err := w.store.ActivityDevices(ctx, w.clock(), service.DeviceIdle)
	if err != nil {
		return nil, time.Time{}, err
	}
	for _, d := range devices {
		f := activityFate(d, w.activities[d.ID], false, w.clock())
		if f.end == endOver {
			if !w.finishActivity(ctx, d, "its time is over") {
				return nil, time.Time{}, errors.New("push: an activity was not finished")
			}
			continue
		}
		live = append(live, d)
		if bound.IsZero() || f.bound.Before(bound) {
			bound = f.bound
		}
	}
	return live, bound, nil
}

// activityAlarms are the loop's two alarms for its activities (zero:
// none): send, the earliest moment a send is due (a held key delays
// it), and bound, the earliest moment the clock alone changes an
// activity's fate (nothing delays it). They are read from the memory of
// the activities that are not finished.
func (w *Worker) activityAlarms() (send, bound time.Time) {
	sooner := func(alarm *time.Time, at time.Time) {
		if !at.IsZero() && (alarm.IsZero() || at.Before(*alarm)) {
			*alarm = at
		}
	}
	for _, s := range w.activities {
		sooner(&send, s.due)
		sooner(&bound, s.bound)
	}
	if len(w.activities) > 0 {
		sooner(&send, w.activityGrace)
	}
	return send, bound
}

// planActivities finds, for snapshot st, the send that has been due
// longest, or nil, and sets each activity's alarms (activityAlarms).
// own are this Mac's needs past their grace.
func (w *Worker) planActivities(ctx context.Context, st service.Status, own []waitingNeed, machine Machine) (*activityUnit, bool) {
	devices, _, err := w.liveActivities(ctx)
	if err != nil {
		w.logf("the activities were not read: %s", redact.Cause(err))
		return nil, false
	}
	w.setHealth(func(h *service.PushHealth) { h.Activities = len(devices) })
	w.activityGrace = time.Time{}
	if len(devices) == 0 {
		w.activities = map[string]*activityState{}
		return nil, true
	}
	now := w.clock()
	content, nextGrace := buildActivity(st, own, machine, now, w.opt.Grace)
	digest := activityDigest(content)
	quiet := activityQuiet(content)
	// The end of a grace on another machine changes the content.
	w.activityGrace = nextGrace
	live := map[string]bool{}
	var first *activityUnit
	for _, d := range devices {
		live[d.ID] = true
		s := w.activities[d.ID]
		if s == nil || s.activity != d.Activity {
			s = &activityState{activity: d.Activity}
			w.activities[d.ID] = s
		}
		if s.finish != nil && !s.finish.token.Equal(d.Token) {
			// The row has another token: that registration is not the
			// one the finish was for.
			s.finish = nil
		}
		if !quiet {
			s.idleSince = time.Time{}
		} else if s.idleSince.IsZero() {
			s.idleSince = now
		}
		f := activityFate(d, s, quiet, now)
		u := activityUnit{device: d, content: content}
		switch {
		case f.end != notEnding, s.sentAt.IsZero():
			// An end, and the first update, are due at once. (An
			// activity that is over is due too: sendActivity finishes
			// it without a request.)
			u.due = now
		case digest != s.digest:
			u.due = s.sentAt.Add(ActivityCoalesce)
			u.urgent = content.Needs > s.needs
		default:
			u.due = s.sentAt.Add(ActivityRefresh)
		}
		if f.end != endOver && u.due.Before(s.retryAt) {
			u.due = s.retryAt
		}
		s.due, s.bound = u.due, f.bound
		if !u.due.After(now) && (first == nil || u.due.Before(first.due)) {
			unit := u
			first = &unit
		}
	}
	for id := range w.activities {
		if !live[id] {
			delete(w.activities, id)
		}
	}
	return first, true
}

// activityQuiet reports whether content c shows nothing that works and
// nothing that waits.
func activityQuiet(c service.ActivityContent) bool { return c.Working == 0 && c.Needs == 0 }

// sendActivity sends the one activity event that is due for u's device,
// or finishes the activity without one. The plan's own decision is not
// used: time can pass between the plan and the read here.
func (w *Worker) sendActivity(ctx context.Context, u activityUnit) bool {
	d, err := w.store.ActivityOf(ctx, u.device.ID)
	if errors.Is(err, task.ErrNotFound) || (err == nil && (d.Token.Empty() || d.Activity != u.device.Activity)) {
		delete(w.activities, u.device.ID)
		return true
	}
	if err != nil {
		w.logf("the activity was not read: %s", redact.Cause(err))
		return false
	}
	s := w.activities[d.ID]
	if s == nil {
		return true
	}
	quiet := activityQuiet(u.content)
	f := activityFate(d, s, quiet, w.clock())
	if f.end == endOver {
		return w.finishActivity(ctx, d, "its time is over")
	}
	event := activityUpdate
	if f.end != notEnding {
		// The end starts here; it is this end until it is settled. Its
		// content is the newest: it says ended only for a quiet end
		// while nothing works.
		event, s.ending, u.urgent = activityEnd, f.end, false
		if u.content.Ended = f.end == endQuiet && quiet; u.content.Ended {
			u.content.Card = service.ActivityCardBack
		}
	}
	u.content.At = w.clock().Unix()
	// A payload over Apple's bound is a refusal for good, made here: it
	// takes the path of Apple's own.
	res := Result{Outcome: Refused, Reason: "PayloadTooLarge"}
	if req, err := encodeActivity(u.content, event, d.Token, d.Env, w.clock(), u.urgent); err == nil {
		res = w.sender.Send(ctx, req)
		if ctx.Err() != nil {
			return true
		}
	}
	done := w.clock()
	switch res.Outcome {
	case Sent:
		s.digest, s.sentAt, s.needs, s.tries, s.retryAt = activityDigest(u.content), done, u.content.Needs, 0, time.Time{}
		w.setHealth(func(h *service.PushHealth) {
			h.State, h.Reason, h.LastSentAt = service.PushReady, "", task.Stamp(done)
		})
		if event == activityEnd {
			return w.finishActivity(ctx, d, "ended")
		}
	case TokenGone:
		w.activityFailed(d, res, done)
		return w.finishActivity(ctx, d, "Apple ended the token")
	case KeyRefused:
		w.holdUntil = done.Add(maxBackoff)
		w.setHealth(func(h *service.PushHealth) { h.State, h.Reason = service.PushKeyRefused, res.Reason })
		w.activityFailed(d, res, done)
	case Retry:
		s.tries++
		s.retryAt = done.Add(backoff(s.tries))
		w.activityFailed(d, res, done)
	default:
		// Refused for good. An end is over with it: the activity turns
		// stale on the phone by its stale date. An update's content is
		// not sent again before the refresh.
		w.activityFailed(d, res, done)
		if event == activityEnd {
			return w.finishActivity(ctx, d, "the end was refused")
		}
		s.digest, s.sentAt, s.needs = activityDigest(u.content), done, u.content.Needs
	}
	return true
}

func (w *Worker) activityFailed(d task.ActivityDevice, res Result, now time.Time) {
	line := res.Describe()
	w.setHealth(func(h *service.PushHealth) { h.LastError, h.LastErrorAt = line, task.Stamp(now) })
	w.logf("activity for device %s: %s", d.ID, line)
}
