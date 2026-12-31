package menubar

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

type Update struct {
	Model         Model
	Notifications []Notification
	Busy          bool
	Error         error
}

// Worker owns the controller. Socket/supervisor work is serialized here, never
// on the UI thread. Submit is bounded and returns without waiting for I/O.
type Worker struct {
	commands chan []byte
	Updates  chan Update
	busy     atomic.Bool
	told     func() // Controller.Published
	ctx      context.Context
	ui       UI
}

func (w *Worker) Busy() bool { return w.busy.Load() }
func StartWorker(ctx context.Context, c *Controller, ui UI) *Worker {
	w := &Worker{commands: make(chan []byte, 1), Updates: make(chan Update, 1), told: c.Published, ctx: ctx, ui: ui}
	go w.run(c)
	return w
}
func (w *Worker) Submit(raw []byte) error {
	if !w.ui.IsOpen() {
		return errors.New("open the popover before using its controls")
	}
	if _, err := DecodeAction(raw); err != nil {
		return err
	}
	if w.ctx.Err() != nil {
		return w.ctx.Err()
	}
	if !w.busy.CompareAndSwap(false, true) {
		return errors.New("wait for the current action")
	}
	select {
	case w.commands <- append([]byte(nil), raw...):
		return nil
	default:
		w.busy.Store(false)
		return errors.New("wait for the current action")
	}
}
func (w *Worker) publish(u Update) bool {
	u.Model.NoPhoneApp = !service.PhoneApp
	select {
	case w.Updates <- u:
		if w.told != nil {
			w.told()
		}
		return true
	case <-w.ctx.Done():
		return false
	}
}

// waiting says whether a click waits for the worker: a running poll then
// skips its remaining parts.
func (w *Worker) waiting() bool { return len(w.commands) > 0 }

func (w *Worker) run(c *Controller) {
	// Every exit, a cancelled publish too, ends an action's busy state, so
	// it never outlives the worker.
	defer w.busy.Store(false)
	// A routine poll over a good snapshot shows nothing; the reading form
	// shows without a good read or after an explicit Retry.
	// The poll after an action ends the action's busy state with its list,
	// which shows the action's effect.
	poll := func(retry, after bool) bool {
		if retry || !c.Model.StatusRead || c.Model.Stale || c.Model.Loading {
			reading := c.Model
			reading.Reading = true
			if !w.publish(Update{Model: reading, Busy: w.busy.Load()}) {
				return false
			}
		}
		m, notes := c.pollVisible(w.ctx, w.ui.IsOpen, w.waiting)
		// The action's list is not busy, but the action's admission ends
		// only once the list is published: until then no second action
		// is accepted.
		ok := w.publish(Update{Model: m, Notifications: notes, Busy: w.busy.Load() && !after})
		if after {
			w.busy.Store(false)
		}
		if !ok {
			return false
		}
		// So does an open line of finished workspaces that changed.
		if !w.waiting() && c.finishedDue(w.ui.IsOpen()) && !w.publish(Update{Model: c.readFinished(w.ctx), Busy: w.busy.Load()}) {
			return false
		}
		// The tokens are read after the list is out, so a slow paired
		// machine never holds the list. A waiting click goes first; they
		// stay due for the next poll.
		if !w.waiting() && c.tokensDue(w.ui.IsOpen()) && !w.publish(Update{Model: c.readTokens(w.ctx), Busy: w.busy.Load()}) {
			return false
		}
		// The limit cards come after the tokens, by the same rule.
		if !w.waiting() && c.limitsDue(w.ui.IsOpen()) {
			return w.publish(Update{Model: c.readLimits(w.ctx), Busy: w.busy.Load()})
		}
		return true
	}
	// An action that takes a while shows what it does.
	c.show = func() { w.publish(Update{Model: c.Model, Busy: true}) }
	if !poll(false, false) {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-w.ctx.Done():
			return
		case raw := <-w.commands:
			err := c.Handle(w.ctx, raw, w.ui)
			// A failed action has no follow-up poll: its busy state ends
			// here. Else it lasts until the poll's list.
			follow := err == nil
			ok := w.publish(Update{Model: c.Model, Error: err, Busy: follow})
			if !follow {
				w.busy.Store(false)
			}
			if !ok {
				return
			}
			if follow && !poll(isRetry(raw), true) {
				return
			}
		case news := <-c.start.news:
			ended := c.hear(news)
			if !w.publish(Update{Model: c.Model, Busy: w.busy.Load()}) || ended && !poll(false, false) {
				return
			}
		case <-ticker.C:
			if !poll(false, false) {
				return
			}
		}
	}
}

