package task

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
)

// Wakes tell the executor driver what may need it. Every committed
// transaction that inserts, updates or deletes a row the driver reads for a
// session wakes that session's context: triggers record the context in the
// transaction itself, whatever statement wrote the row, and inTx publishes
// after the commit. A change that may let a task waiting for its workspace
// start (an attempt's phase, a task's state, start or cancel request) wakes
// every context of the workspace, and a change of the settings every
// context. WakeSessions is woken when the sessions to drive or the
// workspaces to clean up may have changed.
const WakeSessions = "sessions"

// WakeDelivery signals a committed change of a push delivery address.
const WakeDelivery = "delivery"

// WakeSchedules signals a committed change of a schedule: the timer reads
// its next dues again.
const WakeSchedules = "schedules"

// WakeCommit signals every commit that changed a row, whatever it changed. A
// wait on what no narrower key covers listens to it, so no list of tables can
// leave one out.
const WakeCommit = "commit"

// wakeAll wakes every key.
const wakeAll = "*"

// OriginatorWake is the wake key of an originator's pull poll:
// a committed change of what a poll of that originator reads wakes it.
func OriginatorWake(originator string) string { return originatorKey + originator }

const originatorKey = "originator:"

// wakeOriginators lists the changes that wake an originator's poll: its
// notices, the peer messages they carry, its digests, owner inputs and
// stops, its sessions' roster state and its waiter. A settings change wakes
// every key (wakeContexts). update names the columns an update must touch,
// all when empty; when, if set, must hold. What a poll itself writes while
// it finds nothing (a waiter's seen_at, a notice's handed_at, a roster
// sighting) is left out, so a poll never wakes itself. key selects the
// originator ids; X is NEW or OLD.
var wakeOriginators = []struct{ table, update, when, key string }{
	{"notices", "acked_at,superseded_at,route_version,originator", "", "SELECT X.originator"},
	{"peer_messages", "", "", "SELECT originator FROM main.notices WHERE message_id=X.id"},
	{"digests", "", "", "SELECT X.originator"},
	{"owner_inputs", "", "", "SELECT X.originator"},
	{"owner_stops", "", "", "SELECT X.originator"},
	{"agents", "state", "NEW.state IS NOT OLD.state", "SELECT X.originator"},
	{"originators", "waiter,released_at,incarnation", "", "SELECT X.id"},
}

// wakeContexts maps each table the driver reads for a session to the context
// of a row; X is NEW or OLD. A row whose context cannot be found wakes none
// (NULL), so a trigger never fails the write that fired it.
var wakeContexts = []struct{ table, context string }{
	{"sessions", "X.context_id"},
	{"contexts", "X.id"},
	{"tasks", "X.context_id"},
	{"attempts", "(SELECT context_id FROM main.sessions WHERE id=X.session_id)"},
	{"approvals", "(SELECT context_id FROM main.sessions WHERE id=X.session_id)"},
	{"questions", "(SELECT context_id FROM main.sessions WHERE id=X.session_id)"},
	{"messages", "(SELECT context_id FROM main.tasks WHERE id=X.task_id)"},
	{"settings", "'" + wakeAll + "'"},
}

// wakeWorkspaces lists the changes that wake every context of the row's
// context's workspace: the columns a workspace wait reads (waiting).
var wakeWorkspaces = []struct{ table, update, context string }{
	{"attempts", "phase", "(SELECT context_id FROM main.sessions WHERE id=X.session_id)"},
	{"tasks", "state,start,cancel_requested", "X.context_id"},
	// A session's own cycle: a swarm member's holds its workspace.
	{"sessions", "cycle_since", "X.context_id"},
}

// workspaceKey marks a recorded context whose workspace's contexts all wake.
const workspaceKey = "workspace:"

// wakeSessions lists the changes that may change the sessions to drive (a
// new session, one closing or closed) or the workspaces to clean up (a
// context ending, a workspace changing state or forced): the columns
// WorkspaceCleanups and ActiveSessions read.
var wakeSessions = []struct{ table, update string }{
	{"sessions", "state"},
	{"contexts", "closed,workspace_id"},
	{"workspaces", "state,force"},
}

