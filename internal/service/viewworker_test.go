package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/task"
)

type viewTransport func(*http.Request) (*http.Response, error)

// RoundTrip answers as a machine of this build: an answer that names no wire
// version gets this build's, so only a test that sets another one models
// another build.
func (f viewTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := f(r)
	if res != nil {
		if res.Header == nil {
			res.Header = http.Header{}
		}
		if _, ok := res.Header[federation.HeaderAPI]; !ok {
			res.Header.Set(federation.HeaderAPI, federation.API)
		}
	}
	return res, err
}

// The real worker's timers run on synctest's clock. No daemon, socket or
// test timing override is needed to check every backoff and the reset.
func TestViewWorkerBackoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, _, m, health := viewWorkerFixture(t, true)
		health.OwnerRevision = 1
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var attempts, snapshots atomic.Int32
		var healthy atomic.Bool
		healthy.Store(true)
		svc.fed.Transport = func(http.RoundTripper) http.RoundTripper {
			return viewTransport(func(r *http.Request) (*http.Response, error) {
				var body any
				switch r.URL.Path {
				case federation.HealthPath:
					attempts.Add(1)
					if !healthy.Load() {
						return nil, errors.New("link cut")
					}
					body = health
				case federation.StatusPath:
					if r.URL.Query().Get("since") != "" || r.URL.Query().Get("wait") != "0" {
						t.Errorf("read after a gap is not a whole snapshot: %s", r.URL)
					}
					snapshots.Add(1)
					healthy.Store(false) // The next read fails after this success.
					revision := "r0"
					if snapshots.Load() > 1 {
						revision = "r1"
					}
					status, _ := json.Marshal(Status{Revision: revision})
					body = federation.View{RuntimeID: "run_test", Revision: revision, Status: status}
				case federation.OwnerPath:
					// Every peer serves the owner route.
					body = federation.OwnerDocument{Revision: 1}
				default:
					t.Errorf("unexpected route: %s", r.URL)
					return nil, errors.New("unexpected route")
				}
				raw, err := json.Marshal(body)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw))), Header: make(http.Header)}, err
			})
		}
		done := make(chan struct{})
		go func() { defer close(done); svc.viewWorker(ctx, m, func(string, error) {}) }()
		// The backoff stays at most 2 s while the gap is younger than 30 s
		// (the menu bar's mute), then grows to 8 s.
		delays := []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second}
		for range 15 {
			delays = append(delays, 2*time.Second)
		}
		delays = append(delays, 4*time.Second, 8*time.Second, 8*time.Second)
		for i, delay := range delays {
			synctest.Wait()
			views := svc.views.list()
			if len(views) != 1 || !views[0].Reconnecting || views[0].Reachable || views[0].RetryMillis != delay.Milliseconds() || attempts.Load() != int32(i+2) {
				t.Fatalf("step %d: views %+v, attempts %d, want delay %s", i, views, attempts.Load(), delay)
			}
			time.Sleep(delay - time.Nanosecond)
			synctest.Wait()
			if attempts.Load() != int32(i+2) {
				t.Fatalf("step %d retried before %s", i, delay)
			}
			if i == len(delays)-1 {
				healthy.Store(true)
			}
			time.Sleep(time.Nanosecond)
		}
		synctest.Wait()
		views := svc.views.list()
		if snapshots.Load() != 2 || len(views) != 1 || views[0].RuntimeID != "run_test" || views[0].Revision != "r1" || !views[0].Reconnecting || views[0].RetryMillis != 250 {
			t.Fatalf("backoff did not reset after the snapshot: %d %+v", snapshots.Load(), views)
		}
		cancel()
		<-done
		if len(svc.views.list()) != 0 {
			t.Fatal("view outlived its worker")
		}
	})
}

