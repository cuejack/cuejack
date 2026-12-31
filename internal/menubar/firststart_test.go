package menubar

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/permissions"
	"github.com/cuejack/cuejack/internal/service"
)

// The start page is there while no Cuejack was ever here, and Later holds until the
// menu bar starts again. What follows a finished setup needs no look, and only Done or
// Later ends it, for the menu bars that follow too: a restart begins with the permissions.
func TestFirstStartIsThisProcesssOwn(t *testing.T) {
	isNew, looks, stands := false, 0, false
	var leaveErr error
	var c *Controller
	start := func(finished bool) {
		stands = finished
		c = &Controller{Client: local.NewClient(t.TempDir(), service.Owner), Plugins: plugins, FirstStart: FirstStart{Finished: finished,
			Leave:     func() error { stands = stands && leaveErr != nil; return leaveErr },
			New:       func() bool { return isNew },
			Look:      func(context.Context, func(string)) (StartFacts, error) { looks++; return StartFacts{}, nil },
			Remaining: func(context.Context, service.Setup) []string { return []string{"allow it"} }}}
		t.Cleanup(c.Client.Close)
	}
	poll := func() *StartView {
		m := Model{Online: true, StatusRead: true}
		c.readStart(t.Context(), &m)
		c.Model = m
		return m.Start
	}
	is := func(state string, left bool) {
		t.Helper()
		if v := poll(); v == nil || v.State != state || v.Left != left || (len(v.Remaining) > 0) != (state == StartReady) {
			t.Fatalf("%+v, want %s, left %v", v, state, left)
		}
	}
	press := func(action string) {
		t.Helper()
		if err := c.Handle(t.Context(), []byte(`{"action":"`+action+`"}`), &fakeUI{}); err != nil {
			t.Fatal(action, err)
		}
	}
	none := func() {
		t.Helper()
		if v := poll(); v != nil {
			t.Fatalf("%+v", v)
		}
		if err := c.Handle(t.Context(), []byte(`{"action":"start-run"}`), &fakeUI{}); err == nil {
			t.Fatal("a setup without its page")
		}
	}
	start(false)
	none()
	if looks != 0 {
		t.Fatal("looked for agents on a Mac in use")
	}

	isNew = true
	start(false)
	c.start.facts = &StartFacts{Agents: []StartAgent{{Harness: "a", Name: "A"}}}
	is(StartOffer, false)
	press("start-continue") // not from here
	is(StartOffer, false)
	stands = true // the setup's take-over put it there
	press("start-leave")
	is(StartOffer, true)
	if stands {
		t.Fatal("Later during a take-over did not end the pages")
	}
	press("start-open")
	is(StartOffer, false)
	// Another setup runs: it is said, and the next poll decides again.
	c.start.ended = StartBusy
	if v := c.start.view(); v.State != StartBusy {
		t.Fatalf("%+v", v)
	}
	is(StartOffer, false)
	c.start.ended = StartBusy
	isNew = false
	none()

	start(true)
	is(StartPermissions, false)
	press("start-run") // an old press
	is(StartPermissions, false)
	press("start-continue")
	is(StartReady, false)
	press("start-continue") // the same press again
	is(StartReady, false)
	press("quit")
	if !stands {
		t.Fatal("a quit ended the pages")
	}
	start(stands)
	is(StartPermissions, false)
	press("start-continue")
	press("start-leave")
	none()
	if stands {
		t.Fatal("Done did not end the pages")
	}
	start(true)
	is(StartPermissions, false)
	press("start-leave")
	none()
	if stands {
		t.Fatal("Later did not end the pages")
	}
	// The page goes also when its end could not be kept, and that is said.
	start(true)
	is(StartPermissions, false)
	leaveErr = errors.New("read-only")
	if err := c.Handle(t.Context(), []byte(`{"action":"start-leave"}`), &fakeUI{}); err != leaveErr {
		t.Fatal(err)
	}
	none()
	if looks != 0 {
		t.Fatal("looked after the setup")
	}
}

