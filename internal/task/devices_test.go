package task

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func hashOf(s string) string { return TokenHash(s) }

func TestDeviceCodesAndSessions(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err := s.EnrollDevice(ctx, "phone", hashOf("code1"), time.Now().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	key := testKey()
	d, _, err := s.PairDevice(ctx, hashOf("code1"), "", key)
	if err != nil || d.Name != "phone" || d.UsedAt != d.CreatedAt || d.RevokedAt != "" {
		t.Fatalf("pair = %+v %v", d, err)
	}
	// Spent: a second pairing with the same code makes no device.
	if _, _, err := s.PairDevice(ctx, hashOf("code1"), "", testKey()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second pairing: %v", err)
	}
	if _, _, err := s.PairDevice(ctx, hashOf("unknown"), "", testKey()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown code: %v", err)
	}
	// Expired: the code is refused and makes no device.
	if _, err := s.EnrollDevice(ctx, "tablet", hashOf("code2"), time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PairDevice(ctx, hashOf("code2"), "", testKey()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired code: %v", err)
	}
	// An unreadable expiry is not "still valid".
	if _, err := s.write(`INSERT INTO enrollments(code_hash,name,created_at,expires_at) VALUES(?,?,?,?)`, hashOf("code3"), "bad", now(), "soon"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PairDevice(ctx, hashOf("code3"), "", testKey()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unreadable expiry: %v", err)
	}
	list, err := s.Devices(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("devices = %+v %v", list, err)
	}
	// A new enrollment deletes the codes that expired unused.
	if _, err := s.EnrollDevice(ctx, "laptop", hashOf("code4"), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := s.db.QueryRow(`SELECT count(*) FROM enrollments WHERE code_hash=?`, hashOf("code2")).Scan(&left); err != nil || left != 0 {
		t.Fatalf("expired code kept: %d %v", left, err)
	}

	got, err := s.DeviceByRelayKey(ctx, key, time.Hour)
	if err != nil || got.ID != d.ID {
		t.Fatalf("by key = %+v %v", got, err)
	}
	if _, err := s.DeviceByRelayKey(ctx, testKey(), time.Hour); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown key: %v", err)
	}
	// Last use is written at most once a minute.
	old := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339Nano)
	if _, err := s.write(`UPDATE devices SET used_at=? WHERE id=?`, old, d.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = s.DeviceByRelayKey(ctx, key, time.Hour); err != nil || got.UsedAt == old {
		t.Fatalf("use not recorded: %+v %v", got, err)
	}
	recorded := got.UsedAt
	if got, err = s.DeviceByRelayKey(ctx, key, time.Hour); err != nil || got.UsedAt != recorded {
		t.Fatalf("use recorded twice in a minute: %+v %v", got, err)
	}
	// Idle beyond the expiry, or an unreadable last use, is refused.
	if _, err := s.DeviceByRelayKey(ctx, key, time.Nanosecond); !errors.Is(err, ErrDeviceIdle) {
		t.Fatalf("idle: %v", err)
	}
	if _, err := s.write(`UPDATE devices SET used_at='later' WHERE id=?`, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeviceByRelayKey(ctx, key, time.Hour); !errors.Is(err, ErrDeviceIdle) {
		t.Fatalf("unreadable use: %v", err)
	}
	if _, err := s.write(`UPDATE devices SET used_at=? WHERE id=?`, now(), d.ID); err != nil {
		t.Fatal(err)
	}
	r, err := s.RevokeDevice(ctx, d.ID)
	if err != nil || r.RevokedAt == "" {
		t.Fatalf("revoke = %+v %v", r, err)
	}
	if again, err := s.RevokeDevice(ctx, d.ID); err != nil || again.RevokedAt != r.RevokedAt {
		t.Fatalf("revoke again = %+v %v", again, err)
	}
	if _, err := s.DeviceByRelayKey(ctx, key, time.Hour); !errors.Is(err, ErrDeviceRevoked) {
		t.Fatalf("revoked: %v", err)
	}
	if recent, err := s.RecentDevices(ctx); err != nil || len(recent) != 0 {
		t.Fatalf("recent = %+v %v", recent, err)
	}
	if _, err := s.RevokeDevice(ctx, "dev_none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke unknown: %v", err)
	}
	if _, err := s.EnrollDevice(ctx, "two\nlines", hashOf("code5"), time.Now().Add(time.Minute)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad name: %v", err)
	}
}

func TestOwnerWebSettings(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	patch := func(port *int, hosts *[]string) (Settings, error) {
		cur, err := s.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return s.UpdateSettings(ctx, SettingsPatch{Revision: &cur.Revision, OwnerWebPort: port, OwnerWebHosts: hosts})
	}
	port := 7421
	hosts := []string{"mac.tail.ts.net", "rc.cuejack.dev", "127.0.0.1:8443"}
	if got, err := patch(&port, &hosts); err != nil || got.OwnerWebPort != 7421 || len(got.OwnerWebHosts) != 3 {
		t.Fatalf("set = %+v %v", got, err)
	}
	for _, bad := range [][]string{{"Mac.ts.net"}, {"https://mac.ts.net"}, {"mac.ts.net/"}, {""}, {"a b"}, {"-mac"}, {"mac.ts.net:"},
		{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n", "o", "p", "q"}} {
		if _, err := patch(nil, &bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	for _, bad := range []int{80, 65536, -1} {
		if _, err := patch(&bad, nil); !errors.Is(err, ErrInvalid) {
			t.Fatalf("port %d: %v", bad, err)
		}
	}
	empty := []string{}
	if got, err := patch(nil, &empty); err != nil || len(got.OwnerWebHosts) != 0 || got.OwnerWebPort != 7421 {
		t.Fatalf("clear = %+v %v", got, err)
	}
}

func TestMachineNamesSetting(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	patch := func(names map[string]string) (Settings, error) {
		cur, err := s.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return s.UpdateSettings(ctx, SettingsPatch{Revision: &cur.Revision, MachineNames: names})
	}
	a, b := "mch_"+strings.Repeat("a", 32), "mch_"+strings.Repeat("b", 32)
	if got, err := patch(map[string]string{a: "Studio Mac 😀", b: "Air"}); err != nil || got.MachineNames[a] != "Studio Mac 😀" || len(got.MachineNames) != 2 {
		t.Fatalf("set = %+v %v", got.MachineNames, err)
	}
	for _, bad := range []map[string]string{{"mini": "x"}, {a: " x"}, {a: "x "}, {a: "a\nb"}, {a: "a\u2028b"}, {a: "a\u2029b"}, {a: "\x00"}, {a: strings.Repeat("x", 41)}, {a: "\xff"}} {
		if _, err := patch(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if got, err := patch(map[string]string{b: ""}); err != nil || len(got.MachineNames) != 1 {
		t.Fatalf("clear = %+v %v", got.MachineNames, err)
	}
	for i := 0; i < maxMachineNames-1; i++ {
		if _, err := patch(map[string]string{fmt.Sprintf("mch_%032x", i+1): "n"}); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := patch(map[string]string{b: "one more"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("65th: %v", err)
	}
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.Settings(ctx); err != nil || got.MachineNames[a] != "Studio Mac 😀" || len(got.MachineNames) != maxMachineNames {
		t.Fatalf("reopened = %d %v", len(got.MachineNames), err)
	}
}

func TestPurgeDevices(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	s, ctx := f.s, f.ctx
	pair := func(code, key string) Device {
		if _, err := s.EnrollDevice(ctx, "phone-"+code, hashOf(code), time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		d, _, err := s.PairDevice(ctx, hashOf(code), "", key)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	stale, revoked, recent, unread, fresh := pair("a", relayKeyOf('a')), pair("b", relayKeyOf('b')), pair("c", testKey()), pair("d", testKey()), pair("e", testKey())
	// The stale device canceled a task and waits for a key change.
	task := f.delegate("k1", "work")
	a := f.start(f.session(task))
	zero := int64(0)
	if _, err := s.Cancel(ctx, CancelRequest{TaskID: task.ID, Reason: "stop", AttemptID: a.ID, Generation: &zero, DeviceID: stale.ID}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RegisterRelayKey(ctx, stale.ID, relayKeyOf('f'), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RevokeDevice(ctx, revoked.ID); err != nil {
		t.Fatal(err)
	}
	for _, d := range []Device{stale, recent} {
		if err := s.KeepPhoneConnections(ctx, d.ID, []PhoneConnection{{Start: 1, Body: []byte("{}")}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.KeepPhoneConnections(ctx, revoked.ID, []PhoneConnection{{Start: 1, Body: []byte("{}")}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a revoked device's record: %v", err)
	}
	cutoff := time.Now().Add(-30 * 24 * time.Hour)
	old, newer := Stamp(cutoff.Add(-time.Hour)), Stamp(cutoff.Add(time.Hour))
	for id, times := range map[string][2]string{stale.ID: {old, old}, revoked.ID: {old, old}, recent.ID: {old, newer}, unread.ID: {"x", "y"}, fresh.ID: {newer, "never"}} {
		if _, err := s.write(`UPDATE devices SET created_at=?,used_at=? WHERE id=?`, times[0], times[1], id); err != nil {
			t.Fatal(err)
		}
	}
	gone, err := s.PurgeDevices(ctx, cutoff)
	if err != nil || len(gone) != 2 {
		t.Fatalf("purged = %+v %v", gone, err)
	}
	if left, err := s.PhoneConnections(ctx, ""); err != nil || len(left) != 1 || left[0].DeviceID != recent.ID {
		t.Fatalf("connection records after the purge = %+v %v", left, err)
	}
	list, err := s.Devices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, d := range list {
		kept = append(kept, d.ID)
	}
	if fmt.Sprint(kept) != fmt.Sprint([]string{recent.ID, unread.ID, fresh.ID}) {
		t.Fatalf("kept = %v", kept)
	}
	for _, key := range []byte{'a', 'b'} {
		if _, err := s.DeviceByRelayKey(ctx, relayKeyOf(key), time.Hour); !errors.Is(err, ErrNotFound) {
			t.Fatalf("purged key %c: %v", key, err)
		}
	}
	if _, err := s.RevokeDevice(ctx, stale.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke a tombstone: %v", err)
	}
	// The stale device made a write: a tombstone without a key; the
	// revoked one made none: deleted.
	var tombstones, rows int
	if err := s.db.QueryRow(`SELECT count(deleted_at),count(*) FROM devices WHERE id IN (?,?) AND relay_key IS NULL`,
		stale.ID, revoked.ID).Scan(&tombstones, &rows); err != nil || tombstones != 1 || rows != 1 {
		t.Fatalf("tombstones = %d of %d %v", tombstones, rows, err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM relay_key_requests)+(SELECT count(*) FROM enrollments WHERE device_id IN (?,?))`,
		stale.ID, revoked.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("left rows = %d %v", n, err)
	}
	events, err := s.Events(ctx, task.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	canceled := false
	for _, e := range events {
		if strings.HasPrefix(e.Kind, "task.cancel") {
			canceled = true
			if e.DeviceID != stale.ID {
				t.Fatalf("the event lost its device: %+v", e)
			}
		}
	}
	if !canceled {
		t.Fatalf("the cancel's event is gone: %+v", events)
	}
	// Nothing is old any more.
	if gone, err := s.PurgeDevices(ctx, cutoff); err != nil || len(gone) != 0 {
		t.Fatalf("again = %+v %v", gone, err)
	}
}

func TestRelayUseStampsDevice(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err := s.EnrollDevice(ctx, "phone", hashOf("c"), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	d, _, err := s.PairDevice(ctx, hashOf("c"), "", relayKeyOf('a'))
	if err != nil {
		t.Fatal(err)
	}
	old := Stamp(time.Now().Add(-2 * time.Minute))
	if _, err := s.write(`UPDATE devices SET used_at=? WHERE id=?`, old, d.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.DeviceByRelayKey(ctx, relayKeyOf('a'), time.Hour)
	if err != nil || got.UsedAt == old {
		t.Fatalf("use not recorded: %+v %v", got, err)
	}
	if again, err := s.DeviceByRelayKey(ctx, relayKeyOf('a'), time.Hour); err != nil || again.UsedAt != got.UsedAt {
		t.Fatalf("use recorded twice in a minute: %+v %v", again, err)
	}
	if gone, err := s.PurgeDevices(ctx, time.Now().Add(-time.Minute)); err != nil || len(gone) != 0 {
		t.Fatalf("a device in use was purged: %+v %v", gone, err)
	}
	if _, err := s.DeviceByRelayKey(ctx, relayKeyOf('a'), time.Nanosecond); !errors.Is(err, ErrDeviceIdle) {
		t.Fatalf("idle: %v", err)
	}
	if _, err := s.RevokeDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeviceByRelayKey(ctx, relayKeyOf('a'), time.Hour); !errors.Is(err, ErrDeviceRevoked) {
		t.Fatalf("revoked: %v", err)
	}
}

// A code becomes a device while the keeper of the phones' room reads: every
// read sees one of the two.
func TestPhonesHostedAcrossAPairing(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	code := func(i int) string { return hashOf(fmt.Sprint("code", i)) }
	enroll := func(i int) {
		if _, err := s.EnrollDevice(ctx, "phone", code(i), time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	enroll(0)
	stop, read := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			hosted, err := s.PhonesHosted(ctx)
			if err != nil || !hosted {
				read <- fmt.Errorf("hosted %t, %v", hosted, err)
				return
			}
			select {
			case <-stop:
				read <- nil
				return
			default:
			}
		}
	}()
	for i := range 200 {
		d, _, err := s.PairDevice(ctx, code(i), "", testKey())
		if err != nil {
			t.Fatal(err)
		}
		enroll(i + 1)
		if _, err := s.RevokeDevice(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	if err := <-read; err != nil {
		t.Fatal(err)
	}
}
