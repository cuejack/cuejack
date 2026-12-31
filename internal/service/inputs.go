package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/capability"
	"github.com/cuejack/cuejack/internal/task"
)

// Owner inputs (docs/modules/inputs.md): the owner's text to a session the
// user started, entered there as the user's own input. Owner only; agents
// have no route to it, and a peer send never takes it.

// inputTimeout bounds how long a push session is given to take an input
// (Waits.Input shortens it for tests).
const inputTimeout = 10 * time.Second

// InputRequest sends text with an optional timing and target turn to the
// session with roster handle To. Key is the
// caller's: a repeat with it returns the original and gives nothing again.
type InputRequest struct {
	To     string `json:"to"`
	Text   string `json:"text"`
	Key    string `json:"key"`
	Timing string `json:"timing,omitempty"`
	TurnID string `json:"turnId,omitempty"`
	// Files are the input's files, whose bytes this Mac holds already
	// (DeviceFilesPush); a message with files may have no text.
	Files []federation.FileRef `json:"files,omitempty"`
}

// InputView is an owner input and its state: recorded (not given to the
// session yet, or on its way there now), unknown (given, not confirmed; never given again),
// delivered (the session's harness took it) or refused (Reason says why).
type InputView struct {
	Timing   string `json:"timing,omitempty"`
	TurnID   string `json:"turnId,omitempty"`
	ID       string `json:"id"`
	Key      string `json:"key"`
	To       string `json:"to"`
	DeviceID string `json:"deviceId,omitempty"`
	Text     string `json:"text"`
	// Cut counts the bytes of Text that a conversation answer left out; a
	// read of the input itself gives the whole text.
	Cut int `json:"cut,omitempty"`
	sentFiles
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// ItemAt is when a read of the session's conversation first saw the
	// item that carries the input.
	ItemAt string `json:"itemAt,omitempty"`
	// OpenUntil is set on an entry of a session's open inputs whose time
	// there ends by itself: the absolute time, by the Mac's clock, after
	// which the Mac no longer lists it. A client stops showing the entry
	// then, with no read. A recorded entry has none.
	OpenUntil string `json:"openUntil,omitempty"`
	// Deduplicated: this request repeated an earlier key.
	Deduplicated bool   `json:"deduplicated,omitempty"`
	CreatedAt    string `json:"createdAt"`
	UpdatedAt    string `json:"updatedAt"`
}

// PollInput is an owner input a poll hands the session's driver: report
// sending, then give Text as the user's own prompt, then report delivered
// or refused.
type PollInput struct {
	Timing string `json:"timing,omitempty"`
	TurnID string `json:"turnId,omitempty"`
	ID     string `json:"id"`
	Text   string `json:"text"`
}

// InputReportRequest is a pull driver's report on an input a poll handed
// it: sending right before it gives it, then delivered or refused.
type InputReportRequest struct {
	Originator string `json:"originator"`
	Waiter     string `json:"waiter"`
	InputID    string `json:"inputId"`
	Outcome    string `json:"outcome"`
	Reason     string `json:"reason,omitempty"`
}

// inputUnknown is the reason an unknown input shows, before the cause that
// the ledger holds.
const inputUnknown = "Sent to the session, which did not confirm it. Cuejack does not send it again."

// givingInputs are the inputs that this daemon gives to their sessions now,
// by id. The ledger says unknown from before the hand-over, so that a crash
// never repeats it; while the daemon still waits for the answer, a reader is
// told that the input is on its way. It lives in memory: after a restart
// such an input is unknown.
type givingInputs struct {
	mu  sync.Mutex
	ids map[string]int // how many callers give it: a repeat of the key can race the first
}

// add marks id; the caller runs the returned func once when it no longer
// gives the input.
func (g *givingInputs) add(id string) (done func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ids == nil {
		g.ids = map[string]int{}
	}
	g.ids[id]++
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.ids[id]--; g.ids[id] == 0 {
			delete(g.ids, id)
		}
	}
}

func (g *givingInputs) has(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ids[id] > 0
}

// inputNow is a ledger row as a reader sees it now: an unknown input that
// this daemon still gives is recorded, not yet with its session. One that it
// no longer gives is read again, because its outcome is written before its
// mark goes.
func (s *Service) inputNow(ctx context.Context, in task.OwnerInput) (task.OwnerInput, error) {
	if in.State != task.InputUnknown {
		return in, nil
	}
	if s.giving.has(in.ID) {
		in.State = task.InputRecorded
		return in, nil
	}
	return s.store.InputByID(ctx, in.ID)
}