// The setup runs beside the worker: a press starts it, its steps reach the page
// while polls and other presses go on, a failure stays with its Try again, and
// the hand-over comes only after the last step.
func TestFirstStartRunsBesideTheWorker(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	facts := StartFacts{Agents: []StartAgent{{Harness: "a", Name: "A"}}, Steps: []SetupStep{{ID: "one", Title: "One"}, {ID: "two", Title: "Two"}}}
	looks, release := 0, make(chan error)
	ui := &handoffUI{done: make(chan struct{})}
	c := &Controller{Client: local.NewClient(filepath.Join(t.TempDir(), "none"), service.Owner), Plugins: plugins,
		ServiceStatus: func(context.Context) (ServiceSnapshot, error) { return ServiceSnapshot{}, nil },
		Service:       func(context.Context, string) error { t.Error("a second install beside the setup"); return nil },
		FirstStart: FirstStart{New: func() bool { return true },
			Look: func(context.Context, func(string)) (StartFacts, error) {
				if looks++; looks == 1 {
					return StartFacts{NodeMissing: true, Agents: facts.Agents}, nil
				}
				return facts, nil
			},
			Run: func(_ context.Context, tell func(SetupStep), _ func() bool) (bool, error) {
				tell(SetupStep{ID: "one", State: StepDone})
				tell(SetupStep{ID: "two", State: StepRunning, Detail: "half"})
				if err := <-release; err != nil {
					tell(SetupStep{ID: "two", State: StepFailed, Error: err.Error()})
					return false, err
				}
				return true, nil
			}}}
	defer c.Client.Close()
	w := StartWorker(ctx, c, ui)
	until := func(what string, ok func(Update) bool) Update {
		t.Helper()
		late := time.After(20 * time.Second)
		for {
			select {
			case u := <-w.Updates:
				if ok(u) {
					return u
				}
			case <-late:
				t.Fatal("never came: " + what)
			}
		}
	}
	state := func(s string) func(Update) bool {
		return func(u Update) bool { return u.Model.Start != nil && u.Model.Start.State == s && !u.Busy && !w.Busy() }
	}
	press := func(a string) {
		t.Helper()
		if err := w.Submit([]byte(`{"action":"` + a + `"}`)); err != nil {
			t.Fatal(a, err)
		}
	}
	until("missing", state(StartMissing))
	press("start-look")
	until("start", state(StartOffer))
	press("start-run")
	u := until("the second step", func(u Update) bool {
		return state(StartRunning)(u) && len(u.Model.Start.Steps) == 2 && u.Model.Start.Steps[1].Detail == "half"
	})
	if s := u.Model.Start.Steps; s[0].State != StepDone || s[0].Title != "One" || s[1].State != StepRunning {
		t.Fatalf("%+v", s)
	}
	// Later leaves the page; the setup goes on, and no second install starts.
	press("start-leave")
	until("left", func(u Update) bool { return state(StartRunning)(u) && u.Model.Start.Left })
	press("service-install")
	if u := until("the refusal", func(u Update) bool { return u.Error != nil }); u.Error.Error() != "the setup of this Mac runs; wait for its end" {
		t.Fatal(u.Error)
	}
	press("start-open")
	until("open", func(u Update) bool { return state(StartRunning)(u) && !u.Model.Start.Left })
	release <- errors.New("no network")
	u = until("failed", state(StartFailed))
	if s := u.Model.Start; s.Steps[1].Error != "no network" || s.Error != "no network" {
		t.Fatalf("%+v", s)
	}
	press("start-run")
	u = until("again", state(StartRunning))
	if s := u.Model.Start; s.Error != "" || s.Steps[1].Error != "" {
		t.Fatalf("the old failure stays: %+v", s)
	}
	select {
	case <-ui.done:
		t.Fatal("handed over before the end")
	default:
	}
	go func() { release <- nil }()
	for {
		select {
		case <-w.Updates:
			continue
		case <-ui.done:
		case <-time.After(20 * time.Second):
			t.Fatal("no hand-over")
		}
		break
	}
	if looks != 4 {
		t.Fatalf("%d looks, want one at first and one for each press", looks)
	}
}

