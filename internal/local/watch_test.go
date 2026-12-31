package local

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The watch route is a read on the agent socket: its query parameters are
// validated (detail is lines or full), and an unknown task is not found.
func TestWatchRoute(t *testing.T) {
	t.Parallel()
	h := handler(openStore(t), service.Agent)
	for path, want := range map[string]int{
		"/v1/watch?originator=o&task=task_x":                  http.StatusNotFound,
		"/v1/watch?originator=o&task=task_x&wait=soon":        http.StatusBadRequest,
		"/v1/watch?originator=o&task=task_x&limit=-1":         http.StatusBadRequest,
		"/v1/watch?originator=o&task=task_x&context=ctx_y":    http.StatusBadRequest,
		"/v1/watch?originator=o&task=task_x&cursor=w1.0.zzzz": http.StatusNotFound,
		"/v1/watch?originator=o&task=task_x&detail=full":      http.StatusNotFound,
		"/v1/watch?originator=o&task=task_x&detail=verbose":   http.StatusBadRequest,
	} {
		if w := serveHTTP(h, "GET", path, ""); w.Code != want || !strings.Contains(w.Body.String(), `"code"`) {
			t.Fatalf("%s = %d %s", path, w.Code, w.Body)
		}
	}
}

// Responses are encoded as the service measures watch pages
// (service.EncodeJSON, no HTML escaping), so a page's bound holds on the
// wire.
func TestResponsesEncodeAsMeasured(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	writeJSON(w, http.StatusOK, map[string]string{"text": "<&>"})
	if got := w.Body.String(); got != `{"text":"<&>"}`+"\n" {
		t.Fatalf("body = %q", got)
	}
}

func TestStoppedConversationRoute(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	if _, err := s.RegisterWaiter(t.Context(), "claude:stopped", "w", &task.AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: "stopped"}); err != nil {
		t.Fatal(err)
	}
	a, _ := s.AgentsOf(t.Context(), "claude:stopped")
	if _, err := s.ReleaseWaiter(t.Context(), "claude:stopped", "w"); err != nil {
		t.Fatal(err)
	}
	path := "/v1/agents/" + a[0].Handle + "/conversation"
	if w := serveHTTP(handler(s, service.Agent), "GET", path, ""); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := serveHTTP(handler(s, service.Owner), "GET", path, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Conversation not available yet.") {
		t.Fatal(w.Code, w.Body.String())
	}
}
