package task

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"
)

// peer registers a Claude session with a waiter and returns its handle.
func (f *fixture) peer(session string) string {
	f.t.Helper()
	a := &AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: session, Cwd: "/w", Repository: "/w"}
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:"+session, "wtr_"+session, a); err != nil {
		f.t.Fatal(err)
	}
	list, err := f.s.AgentsOf(f.ctx, "claude:"+session)
	if err != nil || len(list) != 1 {
		f.t.Fatal(list, err)
	}
	return list[0].Handle
}

// try sends with "to" written as the recipient's handle unless given.
func (f *fixture) try(in SendIn) (PeerMessage, bool, error) {
	if in.To == "" {
		in.To = in.Recipient
	}
	return f.s.Send(f.ctx, in)
}

func (f *fixture) send(in SendIn) (PeerMessage, bool) {
	f.t.Helper()
	m, dedup, err := f.try(in)
	if err != nil {
		f.t.Fatalf("send %+v: %v", in, err)
	}
	return m, dedup
}

func (f *fixture) hops(thread string) int64 {
	var n int64
	if err := f.s.db.QueryRow(`SELECT hops FROM threads WHERE id=?`, thread).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// A send persists the message and its notice to the recipient before it
// returns. A repeat by key or, without a key, within the window returns the
// original and counts no hop; the same key with other content conflicts.
func TestSendIsIdempotent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := f.peer("sa"), f.peer("sb")
	body := "line one\nline two\n\n\tindented \"quoted\" <tag> & done"
	m, dedup := f.send(SendIn{Sender: a, Recipient: b, Key: "k1", Body: body})
	if dedup || m.State != MessageQueued || m.Hop != 1 || m.From != a || m.To != b || m.Body != body || !strings.HasPrefix(m.Thread, "thr_") {
		t.Fatal(m, dedup)
	}
	again, dedup := f.send(SendIn{Sender: a, Recipient: b, Key: "k1", Body: body})
	if again.ID != m.ID || !dedup || f.hops(m.Thread) != 1 {
		t.Fatal(again, f.hops(m.Thread))
	}
	_, _, err := f.try(SendIn{Sender: a, Recipient: b, Key: "k1", Body: "other"})
	must(t, err, ErrConflict)

	// Keyless: the whole request is compared within the window.
	first, _ := f.send(SendIn{Sender: a, Recipient: b, Key: "fresh-1", Recent: time.Minute, Body: "hello"})
	repeat, dedup := f.send(SendIn{Sender: a, Recipient: b, Key: "fresh-2", Recent: time.Minute, Body: "hello"})
	if !dedup || repeat.ID != first.ID || repeat.Key != "fresh-1" || f.hops(first.Thread) != 1 {
		t.Fatal(repeat, dedup, f.hops(first.Thread))
	}
	reply, _ := f.send(SendIn{Sender: a, Recipient: b, Key: "fresh-3", Recent: time.Minute, Body: "hello", ReplyTo: m.ID})
	if reply.ID == first.ID || reply.Thread != m.Thread || reply.Hop != 2 {
		t.Fatal("a different replyTo is a different request", reply)
	}
	if again, dedup := f.send(SendIn{Sender: a, Recipient: b, Key: "fresh-4", Recent: time.Minute, Body: "hello", ReplyTo: m.ID}); !dedup || again.ID != reply.ID || f.hops(m.Thread) != 2 {
		t.Fatal(again, dedup, f.hops(m.Thread))
	}

	// A transport's read (a pull waiter's poll) does not confirm it.
	if _, err := f.s.Notices(f.ctx, "claude:sb", nil); err != nil {
		t.Fatal(err)
	}
	if cur, _ := f.s.PeerMessageByID(f.ctx, m.ID); cur.State != MessageQueued {
		t.Fatal(cur.State)
	}
	// The recipient reads it in full under its own originator, with no task.
	got, err := f.s.ReadNotices(f.ctx, "claude:sb", nil, ReadOptions{Delivered: true})
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	n := got[0]
	if n.Kind != NoticeMessage || n.TaskID != "" || n.Payload() != PayloadMessage || n.ContextID != m.Thread || n.Message.Body != body ||
		n.Message.From != a || n.Message.ID != m.ID {
		t.Fatalf("%+v %+v", n, n.Message)
	}
	if cur, _ := f.s.PeerMessageByID(f.ctx, m.ID); cur.State != MessageDelivered {
		t.Fatal(cur.State)
	}
	if err := f.s.Ack(f.ctx, "claude:sb", Refs([]string{n.ID})); err != nil {
		t.Fatal(err)
	}
	if cur, _ := f.s.PeerMessageByID(f.ctx, m.ID); cur.State != MessageAcked {
		t.Fatal(cur.State)
	}
	if mine, _ := f.s.Notices(f.ctx, "claude:sa", nil); len(mine) != 0 {
		t.Fatal("the sender has no notice", mine)
	}
}