type handoffUI struct {
	fakeUI
	done chan struct{}
}

func (u *handoffUI) Handoff() { close(u.done) }

// A look that runs does not keep an offer that is over. A setup that another one was
// faster than, or that runs elsewhere, leaves what the look found.
func TestTheOfferEndsWithItsFact(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	isNew, result := true, adapters.ErrLocked
	c := &Controller{FirstStart: FirstStart{New: func() bool { return isNew },
		Look: func(context.Context, func(string)) (StartFacts, error) {
			return StartFacts{Agents: []StartAgent{{Harness: "a", Name: "A"}}}, nil
		},
		Run: func(context.Context, func(SetupStep), func() bool) (bool, error) { return false, result }}}
	c.start.step = StartOffer
	press := func() bool {
		c.look(ctx, true, &fakeUI{})
		// The first news waits until the setup has ended, as a busy worker makes it.
		first := <-c.start.news
		time.Sleep(20 * time.Millisecond)
		return c.hear(first) || c.hear(<-c.start.news)
	}
	if polls := press(); polls || c.start.ended != StartBusy || len(c.start.facts.Agents) != 1 {
		t.Fatalf("%+v", c.Model.Start)
	}
	result = ErrNotNew
	if polls := press(); !polls || c.start.ended != "" || c.start.err != "" || len(c.start.facts.Agents) != 1 {
		t.Fatalf("%+v", c.Model.Start)
	}
	c.start.work, isNew = StartLooking, false
	if c.readStart(ctx, &Model{}); c.start.step != "" {
		t.Fatal("an offer on a Mac that is set up")
	}
}

// The setup read belongs to one run of the daemon: another one is read at once, and
// its failed read is not tried at each poll.
func TestSetupReadFollowsTheDaemonsRun(t *testing.T) {
	reads, run, fails := 0, "one", false
	c := &Controller{Plugins: plugins, Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/status":
			fmt.Fprintf(w, `{"run":%q}`, run)
		case "/v1/setup":
			if reads++; fails {
				w.WriteHeader(500)
			}
			fmt.Fprintf(w, `{"run":%q}`, run)
		default:
			w.Write([]byte(`{}`))
		}
	})}
	poll := func(want int) {
		t.Helper()
		c.pollVisible(t.Context(), func() bool { return true }, func() bool { return false })
		if reads != want {
			t.Fatalf("%d setup reads, want %d", reads, want)
		}
	}
	poll(1)
	poll(1)
	run, fails = "two", true
	poll(2)
	poll(2)
	if c.Model.Setup.Run == c.Model.Status.Run {
		t.Fatal("the old read passes for one of this run")
	}
}

// Connect is for the agent of its row alone, and the setup read follows it.
func TestConnectNamesItsAgent(t *testing.T) {
	var asked []string
	c := &Controller{setupAt: time.Now(), Connect: func(_ context.Context, harness string) error {
		asked = append(asked, harness)
		return errors.New("no network")
	}}
	if err := c.Handle(t.Context(), []byte(`{"action":"connect","id":"codex"}`), &fakeUI{}); err == nil || err.Error() != "no network" || !slices.Equal(asked, []string{"codex"}) || !c.setupAt.IsZero() {
		t.Fatal(err, asked)
	}
}

// Quit while it looks: no setup starts.
func TestNoSetupStartsAfterQuit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		c := &Controller{FirstStart: FirstStart{
			Look: func(context.Context, func(string)) (StartFacts, error) {
				cancel()
				return StartFacts{Agents: []StartAgent{{Harness: "a", Name: "A"}}}, nil
			},
			Run: func(context.Context, func(SetupStep), func() bool) (bool, error) {
				t.Error("a setup after the end")
				return false, nil
			}}}
		c.look(ctx, true, &fakeUI{})
		synctest.Wait()
	})
}

