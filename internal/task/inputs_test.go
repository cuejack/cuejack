package task

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"modernc.org/sqlite"
)

// inputSession registers a pull session and returns its handle.
func inputSession(t *testing.T, s *Store, native string) string {
	t.Helper()
	ctx := context.Background()
	if _, err := s.RegisterWaiter(ctx, "claude:"+native, "w1", claudeAgent(native, "/work")); err != nil {
		t.Fatal(err)
	}
	list, err := s.AgentsOf(ctx, "claude:"+native)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	return list[0].Handle
}

// inputIn records an input to handle and moves it to state.
func inputIn(t *testing.T, s *Store, handle, key, state string) OwnerInput {
	t.Helper()
	ctx := context.Background()
	in, _, err := s.RecordInput(ctx, OwnerInput{Key: key, To: handle, Text: "text " + key})
	if err != nil {
		t.Fatal(err)
	}
	switch state {
	case InputRecorded:
	case InputRefused:
		if ok, err := s.RefuseInput(ctx, in.ID, "no"); err != nil || !ok {
			t.Fatal(ok, err)
		}
	default:
		if ok, err := s.ClaimInput(ctx, in.ID); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if state == InputDelivered {
			if ok, err := s.SettleInput(ctx, in.ID, InputDelivered, ""); err != nil || !ok {
				t.Fatal(ok, err)
			}
		}
	}
	return in
}

func openKeys(t *testing.T, s *Store, originator, handle string, at time.Time) (string, int) {
	t.Helper()
	rows, more, err := s.OpenInputs(context.Background(), originator, handle, at)
	if err != nil {
		t.Fatal(err)
	}
	keys := ""
	for _, r := range rows {
		keys += r.Key + " "
	}
	return keys, more
}

