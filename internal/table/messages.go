package table

import (
	"context"
	"crypto/sha256"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// Bounds of table messages.
const (
	perPlayer       = 60
	perPlayerWindow = time.Minute
	perPair         = 12
	perPairWindow   = 10 * time.Minute
	// callWait bounds the sender's wait for an answer; forwardWait the
	// host's wait for the recipient's, inside it.
	callWait    = ownerWait
	forwardWait = 6 * time.Second
	// maxInflight bounds the requests one link serves at once.
	maxInflight = 16
)

// calls are a link's A2A requests that wait for their answers.
type calls struct {
	mu      sync.Mutex
	next    int
	pending map[string]chan *rpc
}

func (c *calls) start() (string, chan *rpc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		c.pending = map[string]chan *rpc{}
	}
	c.next++
	id := strconv.Itoa(c.next)
	ch := make(chan *rpc, 1)
	c.pending[id] = ch
	return id, ch
}

func (c *calls) done(id string) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// answer gives a response to its waiting request; an answer nobody waits
// for is dropped.
func (c *calls) answer(m *rpc) {
	c.mu.Lock()
	ch := c.pending[m.ID]
	delete(c.pending, m.ID)
	c.mu.Unlock()
	if ch != nil {
		ch <- m
	}
}

// fail ends every waiting request: the link ended.
func (c *calls) fail() {
	c.mu.Lock()
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.mu.Unlock()
}

// call sends a request with send and waits for its answer within d; a
// link that ends first is errLinkEnded, no answer in time errNoAnswer.
func (c *calls) call(ctx context.Context, d time.Duration, method string, params any, send func(*rpc) error) (*rpc, error) {
	id, ch := c.start()
	defer c.done(id)
	if err := send(&rpc{JSONRPC: "2.0", ID: id, Method: method, Params: marshal(params)}); err != nil {
		return nil, err
	}
	return c.wait(ctx, d, ch)
}

// wait waits for the answer on ch (from start) within d.
func (c *calls) wait(ctx context.Context, d time.Duration, ch chan *rpc) (*rpc, error) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case m, ok := <-ch:
		if !ok {
			return nil, errLinkEnded
		}
		return m, nil
	case <-timer.C:
		return nil, errNoAnswer
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var (
	errLinkEnded = errors.New("the link to the table ended")
	errNoAnswer  = errors.New("no answer in time")
)

// limiter counts a hosted table's messages per player and per pair of
// sessions. A retry passes again uncounted, so it is never refused by the
// limit its first try used: a retry is the same request (its digest) under
// the same id from the same authenticated owner and sender session, as the
// recipient keeps one message per sender session and id. The same id with
// another request is refused.
type limiter struct {
	mu     sync.Mutex
	player map[string][]time.Time
	pair   map[string][]time.Time
	seen   map[string]seenSend
}

type seenSend struct {
	at     time.Time
	digest [32]byte
}

func keep(list []time.Time, since time.Time) []time.Time {
	i := 0
	for i < len(list) && !list[i].After(since) {
		i++
	}
	return list[i:]
}

// requestDigest is the immutable part of a send: its target, thread,
// parent, delivery and text.
func requestDigest(p SendParams) [32]byte {
	m := p.Message
	fields := []string{p.Metadata.ToOwner, p.Metadata.To, m.ContextID, m.Metadata.ReplyTo, m.Metadata.Delivery, m.Parts[0].Text}
	return sha256.Sum256(marshal(fields))
}

// allow counts one message, or names the limit it passes; id is the
// send's identity (table, owner, sender session, message id).
func (l *limiter) allow(now time.Time, id string, digest [32]byte, player, pair string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.player == nil {
		l.player, l.pair, l.seen = map[string][]time.Time{}, map[string][]time.Time{}, map[string]seenSend{}
	}
	for k, s := range l.seen {
		if !s.at.After(now.Add(-perPairWindow)) {
			delete(l.seen, k)
		}
	}
	if s, ok := l.seen[id]; ok {
		if s.digest != digest {
			return sendIDUsed
		}
		return ""
	}
	p := keep(l.player[player], now.Add(-perPlayerWindow))
	q := keep(l.pair[pair], now.Add(-perPairWindow))
	switch {
	case len(p) >= perPlayer:
		l.player[player] = p
		return sendRateLimited
	case len(q) >= perPair:
		l.pair[pair] = q
		return sendPairLimited
	}
	l.player[player], l.pair[pair], l.seen[id] = append(p, now), append(q, now), seenSend{at: now, digest: digest}
	return ""
}

