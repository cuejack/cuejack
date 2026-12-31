package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// ownerMac is one machine of an owner sync test: a fresh ledger with its
// own machine id and active pairings by peer.
type ownerMac struct {
	t        *testing.T
	s        *Store
	id       string
	pairings map[string]string
}

func newOwnerMac(t *testing.T, id string) *ownerMac {
	t.Helper()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.write(`UPDATE federation SET machine_id=? WHERE id=1`, id); err != nil {
		t.Fatal(err)
	}
	return &ownerMac{t: t, s: s, id: id, pairings: map[string]string{}}
}

// restart closes the machine's store and opens its ledger again.
func (m *ownerMac) restart() {
	m.t.Helper()
	var path string
	if err := m.s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); err != nil {
		m.t.Fatal(err)
	}
	m.s.Close()
	s, err := Open(path)
	if err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { s.Close() })
	m.s = s
}

// pair records an active pairing with peer, as a two-way pairing leaves
// it.
func (m *ownerMac) pair(peer *ownerMac) {
	m.t.Helper()
	id := "pai_pairing_" + peer.id[4:12]
	m.pairings[peer.id] = id
	at := now()
	if _, err := m.s.write(`INSERT INTO machines(pairing_id,name,machine_id,address,pin,fingerprint,code_hash,state,grant_id,accepted_epoch,created_at,updated_at)
VALUES(?,?,?,'127.0.0.1:1',?,?,?,'active','grant_x',?,?,?)`,
		id, "peer-"+peer.id[4:8], peer.id, strings.Repeat("1", 64), strings.Repeat(peer.id[4:5], 64), strings.Repeat(peer.id[4:5], 64), "hep_"+strings.Repeat("c", 32), at, at); err != nil {
		m.t.Fatal(err)
	}
}

func (m *ownerMac) doc() OwnerDocument {
	m.t.Helper()
	d, err := m.s.OwnerDocument(context.Background())
	if err != nil {
		m.t.Fatal(err)
	}
	return d
}

func (m *ownerMac) entry(key string) OwnerEntry {
	m.t.Helper()
	for _, e := range m.doc().Entries {
		if e.Key == key {
			return e
		}
	}
	m.t.Fatalf("%s has no entry %s", m.id, key)
	return OwnerEntry{}
}

func (m *ownerMac) names() map[string]string {
	m.t.Helper()
	st, err := m.s.Settings(context.Background())
	if err != nil {
		m.t.Fatal(err)
	}
	return st.MachineNames
}

func (m *ownerMac) name(id, name string) {
	m.t.Helper()
	st, err := m.s.Settings(context.Background())
	if err != nil {
		m.t.Fatal(err)
	}
	if _, err = m.s.UpdateSettings(context.Background(), SettingsPatch{Revision: &st.Revision, MachineNames: map[string]string{id: name}}); err != nil {
		m.t.Fatal(err)
	}
}

// pull merges peer's document as this machine's view worker does.
func (m *ownerMac) pull(peer *ownerMac) (OwnerMerge, error) {
	return m.s.MergeOwner(context.Background(), m.pairings[peer.id], peer.id, peer.doc().Entries)
}

func (m *ownerMac) mustPull(peer *ownerMac) OwnerMerge {
	m.t.Helper()
	out, err := m.pull(peer)
	if err != nil {
		m.t.Fatal(err)
	}
	return out
}

func (m *ownerMac) conflicts() []OwnerConflict {
	m.t.Helper()
	out, err := m.s.OwnerConflicts(context.Background())
	if err != nil {
		m.t.Fatal(err)
	}
	return out
}

var (
	idMini   = "mch_" + strings.Repeat("a", 32)
	idMBP    = "mch_" + strings.Repeat("b", 32)
	idStudio = "mch_" + strings.Repeat("d", 32)
	idX      = "mch_" + strings.Repeat("e", 32)
	idY      = "mch_" + strings.Repeat("f", 32)
)

// ownerMacs makes machines with the given ids, each paired with every
// other.
func ownerMacs(t *testing.T, ids ...string) []*ownerMac {
	var out []*ownerMac
	for _, id := range ids {
		out = append(out, newOwnerMac(t, id))
	}
	for _, a := range out {
		for _, b := range out {
			if a != b {
				a.pair(b)
			}
		}
	}
	return out
}

