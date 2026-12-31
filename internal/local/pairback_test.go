package local

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// pairing is d's pairing named name.
func (d *fedDaemon) pairing(name string) (service.PairedMachine, bool) {
	d.t.Helper()
	for _, m := range d.list().Paired {
		if m.Name == name && m.State != "removed" {
			return m, true
		}
	}
	return service.PairedMachine{}, false
}

// waitWhy waits until d's pairing name has direction and a why that
// contains why.
func (d *fedDaemon) waitWhy(t *testing.T, name, direction, why string) service.PairedMachine {
	t.Helper()
	var m service.PairedMachine
	eventually(t, name+" "+direction+" "+why, func() bool {
		var ok bool
		m, ok = d.pairing(name)
		return ok && m.Direction == direction && strings.Contains(m.Why, why)
	})
	return m
}

// twoWay waits until a's pairing b and b's pairing mini both work both
// ways.
func twoWay(t *testing.T, a, b *fedDaemon) (onA, onB service.PairedMachine) {
	t.Helper()
	return a.waitWhy(t, "b", "both", ""), b.waitWhy(t, "mini", "both", "")
}

// One ceremony gives each machine a grant on the other. A lost pairback
// reply repeats with the same secret into the same pairing on B; a lost
// reply of B's pair repeats into the same grant on A. The back grant has
// the view scope and no project.
func TestPairBackRepeat(t *testing.T) {
	pairParallel(t)
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	// B cannot pair yet, so A's repeat of the pairback is seen.
	b.faults.setOn("refuse", federation.PairPath)
	a.faults.setOn("drop-reply", federation.PairBackPath)
	m := pairMachines(t, a, b)
	eventually(t, "the first pairback", func() bool { return a.faults.count() >= 1 })
	first := a.faults.body()
	a.faults.setOn("", federation.PairBackPath)
	a.waitWhy(t, "b", "out only", "cannot reach this machine's federation room")
	if a.faults.count() < 1 || string(a.faults.body()) != string(first) {
		t.Fatalf("the repeat: %d sends, body %s, first %s", a.faults.count(), a.faults.body(), first)
	}
	back := b.waitWhy(t, "mini", "in only", "This machine cannot reach machine mini: ")
	if len(b.list().Paired) != 1 || back.State != "pairing" || back.Made != "back" || back.Address != a.roomURL() {
		t.Fatalf("B's pairings after the repeat: %+v", b.list().Paired)
	}
	// A commits the answer first and then removes the code.
	eventually(t, "the back code's removal after its answer", func() bool {
		_, err := os.Stat(filepath.Join(a.dir, "machines", m.PairingID, "back"))
		return errors.Is(err, os.ErrNotExist)
	})
	// B's pair reaches A, its reply is lost; B tries again.
	b.faults.setOn("drop-reply", federation.PairPath)
	eventually(t, "B's first pair", func() bool { return b.faults.count() >= 1 })
	b.faults.setOn("", "")
	onA, onB := twoWay(t, a, b)
	if onA.PairingID != m.PairingID || onB.Made != "back" || onA.Made != "out" {
		t.Fatalf("pairings: %+v %+v", onA, onB)
	}
	granted := a.list().Granted
	if len(granted) != 1 || granted[0].Name != "b" || granted[0].MachineID != b.list().Identity.MachineID ||
		granted[0].PairingID != onB.PairingID || !granted[0].Scopes.View || len(granted[0].Scopes.Projects) != 0 {
		t.Fatalf("A's grants: %+v", granted)
	}
	if !onB.Scopes.View || len(onB.Scopes.Projects) != 0 {
		t.Fatalf("B's scopes on A: %+v", onB.Scopes)
	}
}

