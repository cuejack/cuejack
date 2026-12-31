package table

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/task"
)

// hostLink is a connected player's link on the host: a writer goroutine
// sends what is queued; end sends a last message and closes the channel.
type hostLink struct {
	table, key string
	conn       *relay.Conn
	out        chan []byte
	done       chan struct{}
	once       sync.Once
	// closed closes once the last message and the close were sent, or failed:
	// the room's socket may close after that.
	closed chan struct{}
	// calls are the host's forwards to this player that wait for their
	// answers; places bounds the player's requests served at once.
	calls  calls
	places *places
}

// queuedHook, when set by a test, runs after enqueue put a message in the
// writer's queue: a serving goroutine descheduled there.
var queuedHook atomic.Pointer[func(frame)]

func (l *hostLink) write() {
	for {
		select {
		case <-l.done:
			return
		case msg := <-l.out:
			ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
			err := l.conn.Send(ctx, msg)
			cancel()
			if err != nil {
				l.end(nil, relay.CloseNormal)
				return
			}
		}
	}
}

// enqueue queues a message; a link whose queue is full is ended. It
// reports whether the message was queued.
func (l *hostLink) enqueue(f frame) bool {
	select {
	case <-l.done:
		return false
	case l.out <- encode(f):
		if h := queuedHook.Load(); h != nil {
			(*h)(f)
		}
		return true
	default:
		l.end(nil, relay.CloseLimit)
		return false
	}
}

// end ends the link once, sending final first when it is not nil. It
// never blocks its caller.
func (l *hostLink) end(final []byte, code relay.CloseCode) {
	l.once.Do(func() {
		close(l.done)
		l.calls.fail()
		go func() {
			defer close(l.closed)
			ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
			defer cancel()
			if final != nil {
				l.conn.Send(ctx, final)
			}
			l.conn.Close(ctx, code)
		}()
	})
}

func (l *hostLink) finish(f frame) { l.end(encode(f), relay.CloseNormal) }

// first answers a player's first message.
func (r *Runtime) first(ctx context.Context, conn *relay.Conn, peer string, f frame) {
	if r.firstHook != nil {
		r.firstHook(f.Op)
	}
	switch f.Op {
	case opPreview:
		t, err := r.store.CheckTableInvitation(ctx, secretHash(f.Secret), r.now)
		if err != nil {
			r.refuse(conn, err, reasonUnknownInvitation)
			return
		}
		in, err := r.info(ctx, t)
		if err != nil {
			conn.Close(context.Background(), relay.CloseNormal)
			return
		}
		r.answer(conn, frame{Op: opPreview, Info: in})
	case opJoin:
		if !task.DisplayNameValid(f.Name) {
			r.refuse(conn, task.ErrInvalid, "")
			return
		}
		t, err := r.store.AdmitTablePlayer(ctx, secretHash(f.Secret), peer, f.Name, r.now)
		if err != nil {
			r.refuse(conn, err, reasonUnknownInvitation)
			return
		}
		r.link(ctx, conn, t, peer)
	case opHello:
		t, err := r.store.TableMember(ctx, f.Table, peer, r.now)
		if err != nil {
			r.refuse(conn, err, reasonUnknownTable)
			return
		}
		r.link(ctx, conn, t, peer)
	case opLeave:
		if err := r.leave(ctx, f.Table, peer); err != nil {
			r.refuse(conn, err, reasonUnknownTable)
			return
		}
		r.answer(conn, frame{Op: opEnd, Table: f.Table, Reason: reasonLeft})
	default:
		conn.Close(context.Background(), relay.CloseProtocol)
	}
}

// answer sends one message and closes the channel.
func (r *Runtime) answer(conn *relay.Conn, f frame) {
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	conn.Send(ctx, encode(f))
	conn.Close(ctx, relay.CloseNormal)
}

