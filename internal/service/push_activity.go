package service

import (
	"context"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/task"
)

// The Live Activity on the owner's phone (docs/modules/push-activity.md):
// one activity shows the owner's delegated work that runs now, on this
// Mac and on the machines it views. The service keeps the activity's
// update token; the push worker (internal/push) builds the content and
// sends it.

// ActivityLife is how long this Mac updates one activity: at that age it sends
// the end.
const ActivityLife = 4 * time.Hour

// ActivityVersion is ActivityContent.V: the app ignores a version it
// does not know.
const ActivityVersion = 1

// Activity row states.
const (
	ActivityNeeds   = "needs"
	ActivityWorking = "working"
)

// ActivityContent is the one document a Live Activity shows: the worker builds
// it from the typed status, sends it as the content state, and gives it to the
// app for the activity's start. Times are Unix seconds: the system decodes a
// content state with its default strategies, which read a date as seconds since
// 2001.
type ActivityContent struct {
	V int `json:"v"`
	// At is when the Mac built it.
	At int64 `json:"at"`
	// Working counts the agents whose status is working, on this Mac and on the
	// machines it sees; Needs what waits for the owner there after its grace.
	Working int `json:"working"`
	Needs   int `json:"needs"`
	// Need is the need that has waited longest; nil when Needs is 0.
	Need *ActivityNeed `json:"need,omitempty"`
	// Last is the newest change of a task; nil when the status has none.
	Last *ActivityChange `json:"last,omitempty"`
	// Rows are at most 3: the needs, the oldest first, then the agents
	// that have worked longest. The expanded presentation shows them.
	Rows []ActivityRow `json:"rows"`
	// NotCounted names the paired machines that this Mac does not see
	// now: their work is not in the counts, so a count can be low and is
	// never high.
	NotCounted []string `json:"notCounted,omitempty"`
	// Ended is true only in the content of the end that follows 5
	// minutes without work and without a need.
	Ended bool `json:"ended,omitempty"`
	// Card is the face of its card: the gold one of Need, the back in the
	// end; empty while nothing waits, when the app's own mark shows.
	Card string `json:"card,omitempty"`
}

// ActivityCardBack is the card of an activity that ended quietly: the
// card's back (ownerview.FaceBack).
const ActivityCardBack = "back"

// ActivityNeed is the "needs you" line: the fixed state word, the agent's name
// as it may leave the machine, and where a tap leads: the members of an alert's
// cj.
type ActivityNeed struct {
	Word    string `json:"word"`
	Name    string `json:"name"`
	Since   int64  `json:"since"`
	Machine string `json:"machine"`
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Handle  string `json:"handle,omitempty"`
}

// ActivityChange is the newest change of a task: its executor's name,
// one of the words started, done, failed, canceled, and its time.
type ActivityChange struct {
	Name  string `json:"name"`
	State string `json:"state"`
	At    int64  `json:"at"`
}

// ActivityRow is one row of the expanded presentation. Since is 0 when
// the status does not say when the state began.
type ActivityRow struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Since int64  `json:"since,omitempty"`
}

// PushActivityRegistration is a device's write "this is the update token of my
// activity". Seq is the device's one number for all its push writes.
type PushActivityRegistration struct {
	// Activity is the activity's identity as iOS gives it.
	Activity string `json:"activity"`
	// Token is a secret by type: no format or encoding shows it.
	Token       redact.Secret `json:"token"`
	Environment string        `json:"environment"`
	Seq         *int64        `json:"seq"`
}

// PushActivityEnd is a device's write "my activity is over".
type PushActivityEnd struct {
	Activity string `json:"activity"`
	Seq      *int64 `json:"seq"`
}

// PushActivity is a device's Live Activity on this Mac. It never holds
// the token.
type PushActivity struct {
	// Active: this Mac holds an update token and sends updates.
	Active bool `json:"active"`
	// Activity is the identity of the activity this Mac knows; "" for none.
	Activity string `json:"activity,omitempty"`
	// StartedAt is when this Mac first registered it, Until when it ends
	// it (ActivityLife later).
	StartedAt string `json:"startedAt,omitempty"`
	Until     string `json:"until,omitempty"`
	// Content is what the activity shows now, for the activity's start;
	// nil when this daemon runs no push worker or the status was not read.
	Content *ActivityContent `json:"content,omitempty"`
}

var activityMessages = messages{
	invalid:  "The activity is 1 to 64 letters, digits and hyphens, the token is 64 to 400 hex characters, the environment is production or sandbox, and seq is a whole number from 0 to 2^53.",
	notFound: "This device is not paired, or it was revoked.",
}

func activityOf(d task.ActivityDevice) PushActivity {
	out := PushActivity{Active: !d.Token.Empty(), Activity: d.Activity, StartedAt: d.StartedAt}
	if at, err := time.Parse(time.RFC3339Nano, d.StartedAt); err == nil {
		out.Until = task.Stamp(at.Add(ActivityLife))
	}
	return out
}

// activityWritten is the answer of an activity write: the device's push state
// with its activity, and whether the write is what the Mac holds. d is the
// record that the write's transaction read: no second read is in the answer.
func (s *Service) activityWritten(ctx context.Context, d task.PushDevice, seq int64, holds bool) (PushState, error) {
	st, err := s.pushState(ctx, d)
	if err != nil {
		return PushState{}, err
	}
	st.Outcome = PushSuperseded
	if d.Seq == seq && holds {
		st.Outcome = PushApplied
	}
	return st, nil
}

// RegisterActivity is the device's write "this is the update token of my
// activity". The device id is the caller's own, from its channel key. Owner
// only.
func (s *Service) RegisterActivity(ctx context.Context, role Role, deviceID string, in PushActivityRegistration) (PushState, error) {
	if err := require(role, Owner, "registering a Live Activity"); err != nil {
		return PushState{}, err
	}
	if in.Seq == nil {
		return PushState{}, translate(task.ErrInvalid, activityMessages)
	}
	token := redact.NewSecret(strings.ToLower(in.Token.Reveal()))
	d, err := s.store.RegisterActivity(ctx, deviceID, in.Activity, token, in.Environment, *in.Seq)
	if err != nil {
		return PushState{}, translate(err, activityMessages)
	}
	if s.pusher != nil {
		s.pusher.Kick()
	}
	return s.activityWritten(ctx, d, *in.Seq, d.Activity.Activity == in.Activity && d.Activity.Token.Equal(token) && d.Activity.Env == in.Environment)
}

// EndActivity is the device's write "my activity is over", under the
// same rule. It is applied when the Mac holds its number: the Mac then
// holds no token of the named activity. Owner only.
func (s *Service) EndActivity(ctx context.Context, role Role, deviceID string, in PushActivityEnd) (PushState, error) {
	if err := require(role, Owner, "ending a Live Activity"); err != nil {
		return PushState{}, err
	}
	if in.Seq == nil {
		return PushState{}, translate(task.ErrInvalid, activityMessages)
	}
	d, err := s.store.EndActivity(ctx, deviceID, in.Activity, *in.Seq)
	if err != nil {
		return PushState{}, translate(err, activityMessages)
	}
	if s.pusher != nil {
		s.pusher.Kick()
	}
	return s.activityWritten(ctx, d, *in.Seq, d.Activity.Activity != in.Activity)
}