// pairBack is a's pairback request to b as a sent it, with code edited.
func pairBackCode(t *testing.T, body []byte) federation.Code {
	t.Helper()
	var in federation.PairBack
	if err := json.Unmarshal(body, &in); err != nil {
		t.Fatal(err)
	}
	code, err := federation.ParseCode(in.Code)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// B's pairback route: the same code again answers its receipt; the same
// secret with another code, or another secret while the pairing exists,
// is conflict; a code of another machine is permission_denied. Each
// commits nothing.
func TestLinkPairBackGate(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	a.faults.setOn("", federation.PairBackPath)
	m := pairMachines(t, a, b)
	twoWay(t, a, b)
	var in federation.PairBack
	if err := json.Unmarshal(a.faults.body(), &in); err != nil {
		t.Fatal(err)
	}
	c := linkClient(t, a, b, m)
	h, err := c.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	send := func(code string) error {
		_, err := c.PairBack(ctx, h.RuntimeID, h.Epoch, federation.PairBack{Code: code})
		return err
	}
	if r, err := c.PairBack(ctx, h.RuntimeID, h.Epoch, in); err != nil || r.Outcome != federation.Committed || r.Task != nil {
		t.Fatalf("repeat: %+v %v", r, err)
	}
	code := pairBackCode(t, a.faults.body())
	changed := code
	changed.Name = "other"
	if err := send(changed.String()); status(err) != 409 {
		t.Fatalf("same secret, another code: %v", err)
	}
	fresh := code
	fresh.Secret = federation.SecretPrefix + strings.Repeat("Q", 43)
	if err := send(fresh.String()); status(err) != 409 {
		t.Fatalf("another secret: %v", err)
	}
	stranger := fresh
	stranger.MachineID = "mch_" + strings.Repeat("e", 32)
	if err := send(stranger.String()); status(err) != 403 {
		t.Fatalf("a code of another machine: %v", err)
	}
	if err := send("not a code"); status(err) != 400 {
		t.Fatalf("not a code: %v", err)
	}
	if len(b.list().Paired) != 1 {
		t.Fatalf("B's pairings: %+v", b.list().Paired)
	}
}

// B cannot reach A: B's pairing back stays pairing and is tried again;
// both lists say why. A cannot reach B (stopped): A's back invitation
// waits and is sent again until B answers.
func TestPairBackUnreachable(t *testing.T) {
	pairParallel(t)
	t.Run("B cannot reach A", func(t *testing.T) {
		a, b := newFedDaemon(t), newFedDaemon(t)
		a.start()
		b.start()
		b.faults.setOn("refuse", federation.PairPath)
		pairMachines(t, a, b)
		a.waitWhy(t, "b", "out only", "Machine b cannot reach this machine's federation room")
		// Before its first try B says "not tried yet" with the same
		// prefix: wait for the try's error.
		var back service.PairedMachine
		eventually(t, "B's first try", func() bool {
			var ok bool
			back, ok = b.pairing("mini")
			return ok && back.Direction == "in only" && back.LastError != "" &&
				strings.Contains(back.Why, "This machine cannot reach machine mini: ")
		})
		if back.State != "pairing" || !strings.Contains(back.Why, back.LastError) {
			t.Fatalf("B's pairing: %+v", back)
		}
		eventually(t, "a second try", func() bool { return b.list().Paired[0].UpdatedAt != back.UpdatedAt })
		b.faults.setOn("", "")
		twoWay(t, a, b)
	})
	t.Run("B stopped", func(t *testing.T) {
		a, b := newFedDaemon(t), newFedDaemon(t)
		a.start()
		b.start()
		a.faults.setOn("refuse", federation.PairBackPath)
		pairMachines(t, a, b)
		a.waitWhy(t, "b", "out only", "Machine b has not answered the invitation to pair back: ")
		b.halt()
		a.faults.setOn("", "")
		eventually(t, "a send to B while it is stopped", func() bool {
			m, _ := a.pairing("b")
			return strings.Contains(m.Why, "has not answered") && !strings.Contains(m.Why, "fault transport")
		})
		b.start()
		twoWay(t, a, b)
	})
}

// Revocation on either machine ends both directions: the revoker revokes
// its grant and removes its pairing in one transaction; the other
// machine's next call is refused by the pinned key, which revokes its
// pairing and its grant to the revoker.
func TestRevokeEndsBothDirections(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	// Both know of the end, so neither needs its room some minutes later.
	unhosted := func(t *testing.T, ds ...*fedDaemon) {
		t.Helper()
		for _, d := range ds {
			d.halt()
			s, err := task.Open(filepath.Join(d.dir, "tasks.db"))
			if err != nil {
				t.Fatal(err)
			}
			now, err := s.FederationHosted(ctx, time.Now())
			later, err2 := s.FederationHosted(ctx, time.Now().Add(time.Hour))
			s.Close()
			if err != nil || err2 != nil || !now || later {
				t.Fatalf("hosted now %v, in an hour %v; %v %v", now, later, err, err2)
			}
		}
	}
	ended := func(t *testing.T, d *fedDaemon, name string) {
		t.Helper()
		eventually(t, name+" revoked both ways", func() bool {
			l := d.list()
			return len(l.Paired) == 1 && l.Paired[0].State == "revoked" && len(l.Granted) == 1 && l.Granted[0].RevokedAt != ""
		})
	}
	t.Run("revoke on B", func(t *testing.T) {
		a, b := newFedDaemon(t), newFedDaemon(t)
		a.start()
		b.start()
		pairMachines(t, a, b)
		_, onB := twoWay(t, a, b)
		if _, err := b.owner().RevokeMachine(ctx, "mini"); err != nil {
			t.Fatal(err)
		}
		l := b.list()
		if l.Granted[0].RevokedAt == "" || l.Paired[0].State != "removed" {
			t.Fatalf("B after its revoke: %+v", l)
		}
		path := filepath.Join(b.dir, "machines", onB.PairingID)
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			entries, readErr := os.ReadDir(path)
			names := make([]string, 0, len(entries))
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			t.Fatalf("B's credential directory stays: stat=%v, remaining files=%q, read=%v", err, names, readErr)
		}
		ended(t, a, "b")
		unhosted(t, a, b)
	})
	t.Run("remove on A", func(t *testing.T) {
		a, b := newFedDaemon(t), newFedDaemon(t)
		a.start()
		b.start()
		pairMachines(t, a, b)
		twoWay(t, a, b)
		if _, err := a.owner().RemoveMachine(ctx, "b"); err != nil {
			t.Fatal(err)
		}
		if l := a.list(); l.Granted[0].RevokedAt == "" || l.Paired[0].State != "removed" {
			t.Fatalf("A after its remove: %+v", l)
		}
		ended(t, b, "mini")
		unhosted(t, a, b)
	})
}

