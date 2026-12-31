package task

import (
	"context"
	"database/sql"
	"errors"

	"github.com/cuejack/cuejack/internal/harness"
)

// handoffEvidence selects a digest whose text the ledger records as given to
// its session: a pull read got it (handed_at), the session's receipt confirmed
// a push (delivered), or the push transport answered the send without an error
// (sent).
const handoffEvidence = `(handed_at IS NOT NULL OR phase='delivered' OR sent=1)`

// handoffOrder is the order of a digest's handoff: the sequence of its first
// row under its id. A row without first_sequence is ordered by its own sequence,
// the only value the ledger has for it.
const handoffOrder = `COALESCE(first_sequence,sequence)`

// openState is a task that has not ended.
const openState = `state IN ('submitted','working','input-required')`

// bindingNative is the native id in a binding row's session key
// "<harness>:<native id>".
const bindingNative = `substr(session,instr(session,':')+1)`

// roleDigestSelect is the newest digests of one role with handoff
// evidence, at most ?2 (digests_handoff, TestSessionViewReadsUseIndexes).
const roleDigestSelect = `SELECT ` + digestRowColumns + ` FROM digests WHERE originator=?1 AND ` + handoffEvidence + ` ORDER BY ` + handoffOrder + ` DESC LIMIT ?2`

// openTasksSelect is one holder's open tasks, oldest first, at most ?2,
// each with the count of all of them, in one statement: the page and the
// count are one committed state, so a state change can neither show a
// task twice nor make the count disagree with the page
// (tasks_open_holder; the window count is taken before the limit).
const openTasksSelect = `SELECT ` + taskColumns + `,count(*) OVER () FROM tasks t WHERE COALESCE(t.route,t.originator)=?1 AND t.` + openState + ` ORDER BY t.sequence LIMIT ?2`

// shownSelect says whether a role has an open task or a handed digest.
const shownSelect = `SELECT EXISTS(SELECT 1 FROM tasks t WHERE COALESCE(t.route,t.originator)=?1 AND t.` + openState + `)
OR EXISTS(SELECT 1 FROM digests WHERE originator=?1 AND ` + handoffEvidence + `)`

// SessionViewQueries are the session view's own statements, for the test of
// their plans.
var SessionViewQueries = map[string]string{"digests": roleDigestSelect, "tasks": openTasksSelect, "settings": attemptSettingsSelect, "shown": shownSelect,
	"bindings": bindingsByNative, "entries": entriesByNative}

// RoleOmitScan bounds how many digests beyond those a role notices read takes
// items from are counted for its omitted count: past it the count is a lower
// bound.
const RoleOmitScan = 200

// RoleNotice is one notice handed to a role: the digest that carried it
// (its Notices left nil) and the notice as DigestEntries reads it.
type RoleNotice struct {
	Digest Digest
	Entry  DigestEntry
}

// RoleNotices is what RoleNoticesOf read of one role.
type RoleNotices struct {
	// Items are the newest notices handed to the role, newest digest
	// first and, within one, newest first.
	Items []RoleNotice
	// Omitted counts the members of the role's digests left out by the
	// item bound; OmittedAtLeast says the role has more digests than the
	// read counted (RoleOmitScan), so Omitted is a lower bound.
	Omitted        int
	OmittedAtLeast bool
	// Deleted sums the members that every digest the read examined lost with
	// their table: their text showed them, the read cannot.
	Deleted int
}

// RoleNoticesOf reads, in one read-only snapshot, the newest notices handed to
// role, at most items, and counts the members of at most RoleOmitScan more
// digests as omitted. It writes nothing.
func (s *Store) RoleNoticesOf(ctx context.Context, role string, items int) (RoleNotices, error) {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return RoleNotices{}, err
	}
	defer tx.Rollback()
	r := &entryReader{tx: tx}
	defer r.close()
	out, err := roleNotices(ctx, tx, r, role, items)
	if err != nil {
		return RoleNotices{}, err
	}
	return out, tx.Commit()
}

