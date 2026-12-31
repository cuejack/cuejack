package table

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/task"
)

// ownerWait bounds a preview, join or leave, inside the owner socket's
// 10 s answer bound.
const ownerWait = 8 * time.Second

// Reconnect backoff of a player's link.
const (
	baseDelay    = time.Second
	maxDelay     = 60 * time.Second
	healthyAfter = 60 * time.Second
)

// gone reports whether a host's authenticated reason ends this
// player's place at the table, so its copy is deleted.
func gone(reason string) bool {
	switch reason {
	case reasonTableExpired, reasonUnknownTable, reasonNotAtTable, reasonClosed, reasonKicked, reasonRemoved, reasonLeft:
		return true
	}
	return false
}

// playerLink keeps one connection to a joined table's host open while
// the daemon runs, reconnecting with backoff.
type playerLink struct {
	r      *Runtime
	table  task.Table
	cancel context.CancelFunc
	done   chan struct{}

	mu        sync.Mutex
	connected bool
	since     time.Time
	lastErr   string
	info      *info
	// conn is the open channel while connected; dir the last directory the
	// host sent; calls the sends waiting for the host's answers; places
	// bounds the host's requests served at once.
	conn   *relay.Conn
	dir    []seat
	calls  calls
	places *places
}

// stop ends the link and waits for it.
func (l *playerLink) stop() {
	l.cancel()
	<-l.done
}

func (l *playerLink) set(connected bool, err error, in *info) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if connected != l.connected {
		l.connected, l.since = connected, l.r.now()
	}
	if err != nil {
		l.lastErr = err.Error()
	} else if connected {
		l.lastErr = ""
	}
	if in != nil {
		l.info = in
	}
}

// startLink starts the link of a joined table, replacing any running
// one; first is the join's open channel and its welcome, or nil.
func (r *Runtime) startLink(t task.Table, first *relay.Conn, welcome *info) {
	ctx, cancel := context.WithCancel(r.life)
	l := &playerLink{r: r, table: t, cancel: cancel, done: make(chan struct{}), places: newPlaces(maxInflight)}
	if first != nil {
		l.set(true, nil, welcome)
	}
	r.mu.Lock()
	old := r.joined[t.ID]
	r.joined[t.ID] = l
	r.mu.Unlock()
	if old != nil {
		old.stop()
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer close(l.done)
		l.run(ctx, first)
	}()
}

// endedError is the host's end of a link.
type endedError struct{ reason string }

func (e *endedError) Error() string { return describe(e.reason) }

func (l *playerLink) run(ctx context.Context, conn *relay.Conn) {
	t := l.table
	failures := 0
	for {
		var err error
		if conn == nil {
			var answer frame
			conn, answer, err = l.r.exchange(ctx, t.Address, t.HostKey, frame{Op: opHello, Table: t.ID})
			if err == nil && (answer.Op != opWelcome || !answer.Info.valid() || answer.Info.ID != t.ID) {
				conn.Close(context.Background(), relay.CloseProtocol)
				conn, err = nil, errProtocol
			}
			if err == nil {
				// The contact is recorded before the link counts as
				// connected, so an idle sweep sees one or the other.
				l.r.touch(t.ID)
				l.set(true, nil, answer.Info)
			}
		}
		var refused *RefusedError
		if errors.As(err, &refused) && gone(refused.Reason) {
			l.r.forget(t.ID, refused.Reason)
			return
		}
		if err == nil {
			started := l.r.now()
			err = l.serve(ctx, conn)
			conn = nil
			var ended *endedError
			if errors.As(err, &ended) && gone(ended.reason) {
				l.set(false, err, nil)
				l.r.forget(t.ID, ended.reason)
				return
			}
			if l.r.now().Sub(started) >= healthyAfter {
				failures = 0
			}
		}
		l.set(false, err, nil)
		if ctx.Err() != nil {
			return
		}
		failures++
		select {
		case <-ctx.Done():
			return
		case <-time.After(connector.RoomBackoff(failures)):
		}
	}
}

