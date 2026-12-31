package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/wire"
)

// peerB is a synthetic paired machine b: away until back is set, then it
// answers health and each send by answer (nil: a receipt), recording
// the order of the keys it got.
type peerB struct {
	mu     sync.Mutex
	back   bool
	health federation.Health
	keys   []string
	answer func(federation.Send) (*http.Response, error)
	settle func(key string) (*http.Response, error)
	// control answers a control (nil: unexpected); controls are the
	// controls it got.
	control  func() (*http.Response, error)
	controls []federation.Control
	// files answers the files routes (nil: unexpected).
	files func(*http.Request) (*http.Response, error)
}

func (p *peerB) serve(svc *Service) {
	serveB(svc, func(r *http.Request) (*http.Response, error) {
		p.mu.Lock()
		back, health, answerFn, settleFn, controlFn, filesFn := p.back, p.health, p.answer, p.settle, p.control, p.files
		p.mu.Unlock()
		if !back {
			// The relay refuses the dial: the host is away.
			return nil, &connector.RoomError{Status: 503, Reason: "host away"}
		}
		switch {
		case r.URL.Path == federation.HealthPath:
			return answer(200, health), nil
		case strings.HasPrefix(r.URL.Path, federation.FilesHavePath), strings.HasPrefix(r.URL.Path, federation.FilesPushPath):
			if filesFn == nil {
				return nil, errors.New("unexpected route " + r.URL.Path)
			}
			return filesFn(r)
		case r.URL.Path == federation.ControlPath && controlFn != nil:
			var in federation.Control
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				return nil, err
			}
			p.mu.Lock()
			p.controls = append(p.controls, in)
			p.mu.Unlock()
			return controlFn()
		case strings.HasSuffix(r.URL.Path, "/settle"):
			return settleFn(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, federation.RequestsPath), "/settle"))
		case r.URL.Path == federation.SendPath:
			b, _ := io.ReadAll(r.Body)
			var in federation.Send
			if err := json.Unmarshal(b, &in); err != nil {
				return nil, err
			}
			p.mu.Lock()
			p.keys = append(p.keys, in.Key)
			p.mu.Unlock()
			if answerFn != nil {
				return answerFn(in)
			}
			return answer(200, federation.Receipt{Outcome: federation.Committed, Epoch: health.Epoch,
				Sent: &federation.Sent{MessageID: in.MessageID, Thread: in.Thread, State: "queued"}}), nil
		}
		return nil, errors.New("unexpected route " + r.URL.Path)
	})
}

func (p *peerB) set(back bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.back = back
}

func (p *peerB) got() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.keys...)
}