// statusMarks lists the changes the status shows: each counts once per row
// on the connection that writes it, whatever statement wrote the row, so
// StatusMark reads a count instead of the tables. update names the columns,
// changed when the change counts and delete when a deleted row counts
// (always when empty); with onlyUpdates only updates count. Left out:
// activity lines, and what moves on every poll or read (a waiter's seen_at,
// an observation the daemon records while it reads a session, a device's
// last use), so building a snapshot does not count. A task's state change
// records an event; a host condition's start and end each record an event
// too.
var statusMarks = []struct {
	table, update, changed, delete string
	onlyUpdates                    bool
}{
	// Retention deletes old events; only the newest one's deletion counted
	// in the max(sequence) this replaces.
	{"events", "", "", "OLD.sequence>COALESCE((SELECT max(sequence) FROM main.events),0)", false},
	{"approvals", "state,decision", "NEW.state IS NOT OLD.state OR NEW.decision IS NOT OLD.decision", "", false},
	{"workspaces", "updated_at", "NEW.updated_at IS NOT OLD.updated_at", "", false},
	{"contexts", "closed", "NEW.closed IS NOT OLD.closed", "", false},
	// A session's report: observed_at of an entry with a generation.
	{"agents", "updated_at,state,generation,observed_at", "NEW.updated_at IS NOT OLD.updated_at OR NEW.state IS NOT OLD.state OR " +
		"(NEW.generation<>'') IS NOT (OLD.generation<>'') OR (NEW.generation<>'' AND NEW.observed_at IS NOT OLD.observed_at)", "", false},
	{"originators", "updated_at", "NEW.updated_at IS NOT OLD.updated_at", "", false},
	{"provider_limits", "updated_at", "NEW.updated_at IS NOT OLD.updated_at", "", false},
	{"devices", "revoked_at,relay_key", "NEW.revoked_at IS NOT OLD.revoked_at OR NEW.relay_key IS NOT OLD.relay_key", "", false},
	{"relay_key_requests", "confirmed_at,created_at", "NEW.confirmed_at IS NOT OLD.confirmed_at OR NEW.created_at IS NOT OLD.created_at", "", false},
	// A semantic plan change and a host condition's new reason.
	{"tasks", "plan_revision", "NEW.plan_revision IS NOT OLD.plan_revision", "", true},
	{"sessions", "unreachable", "NEW.unreachable IS NOT OLD.unreachable", "", true},
}

