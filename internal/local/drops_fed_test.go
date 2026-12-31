package local

import (
	"context"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// It drops every socket: the room's host socket and the players'.
func TestFederationDropAndReconnect(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newExecRun(t)
	ag := r.a.agent()

	// The delegate reaches B, then every socket drops before its answer.
	r.a.faults.setOn("hold-after", federation.DelegatePath)
	errc := make(chan error, 1)
	go func() {
		_, err := ag.Delegate(ctx, r.request("k1", "fake:report please"))
		errc <- err
	}()
	<-r.a.faults.held
	dropRelay(t)
	r.a.faults.release()
	wantCode(t, <-errc, service.Unavailable, "may have reached machine b")
	if n := len(r.b.tasks()); n != 1 {
		t.Fatalf("%d tasks on b after the drop", n)
	}
	r.a.faults.setOn("", "")
	var tk service.Task
	eventually(t, "the repeat settles on a new channel", func() bool {
		got, err := ag.Delegate(ctx, r.request("k1", "fake:report please"))
		tk = got
		return err == nil
	})
	if b := r.b.tasks(); len(b) != 1 || tk.ID != b[0].ID || tk.Machine != "b" {
		t.Fatalf("after the repeat: %+v, b has %+v", tk, b)
	}

	// A result notice is imported; its ack is lost in a drop. The ack
	// is held before the task that causes it is delegated, so the ack of
	// the first result may already have gone.
	r.a.faults.setOn("hold-before", federation.AckPath)
	held := r.a.faults.held
	t2, err := ag.Delegate(ctx, r.request("k2", "fake:report two"))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-held:
	case <-time.After(testenv.Scale(30 * time.Second)):
		t.Fatal("no ack reached the transport")
	}
	dropRelay(t)
	r.a.faults.release()
	r.a.faults.setOn("", "")
	r.settled(t, 2)
	if n := r.a.pending("o1"); len(n) != 2 || n[0].TaskID != tk.ID || n[1].TaskID != t2.ID ||
		n[0].Kind != task.NoticeResult || n[1].Kind != task.NoticeResult {
		t.Fatalf("notices after the lost ack: %+v", n)
	}

	// After a third drop the loops go on: a new delegate runs once and
	// its result arrives.
	dropRelay(t)
	var t3 service.Task
	eventually(t, "a delegate after the drop", func() bool {
		got, err := ag.Delegate(ctx, r.request("k3", "fake:report again"))
		t3 = got
		return err == nil
	})
	r.settled(t, 3)
	if n := r.a.pending("o1"); len(n) != 3 || n[2].TaskID != t3.ID || len(r.b.tasks()) != 3 {
		t.Fatalf("after the last drop: %+v, %d tasks on b", n, len(r.b.tasks()))
	}
}

func TestFederationChannelRecord(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newExecRun(t)
	if _, err := r.a.agent().Delegate(ctx, r.request("k1", "fake:report please")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.a.agent().Runtime(ctx); err == nil {
		t.Fatal("the agent socket read the runtime")
	}
	record := func() service.ChannelHealth {
		t.Helper()
		rt, err := r.a.owner().Runtime(ctx)
		if err != nil || len(rt.Machines) != 1 {
			t.Fatalf("runtime = %+v %v", rt.Machines, err)
		}
		return rt.Machines[0]
	}
	m := record()
	if m.Name != "b" || m.Route != "relay" || m.Connected.IsZero() || !m.Ended.IsZero() || m.Connects < 1 || m.Calls < 1 {
		t.Fatalf("after a delegate: %+v", m)
	}
	first := m.Connects
	dropRelay(t)
	// The loops may dial again before a read sees the end.
	eventually(t, "the end or a new channel", func() bool { m := record(); return !m.Ended.IsZero() || m.Connects > first })
	eventually(t, "a call after the drop", func() bool {
		_, err := r.a.agent().Delegate(ctx, r.request("k2", "fake:report two"))
		return err == nil
	})
	if m := record(); m.Connects <= first || !m.Ended.IsZero() {
		t.Fatalf("after the reconnect: %+v", m)
	}
}
