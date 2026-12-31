package service

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

func TestStatusShowsPairedDevices(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	path := freshPath(t, filepath.Join(t.TempDir(), "tasks.db"))
	st, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := New(st, host.Config{}, nil)
	ctx := context.Background()

	if _, err := svc.EnrollDevice(ctx, Agent, EnrollRequest{Name: "phone"}); err == nil {
		t.Fatal("an agent enrolled a device")
	}
	if _, err := svc.PairDevice(ctx, Agent, PairRequest{Code: "x"}); err == nil {
		t.Fatal("an agent paired a device")
	}
	before, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil || len(before.Devices) != 0 {
		t.Fatalf("status = %+v %v", before.Devices, err)
	}
	e, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{Name: " phone "})
	if err != nil || e.Name != "phone" || len(strings.ReplaceAll(e.Code, "-", "")) != 26 {
		t.Fatalf("enroll = %+v %v", e, err)
	}
	// The code is stored only as its hash.
	var stored string
	if err := db.QueryRow(`SELECT code_hash FROM enrollments`).Scan(&stored); err != nil || stored != task.TokenHash(normalCode(e.Code)) {
		t.Fatalf("stored = %q %v", stored, err)
	}
	key := strings.Repeat("cd", 32)
	paired := make(chan Device, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		d, err := svc.PairDevice(ctx, Owner, PairRequest{Code: e.Code, Key: key})
		if err != nil {
			t.Error(err)
		}
		paired <- d
	}()
	start := time.Now()
	after, err := svc.Status(ctx, Owner, StatusRequest{Since: before.Revision, Wait: 20 * time.Second})
	d := <-paired
	if err != nil || after.Revision == before.Revision || time.Since(start) >= statusRebuild ||
		len(after.Devices) != 1 || after.Devices[0].ID != d.ID || after.Devices[0].Name != "phone" {
		t.Fatalf("after pairing: %+v after %v, %v", after.Devices, time.Since(start), err)
	}
	if _, err := svc.PairDevice(ctx, Owner, PairRequest{Code: e.Code, Key: strings.Repeat("ef", 32)}); !errors.Is(err, ErrDeviceUnknown) {
		t.Fatalf("second pairing: %v", err)
	}
	list, err := svc.Devices(ctx, Owner)
	if err != nil || len(list.Devices) != 1 || !list.Devices[0].New || list.Devices[0].Expired {
		t.Fatalf("list = %+v %v", list, err)
	}

	// A use recorded by the device's own read moves nothing. The mark is
	// read after the setup's write: a commit of the test's other
	// connection moves it.
	old := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	if _, err := db.Exec(`UPDATE devices SET used_at=?`, old); err != nil {
		t.Fatal(err)
	}
	mark, err := st.StatusMark(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := svc.RelayPeer(ctx, Owner, key); err != nil || got.Device == nil || got.Device.UsedAt == old {
		t.Fatalf("use = %+v %v", got, err)
	}
	if m, err := st.StatusMark(ctx); err != nil || m != mark {
		t.Fatalf("mark moved with a use: %q %q %v", mark, m, err)
	}
	if again, err := svc.Status(ctx, Owner, StatusRequest{}); err != nil || again.Revision != after.Revision {
		t.Fatalf("revision moved with a use: %v", err)
	}

	// No longer new after a day.
	day := time.Now().UTC().Add(-DeviceNew - time.Minute).Format(time.RFC3339Nano)
	if _, err := db.Exec(`UPDATE devices SET created_at=?`, day); err != nil {
		t.Fatal(err)
	}
	if s, err := svc.Status(ctx, Owner, StatusRequest{}); err != nil || len(s.Devices) != 0 {
		t.Fatalf("a day old: %+v %v", s.Devices, err)
	}
	if list, _ := svc.Devices(ctx, Owner); list.Devices[0].New {
		t.Fatalf("a day old is new: %+v", list)
	}
	if _, err := db.Exec(`UPDATE devices SET created_at=?`, d.CreatedAt); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.RevokeDevice(ctx, Agent, d.ID); err == nil {
		t.Fatal("an agent revoked a device")
	}
	r, err := svc.RevokeDevice(ctx, Owner, d.ID)
	if err != nil || r.RevokedAt == "" || r.New {
		t.Fatalf("revoke = %+v %v", r, err)
	}
	if m, _ := st.StatusMark(ctx); m == mark {
		t.Fatal("revocation did not move the mark")
	}
	if s, err := svc.Status(ctx, Owner, StatusRequest{}); err != nil || len(s.Devices) != 0 {
		t.Fatalf("revoked still shown: %+v %v", s.Devices, err)
	}
	if _, err := svc.RelayPeer(ctx, Owner, key); !errors.Is(err, ErrDeviceUnknown) {
		t.Fatalf("revoked key: %v", err)
	}
}

func TestPairWithKeyAndPurge(t *testing.T) {
	t.Parallel()
	st, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := New(st, host.Config{}, nil)
	ctx := context.Background()
	e, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{})
	if err != nil || e.Name != DefaultDeviceName {
		t.Fatalf("enroll = %+v %v", e, err)
	}
	key := strings.Repeat("ab", 32)
	for _, bad := range []PairRequest{{Code: e.Code, Name: "two\nlines"}, {Code: e.Code, Name: "tab\tname"}, {Code: e.Code, Key: "AB"}, {Code: e.Code}} {
		var se *Error
		if _, err := svc.PairDevice(ctx, Owner, bad); !errors.As(err, &se) || se.Code != InvalidArgument {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	d, err := svc.PairDevice(ctx, Owner, PairRequest{Code: e.Code, Key: key, Name: " Robin's iPhone "})
	if err != nil || d.Name != "Robin's iPhone" || d.RelayKey != key || d.RelayKeyFingerprint == "" {
		t.Fatalf("paired = %+v %v", d, err)
	}
	if p, err := svc.RelayPeer(ctx, Owner, key); err != nil || p.Device == nil || p.Device.ID != d.ID {
		t.Fatalf("peer = %+v %v", p, err)
	}
	e2, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{Name: "tablet"})
	if err != nil {
		t.Fatal(err)
	}
	old, err := svc.PairDevice(ctx, Owner, PairRequest{Code: e2.Code, Key: strings.Repeat("cd", 32)})
	if err != nil || old.Name != "tablet" {
		t.Fatalf("enrollment's name = %+v %v", old, err)
	}
	if _, err := svc.RevokeDevice(ctx, Owner, old.ID); err != nil {
		t.Fatal(err)
	}
	if gone, err := svc.PurgeDevices(ctx, time.Now().Add(DeviceRetention-time.Hour)); err != nil || len(gone) != 0 {
		t.Fatalf("purged before 30 days = %+v %v", gone, err)
	}
	gone, err := svc.PurgeDevices(ctx, time.Now().Add(DeviceRetention+time.Hour))
	if err != nil || len(gone) != 2 {
		t.Fatalf("purged at 30 days = %+v %v", gone, err)
	}
	if list, err := svc.Devices(ctx, Owner); err != nil || len(list.Devices) != 0 {
		t.Fatalf("left = %+v %v", list, err)
	}
	if _, err := svc.RelayPeer(ctx, Owner, key); !errors.Is(err, ErrDeviceUnknown) {
		t.Fatalf("purged key: %v", err)
	}
}
