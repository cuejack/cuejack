package rc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// fullPrompt is a question prompt at every field bound, each text made
// of c (ASCII 'a' is one byte on every wire; '"' is two; '<' was six in
// the federation view while it HTML-escaped).
func fullPrompt(id string, c byte) harness.Prompt {
	s := func(n int) string { return strings.Repeat(string(c), n) }
	oid := func(i int) string { return fmt.Sprintf("%03d", i) + strings.Repeat("o", 125) }
	p := harness.Prompt{ID: id, Kind: harness.QuestionPrompt, Title: s(512), Detail: s(2048), Note: s(256)}
	for i := range 16 {
		p.Options = append(p.Options, harness.PromptOption{ID: oid(i), Label: s(256), Kind: s(32)})
	}
	for i, k := range []string{harness.ActionSubmit, harness.ActionDecline, harness.ActionCancel, harness.ActionSubmit} {
		p.Actions = append(p.Actions, harness.PromptOption{ID: oid(i), Label: s(256), Kind: k})
	}
	for range 8 {
		q := harness.PromptQuestion{Text: s(2048), Header: s(64)}
		for range 16 {
			q.Options = append(q.Options, harness.PromptLabel{Label: s(256), Description: s(512)})
		}
		p.Questions = append(p.Questions, q)
	}
	return p
}

// formPrompt is a question prompt of n questions of 2 KiB text made of c.
func formPrompt(id string, n int, c byte) harness.Prompt {
	p := harness.Prompt{ID: id, Kind: harness.QuestionPrompt, Title: id + strings.Repeat(string(c), 64)}
	for range n {
		p.Questions = append(p.Questions, harness.PromptQuestion{Text: strings.Repeat(string(c), 2048), Options: []harness.PromptLabel{{Label: "Yes"}, {Label: "No"}}})
	}
	return p
}

// openHeld opens prompt pr in originator's session and acts as its
// hook's wait loop until the prompt closes, is answered or the test
// ends: a blocked WaitPrompt keeps the prompt from leaving by its 15 s
// lease however long a loaded run takes, at no cost while it waits.
func openHeld(t *testing.T, svc *service.Service, originator string, pr harness.Prompt) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if _, err := svc.OpenPrompt(ctx, service.Agent, service.PromptOpenRequest{Originator: originator, Prompt: pr}); err != nil {
		t.Fatal(err)
	}
	ref := service.PromptRef{Originator: originator, PromptID: pr.ID}
	go func() {
		for ctx.Err() == nil {
			if w, err := svc.WaitPrompt(ctx, service.Agent, ref, service.MaxPromptWait); err != nil || w.Answered {
				return
			}
		}
	}()
}

// pingedEvent waits for the next event of stream k as a device waits:
// it pings every 15 s, so a status that takes long to build on a
// loaded machine does not end the channel, and it has no deadline of its
// own (a hang ends at the package timeout). Pongs are skipped; any other
// message fails the test.
func pingedEvent(t *testing.T, p *peer, k relay.Stream) relay.Event {
	t.Helper()
	for n := uint64(1); ; n++ {
		switch v := p.recv(15 * time.Second).(type) {
		case nil:
			p.send(relay.Ping{N: n})
		case relay.Pong:
		case relay.Event:
			if v.Stream != k {
				t.Fatalf("want an event of stream %d: %+v", k, v)
			}
			return v
		default:
			t.Fatalf("want an event of stream %d: %T %+v", k, v, v)
		}
	}
}

