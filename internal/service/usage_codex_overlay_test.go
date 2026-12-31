package service

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
)

// With the real app-server reader, a push applied while it connects and
// initializes does not come back over the answer; a push after
// account/rateLimits/read was sent does.
func TestCodexPreparationIsNotInTheOverlay(t *testing.T) {
	t.Parallel()
	home, err := os.MkdirTemp("/tmp", "cj-usage-c1-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	path := codex.SocketPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	preparing, requested := make(chan struct{}, 1), make(chan struct{}, 1)
	initRelease, answerRelease := make(chan struct{}), make(chan struct{})
	var initOnce, answerOnce sync.Once
	releaseInit := func() { initOnce.Do(func() { close(initRelease) }) }
	releaseAnswer := func() { answerOnce.Do(func() { close(answerRelease) }) }
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			if wsjson.Read(r.Context(), c, &req) != nil {
				return
			}
			if req.Method == "initialized" {
				continue
			}
			var answer any = map[string]string{"userAgent": "synthetic"}
			switch req.Method {
			case "initialize":
				preparing <- struct{}{}
				<-initRelease
			case "account/rateLimits/read":
				requested <- struct{}{}
				<-answerRelease
				answer = map[string]any{"rateLimits": map[string]any{"limitId": "codex", "planType": "fresh",
					"primary": map[string]any{"usedPercent": 20, "windowDurationMins": 600}, "credits": map[string]any{"hasCredits": true, "balance": "fresh"}}}
			}
			if wsjson.Write(r.Context(), c, map[string]any{"id": req.ID, "result": answer}) != nil {
				return
			}
		}
	}))
	srv.Listener.Close()
	srv.Listener = listener
	srv.Start()
	defer srv.Close()
	defer releaseAnswer()
	defer releaseInit()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	base := time.Now()
	table := &usageTable{now: func() time.Time { return base }}
	k := usageKey{"codex", home}
	table.merge(k, harness.Usage{ObservedAt: base.Add(-time.Second), Plan: "before"})
	done, _ := table.start(k, false, 0, func(rctx context.Context) (harness.Usage, error) { return codex.Plugin{}.ReadUsage(rctx, home) })
	select {
	case <-preparing:
	case <-ctx.Done():
		t.Fatal("initialize not reached")
	}
	table.merge(k, harness.Usage{ObservedAt: time.Now(), Plan: "pre-request", Reached: "old-held", Credits: &harness.UsageCredits{Balance: "pre-request"},
		Windows: []harness.UsageWindow{{ID: "retired.primary", UsedPercent: 99}}})
	releaseInit()
	select {
	case <-requested:
	case <-ctx.Done():
		t.Fatal("the read was not sent")
	}
	table.merge(k, harness.Usage{ObservedAt: time.Now(), Windows: []harness.UsageWindow{{ID: "codex.primary", UsedPercent: 90}}})
	releaseAnswer()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the answer did not land")
	}
	v := table.view(k, time.Now(), UsageStale)
	if v.Plan != "fresh" || v.Reached != "" || v.Credits == nil || v.Credits.Balance != "fresh" || len(v.Windows) != 1 || v.Windows[0].UsedPercent != 90 {
		t.Fatalf("after the answer = %+v", v)
	}
}