// outboxFixture is a service paired with b (view), a session stub:sa
// that sends, and b away.
func outboxFixture(t *testing.T) (*Service, *task.Store, task.Machine, *peerB) {
	t.Helper()
	svc, store, m, health := viewWorkerFixture(t, true)
	if _, err := svc.RegisterWaiter(context.Background(), Agent, WaiterRequest{Originator: "stub:sa", Waiter: "wsa", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	p := &peerB{health: health}
	p.serve(svc)
	return svc, store, m, p
}

func sendTo(svc *Service, key, text, delivery string) (SendReceipt, error) {
	return svc.Send(context.Background(), Agent, SendRequest{Originator: "stub:sa", To: "h@b", Text: text, Key: key, Delivery: delivery})
}

func forwardOf(t *testing.T, store *task.Store, messageID string) task.Forward {
	t.Helper()
	f, err := store.MessageForward(context.Background(), messageID)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// b's view has no snapshot while b is away.
func TestOutboxHoldsWhileAway(t *testing.T) {
	t.Parallel()
	svc, store, _, p := outboxFixture(t)
	got, err := sendTo(svc, "k1", "one", task.DeliveryQueue)
	if err != nil || got.Status != task.ForwardQueued || !strings.Contains(got.Note, "Machine b is away. Cuejack sends it when b is back, until ") ||
		!strings.Contains(got.Note, "Do not send it again.") {
		t.Fatalf("held: %+v %v", got, err)
	}
	again, err := sendTo(svc, "k1", "one", task.DeliveryQueue)
	if err != nil || again.MessageID != got.MessageID || again.Status != task.ForwardQueued {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	keyless, err := sendTo(svc, "", "two", task.DeliveryQueue)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := sendTo(svc, "", "two", task.DeliveryQueue); err != nil || again.MessageID != keyless.MessageID || !again.Deduplicated {
		t.Fatalf("keyless repeat of a held copy: %+v %v", again, err)
	}
	p.set(true)
	svc.drainPass(context.Background(), "pai_test1")
	if keys := p.got(); len(keys) != 2 {
		t.Fatalf("b got %v", keys)
	}
	if f := forwardOf(t, store, got.MessageID); f.State != task.ForwardCommitted {
		t.Fatalf("forward: %+v", f)
	}
	if again, err := sendTo(svc, "k1", "one", task.DeliveryQueue); err != nil || again.Status != task.MessageQueued || again.Note != "" {
		t.Fatalf("after the drain: %+v %v", again, err)
	}
}

func TestOutboxInterruptFailsAtOnce(t *testing.T) {
	t.Parallel()
	svc, _, _, p := outboxFixture(t)
	if _, err := sendTo(svc, "ki", "stop", task.DeliveryInterrupt); CodeOf(err) != Unavailable || !strings.Contains(err.Error(), "Machine b is not reachable. Nothing was sent.") {
		t.Fatal(err)
	}
	if _, err := sendTo(svc, "k1", "one", task.DeliveryQueue); err != nil {
		t.Fatal(err)
	}
	p.set(true)
	p.mu.Lock()
	p.answer = func(federation.Send) (*http.Response, error) { return nil, errors.New("link cut") }
	p.mu.Unlock()
	svc.drainPass(context.Background(), "pai_test1") // k1 is unknown now: the line waits.
	if _, err := sendTo(svc, "ki", "stop", task.DeliveryInterrupt); CodeOf(err) != Unavailable || !strings.Contains(err.Error(), "wait to be sent") {
		t.Fatal(err)
	}
	if keys := p.got(); len(keys) != 1 {
		t.Fatalf("b got %v", keys)
	}
}

func TestOutboxUnknownBlocksRefusalDoesNot(t *testing.T) {
	t.Parallel()
	svc, store, _, p := outboxFixture(t)
	ctx := context.Background()
	var ids []string
	for _, k := range []string{"k1", "k2", "k3"} {
		got, err := sendTo(svc, k, "text "+k, task.DeliveryQueue)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, got.MessageID)
	}
	first := forwardOf(t, store, ids[0]).ID
	second := forwardOf(t, store, ids[1]).ID
	p.set(true)
	p.mu.Lock()
	p.answer = func(in federation.Send) (*http.Response, error) {
		switch in.Key {
		case first:
			return nil, errors.New("reply lost")
		case second:
			return answer(409, map[string]any{"error": federation.Refusal{Code: "conflict", Message: "The session ended."}}), nil
		}
		return answer(200, federation.Receipt{Outcome: federation.Committed, Epoch: p.health.Epoch, Sent: &federation.Sent{MessageID: in.MessageID}}), nil
	}
	p.settle = func(key string) (*http.Response, error) { return nil, errors.New("still cut") }
	p.mu.Unlock()
	svc.drainPass(ctx, "pai_test1")
	if keys := p.got(); len(keys) != 1 || keys[0] != first {
		t.Fatalf("the line did not stop at the unknown: %v", keys)
	}
	svc.drainPass(ctx, "pai_test1") // the settle fails: still blocked
	if keys := p.got(); len(keys) != 1 {
		t.Fatalf("an unsettled unknown let the line go: %v", keys)
	}
	p.mu.Lock()
	p.settle = func(key string) (*http.Response, error) {
		return answer(200, federation.Receipt{Outcome: federation.Refused, Epoch: p.health.Epoch, Reason: "No request arrived under this key."}), nil
	}
	p.mu.Unlock()
	svc.drainPass(ctx, "pai_test1")
	if keys := p.got(); len(keys) != 3 || keys[1] != second {
		t.Fatalf("order: %v", keys)
	}
	for i, want := range []string{task.ForwardRefused, task.ForwardRefused, task.ForwardCommitted} {
		if f := forwardOf(t, store, ids[i]); f.State != want {
			t.Fatalf("forward %d: %+v", i, f)
		}
	}
	notices, err := store.Notices(ctx, "stub:sa", nil)
	if err != nil {
		t.Fatal(err)
	}
	notes := map[string]string{}
	for _, n := range notices {
		if n.Kind == task.NoticeUndeliverable && n.Message != nil {
			notes[n.Message.ID] = n.Message.DeliveryNote
		}
	}
	if !strings.Contains(notes[ids[0]], "The connection dropped while it was sent") || notes[ids[1]] != "Machine b refused it: The session ended." || len(notes) != 2 {
		t.Fatalf("notices: %v", notes)
	}
}

func TestOutboxClaimOnce(t *testing.T) {
	t.Parallel()
	svc, store, _, p := outboxFixture(t)
	ctx := context.Background()
	got, err := sendTo(svc, "k1", "one", task.DeliveryQueue)
	if err != nil {
		t.Fatal(err)
	}
	f := forwardOf(t, store, got.MessageID)
	p.set(true)
	p.mu.Lock()
	p.answer = func(federation.Send) (*http.Response, error) {
		return nil, &connector.RoomError{Status: 503, Reason: "host away"}
	}
	p.mu.Unlock()
	if g, _, err := svc.push(ctx, f, true); err != nil || g.State != task.ForwardQueued {
		t.Fatalf("not written, not queued again: %+v %v", g, err)
	}
	p.mu.Lock()
	p.answer = nil
	p.mu.Unlock()
	if _, _, ok, err := store.ClaimForward(ctx, f.ID); !ok || err != nil {
		t.Fatal("first claim", err)
	}
	if g, _, err := svc.push(ctx, f, true); err != nil || g.State != task.ForwardSending {
		t.Fatalf("a second try of a claimed forward: %+v %v", g, err)
	}
	if keys := p.got(); len(keys) != 1 {
		t.Fatalf("b got %v", keys)
	}
}

func TestOutboxHoldBound(t *testing.T) {
	t.Parallel()
	svc, _, _, _ := outboxFixture(t)
	for i := range task.HeldMax {
		if _, err := sendTo(svc, "", "m"+string(rune('a'+i%26))+strings.Repeat("x", i), task.DeliveryQueue); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := sendTo(svc, "", "one more", task.DeliveryQueue); CodeOf(err) != Unavailable ||
		!strings.HasSuffix(err.Error(), "Machine b is away and 100 messages wait for it. Nothing was sent.") {
		t.Fatal(err)
	}
}

func TestOutboxPairingEnd(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"removed", "epoch"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			svc, store, m, p := outboxFixture(t)
			ctx := context.Background()
			got, err := sendTo(svc, "k1", "one", task.DeliveryQueue)
			if err != nil {
				t.Fatal(err)
			}
			want := task.PairingEndedUnsent("b")
			if end == "removed" {
				if _, err := store.RemoveMachine(ctx, m.PairingID); err != nil {
					t.Fatal(err)
				}
			} else {
				want = task.EpochChangedUnsent("b")
				p.mu.Lock()
				p.health.Epoch = "hep_" + strings.Repeat("f", 32)
				p.mu.Unlock()
				p.set(true)
				svc.drainPass(ctx, m.PairingID)
			}
			if f := forwardOf(t, store, got.MessageID); f.State != task.ForwardRefused || f.Reason != want {
				t.Fatalf("forward: %+v", f)
			}
			if keys := p.got(); len(keys) != 0 {
				t.Fatalf("b got %v", keys)
			}
			notices, err := store.Notices(ctx, "stub:sa", nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(notices) != 1 || notices[0].Kind != task.NoticeUndeliverable || notices[0].Message.DeliveryNote != want ||
				notices[0].Message.State != task.MessageRefused {
				t.Fatalf("notices: %+v", notices)
			}
		})
	}
}

func TestOutboxHoldsRemoteMessage(t *testing.T) {
	t.Parallel()
	svc, store, m, p := outboxFixture(t)
	ctx := context.Background()
	referenced(t, store, m)
	out, err := svc.Message(ctx, Agent, remoteTask, MessageRequest{Originator: "o", Key: "km", Text: "more"})
	if err != nil || out.State != task.ForwardQueued || !strings.Contains(out.DeliveryNote, "Machine b is away.") {
		t.Fatalf("held: %+v %v", out, err)
	}
	f, err := store.FindForward(ctx, "o", "km", controlDigest(m, federation.Control{Kind: federation.ControlMessage, Text: "more"}), time.Minute)
	if err != nil || f.State != task.ForwardQueued || !strings.Contains(f.Request, `"text":"more"`) {
		t.Fatalf("forward: %+v %v", f, err)
	}
	p.mu.Lock()
	p.control = func() (*http.Response, error) {
		return answer(409, map[string]any{"error": federation.Refusal{Code: "conflict", Message: "The task moved on."}}), nil
	}
	p.mu.Unlock()
	p.set(true)
	svc.drainPass(ctx, m.PairingID)
	if f, _ = store.ForwardByID(ctx, f.ID); f.State != task.ForwardRefused || f.Request != "" {
		t.Fatalf("refused: %+v", f)
	}
	notices, err := store.Notices(ctx, "o", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(notices) != 1 || notices[0].Kind != task.NoticeDropped || !strings.Contains(notices[0].Detail, "Machine b refused it: The task moved on.") ||
		!strings.Contains(notices[0].Detail, "Its text: more") || notices[0].Text != "" {
		t.Fatalf("notices: %+v", notices)
	}
}

func TestOutboxQueuedAtAfterAMinute(t *testing.T) {
	t.Parallel()
	svc, store, _, _ := outboxFixture(t)
	got, err := sendTo(svc, "k1", "one", task.DeliveryQueue)
	if err != nil {
		t.Fatal(err)
	}
	f := forwardOf(t, store, got.MessageID)
	old := f
	old.CreatedAt = task.Stamp(time.Now().Add(-5 * time.Minute))
	for _, c := range []struct {
		f    task.Forward
		want bool
	}{{f, false}, {old, true}} {
		req, err := svc.queuedSend(context.Background(), c.f)
		if err != nil || (req.QueuedAt != "") != c.want || req.To != "h" || req.Text != "one" {
			t.Fatalf("%+v: %+v %v", c, req, err)
		}
	}
}

func TestOutboxSenderScopeWhenItGoes(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"all macs off", "revoked"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			svc, store, m, p := outboxFixture(t)
			ctx := context.Background()
			g, err := svc.CreateGrant(ctx, Owner, GrantRequest{Name: "agent"})
			if err != nil {
				t.Fatal(err)
			}
			j, err := svc.Join(ctx, Agent, JoinRequest{Client: "tool", Surface: SurfaceGeneric, Connection: "grant:" + g.ID, Grant: g.ID, Key: "k"})
			if err != nil {
				t.Fatal(err)
			}
			setScope(t, svc, g.ID, true, task.RiskyAgents)
			got, err := svc.Send(ctx, Agent, SendRequest{Originator: j.Originator, To: "h@b", Text: "held", Key: "k1", Delivery: task.DeliveryQueue})
			if err != nil || got.Status != task.ForwardQueued {
				t.Fatalf("held: %+v %v", got, err)
			}
			want := "Its sender may no longer reach other machines. Nothing was sent."
			if change == "revoked" {
				want = "Its sender's grant was revoked. Nothing was sent."
				if _, err := svc.RevokeGrant(ctx, Owner, g.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				setScope(t, svc, g.ID, false, task.RiskyAgents)
			}
			p.set(true)
			svc.drainPass(ctx, m.PairingID)
			if f := forwardOf(t, store, got.MessageID); f.State != task.ForwardRefused || f.Reason != want {
				t.Fatalf("forward: %+v", f)
			}
			if keys := p.got(); len(keys) != 0 {
				t.Fatalf("b got %v", keys)
			}
		})
	}
}

// A restore with work already queued.
func TestOutboxQuarantineHoldsQueued(t *testing.T) {
	t.Parallel()
	for _, quarantine := range []bool{false, true} {
		name := "released"
		if quarantine {
			name = "quarantined"
		}
		t.Run(name, func(t *testing.T) {
			svc, store, m, p := outboxFixture(t)
			ctx := context.Background()
			got, err := sendTo(svc, "k", "held", task.DeliveryQueue)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.DeclareRestored(ctx, 0); err != nil {
				t.Fatal(err)
			}
			if !quarantine {
				if _, err := store.ReleaseRestored(ctx); err != nil {
					t.Fatal(err)
				}
			}
			p.set(true)
			svc.drainPass(ctx, m.PairingID)
			f := forwardOf(t, store, got.MessageID)
			t.Logf("quarantine=%v writes=%d state=%s", quarantine, len(p.got()), f.State)
			if quarantine && (len(p.got()) != 0 || f.State != task.ForwardQueued) {
				t.Fatal("outbox sent while A is quarantined")
			}
			if quarantine {
				// Released: the held work goes once.
				if _, err := store.ReleaseRestored(ctx); err != nil {
					t.Fatal(err)
				}
				svc.drainPass(ctx, m.PairingID)
				if f := forwardOf(t, store, got.MessageID); len(p.got()) != 1 || f.State != task.ForwardCommitted {
					t.Fatalf("after release: writes=%d %+v", len(p.got()), f)
				}
			}
			if !quarantine && (len(p.got()) != 1 || f.State != task.ForwardCommitted) {
				t.Fatal("release control did not send")
			}
		})
	}
}

func TestOutboxEpochChangeWhileUnwritten(t *testing.T) {
	t.Parallel()
	for _, change := range []bool{false, true} {
		name := "sameEpoch"
		if change {
			name = "newEpoch"
		}
		t.Run(name, func(t *testing.T) {
			svc, store, m, p := outboxFixture(t)
			ctx := context.Background()
			got, err := sendTo(svc, "k", "held", task.DeliveryQueue)
			if err != nil {
				t.Fatal(err)
			}
			f := forwardOf(t, store, got.MessageID)
			p.set(true)
			p.mu.Lock()
			p.answer = func(federation.Send) (*http.Response, error) {
				if change {
					if err := store.AdoptEpoch(ctx, m.PairingID, "hep_"+strings.Repeat("f", 32)); err != nil {
						t.Fatal(err)
					}
				}
				return nil, &connector.RoomError{Status: 503, Reason: "host away"}
			}
			p.mu.Unlock()
			g, _, err := svc.push(ctx, f, true)
			if err != nil {
				t.Fatal(err)
			}
			ns, err := store.Notices(ctx, "stub:sa", nil)
			if err != nil {
				t.Fatal(err)
			}
			_, headErr := store.NextInLine(ctx, m.PairingID)
			t.Logf("epochChanged=%v state=%s notices=%d next=%v", change, g.State, len(ns), headErr)
			if change && (g.State != task.ForwardRefused || len(ns) != 1) {
				t.Fatal("not-written forward escaped epoch refusal and notice")
			}
			if !change && (g.State != task.ForwardQueued || len(ns) != 0 || headErr != nil) {
				t.Fatal("same-epoch control did not requeue")
			}
		})
	}
}

// A nested executor of an app grant's chain holds a send.
func TestOutboxNestedSenderScope(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"unchanged", "revoked", "allMacsOff"} {
		t.Run(change, func(t *testing.T) {
			svc, store, m, p := outboxFixture(t)
			ctx := context.Background()
			g, err := svc.CreateGrant(ctx, Owner, GrantRequest{Name: "root"})
			if err != nil {
				t.Fatal(err)
			}
			j, err := svc.Join(ctx, Agent, JoinRequest{Client: "tool", Surface: SurfaceGeneric, Connection: "grant:" + g.ID, Grant: g.ID, Key: "j"})
			if err != nil {
				t.Fatal(err)
			}
			setScope(t, svc, g.ID, true, task.RiskyAgents)
			tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: j.Originator, Profile: fixtureProfile.Name, Brief: "child", Cwd: t.TempDir(), Worktree: new(bool)})
			if err != nil {
				t.Fatal(err)
			}
			nested := executorOf(t, store, tk)
			if o, err := svc.callerOrigin(nested, Agent, "stub:sa"); err != nil || o.Grant != g.ID {
				t.Fatalf("nested scope %+v %v", o, err)
			}
			got, err := svc.Send(nested, Agent, SendRequest{Originator: "stub:sa", To: "h@b", Text: "nested held", Key: "kn", Delivery: task.DeliveryQueue})
			if err != nil || got.Status != task.ForwardQueued {
				t.Fatal(got, err)
			}
			switch change {
			case "revoked":
				if _, err := svc.RevokeGrant(ctx, Owner, g.ID); err != nil {
					t.Fatal(err)
				}
			case "allMacsOff":
				setScope(t, svc, g.ID, false, task.RiskyAgents)
			}
			p.set(true)
			svc.drainPass(ctx, m.PairingID)
			f := forwardOf(t, store, got.MessageID)
			t.Logf("change=%s writes=%d forward=%s", change, len(p.got()), f.State)
			if change == "unchanged" {
				if len(p.got()) != 1 || f.State != task.ForwardCommitted {
					t.Fatal("negative control did not send")
				}
			} else if len(p.got()) != 0 || f.State != task.ForwardRefused {
				t.Fatal("held nested send escaped updated root grant")
			}
		})
	}
}

