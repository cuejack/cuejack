package local

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/usagetest"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/usagespool"
)

func TestUsageRouteTakesNoTokens(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	reg, err := harness.NewRegistry(usagetest.Synthetic{PluginName: "pulled", PluginKind: harness.Pull})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RegisterSessionWaiter(context.Background(), "pulled:s1", "w1", &task.AgentRegistration{Harness: "pulled", Surface: "cli", NativeKey: "s1"}); err != nil {
		t.Fatal(err)
	}
	h := newHandler(service.New(s, host.ProfilesConfig(plugins, nil), reg), service.Agent, Environment{}, nil, nil)
	body := `{"originator":"pulled:s1","waiter":"w1","tokens":{"session":"pulled:s1","integration":"t","harnessVersion":"1","projection":"synthetic.1","items":[]}}`
	if w := serveHTTP(h, "POST", "/v1/agents/usage", body); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "unknown field") {
		t.Fatalf("a tokens part: %d %s", w.Code, w.Body)
	}
	if _, _, err := s.UsageSeriesOf(context.Background(), "pulled:s1"); err != task.ErrNotFound {
		t.Fatalf("the route recorded token items: %v", err)
	}
}

func TestDaemonDrainsTheSpool(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cuejack-spool-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshLedger(t, dir)
	spool := usagespool.Dir(dir)
	if err := os.MkdirAll(spool, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spool, usagespool.LostAny), nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := testenv.NewReady()
	go func() {
		done <- ServeWithOptions(ctx, dir, ready, Options{Config: host.ProfilesConfig(plugins, []host.Profile{fakeProfile})})
	}()
	ready.Wait(t, done)
	defer func() { stop(); <-done }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Lstat(filepath.Join(spool, usagespool.LostAny)); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the daemon did not drain the spool at its start")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