// serve reads the host's messages and pings it until the channel ends.
func (l *playerLink) serve(ctx context.Context, conn *relay.Conn) error {
	pctx, cancel := context.WithCancel(ctx)
	l.mu.Lock()
	l.conn = conn
	l.mu.Unlock()
	defer func() {
		cancel()
		l.mu.Lock()
		l.conn = nil
		l.mu.Unlock()
		l.calls.fail()
		cctx, c := context.WithTimeout(context.Background(), sendTimeout)
		conn.Close(cctx, relay.CloseNormal)
		c()
	}()
	l.sendSeats(pctx)
	go func() {
		tick := time.NewTicker(pingEvery)
		defer tick.Stop()
		for {
			select {
			case <-pctx.Done():
				return
			case <-tick.C:
				sctx, c := context.WithTimeout(pctx, sendTimeout)
				err := conn.Send(sctx, encode(frame{Op: opPing}))
				c()
				if err != nil {
					return
				}
			}
		}
	}()
	for {
		rctx, c := context.WithTimeout(ctx, idleTimeout)
		f, err := recvFrame(rctx, conn)
		c()
		if err != nil {
			return err
		}
		switch f.Op {
		case opRoster:
			if f.Info.valid() && f.Info.ID == l.table.ID {
				l.set(true, nil, f.Info)
			}
		case opDirectory:
			dir, ok := readCards(f.Cards, (task.MaxTablePlayers+1)*task.MaxTableSeats)
			for _, s := range dir {
				ok = ok && s.Owner != ""
			}
			if !ok || f.Table != l.table.ID {
				return errProtocol
			}
			l.mu.Lock()
			l.dir = dir
			l.mu.Unlock()
		case opA2A:
			if f.RPC == nil || f.Table != l.table.ID {
				return errProtocol
			}
			if f.RPC.Method == "" {
				l.calls.answer(f.RPC)
				continue
			}
			reply := func(m *rpc) {
				sctx, c := context.WithTimeout(pctx, sendTimeout)
				defer c()
				conn.Send(sctx, encode(frame{Op: opA2A, Table: l.table.ID, RPC: m}))
			}
			answer, done, ok := l.places.take()
			if !ok {
				reply(&rpc{JSONRPC: "2.0", ID: f.RPC.ID, Error: sendRefusal(sendBusy)})
				continue
			}
			l.r.wg.Add(1)
			go func(m *rpc) {
				defer l.r.wg.Done()
				defer done()
				rctx, c := context.WithTimeout(pctx, callWait)
				defer c()
				l.r.serveRequest(rctx, l.table, "", m, func(out *rpc) { answer(func() { reply(out) }) })
			}(f.RPC)
		case opPong:
		case opEnd:
			return &endedError{reason: f.Reason}
		default:
			return errProtocol
		}
	}
}

// touch records an authenticated contact with a joined table's host.
func (r *Runtime) touch(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	if err := r.store.TouchTable(ctx, id, r.now()); err != nil {
		r.logf("table %s: record the contact: %v", id, err)
	}
}

// forgetIdle forgets a joined table whose host was not reached for idleClear,
// only while its last contact is still the one the sweep read.
func (r *Runtime) forgetIdle(t task.Table) {
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	deleted, err := r.store.DeleteIdleTable(ctx, t.ID, t.ContactAt)
	if err != nil {
		r.logf("delete idle table %s: %v", t.ID, err)
		return
	}
	if !deleted {
		return
	}
	r.mu.Lock()
	l := r.joined[t.ID]
	delete(r.joined, t.ID)
	r.mu.Unlock()
	if l != nil {
		l.cancel()
	}
	r.logf("table %s ended here: %s", t.ID, describe(reasonIdle))
}