func TestOutboxStopRacesWake(t *testing.T) {
	t.Parallel()
	svc, _, _, _ := outboxFixture(t)
	for round := 0; round < 300; round++ {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { svc.RunOutbox(ctx, func(error) {}); close(done) }()
		stop := make(chan struct{})
		var wakers sync.WaitGroup
		for i := 0; i < 4; i++ {
			wakers.Add(1)
			go func() {
				defer wakers.Done()
				for {
					select {
					case <-stop:
						return
					default:
						svc.wakeOutbox("pairing-x")
					}
				}
			}()
		}
		runtime.Gosched()
		cancel()
		<-done
		close(stop)
		wakers.Wait()
	}
}

// Between the two Macs' installs b answers another wire version. A send that
// races the version change gets a 426 with a version, one with no or an
// unreadable version, or one whose body is cut; a receipt that b committed, and
// none (b has no record).
func TestOutboxWaitsForTheSecondInstall(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, store, _, p := outboxFixture(t)
	p.set(true)
	// The health read names another version: nothing is sent.
	serveB(svc, func(r *http.Request) (*http.Response, error) {
		res := answer(200, p.health)
		res.Header.Set(federation.HeaderAPI, strconv.Itoa(wire.Version+1))
		return res, nil
	})
	got, err := sendTo(svc, "k1", "one", task.DeliveryQueue)
	if err != nil {
		t.Fatal(err)
	}
	f := forwardOf(t, store, got.MessageID)
	if g, refusal, err := svc.push(ctx, f, true); err != nil || refusal != nil || g.State != task.ForwardQueued || len(p.got()) != 0 {
		t.Fatalf("a health read of another version: %+v %v %v, sent %v", g, refusal, err, p.got())
	}
	cut := func(v string, body io.Reader) func(federation.Send) (*http.Response, error) {
		return func(federation.Send) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusUpgradeRequired, Header: http.Header{federation.HeaderAPI: {v}}, Body: io.NopCloser(body)}, nil
		}
	}
	for name, answerFn := range map[string]func(federation.Send) (*http.Response, error){
		"a 426 of version 1":       cut("1", strings.NewReader(`{"error":{"code":"version","message":"another version"}}`)),
		"a 426 with no version":    cut("", strings.NewReader(`{"error":{"code":"version","message":"another version"}}`)),
		"a 426 of no number":       cut("abc", strings.NewReader(`{"error":{"code":"version","message":"another version"}}`)),
		"a 426 whose body is cut":  cut(strconv.Itoa(wire.Version+1), io.MultiReader(strings.NewReader(`{"error":{"code":"version","message":"x"}}`), iotest.ErrReader(io.ErrUnexpectedEOF))),
		"a 200 of another version": cut("1", strings.NewReader(`{}`)),
	} {
		t.Run(name, func(t *testing.T) {
			svc, store, _, p := outboxFixture(t)
			p.set(true)
			p.mu.Lock()
			p.answer = answerFn
			p.mu.Unlock()
			got, err := sendTo(svc, "k1", "one", task.DeliveryQueue)
			if err != nil {
				t.Fatal(err)
			}
			f := forwardOf(t, store, got.MessageID)
			if g, err := store.ForwardByID(ctx, f.ID); err != nil || g.State != task.ForwardUnknown || len(p.got()) != 1 {
				t.Fatalf("written, then another version: %+v %v, sent %v", g, err, p.got())
			}
			// The versions match again; b committed it: the settle finds
			// its receipt, and nothing is sent again.
			p.mu.Lock()
			p.answer = nil
			p.settle = func(key string) (*http.Response, error) {
				return answer(200, federation.Receipt{Key: key, Outcome: federation.Committed, Epoch: p.health.Epoch,
					Sent: &federation.Sent{MessageID: got.MessageID, Thread: got.Thread, State: "queued"}}), nil
			}
			p.mu.Unlock()
			svc.drainPass(ctx, "pai_test1")
			g, err := store.ForwardByID(ctx, f.ID)
			if err != nil || g.State == task.ForwardUnknown || g.State == task.ForwardQueued || g.State == task.ForwardRefused || len(p.got()) != 1 {
				t.Fatalf("after the settle: %+v %v, sent %v", g, err, p.got())
			}
		})
	}
	// b has no record of the key: the settle refuses it, and its sender
	// is told that nothing was delivered; it is not sent again.
	svc, store, _, p = outboxFixture(t)
	p.set(true)
	p.mu.Lock()
	p.answer = cut("1", strings.NewReader(`{}`))
	p.mu.Unlock()
	got, err = sendTo(svc, "k1", "one", task.DeliveryQueue)
	if err != nil {
		t.Fatal(err)
	}
	f = forwardOf(t, store, got.MessageID)
	if g, err := store.ForwardByID(ctx, f.ID); err != nil || g.State != task.ForwardUnknown || len(p.got()) != 1 {
		t.Fatalf("written, then another version: %+v %v, sent %v", g, err, p.got())
	}
	p.mu.Lock()
	p.answer = nil
	p.settle = func(key string) (*http.Response, error) {
		return answer(200, federation.Receipt{Key: key, Outcome: federation.Refused, Epoch: p.health.Epoch, Reason: "No request arrived under this key."}), nil
	}
	p.mu.Unlock()
	svc.drainPass(ctx, "pai_test1")
	if g, err := store.ForwardByID(ctx, f.ID); err != nil || g.State != task.ForwardRefused || len(p.got()) != 1 {
		t.Fatalf("no record at b: %+v %v, sent %v", g, err, p.got())
	}
	notices, err := store.Notices(ctx, "stub:sa", nil)
	if err != nil {
		t.Fatal(err)
	}
	told := false
	for _, n := range notices {
		told = told || n.Kind == task.NoticeUndeliverable
	}
	if !told {
		t.Fatal("the sender was not told that nothing was delivered")
	}
}