// promptsOf counts, in a status view body, the prompts shown and the
// prompts counted as not shown, over every session.
func promptsOf(t *testing.T, body []byte) (shown, notShown int) {
	t.Helper()
	var v struct {
		Repositories []struct {
			Workspaces []struct {
				Agents []service.StatusAgent `json:"agents"`
			} `json:"workspaces"`
		} `json:"repositories"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatal(err)
	}
	for _, r := range v.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				shown, notShown = shown+len(a.Prompts), notShown+a.PromptsNotShown
			}
		}
	}
	return shown, notShown
}

// One session with 16 prompts at every field bound, of the text that
// encodes largest ('"'; '<' too, which the federation view escaped
// before), through the real claude plugin's hook path.
func TestStatusPromptsFitEveryReader(t *testing.T) {
	t.Parallel()
	for _, c := range []byte{'"', '<'} {
		source := &channelConversation{Plugin: claude.New(), read: make(chan struct{}, 64)}
		plugins, err := harness.NewRegistry(source)
		if err != nil {
			t.Fatal(err)
		}
		r := newRigWith(t, rigOptions{plugins: plugins})
		p, _ := r.device("phone")
		ctx := context.Background()
		if _, err := r.svc.RegisterWaiter(ctx, service.Agent, service.WaiterRequest{Originator: "claude:s", Waiter: "w"}); err != nil {
			t.Fatal(err)
		}
		// A session with prompts has run a turn.
		if _, err := r.st.MarkTurned(ctx, "claude:s"); err != nil {
			t.Fatal(err)
		}
		agents, err := r.st.AgentsOf(ctx, "claude:s")
		if err != nil || len(agents) != 1 {
			t.Fatal(agents, err)
		}
		handle := agents[0].Handle
		open := 16
		for i := range open {
			openHeld(t, r.svc, "claude:s", fullPrompt(fmt.Sprintf("p%02d", i), c))
		}

		// Owner status and the menu bar: every prompt, whole.
		st, err := r.svc.Status(ctx, service.Owner, service.StatusRequest{})
		if err != nil || st.Attention.Prompts != open {
			t.Fatal(st.Attention.Prompts, err)
		}
		shown := false
		for _, rp := range ownerview.Shape(plugins, st).Presentation.Repositories {
			for _, w := range rp.Workspaces {
				for _, a := range w.Agents {
					shown = shown || (a.Handle == handle && a.Activity == strings.Repeat(string(c), 512) && len(a.Prompts) == open)
				}
			}
		}
		if !shown {
			t.Fatal("the menu bar does not show every prompt and the first one's title")
		}

		readers := func(want int) map[string][2]int {
			t.Helper()
			out := map[string][2]int{}
			v, err := r.svc.LinkView(ctx, service.MachineGrant{ID: "grant_a", Scopes: federation.Scopes{View: true}}, "", 0)
			if err != nil || len(v.Status) > 768<<10 || bytes.Contains(v.Status, []byte("\x5cu003c")) {
				t.Fatalf("federation view %d B: %v", len(v.Status), err)
			}
			a, b := promptsOf(t, v.Status)
			out["federation"] = [2]int{a, b}
			reply := p.call("status.read", ``)
			if reply.Status != http.StatusOK {
				t.Fatalf("status.read %d", reply.Status)
			}
			a, b = promptsOf(t, reply.Body)
			out["status.read"] = [2]int{a, b}
			p.send(relay.Sub{Stream: relay.StreamStatus})
			se := p.event(relay.StreamStatus)
			p.send(relay.Ack{Stream: relay.StreamStatus, Seq: se.Seq})
			if se.Status != http.StatusOK {
				t.Fatalf("status event %d", se.Status)
			}
			a, b = promptsOf(t, se.Body)
			out["status event"] = [2]int{a, b}
			p.send(relay.Sub{Stream: relay.StreamConversation, Handle: handle})
			ce := p.event(relay.StreamConversation)
			p.send(relay.Ack{Stream: relay.StreamConversation, Seq: ce.Seq})
			p.send(relay.Unsub{Stream: relay.StreamStatus})
			p.send(relay.Unsub{Stream: relay.StreamConversation})
			var cv service.Conversation
			if ce.Status != http.StatusOK || json.Unmarshal(ce.Body, &cv) != nil || len(ce.Body) > 256<<10 {
				t.Fatalf("conversation event %d, %d B", ce.Status, len(ce.Body))
			}
			out["conversation"] = [2]int{len(cv.Prompts), cv.PromptsNotShown}
			for k, n := range out {
				if n[0]+n[1] != want {
					t.Fatalf("%s: %d shown, %d not shown, %d open", k, n[0], n[1], want)
				}
			}
			t.Logf("%q, %d open: %v", c, want, out)
			return out
		}
		before := readers(open)
		if before["status event"][1] == 0 {
			t.Fatal("16 full prompts fit the phone's status: the case cuts nothing")
		}
		// Answer the first ones the phone shows: the next ones come.
		for i := range before["status event"][0] {
			if _, err := r.svc.ClosePrompt(ctx, service.Agent, service.PromptClose{PromptRef: service.PromptRef{Originator: "claude:s", PromptID: fmt.Sprintf("p%02d", i)}, Outcome: harness.HookReleased}); err != nil {
				t.Fatal(err)
			}
		}
		left := open - before["status event"][0]
		if after := readers(left); after["status event"][0] == 0 {
			t.Fatal("no prompt came in after the shown ones were answered")
		}
	}
}

// 256 sessions with owner names of 128 four-byte characters and one
// prompt each with a 512-byte title.
func TestStatusPromptsFitEveryReaderManySessions(t *testing.T) {
	t.Parallel()
	source := &channelConversation{Plugin: claude.New(), read: make(chan struct{}, 64)}
	plugins, err := harness.NewRegistry(source)
	if err != nil {
		t.Fatal(err)
	}
	r := newRigWith(t, rigOptions{plugins: plugins})
	ctx := context.Background()
	for i := range 256 {
		o := fmt.Sprintf("claude:s%03d", i)
		if _, err := r.svc.RegisterWaiter(ctx, service.Agent, service.WaiterRequest{Originator: o, Waiter: "w"}); err != nil {
			t.Fatal(err)
		}
		// A session with prompts has run a turn.
		if _, err := r.st.MarkTurned(ctx, o); err != nil {
			t.Fatal(err)
		}
		agents, err := r.st.AgentsOf(ctx, o)
		if err != nil || len(agents) != 1 {
			t.Fatal(agents, err)
		}
		if err := r.st.SetAgentName(ctx, agents[0].Handle, strings.Repeat("😀", 128), task.NameOwner); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 256 {
		pr := formPrompt("p", 1, '<')
		pr.Title = strings.Repeat("t", 512)
		openHeld(t, r.svc, fmt.Sprintf("claude:s%03d", i), pr)
	}
	v, err := r.svc.LinkView(ctx, service.MachineGrant{ID: "grant_a", Scopes: federation.Scopes{View: true}}, "", 0)
	if err != nil {
		t.Fatalf("federation view: %v", err)
	}
	fs, fn := promptsOf(t, v.Status)
	// The phone pairs when the sessions are in place: the Mac ends a
	// channel with no message from its device for 45 s, and the
	// setup above can take longer than that on a loaded machine.
	p, _ := r.device("phone")
	p.send(relay.Sub{Stream: relay.StreamStatus})
	se := pingedEvent(t, p, relay.StreamStatus)
	p.send(relay.Ack{Stream: relay.StreamStatus, Seq: se.Seq})
	if se.Status != http.StatusOK {
		t.Fatalf("phone status event %d, %d bytes", se.Status, len(se.Body))
	}
	ps, pn := promptsOf(t, se.Body)
	t.Logf("federation view %d B: %d shown, %d not shown; phone status event %d B: %d shown, %d not shown", len(v.Status), fs, fn, len(se.Body), ps, pn)
	if fs+fn != 256 || ps+pn != 256 {
		t.Fatal("a reader lost count of the prompts")
	}
	if fn == 0 || pn == 0 {
		t.Fatal("256 prompts fit a bounded reader: the case cuts nothing")
	}
}