// Allow has the daemon ask, then opens the pane that the daemon named, with the
// guide; each poll then reads the grant, until it is there. The folders are asked
// by their paths, with no pane.
func TestAskForAPermission(t *testing.T) {
	var asked []string
	state := "not allowed"
	c := &Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, strings.Join(r.URL.Query()["check"], ","))
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"permissions":{"folders":[{"name":"Desktop","path":"/u/Desktop","pane":"d","state":"not used"},{"name":"Documents","path":"/u/Documents","pane":"e","state":"allowed"},{"name":"Network volumes","pane":"` + permissions.PaneFiles + `","state":"not used"}],
			"grants":[{"id":"screen","state":"` + state + `","pane":"x-apple.systempreferences:screen"}]}}`))
	}), Plugins: plugins}
	ui := &fakeUI{}
	ask := func(id string) {
		t.Helper()
		if err := c.Handle(t.Context(), []byte(`{"action":"setup-ask","text":"`+id+`"}`), ui); err != nil {
			t.Fatal(id, err)
		}
	}
	if err := c.checkSetup(t.Context(), []string{"x"}); err != nil {
		t.Fatal(err)
	}
	ask("folders")
	if ui.opens != 0 || c.asking() {
		t.Fatal("the folders opened a pane")
	}
	ask("screen")
	if ui.opened != "x-apple.systempreferences:screen" || ui.guided != "screen" || !c.asking() {
		t.Fatalf("opened %q, guided %q", ui.opened, ui.guided)
	}
	if want := []string{"x", "/u/Desktop", "screen"}; !slices.Equal(asked, want) {
		t.Fatalf("%q", asked)
	}
	// It is there already: nothing opens.
	state = "allowed"
	ask("screen")
	if ui.opens != 1 || c.asking() {
		t.Fatal("a grant that is there opened its pane", ui.opens)
	}
	if err := c.Handle(t.Context(), []byte(`{"action":"setup-ask","text":"camera"}`), ui); err == nil {
		t.Fatal("asked for something else")
	}
}

// A read that fails or gives no permissions opens nothing, keeps what was read and
// says that it is not read; a folder that was refused is read again only by a press.
func TestAnAskNeedsAFreshAnswer(t *testing.T) {
	body, status := "", http.StatusOK
	var asked []string
	c := &Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query()["check"]
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		w.Write([]byte(body))
	}), Plugins: plugins}
	good := service.Setup{Permissions: &service.SetupPermissions{Grants: []service.SystemGrant{{ID: "screen", State: service.GrantNotAllowed, Pane: "old"}},
		Folders: []permissions.Folder{{Name: "Desktop", Path: "/u/Desktop", State: permissions.Denied}, {Name: "Documents", Path: "/u/Documents", State: permissions.NotUsed}}}}
	c.Model.Setup = good
	for name, tc := range map[string]struct {
		status int
		body   string
	}{"an error": {500, `{}`}, "no permissions": {200, `{}`}, "no such grant": {200, `{"permissions":{"grants":[]}}`}} {
		ui := &fakeUI{}
		c.Model.Setup, status, body = good, tc.status, tc.body
		if err := c.Handle(t.Context(), []byte(`{"action":"setup-ask","text":"screen"}`), ui); err == nil || ui.opens != 0 || ui.guided != "" || c.asking() {
			t.Fatalf("%s: %v, opened %d, guide %q", name, err, ui.opens, ui.guided)
		}
	}
	c.Model.Setup, status, body = good, 200, `{"permissions":{"folders":[],"grants":[]}}`
	if err := c.Handle(t.Context(), []byte(`{"action":"setup-check"}`), &fakeUI{}); err != nil || !slices.Equal(asked, []string{"/u/Desktop"}) {
		t.Fatal(err, asked)
	}
}
