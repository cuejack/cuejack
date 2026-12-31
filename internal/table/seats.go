package table

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// seatEvery is how often a player sends its seats and the host checks its own
// seats' presence.
const seatEvery = 30 * time.Second

// Local describes this owner's own sessions for their cards: the service
// observes them live. Without it the roster's last record is used.
type Local interface {
	Describe(ctx context.Context, handles []string) map[string]SeatInfo
}

// SeatInfo is what a card shows of a session.
type SeatInfo struct {
	// Name is the seat's recorded name: a card carries it, and each Cuejack
	// shows the name it makes from it.
	Name              task.RecordedName
	Harness, Presence string
}

// SetLocal gives the runtime its source of presence. It is called before
// Start.
func (r *Runtime) SetLocal(l Local) { r.local = l }

// describe makes the cards of this owner's seats at a table; live asks
// Local for presence, else the roster's last record gives it (a send's
// checks need only who is seated).
func (r *Runtime) describe(ctx context.Context, seats []task.Seat, owner string, live bool) []seat {
	handles := make([]string, 0, len(seats))
	for _, s := range seats {
		handles = append(handles, s.Handle)
	}
	var seen map[string]SeatInfo
	if live && r.local != nil && len(handles) > 0 {
		seen = r.local.Describe(ctx, handles)
	}
	out := make([]seat, 0, len(seats))
	for _, h := range handles {
		info, ok := seen[h]
		if !ok {
			info = SeatInfo{Presence: PresenceOffline}
			if a, err := r.store.AgentByHandle(ctx, h); err == nil {
				info.Name, info.Harness = a.Name, a.Harness
				if a.State == task.AgentActive {
					info.Presence = PresenceIdle
				}
			}
		}
		if info.Presence != PresenceIdle && info.Presence != PresenceWorking {
			info.Presence = PresenceOffline
		}
		if !harnessRe.MatchString(info.Harness) {
			info.Harness = ""
		}
		if !seatHandle.MatchString(h) {
			continue
		}
		out = append(out, seat{Handle: h, Name: cardName(info.Name), Harness: info.Harness, Presence: info.Presence, Owner: owner})
	}
	return out
}

// ownSeats are this owner's seats at a table with their cards.
func (r *Runtime) ownSeats(ctx context.Context, table, owner string, live bool) ([]seat, error) {
	seats, err := r.store.TableSeats(ctx, table)
	if err != nil {
		return nil, err
	}
	return r.describe(ctx, seats, owner, live), nil
}

func cards(table string, seats []seat) []AgentCard {
	out := make([]AgentCard, 0, len(seats))
	for _, s := range seats {
		out = append(out, s.card(table))
	}
	return out
}

