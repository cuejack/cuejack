package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// remoteCopyOf commits a copy of a message from session stub:sa to h@b
// through the fixture's pairing.
func remoteCopyOf(t *testing.T, svc *Service, store *task.Store, m task.Machine, key string) (task.PeerMessage, task.Forward) {
	t.Helper()
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "stub:sa", Waiter: "wsa", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	sender, err := svc.sender(ctx, "stub:sa")
	if err != nil {
		t.Fatal(err)
	}
	msg, f, _, err := store.SendRemote(ctx, task.SendIn{Sender: sender.Handle, To: "h@b", Recipient: "h@b", Key: key, Body: "hi", Delivery: task.DeliveryQueue,
		Remote: &task.RemoteParty{Dir: task.RemoteTo, Machine: "b", Handle: "h@b"}}, m.PairingID, sender.Originator, strings.Repeat("d", 64), false, task.Origin{})
	if err != nil {
		t.Fatal(err)
	}
	return msg, f
}

// answer is a synthetic answer of machine b.
func answer(status int, body any) *http.Response {
	raw, _ := json.Marshal(body)
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(raw)))}
}

// serveB answers this machine's calls to b with fn.
func serveB(svc *Service, fn func(*http.Request) (*http.Response, error)) {
	svc.fed.Transport = func(http.RoundTripper) http.RoundTripper { return viewTransport(fn) }
}

// sendRepeat is the keyless repeat of remoteCopyOf's message.
var sendRepeat = SendRequest{Originator: "stub:sa", To: "h@b", Text: "hi", Delivery: task.DeliveryQueue}

// The task tsk_remote that b runs for originator o, and the requests of
// the matrix.
const remoteTask = "tsk_remote"

var (
	delegateIn = DelegateRequest{Originator: "o", Machine: "b", Cwd: "/w", Brief: "work", Profile: "fake", Key: "kd"}
	peerIn     = DelegateRequest{Originator: "o", To: "h@b", Brief: "work", Key: "kp"}
)

