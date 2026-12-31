// Package table runs Tables: tables
// that agents of different owners sit at. One owner key per Cuejack; the
// host's Cuejack holds a table's roster, invitations and end, and keeps
// the table's room open at Cuejack's relay; players reach the host through
// the room, and inside it run a Noise IK channel of internal/relay.
package table

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/task"
)

// The owner key file: <state>/table/owner.key.
const (
	keyDir  = "table"
	keyName = "owner.key"
)

// Durations a table and an invitation may last.
const (
	MinDuration       = time.Hour
	MaxDuration       = 30 * 24 * time.Hour
	DefaultInvitation = 24 * time.Hour
	// idleClear: a player forgets a table whose host it has not reached for
	// this long; touchEvery: how often a connected link's contact is written.
	idleClear  = 30 * 24 * time.Hour
	touchEvery = time.Hour
)

// Options configure a Runtime.
type Options struct {
	Store    *task.Store
	StateDir string
	Log      io.Writer
	// Now replaces the wall clock that ends tables and invitations.
	Now func() time.Time
}

// Runtime is the daemon's Tables: the host's rooms and live links, the
// player's links to the tables it joined, and the end of temporary
// tables on both sides.
type Runtime struct {
	opts  Options
	store *task.Store
	life  context.Context

	keyMu sync.Mutex
	key   *relay.MacKey

	mu     sync.Mutex
	perKey map[string]int
	// rooms are the open rooms of the hosted tables.
	rooms  map[string]*room
	hosted map[string]map[string]*hostLink
	joined map[string]*playerLink
	wake   chan struct{}
	wg     sync.WaitGroup
	// joinMu serializes joins, so the local bound holds from its check to the
	// saved copy.
	joinMu sync.Mutex
	// seats are the players' seats at the hosted tables, as each last sent
	// them, by table and owner key; lastDir the directory last sent per
	// table; limits count table messages.
	seats   map[string]map[string][]seat
	lastDir map[string]string
	limits  limiter
	local   Local
	// manualSweep: tests call sweep themselves. firstHook, when set, sees
	// each first message the host reads (tests).
	manualSweep bool
	firstHook   func(op string)
	// routeHook, when set, sees the host's route just before the
	// admission ("admit"), inside it once the forward is queued
	// ("enqueued"), and at its end ("done") (tests).
	routeHook func(stage string)
}