func isRetry(raw []byte) bool {
	a, err := DecodeAction(raw)
	return err == nil && a.Action == "refresh"
}

type uiRequest struct {
	ctx    context.Context
	run    func(Screen) bool
	result chan bool
}

// Screen is the event thread's side of UI: it shows a question and does not
// wait. The page's answer comes back by UIQueue.Answer.
type Screen interface {
	IsOpen() bool
	Show(Sheet)
	OpenURL(string) bool
	Guide(grant string)
	RequestNotifications()
	Quit()
	Handoff()
}

// UIQueue brings only UI work back to the event thread. RunNext does not wait
// for an owner socket or supervisor. A canceled request has no UI effects.
type UIQueue struct {
	ctx      context.Context
	open     func() bool
	requests chan uiRequest

	mu    sync.Mutex
	asked *question
}

// question is the one question that waits: only its id answers it, once.
type question struct {
	id     string
	answer chan bool
}

func NewUIQueue(ctx context.Context, open func() bool) *UIQueue {
	return &UIQueue{ctx: ctx, open: open, requests: make(chan uiRequest)}
}
func (q *UIQueue) IsOpen() bool { return q.open() }
func (q *UIQueue) call(run func(Screen) bool) bool {
	r := uiRequest{ctx: q.ctx, run: run, result: make(chan bool, 1)}
	select {
	case q.requests <- r:
	case <-q.ctx.Done():
		return false
	}
	select {
	case value := <-r.result:
		return value
	case <-q.ctx.Done():
		return false
	}
}
func (q *UIQueue) RunNext(ui Screen) {
	if q.ctx.Err() != nil {
		return
	}
	select {
	case r := <-q.requests:
		if r.ctx.Err() != nil {
			r.result <- false
		} else {
			r.result <- r.run(ui)
		}
	default:
	}
}

// Ask shows s with a new id and waits for that id's answer. It is false when
// the popover is not open or closes, and when the program ends.
func (q *UIQueue) Ask(s Sheet) bool {
	s.ID = rand.Text()
	w := &question{s.ID, make(chan bool, 1)}
	defer q.settle(func(now *question) bool { return now == w }, false)
	if !q.call(func(ui Screen) bool {
		if !ui.IsOpen() {
			return false
		}
		q.mu.Lock()
		q.asked = w
		q.mu.Unlock()
		ui.Show(s)
		return true
	}) {
		return false
	}
	select {
	case yes := <-w.answer:
		return yes && q.ctx.Err() == nil
	case <-q.ctx.Done():
		return false
	}
}

// settle ends the question that waits, when match says it is the one.
func (q *UIQueue) settle(match func(*question) bool, yes bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.asked != nil && match(q.asked) {
		q.asked.answer <- yes
		q.asked = nil
	}
}

// Answer is the page's answer to the question with id. Any other id, and a
// second answer, do nothing.
func (q *UIQueue) Answer(id string, yes bool) {
	q.settle(func(now *question) bool { return now.id == id }, yes)
}

// Closed is Cancel: the popover closed over the question.
func (q *UIQueue) Closed() { q.settle(func(*question) bool { return true }, false) }
func (q *UIQueue) OpenURL(url string) bool {
	return q.call(func(ui Screen) bool { return ui.IsOpen() && ui.OpenURL(url) })
}
func (q *UIQueue) Guide(grant string) {
	q.call(func(ui Screen) bool { ui.Guide(grant); return true })
}
func (q *UIQueue) RequestNotifications() {
	q.call(func(ui Screen) bool {
		if ui.IsOpen() {
			ui.RequestNotifications()
		}
		return true
	})
}
func (q *UIQueue) Quit()    { q.call(func(ui Screen) bool { ui.Quit(); return true }) }
func (q *UIQueue) Handoff() { q.call(func(ui Screen) bool { ui.Handoff(); return true }) }