// reasonOf is the wire reason of a ledger refusal; notFound names what a
// missing row is.
func (r *Runtime) reasonOf(err error, notFound string) string {
	switch {
	case errors.Is(err, task.ErrTableExpired):
		r.poke()
		return reasonTableExpired
	case errors.Is(err, task.ErrInvitationExpired):
		return reasonInvitationExpired
	case errors.Is(err, task.ErrKicked):
		return reasonRemoved
	case errors.Is(err, task.ErrNotAtTable):
		return reasonNotAtTable
	case errors.Is(err, task.ErrTableFull):
		return reasonFull
	case errors.Is(err, task.ErrNotFound):
		return notFound
	case errors.Is(err, task.ErrInvalid):
		return reasonInvalid
	}
	return ""
}

// refuse answers a refusal for a ledger error; another error closes the
// channel without one.
func (r *Runtime) refuse(conn *relay.Conn, err error, notFound string) {
	reason := r.reasonOf(err, notFound)
	if reason == "" {
		r.logf("admission: %v", err)
		conn.Close(context.Background(), relay.CloseNormal)
		return
	}
	r.answer(conn, frame{Op: opRefused, Reason: reason})
}

// leave takes a player out of a hosted table at its own request.
func (r *Runtime) leave(ctx context.Context, table, peer string) error {
	if _, err := r.store.Table(ctx, table); err != nil {
		return err
	}
	if err := r.store.RemoveTablePlayer(ctx, table, peer, false); err != nil {
		return err
	}
	r.dropSeats(table, peer)
	r.endLink(table, peer, reasonLeft)
	r.broadcast(ctx, table)
	return nil
}

// link serves an admitted player's link until it ends. Every message checks
// the table's end and the player's place at the table first.
func (r *Runtime) link(ctx context.Context, conn *relay.Conn, t task.Table, peer string) {
	l := &hostLink{table: t.ID, key: peer, conn: conn, out: make(chan []byte, 64), done: make(chan struct{}), closed: make(chan struct{}),
		places: newPlaces(maxInflight)}
	// The welcome is queued before the link is registered, so it is the
	// player's first answer: no roster of another link's broadcast comes
	// before it.
	in, err := r.info(ctx, t)
	if err != nil {
		conn.Close(context.Background(), relay.CloseNormal)
		return
	}
	for i := range in.Players {
		if in.Players[i].Key == peer {
			in.Players[i].Connected = true
		}
	}
	l.enqueue(frame{Op: opWelcome, Info: in})
	if dir, err := r.directory(ctx, t, false); err == nil {
		l.enqueue(frame{Op: opDirectory, Table: t.ID, Cards: cards(t.ID, dir)})
	}
	r.mu.Lock()
	if r.hosted[t.ID] == nil {
		r.hosted[t.ID] = map[string]*hostLink{}
	}
	old := r.hosted[t.ID][peer]
	r.hosted[t.ID][peer] = l
	r.mu.Unlock()
	if old != nil {
		old.finish(frame{Op: opEnd, Table: t.ID, Reason: reasonReplaced})
	}
	go l.write()
	defer func() {
		r.mu.Lock()
		if r.hosted[t.ID][peer] == l {
			delete(r.hosted[t.ID], peer)
		}
		r.mu.Unlock()
		l.end(nil, relay.CloseNormal)
		r.broadcast(context.Background(), t.ID)
		// The channel ends when this returns: its last message goes first.
		<-l.closed
	}()
	// A break-up or kick that ran since the admission did not see this
	// link; check again now that it is registered.
	if _, err := r.store.TableMember(ctx, t.ID, peer, r.now); err != nil {
		l.finish(frame{Op: opEnd, Table: t.ID, Reason: r.reasonOf(err, reasonUnknownTable)})
		return
	}
	r.broadcast(ctx, t.ID)
	for {
		rctx, cancel := context.WithTimeout(ctx, idleTimeout)
		f, err := recvFrame(rctx, conn)
		cancel()
		if err != nil {
			return
		}
		if _, err := r.store.TableMember(ctx, t.ID, peer, r.now); err != nil {
			l.finish(frame{Op: opEnd, Table: t.ID, Reason: r.reasonOf(err, reasonUnknownTable)})
			return
		}
		switch f.Op {
		case opPing:
			l.enqueue(frame{Op: opPong})
		case opSeats:
			seats, ok := readCards(f.Cards, task.MaxTableSeats)
			if !ok || f.Table != t.ID {
				l.end(nil, relay.CloseProtocol)
				return
			}
			for i := range seats {
				seats[i].Owner = peer
			}
			r.mu.Lock()
			if r.seats[t.ID] == nil {
				r.seats[t.ID] = map[string][]seat{}
			}
			changed := !sameSeats(r.seats[t.ID][peer], seats)
			r.seats[t.ID][peer] = seats
			r.mu.Unlock()
			if changed {
				r.broadcastDirectory(ctx, t.ID, false)
			}
		case opA2A:
			if f.RPC == nil || f.Table != t.ID {
				l.end(nil, relay.CloseProtocol)
				return
			}
			if f.RPC.Method == "" {
				l.calls.answer(f.RPC)
				continue
			}
			reply := func(m *rpc) { l.enqueue(frame{Op: opA2A, Table: t.ID, RPC: m}) }
			// The place is free before the reply is queued: the writer may
			// send it at once. Queuing never blocks; the writer's queue
			// bounds queued replies.
			_, done, ok := l.places.take()
			if !ok {
				reply(&rpc{JSONRPC: "2.0", ID: f.RPC.ID, Error: sendRefusal(sendBusy)})
				continue
			}
			r.wg.Add(1)
			go func(m *rpc) {
				defer r.wg.Done()
				defer done()
				rctx, cancel := context.WithTimeout(ctx, callWait)
				defer cancel()
				r.serveRequest(rctx, t, peer, m, func(out *rpc) { done(); reply(out) })
			}(f.RPC)
		case opLeave:
			if err := r.store.RemoveTablePlayer(ctx, t.ID, peer, false); err != nil && !errors.Is(err, task.ErrNotAtTable) {
				return
			}
			r.dropSeats(t.ID, peer)
			l.finish(frame{Op: opEnd, Table: t.ID, Reason: reasonLeft})
			return
		default:
			l.end(nil, relay.CloseProtocol)
			return
		}
	}
}