// directory is every seat at a hosted table: the host's own, then each
// player's as it last sent them, offline while it is not connected. A handle
// that an earlier seat holds is left out, so a qualified handle names one
// seat.
func (r *Runtime) directory(ctx context.Context, t task.Table, live bool) ([]seat, error) {
	out, err := r.ownSeats(ctx, t.ID, t.HostKey, live)
	if err != nil {
		return nil, err
	}
	players, err := r.store.TablePlayers(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, s := range out {
		taken[s.Handle] = true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range players {
		connected := r.hosted[t.ID][p.Key] != nil
		for _, s := range r.seats[t.ID][p.Key] {
			if taken[s.Handle] {
				continue
			}
			taken[s.Handle] = true
			s.Owner = p.Key
			if !connected {
				s.Presence = PresenceOffline
			}
			out = append(out, s)
		}
	}
	return out, nil
}

// broadcastDirectory sends a hosted table's directory to its connected
// players when it changed since the last one sent, or always with force.
func (r *Runtime) broadcastDirectory(ctx context.Context, id string, force bool) {
	t, err := r.store.Table(ctx, id)
	if err != nil || t.Role != "host" {
		return
	}
	dir, err := r.directory(ctx, t, true)
	if err != nil {
		return
	}
	f := frame{Op: opDirectory, Table: id, Cards: cards(id, dir)}
	sum := string(encode(f))
	r.mu.Lock()
	if !force && r.lastDir[id] == sum {
		r.mu.Unlock()
		return
	}
	r.lastDir[id] = sum
	links := make([]*hostLink, 0, len(r.hosted[id]))
	for _, l := range r.hosted[id] {
		links = append(links, l)
	}
	r.mu.Unlock()
	for _, l := range links {
		l.enqueue(f)
	}
}

// seatLoop refreshes the presence the table shows of this owner's seats
// every seatEvery: the host sends a changed directory, a player its seats.
func (r *Runtime) seatLoop(ctx context.Context) {
	tick := time.NewTicker(seatEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		r.refreshSeats(ctx)
	}
}

func (r *Runtime) refreshSeats(ctx context.Context) {
	tables, err := r.store.Tables(ctx)
	if err != nil {
		return
	}
	for _, t := range tables {
		if t.Role == "host" {
			r.broadcastDirectory(ctx, t.ID, false)
		} else {
			r.pushSeats(ctx, t.ID)
		}
	}
}

// pushSeats sends a joined table's host this owner's seats now.
func (r *Runtime) pushSeats(ctx context.Context, id string) {
	r.mu.Lock()
	l := r.joined[id]
	r.mu.Unlock()
	if l != nil {
		l.sendSeats(ctx)
	}
}

// seatsChanged tells the table that this owner's seats changed.
func (r *Runtime) seatsChanged(ctx context.Context, t task.Table) {
	if t.Role == "host" {
		r.broadcastDirectory(ctx, t.ID, false)
	} else {
		r.pushSeats(ctx, t.ID)
	}
}

// SeatsChanged tells every table that this Cuejack's seats changed
// outside Seat: a revoked grant's handles left theirs (remote-oauth.md).
func (r *Runtime) SeatsChanged(ctx context.Context) {
	tables, err := r.store.Tables(ctx)
	if err != nil {
		return
	}
	for _, t := range tables {
		r.seatsChanged(ctx, t)
	}
}

// Seat seats a session of this owner at a table, or with off takes it off.
// handle is the session's roster handle.
func (r *Runtime) Seat(ctx context.Context, ref, handle string, off bool) (View, error) {
	t, err := r.resolve(ctx, ref)
	if err != nil {
		return View{}, err
	}
	if off {
		err = r.store.UnseatAgent(ctx, t.ID, handle)
	} else if !seatHandle.MatchString(handle) {
		err = task.ErrNotFound
	} else {
		err = r.store.SeatAgent(ctx, t.ID, handle, r.now)
	}
	switch {
	case errors.Is(err, task.ErrNotSeated):
		return View{}, fail(NotFound, "%s is not seated at table %q", handle, t.Name)
	case errors.Is(err, task.ErrNotFound):
		return View{}, fail(NotFound, "no session %q on the roster; cuejack agent list shows the handles", handle)
	case errors.Is(err, task.ErrNotTarget):
		return View{}, fail(Invalid, "%s is an executor; only sessions take table messages", handle)
	case errors.Is(err, task.ErrTableFull):
		return View{}, fail(Conflict, "you seat %d sessions at table %q, the most you may", task.MaxTableSeats, t.Name)
	case errors.Is(err, task.ErrTableExpired):
		r.poke()
		return View{}, fail(Conflict, "table %q expired", t.Name)
	case err != nil:
		return View{}, err
	}
	r.seatsChanged(ctx, t)
	return r.Show(ctx, t.ID)
}

// shortTable is the part of a table id in a qualified handle.
func shortTable(id string) string {
	return strings.TrimPrefix(id, "tbl_")[:8]
}

// Qualified is a teammate's handle as this Cuejack shows it: the session's
// handle, '#' and the start of the table's id. A local handle has no '#', a
// paired machine's session has '@'.
func Qualified(handle, table string) string { return handle + "#" + shortTable(table) }

// IsQualified reports whether to has the form of a table teammate's
// handle.
func IsQualified(to string) bool {
	h, t, ok := strings.Cut(to, "#")
	return ok && seatHandle.MatchString(h) && len(t) == 8 && strings.Trim(t, "0123456789abcdef") == ""
}

// Teammate is a seated session of another owner, as the agents tool
// lists it.
type Teammate struct {
	Handle   string         `json:"handle"`
	Name     task.ShownName `json:"name"`
	Harness  string         `json:"harness,omitempty"`
	Presence string         `json:"presence"`
	Person   string         `json:"person"`
	Table    string         `json:"table"`
	TableID  string         `json:"tableId"`
}

// Teammates lists the seats of other owners at the tables where caller (a
// roster handle) is seated. A table whose link is down shows its teammates
// offline.
func (r *Runtime) Teammates(ctx context.Context, caller string) ([]Teammate, error) {
	k, err := r.ownerKey()
	if err != nil {
		return nil, err
	}
	self := keyHex(k)
	mine, err := r.store.TableSeats(ctx, "")
	if err != nil {
		return nil, err
	}
	out := []Teammate{}
	for _, st := range mine {
		if st.Handle != caller {
			continue
		}
		t, err := r.store.Table(ctx, st.TableID)
		if err != nil {
			continue
		}
		dir, persons, err := r.tableDirectory(ctx, t, true)
		if err != nil {
			return nil, err
		}
		for _, s := range dir {
			if s.Owner == self {
				continue
			}
			out = append(out, Teammate{Handle: Qualified(s.Handle, t.ID), Name: shown(s), Harness: s.Harness, Presence: s.Presence,
				Person: persons[s.Owner], Table: t.Name, TableID: t.ID})
		}
	}
	return out, nil
}

// tableDirectory is a table's seats as this Cuejack knows them, with the
// people's names by owner key: the host's directory, or the last one a
// player's host sent (offline while its link is down).
func (r *Runtime) tableDirectory(ctx context.Context, t task.Table, live bool) ([]seat, map[string]string, error) {
	persons := map[string]string{t.HostKey: t.HostName}
	if t.Role == "host" {
		players, err := r.store.TablePlayers(ctx, t.ID)
		if err != nil {
			return nil, nil, err
		}
		for _, p := range players {
			persons[p.Key] = p.Name
		}
		dir, err := r.directory(ctx, t, live)
		return dir, persons, err
	}
	r.mu.Lock()
	l := r.joined[t.ID]
	r.mu.Unlock()
	if l == nil {
		return nil, persons, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.info != nil {
		for _, m := range l.info.Players {
			persons[m.Key] = m.Name
		}
	}
	dir := append([]seat(nil), l.dir...)
	if !l.connected {
		for i := range dir {
			dir[i].Presence = PresenceOffline
		}
	}
	return dir, persons, nil
}

// readCards reads the cards of a directory or a player's seats; one that
// is not valid makes the whole message not valid.
func readCards(list []AgentCard, max int) ([]seat, bool) {
	if len(list) > max {
		return nil, false
	}
	out := make([]seat, 0, len(list))
	for _, c := range list {
		s, ok := seatOf(c)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func sameSeats(a, b []seat) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