// A forward stored before the upgrade (main's bytes, whenBusy followUp), and a
// same-key repeat with delivery queue.
func TestOutboxKeepsTheStoredMode(t *testing.T) {
	t.Parallel()
	svc, store, m, p := outboxFixture(t)
	ctx := context.Background()
	referenced(t, store, m)
	const mainRequest = `{"key":"","kind":"message","taskId":"tsk_remote","attemptId":"","generation":0,"text":"defer this","whenBusy":"followUp"}`
	digest := digestOf(struct {
		Machine string
		Request json.RawMessage
	}{m.MachineID, json.RawMessage(mainRequest)})
	in := MessageRequest{Originator: "o", Key: "kq", Text: "defer this", Delivery: task.DeliveryQueue}
	if _, err := svc.Message(ctx, Agent, remoteTask, in); err != nil {
		t.Fatal(err)
	}
	f, err := store.FindForward(ctx, "o", "kq", digest, time.Minute)
	if err != nil || f.State != task.ForwardQueued || !strings.Contains(f.Request, `"whenBusy":"followUp"`) || strings.Contains(f.Request, "delivery") {
		t.Fatalf("stored forward: %+v %v", f, err)
	}
	p.mu.Lock()
	p.control = func() (*http.Response, error) {
		return answer(200, federation.Receipt{Outcome: federation.Committed, Epoch: p.health.Epoch}), nil
	}
	p.mu.Unlock()
	p.set(true)
	svc.drainPass(ctx, m.PairingID)
	p.mu.Lock()
	sent := p.controls
	p.mu.Unlock()
	if len(sent) != 1 || sent[0].WhenBusy != task.FollowUp || sent[0].Text != "defer this" {
		t.Fatalf("sent controls: %+v", sent)
	}
	if _, err := svc.Message(ctx, Agent, remoteTask, in); err != nil {
		t.Fatalf("same-key repeat: %v", err)
	}
}

