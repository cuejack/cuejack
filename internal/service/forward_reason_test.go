package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// At the first send and at a settle: a 500's message, a 500's own code, a
// timeout's wrapped text, a cut body and a 4xx refusal.
func TestUnknownForwardReasonKeepsNoPeerText(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"message500", "code500", "timeout", "cut", "refusal400"} {
		t.Run(mode, func(t *testing.T) {
			svc, s, m, health := viewWorkerFixture(t, true)
			var log logBuffer
			svc.SetLog(&log)
			serveB(svc, func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case federation.HealthPath:
					return answer(200, health), nil
				case federation.ProvidersPath:
					return answer(200, federation.Providers{List: json.RawMessage(`{"profiles":[{"name":"fake","enabled":true,"available":true}],"providers":[]}`), Projects: []string{"/w"}}), nil
				}
				switch mode {
				case "timeout":
					return nil, fmt.Errorf("PRIVATE_SENTINEL: %w", context.DeadlineExceeded)
				case "cut":
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"PRIVATE_SENTINEL":`))}, nil
				case "refusal400":
					return answer(400, map[string]any{"error": federation.Refusal{Code: "invalid_argument", Message: "PRIVATE_SENTINEL"}}), nil
				case "code500":
					return answer(500, map[string]any{"error": federation.Refusal{Code: "private_sentinel", Message: "PRIVATE_SENTINEL"}}), nil
				}
				return answer(500, map[string]any{"error": federation.Refusal{Code: "unavailable", Message: "PRIVATE_SENTINEL"}}), nil
			})
			ctx := context.Background()
			_, callErr := svc.Delegate(ctx, Agent, delegateIn)
			f, err := s.KeyedForward(ctx, "o", "kd")
			if err != nil {
				t.Fatal(err)
			}
			if mode == "refusal400" {
				if f.State != task.ForwardRefused || !strings.Contains(f.Reason, "PRIVATE_SENTINEL") || callErr == nil || !strings.Contains(callErr.Error(), "PRIVATE_SENTINEL") {
					t.Fatalf("refusal lost: %+v %v", f, callErr)
				}
				return
			}
			if f.State != task.ForwardUnknown {
				t.Fatalf("state=%s error=%v", f.State, callErr)
			}
			log.mu.Lock()
			logged := log.b.String()
			log.mu.Unlock()
			if strings.Contains(strings.ToLower(f.Reason+logged), "private_sentinel") {
				t.Errorf("foreign text: reason=%q log=%q", f.Reason, logged)
			}
			g := svc.settle(ctx, f)
			if g.State != task.ForwardUnknown {
				t.Fatalf("settle state=%s", g.State)
			}
			if strings.Contains(strings.ToLower(g.Reason), "private_sentinel") {
				t.Errorf("settle foreign text: %q", g.Reason)
			}
			_ = m
		})
	}
}