var inputMessages = messages{
	notFound: "No agent has this handle. List the agents with cuejack agent list.",
	conflict: "This key was used for another message. Use a new key for a new message.",
}

// SendInput records the owner's text to a session the user started before
// it answers (deviceID: the paired device it came from; "" for a local
// owner call), then gives it to the session through its harness plugin:
// a push session takes it now, a pull session's driver takes it from its
// poll. A repeat of the key returns the original; an input never given is
// given then, and one given is never given again.
func (s *Service) SendInput(ctx context.Context, role Role, deviceID string, in InputRequest) (InputView, error) {
	if err := require(role, Owner, "sending input to a session"); err != nil {
		return InputView{}, err
	}
	if in.Text != "" || len(in.Files) == 0 {
		if err := checkText(in.Text); err != nil {
			return InputView{}, err
		}
	}
	if err := checkRefs(in.Files, true); err != nil {
		return InputView{}, err
	}
	if in.To == "" || len(in.To) > 256 {
		return InputView{}, fail(InvalidArgument, "Give to: the handle of the session, at most 256 bytes.")
	}
	if in.Key == "" || len(in.Key) > 256 {
		return InputView{}, fail(InvalidArgument, "Give key: the request key, at most 256 bytes. A retry uses the same key.")
	}
	if in.Timing != "" && in.Timing != "queue" && in.Timing != "steer" && in.Timing != "interrupt" {
		return InputView{}, fail(InvalidArgument, "Choose queue, steer or interrupt for timing.")
	}
	if len(in.TurnID) > 256 {
		return InputView{}, fail(InvalidArgument, "turnId is too long.")
	}
	rec := task.OwnerInput{Key: in.Key, DeviceID: deviceID, To: in.To, Text: in.Text, Timing: in.Timing, TurnID: in.TurnID, Files: namedFiles(in.Files)}
	if len(in.Files) > 0 {
		// An exact repeat reads its record whatever this Mac holds now.
		if _, err := s.store.RepeatedInput(ctx, rec); errors.Is(err, task.ErrNotFound) {
			if a, err := s.store.AgentByHandle(ctx, in.To); err == nil && !s.inputFiles(a) {
				return InputView{}, fail(InvalidArgument, capability.Unsupported("A21", capability.NotDeclared, "").Owner)
			}
			held, release, err := s.linkFiles(ctx, in.Files)
			if err != nil {
				return InputView{}, err
			}
			defer release()
			rec.Files = held
		}
	}
	rec, dedup, err := s.store.RecordInput(ctx, rec)
	if errors.Is(err, task.ErrInputTarget) {
		return InputView{}, s.inputTarget(ctx, in.To)
	}
	if errors.Is(err, task.ErrFilesWait) {
		return InputView{}, fail(Conflict, fmt.Sprintf("%d MB of files already wait for their sessions. Send this again when a session took some.", task.MaxDeviceFiles>>20))
	}
	if err != nil {
		return InputView{}, translate(err, inputMessages)
	}
	if rec.State == task.InputRecorded {
		if rec, err = s.giveInput(ctx, rec); err != nil {
			return InputView{}, translate(err, inputMessages)
		}
	}
	v, err := s.fullView(ctx, rec)
	v.Deduplicated = dedup
	return v, err
}

// inputTarget says why the agent takes no owner input.
func (s *Service) inputTarget(ctx context.Context, handle string) error {
	a, err := s.store.AgentByHandle(ctx, handle)
	switch {
	case err != nil:
		return translate(err, inputMessages)
	case a.Kind == task.KindExecutor:
		return fail(InvalidArgument, "This agent is an executor. Executors are view-only here: only sessions the user started take the owner's messages.")
	case a.Kind != task.KindSession:
		return fail(InvalidArgument, capability.Unsupported("A5", capability.Joined, "").Owner)
	}
	if a.Stopped() {
		return fail(Conflict, "This session is stopped. Nothing was sent or queued.")
	}
	return fail(Conflict, "This session ended. Nothing was sent.")
}

// Input reads one owner input.
func (s *Service) Input(ctx context.Context, role Role, id string) (InputView, error) {
	if err := require(role, Owner, "reading an input"); err != nil {
		return InputView{}, err
	}
	rec, err := s.store.InputByID(ctx, id)
	if err != nil {
		return InputView{}, translate(err, messages{notFound: "No input has this id."})
	}
	return s.fullView(ctx, rec)
}