// referenced commits the reference of tsk_remote for o.
func referenced(t *testing.T, store *task.Store, m task.Machine) task.RemoteTask {
	t.Helper()
	ctx := context.Background()
	d, _, err := store.CreateForward(ctx, m.PairingID, "o", "ref", task.ReceiptDelegate, strings.Repeat("a", 64), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitControl(ctx, d.ID, task.Confirmed{TaskID: remoteTask, ContextID: "ctx_remote", Epoch: m.AcceptedEpoch, Version: 1,
		Detail: json.RawMessage(`{"state":"working"}`)}, nil); err != nil {
		t.Fatal(err)
	}
	r, err := store.RemoteTaskOf(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// controlDigest is the digest of a control as control makes it.
func controlDigest(m task.Machine, req federation.Control) string {
	req.TaskID = remoteTask
	return digestOf(struct {
		Machine string
		Request federation.Control
	}{m.MachineID, req})
}

// A kind of the matrix: how its forward is made, how its public call
// repeats it, and the retry text it gives through an active pairing.
type outcomeKind struct {
	name, retry string
	// keyless: a repeat does not find a refused forward; it is new work.
	keyless bool
	forward func(t *testing.T, svc *Service, store *task.Store, m task.Machine) task.Forward
	repeat  func(svc *Service) error
}

func outcomeKinds() []outcomeKind {
	ctx := context.Background()
	control := func(kind, key string, req federation.Control) func(t *testing.T, svc *Service, store *task.Store, m task.Machine) task.Forward {
		return func(t *testing.T, svc *Service, store *task.Store, m task.Machine) task.Forward {
			r := referenced(t, store, m)
			f, _, err := store.CreateControl(ctx, task.ForwardIn{PairingID: m.PairingID, Originator: "o", Key: key, Kind: kind,
				Digest: controlDigest(m, req), TaskID: r.TaskID, Epoch: r.Epoch}, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			return f
		}
	}
	return []outcomeKind{
		{name: callSend, retry: "Call send again",
			forward: func(t *testing.T, svc *Service, store *task.Store, m task.Machine) task.Forward {
				_, f := remoteCopyOf(t, svc, store, m, "k")
				return f
			},
			repeat: func(svc *Service) error {
				in := sendRepeat
				in.Key = "k"
				_, err := svc.Send(ctx, Agent, in)
				return err
			}},
		{name: callDelegate, retry: "call delegate again",
			forward: func(t *testing.T, svc *Service, store *task.Store, m task.Machine) task.Forward {
				in := delegateIn
				req := federation.Delegate{Profile: in.Profile, Cwd: in.Cwd, Brief: in.Brief}
				f, _, err := store.CreateForward(ctx, m.PairingID, "o", in.Key, task.ReceiptDelegate, digestOf(struct {
					Machine string
					Request federation.Delegate
				}{m.MachineID, req}), time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				return f
			},
			repeat: func(svc *Service) error { _, err := svc.Delegate(ctx, Agent, delegateIn); return err }},
		{name: callPeer, retry: "Call delegate again",
			forward: func(t *testing.T, svc *Service, store *task.Store, m task.Machine) task.Forward {
				f, _, err := store.CreateForward(ctx, m.PairingID, "o", peerIn.Key, task.ReceiptDelegate, peerDigest(m.MachineID, peerIn, nil), time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				return f
			},
			repeat: func(svc *Service) error { _, err := svc.Delegate(ctx, Agent, peerIn); return err }},
		{name: callMessage, retry: "call send again",
			forward: control(task.ReceiptMessage, "km", federation.Control{Kind: federation.ControlMessage, Text: "more"}),
			repeat: func(svc *Service) error {
				_, err := svc.Message(ctx, Agent, remoteTask, MessageRequest{Originator: "o", Key: "km", Text: "more"})
				return err
			}},
		{name: callCancel, retry: "call cancel again", keyless: true,
			forward: control(task.ReceiptCancel, "", federation.Control{Kind: federation.ControlCancel, Reason: "stop"}),
			repeat: func(svc *Service) error {
				_, err := svc.Cancel(ctx, Agent, remoteTask, CancelRequest{Originator: "o", Reason: "stop"})
				return err
			}},
		{name: callAccept, retry: "call accept again", keyless: true,
			forward: control(task.ReceiptAccept, "", federation.Control{Kind: federation.ControlAccept}),
			repeat: func(svc *Service) error {
				out, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "o", TaskIDs: []string{remoteTask}})
				if err == nil && len(out.Tasks) == 1 && out.Tasks[0].Error != nil {
					err = out.Tasks[0].Error
				}
				return err
			}},
	}
}

// delegate(machine) names the machine first, so through an ended pairing it
// finds no machine; a keyless repeat (cancel, accept) of a refused forward is
// new work.
func TestForwardOutcomeMatrix(t *testing.T) {
	t.Parallel()
	for _, k := range outcomeKinds() {
		for _, outcome := range []string{task.ForwardCommitted, task.ForwardRefused, task.ForwardUnknown} {
			for _, ended := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/ended=%v", k.name, outcome, ended), func(t *testing.T) {
					t.Parallel()
					svc, store, m, _ := viewWorkerFixture(t, true)
					serveB(svc, func(*http.Request) (*http.Response, error) {
						return answer(503, map[string]string{"message": "away"}), nil
					})
					ctx := context.Background()
					f := k.forward(t, svc, store, m)
					var err error
					switch outcome {
					case task.ForwardCommitted:
						if f.Kind == task.ReceiptSend {
							_, err = store.CommitSent(ctx, f.ID, f.Epoch, f.MessageID)
						} else {
							_, err = store.CommitControl(ctx, f.ID, task.Confirmed{TaskID: remoteTask, ContextID: "ctx_remote", Epoch: f.Epoch, Version: 2,
								Detail: json.RawMessage(`{"state":"working"}`)}, nil)
						}
					case task.ForwardRefused:
						_, err = store.ForwardRefused(ctx, f.ID, "no such thing.", "")
					default:
						_, err = store.ForwardUnknown(ctx, f.ID, "lost reply")
					}
					if err != nil {
						t.Fatal(err)
					}
					if ended {
						if _, err := store.RemoveMachine(ctx, m.PairingID); err != nil {
							t.Fatal(err)
						}
					}
					err = k.repeat(svc)
					text := fmt.Sprint(err)
					switch {
					case ended && k.name == callDelegate:
						if err == nil || !strings.Contains(text, "No paired machine has this name") {
							t.Fatalf("%v", err)
						}
					case outcome == task.ForwardRefused && k.keyless:
						if err == nil || strings.Contains(text, "no such thing.") {
							t.Fatalf("a keyless repeat found the refused forward: %v", err)
						}
					case outcome == task.ForwardCommitted:
						if err != nil {
							t.Fatalf("committed: %v", err)
						}
					case outcome == task.ForwardRefused:
						if err == nil || !strings.Contains(text, "no such thing.") || strings.Contains(strings.ToLower(text), " again with the same") {
							t.Fatalf("refused: %v", err)
						}
					case ended:
						if err == nil || !strings.Contains(text, task.EndedReason("b")) || strings.Contains(text, "again") {
							t.Fatalf("unknown through an ended pairing: %v", err)
						}
					case k.name == callSend || k.name == callMessage:
						// Its drain settles it; the answer says so.
						if err != nil {
							t.Fatalf("unknown through an active pairing: %v", err)
						}
					default:
						if err == nil || !strings.Contains(text, k.retry) {
							t.Fatalf("unknown through an active pairing: %v", err)
						}
					}
				})
			}
		}
	}
}

// A settle whose health read is refused for this machine's key (401): the
// repeat's answer is the end's, not the wait that a 503 leaves.
func TestRepeatWhoseHealthEndsThePairingGivesTheEnd(t *testing.T) {
	t.Parallel()
	for _, status := range []int{503, 401} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			t.Parallel()
			svc, store, m, _ := viewWorkerFixture(t, true)
			ctx := context.Background()
			_, f := remoteCopyOf(t, svc, store, m, "k")
			if _, err := store.ForwardUnknown(ctx, f.ID, "lost reply"); err != nil {
				t.Fatal(err)
			}
			serveB(svc, func(*http.Request) (*http.Response, error) {
				// B's refusal as its listener writes it: one whole document.
				return answer(status, map[string]any{"error": federation.Refusal{Code: "unauthenticated"}}), nil
			})
			svc.drainPass(ctx, m.PairingID)
			out, err := svc.Send(ctx, Agent, sendRepeat)
			got, _ := store.ForwardByID(ctx, f.ID)
			if status == 503 {
				if got.Ended || err != nil || out.Status != task.ForwardSending {
					t.Fatal("active pairing:", got, out, err)
				}
				return
			}
			if !got.Ended || got.Reason != task.EndedReason("b") {
				t.Fatal("the 401 did not end the pairing:", got)
			}
			if err == nil || !strings.Contains(err.Error(), got.Reason) || strings.Contains(err.Error(), "again") {
				t.Fatalf("the answer is of the forward before the health read: %v", err)
			}
		})
	}
}

