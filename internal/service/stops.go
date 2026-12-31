package service

import (
	"context"
	"errors"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/capability"
	"github.com/cuejack/cuejack/internal/task"
)

// Owner stops: the owner ends the current turn of a session the user started,
// as Esc in its terminal. Owner only; agents have no route to it.

// StopRequest stops turn TurnID of the session with roster handle To. Key
// is the caller's: a repeat with it returns the original and acts on
// nothing again.
type StopRequest struct {
	To     string `json:"to"`
	TurnID string `json:"turnId"`
	Key    string `json:"key"`
}

// StopView is an owner stop and its state: recorded (not acted on yet),
// unknown (the session was asked; never asked again), ended (the session
// ended the turn) or refused (Reason says why).
type StopView struct {
	ID       string `json:"id"`
	Key      string `json:"key"`
	To       string `json:"to"`
	TurnID   string `json:"turnId"`
	DeviceID string `json:"deviceId,omitempty"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	// Deduplicated: this request repeated an earlier key.
	Deduplicated bool   `json:"deduplicated,omitempty"`
	CreatedAt    string `json:"createdAt"`
	UpdatedAt    string `json:"updatedAt"`
}

// PollStop is an owner stop a poll hands the session's driver: if turn
// TurnID runs, report sending, end it, then report ended; else report
// refused.
type PollStop struct {
	ID     string `json:"id"`
	TurnID string `json:"turnId"`
}

// StopReportRequest is a pull driver's report on a stop a poll handed it:
// sending right before it ends the turn, then ended; or refused, with the
// reason, when it did not end it.
type StopReportRequest struct {
	Originator string `json:"originator"`
	Waiter     string `json:"waiter"`
	StopID     string `json:"stopId"`
	Outcome    string `json:"outcome"`
	Reason     string `json:"reason,omitempty"`
}

// Stop reasons the owner sees.
const (
	stopMovedOn = "The turn moved on."
	stopUnknown = "The session was asked to stop the turn and did not confirm it. Cuejack does not ask again."
)

var stopMessages = messages{
	notFound: "No agent has this handle. List the agents with cuejack agent list.",
	conflict: "This key was used for another stop. Use a new key for a new stop.",
}

// SendStop records the owner's stop of a turn before it answers (deviceID:
// the paired device it came from; "" for a local owner call), then acts on
// it through the session's harness plugin: a push session's turn is ended
// now, a pull session's driver takes the stop from its poll. A repeat of the
// key returns the original; a stop never acted on is acted on then, and
// one acted on is never acted on again.
func (s *Service) SendStop(ctx context.Context, role Role, deviceID string, in StopRequest) (StopView, error) {
	if err := require(role, Owner, "stopping a turn"); err != nil {
		return StopView{}, err
	}
	if in.To == "" || len(in.To) > 256 {
		return StopView{}, fail(InvalidArgument, "Give to: the handle of the session, at most 256 bytes.")
	}
	if in.TurnID == "" || len(in.TurnID) > 256 {
		return StopView{}, fail(InvalidArgument, "Give turnId: the turn to stop, at most 256 bytes.")
	}
	if in.Key == "" || len(in.Key) > 256 {
		return StopView{}, fail(InvalidArgument, "Give key: the request key, at most 256 bytes. A retry uses the same key.")
	}
	rec, dedup, err := s.store.RecordStop(ctx, task.OwnerStop{Key: in.Key, DeviceID: deviceID, To: in.To, TurnID: in.TurnID})
	if errors.Is(err, task.ErrInputTarget) {
		return StopView{}, s.stopTarget(ctx, in.To)
	}
	if err != nil {
		return StopView{}, translate(err, stopMessages)
	}
	if rec.State == task.StopRecorded {
		if rec, err = s.giveStop(ctx, rec); err != nil {
			return StopView{}, translate(err, stopMessages)
		}
	}
	v := stopView(rec)
	v.Deduplicated = dedup
	return v, nil
}

// stopTarget says why the agent's turn cannot be stopped from here.
func (s *Service) stopTarget(ctx context.Context, handle string) error {
	a, err := s.store.AgentByHandle(ctx, handle)
	switch {
	case err != nil:
		return translate(err, stopMessages)
	case a.Kind == task.KindExecutor:
		return fail(InvalidArgument, "This agent is an executor. Cancel the task instead.")
	case a.Kind != task.KindSession:
		return fail(InvalidArgument, capability.Unsupported("A6", capability.Joined, "").Owner)
	}
	return fail(Conflict, "This session ended. Nothing was stopped.")
}

// giveStop acts on a recorded stop of a push session now, bounded to
// inputTimeout and apart from the caller's context: it checks that the
// session can be reached and does not wait on its user (Ready), records
// that it asks (unknown), then asks once. A pull session's stop stays
// recorded for its driver's poll.
func (s *Service) giveStop(ctx context.Context, rec task.OwnerStop) (task.OwnerStop, error) {
	p, native, ok := s.nativeOf(ctx, rec.Originator)
	if ok && p.Kind() == harness.Pull {
		return rec, nil
	}
	ctx = context.WithoutCancel(ctx)
	hctx, cancel := context.WithTimeout(ctx, s.inputTimeout)
	defer cancel()
	refuse := func(why string) (task.OwnerStop, error) {
		if _, err := s.store.RefuseStop(ctx, rec.ID, why); err != nil {
			return rec, err
		}
		return s.store.StopByID(ctx, rec.ID)
	}
	pusher, isPush := p.(harness.Pusher)
	if !ok || !isPush {
		return refuse("Not stopped: no harness plugin can stop this session's turn.")
	}
	o, err := s.store.OriginatorByID(ctx, rec.Originator)
	if err != nil && !errors.Is(err, task.ErrNotFound) {
		return rec, err
	}
	sess, err := pusher.Open(hctx, harness.Target{Originator: rec.Originator, Native: native, Address: nonEmpty(o.Address)})
	if err != nil {
		return refuse(notStopped(err, s.placeOf(ctx, p, rec.To)))
	}
	defer sess.Close()
	stopper, ok := sess.(harness.Stopper)
	if !ok {
		return refuse(capability.Unsupported("A6", capability.NotDeclared, "").Owner)
	}
	if _, err := sess.Ready(hctx); err != nil {
		return refuse(notStopped(err, s.placeOf(ctx, p, rec.To)))
	}
	moved, err := s.store.ClaimStop(ctx, rec.ID)
	if err != nil || !moved {
		if err == nil {
			return s.store.StopByID(ctx, rec.ID) // a concurrent repeat acted on it
		}
		return rec, err
	}
	switch err := stopper.Stop(hctx, rec.TurnID); {
	case err == nil:
		if _, err := s.store.SettleStop(ctx, rec.ID, task.StopEnded, ""); err != nil {
			return rec, err
		}
	case errors.Is(err, harness.ErrTurnMovedOn):
		if _, err := s.store.SettleStop(ctx, rec.ID, task.StopRefused, stopMovedOn); err != nil {
			return rec, err
		}
	case errors.Is(err, harness.ErrRejected):
		if _, err := s.store.SettleStop(ctx, rec.ID, task.StopRefused, "The session did not stop the turn: "+err.Error()); err != nil {
			return rec, err
		}
	}
	// Any other error leaves it unknown: the turn may have been stopped.
	return s.store.StopByID(ctx, rec.ID)
}

// StopReport records what a pull session's driver did with a stop its poll
// handed it, under its current waiter, which the ledger checks in the
// transaction of the move (as InputReport): sending right before it ends
// the turn, then ended; refused when the turn was not the running one or
// the harness refused it. It reports whether the state moved.
func (s *Service) StopReport(ctx context.Context, role Role, in StopReportRequest) (map[string]bool, error) {
	if err := require(role, Agent, "reporting a stop"); err != nil {
		return nil, err
	}
	if _, err := s.pull(in.Originator); err != nil {
		return nil, err
	}
	rec, err := s.store.StopByID(ctx, in.StopID)
	if err == nil && rec.Originator != in.Originator {
		err = task.ErrNotFound
	}
	if err != nil {
		return nil, translate(err, messages{notFound: "no stop of this session has this id"})
	}
	switch in.Outcome {
	case "sending", task.StopEnded, task.StopRefused:
	default:
		return nil, fail(InvalidArgument, "outcome must be sending, ended or refused")
	}
	if in.Waiter == "" || len(in.Waiter) > 128 {
		return nil, fail(InvalidArgument, waiterMessages.invalid)
	}
	moved, err := s.store.ReportStop(ctx, rec.ID, in.Originator, in.Waiter, in.Outcome, in.Reason)
	return map[string]bool{"recorded": moved}, translate(err, waiterMessages)
}

func stopView(st task.OwnerStop) StopView {
	v := StopView{ID: st.ID, Key: st.Key, To: st.To, TurnID: st.TurnID, DeviceID: st.DeviceID, State: st.State,
		Reason: st.Reason, CreatedAt: st.CreatedAt, UpdatedAt: st.UpdatedAt}
	if v.State == task.StopUnknown && v.Reason == "" {
		v.Reason = stopUnknown
	}
	return v
}

// notStopped is a stop's refusal for an Open or Ready error: a session out of
// Cuejack's reach in one short line that names its place, else the error.
func notStopped(err error, place capability.Place) string {
	if errors.Is(err, harness.ErrOutOfReach) {
		return capability.Unsupported("A6", capability.OutOfReach, place).Owner
	}
	return "Not stopped: " + err.Error()
}

// placeOf is where the session of handle runs now, by its recorded surface,
// when that surface is evidence of it: the session reported it. A MadeInReader
// plugin's surface is where the session was made, which says nothing of where
// it runs now, and an entry that cannot be read says nothing either: no place
// ("", the neutral text).
func (s *Service) placeOf(ctx context.Context, p harness.Attached, handle string) capability.Place {
	if _, made := p.(harness.MadeInReader); made {
		return ""
	}
	a, err := s.store.AgentByHandle(ctx, handle)
	if sp, ok := p.(harness.Surfaced); ok && err == nil {
		for _, x := range sp.Surfaces() {
			if x.Name == a.Surface {
				return capability.PlaceOf(x.Desktop)
			}
		}
	}
	return ""
}