// Each fixture has its own ledger and credential; only the transport is
// synthetic. The real client decoder and the real worker remain in use.
func viewWorkerFixture(t *testing.T, view bool) (*Service, *task.Store, task.Machine, federation.Health) {
	t.Helper()
	svc, store := open(t)
	svc.fed.StateDir = t.TempDir()
	if err := os.MkdirAll(svc.machineDir("pai_test1"), 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := relay.LoadOrCreateKey(svc.fed.StateDir, filepath.Join("machines", "pai_test1"), pairingKey)
	if err != nil {
		t.Fatal(err)
	}
	m := task.Machine{PairingID: "pai_test1", Name: "b", MachineID: "mch_" + strings.Repeat("b", 32),
		Address: "127.0.0.1:1", Pin: strings.Repeat("c", 64), Fingerprint: federation.Fingerprint(key.Public())}
	ctx := context.Background()
	if _, _, err := store.AddMachine(ctx, m, strings.Repeat("d", 64)); err != nil {
		t.Fatal(err)
	}
	epoch := "hep_" + strings.Repeat("e", 32)
	m, err = store.MachinePaired(ctx, m.PairingID, "grant_test", epoch, task.Scopes{View: view})
	if err != nil {
		t.Fatal(err)
	}

	return svc, store, m, federation.Health{MachineID: m.MachineID, Epoch: epoch, RuntimeID: "run_test"}
}

// These are malformed wire answers, not a daemon/TLS behavior. Run the same
// no-view worker through refused answers and a subsequent valid one on
// virtual time instead of waiting out real 10 s polling intervals.
func TestOwnerSyncRefusesAnswersThatAreNoDocument(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, _, m, health := viewWorkerFixture(t, false)
		health.OwnerRevision = 2
		var mu sync.Mutex
		body := `{}`
		var sinces []string
		set := func(change func()) {
			mu.Lock()
			defer mu.Unlock()
			change()
		}
		svc.fed.Transport = func(http.RoundTripper) http.RoundTripper {
			return viewTransport(func(r *http.Request) (*http.Response, error) {
				mu.Lock()
				defer mu.Unlock()
				raw := body
				switch r.URL.Path {
				case federation.HealthPath:
					b, _ := json.Marshal(health)
					raw = string(b)
				case federation.OwnerPath:
					sinces = append(sinces, r.URL.Query().Get("since"))
				default:
					t.Errorf("unexpected route without view: %s", r.URL)
					return nil, errors.New("unexpected route")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw)), Header: make(http.Header)}, nil
			})
		}
		pulled := func() []string {
			mu.Lock()
			defer mu.Unlock()
			out := sinces
			sinces = nil
			return out
		}
		status := func() OwnerSync {
			list, err := svc.Machines(context.Background(), Owner)
			if err != nil || len(list.Paired) != 1 || list.Paired[0].OwnerSync == nil {
				t.Fatalf("machines: %+v %v", list, err)
			}
			return *list.Paired[0].OwnerSync
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() { defer close(done); svc.viewWorker(ctx, m, func(string, error) {}) }()
		// Each refused answer: the moved revision is pulled once (since the
		// refused one before it), then not again over three health polls.
		want := "0"
		for i, invalid := range []string{`{}`, `null`, `{"revision":2,"unchanged":true}`} {
			synctest.Wait()
			set(func() { body = invalid })
			if i > 0 {
				set(func() { health.OwnerRevision++ })
			}
			time.Sleep(30 * time.Second)
			synctest.Wait()
			settings, err := svc.Settings(ctx, Owner)
			if got := pulled(); len(got) != 1 || got[0] != want || err != nil || settings.MachineNames[m.MachineID] != "" || status().Reason != OwnerCannotApply {
				t.Fatalf("after %s: pulls %v (want one since=%s), settings %+v, status %+v, %v", invalid, got, want, settings, status(), err)
			}
			want = strconv.FormatInt(health.OwnerRevision, 10)
		}
		// A new runtime id pulls the same revision again, whole.
		set(func() { health.RuntimeID = "run_test2" })
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if got := pulled(); len(got) != 1 || got[0] != "0" {
			t.Fatalf("a new runtime id: pulls %v", got)
		}
		wall := time.Now().UnixMilli()
		valid, err := json.Marshal(federation.OwnerDocument{Revision: 5, Entries: []federation.OwnerEntry{
			{Key: task.OwnerMachineNames + m.MachineID, Value: json.RawMessage(`"To catch up"`), Wall: wall, Machine: m.MachineID},
			{Key: "executorSleepAfter", Value: json.RawMessage(`20000`), Wall: wall, Machine: m.MachineID},
		}})
		if err != nil {
			t.Fatal(err)
		}
		before, err := svc.Settings(ctx, Owner)
		if err != nil {
			t.Fatal(err)
		}
		sleep := 10
		if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &before.Revision, ExecutorSleepAfter: &sleep}); err != nil {
			t.Fatal(err)
		}
		set(func() { body, health.OwnerRevision = string(valid), 5 })
		time.Sleep(10 * time.Second)
		synctest.Wait()
		settings, err := svc.Settings(ctx, Owner)
		got := status()
		if err != nil || settings.MachineNames[m.MachineID] != "To catch up" || settings.ExecutorSleepAfter == nil || *settings.ExecutorSleepAfter != 10 || !got.Synced ||
			len(got.Skipped) != 1 || got.Skipped[0] != (OwnerSkipped{Key: "executorSleepAfter", Setting: "Put idle executors to sleep", Reason: OwnerValueNotAccepted}) ||
			!strings.Contains(got.Text, "cannot accept To catch up's value of Put idle executors to sleep") {
			t.Fatalf("valid answer with one skipped entry: %+v %+v %v", settings, got, err)
		}
		cancel()
		<-done
	})
}