// drop forgets a hosted table's counts.
func (l *limiter) drop(table string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range []map[string][]time.Time{l.player, l.pair} {
		for k := range m {
			if len(k) > len(table) && k[:len(table)] == table {
				delete(m, k)
			}
		}
	}
}

// SendRequest is a table message from a session of this owner: the
// request as the agent sent it. Copy, when set, is the copy an earlier
// try of it left with an outcome not known: it is sent again under its
// id and thread.
type SendRequest struct {
	In   task.SendIn
	Copy *task.PeerMessage
}

// SendError is a refused table send, with the words for the sender.
type SendError struct {
	Reason string
	// Unknown: the message may have arrived; a retry sends it again under
	// the same id, and the recipient keeps one.
	Unknown bool
	Text    string
}

func (e *SendError) Error() string { return e.Text }

// Send sends a table message to a teammate: the sender's Cuejack checks the
// table's end and the sender's seat in one transaction, sends the A2A
// SendMessage to the host (or, on the host, routes it), and commits its copy
// once the recipient's Cuejack answers. A refusal keeps nothing; an outcome
// not known keeps a queued copy, so a retry sends it again under the same id.
func (r *Runtime) Send(ctx context.Context, req SendRequest) (task.PeerMessage, error) {
	in := req.In
	t, mate, err := r.teammate(ctx, in.To)
	if err != nil {
		return task.PeerMessage{}, err
	}
	k, err := r.ownerKey()
	if err != nil {
		return task.PeerMessage{}, err
	}
	self := keyHex(k)
	if mate.Owner == self {
		return task.PeerMessage{}, fail(Invalid, "%s is your own session: send to its handle %s", in.To, mate.Handle)
	}
	plan, err := r.store.PlanTableSend(ctx, t.ID, in, r.now)
	switch {
	case errors.Is(err, task.ErrNotSeated):
		return task.PeerMessage{}, &SendError{Reason: sendNotSeated, Text: describeSend(sendNotSeated)}
	case errors.Is(err, task.ErrTableExpired):
		r.poke()
		return task.PeerMessage{}, &SendError{Reason: sendExpired, Text: describeSend(sendExpired)}
	case errors.Is(err, task.ErrUnknownReply):
		return task.PeerMessage{}, fail(NotFound, "replyTo must be the id of a message of this table that you sent or received")
	case errors.Is(err, task.ErrNotFound):
		return task.PeerMessage{}, fail(NotFound, "the table is gone")
	case err != nil:
		return task.PeerMessage{}, err
	}
	if req.Copy != nil {
		plan.Thread = req.Copy.Thread
	}
	persons := map[string]string{}
	if _, p, err := r.tableDirectory(ctx, t, false); err == nil {
		persons = p
	}
	params := SendParams{
		Message: Message{MessageID: plan.ID, ContextID: plan.Thread, Role: "ROLE_USER", Parts: []Part{{Text: in.Body}},
			Metadata: &MessageFields{From: in.Sender, ReplyTo: plan.WireReply, Delivery: in.Delivery}},
		Metadata: RouteMetadata{To: mate.Handle, ToOwner: mate.Owner},
	}
	// The copy is committed, queued, before anything is sent: a message
	// the recipient commits always leaves the sender's retry record.
	cp := task.TableCopy{SendIn: in, Table: t.ID, Planned: plan,
		Party: task.TableParty{Handle: in.To, Name: mate.Name.Name, Person: persons[mate.Owner]}}
	saved, created, err := r.store.SaveTableCopy(ctx, cp)
	if err != nil {
		return task.PeerMessage{}, err
	}
	if saved.State == task.MessageDelivered {
		return saved, nil
	}
	// A refusal keeps nothing: the copy this send made goes again.
	refused := func(reason string) (task.PeerMessage, error) {
		if created {
			if err := r.store.DeleteTableCopy(context.WithoutCancel(ctx), plan.ID); err != nil {
				r.logf("delete a refused copy: %v", err)
			}
		}
		if reason == sendExpired {
			r.poke()
		}
		return task.PeerMessage{}, &SendError{Reason: reason, Text: describeSend(reason)}
	}
	var answer *rpc
	if t.Role == "host" {
		answer = r.route(ctx, t, self, params)
	} else {
		answer, err = r.callHost(ctx, t.ID, params)
	}
	var sent SendResult
	switch {
	case errors.Is(err, errNotConnected):
		// Nothing was sent when the link is down.
		m, _ := refused(sendOffline)
		return m, &SendError{Reason: sendOffline, Text: "Your Cuejack is not connected to the table's host now. Table messages are not queued; send again later."}
	case err != nil:
		return unknown(err.Error())
	case answer.Error != nil && answer.Error.Data.Reason == sendUnknown:
		return unknown(answer.Error.Message)
	case answer.Error != nil:
		return refused(answer.Error.Data.Reason)
	case decodeStrict(answer.Result, &sent) != nil:
		return unknown("the answer is not valid")
	}
	cp.Delivered = true
	saved, _, err = r.store.SaveTableCopy(context.WithoutCancel(ctx), cp)
	return saved, err
}