// A send is refused for an executor, a gone recipient, oneself, a reply to
// a message the sender is not part of, a full queue and a thread at its hop
// limit; the owner's reset lets the thread go on.
func TestSendRefusals(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b, c := f.peer("sa"), f.peer("sb"), f.peer("sc")
	tk := f.delegate("k", "work")
	exec, _, err := f.s.Agents(f.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	var executor string
	for _, x := range exec {
		if x.Kind == KindExecutor && x.NativeKey == tk.ContextID {
			executor = x.Handle
		}
	}
	_, _, err = f.try(SendIn{Sender: a, Recipient: executor, Key: "e", Body: "x"})
	must(t, err, ErrNotTarget)
	_, _, err = f.try(SendIn{Sender: a, Recipient: a, Key: "s", Body: "x"})
	must(t, err, ErrSelf)
	_, _, err = f.try(SendIn{Sender: a, Recipient: "nobody-000000", Key: "n", Body: "x"})
	must(t, err, ErrNotFound)
	for _, bad := range []string{"", "   ", strings.Repeat("x", MaxMessageBody+1), "bell\a", "\xff"} {
		_, _, err = f.try(SendIn{Sender: a, Recipient: b, Key: "bad", Body: bad})
		must(t, err, ErrInvalid)
	}
	if _, _, err := f.try(SendIn{Sender: a, Recipient: b, Key: "max", Body: strings.Repeat("é", MaxMessageBody/2)}); err != nil {
		t.Fatal("a body of exactly 16 KiB is accepted", err)
	}
	m, _ := f.send(SendIn{Sender: a, Recipient: b, Key: "m", Body: "between a and b"})
	_, _, err = f.try(SendIn{Sender: c, Recipient: a, Key: "r", Body: "x", ReplyTo: m.ID})
	must(t, err, ErrUnknownReply)

	// Full queue: 100 unacknowledged messages to c; acknowledging one frees a slot.
	for i := range MaxQueued {
		f.send(SendIn{Sender: a, Recipient: c, Key: fmt.Sprint("q", i), Body: fmt.Sprint("message ", i)})
	}
	_, _, err = f.try(SendIn{Sender: b, Recipient: c, Key: "over", Body: "one more"})
	must(t, err, ErrQueueFull)
	got, _ := f.s.Notices(f.ctx, "claude:sc", nil)
	if err := f.s.Ack(f.ctx, "claude:sc", Refs([]string{got[0].ID})); err != nil {
		t.Fatal(err)
	}
	f.send(SendIn{Sender: b, Recipient: c, Key: "over", Body: "one more"})

	// No hop limit.
	last := m
	for last.Hop < 60 {
		from, to := a, b
		if last.From == a {
			from, to = b, a
		}
		next, _ := f.send(SendIn{Sender: from, Recipient: to, Key: fmt.Sprint("hop", last.Hop), Body: "next", ReplyTo: last.ID})
		if next.Hop != last.Hop+1 || next.Thread != m.Thread {
			t.Fatal(next)
		}
		last = next
	}
	if f.hops(m.Thread) != 60 {
		t.Fatal(f.hops(m.Thread))
	}
	// A repeat of a sent message returns it and counts no hop.
	if again, _ := f.send(SendIn{Sender: last.From, Recipient: last.To, Key: fmt.Sprint("hop", last.Hop-1), Body: "next", ReplyTo: last.ReplyTo}); again.ID != last.ID || f.hops(m.Thread) != 60 {
		t.Fatal(again)
	}

	// A gone recipient is refused at send time.
	if _, err := f.s.ReleaseWaiter(f.ctx, "claude:sb", "wtr_sb"); err != nil {
		t.Fatal(err)
	}
	_, _, err = f.try(SendIn{Sender: a, Recipient: b, Key: "gone", Body: "x"})
	must(t, err, ErrRecipientEnded)
}

// When a recipient ends (its session released its waiter, as at /clear or
// exit) before it acknowledged a message, the message becomes
// undeliverable, its notice is retired and the sender is told once. The
// session's new id after /clear gets a new handle and none of the old
// handle's messages.
func TestUndeliverableAfterGone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := f.peer("sa"), f.peer("sb")
	queued, _ := f.send(SendIn{Sender: a, Recipient: b, Key: "1", Body: "first"})
	read, _ := f.send(SendIn{Sender: a, Recipient: b, Key: "2", Body: "second"})
	acked, _ := f.send(SendIn{Sender: a, Recipient: b, Key: "3", Body: "third"})
	got, _ := f.s.Notices(f.ctx, "claude:sb", nil)
	if err := f.s.Ack(f.ctx, "claude:sb", Refs([]string{got[2].ID})); err != nil {
		t.Fatal(err)
	}
	// /clear: the old id is released, the new id registers.
	if _, err := f.s.ReleaseWaiter(f.ctx, "claude:sb", "wtr_sb"); err != nil {
		t.Fatal(err)
	}
	fresh := f.peer("sb2")
	if fresh == b {
		t.Fatal("a new session id gets a new handle")
	}
	for id, want := range map[string]string{queued.ID: MessageUndeliverable, read.ID: MessageUndeliverable, acked.ID: MessageAcked} {
		if m, _ := f.s.PeerMessageByID(f.ctx, id); m.State != want || m.To != b {
			t.Fatal(id, m.State, m.To)
		}
	}
	if n, _ := f.s.Notices(f.ctx, "claude:sb2", nil); len(n) != 0 {
		t.Fatal("the new handle inherits nothing", n)
	}
	if n, _ := f.s.Notices(f.ctx, "claude:sb", nil); len(n) != 0 {
		t.Fatal("the recipient's notices are retired", n)
	}
	told, _ := f.s.Notices(f.ctx, "claude:sa", nil)
	if len(told) != 2 || told[0].Kind != NoticeUndeliverable || told[0].Message.ID != queued.ID || told[1].Message.ID != read.ID ||
		told[0].Message.To != b {
		t.Fatal(kinds(told), told)
	}
	// A second release (or a resume and release) tells nothing again.
	f.peer("sb")
	if _, err := f.s.ReleaseWaiter(f.ctx, "claude:sb", "wtr_sb"); err != nil {
		t.Fatal(err)
	}
	if again, _ := f.s.Notices(f.ctx, "claude:sa", nil); len(again) != 2 {
		t.Fatal(kinds(again))
	}
}