// forget deletes a joined table's copy and its records, and ends its
// link without waiting (it may be the caller).
func (r *Runtime) forget(id, reason string) {
	r.mu.Lock()
	l := r.joined[id]
	delete(r.joined, id)
	r.mu.Unlock()
	if l != nil {
		l.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	if err := r.store.DeleteTable(ctx, id); err != nil && !errors.Is(err, task.ErrNotFound) {
		r.logf("delete table %s: %v", id, err)
		return
	}
	r.logf("table %s ended here: %s", id, describe(reason))
}

// checkCode reads a code a player was given and refuses one that ended
// or that invites to this Cuejack's own table.
func (r *Runtime) checkCode(text string) (Code, string, error) {
	c, err := ParseCode(text)
	if err != nil {
		return Code{}, "", fail(Invalid, "%v", err)
	}
	if !c.ExpiresAt().After(r.now()) {
		return Code{}, "", fail(Invalid, "the invitation expired at %s; ask the host for a new one", c.Expires)
	}
	k, err := r.ownerKey()
	if err != nil {
		return Code{}, "", err
	}
	self := keyHex(k)
	if c.Key == self {
		return Code{}, "", fail(Invalid, "this invitation is to a table you host")
	}
	return c, self, nil
}

// hostFailure is the owner's error for a failed exchange with a host.
func hostFailure(err error) error {
	var refused *RefusedError
	if errors.As(err, &refused) {
		return fail(Conflict, "%s", refused.Error())
	}
	return fail(Unavailable, "cannot reach the host: %v", err)
}

func (r *Runtime) infoView(in *info, self string) View {
	v := View{ID: in.ID, Name: in.Name, Role: "invited", ExpiresAt: in.ExpiresAt, Host: person(in.Host.Name, in.Host.Key, self, in.Host.Connected), Players: []Person{}}
	for _, m := range in.Players {
		v.Players = append(v.Players, person(m.Name, m.Key, self, m.Connected))
	}
	return v
}

// Preview shows the table a code invites to, from its host, without joining:
// the host's key is the one the code pinned.
func (r *Runtime) Preview(ctx context.Context, code string) (View, error) {
	ctx, cancel := context.WithTimeout(ctx, ownerWait)
	defer cancel()
	c, self, err := r.checkCode(code)
	if err != nil {
		return View{}, err
	}
	conn, answer, err := r.exchange(ctx, c.RoomURL(), c.Key, frame{Op: opPreview, Secret: c.Secret})
	if err != nil {
		return View{}, hostFailure(err)
	}
	conn.Close(context.Background(), relay.CloseNormal)
	if answer.Op != opPreview || !answer.Info.valid() || answer.Info.Host.Key != c.Key {
		return View{}, fail(Unavailable, "the host's answer is not valid")
	}
	return r.infoView(answer.Info, self), nil
}

// JoinRequest joins the table a code invites to as As.
type JoinRequest struct {
	Code string `json:"code"`
	As   string `json:"as"`
}

// Join joins a table: the host admits this owner key with the code's secret,
// the player keeps a copy of the table and its link stays open.
func (r *Runtime) Join(ctx context.Context, in JoinRequest) (View, error) {
	ctx, cancel := context.WithTimeout(ctx, ownerWait)
	defer cancel()
	c, self, err := r.checkCode(in.Code)
	if err != nil {
		return View{}, err
	}
	if !task.DisplayNameValid(in.As) {
		return View{}, fail(Invalid, "your name is 1 to 40 characters on one line, without space at either end")
	}
	// Everything about the local side is decided from one read before the
	// host is asked to admit anything: the local bound, and which tables were
	// here before. A failed read stops the join with nothing sent. Joins run
	// one at a time, so no other join changes the decision before the copy is
	// saved.
	r.joinMu.Lock()
	defer r.joinMu.Unlock()
	local, err := r.store.Tables(ctx)
	if err != nil {
		return View{}, fail(Unavailable, "this Cuejack could not read its tables (%v); nothing was sent, and the code was not used", err)
	}
	before := map[string]task.Table{}
	joined := 0
	for _, t := range local {
		before[t.ID] = t
		if t.Role == "player" {
			joined++
		}
	}
	if joined >= task.MaxJoinedTables {
		return View{}, fail(Conflict, "this Cuejack is at %d tables, the most it may; leave one first. Nothing was sent, and the code was not used", task.MaxJoinedTables)
	}
	conn, answer, err := r.exchange(ctx, c.RoomURL(), c.Key, frame{Op: opJoin, Secret: c.Secret, Name: in.As})
	if err != nil {
		return View{}, hostFailure(err)
	}
	if answer.Op != opWelcome || !answer.Info.valid() || answer.Info.Host.Key != c.Key {
		conn.Close(context.Background(), relay.CloseProtocol)
		return View{}, fail(Unavailable, "the host's answer is not valid")
	}
	t := task.Table{ID: answer.Info.ID, Name: answer.Info.Name, HostKey: c.Key, HostName: answer.Info.Host.Name, Address: c.RoomURL(), SelfName: in.As}
	if at, err := time.Parse(time.RFC3339Nano, answer.Info.ExpiresAt); err == nil {
		t.ExpiresAt = task.Stamp(at)
	}
	// A copy of the same table from the same host before this join is a
	// membership this join did not make: a failed update keeps it and its
	// link, which reconnects. Only a membership this join made is undone.
	prior, existed := before[t.ID]
	existed = existed && prior.Role == "player" && prior.HostKey == t.HostKey
	if err := r.store.SaveJoinedTable(ctx, t); err != nil && existed {
		conn.Close(context.Background(), relay.CloseNormal)
		return View{}, fail(Unavailable, "this Cuejack could not update its copy of table %q (%v); you stay at the table as before, and the code was used if it was a one-time code", prior.Name, err)
	} else if err != nil {
		why := "this Cuejack could not keep the table"
		switch {
		case errors.Is(err, task.ErrConflict):
			why = fmt.Sprintf("this Cuejack already has a table with id %s from another host, or hosts it", t.ID)
		case errors.Is(err, task.ErrTableFull):
			why = fmt.Sprintf("this Cuejack is at %d tables, the most it may", task.MaxJoinedTables)
		}
		return View{}, fail(Conflict, "%s; the host admitted you and the code was used, %s", why, undoJoin(conn))
	}
	r.touch(t.ID)
	r.startLink(t, conn, answer.Info)
	r.poke()
	t, err = r.store.Table(ctx, t.ID)
	if err != nil {
		return View{}, err
	}
	return r.view(ctx, t, self)
}

// undoJoin leaves a table the host just admitted this player to, on the
// join's own channel: the host takes the key out of its roster. It says
// what happened, for the owner's error.
func undoJoin(conn *relay.Conn) string {
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	defer conn.Close(ctx, relay.CloseNormal)
	if err := conn.Send(ctx, encode(frame{Op: opLeave})); err == nil {
		for {
			f, err := recvFrame(ctx, conn)
			if err != nil {
				break
			}
			if f.Op == opEnd && f.Reason == reasonLeft {
				return "so this Cuejack left the table again"
			}
		}
	}
	return "and this Cuejack could not leave it again: the host may still list you"
}

// LeaveResult says whether the host was told.
type LeaveResult struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Told: the host took the player out of its roster; else Error says
	// why it could not be reached. The copy is deleted either way.
	Told  bool   `json:"told"`
	Error string `json:"error,omitempty"`
}

