package price

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/safehttp"
)

func TestNewTableChecksAtStart(t *testing.T) {
	dir := t.TempDir()
	now := stamp("2026-11-20T10:00:00Z")
	var failure error
	m := New(dir, true, Options{Now: func() time.Time { return now }, Fetch: func(context.Context) (safehttp.Response, error) {
		return safehttp.Response{Status: 200, Body: fixture()}, failure
	}})
	if m.firstDelay() != 0 {
		t.Fatal("no saved check must check at once")
	}
	if r := m.attempt(context.Background()); r.State != "checked" || m.saved.Table != floor.Version {
		t.Fatal(r, m.saved.Table)
	}
	path := filepath.Join(dir, "prices-fetched.json")
	var saved map[string]any
	b, _ := os.ReadFile(path)
	if json.Unmarshal(b, &saved) != nil || saved["table"] != floor.Version {
		t.Fatal(string(b))
	}
	now = now.Add(time.Hour)
	same := New(dir, true, Options{Now: func() time.Time { return now }})
	if d := same.firstDelay(); d != 23*time.Hour {
		t.Fatal("same version did not wait out the day", d)
	}
	for _, table := range []string{"2026-01-01-old", ""} {
		c := cache{}
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatal(err)
		}
		c.Table = table
		old, _ := json.Marshal(c)
		if err := os.WriteFile(path, old, 0600); err != nil {
			t.Fatal(err)
		}
		reviewed := New(dir, true, Options{Now: func() time.Time { return now }})
		if !reviewed.Snapshot().Available() || reviewed.firstDelay() != 0 {
			t.Fatalf("table %q did not check at start", table)
		}
		// A failed attempt writes nothing: the next start tries again.
		failure = errors.New("offline")
		reviewed.options.Fetch = m.options.Fetch
		if r := reviewed.attempt(context.Background()); r.State != "failed" || reviewed.saved.Table != table {
			t.Fatal(r, reviewed.saved.Table)
		}
		if New(dir, true, Options{Now: func() time.Time { return now }}).firstDelay() != 0 {
			t.Fatal("a failed attempt saved the new version")
		}
		failure = nil
	}
	c := cache{Models: map[string][]Entry{}, State: "embedded", Table: string(make([]byte, 129))}
	if validateCache(c) == nil {
		t.Fatal("overlong table version accepted")
	}
}