// One machine has one pairing. A second add, by either side and under any
// name, is refused before anything is sent and names the pairing to remove;
// after the removal the same code pairs again, both ways. So a half-finished
// pairing locks nobody out.
func TestPairAgainAfterRemoval(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	for _, d := range []*fedDaemon{a, b} {
		// A machine hears a removal when its held status read ends.
		d.opts.Waits.ViewWait = time.Second
	}
	a.start()
	b.start()
	// again adds code on d as name: refused while the pairing held is there,
	// then paired both ways once the owner removed that one.
	again := func(d, other *fedDaemon, code, name, held, onOther string) {
		t.Helper()
		before := len(d.list().Paired)
		grants := len(other.list().Granted)
		_, err := d.owner().AddMachine(ctx, service.AddMachineRequest{Code: code, Name: name})
		if service.CodeOf(err) != service.Conflict || !strings.Contains(err.Error(), "cuejack machine remove "+held+".") {
			t.Fatalf("a second pairing beside %s: %v", held, err)
		}
		if len(d.list().Paired) != before || len(other.list().Granted) != grants {
			t.Fatalf("the refused add left something: %+v; grants %+v", d.list().Paired, other.list().Granted)
		}
		if _, err := d.owner().RemoveMachine(ctx, held); err != nil {
			t.Fatal(err)
		}
		d.faults.setOn("", "")
		if m, err := d.owner().AddMachine(ctx, service.AddMachineRequest{Code: code, Name: name}); err != nil || m.State != "active" {
			t.Fatalf("the same code after the removal: %+v %v", m, err)
		}
		d.waitWhy(t, name, "both", "")
		other.waitWhy(t, onOther, "both", "")
	}

	// Half-finished: the first code never reached B.
	a.faults.setOn("refuse", federation.PairPath)
	if _, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: b.invite("mini").Code, Name: "b"}); service.CodeOf(err) != service.Unavailable {
		t.Fatalf("refused send: %v", err)
	}
	// again lets the calls through only after the removal.
	again(a, b, b.invite("mini2").Code, "b2", "b", "mini2")
	// Active, by the same side.
	again(a, b, b.invite("mini3").Code, "b3", "b2", "mini3")
	// B already paired back: B's own add of A is the second pairing there.
	again(b, a, a.invite("b4").Code, "mini4", "mini3", "b4")
}