func TestOwnerInputListRetention(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	h := inputSession(t, s, "s1")
	other := inputSession(t, s, "s2")
	inputIn(t, s, other, "other", InputRecorded)
	for _, state := range []string{InputRecorded, InputUnknown, InputDelivered, InputRefused} {
		inputIn(t, s, h, state, state)
	}
	now := time.Now()
	if keys, more := openKeys(t, s, "claude:s1", h, now); keys != "refused delivered unknown recorded " || more != 0 {
		t.Fatalf("now: %q, %d more", keys, more)
	}
	if keys, _ := openKeys(t, s, "claude:s2", other, now); keys != "other " {
		t.Fatalf("the other session: %q", keys)
	}
	if keys, _ := openKeys(t, s, "claude:s1", h, now.Add(InputRefusedShown-time.Minute)); keys != "refused delivered unknown recorded " {
		t.Fatalf("before 30 min: %q", keys)
	}
	if keys, _ := openKeys(t, s, "claude:s1", h, now.Add(InputRefusedShown+time.Minute)); keys != "delivered unknown recorded " {
		t.Fatalf("after 30 min: %q", keys)
	}
	if keys, _ := openKeys(t, s, "claude:s1", h, now.Add(InputItemWait-time.Minute)); keys != "delivered unknown recorded " {
		t.Fatalf("before 24 h: %q", keys)
	}
	if keys, _ := openKeys(t, s, "claude:s1", h, now.Add(InputItemWait+time.Minute)); keys != "recorded " {
		t.Fatalf("after 24 h: %q", keys)
	}
	// The end is the query's own boundary: open just before it, not after.
	rows, _, err := s.OpenInputs(ctx, "claude:s1", h, now)
	if err != nil || len(rows) != 4 {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		until, ok := r.OpenUntil()
		if r.State == InputRecorded {
			if ok {
				t.Fatal("a recorded input has an end time", until)
			}
			continue
		}
		from, wait := r.CreatedAt, InputItemWait
		if r.State == InputRefused {
			from, wait = r.UpdatedAt, InputRefusedShown
		}
		if at, _ := time.Parse(time.RFC3339Nano, from); !ok || !until.Equal(at.Add(wait)) {
			t.Fatalf("%s: open until %v, from %s", r.State, until, from)
		}
		if keys, _ := openKeys(t, s, "claude:s1", h, until.Add(-time.Millisecond)); !strings.Contains(keys, r.Key+" ") {
			t.Fatalf("%s is not open just before its end: %q", r.Key, keys)
		}
		if keys, _ := openKeys(t, s, "claude:s1", h, until.Add(time.Millisecond)); strings.Contains(keys, r.Key+" ") {
			t.Fatalf("%s is open after its end: %q", r.Key, keys)
		}
	}
	// More than one read holds: the newest stay, the rest are counted.
	for i := range MaxOpenInputs {
		inputIn(t, s, h, fmt.Sprintf("more-%02d", i), InputRecorded)
	}
	rows, more, err := s.OpenInputs(ctx, "claude:s1", h, time.Now())
	if err != nil || len(rows) != MaxOpenInputs || more != 4 || rows[0].Key != fmt.Sprintf("more-%02d", MaxOpenInputs-1) {
		t.Fatalf("bound: %d rows, %d more, first %q, %v", len(rows), more, rows[0].Key, err)
	}
	// The session ends.
	if ok, err := s.ReleaseWaiter(ctx, "claude:s1", "w1"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	rows, more, err = s.OpenInputs(ctx, "claude:s1", h, time.Now())
	if err != nil || len(rows)+more != MaxOpenInputs+2 {
		t.Fatalf("ended: %d rows, %d more, %v", len(rows), more, err)
	}
	for _, r := range rows {
		if r.State != InputRefused {
			t.Fatalf("an ended session keeps %s %q", r.State, r.Key)
		}
	}
}

func TestOwnerInputItemMatch(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	h := inputSession(t, s, "s1")
	in := inputIn(t, s, h, "k1", InputDelivered)
	inputIn(t, s, h, "k2", InputUnknown)
	if n, err := s.MarkInputItems(ctx, "claude:s2", []string{in.ID}); err != nil || n != 0 {
		t.Fatal("another session's item marked it", n, err)
	}
	if n, err := s.MarkInputItems(ctx, "claude:s1", []string{in.ID, "inp_none"}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	first, err := s.InputByID(ctx, in.ID)
	if err != nil || first.ItemAt == "" || first.State != InputDelivered {
		t.Fatal(first, err)
	}
	if keys, _ := openKeys(t, s, "claude:s1", h, time.Now()); keys != "k2 " {
		t.Fatalf("open after the mark: %q", keys)
	}
	if n, err := s.MarkInputItems(ctx, "claude:s1", []string{in.ID}); err != nil || n != 0 {
		t.Fatal("marked twice", n, err)
	}
	if again, err := s.InputByID(ctx, in.ID); err != nil || again.ItemAt != first.ItemAt {
		t.Fatal(again, err)
	}
	if n, err := s.MarkInputItems(ctx, "claude:s1", make([]string, MaxOpenInputs+1)); err != ErrInvalid || n != 0 {
		t.Fatal("no bound", n, err)
	}
}

// rowFaultDriver is the SQLite driver with one fault: the first row read
// of the next query whose text starts with match fails; its Close
// succeeds, as a read that broke midway does.
type rowFaultDriver struct {
	base  sqlite.Driver
	match string
	fail  atomic.Bool
}

type rowFaultConn struct {
	driver.Conn
	d *rowFaultDriver
}

type rowFaultRows struct {
	driver.Rows
	done bool
}

var errRowFault = errors.New("synthetic row-read failure")

func (d *rowFaultDriver) Open(name string) (driver.Conn, error) {
	c, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	return &rowFaultConn{Conn: c, d: d}, nil
}

func (c *rowFaultConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
	if err == nil && strings.HasPrefix(q, c.d.match) && c.d.fail.Swap(false) {
		return &rowFaultRows{Rows: rows}, nil
	}
	return rows, err
}

func (c *rowFaultConn) BeginTx(ctx context.Context, o driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, o)
}

func (r *rowFaultRows) Next([]driver.Value) error {
	if !r.done {
		r.done = true
		return errRowFault
	}
	return io.EOF
}

// Before, a failed read of the open keys answered recorded and no longer open,
// which a client takes as the end of the Mac's custody.
func TestOwnerInputReadsFailOnARowError(t *testing.T) {
	path := freshPath(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	h := inputSession(t, s, "s1")
	in := inputIn(t, s, h, "key", InputRecorded)
	if err := s.writes.Close(); err != nil {
		t.Fatal(err)
	}
	d := &rowFaultDriver{}
	name := fmt.Sprintf("row-fault-%p", d)
	sql.Register(name, d)
	if s.writes, err = sql.Open(name, path); err != nil {
		t.Fatal(err)
	}
	s.db = readerOf(s.writes)
	reads := map[string]func() error{
		"SELECT i.key FROM owner_inputs i": func() error {
			got, err := s.InputsByKey(ctx, "claude:s1", h, []string{in.Key}, time.Now())
			if err == nil {
				t.Errorf("the open keys: no error, result %+v", got)
			}
			return err
		},
		"SELECT i.id,i.key,": func() error {
			_, err := s.InputsByKey(ctx, "claude:s1", h, []string{in.Key}, time.Now())
			return err
		},
	}
	for match, read := range reads {
		d.match = match
		d.fail.Store(true)
		if err := read(); !errors.Is(err, errRowFault) || d.fail.Load() {
			t.Fatalf("%q: error %v, fault taken %v", match, err, !d.fail.Load())
		}
	}
	d.match = "SELECT i.id,i.key,"
	d.fail.Store(true)
	if _, _, err := s.OpenInputs(ctx, "claude:s1", h, time.Now()); !errors.Is(err, errRowFault) {
		t.Fatalf("the open list: %v", err)
	}
	d.fail.Store(true)
	if _, err := s.InputsOf(ctx, "claude:s1", []string{in.ID}); !errors.Is(err, errRowFault) {
		t.Fatalf("the inputs of a page: %v", err)
	}
	// The same reads without the fault.
	got, err := s.InputsByKey(ctx, "claude:s1", h, []string{in.Key}, time.Now())
	if err != nil || len(got) != 1 || !got[0].Recorded || !got[0].Open {
		t.Fatal(got, err)
	}
}

// A ledger at step 125: its inputs keep their order and its uses their files;
// an input then takes files, and no text with them, but never nothing.
func TestInputFilesStep(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	db := atFloor(t, path)
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for at := floor; at < 125; at++ {
		if _, err := migrateTo(t.Context(), conn, at+1); err != nil {
			t.Fatal(err)
		}
	}
	conn.Close()
	sha, at := strings.Repeat("a", 64), "2026-12-01T00:00:00.000000000Z"
	_, err = db.Exec(`INSERT INTO agents(handle,kind,harness,surface,native_key,originator,state,created_at,updated_at) VALUES('a-cli','session','claude','cli','a','claude:a','active',?1,?1);
INSERT INTO owner_inputs(rowid,id,key,recipient,originator,body,state,created_at,updated_at) VALUES(7,'inp_z','kz','a-cli','claude:a','first','recorded',?1,?1),(9,'inp_a','ka','a-cli','claude:a','second','recorded',?1,?1);
INSERT INTO file_uses(id,sha256,size,name,media,owner_kind,owner_id,ordinal,ends_at,created_at,path) VALUES('fu_`+strings.Repeat("1", 24)+`',?2,3,'a.txt','text/plain','peer','m1',0,?1,?1,'/x')`, at, sha)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if in, err := s.NextInput(ctx, "claude:a", true); err != nil || in == nil || in.ID != "inp_z" || in.Text != "first" {
		t.Fatal("the order of the inputs", in, err)
	}
	if uses, err := s.Uses(ctx, OwnerPeer, "m1"); err != nil || len(uses["m1"]) != 1 || uses["m1"][0].SHA256 != sha {
		t.Fatal(uses, err)
	}
	f := File{Name: "p.png", SHA256: sha, Size: 3, Media: "image/png", Path: "/x"}
	in, _, err := s.RecordInput(ctx, OwnerInput{Key: "k", To: "a-cli", Files: []File{f}})
	if err != nil {
		t.Fatal(err)
	}
	if uses, err := s.Uses(ctx, OwnerInputUse, in.ID); err != nil || len(uses[in.ID]) != 1 || uses[in.ID][0].EndsAt.Sub(uses[in.ID][0].CreatedAt) != FileTTL {
		t.Fatal(uses, err)
	}
	if _, _, err := s.RecordInput(ctx, OwnerInput{Key: "k2", To: "a-cli"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("an empty input", err)
	}
}