// endLink ends a player's link with reason.
func (r *Runtime) endLink(table, key, reason string) {
	r.mu.Lock()
	l := r.hosted[table][key]
	delete(r.hosted[table], key)
	r.mu.Unlock()
	if l != nil {
		l.finish(frame{Op: opEnd, Table: table, Reason: reason})
	}
}

// info is a hosted table as its players see it: names, keys and who is
// connected now.
func (r *Runtime) info(ctx context.Context, t task.Table) (*info, error) {
	players, err := r.store.TablePlayers(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	in := &info{ID: t.ID, Name: t.Name, ExpiresAt: t.ExpiresAt, Host: member{Name: t.HostName, Key: t.HostKey, Connected: true}, Players: []member{}}
	r.mu.Lock()
	for _, p := range players {
		in.Players = append(in.Players, member{Name: p.Name, Key: p.Key, Connected: r.hosted[t.ID][p.Key] != nil})
	}
	r.mu.Unlock()
	return in, nil
}

// broadcast sends a hosted table's roster to its connected players.
func (r *Runtime) broadcast(ctx context.Context, id string) {
	t, err := r.store.Table(ctx, id)
	if err != nil || t.Role != "host" {
		return
	}
	in, err := r.info(ctx, t)
	if err != nil {
		return
	}
	r.mu.Lock()
	links := make([]*hostLink, 0, len(r.hosted[id]))
	for _, l := range r.hosted[id] {
		links = append(links, l)
	}
	r.mu.Unlock()
	for _, l := range links {
		l.enqueue(frame{Op: opRoster, Info: in})
	}
	r.broadcastDirectory(ctx, id, true)
}

// dropSeats forgets the seats of a player that left or was kicked.
func (r *Runtime) dropSeats(table, key string) {
	r.mu.Lock()
	delete(r.seats[table], key)
	r.mu.Unlock()
}