func TestAskedRefresh(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	now := stamp("2026-11-20T10:00:00Z")
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	// The wall clock and the elapsed clock of the floor advance together.
	elapsed := time.Unix(0, 0)
	advance := func(d time.Duration) { mu.Lock(); now, elapsed = now.Add(d), elapsed.Add(d); mu.Unlock() }
	// A fresh check against this table: Run does not fetch at start.
	seed := New(dir, true, Options{Now: clock, Fetch: func(context.Context) (safehttp.Response, error) {
		return safehttp.Response{Status: 200, Body: fixture()}, nil
	}})
	seed.attempt(context.Background())
	advance(time.Hour)

	var calls atomic.Int32
	body := withModel(fixture(), "openai", "gpt-6.2-sol", sol62("2"))
	status := 200
	gate := make(chan struct{})
	close(gate)
	fetch := func(ctx context.Context) (safehttp.Response, error) {
		calls.Add(1)
		mu.Lock()
		g, b, s := gate, body, status
		mu.Unlock()
		<-g
		return safehttp.Response{Status: s, Body: b}, nil
	}
	m := New(dir, true, Options{Now: clock, Fetch: fetch})
	m.mono = func() time.Time { mu.Lock(); defer mu.Unlock(); return elapsed }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	r, err := m.Refresh(ctx)
	if err != nil || r.Repeat || r.State != "checked" || !slices.Equal(r.Admitted, []string{"gpt-6.2-sol"}) || len(r.Changed) != 0 || calls.Load() != 1 {
		t.Fatal(r, err, calls.Load())
	}
	if r.CheckedAt != clock().Format(time.RFC3339Nano) || r.At == "" {
		t.Fatal(r)
	}
	advance(9 * time.Minute)
	again, err := m.Refresh(ctx)
	if err != nil || !again.Repeat || again.At != r.At || !slices.Equal(again.Admitted, r.Admitted) || calls.Load() != 1 {
		t.Fatal("a repeat within the floor fetched", again, err, calls.Load())
	}

	// Two asks while one fetch runs: one fetch, the second answers it.
	advance(2 * time.Minute)
	mu.Lock()
	body = changed(body, "gpt-6.1-sol", "input", json.Number("3"))
	gate = make(chan struct{})
	open := gate
	mu.Unlock()
	results := make(chan Result, 2)
	for range 2 {
		go func() { r, _ := m.Refresh(ctx); results <- r }()
	}
	for deadline := time.Now().Add(5 * time.Second); calls.Load() != 2; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the fetch did not start")
		}
	}
	close(open)
	first, second := <-results, <-results
	if first.Repeat == second.Repeat || calls.Load() != 2 {
		t.Fatal("asks did not run one at a time", first, second, calls.Load())
	}
	if !slices.Equal(first.Changed, []string{"gpt-6.1-sol"}) || len(first.Admitted) != 0 {
		t.Fatal(first)
	}

	// A failure says why in fixed words and keeps the last full check.
	advance(11 * time.Minute)
	mu.Lock()
	status = 503
	mu.Unlock()
	failed, err := m.Refresh(ctx)
	if err != nil || failed.State != "failed" || failed.Reason != "models.dev answered HTTP 503" || failed.CheckedAt != first.CheckedAt {
		t.Fatal(failed, err)
	}
	if m.Snapshot().Info().State != "failed" {
		t.Fatal(m.Snapshot().Info())
	}

	if _, err := New(t.TempDir(), false, Options{}).Refresh(ctx); !errors.Is(err, ErrDisabled) {
		t.Fatal(err)
	}
	broken := t.TempDir()
	os.WriteFile(filepath.Join(broken, "prices-fetched.json"), []byte(`{broken`), 0600)
	if _, err := New(broken, true, Options{}).Refresh(ctx); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	// No running loop: the asker's bound ends the wait.
	short, stop := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stop()
	if _, err := New(t.TempDir(), true, Options{}).Refresh(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

// A wall clock moved back an hour cannot extend the floor, and one moved
// forward an hour cannot end it early.
func TestRefreshFloorIsElapsedTime(t *testing.T) {
	var mu sync.Mutex
	wall := stamp("2026-11-20T12:00:00Z")
	elapsed := time.Unix(0, 0)
	var calls atomic.Int32
	m := New(t.TempDir(), true, Options{Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return wall },
		Fetch: func(context.Context) (safehttp.Response, error) {
			calls.Add(1)
			return safehttp.Response{Status: 503}, nil
		}})
	m.mono = func() time.Time { mu.Lock(); defer mu.Unlock(); return elapsed }
	set := func(w time.Time, e time.Duration) { mu.Lock(); wall, elapsed = w, elapsed.Add(e); mu.Unlock() }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	if r, err := m.Refresh(ctx); err != nil || r.State != "failed" {
		t.Fatal(r, err)
	}
	start := calls.Load() // the start check and maybe this ask
	// Forward an hour on the wall, one second elapsed: still the floor.
	set(stamp("2026-11-20T13:00:00Z"), time.Second)
	if r, _ := m.Refresh(ctx); !r.Repeat || calls.Load() != start {
		t.Fatal("a wall clock jump ended the floor", r, calls.Load())
	}
	// Back to 11:00 on the wall, ten minutes elapsed: the floor is over.
	set(stamp("2026-11-20T11:00:00Z"), Floor)
	if r, _ := m.Refresh(ctx); r.Repeat || calls.Load() != start+1 {
		t.Fatal("a wall clock change extended the floor", r, calls.Load())
	}
}