func TestReadMessageStaysDeliveredAtTheEnd(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := f.peer("sa"), f.peer("sb")
	read, _ := f.send(SendIn{Sender: a, Recipient: b, Key: "1", Body: "read"})
	if got, err := f.s.ReadNotices(f.ctx, "claude:sb", nil, ReadOptions{Delivered: true}); err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	unread, _ := f.send(SendIn{Sender: a, Recipient: b, Key: "2", Body: "never read"})
	if _, err := f.s.ReleaseWaiter(f.ctx, "claude:sb", "wtr_sb"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{read.ID: MessageDelivered, unread.ID: MessageUndeliverable} {
		if m, _ := f.s.PeerMessageByID(f.ctx, id); m.State != want {
			t.Fatalf("%s: %s, want %s", id, m.State, want)
		}
	}
	told, _ := f.s.Notices(f.ctx, "claude:sa", nil)
	if len(told) != 1 || told[0].Kind != NoticeUndeliverable || told[0].Message.ID != unread.ID {
		t.Fatalf("the sender was told %v", told)
	}
	if n, _ := f.s.Notices(f.ctx, "claude:sb", nil); len(n) != 0 {
		t.Fatal("the recipient's notices are retired", n)
	}
}

// A push digest carries task and message notices in order, cut by its fit;
// its receipt acknowledges them, with no task event needed for a message.
func TestDigestCarriesMessagesAtIdle(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a, b := f.peer("sa"), f.peer("sb")
	tk := f.delegate("k", "work")
	if _, err := f.s.write(`UPDATE tasks SET originator='claude:sb' WHERE id=?`, tk.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.write(`INSERT INTO notices(id,originator,kind,fact,task_id,created_at) VALUES('ntc_t','claude:sb','canceled','fact-1',?,?)`, tk.ID, now()); err != nil {
		t.Fatal(err)
	}
	m1, _ := f.send(SendIn{Sender: a, Recipient: b, Key: "1", Body: "one"})
	m2, _ := f.send(SendIn{Sender: a, Recipient: b, Key: "2", Body: "two"})
	one := DigestOptions{Fit: func([]Notice) int { return 1 }}
	first, err := f.s.BeginDigest(f.ctx, "claude:sb", "claude", one)
	if err != nil || first == nil || len(first.Notices) != 1 || first.Notices[0].TaskID != tk.ID {
		t.Fatal(first, err)
	}
	idle, err := f.s.BeginDigest(f.ctx, "claude:sb", "claude", DigestOptions{Fit: func([]Notice) int { return 1 }})
	if err != nil || idle == nil || len(idle.Notices) != 1 || idle.Notices[0].Message.ID != m1.ID || idle.Notices[0].Message.FromContext != "" {
		t.Fatal(idle, err)
	}
	if m, _ := f.s.PeerMessageByID(f.ctx, m1.ID); m.State != MessageQueued {
		t.Fatal("a send intent is not delivery", m.State)
	}
	if acked, _, err := f.s.DeliverDigest(f.ctx, "claude:sb", idle.ID, ""); err != nil || acked != 1 {
		t.Fatal(acked, err)
	}
	if m, _ := f.s.PeerMessageByID(f.ctx, m1.ID); m.State != MessageAcked {
		t.Fatal(m.State)
	}
	rest, err := f.s.BeginDigest(f.ctx, "claude:sb", "claude", DigestOptions{})
	if err != nil || rest == nil || len(rest.Notices) != 1 || rest.Notices[0].Message.ID != m2.ID {
		t.Fatal(rest, err)
	}
	if err := f.s.ReleaseDigest(f.ctx, rest.ID, rest.Sequence); err != nil {
		t.Fatal(err)
	}
	if m, _ := f.s.PeerMessageByID(f.ctx, m2.ID); m.State != MessageQueued {
		t.Fatal("a refused digest leaves the message queued", m.State)
	}
	again, err := f.s.BeginDigest(f.ctx, "claude:sb", "claude", DigestOptions{})
	if err != nil || again == nil || again.Notices[0].Message.ID != m2.ID {
		t.Fatal(again, err)
	}
	if _, err := f.s.OwnerReleaseDigest(f.ctx, again.ID, "never shown"); err != nil {
		t.Fatal(err)
	}
}

// Two entries of one session are one participant: of a message, of a table
// message and of a peer task. A joined handle, another session and another
// machine's copy are not.
func TestParticipantIsTheSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	cli, b, c := f.peer("a"), f.peer("b"), f.peer("c")
	entry, err := f.s.RegisterAgent(f.ctx, AgentRegistration{Harness: "claude", Surface: "desktop", NativeKey: "a"})
	if err != nil {
		t.Fatal(err)
	}
	desktop := entry.Handle
	j, _, err := f.s.JoinAgent(f.ctx, JoinIn{Client: "desk", Surface: "app", Connection: "con_1", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := f.send(SendIn{Sender: b, Recipient: desktop, Key: "m1", Body: "to the desktop entry"})
	sent, _ := f.send(SendIn{Sender: desktop, Recipient: b, Key: "m2", Body: "from the desktop entry"})
	for i, m := range []PeerMessage{got, sent} {
		key := fmt.Sprint("r", i)
		if r, _ := f.send(SendIn{Sender: cli, Recipient: b, Key: key, Body: "x", ReplyTo: m.ID}); r.Thread != m.Thread || r.From != cli {
			t.Fatalf("reply = %+v, want thread %s from %s", r, m.Thread, cli)
		}
		for _, other := range []string{c, j.Handle} {
			_, _, err := f.try(SendIn{Sender: other, Recipient: b, Key: key, Body: "x", ReplyTo: m.ID})
			must(t, err, ErrUnknownReply)
		}
	}
	_, _, err = f.try(SendIn{Sender: cli, Recipient: desktop, Key: "self", Body: "x"})
	must(t, err, ErrSelf)
	// The other machine knows the participant by its handle.
	err = f.s.inTx(f.ctx, func(tx *sql.Tx) error {
		_, _, err := sendLocked(f.ctx, tx, SendIn{Sender: cli, To: "x@mini", Recipient: "x@mini", Key: "far", Body: "x", ReplyTo: got.ID,
			Delivery: DeliveryQueue, Mode: DeliveryQueue, Remote: &RemoteParty{Dir: RemoteTo, Machine: "mini", Handle: "x@mini"}})
		return err
	})
	must(t, err, ErrUnknownReply)

	// A peer task assigned to one entry is the session's work.
	tk, _, err := f.s.Delegate(f.ctx, Delegate{Originator: "claude:b", Key: "t", Brief: "work", To: cli, Assignee: cli})
	if err != nil {
		t.Fatal(err)
	}
	open, err := f.s.StatusWaitingWork(f.ctx, []string{cli, desktop, c})
	if err != nil || open[cli].Tasks != 1 || open[desktop].Tasks != 1 || open[c].Tasks != 0 {
		t.Fatal(open, err)
	}
	for _, h := range []string{cli, desktop} {
		a, err := f.s.AgentByHandle(f.ctx, h)
		if err != nil {
			t.Fatal(err)
		}
		if list, err := f.s.AgentTasks(f.ctx, a); err != nil || len(list) != 1 || list[0].ID != tk.ID {
			t.Fatalf("tasks of %s = %+v %v", h, list, err)
		}
	}
}