func TestMessageModesMapBothWays(t *testing.T) {
	t.Parallel()
	for delivery, mode := range messageModes {
		if back, ok := messageDelivery(mode); !ok || back != delivery {
			t.Errorf("%q -> %q -> %q %v", delivery, mode, back, ok)
		}
	}
	if _, ok := messageDelivery("queue"); ok {
		t.Error("the ledger mode queue does not exist; a delivery name on the wire is refused")
	}
}

// The claim reads the sender's scope again, after any transfer before it:
// a grant revoked or restricted while the files went sends nothing, and
// a claimed forward carries the level read there.
func TestOutboxSenderScopeAtTheClaim(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"none", "all macs off", "revoked"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			svc, store, _, _ := outboxFixture(t)
			ctx := context.Background()
			g, err := svc.CreateGrant(ctx, Owner, GrantRequest{Name: "agent"})
			if err != nil {
				t.Fatal(err)
			}
			j, err := svc.Join(ctx, Agent, JoinRequest{Client: "tool", Surface: SurfaceGeneric, Connection: "grant:" + g.ID, Grant: g.ID, Key: "k"})
			if err != nil {
				t.Fatal(err)
			}
			setScope(t, svc, g.ID, true, task.RiskyAgents)
			got, err := svc.Send(ctx, Agent, SendRequest{Originator: j.Originator, To: "h@b", Text: "held", Key: "k1", Delivery: task.DeliveryQueue})
			if err != nil || got.Status != task.ForwardQueued {
				t.Fatalf("held: %+v %v", got, err)
			}
			// The change lands after the drain's first read, while the files
			// go: only the claim sees it.
			want := ""
			switch change {
			case "revoked":
				want = "Its sender's grant was revoked. Nothing was sent."
				if _, err := svc.RevokeGrant(ctx, Owner, g.ID); err != nil {
					t.Fatal(err)
				}
			case "all macs off":
				want = "Its sender may no longer reach other machines. Nothing was sent."
				setScope(t, svc, g.ID, false, task.RiskyAgents)
			}
			f, o, ok, err := store.ClaimForward(ctx, forwardOf(t, store, got.MessageID).ID)
			if err != nil {
				t.Fatal(err)
			}
			if want == "" {
				if !ok || f.State != task.ForwardSending || o.Risky != task.RiskyAgents || !o.AllMacs {
					t.Fatalf("claim: %+v %+v %v", f, o, ok)
				}
				return
			}
			if ok || f.State != task.ForwardRefused || f.Reason != want {
				t.Fatalf("claim: %+v %v", f, ok)
			}
		})
	}
}