// clockAt sets the wall clock of local writes for the test.
func clockAt(t *testing.T, ms int64) {
	t.Helper()
	old := ownerClockNow
	ownerClockNow = func() int64 { return ms }
	t.Cleanup(func() { ownerClockNow = old })
}

func TestOwnerClock(t *testing.T) {
	top := OwnerVersion{Wall: 1000, Count: 2, Machine: idMBP}
	for _, c := range []struct {
		name string
		now  int64
		want OwnerVersion
	}{
		{"clock ahead", 2000, OwnerVersion{Wall: 2000, Machine: idMini}},
		{"equal wall", 1000, OwnerVersion{Wall: 1000, Count: 3, Machine: idMini}},
		{"clock behind", 10, OwnerVersion{Wall: 1000, Count: 3, Machine: idMini}},
	} {
		got := top.next(c.now, idMini)
		if got != c.want || !got.After(top) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	order := []OwnerVersion{
		{Wall: 0, Count: 0, Machine: idMBP},
		{Wall: 1, Count: 0, Machine: idMini},
		{Wall: 1, Count: 1, Machine: idMini},
		{Wall: 1, Count: 1, Machine: idMBP},
		{Wall: 2, Count: 0, Machine: idMini},
	}
	for i := range order {
		for j := range order {
			if got := order[i].After(order[j]); got != (i > j) {
				t.Errorf("%+v after %+v: %v", order[i], order[j], got)
			}
		}
	}
	// In a ledger: the clock behind the highest version seen still
	// orders the write after it.
	ms := ownerMacs(t, idMini, idMBP)
	mini, mbp := ms[0], ms[1]
	clockAt(t, 5000)
	mbp.name(idX, "Studio")
	mini.mustPull(mbp)
	clockAt(t, 100)
	mini.name(idX, "Studio 2")
	if e := mini.entry(OwnerMachineNames + idX); e.Wall != 5000 || e.Count != 1 || e.Machine != idMini {
		t.Fatalf("a write with the clock behind: %+v", e)
	}
	mbp.mustPull(mini)
	if mbp.names()[idX] != "Studio 2" {
		t.Fatalf("the later edit lost: %v", mbp.names())
	}
}

func TestOwnerMerge(t *testing.T) {
	ctx := context.Background()
	ms := ownerMacs(t, idMini, idMBP)
	mini, mbp := ms[0], ms[1]
	clockAt(t, 1000)
	mini.name(idX, "Studio")
	mbp.name(idY, "Laptop")
	mini.mustPull(mbp)
	mbp.mustPull(mini)
	for _, m := range ms {
		if n := m.names(); n[idX] != "Studio" || n[idY] != "Laptop" {
			t.Fatalf("disjoint edits on %s: %v", m.id, n)
		}
	}
	// Concurrent edits: mini's is later and wins on both, though mini
	// has the lower machine id, so only the wall orders them.
	clockAt(t, 2000)
	mbp.name(idX, "MBP's")
	clockAt(t, 2500)
	mini.name(idX, "Mini's")
	mini.mustPull(mbp)
	mbp.mustPull(mini)
	for _, m := range ms {
		if got := m.names()[idX]; got != "Mini's" {
			t.Fatalf("concurrent edits on %s: %q", m.id, got)
		}
	}
	// A tombstone wins over the older value and a stale copy loses.
	stale := mini.doc().Entries
	clockAt(t, 3000)
	mbp.name(idY, "")
	mini.mustPull(mbp)
	if _, ok := mini.names()[idY]; ok {
		t.Fatalf("the cleared name stays: %v", mini.names())
	}
	if out, err := mbp.s.MergeOwner(ctx, mbp.pairings[idMini], idMini, stale); err != nil || out.Changed != 0 {
		t.Fatalf("a stale copy: %+v %v", out, err)
	}
	if _, ok := mbp.names()[idY]; ok {
		t.Fatalf("a stale copy brought the name back: %v", mbp.names())
	}
	// The same document again changes nothing and moves no revision.
	before := mini.doc().Revision
	if out := mini.mustPull(mbp); out.Changed != 0 || out.Revision != before {
		t.Fatalf("the same document again: %+v, revision %d", out, before)
	}
	// A settings change at the revision before a merge conflicts.
	st, err := mini.s.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clockAt(t, 4000)
	mbp.name(idX, "Again")
	mini.mustPull(mbp)
	if _, err := mini.s.UpdateSettings(ctx, SettingsPatch{Revision: &st.Revision, Orbit: new(false)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("a change at the revision before the merge: %v", err)
	}
}

// Three machines that each edit, then merge in any order, end with the
// same document.
func TestOwnerMergeConverges(t *testing.T) {
	orders := [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	var first []OwnerEntry
	for _, order := range orders {
		ms := ownerMacs(t, idMini, idMBP, idStudio)
		clockAt(t, 1000)
		ms[0].name(idX, "From mini")
		ms[1].name(idX, "From MBP") // equal wall: the higher id wins
		ms[2].name(idY, "From studio")
		clockAt(t, 900) // a clock behind: still after its own write
		ms[2].name(idY, "Studio, behind")
		// Each merges the others in this order, twice round, as the
		// view workers would.
		for round := 0; round < 2; round++ {
			for _, i := range order {
				for _, j := range order {
					if i != j {
						ms[i].mustPull(ms[j])
					}
				}
			}
		}
		for _, m := range ms {
			got := m.doc().Entries
			if first == nil {
				first = got
			}
			if !reflect.DeepEqual(got, first) {
				t.Fatalf("order %v: %s has %+v, want %+v", order, m.id, got, first)
			}
		}
	}
	names := map[string]string{}
	for _, e := range first {
		var v string
		_ = json.Unmarshal(e.Value, &v)
		names[strings.TrimPrefix(e.Key, OwnerMachineNames)] = v
	}
	if names[idX] != "From MBP" || names[idY] != "Studio, behind" {
		t.Fatalf("converged to %v", names)
	}
}

func TestOwnerConflicts(t *testing.T) {
	ctx := context.Background()
	ms := ownerMacs(t, idMini, idMBP, idStudio)
	mini, mbp, studio := ms[0], ms[1], ms[2]
	// A pre-upgrade value of mini (time 0, its id) loses to mbp's edit.
	if _, err := mini.s.write(`INSERT INTO owner_entries(key,value,wall,count,machine_id) VALUES(?,'"Old"',0,0,?)`, OwnerMachineNames+idX, idMini); err != nil {
		t.Fatal(err)
	}
	clockAt(t, 1000)
	mbp.name(idX, "New")
	mini.mustPull(mbp)
	c := mini.conflicts()
	if len(c) != 1 || c[0].Key != OwnerMachineNames+idX || string(c[0].Mine) != `"Old"` || string(c[0].Theirs) != `"New"` || c[0].Machine != idMBP || c[0].At == "" {
		t.Fatalf("a pre-upgrade value replaced: %+v", c)
	}
	// studio had mbp's value from a merge: no record when it changes.
	studio.mustPull(mbp)
	clockAt(t, 2000)
	mini.name(idY, "Same")
	mbp.name(idY, "Same")
	mini.mustPull(mbp)
	clockAt(t, 3000)
	mbp.name(idX, "Newer")
	studio.mustPull(mbp)
	if got := studio.conflicts(); len(got) != 0 {
		t.Fatalf("a value from another machine recorded: %+v", got)
	}
	// mini's own record: only the newest per key, and the same value is
	// no conflict (idY).
	mini.mustPull(mbp)
	if got := mini.conflicts(); len(got) != 1 || string(got[0].Mine) != `"Old"` || string(got[0].Theirs) != `"Newer"` || got[0].Machine != idMBP {
		t.Fatalf("after a second replacement of a peer's value: %+v", got)
	}
	// Use mine writes "Old" as the newest edit; it reaches every machine.
	clockAt(t, 100) // a clock behind does not matter
	if err := mini.s.ResolveOwnerConflict(ctx, OwnerMachineNames+idX, true); err != nil {
		t.Fatal(err)
	}
	if got := mini.conflicts(); len(got) != 0 {
		t.Fatalf("after Use mine: %+v", got)
	}
	mbp.mustPull(mini)
	studio.mustPull(mbp)
	for _, m := range ms {
		if got := m.names()[idX]; got != "Old" {
			t.Fatalf("Use mine on %s: %q", m.id, got)
		}
	}
	// mbp's own explicit value was replaced by mini's: mbp records it.
	if got := mbp.conflicts(); len(got) != 1 || string(got[0].Mine) != `"Newer"` || got[0].Machine != idMini {
		t.Fatalf("mbp's record: %+v", got)
	}
	// A cleared name of this machine is an explicit value too ("not set").
	clockAt(t, 4000)
	studio.name(idY, "")
	clockAt(t, 5000)
	mbp.name(idY, "Back")
	studio.mustPull(mbp)
	if got := studio.conflicts(); len(got) != 1 || got[0].Mine != nil || string(got[0].Theirs) != `"Back"` {
		t.Fatalf("a cleared name replaced: %+v", got)
	}
	// A local write ends the record; dismiss ends it.
	studio.name(idY, "Mine now")
	if got := studio.conflicts(); len(got) != 0 {
		t.Fatalf("a local write of the key: %+v", got)
	}
	if err := mbp.s.ResolveOwnerConflict(ctx, OwnerMachineNames+idX, false); err != nil {
		t.Fatal(err)
	}
	if got := mbp.conflicts(); len(got) != 0 || mbp.names()[idX] != "Old" {
		t.Fatalf("dismiss: %+v %v", got, mbp.names())
	}
	if err := mbp.s.ResolveOwnerConflict(ctx, OwnerMachineNames+idX, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no record: %v", err)
	}
}

func TestOwnerConflictShowsTheCurrentValue(t *testing.T) {
	ms := ownerMacs(t, idMini, idMBP, idStudio)
	mini, mbp, studio := ms[0], ms[1], ms[2]
	clockAt(t, 1000)
	mini.name(idX, "FromMini")
	clockAt(t, 2000)
	mbp.name(idX, "FromMBP")
	mini.mustPull(mbp)
	clockAt(t, 3000)
	studio.name(idX, "FromStudio")
	mini.mustPull(studio)
	if c := mini.conflicts(); len(c) != 1 || string(c[0].Mine) != `"FromMini"` || string(c[0].Theirs) != `"FromStudio"` || c[0].Machine != idStudio {
		t.Fatalf("the record after a third machine's edit: %+v", c)
	}
}

// At first contact two pre-upgrade values (time 0) tie on wall and
// count: the higher machine id wins on both, and the loser records it.
func TestOwnerFirstContact(t *testing.T) {
	t.Parallel()
	ms := ownerMacs(t, idMini, idMBP)
	mini, mbp := ms[0], ms[1]
	for _, m := range ms {
		if _, err := m.s.write(`INSERT INTO owner_entries(key,value,wall,count,machine_id) VALUES(?,?,0,0,?)`,
			OwnerMachineNames+idMini, `"`+m.id[4:5]+`"`, m.id); err != nil {
			t.Fatal(err)
		}
	}
	mini.mustPull(mbp)
	mbp.mustPull(mini)
	for _, m := range ms {
		if got := m.names()[idMini]; got != "b" {
			t.Fatalf("%s: %q", m.id, got)
		}
	}
	if len(mini.conflicts()) != 1 || len(mbp.conflicts()) != 0 {
		t.Fatalf("records: %+v %+v", mini.conflicts(), mbp.conflicts())
	}
}

// A merge reads the quarantine marker and the pairing in its own
// transaction: in quarantine, or with the pairing ended, nothing is
// applied; a malformed entry of a known key refuses the whole document;
// a key of a later version is left out.
func TestOwnerMergeChecks(t *testing.T) {
	ctx := context.Background()
	ms := ownerMacs(t, idMini, idMBP)
	mini, mbp := ms[0], ms[1]
	clockAt(t, 1000)
	mbp.name(idX, "Studio")
	if _, err := mini.s.write(`UPDATE federation SET restored_at=? WHERE id=1`, now()); err != nil {
		t.Fatal(err)
	}
	if _, err := mini.pull(mbp); !errors.Is(err, ErrQuarantine) || len(mini.names()) != 0 {
		t.Fatalf("in quarantine: %v %v", err, mini.names())
	}
	// A local write still goes on in quarantine: there is no gate.
	mini.name(idY, "Local")
	if _, err := mini.s.write(`UPDATE federation SET restored_at=NULL WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := mini.s.write(`UPDATE machines SET state='revoked'`); err != nil {
		t.Fatal(err)
	}
	if _, err := mini.pull(mbp); !errors.Is(err, ErrNotPairing) || mini.names()[idX] != "" {
		t.Fatalf("an ended pairing: %v %v", err, mini.names())
	}
	if _, err := mini.s.write(`UPDATE machines SET state='active'`); err != nil {
		t.Fatal(err)
	}
	good := OwnerEntry{Key: OwnerMachineNames + idX, Value: json.RawMessage(`"Studio"`), OwnerVersion: OwnerVersion{Wall: 1, Machine: idMBP}}
	for _, bad := range []OwnerEntry{
		{Key: good.Key, Value: good.Value, OwnerVersion: OwnerVersion{Wall: -1, Machine: idMBP}},
		{Key: good.Key, Value: good.Value, OwnerVersion: OwnerVersion{Wall: 1, Count: maxOwnerClock + 1, Machine: idMBP}},
		{Key: good.Key, Value: good.Value, OwnerVersion: OwnerVersion{Wall: 1, Machine: "mch_x"}},
		{Key: strings.Repeat("k", 257), Value: good.Value, OwnerVersion: good.OwnerVersion},
		{Key: "futureSetting", Value: json.RawMessage(`{"not json`), OwnerVersion: good.OwnerVersion},
	} {
		if _, err := mini.s.MergeOwner(ctx, mini.pairings[idMBP], idMBP, []OwnerEntry{good, bad}); !errors.Is(err, ErrInvalid) || mini.names()[idX] != "" {
			t.Fatalf("%+v: %v %v", bad, err, mini.names())
		}
	}
	// A known key whose value or key shape this version cannot accept is
	// skipped like a key of a later version; the rest applies.
	later := OwnerEntry{Key: "futureSetting", Value: json.RawMessage(`"x"`), OwnerVersion: good.OwnerVersion}
	badName := OwnerEntry{Key: OwnerMachineNames + idY, Value: json.RawMessage(`7`), OwnerVersion: OwnerVersion{Wall: 9999, Machine: idMBP}}
	badID := OwnerEntry{Key: OwnerMachineNames + "nope", OwnerVersion: good.OwnerVersion}
	out, err := mini.s.MergeOwner(ctx, mini.pairings[idMBP], idMBP, []OwnerEntry{good, later, badName, badID})
	if err != nil || out.Changed != 1 || mini.names()[idX] != "Studio" || mini.names()[idY] != "Local" ||
		fmt.Sprint(out.Skipped) != fmt.Sprint([]string{badName.Key, badID.Key}) {
		t.Fatalf("skipped entries: %+v %v %v", out, err, mini.names())
	}
}

func TestOwnerSkipsAValueUntilUpgrade(t *testing.T) {
	ctx := context.Background()
	ms := ownerMacs(t, idMini, idMBP)
	mini, mbp := ms[0], ms[1]
	clockAt(t, 1000)
	ownerPatchJSON(t, mbp, `{"executorSleepAfter":10}`)
	clockAt(t, 2000)
	// mini, a newer build, writes a period this build does not accept, and a
	// name in the same document.
	if _, err := mini.s.write(`INSERT INTO owner_entries(key,value,wall,count,machine_id) VALUES('executorSleepAfter','20000',2000,0,?)`, idMini); err != nil {
		t.Fatal(err)
	}
	mini.name(idX, "Studio")
	out := mbp.mustPull(mini)
	got, err := mbp.s.Settings(ctx)
	if err != nil || out.Changed != 1 || fmt.Sprint(out.Skipped) != "[executorSleepAfter]" || got.ExecutorSleepAfter == nil || *got.ExecutorSleepAfter != 10 || got.MachineNames[idX] != "Studio" {
		t.Fatalf("before the upgrade: %+v %+v %v", out, got, err)
	}
	if again := mbp.mustPull(mini); again.Changed != 0 || fmt.Sprint(again.Skipped) != "[executorSleepAfter]" {
		t.Fatalf("the same document again: %+v", again)
	}
	// The upgrade: this build now accepts 20000. Its first pull after
	// the restart is whole, with the document unchanged.
	upgraded := ownerShape
	ownerShape = func(key string, value json.RawMessage) (bool, bool) {
		if key == "executorSleepAfter" && string(value) == `20000` {
			return true, true
		}
		return upgraded(key, value)
	}
	t.Cleanup(func() { ownerShape = upgraded })
	out = mbp.mustPull(mini)
	if e := mbp.entry("executorSleepAfter"); out.Changed != 1 || len(out.Skipped) != 0 || string(e.Value) != `20000` || e.Machine != idMini {
		t.Fatalf("after the upgrade: %+v %+v", out, e)
	}
	// mbp's own value was replaced by mini's newer edit: it is recorded.
	if c := mbp.conflicts(); len(c) != 1 || c[0].Key != "executorSleepAfter" || string(c[0].Mine) != `10` || string(c[0].Theirs) != `20000` {
		t.Fatalf("the record: %+v", c)
	}
}

// atWallZero is a ledger with machine id self and the given entries at
// wall 0 (value nil is a tombstone), as step 69 left the entries of
// step 68: the old counter as the count.
func atWallZero(t *testing.T, self string, entries []OwnerEntry) *ownerMac {
	t.Helper()
	m := newOwnerMac(t, self)
	for _, e := range entries {
		if _, err := m.s.write(`INSERT INTO owner_entries(key,value,wall,count,machine_id) VALUES(?,?,0,?,?)`, e.Key, nullJSON(e.Value), e.Count, e.Machine); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// Two copies of one writer's key at wall 0, at counts 1 and 2 (or a
// tombstone at 2), keep that order: both machines end with the later
// one, whichever pulls first.
func TestOwnerWallZeroKeepsTheOldOrder(t *testing.T) {
	t.Parallel()
	key := OwnerMachineNames + idX
	for _, newer := range []json.RawMessage{json.RawMessage(`"New"`), nil} {
		for _, first := range []int{0, 1} {
			oldMac := atWallZero(t, idMini, []OwnerEntry{{Key: key, Value: json.RawMessage(`"Old"`), OwnerVersion: OwnerVersion{Count: 1, Machine: idStudio}}})
			newMac := atWallZero(t, idMBP, []OwnerEntry{{Key: key, Value: newer, OwnerVersion: OwnerVersion{Count: 2, Machine: idStudio}}})
			oldMac.pair(newMac)
			newMac.pair(oldMac)
			ms := []*ownerMac{oldMac, newMac}
			ms[first].mustPull(ms[1-first])
			ms[1-first].mustPull(ms[first])
			for _, m := range ms {
				e := m.entry(key)
				if string(e.Value) != string(newer) || e.Count != 2 || e.Wall != 0 {
					t.Fatalf("newer %s, first %d: %s has %+v", newer, first, m.id, e)
				}
			}
		}
	}
}

// Equal versions with different values: the higher value wins, a
// tombstone lowest, the same on both machines whatever the order; the
// machine whose own value lost records it.
func TestOwnerEqualVersions(t *testing.T) {
	t.Parallel()
	key := OwnerMachineNames + idX
	v := OwnerVersion{Wall: 1000, Machine: idMini}
	for _, c := range []struct {
		mine, theirs json.RawMessage
		want         json.RawMessage
	}{
		{json.RawMessage(`"a"`), json.RawMessage(`"b"`), json.RawMessage(`"b"`)},
		{json.RawMessage(`"b"`), json.RawMessage(`"a"`), json.RawMessage(`"b"`)},
		{nil, json.RawMessage(`"a"`), json.RawMessage(`"a"`)},
		{json.RawMessage(`"a"`), nil, json.RawMessage(`"a"`)},
	} {
		ms := ownerMacs(t, idMini, idMBP)
		mini, mbp := ms[0], ms[1]
		for _, p := range []struct {
			m     *ownerMac
			value json.RawMessage
		}{{mini, c.mine}, {mbp, c.theirs}} {
			if err := p.m.s.inTx(context.Background(), func(tx *sql.Tx) error {
				return putOwner(context.Background(), tx, OwnerEntry{Key: key, Value: p.value, OwnerVersion: v})
			}); err != nil {
				t.Fatal(err)
			}
		}
		mini.mustPull(mbp)
		mbp.mustPull(mini)
		mini.mustPull(mbp)
		for _, m := range ms {
			if got := m.entry(key); string(got.Value) != string(c.want) {
				t.Fatalf("%s vs %s: %s has %s", c.mine, c.theirs, m.id, got.Value)
			}
		}
		// The version is mini's: mini's own value that lost is recorded.
		lost := string(c.mine) != string(c.want)
		if got := mini.conflicts(); lost != (len(got) == 1) || len(mbp.conflicts()) != 0 {
			t.Fatalf("%s vs %s: records %+v %+v", c.mine, c.theirs, got, mbp.conflicts())
		}
	}
}

// A Mac's ledger is restored from
// a backup and its clock went back, so it issues a version it issued
// before with another value. Three machines converge in three rounds of
// mutual pulls, whichever value is higher.
func TestOwnerRestoredClockConverges(t *testing.T) {
	key := OwnerMachineNames + idX
	for _, again := range []string{"z", "w"} {
		ms := ownerMacs(t, idMini, idMBP, idStudio)
		a := ms[0]
		clockAt(t, 1000)
		a.name(idX, "x")
		for _, m := range ms[1:] {
			m.mustPull(a)
		}
		backup := a.entry(key)
		clockAt(t, 2000)
		a.name(idX, "y")
		ms[1].mustPull(a)
		ms[2].mustPull(ms[1])
		// The restore puts the backup's entry back; the clock is at 2000
		// again, so the next write is (2000, 0, a) once more.
		if err := a.s.inTx(context.Background(), func(tx *sql.Tx) error { return putOwner(context.Background(), tx, backup) }); err != nil {
			t.Fatal(err)
		}
		a.name(idX, again)
		if e := a.entry(key); e.OwnerVersion != ms[1].entry(key).OwnerVersion {
			t.Fatalf("no collision: %+v", e)
		}
		for round := 0; round < 3; round++ {
			for _, m := range ms {
				for _, o := range ms {
					if m != o {
						m.mustPull(o)
					}
				}
			}
		}
		want := max(again, "y")
		for _, m := range ms {
			if got := m.names()[idX]; got != want {
				t.Fatalf("%s: %s has %q, want %q", again, m.id, got, want)
			}
		}
		if got := a.conflicts(); (want == "y") != (len(got) == 1 && string(got[0].Mine) == `"`+again+`"`) {
			t.Fatalf("%s: a's record %+v", again, got)
		}
	}
}

// The owner's later explicit edit here, made after a restart, orders after the
// skipped value, so the peer takes it and an upgrade's full pull does not
// bring the earlier value back.
func TestSkippedClockLosesCausallyLaterEdit(t *testing.T) {
	ms := ownerMacs(t, idMini, idMBP)
	a, b := ms[0], ms[1]
	clockAt(t, 1000)
	ownerPatchJSON(t, a, `{"activityRetentionDays":30}`)
	// Newer peer accepts 5000 days. No accepted key shares its high version.
	if _, err := b.s.write(`INSERT INTO owner_entries(key,value,wall,count,machine_id) VALUES('activityRetentionDays','5000',5000,0,?)`, b.id); err != nil {
		t.Fatal(err)
	}
	out := a.mustPull(b)
	if len(out.Skipped) != 1 {
		t.Fatal(out)
	}
	a.restart()
	// Owner explicitly changes the skipped key, after observing the refusal.
	clockAt(t, 2000)
	ownerPatchJSON(t, a, `{"activityRetentionDays":7}`)
	later := a.entry("activityRetentionDays")
	if later.Wall != 5000 || later.Count != 1 {
		t.Fatalf("the later edit does not order after the skipped version: %+v", later)
	}
	b.mustPull(a)
	if e := b.entry("activityRetentionDays"); string(e.Value) != "7" {
		t.Fatalf("the newer peer kept the earlier value: %+v", e)
	}
	// Simulate upgrade, then full pull of unchanged peer document.
	original := ownerShape
	ownerShape = func(key string, v json.RawMessage) (bool, bool) {
		if key == "activityRetentionDays" && string(v) == "5000" {
			return true, true
		}
		return original(key, v)
	}
	t.Cleanup(func() { ownerShape = original })
	a.mustPull(b)
	if final := a.entry("activityRetentionDays"); string(final.Value) != "7" {
		t.Fatalf("causally later explicit value lost after upgrade: %+v", final)
	}
}

// A local write orders after both sources of the highest version seen: the
// observed floor and the stored entries. Each case has only one of them above
// the clock, so each source alone is checked.
func TestOwnerWriteOrdersAfterFloorAndStoredEntries(t *testing.T) {
	ctx := context.Background()
	key := OwnerMachineNames + idX
	t.Run("floor only", func(t *testing.T) {
		ms := ownerMacs(t, idMini, idMBP)
		mini := ms[0]
		// A merged entry of a key mini does not know raises its floor
		// and is not stored.
		seen := OwnerEntry{Key: "futureSetting", Value: json.RawMessage(`1`), OwnerVersion: OwnerVersion{Wall: 9000, Count: 3, Machine: idMBP}}
		if _, err := mini.s.MergeOwner(ctx, mini.pairings[idMBP], idMBP, []OwnerEntry{seen}); err != nil {
			t.Fatal(err)
		}
		clockAt(t, 100)
		mini.name(idX, "After the floor")
		if e := mini.entry(key); e.Wall != 9000 || e.Count != 4 || e.Machine != idMini {
			t.Fatalf("a write after the floor: %+v", e)
		}
	})
	t.Run("stored entry only", func(t *testing.T) {
		ms := ownerMacs(t, idMini, idMBP)
		mini, mbp := ms[0], ms[1]
		// mini's own write is stored; no merge raises its floor.
		clockAt(t, 5000)
		mini.name(idX, "First")
		mbp.mustPull(mini)
		clockAt(t, 100) // the clock went back
		mini.name(idX, "Second")
		if e := mini.entry(key); e.Wall != 5000 || e.Count != 1 || e.Machine != idMini {
			t.Fatalf("a write after the stored entry: %+v", e)
		}
		mbp.mustPull(mini)
		if got := mbp.names()[idX]; got != "Second" {
			t.Fatalf("the later edit lost on the peer: %q", got)
		}
	})
}

func TestOwnerSeenClockOnlyAfterChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ms := ownerMacs(t, idMini, idMBP)
	a := ms[0]
	seen := func() (w, c int64) {
		if err := a.s.db.QueryRow(`SELECT owner_seen_wall,owner_seen_count FROM federation WHERE id=1`).Scan(&w, &c); err != nil {
			t.Fatal(err)
		}
		return w, c
	}
	high := OwnerEntry{Key: "futureSetting", Value: json.RawMessage(`1`), OwnerVersion: OwnerVersion{Wall: 9000, Count: 3, Machine: idMBP}}
	bad := OwnerEntry{Key: "x", OwnerVersion: OwnerVersion{Wall: -1, Machine: idMBP}}
	if _, err := a.s.MergeOwner(ctx, a.pairings[idMBP], idMBP, []OwnerEntry{high, bad}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := a.s.MergeOwner(ctx, "pai_pairing_none0000", idMBP, []OwnerEntry{high}); err == nil {
		t.Fatal("merge without a pairing")
	}
	if _, err := a.s.write(`UPDATE federation SET restored_at=? WHERE id=1`, now()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.MergeOwner(ctx, a.pairings[idMBP], idMBP, []OwnerEntry{high}); !errors.Is(err, ErrQuarantine) {
		t.Fatal(err)
	}
	if w, c := seen(); w != 0 || c != 0 {
		t.Fatalf("a refused merge moved the floor: %d/%d", w, c)
	}
	if _, err := a.s.write(`UPDATE federation SET restored_at=NULL WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	// An unknown key's version counts too; a lower one later does not lower it.
	if _, err := a.s.MergeOwner(ctx, a.pairings[idMBP], idMBP, []OwnerEntry{high}); err != nil {
		t.Fatal(err)
	}
	low := high
	low.Wall = 10
	if _, err := a.s.MergeOwner(ctx, a.pairings[idMBP], idMBP, []OwnerEntry{low}); err != nil {
		t.Fatal(err)
	}
	if w, c := seen(); w != 9000 || c != 3 {
		t.Fatalf("floor: %d/%d", w, c)
	}
}
