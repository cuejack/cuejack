package menubar

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/service"
)

// States of a setup's step.
const (
	StepRunning = "running"
	StepDone    = "done"
	StepFailed  = "failed"
)

// SetupStep is one step of `cuejack setup` as the first-start page draws it.
type SetupStep struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Detail is what the step says now, Error why it failed.
	Detail string `json:"detail,omitempty"`
	Error  string `json:"error,omitempty"`
	State  string `json:"state,omitempty"`
	// Agent is the harness that this step connects, "" for another step.
	Agent string `json:"agent,omitempty"`
}

// StartAgent is an installed agent that Cuejack can start.
type StartAgent struct {
	Harness string `json:"harness"`
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	// SignIn is the command that signs it in, only when its own CLI says that it
	// is not signed in.
	SignIn string `json:"signIn,omitempty"`
}

// StartChange is a place on this Mac that the setup writes.
type StartChange struct {
	Path string `json:"path"`
	What string `json:"what"`
}

// StartFacts are what is on this Mac, before the setup changes anything.
type StartFacts struct {
	Agents []StartAgent `json:"agents"`
	// CanStart names every agent that Cuejack can start, installed or not.
	CanStart []string `json:"canStart"`
	// Node is the version of Node.js, or with NodeMissing what is not there.
	Node        string `json:"node"`
	NodeMissing bool   `json:"nodeMissing,omitempty"`
	// Place is why the setup cannot run from where the app is now.
	Place string `json:"place,omitempty"`
	// Warning is why something may be missing here that is installed.
	Warning string        `json:"warning,omitempty"`
	Steps   []SetupStep   `json:"steps"`
	Changes []StartChange `json:"changes"`
}

// ErrNotNew stops a setup that another one was faster than.
var ErrNotNew = errors.New("Cuejack is set up here already")

// FirstStart is the setup that the page runs, the same as `cuejack setup`.
type FirstStart struct {
	// Look reads the facts and changes nothing; slow hears that a command is
	// at its first start.
	Look func(ctx context.Context, slow func(command string)) (StartFacts, error)
	// Run is the setup for what the last Look found; tell hears its steps. With
	// handed, the installed menu bar has taken over and waits for this one's end; it
	// shows the permissions unless left says that the owner left the page. It is
	// ErrNotNew when Cuejack came here since the page was offered.
	Run func(ctx context.Context, tell func(SetupStep), left func() bool) (handed bool, err error)
	// Remaining is what the agents that read shows as connected need from the owner.
	Remaining func(ctx context.Context, read service.Setup) []string
	// New says that no Cuejack was ever here.
	New func() bool
	// Finished: a setup finished here, and its owner did not leave the pages after it.
	Finished bool
	// Leave ends that for the menu bars that follow, also for one that takes over now.
	Leave func() error
}

// States of the first-start page.
const (
	StartLooking = "looking"
	StartOffer   = "start"
	StartMissing = "missing"
	StartRunning = "running"
	StartFailed  = "failed"
	// StartBusy: another setup runs, from a terminal.
	StartBusy = "busy"
	// StartPermissions is between the setup and ready: the owner is at the screen
	// now, and not when an agent in the background meets a missing one.
	StartPermissions = "permissions"
	StartReady       = "ready"
)

// StartView is the first-start page. Left: the owner left it, and the popover only
// offers it.
type StartView struct {
	State string `json:"state"`
	Left  bool   `json:"left,omitempty"`
	// Detail is what a look waits for, Error why it or the setup failed.
	Detail string `json:"detail,omitempty"`
	Error  string `json:"error,omitempty"`
	// Remaining are the steps that only the owner can do, on the ready page.
	Remaining []string `json:"remaining,omitempty"`
	StartFacts
}

// firstStart is the page's state, for as long as this menu bar runs; only the
// worker's goroutine touches it. The look and the setup run beside the worker and
// send what they learn on news.
type firstStart struct {
	step        string      // StartOffer, StartPermissions, StartReady or "": no page
	left        atomic.Bool // the setup beside the worker reads it
	facts       *StartFacts
	work        string               // StartLooking, StartRunning or ""
	steps       map[string]SetupStep // the news of each, by its id
	ended       string               // StartFailed, StartBusy or "": how the last setup ended
	detail, err string
	news        chan func()
}

func (f *StartFacts) missing() bool {
	return f != nil && (f.NodeMissing || f.Place != "" || len(f.Agents) == 0)
}