// unknown says that a send's outcome is not known; its queued copy stays.
func unknown(why string) (task.PeerMessage, error) {
	return task.PeerMessage{}, &SendError{Reason: sendUnknown, Unknown: true,
		Text: "Cuejack does not know if the message arrived (" + why + "). Send it again with the same text or key: the recipient keeps it once."}
}

var errNotConnected = errors.New("not connected to the table's host")

// teammate finds the seat a qualified handle names, at a table of this
// Cuejack.
func (r *Runtime) teammate(ctx context.Context, to string) (task.Table, seat, error) {
	if !IsQualified(to) {
		return task.Table{}, seat{}, fail(Invalid, "%q is not a table handle", to)
	}
	handle, short, _ := cutQualified(to)
	tables, err := r.store.Tables(ctx)
	if err != nil {
		return task.Table{}, seat{}, err
	}
	var found []task.Table
	for _, t := range tables {
		if shortTable(t.ID) == short {
			found = append(found, t)
		}
	}
	switch len(found) {
	case 0:
		return task.Table{}, seat{}, fail(NotFound, "no table of this Cuejack has the handle %s; the agents tool with scope table lists the teammates", to)
	case 1:
	default:
		return task.Table{}, seat{}, fail(Conflict, "two tables share the start of their id in %s", to)
	}
	t := found[0]
	dir, _, err := r.tableDirectory(ctx, t, false)
	if err != nil {
		return task.Table{}, seat{}, err
	}
	for _, s := range dir {
		if s.Handle == handle {
			return t, s, nil
		}
	}
	return task.Table{}, seat{}, &SendError{Reason: sendUnknownAgent, Text: describeSend(sendUnknownAgent)}
}

func cutQualified(to string) (handle, short string, ok bool) {
	return strings.Cut(to, "#")
}

// callHost sends a SendMessage to a joined table's host and waits for its
// answer.
func (r *Runtime) callHost(ctx context.Context, table string, params SendParams) (*rpc, error) {
	r.mu.Lock()
	l := r.joined[table]
	r.mu.Unlock()
	if l == nil {
		return nil, errNotConnected
	}
	l.mu.Lock()
	conn := l.conn
	l.mu.Unlock()
	if conn == nil {
		return nil, errNotConnected
	}
	return l.calls.call(ctx, callWait, methodSendMessage, params, func(m *rpc) error {
		sctx, cancel := context.WithTimeout(ctx, sendTimeout)
		defer cancel()
		return conn.Send(sctx, encode(frame{Op: opA2A, Table: table, RPC: m}))
	})
}

