package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// join makes a generic joined handle on connection.
func join(t *testing.T, svc *Service, connection string) Joined {
	t.Helper()
	j, err := svc.Join(context.Background(), Agent, JoinRequest{Client: "tool", Surface: SurfaceGeneric, Connection: connection})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// The binding a call was checked under holds inside the operation itself:
// a send that passed the MCP check and commits after its handle left is
// refused and stores nothing, and a notices long poll on a connection that
// lost the handle to a reconnect stops at its next re-read with conflict,
// never returning what arrived for the new connection.
func TestJoinedBindingHoldsInsideTheOperation(t *testing.T) {
	t.Parallel()
	svc, _ := openRoster(t)
	ctx := context.Background()
	from, to, other := join(t, svc, "c1"), join(t, svc, "c1"), join(t, svc, "c3")

	// send: checked while bound, then the handle left before the commit.
	fenced := WithJoined(ctx, BindRequest{Handle: from.Handle, Connection: "c1"})
	if _, err := svc.Leave(ctx, Agent, BindRequest{Handle: from.Handle, Connection: "c1"}); err != nil {
		t.Fatal(err)
	}
	_, err := svc.Send(fenced, Agent, SendRequest{Originator: from.Originator, To: to.Handle, Text: "late"})
	if CodeOf(err) != Conflict || !strings.Contains(err.Error(), "left") {
		t.Fatal(err)
	}
	if n, err := svc.Notices(WithJoined(ctx, BindRequest{Handle: to.Handle, Connection: "c1"}), Agent, NoticesRequest{Originator: to.Originator}); err != nil ||
		len(n.Notices) != 0 {
		t.Fatal("a send committed after leave", n, err)
	}

	// notices: a long poll waits on c1, the handle moves to c2, a message
	// arrives. The old poll must not return it.
	type result struct {
		n   Notices
		err error
	}
	polled := make(chan result, 1)
	go func() {
		n, err := svc.Notices(WithJoined(ctx, BindRequest{Handle: to.Handle, Connection: "c1"}), Agent,
			NoticesRequest{Originator: to.Originator, Wait: 10 * time.Second})
		polled <- result{n, err}
	}()
	time.Sleep(300 * time.Millisecond)
	if _, err := svc.Join(ctx, Agent, JoinRequest{Client: "tool", Connection: "c2", Handle: to.Handle}); err != nil {
		t.Fatal(err)
	}
	sent, err := svc.Send(WithJoined(ctx, BindRequest{Handle: other.Handle, Connection: "c3"}), Agent,
		SendRequest{Originator: other.Originator, To: to.Handle, Text: "for the new connection"})
	if err != nil {
		t.Fatal(err)
	}
	r := <-polled
	if CodeOf(r.err) != Conflict || !strings.Contains(r.err.Error(), "another MCP connection") || len(r.n.Notices) != 0 {
		t.Fatal("the old connection's poll read past the rebind", r.n, r.err)
	}
	n, err := svc.Notices(WithJoined(ctx, BindRequest{Handle: to.Handle, Connection: "c2"}), Agent, NoticesRequest{Originator: to.Originator})
	if err != nil || len(n.Notices) != 1 || n.Notices[0].Message.MessageID != sent.MessageID {
		t.Fatal(n, err)
	}
	if m, err := svc.store.PeerMessageByID(ctx, sent.MessageID); err != nil || m.State != task.MessageDelivered {
		t.Fatal(m, err)
	}
}