// readStart decides at each poll if the start page is there; what follows a setup
// of this menu bar is its own.
func (c *Controller) readStart(ctx context.Context, m *Model) {
	s, first := &c.start, &c.FirstStart
	if first.Look == nil {
		return
	}
	if first.Finished {
		s.step, first.Finished = StartPermissions, false
	}
	if s.work != StartRunning && s.ended != StartFailed && s.step != StartPermissions && s.step != StartReady {
		if s.step, s.ended = "", ""; first.New() {
			s.step = StartOffer
		}
	}
	if s.step == StartOffer && s.facts == nil && s.work == "" && s.err == "" {
		c.look(ctx, false, nil)
	}
	m.Start = s.view()
	if v := m.Start; v != nil && v.State == StartReady && m.StatusRead && m.Status.Run == m.Setup.Run && !c.setupUnread && first.Remaining != nil {
		v.Remaining = first.Remaining(ctx, m.Setup)
	}
}

func (s *firstStart) view() *StartView {
	v := &StartView{Left: s.left.Load(), Detail: s.detail, Error: s.err}
	switch {
	case s.step == "":
		return nil
	case s.work == StartRunning:
		v.State = StartRunning
	case s.ended != "" && !s.facts.missing():
		v.State = s.ended
	case s.step != StartOffer:
		v.State = s.step
	case s.facts == nil || s.work != "":
		v.State = StartLooking
	case s.facts.missing():
		v.State = StartMissing
	default:
		v.State = StartOffer
	}
	if s.facts != nil {
		v.StartFacts = *s.facts
		v.Steps = slices.Clone(v.Steps)
		for i := range v.Steps {
			if now, ok := s.steps[v.Steps[i].ID]; ok {
				v.Steps[i].State, v.Steps[i].Detail, v.Steps[i].Error = now.State, now.Detail, now.Error
			}
		}
	}
	return v
}

// look reads the facts beside the worker, and then runs the setup when run says
// so and nothing is missing: a press and a second try find what is there now.
func (c *Controller) look(ctx context.Context, run bool, ui UI) {
	s, first := &c.start, c.FirstStart
	if s.news == nil {
		s.news = make(chan func())
	}
	news := s.news
	tell := func(f func()) {
		select {
		case news <- f:
		case <-ctx.Done():
		}
	}
	s.ended, s.err, s.detail, s.steps = "", "", "", map[string]SetupStep{}
	if s.work = StartLooking; run {
		s.work = StartRunning
	}
	go func() {
		facts, lookErr := first.Look(ctx, func(command string) {
			tell(func() {
				s.detail = command + " is at its first start. macOS checks a new program, which can take a few minutes."
			})
		})
		tell(func() {
			if s.facts, s.detail = &facts, ""; lookErr != nil {
				s.facts = nil
			}
		})
		run, err := run && lookErr == nil && !facts.missing(), lookErr
		if run && ctx.Err() == nil {
			var handed bool
			if handed, err = first.Run(ctx, func(now SetupStep) { tell(func() { s.steps[now.ID] = now }) }, s.left.Load); handed {
				ui.Handoff()
				return
			}
		}
		tell(func() {
			switch s.work, s.detail = "", ""; {
			case err == nil && run:
				s.step = StartPermissions
			case errors.Is(err, ErrNotNew): // the poll that follows ends the page
			case errors.Is(err, adapters.ErrLocked):
				s.ended = StartBusy
			case err != nil:
				if s.err = err.Error(); run {
					s.ended = StartFailed
				}
			}
		})
	}()
}

// hear takes one piece of news; ended says that a look or the setup ended, and a
// poll follows. After "another setup runs" the next one is soon enough.
func (c *Controller) hear(f func()) (ended bool) {
	f()
	if ended = c.start.work == "" && c.start.ended != StartBusy; ended {
		c.setupAt = time.Time{} // the poll that follows reads what the setup changed
	}
	c.Model.Start = c.start.view()
	return ended
}

// startAction is a press on the first-start page, or on the line that offers it.
func (c *Controller) startAction(ctx context.Context, action string, ui UI) (err error) {
	s := &c.start
	switch {
	case s.step == "":
		return errors.New("no first start goes on here")
	case action == "start-look" || action == "start-run":
		if s.work != "" || s.step != StartOffer {
			return nil
		}
		c.look(ctx, action == "start-run", ui)
		if action == "start-look" {
			s.facts = nil
		}
	case action == "start-open":
		s.left.Store(false)
	case action == "start-continue":
		if s.step == StartPermissions { // else an old press
			s.step = StartReady
		}
	case action == "start-leave":
		if s.step == StartOffer {
			s.left.Store(true) // before Leave: a take-over that runs looks here
		} else {
			s.step = "" // what is left of a finished setup stands in Settings
		}
		if c.FirstStart.Leave != nil {
			err = c.FirstStart.Leave()
		}
	}
	c.Model.Start = s.view()
	return err
}