func TestOwnerSyncTooLargeByReason(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, _, m, health := viewWorkerFixture(t, false)
		health.OwnerRevision = 2
		var pulls atomic.Int32
		svc.fed.Transport = func(http.RoundTripper) http.RoundTripper {
			return viewTransport(func(r *http.Request) (*http.Response, error) {
				status, raw := 200, ""
				switch r.URL.Path {
				case federation.HealthPath:
					b, _ := json.Marshal(health)
					raw = string(b)
				case federation.OwnerPath:
					pulls.Add(1)
					status, raw = 503, `{"error":{"code":"unavailable","message":"Reworded in a later build."},"reason":"tooLarge"}`
				default:
					return nil, errors.New("unexpected route")
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(raw)), Header: make(http.Header)}, nil
			})
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() { defer close(done); svc.viewWorker(ctx, m, func(string, error) {}) }()
		time.Sleep(40 * time.Second)
		synctest.Wait()
		list, err := svc.Machines(ctx, Owner)
		if err != nil || pulls.Load() != 1 || len(list.Paired) != 1 || list.Paired[0].OwnerSync == nil || list.Paired[0].OwnerSync.Reason != OwnerTooLarge {
			t.Fatalf("pulls %d, machines %+v, %v", pulls.Load(), list, err)
		}
		cancel()
		<-done
	})
}

// Each try's error names another port (else the log gets a line per try).
func TestViewWorkerLogsAFailureOncePerState(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, _, m, _ := viewWorkerFixture(t, true)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var tries atomic.Int32
		svc.fed.Transport = func(http.RoundTripper) http.RoundTripper {
			return viewTransport(func(r *http.Request) (*http.Response, error) {
				n := tries.Add(1)
				if n == 8 {
					return nil, io.EOF
				}
				return nil, &net.OpError{Op: "read", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(100, 64, 0, 1), Port: 60000 + int(n)},
					Err: errors.New("i/o timeout")}
			})
		}
		var mu sync.Mutex
		var lines []string
		done := make(chan struct{})
		go func() {
			defer close(done)
			svc.viewWorker(ctx, m, func(_ string, err error) {
				mu.Lock()
				defer mu.Unlock()
				lines = append(lines, federation.Diagnose(err).String())
			})
		}()
		for tries.Load() < 10 {
			time.Sleep(time.Second)
			synctest.Wait()
		}
		cancel()
		<-done
		mu.Lock()
		defer mu.Unlock()
		if want := []string{"network class=read", "eof", "network class=read"}; !slices.Equal(lines, want) {
			t.Fatalf("%d tries logged %q, want %q", tries.Load(), lines, want)
		}
	})
}