// Adds of one code at the same time are repeats: each gives the one pairing,
// none is told to remove it, and only its credential directory stays.
func TestOverlappingAddsOfOneCode(t *testing.T) {
	pairParallel(t)
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	req := service.AddMachineRequest{Code: b.invite("mini").Code, Name: "b"}
	type result struct {
		m   service.PairedMachine
		err error
	}
	const calls = 8
	start, results := make(chan struct{}), make(chan result, calls)
	for range calls {
		go func() {
			<-start
			m, err := a.svc.Load().AddMachine(context.Background(), service.Owner, req)
			results <- result{m, err}
		}()
	}
	close(start)
	ids := map[string]bool{}
	for range calls {
		r := <-results
		if r.err != nil || r.m.State != "active" {
			t.Errorf("an overlapping add: %+v %v", r.m, r.err)
		}
		ids[r.m.PairingID] = true
	}
	dirs, err := os.ReadDir(filepath.Join(a.dir, "machines"))
	if len(ids) != 1 || len(a.list().Paired) != 1 || err != nil || len(dirs) != 1 {
		t.Fatalf("pairings %v, listed %+v, directories %v %v", ids, a.list().Paired, dirs, err)
	}
}

// A sequential repeat gives the recorded pairing without preparing a
// credential: it works while the credential directory takes no new entry.
func TestRepeatedAddNeedsNoCredential(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	req := service.AddMachineRequest{Code: b.invite("mini").Code, Name: "b"}
	m, err := a.owner().AddMachine(ctx, req)
	if err != nil || m.State != "active" {
		t.Fatalf("add: %+v %v", m, err)
	}
	root := filepath.Join(a.dir, "machines")
	t.Cleanup(func() { os.Chmod(root, 0o700) })
	repeat := func(state string) {
		t.Helper()
		if err := os.Chmod(root, 0o500); err != nil {
			t.Fatal(err)
		}
		again, err := a.owner().AddMachine(ctx, req)
		if err != nil || again.PairingID != m.PairingID || again.State != state {
			t.Fatalf("repeat while %s: %+v %v", state, again, err)
		}
		if err := os.Chmod(root, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	twoWay(t, a, b)
	repeat("active")
	if _, err := a.owner().RemoveMachine(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	repeat("removed")
}

// A machine in quarantine sends no pairback and no pair call until its
// release.
func TestPairBackQuarantine(t *testing.T) {
	pairParallel(t)
	t.Run("pair", testQuarantinedPair)
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	// The pairback does not reach B before the restore.
	a.faults.setOn("refuse", federation.PairBackPath)
	pairMachines(t, a, b)
	a.halt()
	if _, err := DeclareRestore(context.Background(), a.dir); err != nil {
		t.Fatal(err)
	}
	a.faults.setOn("", "")
	a.start()
	if a.list().Identity.RestoredAt == "" {
		t.Fatal("not in quarantine")
	}
	for deadline := time.Now().Add(testenv.Scale(1500 * time.Millisecond)); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
		if len(b.list().Paired) > 0 {
			t.Fatalf("a machine in quarantine paired back: %+v", b.list().Paired)
		}
	}
	if m, _ := a.pairing("b"); m.Direction != "out only" {
		t.Fatalf("A's pairing in quarantine: %+v", m)
	}
	if _, err := a.owner().ReleaseRestore(context.Background()); err != nil {
		t.Fatal(err)
	}
	twoWay(t, a, b)
}

// backRoots makes n directories under dir whose names are size bytes.
func backRoots(t *testing.T, dir string, n, size int) []string {
	t.Helper()
	var roots []string
	for i := 0; i < n; i++ {
		p := filepath.Join(dir, strings.Repeat(string(rune('a'+i)), size))
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		roots = append(roots, p)
	}
	return roots
}

// The back code must fit the code limit (federation.MaxCode): machine
// add refuses roots that would not fit before anything is committed or
// sent; the largest roots that fit pair both ways.
func TestPairBackCodeBound(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	inv := b.invite("mini")
	_, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv.Code, Name: "b", Projects: backRoots(t, a.dir, 16, 180)})
	if service.CodeOf(err) != service.InvalidArgument || !strings.Contains(err.Error(), "do not fit") {
		t.Fatalf("16 long roots: %v", err)
	}
	if len(a.list().Paired) != 0 || len(b.list().Granted) != 0 {
		t.Fatalf("a refused add committed: %+v %+v", a.list().Paired, b.list().Granted)
	}
	// The largest accepted roots: one byte more in the last name is refused.
	big := filepath.Join(a.dir, "big")
	if err := os.Mkdir(big, 0o700); err != nil {
		t.Fatal(err)
	}
	// The code names canonical roots (symlinks resolved). Pick a root
	// name size for which the bound falls within the last name.
	canon, err := filepath.EvalSymlinks(big)
	if err != nil {
		t.Fatal(err)
	}
	fits := func(size, lastSize int) bool {
		var projects []string
		for i := 0; i < 15; i++ {
			projects = append(projects, filepath.Join(canon, strings.Repeat(string(rune('a'+i)), size)))
		}
		return federation.Code{MachineID: "mch_" + strings.Repeat("a", 32), Name: strings.Repeat("n", 32),
			Relay: "wss://" + strings.Repeat("h", federation.MaxRelayURL-6), Room: strings.Repeat("r", 64), Key: strings.Repeat("p", 64),
			Secret:   federation.SecretPrefix + strings.Repeat("s", 43),
			Projects: append(projects, filepath.Join(canon, strings.Repeat("z", lastSize))), View: true}.Fits()
	}
	size, last := 0, 0
	for n := 200; n > 0 && size == 0; n-- {
		if fits(n, 1) && !fits(n, 255) {
			size = n
		}
	}
	if size == 0 {
		t.Fatal("no root size puts the bound within the last name")
	}
	for fits(size, last+1) {
		last++
	}
	roots := backRoots(t, big, 15, size)
	over := filepath.Join(big, strings.Repeat("z", last+1))
	fit := filepath.Join(big, strings.Repeat("y", last))
	for _, p := range []string{over, fit} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv.Code, Name: "b", Projects: append(roots, over)}); service.CodeOf(err) != service.InvalidArgument {
		t.Fatalf("one byte over: %v", err)
	}
	if _, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv.Code, Name: "b", Projects: append(roots, fit)}); err != nil {
		t.Fatal(err)
	}
	_, onB := twoWay(t, a, b)
	if len(onB.Scopes.Projects) != 16 {
		t.Fatalf("B's scopes on A: %+v", onB.Scopes)
	}
}