func roleNotices(ctx context.Context, tx readTx, r *entryReader, role string, items int) (RoleNotices, error) {
	var out RoleNotices
	rows, err := tx.QueryContext(ctx, roleDigestSelect, role, items+RoleOmitScan+1)
	if err != nil {
		return out, err
	}
	var digests []Digest
	for rows.Next() {
		d, err := scanDigest(rows)
		if err != nil {
			rows.Close()
			return out, err
		}
		digests = append(digests, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	// Each digest has at least one member when made, so items digests
	// fill the bound unless members went with their table; the scan
	// limit then only lowers the omitted count, said by OmittedAtLeast.
	if len(digests) > items+RoleOmitScan {
		digests, out.OmittedAtLeast = digests[:items+RoleOmitScan], true
	}
	for _, d := range digests {
		out.Deleted += d.Removed
		if len(out.Items) == items {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM digest_notices WHERE digest_id=?`, d.ID).Scan(&n); err != nil {
				return out, err
			}
			out.Omitted += n
			continue
		}
		ids, err := memberIDs(ctx, tx, d.ID)
		if err != nil {
			return out, err
		}
		// Newest first: the digest's last member is its newest.
		var entries []DigestEntry
		for i := len(ids) - 1; i >= 0; i-- {
			if len(out.Items)+len(entries) == items {
				out.Omitted += i + 1
				break
			}
			entries = append(entries, DigestEntry{NoticeID: ids[i]})
		}
		r.read(ctx, d.ID, entries)
		for _, e := range entries {
			out.Items = append(out.Items, RoleNotice{Digest: d, Entry: e})
		}
	}
	return out, nil
}

// OpenTasks is one holder's open tasks as OpenTasksOf read them.
type OpenTasks struct {
	// Tasks are the open tasks, oldest first, at most the read's limit;
	// Count is how many the holder has.
	Tasks []Task
	Count int
	// Settings are, by task id, the settings its current attempt reported
	// in effect when it accepted its turn; absent for a task whose current
	// attempt reported none yet, or that has no attempt. SettingsErr holds,
	// by task id, the failure of that read: only those settings are
	// unknown, the task is not.
	Settings    map[string]*TurnSettings
	SettingsErr map[string]error
}

// OpenTasksOf reads the open tasks that holder holds, oldest first, at most
// limit, and how many it holds, in one statement, then reads in the same
// read-only snapshot only what the session view shows of each.
func (s *Store) OpenTasksOf(ctx context.Context, holder string, limit int) (OpenTasks, error) {
	out := OpenTasks{Settings: map[string]*TurnSettings{}, SettingsErr: map[string]error{}}
	tx, err := s.db.begin(ctx)
	if err != nil {
		return OpenTasks{}, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, openTasksSelect, holder, limit)
	if err != nil {
		return OpenTasks{}, err
	}
	for rows.Next() {
		t, err := scanTask(andColumn{rows, &out.Count})
		if err != nil {
			rows.Close()
			return OpenTasks{}, err
		}
		out.Tasks = append(out.Tasks, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return OpenTasks{}, err
	}
	if s.afterOpenTasksPage != nil {
		s.afterOpenTasksPage()
	}
	for i := range out.Tasks {
		t, err := withOptions(ctx, tx, out.Tasks[i])
		if err == nil {
			t, err = withWaiting(ctx, tx, t)
		}
		if err != nil {
			return OpenTasks{}, err
		}
		out.Tasks[i] = t
		if t.AttemptID == "" {
			continue
		}
		switch ts, err := attemptSettings(ctx, tx, t.AttemptID); {
		case err != nil:
			out.SettingsErr[t.ID] = err
		case ts != nil:
			out.Settings[t.ID] = ts
		}
	}
	return out, tx.Commit()
}

// attemptSettingsSelect is one attempt's recorded settings, by its key.
const attemptSettingsSelect = `SELECT COALESCE(settings,'') FROM attempts WHERE id=?1`

// attemptSettings is the settings attempt id reported in effect when it
// accepted its turn; nil for an attempt that reported none or that the ledger
// does not have.
func attemptSettings(ctx context.Context, q querier, id string) (*TurnSettings, error) {
	var raw string
	err := q.QueryRowContext(ctx, attemptSettingsSelect, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return turnSettings(raw)
}

// andColumn scans a row of the task's columns and one more, into last.
type andColumn struct {
	row  scanner
	last any
}

func (r andColumn) Scan(dest ...any) error { return r.row.Scan(append(dest, r.last)...) }

// Shown says whether role has an open task or a digest with handoff evidence:
// what a session view listing shows.
func (s *Store) Shown(ctx context.Context, role string) (bool, error) {
	var shown bool
	err := s.db.QueryRowContext(ctx, shownSelect, role).Scan(&shown)
	return shown, err
}

// memberIDs are a digest's notice ids in its order.
func memberIDs(ctx context.Context, tx querier, id string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT dn.notice_id FROM digest_notices dn LEFT JOIN notices n ON n.id=dn.notice_id
WHERE dn.digest_id=? ORDER BY dn.position,n.sequence`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// SessionMatch is one role that a harness session id resolves to.
type SessionMatch struct {
	Harness string
	// Role is the stable originator id the session serves: its tasks and
	// digests carry it.
	Role string
	// Binding is the session's role binding: "" for a session that is its own
	// role, SessionBound or SessionRetired. Successor is the native id of the
	// session that continued a retired one.
	Binding   string
	Successor string
	// ServedBy is, for a retired session, the native id of the session
	// bound to its role now: the end of a chain of continuations, which
	// serves the role entry's handle and name.
	ServedBy string
	// Agent is the role's current session entry on the roster, nil for
	// none.
	Agent *Agent
}

// bindingsByNative are the binding rows whose session key names a native
// id (session_roles_native).
const bindingsByNative = `SELECT session,role,state,COALESCE(successor,'') FROM session_roles WHERE ` + bindingNative + `=?1 AND instr(session,':')>1`

// entriesByNative are the roles of the session entries of a native key
// (agents_session_native).
const entriesByNative = `SELECT DISTINCT harness,originator FROM agents WHERE native_key=?1 AND kind='session' AND originator<>''`

// SessionsByNative resolves a harness session id, as the harness gives it, to
// the roles it serves, in one read-only snapshot. More than one harness can
// give the same id; each is its own match.
func (s *Store) SessionsByNative(ctx context.Context, native string) ([]SessionMatch, error) {
	if native == "" || !short(native) {
		return nil, ErrInvalid
	}
	tx, err := s.db.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	type key struct{ harness, role string }
	seen := map[key]bool{}
	var out []SessionMatch
	rows, err := tx.QueryContext(ctx, bindingsByNative, native)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var session string
		var m SessionMatch
		if err := rows.Scan(&session, &m.Role, &m.Binding, &m.Successor); err != nil {
			rows.Close()
			return nil, err
		}
		m.Harness = session[:len(session)-len(native)-1]
		if m.Successor != "" {
			m.Successor = harness.SessionNative(m.Successor)
		}
		out = append(out, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, m := range out {
		seen[key{m.Harness, m.Role}] = true
	}
	rows, err = tx.QueryContext(ctx, entriesByNative, native)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var m SessionMatch
		if err := rows.Scan(&m.Harness, &m.Role); err != nil {
			rows.Close()
			return nil, err
		}
		if !seen[key{m.Harness, m.Role}] {
			seen[key{m.Harness, m.Role}] = true
			out = append(out, m)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Agent, err = currentAgent(ctx, tx, out[i].Role); err != nil {
			return nil, err
		}
		if out[i].Binding == SessionRetired {
			var bound string
			err := tx.QueryRowContext(ctx, `SELECT session FROM session_roles WHERE role=? AND state='bound'`, out[i].Role).Scan(&bound)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			out[i].ServedBy = harness.SessionNative(bound)
		}
	}
	return out, tx.Commit()
}