func TestSettleAcrossPairingEndKeepsTheEnd(t *testing.T) {
	t.Parallel()
	for _, reply := range []string{"refused", "network"} {
		for _, end := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s ended=%v", reply, end), func(t *testing.T) {
				t.Parallel()
				svc, store, m, health := viewWorkerFixture(t, true)
				ctx := context.Background()
				_, f := remoteCopyOf(t, svc, store, m, "k")
				if _, err := store.ForwardUnknown(ctx, f.ID, "lost reply"); err != nil {
					t.Fatal(err)
				}
				reached, release := make(chan struct{}), make(chan struct{})
				serveB(svc, func(r *http.Request) (*http.Response, error) {
					if r.URL.Path == federation.HealthPath {
						return answer(200, health), nil
					}
					close(reached)
					<-release
					if reply == "network" {
						return nil, errors.New("link cut")
					}
					return answer(200, federation.Receipt{Outcome: federation.Refused, Epoch: f.Epoch, Reason: "not received."}), nil
				})
				done := make(chan error, 1)
				go func() {
					svc.drainPass(ctx, m.PairingID)
					// Keyed: a keyless repeat of a refused copy is a new message.
					in := sendRepeat
					in.Key = "k"
					_, err := svc.Send(ctx, Agent, in)
					done <- err
				}()
				<-reached
				if end {
					if _, err := store.RemoveMachine(ctx, m.PairingID); err != nil {
						t.Fatal(err)
					}
				}
				close(release)
				err := <-done
				got, _ := store.ForwardByID(ctx, f.ID)
				switch {
				case end:
					if got.State != task.ForwardUnknown || got.Reason != task.EndedReason("b") || err == nil || !strings.Contains(err.Error(), got.Reason) {
						t.Fatalf("a late settle changed the end: %+v %v", got, err)
					}
				case reply == "refused":
					if got.State != task.ForwardRefused || err == nil || !strings.Contains(err.Error(), "not received.") {
						t.Fatal(got, err)
					}
				default:
					// The typed diagnosis, never the error's text.
					if got.State != task.ForwardUnknown || got.Reason != "outcome unknown: other class=*errors.errorString" || err != nil {
						t.Fatal(got, err)
					}
				}
			})
		}
	}
}