// wakeSchema is per connection: temporary triggers fill a temporary table
// that commit drains in the same transaction, so a rolled back write wakes
// nothing. It leaves the connection for reads alone (writable).
func wakeSchema() string {
	var b strings.Builder
	b.WriteString("PRAGMA query_only=OFF;\nCREATE TEMP TABLE IF NOT EXISTS wakes(key TEXT);\n")
	trigger := func(name, event, table, value string) {
		fmt.Fprintf(&b, "CREATE TEMP TRIGGER IF NOT EXISTS %s AFTER %s ON main.%s BEGIN INSERT INTO temp.wakes VALUES(%s); END;\n",
			name, event, table, value)
	}
	for _, w := range wakeContexts {
		trigger("wake_"+w.table+"_insert", "INSERT", w.table, strings.ReplaceAll(w.context, "X.", "NEW."))
		trigger("wake_"+w.table+"_update", "UPDATE", w.table, strings.ReplaceAll(w.context, "X.", "NEW."))
		trigger("wake_"+w.table+"_delete", "DELETE", w.table, strings.ReplaceAll(w.context, "X.", "OLD."))
	}
	for _, w := range wakeWorkspaces {
		value := func(row string) string {
			return "'" + workspaceKey + "'||" + strings.ReplaceAll(w.context, "X.", row+".")
		}
		trigger("wake_workspace_"+w.table+"_insert", "INSERT", w.table, value("NEW"))
		trigger("wake_workspace_"+w.table+"_update", "UPDATE OF "+w.update, w.table, value("NEW"))
		trigger("wake_workspace_"+w.table+"_delete", "DELETE", w.table, value("OLD"))
	}
	for _, w := range wakeSessions {
		key := "'" + WakeSessions + "'"
		trigger("wake_sessions_"+w.table+"_insert", "INSERT", w.table, key)
		trigger("wake_sessions_"+w.table+"_update", "UPDATE OF "+w.update, w.table, key)
		trigger("wake_sessions_"+w.table+"_delete", "DELETE", w.table, key)
	}
	for _, w := range wakeOriginators {
		for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
			row, when, on := "NEW.", "", event
			if event == "DELETE" {
				row = "OLD."
			}
			if event == "UPDATE" {
				if w.update != "" {
					on += " OF " + w.update
				}
				if w.when != "" {
					when = " WHEN " + w.when
				}
			}
			key := strings.Replace(strings.ReplaceAll(w.key, "X.", row), "SELECT ", "SELECT '"+originatorKey+"'||", 1)
			fmt.Fprintf(&b, "CREATE TEMP TRIGGER IF NOT EXISTS wake_originator_%s_%s AFTER %s ON main.%s%s BEGIN INSERT INTO temp.wakes %s; END;\n",
				w.table, strings.ToLower(event), on, w.table, when, key)
		}
	}
	for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
		trigger("wake_schedules_"+strings.ToLower(event), event, "schedules", "'"+WakeSchedules+"'")
	}
	// The connection's identity and its count of status changes for
	// StatusMark: a value of PRAGMA data_version means something only on
	// its connection.
	b.WriteString("CREATE TEMP TABLE IF NOT EXISTS connection(id BLOB NOT NULL, status INTEGER NOT NULL DEFAULT 0);\n" +
		"INSERT INTO temp.connection(id) SELECT randomblob(8) WHERE NOT EXISTS(SELECT 1 FROM temp.connection);\n")
	for _, m := range statusMarks {
		count := func(name, event, when string) {
			if when != "" {
				when = " WHEN " + when
			}
			fmt.Fprintf(&b, "CREATE TEMP TRIGGER IF NOT EXISTS status_%s_%s AFTER %s ON main.%s%s BEGIN UPDATE temp.connection SET status=status+1; END;\n",
				m.table, name, event, m.table, when)
		}
		if !m.onlyUpdates {
			count("insert", "INSERT", "")
			count("delete", "DELETE", m.delete)
		}
		if m.update != "" {
			count("update", "UPDATE OF "+m.update, m.changed)
		}
	}
	b.WriteString("CREATE TEMP TRIGGER IF NOT EXISTS wake_delivery_insert AFTER INSERT ON main.originators " +
		"WHEN NEW.address != '{}' BEGIN INSERT INTO temp.wakes VALUES('" + WakeDelivery + "'); END;\n")
	b.WriteString("CREATE TEMP TRIGGER IF NOT EXISTS wake_delivery_update AFTER UPDATE OF address ON main.originators " +
		"WHEN NEW.address != OLD.address BEGIN INSERT INTO temp.wakes VALUES('" + WakeDelivery + "'); END;\n")
	b.WriteString("PRAGMA query_only=ON;\n")
	return b.String()
}

// ledgerDriver is the SQLite driver of ledgers: each connection it opens to
// a ledger at the current version gets the wake triggers, so a connection
// the pool replaces records wakes like the first. Open installs them on a
// ledger it migrates.
var ledgerDriver = func() string {
	d := &sqlite.Driver{}
	d.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, _ string) error {
		rows, err := conn.QueryContext(context.Background(), `PRAGMA user_version`, nil)
		if err != nil {
			return err
		}
		v := make([]driver.Value, 1)
		err = rows.Next(v)
		rows.Close()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if version, ok := v[0].(int64); !ok || version != int64(ledgerVersion()) {
			return nil
		}
		_, err = conn.ExecContext(context.Background(), wakeSchema(), nil)
		return err
	})
	const name = "cuejack-ledger"
	sql.Register(name, d)
	return name
}()

// drainWakes reads and clears the keys the transaction's writes recorded,
// with the contexts of each recorded workspace.
func drainWakes(ctx context.Context, q querier, drain *sql.Stmt) ([]string, error) {
	var keys []string
	var workspaces []any
	err := each(drain.QueryContext(ctx))(func(key string) {
		if id, ok := strings.CutPrefix(key, workspaceKey); ok {
			workspaces = append(workspaces, id)
		} else {
			keys = append(keys, key)
		}
	})
	if err != nil || len(workspaces) == 0 {
		return keys, err
	}
	in := strings.TrimSuffix(strings.Repeat("?,", len(workspaces)), ",")
	err = each(q.QueryContext(ctx, `SELECT DISTINCT c.id FROM contexts r JOIN contexts c ON c.id=r.id OR c.workspace_id=r.workspace_id
WHERE r.id IN (`+in+`)`, workspaces...))(func(id string) { keys = append(keys, id) })
	return keys, err
}