// B pairs back and pairs with A while A loses the pairback reply: A still
// reads the receipt and deletes its back code, though the reverse grant
// is already active; a start deletes a back code left after its answer.
func TestPairBackLostReplyAfterReverse(t *testing.T) {
	pairParallel(t)
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	a.faults.setOn("drop-reply", federation.PairBackPath)
	m := pairMachines(t, a, b)
	twoWay(t, a, b)
	a.faults.setOn("", federation.PairBackPath)
	path := filepath.Join(a.dir, "machines", m.PairingID, "back")
	eventually(t, "the back code deleted", func() bool {
		_, err := os.Stat(path)
		return errors.Is(err, os.ErrNotExist)
	})
	if a.faults.count() < 1 {
		t.Fatal("A finished without reading the receipt")
	}
	// A back code left after its answer (a stop before the delete).
	a.halt()
	if err := os.WriteFile(path, []byte("stale\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.start()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the start kept an answered back code: %v", err)
	}
}

func testQuarantinedPair(t *testing.T) {
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	inv := b.invite("mini")
	a.faults.setOn("refuse", federation.PairPath)
	if _, err := a.owner().AddMachine(context.Background(), service.AddMachineRequest{Code: inv.Code, Name: "b"}); service.CodeOf(err) != service.Unavailable {
		t.Fatalf("refused pair: %v", err)
	}
	a.halt()
	if _, err := DeclareRestore(context.Background(), a.dir); err != nil {
		t.Fatal(err)
	}
	a.faults.setOn("", federation.PairPath)
	a.start()
	time.Sleep(testenv.Scale(1500 * time.Millisecond))
	if n := a.faults.count(); n != 0 || len(b.list().Granted) != 0 {
		t.Fatalf("a machine in quarantine called pair: %d calls, grants %+v", n, b.list().Granted)
	}
	if _, err := a.owner().ReleaseRestore(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the pairing after release", func() bool { m, _ := a.pairing("b"); return m.State == "active" })
}

// A machine offline long after the other one revoked their relationship
// still hears the refusal when it returns, and its pairing and grant end.
func TestRevokeReachesAPeerOfflineForLong(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	pairMachines(t, a, b)
	twoWay(t, a, b)
	a.halt()
	if _, err := b.owner().RevokeMachine(ctx, "mini"); err != nil {
		t.Fatal(err)
	}
	b.halt()
	// The revocation is a year old when A returns.
	db, err := testenv.OpenLedger(filepath.Join(b.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE grants SET revoked_at=? WHERE kind='machine' AND revoked_at IS NOT NULL`, task.Stamp(time.Now().Add(-365*24*time.Hour)))
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	b.start()
	a.start()
	eventually(t, "A's pairing ended by B's refusal", func() bool {
		l := a.list()
		return len(l.Paired) == 1 && l.Paired[0].State == "revoked" && len(l.Granted) == 1 && l.Granted[0].RevokedAt != ""
	})
}