// route is the host's SendMessage: from is the sender's owner key (this
// host's own, or the link's). One admission decides it (admit): in one ledger
// transaction, the table's stored end, both owners in the roster or the
// host's own sessions seated, then, inside it, the players' seats this host
// holds, the limits, and the forward queued on the recipient's link, which
// must be connected now. A kick, leave or unseat lands wholly before or after
// it. The answer is awaited after the transaction. A message to the host's
// own seat commits in the admission's transaction. Nothing is queued for
// later.
func (r *Runtime) route(ctx context.Context, t task.Table, from string, p SendParams) *rpc {
	answer := func(err *rpcError) *rpc { return &rpc{JSONRPC: "2.0", Error: err} }
	if !validSend(p) || from == p.Metadata.ToOwner {
		return answer(sendRefusal(sendInvalid))
	}
	players, err := r.store.TablePlayers(ctx, t.ID)
	if err != nil {
		return answer(sendRefusal(sendBusy))
	}
	persons := map[string]string{t.HostKey: t.HostName}
	for _, pl := range players {
		persons[pl.Key] = pl.Name
	}
	p.Metadata.FromOwner, p.Metadata.FromPerson = from, persons[from]
	// The sender's card name (cardText) is shown, not checked: the
	// admission checks the seat itself.
	if from == t.HostKey {
		own, err := r.ownSeats(ctx, t.ID, t.HostKey, false)
		if err != nil {
			return answer(sendRefusal(sendBusy))
		}
		if s, ok := seatIn(own, p.Message.Metadata.From); ok {
			p.Metadata.FromName = s.cardText()
		}
	} else {
		r.mu.Lock()
		if s, ok := seatIn(r.seats[t.ID][from], p.Message.Metadata.From); ok {
			p.Metadata.FromName = s.cardText()
		}
		r.mu.Unlock()
	}
	if r.routeHook != nil {
		r.routeHook("admit")
		defer r.routeHook("done")
	}
	var l *hostLink
	var id string
	var ch chan *rpc
	// enqueued: the forward is on the recipient's link. A transaction
	// cannot take it back, so any later error leaves the outcome unknown.
	var enqueued bool
	f := task.TableForward{Table: t.ID, From: from, FromHandle: p.Message.Metadata.From, To: p.Metadata.ToOwner, ToHandle: p.Metadata.To,
		Then: func() error {
			r.mu.Lock()
			defer r.mu.Unlock()
			if from != t.HostKey {
				if _, ok := seatIn(r.seats[t.ID][from], p.Message.Metadata.From); !ok {
					return refused(sendNotSeated)
				}
			}
			if p.Metadata.ToOwner != t.HostKey {
				if _, ok := seatIn(r.seats[t.ID][p.Metadata.ToOwner], p.Metadata.To); !ok {
					return refused(sendUnknownAgent)
				}
				if l = r.hosted[t.ID][p.Metadata.ToOwner]; l == nil {
					return refused(sendOffline)
				}
			}
			if why := r.limits.allow(r.now(), t.ID+"|"+from+"|"+p.Message.Metadata.From+"|"+p.Message.MessageID, requestDigest(p), t.ID+"|"+from,
				t.ID+"|"+from+"|"+p.Message.Metadata.From+"|"+p.Metadata.ToOwner+"|"+p.Metadata.To); why != "" {
				return refused(why)
			}
			if l == nil {
				return nil
			}
			id, ch = l.calls.start()
			if !l.enqueue(frame{Op: opA2A, Table: t.ID, RPC: &rpc{JSONRPC: "2.0", ID: id, Method: methodSendMessage, Params: marshal(p)}}) {
				return refused(sendOffline)
			}
			enqueued = true
			if r.routeHook != nil {
				r.routeHook("enqueued")
			}
			return nil
		}}
	if p.Metadata.ToOwner == t.HostKey {
		return r.receive(ctx, t, p, &f)
	}
	err = r.store.AdmitTableForward(ctx, f, r.now)
	if id != "" {
		defer l.calls.done(id)
	}
	switch {
	case err != nil && enqueued:
		// The transaction failed after the frame left (a canceled
		// context, a failed commit): the recipient may commit it.
		return answer(sendRefusal(sendUnknown))
	case err != nil:
		return answer(sendRefusal(forwardReason(err)))
	}
	m, err := l.calls.wait(ctx, forwardWait, ch)
	if err != nil {
		// Sent or not, the recipient may hold it: the sender retries.
		return answer(sendRefusal(sendUnknown))
	}
	m.ID = ""
	return m
}

// refused is a refusal decided inside an admission.
type refused string

func (e refused) Error() string { return string(e) }

// forwardReason is the wire reason of a failed admission.
func forwardReason(err error) string {
	var why refused
	switch {
	case errors.As(err, &why):
		return string(why)
	case errors.Is(err, task.ErrTableExpired):
		return sendExpired
	case errors.Is(err, task.ErrForwardSender):
		return sendNotAtTable
	case errors.Is(err, task.ErrForwardRecipient), errors.Is(err, task.ErrNotFound):
		return sendUnknownAgent
	}
	return sendBusy
}

func seatIn(list []seat, handle string) (seat, bool) {
	for _, s := range list {
		if s.Handle == handle {
			return s, true
		}
	}
	return seat{}, false
}