// giveInput gives a recorded input to a push session now: it checks that
// the session can take input (Ready: no approval or question waits),
// records that it gives it (unknown), then gives it once. A session out of
// Cuejack's reach whose plugin queues input gets it in its harness's queue
// instead. A pull session's input stays recorded for its driver's poll. The
// harness call runs apart from the caller's context, so a caller that goes
// away does not cut it.
func (s *Service) giveInput(ctx context.Context, rec task.OwnerInput) (task.OwnerInput, error) {
	p, native, ok := s.nativeOf(ctx, rec.Originator)
	if ok && p.Kind() == harness.Pull {
		if rec.Timing == "steer" || rec.Timing == "interrupt" {
			modes, supports := p.(harness.PullInputModes)
			target, err := s.sourceTarget(ctx, rec.To)
			if err != nil {
				return rec, err
			}
			o, err := s.store.OriginatorByID(ctx, rec.Originator)
			if err != nil {
				return rec, err
			}
			target.Silent = !o.Live(time.Now())
			found := false
			if supports {
				for _, timing := range modes.InputTimings(target) {
					found = found || timing == rec.Timing
				}
			}
			if !found {
				if _, err := s.store.RefuseInput(ctx, rec.ID, "Not sent: this session does not support that input timing now."); err != nil {
					return rec, err
				}
				return s.store.InputByID(ctx, rec.ID)
			}
		}
		return rec, nil
	}
	// The ledger writes outlive the harness call's deadline: an input
	// given and not answered in time is read back unknown.
	ctx = context.WithoutCancel(ctx)
	hctx, cancel := context.WithTimeout(ctx, s.inputTimeout)
	defer cancel()
	refuse := func(why string) (task.OwnerInput, error) {
		if _, err := s.store.RefuseInput(ctx, rec.ID, why); err != nil {
			return rec, err
		}
		return s.store.InputByID(ctx, rec.ID)
	}
	pusher, isPush := p.(harness.Pusher)
	if !ok || !isPush {
		return refuse("Not sent: no harness plugin can give input to this session.")
	}
	o, err := s.store.OriginatorByID(ctx, rec.Originator)
	if err != nil && !errors.Is(err, task.ErrNotFound) {
		return rec, err
	}
	target := harness.Target{Originator: rec.Originator, Native: native, Address: nonEmpty(o.Address)}
	queuer, queues := p.(harness.InputQueuer)
	give := func(ctx context.Context, id string, in harness.UserInput) error {
		return queuer.QueueInput(ctx, target, id, in)
	}
	sess, err := pusher.Open(hctx, target)
	if err == nil {
		defer sess.Close()
		inputter, ok := sess.(harness.Inputter)
		if !ok {
			return refuse(capability.Unsupported("A5", capability.NotDeclared, "").Owner)
		}
		if _, err = sess.Ready(hctx); err == nil {
			switch {
			case rec.Timing == "":
				give = inputter.Input
			default:
				timed, ok := sess.(harness.TimedInputter)
				if !ok {
					if rec.Timing == "queue" && queues {
						break
					}
					return refuse("Not sent: this session does not support that input timing.")
				}
				give = func(ctx context.Context, id string, in harness.UserInput) error {
					return timed.InputAt(ctx, id, in, rec.Timing, rec.TurnID)
				}
			}
		}
	}
	// A session out of Cuejack's reach takes it in its harness's own queue.
	if err != nil && (!queues || !errors.Is(err, harness.ErrOutOfReach)) {
		return refuse("Not sent: " + err.Error())
	}
	if err != nil && rec.Timing != "" && rec.Timing != "queue" {
		return refuse("Not sent: this session only supports after-turn input.")
	}
	given, err := s.userInput(ctx, rec, true)
	if errors.Is(err, errInputFileLost) {
		return refuse(inputFileLost)
	}
	if err != nil {
		return rec, err
	}
	defer s.giving.add(rec.ID)()
	moved, err := s.store.ClaimInput(ctx, rec.ID)
	if err != nil || !moved {
		if err == nil {
			return s.store.InputByID(ctx, rec.ID) // a concurrent repeat gave it
		}
		return rec, err
	}
	switch err := give(hctx, rec.ID, given); {
	case err == nil:
		_, err = s.store.SettleInput(ctx, rec.ID, task.InputDelivered, "")
		if err != nil {
			return rec, err
		}
	case errors.Is(err, harness.ErrRejected):
		if _, err := s.store.SettleInput(ctx, rec.ID, task.InputRefused, "The session did not take the message: "+err.Error()); err != nil {
			return rec, err
		}
	default:
		// It stays unknown: it may have reached the session.
		cause := err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			cause = "The session gave no answer in time."
		}
		if _, err := s.store.SettleInput(ctx, rec.ID, task.InputUnknown, cause); err != nil {
			return rec, err
		}
	}
	return s.store.InputByID(ctx, rec.ID)
}