// Both delegate(machine) and a control (message) are sent through their public
// calls.
func TestLateReceiptAfterPairingEndRecordsUnknown(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{callDelegate, callMessage} {
		for _, end := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s ended=%v", kind, end), func(t *testing.T) {
				t.Parallel()
				svc, store, m, health := viewWorkerFixture(t, true)
				ctx := context.Background()
				if kind == callMessage {
					referenced(t, store, m)
				}
				list := json.RawMessage(`{"profiles":[{"name":"fake","enabled":true,"available":true}],"providers":[]}`)
				receipt := func(epoch string) federation.Receipt {
					return federation.Receipt{Outcome: federation.Committed, Epoch: epoch,
						Task: &federation.Task{TaskID: remoteTask, ContextID: "ctx_remote", Version: 2, Detail: json.RawMessage(`{"state":"working"}`)}}
				}
				serveB(svc, func(r *http.Request) (*http.Response, error) {
					switch r.URL.Path {
					case federation.HealthPath:
						return answer(200, health), nil
					case federation.ProvidersPath:
						return answer(200, federation.Providers{List: list, Projects: []string{"/w"}}), nil
					}
					if end {
						if _, err := store.RemoveMachine(ctx, m.PairingID); err != nil {
							return nil, err
						}
					}
					return answer(200, receipt(health.Epoch)), nil
				})
				var err error
				if kind == callDelegate {
					_, err = svc.Delegate(ctx, Agent, delegateIn)
				} else {
					_, err = svc.Message(ctx, Agent, remoteTask, MessageRequest{Originator: "o", Key: "km", Text: "more"})
				}
				f, ferr := store.KeyedForward(ctx, "o", map[string]string{callDelegate: "kd", callMessage: "km"}[kind])
				if kind == callMessage {
					f, ferr = store.FindForward(ctx, "o", "km", controlDigest(m, federation.Control{Kind: federation.ControlMessage, Text: "more"}), time.Minute)
				}
				if ferr != nil {
					t.Fatal(ferr)
				}
				if !end {
					if err != nil || f.State != task.ForwardCommitted {
						t.Fatal(f, err)
					}
					return
				}
				if f.State != task.ForwardUnknown || f.Reason != task.EndedReason("b") || err == nil || !strings.Contains(err.Error(), f.Reason) {
					t.Fatalf("a late receipt: %+v %v", f, err)
				}
			})
		}
	}
}