// validSend checks a SendMessage's form: one text Part of 1 byte to 16 KiB,
// A2A ids of Cuejack's form, a delivery mode.
func validSend(p SendParams) bool {
	m := p.Message
	if m.Metadata == nil || len(m.Parts) != 1 || !task.CheckBody(m.Parts[0].Text) || m.Role != "ROLE_USER" {
		return false
	}
	switch m.Metadata.Delivery {
	case task.DeliveryQueue, task.DeliverySteer, task.DeliveryInterrupt:
	default:
		return false
	}
	return isID(m.MessageID, "msg_") && isID(m.ContextID, "thr_") && (m.Metadata.ReplyTo == "" || isID(m.Metadata.ReplyTo, "msg_")) &&
		seatHandle.MatchString(m.Metadata.From) && seatHandle.MatchString(p.Metadata.To) && hexKey.MatchString(p.Metadata.ToOwner)
}

var hexID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func isID(s, prefix string) bool {
	rest, ok := strings.CutPrefix(s, prefix)
	return ok && hexID.MatchString(rest)
}

// receive commits a table message to a seat of this Cuejack: the host vouches
// for the sender's owner, person and card name.
func (r *Runtime) receive(ctx context.Context, t task.Table, p SendParams, fwd *task.TableForward) *rpc {
	answer := func(err *rpcError) *rpc { return &rpc{JSONRPC: "2.0", Error: err} }
	m := p.Message
	if !validSend(p) || !hexKey.MatchString(p.Metadata.FromOwner) || !task.DisplayNameValid(p.Metadata.FromPerson) || !oneLine(p.Metadata.FromName, maxCardName) {
		return answer(sendRefusal(sendInvalid))
	}
	in := task.TableInbound{Table: t.ID, Sender: "table:" + t.ID + ":" + p.Metadata.FromOwner + ":" + m.Metadata.From, WireID: m.MessageID,
		Thread: m.ContextID, WireReply: m.Metadata.ReplyTo, Recipient: p.Metadata.To, Body: m.Parts[0].Text, Delivery: m.Metadata.Delivery,
		Party:   task.TableParty{Handle: Qualified(m.Metadata.From, t.ID), Name: task.WireName(task.RecordedName{Name: cleanText(p.Metadata.FromName)}, m.Metadata.From).Name, Person: p.Metadata.FromPerson},
		Forward: fwd}
	got, _, err := r.store.ReceiveTableMessage(ctx, in, r.now)
	var why refused
	switch {
	case errors.As(err, &why), errors.Is(err, task.ErrForwardSender), errors.Is(err, task.ErrForwardRecipient):
		return answer(sendRefusal(forwardReason(err)))
	case errors.Is(err, task.ErrTableExpired):
		r.poke()
		return answer(sendRefusal(sendExpired))
	case errors.Is(err, task.ErrNotSeated), errors.Is(err, task.ErrNotFound), errors.Is(err, task.ErrNotTarget):
		return answer(sendRefusal(sendUnknownAgent))
	case errors.Is(err, task.ErrRecipientEnded):
		return answer(sendRefusal(sendEnded))
	case errors.Is(err, task.ErrTableQueueFull):
		return answer(sendRefusal(sendFull))
	case errors.Is(err, task.ErrIDUsed):
		return answer(sendRefusal(sendIDUsed))
	case errors.Is(err, task.ErrInvalid):
		return answer(sendRefusal(sendInvalid))
	case err != nil:
		r.logf("receive a table message: %v", err)
		return answer(sendRefusal(sendBusy))
	}
	receipt := SendResult{Message: Message{MessageID: m.MessageID, ContextID: got.Thread, Role: "ROLE_AGENT", Parts: []Part{{Text: "Received."}}}}
	return &rpc{JSONRPC: "2.0", Result: marshal(receipt)}
}

// serveRequest answers one A2A request that came on a link: on the host a
// player's send (routed), on a player the host's forward (received).
func (r *Runtime) serveRequest(ctx context.Context, t task.Table, from string, m *rpc, reply func(*rpc)) {
	var out *rpc
	var p SendParams
	switch {
	case m.Method != methodSendMessage:
		out = &rpc{JSONRPC: "2.0", Error: &rpcError{Code: -32601, Message: "Method not found.", Data: rpcErrorData{Reason: sendInvalid}}}
	case decodeStrict(m.Params, &p) != nil:
		out = &rpc{JSONRPC: "2.0", Error: sendRefusal(sendInvalid)}
	case t.Role == "host":
		p.Metadata.FromOwner, p.Metadata.FromPerson, p.Metadata.FromName = "", "", ""
		out = r.route(ctx, t, from, p)
	default:
		out = r.receive(ctx, t, p, nil)
	}
	out.ID = m.ID
	reply(out)
}
