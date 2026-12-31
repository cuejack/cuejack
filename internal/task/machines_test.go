package task

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Pairing on B: the invitation's expiry is judged on B's clock (the time
// B passes in); a repeat by the same pairing returns the same grant after
// use and after expiry, a revoked grant says revoked, another pairing or
// key says conflict, an unknown secret is not found, and quarantine
// refuses. A machine grant's key is no bearer token.
func TestPairOnBClock(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	t0 := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	scopes := Scopes{Projects: []string{"/w"}, View: true}
	invite := func(secret string) {
		if _, err := s.CreateInvitation(ctx, "mini", TokenHash(secret), scopes, t0, t0.Add(10*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	fp := func(c string) string { return strings.Repeat(c, 64) }
	req := func(secret, pairing, key string) PairRequest {
		return PairRequest{SecretHash: TokenHash(secret), PairingID: pairing, MachineID: "mch_" + strings.Repeat("a", 32), Fingerprint: fp(key)}
	}
	invite("s1")
	// Expired at its expiry instant on B's clock, whatever A's clock says.
	if _, reason, err := s.Pair(ctx, req("s1", "pai_1", "1"), t0.Add(10*time.Minute)); err != nil || reason != PairExpired {
		t.Fatalf("at expiry: %q %v", reason, err)
	}
	g, reason, err := s.Pair(ctx, req("s1", "pai_1", "1"), t0.Add(10*time.Minute-time.Nanosecond))
	if err != nil || reason != "" || g.Kind != "machine" || g.PairingID != "pai_1" || g.Name != "mini" || !g.Scopes.View || g.Scopes.Projects[0] != "/w" {
		t.Fatalf("pair: %+v %q %v", g, reason, err)
	}
	// The same pairing after use and after expiry: the same grant.
	if again, reason, err := s.Pair(ctx, req("s1", "pai_1", "1"), t0.Add(time.Hour)); err != nil || reason != "" || again.ID != g.ID {
		t.Fatalf("repeat after expiry: %+v %q %v", again, reason, err)
	}
	if _, reason, _ := s.Pair(ctx, req("s1", "pai_2", "1"), t0); reason != PairConflict {
		t.Fatalf("another pairing id: %q", reason)
	}
	if _, reason, _ := s.Pair(ctx, req("s1", "pai_1", "2"), t0); reason != PairConflict {
		t.Fatalf("another key: %q", reason)
	}
	if _, _, err := s.Pair(ctx, req("nope", "pai_1", "1"), t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown secret: %v", err)
	}
	// The key is the machine grant's credential, never a bearer token.
	if _, err := s.GrantByToken(ctx, fp("1")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a key as a token: %v", err)
	}
	if got, err := s.GrantByKey(ctx, fp("1")); err != nil || got.ID != g.ID {
		t.Fatalf("by key: %+v %v", got, err)
	}
	// A second invitation cannot pair a key that already has a grant.
	invite("s2")
	if _, reason, _ := s.Pair(ctx, req("s2", "pai_3", "1"), t0); reason != PairConflict {
		t.Fatalf("a key with a grant: %q", reason)
	}
	if _, _, err := s.RevokeGrant(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	if _, reason, _ := s.Pair(ctx, req("s1", "pai_1", "1"), t0); reason != PairRevoked {
		t.Fatalf("after revocation: %q", reason)
	}
	if _, err := s.GrantByKey(ctx, fp("1")); !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("revoked key: %v", err)
	}
	// Quarantine refuses a pairing with a correct secret.
	if _, err := s.DeclareRestored(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Pair(ctx, req("s2", "pai_4", "4"), t0); !errors.Is(err, ErrQuarantine) {
		t.Fatalf("quarantine: %v", err)
	}
	// An unused invitation is kept a day after its expiry, then deleted.
	if _, err := s.CreateInvitation(ctx, "late", TokenHash("s3"), scopes, t0.Add(10*time.Minute+invitationKeep+time.Second), t0.Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM invitations`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("invitations kept: %d %v", n, err)
	}
}

// The federation room is needed for a revoked grant until its machine learned of
// the end: it was refused and did not call again for endHeard, it ended the
// pairing itself, or it paired again.
func TestFederationHostedUntilTheEndIsHeard(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	start := time.Now()
	fp := func(c string) string { return strings.Repeat(c, 64) }
	pair := func(c, machine string) Grant {
		t.Helper()
		if _, err := s.CreateInvitation(ctx, "mini", TokenHash("s"+c), Scopes{View: true}, start, start.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		g, reason, err := s.Pair(ctx, PairRequest{SecretHash: TokenHash("s" + c), PairingID: "pai_0000" + c, MachineID: "mch_" + strings.Repeat(machine, 32), Fingerprint: fp(c)}, start)
		if err != nil || reason != "" {
			t.Fatal(reason, err)
		}
		return g
	}
	revoke := func(g Grant) {
		t.Helper()
		if _, _, _, err := s.RevokeMachineGrant(ctx, g.ID); err != nil {
			t.Fatal(err)
		}
	}
	hosted := func(what string, after time.Duration, want bool) {
		t.Helper()
		if got, err := s.FederationHosted(ctx, time.Now().Add(after)); err != nil || got != want {
			t.Fatalf("%s: hosted = %v %v", what, got, err)
		}
	}
	told := func(c string) {
		t.Helper()
		if err := s.MachineTold(ctx, fp(c)); err != nil {
			t.Fatal(err)
		}
	}
	const year = 365 * 24 * time.Hour
	a := pair("1", "a")
	told("1") // an active grant's machine was told nothing
	hosted("active", year, true)
	revoke(a)
	hosted("not told", year, true)
	told("1")
	hosted("just told", endHeard-time.Minute, true)
	hosted("told, and no call since", endHeard+time.Minute, false)
	// It calls again: it did not read the answer.
	if _, err := s.write(`UPDATE grants SET told_at=?`, Stamp(time.Now().Add(-endHeard-time.Minute))); err != nil {
		t.Fatal(err)
	}
	hosted("quiet", 0, false)
	told("1")
	hosted("called again", 0, true)
	// A pairing call that hears of the end counts as well.
	b := pair("2", "b")
	revoke(b)
	hosted("another one, not told", year, true)
	if _, reason, err := s.Pair(ctx, PairRequest{SecretHash: TokenHash("s2"), PairingID: "pai_00002", MachineID: b.MachineID, Fingerprint: fp("2")}, start); err != nil || reason != PairRevoked {
		t.Fatal(reason, err)
	}
	hosted("told at its pairing call", endHeard+time.Minute, false)
	// A machine that paired again ended its old pairing itself.
	c := pair("3", "c")
	revoke(c)
	d := pair("4", "c")
	revoke(d)
	told("4")
	hosted("paired again", endHeard+time.Minute, false)
}

// A's pairings: one name per pairing that was not removed; only a pairing
// in progress becomes active or failed.
func TestMachinePairings(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	m := Machine{PairingID: "pai_00001", Name: "b", MachineID: "mch_" + strings.Repeat("b", 32), Address: "127.0.0.1:7443",
		Pin: strings.Repeat("c", 64), Fingerprint: strings.Repeat("d", 64)}
	if _, _, err := s.AddMachine(ctx, m, strings.Repeat("e", 64)); err != nil {
		t.Fatal(err)
	}
	m2 := m
	m2.PairingID, m2.Fingerprint, m2.MachineID = "pai_00002", strings.Repeat("f", 64), "mch_"+strings.Repeat("a", 32)
	if _, _, err := s.AddMachine(ctx, m2, strings.Repeat("0", 64)); !errors.Is(err, ErrMachineName) {
		t.Fatalf("same name: %v", err)
	}
	epoch := "hep_" + strings.Repeat("1", 32)
	if got, err := s.MachinePaired(ctx, "pai_00001", "grant_x", epoch, Scopes{Projects: []string{"/w"}}); err != nil || got.State != "active" || got.AcceptedEpoch != epoch {
		t.Fatalf("paired: %+v %v", got, err)
	}
	if got, err := s.MachineFailed(ctx, "pai_00001", "expired"); err != nil || got.State != "active" {
		t.Fatalf("failed after active: %+v %v", got, err)
	}
	if _, err := s.MachinePaired(ctx, "pai_00001", "grant_y", epoch, Scopes{}); !errors.Is(err, ErrNotPairing) {
		t.Fatalf("another grant: %v", err)
	}
	if got, err := s.RemoveMachine(ctx, "pai_00001"); err != nil || got.State != "removed" {
		t.Fatalf("remove: %+v %v", got, err)
	}
	if _, _, err := s.AddMachine(ctx, m2, strings.Repeat("0", 64)); err != nil {
		t.Fatalf("name after remove: %v", err)
	}
	if got, err := s.MachineByRef(ctx, "b"); err != nil || got.PairingID != "pai_00002" {
		t.Fatalf("by name: %+v %v", got, err)
	}
}

// One machine has one pairing in progress or active, whatever its name; the
// refusal names it. A pairing that failed, was revoked or was removed holds
// the machine no longer.
func TestOneMachineOnePairing(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	n := 0
	add := func() (Machine, error) {
		n++
		m, _, err := s.AddMachine(ctx, Machine{PairingID: fmt.Sprintf("pai_%05d", n), Name: fmt.Sprintf("b%d", n), MachineID: "mch_" + strings.Repeat("b", 32),
			Address: "127.0.0.1:7443", Pin: strings.Repeat("c", 64), Fingerprint: fmt.Sprintf("%064x", n)}, fmt.Sprintf("%064x", n))
		return m, err
	}
	activate := func(m Machine) {
		t.Helper()
		if _, err := s.MachinePaired(ctx, m.PairingID, "grant_x", "hep_"+strings.Repeat("1", 32), Scopes{View: true}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name   string
		active bool
		end    func(id string) (Machine, error)
	}{
		{"in progress, removed", false, func(id string) (Machine, error) { return s.RemoveMachine(ctx, id) }},
		{"in progress, failed", false, func(id string) (Machine, error) { return s.MachineFailed(ctx, id, PairExpired) }},
		{"active, removed", true, func(id string) (Machine, error) { return s.RemoveMachine(ctx, id) }},
		{"active, revoked", true, func(id string) (Machine, error) { return s.MachineRevoked(ctx, id) }},
	} {
		m, err := add()
		if err != nil {
			t.Fatalf("%s: add after the earlier end: %v", c.name, err)
		}
		if c.active {
			activate(m)
		}
		var held *PairedError
		if _, err := add(); !errors.As(err, &held) || held.Name != m.Name || !errors.Is(err, ErrConflict) {
			t.Fatalf("%s: a second pairing: %v", c.name, err)
		}
		if _, err := c.end(m.PairingID); err != nil {
			t.Fatal(err)
		}
	}
}

// The same code again gives its pairing, whatever its state and before the
// machine or name could refuse it, and commits nothing.
func TestAddMachineRepeatsItsCode(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	add := func(id string) (Machine, bool, error) {
		return s.AddMachine(ctx, Machine{PairingID: id, Name: "b", MachineID: "mch_" + strings.Repeat("b", 32), Address: "127.0.0.1:7443",
			Pin: strings.Repeat("c", 64), Fingerprint: strings.Repeat("d", 64)}, strings.Repeat("e", 64))
	}
	if m, found, err := add("pai_00001"); err != nil || found || m.State != "pairing" {
		t.Fatalf("first: %+v %v %v", m, found, err)
	}
	repeat := func(state string) {
		t.Helper()
		if m, found, err := add("pai_00002"); err != nil || !found || m.PairingID != "pai_00001" || m.State != state {
			t.Fatalf("repeat while %s: %+v %v %v", state, m, found, err)
		}
		if l, err := s.Machines(ctx); err != nil || len(l) != 1 {
			t.Fatalf("pairings: %+v %v", l, err)
		}
	}
	repeat("pairing")
	if _, err := s.MachinePaired(ctx, "pai_00001", "grant_x", "hep_"+strings.Repeat("1", 32), Scopes{}); err != nil {
		t.Fatal(err)
	}
	repeat("active")
	if _, err := s.RemoveMachine(ctx, "pai_00001"); err != nil {
		t.Fatal(err)
	}
	repeat("removed")
}

func TestOpenExisting(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := OpenExisting(filepath.Join(dir, "missing.db")); !errors.Is(err, ErrNotLedger) {
		t.Fatalf("missing: %v", err)
	}
	empty := filepath.Join(dir, "empty.db")
	os.WriteFile(empty, nil, 0o600)
	if _, err := OpenExisting(empty); !errors.Is(err, ErrNotLedger) {
		t.Fatalf("empty: %v", err)
	}
	if info, _ := os.Stat(empty); info.Size() != 0 {
		t.Fatal("an empty file was made a ledger")
	}
	old := filepath.Join(dir, "old.db")
	db := atFloor(t, old)
	if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version=%d`, floor-1)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := OpenExisting(old); !errors.Is(err, ErrNotLedger) || !strings.Contains(err.Error(), "older Cuejack") {
		t.Fatalf("below the floor: %v", err)
	}
	current := freshPath(t)
	s, err := Open(current)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := s.Identity(context.Background())
	s.Close()
	s, err = OpenExisting(current)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Identity(context.Background()); got.MachineID != want.MachineID {
		t.Fatalf("machine id %s, want %s", got.MachineID, want.MachineID)
	}
	s.Close()
	// Corrupt a page past the header: the integrity check refuses it.
	data, _ := os.ReadFile(current)
	for i := 4096; i < len(data) && i < 4096*3; i++ {
		data[i] ^= 0xff
	}
	corrupt := filepath.Join(dir, "corrupt.db")
	os.WriteFile(corrupt, data, 0o600)
	if s, err := OpenExisting(corrupt); err == nil {
		s.Close()
		t.Fatal("a corrupt ledger opened")
	}
}

func TestMachineReachedKeepsANewerError(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	m := Machine{PairingID: "pai_00001", Name: "b", MachineID: "mch_" + strings.Repeat("b", 32), Address: "127.0.0.1:7443",
		Pin: strings.Repeat("c", 64), Fingerprint: strings.Repeat("d", 64)}
	if _, _, err := s.AddMachine(ctx, m, strings.Repeat("e", 64)); err != nil {
		t.Fatal(err)
	}
	const refused = "dial tcp 127.0.0.1:7443: connect: connection refused"
	seen, err := s.MachineError(ctx, m.PairingID, "pairing", refused)
	if err != nil {
		t.Fatal(err)
	}
	// Another call fails the same way while the success is in flight.
	if _, err := s.MachineError(ctx, m.PairingID, "pairing", refused); err != nil {
		t.Fatal(err)
	}
	if err := s.MachineReached(ctx, seen); err != nil {
		t.Fatal(err)
	}
	if got, err := s.MachineByRef(ctx, "b"); err != nil || got.LastError != refused {
		t.Fatalf("a newer identical error was cleared: %+v %v", got, err)
	}
	// With no error since, the success clears it.
	latest, err := s.MachineByRef(ctx, "b")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MachineReached(ctx, latest); err != nil {
		t.Fatal(err)
	}
	if got, err := s.MachineByRef(ctx, "b"); err != nil || got.LastError != "" {
		t.Fatalf("the error the caller saw stayed: %+v %v", got, err)
	}
	// An error of a call that read another state is not written: the
	// pairing moved since that call went.
	if _, err := s.MachineError(ctx, m.PairingID, "active", refused); err != nil {
		t.Fatal(err)
	}
	if got, err := s.MachineByRef(ctx, "b"); err != nil || got.LastError != "" {
		t.Fatalf("an error of another state was written: %+v %v", got, err)
	}
}