// A queued send's files answer is what B holds only as one whole
// document: a second document after a have answer, or a cut after a push
// answer that says complete, fails the push, and the request is not sent:
// the forward stays queued.
func TestOutboxSendsNothingOnACutFilesAnswer(t *testing.T) {
	t.Parallel()
	for _, c := range []string{"a second document on have", "unexpected EOF after a push 200"} {
		t.Run(c, func(t *testing.T) {
			t.Parallel()
			svc, store, m, p := outboxFixture(t)
			withFiles(t, store)
			ctx := context.Background()
			tok := uploadFile(t, svc, "a.txt", "abc")
			got, err := svc.Send(ctx, Agent, SendRequest{Originator: "stub:sa", To: "h@b", Text: "with a file", Key: "k1",
				Delivery: task.DeliveryQueue, Files: []string{tok}})
			if err != nil || got.Status != task.ForwardQueued {
				t.Fatalf("held: %+v %v", got, err)
			}
			sha := shaHex([]byte("abc"))
			body := func(s string, cut bool) *http.Response {
				res := answer(200, nil)
				var r io.Reader = strings.NewReader(s)
				if cut {
					r = cutReader{r: r, err: io.ErrUnexpectedEOF}
				}
				res.Body = io.NopCloser(r)
				return res
			}
			pushes := 0
			p.mu.Lock()
			p.files = func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == federation.FilesHavePath {
					if c == "a second document on have" {
						return body(`{"files":[`+held(sha, 0, true)+`]}{}`, false), nil
					}
					return body(`{"files":[`+held(sha, 0, false)+`]}`, false), nil
				}
				pushes++
				return body(held(sha, 0, true), true), nil
			}
			p.mu.Unlock()
			p.set(true)
			svc.drainPass(ctx, m.PairingID)
			if keys := p.got(); len(keys) != 0 {
				t.Fatalf("the request was sent: %v", keys)
			}
			if c != "a second document on have" && pushes == 0 {
				t.Fatal("no push was tried")
			}
			if f := forwardOf(t, store, got.MessageID); f.State != task.ForwardQueued {
				t.Fatalf("forward: %+v", f)
			}
		})
	}
}