// drainQuery takes the recorded keys; newStore prepares it once.
const drainQuery = `DELETE FROM temp.wakes RETURNING key`

// changesQuery counts the rows that the connection changed so far.
const changesQuery = `SELECT total_changes()`

// each calls fn with each non-NULL value of a one-column result.
func each(rows *sql.Rows, err error) func(fn func(string)) error {
	return func(fn func(string)) error {
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v sql.NullString
			if err := rows.Scan(&v); err != nil {
				return err
			}
			if v.Valid {
				fn(v.String)
			}
		}
		return rows.Err()
	}
}

// Signal wakes key's subscribers for a change outside the ledger (a
// request held in memory).
func (s *Store) Signal(key string) { s.wakes.publish([]string{key}) }

// wakes holds each key's subscribers. A subscriber's channel holds one
// token: a wake while one is pending merges with it, and a wake after its
// receiver took the token leaves another, so a wake is never lost.
type wakes struct {
	mu   sync.Mutex
	subs map[string]map[chan struct{}]bool
}

// Wake returns a channel that receives after a committed transaction changed
// what the driver reads for key (a context id, or WakeSessions), and a
// function that ends the subscription.
func (s *Store) Wake(key string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	w := &s.wakes
	w.mu.Lock()
	if w.subs == nil {
		w.subs = map[string]map[chan struct{}]bool{}
	}
	if w.subs[key] == nil {
		w.subs[key] = map[chan struct{}]bool{}
	}
	w.subs[key][ch] = true
	w.mu.Unlock()
	return ch, func() {
		w.mu.Lock()
		delete(w.subs[key], ch)
		if len(w.subs[key]) == 0 {
			delete(w.subs, key)
		}
		w.mu.Unlock()
	}
}

// A Wait says what Await waits for.
type Wait struct {
	// Key is the wake that asks for a read; Urgent, when set, one that no gap
	// delays.
	Key, Urgent string
	// Gap is the least time between two reads, however many wakes come.
	Gap time.Duration
	// Until ends the wait; zero waits until ctx ends.
	Until time.Time
}

// A Look is one read of a wait.
type Look struct {
	// Last: the wait's time is up, so what this read finds is the answer.
	Last bool
	// Again, set by the read, asks for a read then, also without a wake.
	Again time.Time
}

// Await is the one loop of a wait on the ledger: it calls read until it is done
// or fails, and returns its value. It subscribes before the first read, so no
// change after that read is lost, and always reads once more when Until has
// come, so no change before it is either. It reads no more often than a loop
// that sleeps Gap between two reads: the gap comes first, then the wake, so a
// burst makes one read. Its own error is ctx's.
func Await[T any](ctx context.Context, s *Store, w Wait, read func(*Look) (value T, done bool, err error)) (T, error) {
	wake, stop := s.Wake(w.Key)
	defer stop()
	var urgent <-chan struct{}
	if w.Urgent != "" {
		var stop func()
		urgent, stop = s.Wake(w.Urgent)
		defer stop()
	}
	for {
		l := Look{Last: !w.Until.IsZero() && !time.Now().Before(w.Until)}
		v, done, err := read(&l)
		if err != nil || done || l.Last {
			return v, err
		}
		due := Soonest(w.Until, l.Again)
		if skip, err := sleep(ctx, Soonest(due, time.Now().Add(w.Gap)), nil, urgent); err != nil {
			return v, err
		} else if !skip {
			if _, err := sleep(ctx, due, wake, urgent); err != nil {
				return v, err
			}
		}
	}
}

// Soonest is the earlier of two times; zero is never.
func Soonest(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

// sleep ends at until, unless it is zero, or by a wake, and says if that was the
// urgent one.
func sleep(ctx context.Context, until time.Time, wake, urgent <-chan struct{}) (skip bool, _ error) {
	var due <-chan time.Time
	if !until.IsZero() {
		t := time.NewTimer(time.Until(until))
		defer t.Stop()
		due = t.C
	}
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-urgent:
		return true, nil
	case <-wake:
	case <-due:
	}
	return false, nil
}

func (w *wakes) publish(keys []string) {
	if len(keys) == 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	signal := func(subs map[chan struct{}]bool) {
		for ch := range subs {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	if slices.Contains(keys, wakeAll) {
		for _, subs := range w.subs {
			signal(subs)
		}
		return
	}
	for _, k := range keys {
		signal(w.subs[k])
	}
}
