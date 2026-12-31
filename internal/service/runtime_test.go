package service

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeHosts is a driver view of hosts with fixed answers.
type fakeHosts struct {
	linked  int
	dirs    []string
	serving map[string]bool
}

func (f fakeHosts) Linked() int                               { return f.linked }
func (f fakeHosts) Directories() ([]string, error)            { return f.dirs, nil }
func (f fakeHosts) Serving(_ context.Context, id string) bool { return f.serving[id] }

func TestRuntimeHealthComparesHostsWithLedger(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	if _, err := svc.Runtime(ctx, Agent); CodeOf(err) != PermissionDenied {
		t.Fatalf("agent runtime: %v", err)
	}
	// Without an executor there is no hosts part.
	rt, err := svc.Runtime(ctx, Owner)
	if err != nil || rt.Hosts != nil || rt.Goroutines < 1 || rt.HeapInUse == 0 || rt.HeapFromOS < rt.HeapInUse/2 ||
		rt.TotalFromOS < rt.HeapFromOS || rt.UptimeSeconds < 0 || rt.Started.IsZero() {
		t.Fatalf("runtime = %+v %v", rt, err)
	}
	if rt.OpenFiles < 3 {
		t.Fatalf("open files = %d", rt.OpenFiles)
	}

	open1 := delegate(t, svc, "a", "k1")
	closed := delegate(t, svc, "a", "k2")
	c1, _ := store.Context(ctx, open1.ContextID)
	c2, _ := store.Context(ctx, closed.ContextID)
	if _, err := svc.Cancel(ctx, Agent, closed.ID, CancelRequest{Originator: "a", Reason: "test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CloseContext(ctx, "a", closed.ContextID); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkNeverStarted(ctx, c2.SessionID); err != nil {
		t.Fatal(err)
	}
	unknown := "ses_000000000000000000ff"
	svc.SetHosts(fakeHosts{linked: 1, dirs: []string{c1.SessionID, c2.SessionID, unknown},
		serving: map[string]bool{c1.SessionID: true, c2.SessionID: true}})
	rt, err = svc.Runtime(ctx, Owner)
	if err != nil || rt.Hosts == nil {
		t.Fatalf("runtime = %+v %v", rt, err)
	}
	want := HostsHealth{Linked: 1, OpenSessions: 1, Directories: 3, Closed: 1, Unknown: 1, ServingClosed: 1}
	if *rt.Hosts != want {
		t.Fatalf("hosts = %+v, want %+v", *rt.Hosts, want)
	}
	if !slices.Equal(rt.Mismatches, []string{"1 host directory without a session in the ledger", "1 host serves without an open session"}) {
		t.Fatalf("mismatches = %q", rt.Mismatches)
	}

	// Matching hosts show no mismatch; more linked than open does.
	svc.SetHosts(fakeHosts{linked: 2, dirs: []string{c1.SessionID, c2.SessionID}})
	rt, err = svc.Runtime(ctx, Owner)
	if err != nil || !slices.Equal(rt.Mismatches, []string{"2 hosts linked, but the ledger has 1 open"}) {
		t.Fatalf("runtime = %+v %v", rt, err)
	}
}

func TestRuntimeProfile(t *testing.T) {
	// Serial: it takes the process-wide CPU profile and asserts an elapsed-time bound.
	svc, _ := open(t)
	ctx := context.Background()
	if _, err := svc.RuntimeProfile(ctx, Agent, RuntimeProfileRequest{Kind: ProfileHeap}); CodeOf(err) != PermissionDenied {
		t.Fatalf("agent profile: %v", err)
	}
	for _, in := range []RuntimeProfileRequest{{Kind: "block"}, {Kind: ProfileCPU, Seconds: MaxProfileSecs + 1},
		{Kind: ProfileCPU, Seconds: -1}, {Kind: ProfileHeap, Seconds: 5}} {
		if _, err := svc.RuntimeProfile(ctx, Owner, in); CodeOf(err) != InvalidArgument {
			t.Fatalf("profile %+v: %v", in, err)
		}
	}
	for _, kind := range []string{ProfileHeap, ProfileGoroutine} {
		p, err := svc.RuntimeProfile(ctx, Owner, RuntimeProfileRequest{Kind: kind})
		// A profile in its protobuf form is gzipped.
		if err != nil || p.Kind != kind || len(p.Data) < 2 || p.Data[0] != 0x1f || p.Data[1] != 0x8b {
			t.Fatalf("%s profile = %v, %d bytes", kind, err, len(p.Data))
		}
	}

	// One profile at a time: a second one while a CPU profile runs is
	// refused, and the CPU profile stops when its caller goes.
	cpuCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	var cpuErr error
	go func() {
		defer wg.Done()
		_, cpuErr = svc.RuntimeProfile(cpuCtx, Owner, RuntimeProfileRequest{Kind: ProfileCPU, Seconds: MaxProfileSecs})
	}()
	for deadline := time.Now().Add(5 * time.Second); !profiling.Load(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the cpu profile did not start")
		}
	}
	if _, err := svc.RuntimeProfile(ctx, Owner, RuntimeProfileRequest{Kind: ProfileGoroutine}); CodeOf(err) != Conflict ||
		!strings.Contains(err.Error(), "a profile is running") {
		t.Fatalf("second profile while a cpu profile runs: %v", err)
	}
	started := time.Now()
	cancel()
	wg.Wait()
	if cpuErr == nil || time.Since(started) > 5*time.Second {
		t.Fatalf("cancelled cpu profile: %v after %s", cpuErr, time.Since(started))
	}
	p, err := svc.RuntimeProfile(ctx, Owner, RuntimeProfileRequest{Kind: ProfileCPU, Seconds: 1})
	if err != nil || p.Seconds != 1 || len(p.Data) == 0 {
		t.Fatalf("cpu profile = %v, %+v", err, p.Seconds)
	}
}

// A session that starts while the health reads (its row and then its
// host directory appear between the directory list and the ledger read,
// or just before the list) is open, never closed: the directories are
// listed before the ledger is read.
func TestRuntimeHealthSessionStartingDuringTheRead(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	var started Task
	h := &listingHosts{serving: map[string]bool{}}
	h.listed = func() {
		// The driver made the directory of a session the ledger has: the
		// delegation commits its row first.
		started = delegate(t, svc, "a", "k1")
		c, _ := store.Context(ctx, started.ContextID)
		h.dirs, h.serving[c.SessionID] = []string{c.SessionID}, true
	}
	svc.SetHosts(h)
	rt, err := svc.Runtime(ctx, Owner)
	if err != nil || rt.Hosts == nil {
		t.Fatalf("runtime = %+v %v", rt, err)
	}
	want := HostsHealth{OpenSessions: 1, Directories: 1}
	if *rt.Hosts != want || len(rt.Mismatches) != 0 {
		t.Fatalf("hosts = %+v %q, want %+v and no mismatch", *rt.Hosts, rt.Mismatches, want)
	}
}

// listingHosts runs listed as its directories are listed.
type listingHosts struct {
	dirs    []string
	serving map[string]bool
	listed  func()
}

func (h *listingHosts) Linked() int { return 0 }
func (h *listingHosts) Directories() ([]string, error) {
	h.listed()
	return h.dirs, nil
}
func (h *listingHosts) Serving(_ context.Context, id string) bool { return h.serving[id] }