// Leave leaves a joined table: it ends the link, tells the host on a new
// channel, and deletes the copy and its records, whether or not the host was
// reached.
func (r *Runtime) Leave(ctx context.Context, ref string) (LeaveResult, error) {
	ctx, cancel := context.WithTimeout(ctx, ownerWait)
	defer cancel()
	t, err := r.resolve(ctx, ref)
	if err != nil {
		return LeaveResult{}, err
	}
	if t.Role == "host" {
		return LeaveResult{}, fail(Conflict, "you host table %q; close it with cuejack table close", t.Name)
	}
	r.mu.Lock()
	l := r.joined[t.ID]
	delete(r.joined, t.ID)
	r.mu.Unlock()
	if l != nil {
		l.stop()
	}
	out := LeaveResult{ID: t.ID, Name: t.Name}
	conn, _, err := r.exchange(ctx, t.Address, t.HostKey, frame{Op: opLeave, Table: t.ID})
	var refused *RefusedError
	switch {
	case err == nil:
		conn.Close(context.Background(), relay.CloseNormal)
		out.Told = true
	case errors.As(err, &refused) && gone(refused.Reason):
		out.Told = true
	default:
		out.Error = err.Error()
	}
	if err := r.store.DeleteTable(ctx, t.ID); err != nil && !errors.Is(err, task.ErrNotFound) {
		return LeaveResult{}, err
	}
	return out, nil
}

// sendSeats sends the host this owner's seats at the table with their
// presence, while the link is connected.
func (l *playerLink) sendSeats(ctx context.Context) {
	l.mu.Lock()
	conn := l.conn
	l.mu.Unlock()
	if conn == nil {
		return
	}
	seats, err := l.r.ownSeats(ctx, l.table.ID, "", true)
	if err != nil {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	conn.Send(sctx, encode(frame{Op: opSeats, Table: l.table.ID, Cards: cards(l.table.ID, seats)}))
}

// places bounds the other side's requests a link serves at once. A request
// holds its place from when it is read until its reply starts to be sent, or
// until it ends without one, so a reply the other side has read proves its
// place is free. A player's replies take answer's turn one at a time, and a
// reply that waits for its turn keeps its place, so replies held by a slow
// transport still count. The host frees with done and then queues the reply
// for its writer, whose queue bounds queued replies (an overflow ends the
// link).
type places struct {
	free chan struct{}
	turn sync.Mutex
}

func newPlaces(n int) *places { return &places{free: make(chan struct{}, n)} }

// take admits one request; ok is false when no place is free. answer
// sends its reply through send; done ends the request (after answer, it
// does nothing).
func (p *places) take() (answer func(send func()), done func(), ok bool) {
	select {
	case p.free <- struct{}{}:
	default:
		return nil, nil, false
	}
	var once sync.Once
	done = func() { once.Do(func() { <-p.free }) }
	answer = func(send func()) {
		p.turn.Lock()
		defer p.turn.Unlock()
		done()
		send()
	}
	return answer, done, true
}
