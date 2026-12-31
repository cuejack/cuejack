package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// logBuffer is a daemon log in memory.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) unknowns() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Count(l.b.String(), "outcome unknown: ")
}

// A late send error after a notice committed or refused the forward, and
// on a forward still unknown.
func TestRecordOutcomeLogsByStoredState(t *testing.T) {
	t.Parallel()
	for _, state := range []string{task.ForwardUnknown, task.ForwardCommitted, task.ForwardRefused} {
		t.Run(state, func(t *testing.T) {
			svc, s, m, _ := viewWorkerFixture(t, true)
			var log logBuffer
			svc.SetLog(&log)
			ctx := context.Background()
			_, f := remoteCopyOf(t, svc, s, m, "k")
			var err error
			switch state {
			case task.ForwardCommitted:
				_, err = s.CommitSent(ctx, f.ID, f.Epoch, f.MessageID)
			case task.ForwardRefused:
				_, err = s.ForwardRefused(ctx, f.ID, "settled refusal", "")
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.recordOutcome(ctx, m, f, federation.Receipt{}, errors.New("late send error"), false); err != nil {
				t.Fatal(err)
			}
			if got, err := s.ForwardByID(ctx, f.ID); err != nil || got.State != state {
				t.Fatalf("stored outcome changed: %+v %v", got, err)
			}
			want := 0
			if state == task.ForwardUnknown {
				want = 1
			}
			if n := log.unknowns(); n != want {
				t.Fatalf("%d unknown lines, want %d", n, want)
			}
		})
	}
}

// A 409 that arrives after the pairing ended, and one through an active
// pairing.
func TestRecordOutcomeLogsLateRefusal(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{callDelegate, callMessage} {
		for _, end := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/end=%v", kind, end), func(t *testing.T) {
				svc, s, m, health := viewWorkerFixture(t, true)
				ctx := context.Background()
				var log logBuffer
				svc.SetLog(&log)
				if kind == callMessage {
					referenced(t, s, m)
				}
				serveB(svc, func(req *http.Request) (*http.Response, error) {
					switch req.URL.Path {
					case federation.HealthPath:
						return answer(200, health), nil
					case federation.ProvidersPath:
						return answer(200, federation.Providers{List: json.RawMessage(`{"profiles":[{"name":"fake","enabled":true,"available":true}],"providers":[]}`), Projects: []string{"/w"}}), nil
					}
					if end {
						if _, err := s.RemoveMachine(ctx, m.PairingID); err != nil {
							return nil, err
						}
					}
					return answer(409, map[string]any{"error": federation.Refusal{Code: "conflict", Message: "a refusal"}}), nil
				})
				var err error
				var f task.Forward
				var ferr error
				if kind == callDelegate {
					_, err = svc.Delegate(ctx, Agent, delegateIn)
					f, ferr = s.KeyedForward(ctx, "o", "kd")
				} else {
					_, err = svc.Message(ctx, Agent, remoteTask, MessageRequest{Originator: "o", Key: "km", Text: "more"})
					f, ferr = s.FindForward(ctx, "o", "km", controlDigest(m, federation.Control{Kind: federation.ControlMessage, Text: "more"}), time.Minute)
				}
				if ferr != nil {
					t.Fatal(ferr)
				}
				n := log.unknowns()
				if end {
					if f.State != task.ForwardUnknown || f.Reason != task.EndedReason(m.Name) || err == nil || !strings.Contains(err.Error(), f.Reason) {
						t.Fatalf("end outcome: %+v %v", f, err)
					}
					if n != 1 {
						t.Fatalf("%d unknown lines, want 1", n)
					}
				} else {
					if f.State != task.ForwardRefused || err == nil || !strings.Contains(err.Error(), "a refusal") {
						t.Fatalf("refusal outcome: %+v %v", f, err)
					}
					if n != 0 {
						t.Fatalf("a refusal logged %d unknown lines", n)
					}
				}
			})
		}
	}
}