// inputNotGiven is why a push input that nothing gave is refused.
const inputNotGiven = "The computer did not hand this message to the session. Send it again."

// refuseNotGiven refuses the inputs to push sessions recorded before at that
// nothing gave: the daemon stopped, or an error came, before the claim. Given now,
// one could follow a newer message that replaced it. A pull session's wait for its
// driver.
func (s *Service) refuseNotGiven(ctx context.Context, at time.Time) error {
	waiting, err := s.store.WaitingInputs(ctx, at)
	for _, in := range waiting {
		if p, ok := s.plugins.For(in.Originator); !ok || p.Kind() != harness.Pull {
			_, e := s.store.RefuseInput(ctx, in.ID, inputNotGiven)
			err = errors.Join(err, e)
		}
	}
	return err
}

// InputText is the text a session gets for an owner input: one line that
// marks it as the user's, from the device it came from, then the text as
// the owner wrote it, then each file by its path (task.FileLines). The line
// has the count of the files and the first digits of the input's id unless the harness records the
// id itself (recorded); the session's first input from a paired device also
// has the phone's note (first).
func InputText(in task.OwnerInput, uses []task.FileUse, recorded, first bool) string {
	text := in.Text
	if lines := task.FileLines(uses, true); lines != "" {
		if text != "" {
			text += "\n\n"
		}
		text += strings.TrimSuffix(lines, "\n")
	}
	id := in.ID
	if recorded {
		id = ""
	}
	return harness.OwnerInputText(in.DeviceName, id, text, len(uses), first)
}

// InputReport records what a pull session's driver did with an input its
// poll handed it, under its current waiter, which the ledger checks in the
// transaction of the move (a missing one is invalid_argument, a replaced
// one conflict, a released one not_found, and nothing changes): sending right before it gives the input, then
// delivered when the harness took it or refused when it proved it did not.
// It reports whether the state moved.
func (s *Service) InputReport(ctx context.Context, role Role, in InputReportRequest) (map[string]bool, error) {
	if err := require(role, Agent, "reporting an input"); err != nil {
		return nil, err
	}
	if _, err := s.pull(in.Originator); err != nil {
		return nil, err
	}
	rec, err := s.store.InputByID(ctx, in.InputID)
	if err == nil && rec.Originator != in.Originator {
		err = task.ErrNotFound
	}
	if err != nil {
		return nil, translate(err, messages{notFound: "no input to this session has this id"})
	}
	switch in.Outcome {
	case "sending", task.InputDelivered, task.InputRefused:
	default:
		return nil, fail(InvalidArgument, "outcome must be sending, delivered or refused")
	}
	if in.Waiter == "" || len(in.Waiter) > 128 {
		return nil, fail(InvalidArgument, waiterMessages.invalid)
	}
	given := func() {}
	if in.Outcome == "sending" && rec.State == task.InputRecorded {
		given = s.giving.add(rec.ID)
	}
	// The ledger checks the waiter in the transaction of the move.
	moved, err := s.store.ReportInput(ctx, rec.ID, in.Originator, in.Waiter, in.Outcome, in.Reason)
	if moved && in.Outcome == "sending" {
		// The driver gives it now, and reports within the time that a push
		// session has; a driver that does not leaves it unknown.
		time.AfterFunc(s.inputTimeout, given)
	} else {
		given()
	}
	return map[string]bool{"recorded": moved}, translate(err, waiterMessages)
}

func inputView(in task.OwnerInput) InputView {
	v := InputView{Timing: in.Timing, TurnID: in.TurnID, ID: in.ID, Key: in.Key, To: in.To, DeviceID: in.DeviceID, Text: in.Text, State: in.State,
		Reason: in.Reason, ItemAt: in.ItemAt, CreatedAt: in.CreatedAt, UpdatedAt: in.UpdatedAt}
	if v.State == task.InputUnknown {
		v.Reason = strings.TrimSuffix(inputUnknown+" "+in.Reason, " ")
	}
	return v
}