// New makes a Runtime; Start runs it.
func New(opts Options) *Runtime {
	if opts.Log == nil {
		opts.Log = io.Discard
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Runtime{opts: opts, store: opts.Store, life: context.Background(), perKey: map[string]int{}, rooms: map[string]*room{},
		hosted: map[string]map[string]*hostLink{}, joined: map[string]*playerLink{}, wake: make(chan struct{}, 1),
		seats: map[string]map[string][]seat{}, lastDir: map[string]string{}}
}

func (r *Runtime) now() time.Time { return r.opts.Now() }

func (r *Runtime) logf(format string, args ...any) {
	fmt.Fprintf(r.opts.Log, "cuejack tables: "+format+"\n", args...)
}

// ownerKey loads the owner key, or makes it at the first use.
func (r *Runtime) ownerKey() (*relay.MacKey, error) {
	r.keyMu.Lock()
	defer r.keyMu.Unlock()
	if r.key != nil {
		return r.key, nil
	}
	k, err := relay.LoadOrCreateKey(r.opts.StateDir, keyDir, keyName)
	if err != nil {
		return nil, fail(Unavailable, "table owner key: %v", err)
	}
	r.key = k
	return k, nil
}

func keyHex(k *relay.MacKey) string { return hex.EncodeToString(k.Public().Bytes()) }

// Fingerprint formats an owner key (64 hex characters) for people.
func Fingerprint(key string) string {
	raw, err := hex.DecodeString(key)
	if err != nil {
		return ""
	}
	return relay.Fingerprint(raw)
}

// Start runs the end of temporary tables, the rooms of the hosted tables
// and the player's links to the tables it joined until ctx ends. The
// returned wait returns once all of it stopped.
func (r *Runtime) Start(ctx context.Context) (wait func()) {
	r.mu.Lock()
	r.life = ctx
	r.mu.Unlock()
	if !r.manualSweep {
		r.wg.Add(2)
		go func() {
			defer r.wg.Done()
			r.sweepLoop(ctx)
		}()
		go func() {
			defer r.wg.Done()
			r.seatLoop(ctx)
		}()
	}
	tables, err := r.store.Tables(ctx)
	if err != nil {
		r.logf("read tables: %v", err)
	}
	for _, t := range tables {
		if t.Role == "player" {
			r.startLink(t, nil, nil)
		} else {
			r.openRoom(t.ID)
		}
	}
	return r.wg.Wait
}

// sweepLoop ends temporary tables at their end and deletes expired
// invitations, at least every 30 s by the wall clock and when woken.
func (r *Runtime) sweepLoop(ctx context.Context) {
	for {
		r.sweep(ctx)
		next := 30 * time.Second
		if tables, err := r.store.Tables(ctx); err == nil {
			for _, t := range tables {
				if at, err := time.Parse(time.RFC3339Nano, t.ExpiresAt); err == nil {
					next = min(next, max(at.Sub(r.now()), time.Second))
				}
			}
		}
		timer := time.NewTimer(next)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-r.wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (r *Runtime) poke() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// sweep breaks up every temporary table whose end passed and deletes expired
// invitations.
func (r *Runtime) sweep(ctx context.Context) {
	now := r.now()
	if err := r.store.DeleteExpiredTableInvitations(ctx, now); err != nil && ctx.Err() == nil {
		r.logf("delete expired invitations: %v", err)
	}
	tables, err := r.store.Tables(ctx)
	if err != nil {
		return
	}
	for _, t := range tables {
		if t.Role == "player" && (t.ExpiresAt == "" || t.ExpiresAt > task.Stamp(now)) {
			r.idle(t, now)
			continue
		}
		if t.ExpiresAt == "" || t.ExpiresAt > task.Stamp(now) {
			continue
		}
		if t.Role == "host" {
			if err := r.breakUp(ctx, t.ID, reasonTableExpired); err != nil && ctx.Err() == nil {
				r.logf("delete expired table %s: %v", t.ID, err)
			}
		} else {
			r.forget(t.ID, reasonTableExpired)
		}
	}
}

// idle keeps a joined table's last contact while its link is connected, and
// forgets the table once its host was not reached for idleClear: a player
// that missed the host's end (offline at the close, or the end lost) learns
// of it no later. A relay's refusal is never an end.
func (r *Runtime) idle(t task.Table, now time.Time) {
	last := t.ContactAt
	if last == "" {
		last = t.CreatedAt
	}
	at, err := time.Parse(time.RFC3339Nano, last)
	if err != nil {
		return
	}
	r.mu.Lock()
	l := r.joined[t.ID]
	r.mu.Unlock()
	connected := false
	if l != nil {
		l.mu.Lock()
		connected = l.connected
		l.mu.Unlock()
	}
	// The forget is a compare-and-delete on the contact read here, so a
	// welcome since then keeps the table.
	switch {
	case connected && now.Sub(at) >= touchEvery:
		r.touch(t.ID)
	case !connected && now.Sub(at) >= idleClear:
		r.forgetIdle(t)
	}
}

// Error is a Tables failure with its kind, for the service's codes.
type Error struct {
	Kind    Kind
	Message string
}

// Kind classifies an Error.
type Kind int

const (
	Invalid Kind = iota + 1
	NotFound
	Conflict
	Unavailable
)

func (e *Error) Error() string { return e.Message }

func fail(kind Kind, format string, args ...any) error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// Identity is this Cuejack's table identity and relay.
type Identity struct {
	Key         string `json:"key"`
	Fingerprint string `json:"fingerprint"`
	// Relay is the relay the hosted tables' rooms are open at: the relay
	// setting.
	Relay string `json:"relay,omitempty"`
}

// Person is one person at a table.
type Person struct {
	Name        string `json:"name"`
	Key         string `json:"key"`
	Fingerprint string `json:"fingerprint"`
	// Connected: the person's Cuejack is connected now, as this Cuejack
	// knows it.
	Connected bool `json:"connected"`
	// You marks this Cuejack.
	You bool `json:"you,omitempty"`
}

// InvitationView is one of a hosted table's invitations.
type InvitationView struct {
	ID        string `json:"id"`
	Reusable  bool   `json:"reusable"`
	Uses      int    `json:"uses"`
	ExpiresAt string `json:"expiresAt"`
}

// LinkView is a player's link to the host.
type LinkView struct {
	Connected bool   `json:"connected"`
	Since     string `json:"since,omitempty"`
	Error     string `json:"error,omitempty"`
}

// View is a table as this Cuejack shows it to its owner.
type View struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Role is host or player: this Cuejack's role at the table.
	Role      string `json:"role"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	Host      Person `json:"host"`
	// Players are the roster: the host's own on its table, the last one
	// the host sent on a player's copy.
	Players     []Person         `json:"players"`
	Invitations []InvitationView `json:"invitations,omitempty"`
	Link        *LinkView        `json:"link,omitempty"`
	// Seats and Messages are set by Show: every seat at the table as this
	// Cuejack knows it, and this Cuejack's newest table messages.
	Seats    []SeatView    `json:"seats,omitempty"`
	Messages []MessageLine `json:"messages,omitempty"`
}

// SeatView is a seated session: this owner's by its roster handle, a
// teammate's by its qualified handle.
type SeatView struct {
	Handle   string         `json:"handle"`
	Name     task.ShownName `json:"name"`
	Harness  string         `json:"harness,omitempty"`
	Presence string         `json:"presence"`
	Person   string         `json:"person"`
	You      bool           `json:"you,omitempty"`
}

// MessageLine is a table message in an owner's view.
type MessageLine struct {
	ID string `json:"id"`
	At string `json:"at"`
	// Direction is from (to a session here) or to (from one).
	Direction string `json:"direction"`
	From      string `json:"from"`
	To        string `json:"to"`
	// FromName and ToName are the sides' display names when known; a reader
	// shows the name, else the handle.
	FromName string `json:"fromName,omitempty"`
	ToName   string `json:"toName,omitempty"`
	Person   string `json:"person"`
	State    string `json:"state"`
	Thread   string `json:"thread"`
	Text     string `json:"text"`
}

// showMessages is how many messages Show lists.
const showMessages = 20

// List is every table of this Cuejack with its identity.
type List struct {
	Identity Identity `json:"identity"`
	Tables   []View   `json:"tables"`
}

// Identity reads this Cuejack's table identity, making the owner key at
// the first use.
func (r *Runtime) Identity(ctx context.Context) (Identity, error) {
	k, err := r.ownerKey()
	if err != nil {
		return Identity{}, err
	}
	s, err := r.store.Settings(ctx)
	if err != nil {
		return Identity{}, err
	}
	return Identity{Key: keyHex(k), Fingerprint: k.Fingerprint(), Relay: s.Relay()}, nil
}

// List reads every table.
func (r *Runtime) List(ctx context.Context) (List, error) {
	id, err := r.Identity(ctx)
	if err != nil {
		return List{}, err
	}
	tables, err := r.store.Tables(ctx)
	if err != nil {
		return List{}, err
	}
	out := List{Identity: id, Tables: []View{}}
	for _, t := range tables {
		v, err := r.view(ctx, t, id.Key)
		if err != nil {
			return List{}, err
		}
		out.Tables = append(out.Tables, v)
	}
	return out, nil
}

// Show reads one table by id or name.
func (r *Runtime) Show(ctx context.Context, ref string) (View, error) {
	t, err := r.resolve(ctx, ref)
	if err != nil {
		return View{}, err
	}
	k, err := r.ownerKey()
	if err != nil {
		return View{}, err
	}
	return r.show(ctx, t, keyHex(k), showMessages)
}

// Overview reads every table as Show does, with only its newest messages, for
// the owner's status. Without a table it makes no owner key and has no
// identity.
func (r *Runtime) Overview(ctx context.Context, messages int) (List, error) {
	tables, err := r.store.Tables(ctx)
	if err != nil || len(tables) == 0 {
		return List{Tables: []View{}}, err
	}
	id, err := r.Identity(ctx)
	if err != nil {
		return List{}, err
	}
	out := List{Identity: id, Tables: []View{}}
	for _, t := range tables {
		v, err := r.show(ctx, t, id.Key, messages)
		if err != nil {
			return List{}, err
		}
		out.Tables = append(out.Tables, v)
	}
	return out, nil
}

// show is a table's view with its seats and its newest limit messages.
func (r *Runtime) show(ctx context.Context, t task.Table, self string, limit int) (View, error) {
	v, err := r.view(ctx, t, self)
	if err != nil {
		return View{}, err
	}
	dir, persons, err := r.tableDirectory(ctx, t, true)
	if err != nil {
		return View{}, err
	}
	mine := false
	for _, s := range dir {
		mine = mine || s.Owner == self
	}
	if !mine {
		// A player whose link is down lists its own seats from its ledger.
		own, err := r.ownSeats(ctx, t.ID, self, true)
		if err != nil {
			return View{}, err
		}
		dir = append(own, dir...)
	}
	v.Seats = []SeatView{}
	for _, s := range dir {
		sv := SeatView{Handle: s.Handle, Name: shown(s), Harness: s.Harness, Presence: s.Presence, Person: persons[s.Owner], You: s.Owner == self}
		if !sv.You {
			sv.Handle = Qualified(s.Handle, t.ID)
		}
		v.Seats = append(v.Seats, sv)
	}
	list, err := r.store.TableMessages(ctx, t.ID, limit)
	if err != nil {
		return View{}, err
	}
	v.Messages = []MessageLine{}
	for _, m := range list {
		text := m.Body
		if i := strings.IndexAny(text, "\r\n"); i >= 0 {
			text = text[:i] + " ..."
		}
		if len(text) > 200 {
			text = strings.ToValidUTF8(text[:200], "") + " ..."
		}
		fromName, _ := task.Shown(m.FromName, m.From)
		toName, _ := task.Shown(m.ToName, m.To)
		v.Messages = append(v.Messages, MessageLine{ID: m.ID, At: m.CreatedAt, Direction: m.TableDir, From: m.From, To: m.To,
			FromName: string(fromName), ToName: string(toName), Person: m.TablePerson, State: m.State, Thread: m.Thread, Text: text})
	}
	return v, nil
}

// resolve finds a table by id, or by a name only one table has.
func (r *Runtime) resolve(ctx context.Context, ref string) (task.Table, error) {
	tables, err := r.store.Tables(ctx)
	if err != nil {
		return task.Table{}, err
	}
	var found []task.Table
	for _, t := range tables {
		if t.ID == ref {
			return t, nil
		}
		if t.Name == ref {
			found = append(found, t)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return task.Table{}, fail(NotFound, "no table %q; cuejack table list shows the tables", ref)
	}
	return task.Table{}, fail(Conflict, "%d tables are named %q; give the table id", len(found), ref)
}

func person(name, key, self string, connected bool) Person {
	return Person{Name: name, Key: key, Fingerprint: Fingerprint(key), Connected: connected, You: key == self}
}

// view builds a table's view: the host's from its ledger and live links,
// a player's from its copy and its link.
func (r *Runtime) view(ctx context.Context, t task.Table, self string) (View, error) {
	v := View{ID: t.ID, Name: t.Name, Role: t.Role, ExpiresAt: t.ExpiresAt, Players: []Person{}}
	if t.Role == "host" {
		v.Host = person(t.HostName, t.HostKey, self, true)
		players, err := r.store.TablePlayers(ctx, t.ID)
		if err != nil {
			return View{}, err
		}
		r.mu.Lock()
		for _, p := range players {
			v.Players = append(v.Players, person(p.Name, p.Key, self, r.hosted[t.ID][p.Key] != nil))
		}
		r.mu.Unlock()
		invs, err := r.store.TableInvitations(ctx, t.ID)
		if err != nil {
			return View{}, err
		}
		for _, i := range invs {
			v.Invitations = append(v.Invitations, InvitationView{ID: i.ID, Reusable: i.Reusable, Uses: i.Uses, ExpiresAt: i.ExpiresAt})
		}
		// The host's link is its room at the relay.
		r.mu.Lock()
		m := r.rooms[t.ID]
		r.mu.Unlock()
		if m != nil {
			v.Link = m.view()
		}
		return v, nil
	}
	v.Host = person(t.HostName, t.HostKey, self, false)
	v.Link = &LinkView{}
	r.mu.Lock()
	if l := r.joined[t.ID]; l != nil {
		l.mu.Lock()
		v.Link.Connected, v.Link.Error = l.connected, l.lastErr
		if !l.since.IsZero() {
			v.Link.Since = task.Stamp(l.since)
		}
		if l.info != nil {
			v.Host.Connected = l.connected
			for _, m := range l.info.Players {
				v.Players = append(v.Players, person(m.Name, m.Key, self, m.Connected))
			}
		}
		l.mu.Unlock()
	}
	r.mu.Unlock()
	return v, nil
}

// CreateRequest makes a hosted table. ExpiresSeconds is a temporary
// table's duration; 0 makes a durable one.
type CreateRequest struct {
	Name           string `json:"name"`
	As             string `json:"as"`
	ExpiresSeconds int64  `json:"expiresSeconds,omitempty"`
}

// Create makes a table that this Cuejack hosts.
func (r *Runtime) Create(ctx context.Context, in CreateRequest) (View, error) {
	if !task.DisplayNameValid(in.Name) || !task.DisplayNameValid(in.As) {
		return View{}, fail(Invalid, "a table name and your name are 1 to 40 characters on one line, without space at either end")
	}
	expires := time.Duration(in.ExpiresSeconds) * time.Second
	if in.ExpiresSeconds != 0 && (expires < MinDuration || expires > MaxDuration) {
		return View{}, fail(Invalid, "a temporary table lasts 1 hour to 30 days")
	}
	if _, err := r.relayURL(ctx); err != nil {
		return View{}, err
	}
	k, err := r.ownerKey()
	if err != nil {
		return View{}, err
	}
	t := task.Table{Name: in.Name, HostKey: keyHex(k), HostName: in.As, SelfName: in.As}
	if expires != 0 {
		t.ExpiresAt = task.Stamp(r.now().Add(expires))
	}
	t, err = r.store.CreateTable(ctx, t)
	if errors.Is(err, task.ErrTableFull) {
		return View{}, fail(Conflict, "this Cuejack hosts %d tables, the most it may; close one first", task.MaxHostedTables)
	}
	if err != nil {
		return View{}, err
	}
	// The owner sees whether the room opened.
	if m := r.openRoom(t.ID); m != nil {
		select {
		case <-m.tried:
		case <-ctx.Done():
		case <-time.After(admitTimeout):
		}
	}
	r.poke()
	return r.view(ctx, t, keyHex(k))
}

// hosted reads a table this Cuejack hosts.
func (r *Runtime) hostedTable(ctx context.Context, ref string) (task.Table, error) {
	t, err := r.resolve(ctx, ref)
	if err == nil && t.Role != "host" {
		err = fail(Conflict, "table %q is hosted by %s, not by you", t.Name, t.HostName)
	}
	return t, err
}

// InviteRequest makes an invitation. ExpiresSeconds 0 is
// DefaultInvitation.
type InviteRequest struct {
	Reusable       bool  `json:"reusable,omitempty"`
	ExpiresSeconds int64 `json:"expiresSeconds,omitempty"`
}

// Invitation is a new invitation with its code.
type Invitation struct {
	Code      string `json:"code"`
	ID        string `json:"id"`
	Table     string `json:"table"`
	Reusable  bool   `json:"reusable"`
	ExpiresAt string `json:"expiresAt"`
}

// Invite makes an invitation to a hosted table. It needs the relay; an
// invitation ends no later than its table.
func (r *Runtime) Invite(ctx context.Context, ref string, in InviteRequest) (Invitation, error) {
	expires := time.Duration(in.ExpiresSeconds) * time.Second
	if in.ExpiresSeconds != 0 && (expires < MinDuration || expires > MaxDuration) {
		return Invitation{}, fail(Invalid, "an invitation lasts 1 hour to 30 days")
	}
	t, err := r.hostedTable(ctx, ref)
	if err != nil {
		return Invitation{}, err
	}
	base, err := r.relayURL(ctx)
	if err != nil {
		return Invitation{}, err
	}
	k, err := r.ownerKey()
	if err != nil {
		return Invitation{}, err
	}
	now := r.now()
	end := now.Add(cmpDuration(expires, DefaultInvitation))
	if at, err := time.Parse(time.RFC3339Nano, t.ExpiresAt); err == nil && end.After(at) {
		end = at
	}
	if !end.After(now) {
		r.poke()
		return Invitation{}, fail(Conflict, "table %q expired", t.Name)
	}
	s, err := newSecret()
	if err != nil {
		return Invitation{}, err
	}
	inv, err := r.store.CreateTableInvitation(ctx, t.ID, secretHash(s), in.Reusable, end, now)
	switch {
	case errors.Is(err, task.ErrTableExpired):
		r.poke()
		return Invitation{}, fail(Conflict, "table %q expired", t.Name)
	case errors.Is(err, task.ErrTableFull):
		return Invitation{}, fail(Conflict, "table %q has %d open invitations, the most it may", t.Name, task.MaxTableInvitations)
	case err != nil:
		return Invitation{}, err
	}
	code := Code{Relay: base, Room: connector.RoomID(roomSecret(k, t.ID)), Key: keyHex(k), Secret: s, Expires: inv.ExpiresAt}
	return Invitation{Code: code.String(), ID: inv.ID, Table: t.ID, Reusable: inv.Reusable, ExpiresAt: inv.ExpiresAt}, nil
}

func cmpDuration(d, otherwise time.Duration) time.Duration {
	if d == 0 {
		return otherwise
	}
	return d
}

// Kick takes a player out of a hosted table, records its key so that no
// invitation admits it to this table again, and ends its link. player is a
// key, a fingerprint, or a name only one player has.
func (r *Runtime) Kick(ctx context.Context, ref, player string) (View, error) {
	t, err := r.hostedTable(ctx, ref)
	if err != nil {
		return View{}, err
	}
	players, err := r.store.TablePlayers(ctx, t.ID)
	if err != nil {
		return View{}, err
	}
	var found []task.TablePlayer
	for _, p := range players {
		if p.Key == player || Fingerprint(p.Key) == player || p.Name == player {
			found = append(found, p)
		}
	}
	switch {
	case len(found) == 0:
		return View{}, fail(NotFound, "no player %q at table %q", player, t.Name)
	case len(found) > 1:
		return View{}, fail(Conflict, "%d players at table %q are named %q; give the fingerprint", len(found), t.Name, player)
	}
	key := found[0].Key
	if err := r.store.RemoveTablePlayer(ctx, t.ID, key, true); err != nil && !errors.Is(err, task.ErrNotAtTable) {
		return View{}, err
	}
	r.dropSeats(t.ID, key)
	r.endLink(t.ID, key, reasonKicked)
	r.broadcast(ctx, t.ID)
	return r.view(ctx, t, t.HostKey)
}

// Close breaks up a hosted table now.
func (r *Runtime) Close(ctx context.Context, ref string) (View, error) {
	t, err := r.hostedTable(ctx, ref)
	if err != nil {
		return View{}, err
	}
	v, err := r.view(ctx, t, t.HostKey)
	if err != nil {
		return View{}, err
	}
	if err := r.breakUp(ctx, t.ID, reasonClosed); err != nil {
		return View{}, fail(Unavailable, "table %q is not closed: its records could not be deleted (%v); its players stay connected", t.Name, err)
	}
	return v, nil
}

// breakUp deletes a hosted table with its roster and invitations, then, only
// once the delete committed, tells its connected players and ends their
// links, and then closes its room. A failed delete is returned and nobody is
// told.
func (r *Runtime) breakUp(ctx context.Context, id, reason string) error {
	if err := r.store.DeleteTable(ctx, id); err != nil && !errors.Is(err, task.ErrNotFound) {
		return err
	}
	r.mu.Lock()
	links := r.hosted[id]
	m := r.rooms[id]
	delete(r.hosted, id)
	delete(r.seats, id)
	delete(r.lastDir, id)
	r.mu.Unlock()
	r.limits.drop(id)
	for _, l := range links {
		l.finish(frame{Op: opEnd, Table: id, Reason: reason})
	}
	// The room closes after every channel it serves answered and ended:
	// the players' last messages, those of links a kick, leave or
	// replacement ended just before, and the refusal of a hello or join
	// read before the delete, so they go out before the relay closes the
	// players' sockets. A channel that does not end within sendTimeout
	// does not hold it.
	go func() {
		if m != nil {
			select {
			case <-m.settled():
			case <-time.After(sendTimeout):
			}
		}
		r.closeRoom(id)
	}()
	return nil
}
