package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// Two streams of one originator open at once: the second replaces the
// first after the first registered and before its first read. The first
// is refused as replaced (PermissionDenied), not as cancelled, and the
// second keeps the route: a poll is refused beside it.
func TestRound2TwoStreams(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	st, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg, err := newRegistry()
	if err != nil {
		t.Fatal(err)
	}
	svc := New(st, host.Config{}, reg)
	req := EventsStreamRequest{Originator: "plain", FromNow: true, Heartbeat: time.Hour, Check: func(context.Context) error { return nil }}
	second := make(chan error, 1)
	registered := make(chan struct{})
	active := make(chan struct{}, 1)
	calls := 0
	svc.streamOpened = func() {
		calls++
		if calls != 1 {
			close(registered)
			return
		}
		// The first stream is registered: the second opens now, and the
		// first goes on only once the second replaced it.
		go func() {
			second <- svc.StreamEvents(ctx, Agent, req, func(context.Context, StreamItem) error {
				select {
				case active <- struct{}{}:
				default:
				}
				return nil
			})
		}()
		<-registered
	}
	err = svc.StreamEvents(ctx, Agent, req, func(context.Context, StreamItem) error {
		t.Error("the replaced stream sent an item")
		return nil
	})
	if CodeOf(err) != PermissionDenied || !strings.Contains(err.Error(), "replaced") {
		t.Fatalf("the replaced stream before active: %v", err)
	}
	<-active
	if _, err := svc.PollEvents(ctx, Agent, EventsPollRequest{Originator: "plain", Max: 4, FromNow: true}); CodeOf(err) != PermissionDenied {
		t.Fatalf("the newer stream lost its route: %v", err)
	}
	stop()
	<-second
}
