package price

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/safehttp"
)

// A retired model or kind leaves the source for good: checks stay full, and
// the last rates stay in effect. On main this was partial for ever.
func TestGoneQuoteIsNotPartial(t *testing.T) {
	now := stamp("2026-11-18T12:00:00Z")
	body := withModel(fixture(), "openai", "gpt-6.2-sol", sol62("2"))
	m := refresher(t, &body, &now)
	m.attempt(context.Background())
	noCost := map[string]any{"id": "gpt-6.2-sol"}
	for name, gone := range map[string][]byte{
		"admitted row": fixture(),
		"admitted fee": withModel(fixture(), "openai", "gpt-6.2-sol", noCost),
		"reviewed row": without(body, "openai", "gpt-6.1-sol"),
	} {
		body = gone
		now = now.Add(24 * time.Hour)
		r := m.attempt(context.Background())
		if r.State != "checked" || r.UnreadCount != 0 || r.CheckedAt != now.Format(time.RFC3339Nano) {
			t.Fatalf("%s: %+v", name, r)
		}
		for _, id := range []string{"gpt-6.2-sol", "gpt-6.1-sol"} {
			if rates, ok := m.Snapshot().Lookup(id, now.Format(time.RFC3339Nano)); !ok || *rates[0] != 2000000 {
				t.Fatalf("%s: %s lost its last rate", name, id)
			}
		}
	}
}

// Partial is a quote that is in the answer and cannot be used, by name.
func TestUnreadQuoteIsPartial(t *testing.T) {
	cost := func(id string, kv ...string) map[string]any {
		c := map[string]any{}
		for i := 0; i < len(kv); i += 2 {
			c[kv[i]] = json.Number(kv[i+1])
		}
		return map[string]any{"id": id, "cost": c}
	}
	bad := sol62("2")
	bad["cost"].(map[string]any)["input"] = "two"
	badCache := sol62("9")
	badCache["cost"].(map[string]any)["cache_read"] = "none"
	usable := cost("gpt-6.2-sol", "input", "9", "output", "9")
	// The reviewed model's saved rate differs from its embedded one.
	admitted := withModel(changed(fixture(), "gpt-6.1-sol", "input", json.Number("3")), "openai", "gpt-6.2-sol", sol62("2"))
	var noOpenAI map[string]any
	json.Unmarshal(admitted, &noOpenAI)
	delete(noOpenAI, "openai")
	missing, _ := json.Marshal(noOpenAI)
	openai := []string{"gpt-6.2-sol"}
	for id, list := range floor.Models {
		if list[0].Provider == "openai" {
			openai = append(openai, id)
		}
	}
	slices.Sort(openai)
	for _, tc := range []struct {
		name string
		body []byte
		want []string
	}{
		{"base rate", withModel(admitted, "openai", "gpt-6.2-sol", bad), []string{"gpt-6.2-sol"}},
		{"cache rate", withModel(admitted, "openai", "gpt-6.2-sol", badCache), []string{"gpt-6.2-sol"}},
		{"reviewed rate", changed(admitted, "gpt-6.1-sol", "input", "two"), []string{"gpt-6.1-sol"}},
		{"two providers", withModel(admitted, "anthropic", "gpt-6.2-sol", usable), []string{"gpt-6.2-sol"}},
		{"another provider", withModel(without(admitted, "openai", "gpt-6.2-sol"), "anthropic", "gpt-6.2-sol", usable), []string{"gpt-6.2-sol"}},
		{"another provider's half pair", withModel(without(admitted, "openai", "gpt-6.2-sol"), "anthropic", "gpt-6.2-sol", cost("gpt-6.2-sol", "input", "9")), []string{"gpt-6.2-sol"}},
		{"reviewed, another provider", withModel(without(admitted, "openai", "gpt-6.1-sol"), "anthropic", "gpt-6.1-sol", cost("gpt-6.1-sol", "input", "8", "output", "9")), []string{"gpt-6.1-sol"}},
		{"admitted, input only", withModel(admitted, "openai", "gpt-6.2-sol", cost("gpt-6.2-sol", "input", "9")), []string{"gpt-6.2-sol"}},
		{"admitted, output only", withModel(admitted, "openai", "gpt-6.2-sol", cost("gpt-6.2-sol", "output", "9")), []string{"gpt-6.2-sol"}},
		{"admitted, cache only", withModel(admitted, "openai", "gpt-6.2-sol", cost("gpt-6.2-sol", "cache_read", "9")), []string{"gpt-6.2-sol"}},
		{"reviewed, input only", withModel(admitted, "openai", "gpt-6.1-sol", cost("gpt-6.1-sol", "input", "9")), []string{"gpt-6.1-sol"}},
		{"a whole provider", missing, openai},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := stamp("2026-11-18T12:00:00Z")
			body := admitted
			m := refresher(t, &body, &now)
			checked := m.attempt(context.Background()).CheckedAt
			body = tc.body
			now = now.Add(time.Hour)
			r := m.attempt(context.Background())
			if r.State != "partial" || r.CheckedAt != checked || r.UnreadCount != len(tc.want) || !slices.Equal(r.Unread, tc.want) || len(r.Changed)+len(r.Admitted) != 0 {
				t.Fatalf("%+v", r)
			}
			for id, input := range map[string]int64{"gpt-6.2-sol": 2000000, "gpt-6.1-sol": 3000000} {
				if rates, ok := m.Snapshot().Lookup(id, now.Format(time.RFC3339Nano)); !ok || *rates[0] != input || *rates[1] != 10000000 || rates[2] == nil || rates[3] == nil {
					t.Fatalf("the last rates of %s did not stay", id)
				}
			}
		})
	}
	// Another provider's quote says nothing while the reviewed one quotes.
	// An unread row of a model without a price names nothing.
	for _, body := range [][]byte{
		withModel(admitted, "anthropic", "gpt-6.1-sol", cost("gpt-6.1-sol", "input", "8", "output", "9")),
		withModel(admitted, "openai", "gpt-new", cost("gpt-new", "input", "8")),
	} {
		now := stamp("2026-11-18T12:00:00Z")
		if r := refresher(t, &body, &now).attempt(context.Background()); r.State != "checked" || !slices.Equal(r.Admitted, []string{"gpt-6.2-sol"}) || !slices.Equal(r.Changed, []string{"gpt-6.1-sol"}) {
			t.Fatalf("%+v", r)
		}
	}
	// The names are bounded and the count is not.
	now := stamp("2026-11-18T12:00:00Z")
	body, half := fixture(), fixture()
	for i := range maxUnread + 5 {
		id := fmt.Sprintf("gpt-new-%02d", i)
		body = withModel(body, "openai", id, cost(id, "input", "1", "output", "1"))
		half = withModel(half, "openai", id, cost(id, "input", "1"))
	}
	m := refresher(t, &body, &now)
	m.attempt(context.Background())
	body, now = half, now.Add(time.Hour)
	if r := m.attempt(context.Background()); len(r.Unread) != maxUnread || r.UnreadCount != maxUnread+5 {
		t.Fatalf("%+v", r)
	}
}

// earlyRun is one running loop in a synctest bubble, a full check saved an
// hour before its start. calls gives the bubble time of each fetch.
func earlyRun(t *testing.T, enabled bool, answer func() (int, []byte)) (m *Manager, calls func() []time.Duration, stop func()) {
	t.Helper()
	start := time.Now()
	clock := func() time.Time { return stamp("2026-11-18T12:00:00Z").Add(time.Since(start)) }
	dir := t.TempDir()
	New(dir, true, Options{Now: clock, Fetch: func(context.Context) (safehttp.Response, error) {
		return safehttp.Response{Status: 200, Body: fixture()}, nil
	}}).attempt(context.Background())
	time.Sleep(time.Hour)
	begin := time.Now()
	// Fake time orders nothing for the race detector: the lock does.
	var mu sync.Mutex
	var at []time.Duration
	calls = func() []time.Duration { mu.Lock(); defer mu.Unlock(); return slices.Clone(at) }
	m = New(dir, enabled, Options{Now: clock, Fetch: func(context.Context) (safehttp.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		at = append(at, time.Since(begin))
		status, body := answer()
		return safehttp.Response{Status: status, Body: body}, nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	return m, calls, func() { cancel(); <-done }
}

func TestUnpricedModelChecksEarly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		body := withModel(fixture(), "openai", "gpt-6.2-sol", sol62("2"))
		m, calls, stop := earlyRun(t, true, func() (int, []byte) { return 200, body })
		defer stop()
		// A priced model, one without a name and one that no provider can
		// quote ask for nothing.
		m.Want("gpt-6.1-sol", "", string(make([]byte, maxID+1)))
		synctest.Wait()
		if len(calls()) != 0 {
			t.Fatal("a check without an unpriced model", calls())
		}
		for range 100 {
			m.Want("gpt-6.2-sol")
		}
		synctest.Wait()
		if _, ok := m.Snapshot().Lookup("gpt-6.2-sol", "2026-11-18T14:00:00Z"); !ok || len(calls()) != 1 {
			t.Fatal("not priced by one early check", ok, calls())
		}
		// Another new model waits out the floor, once, without a second ask.
		body = withModel(body, "openai", "gpt-6.3-sol", map[string]any{"id": "gpt-6.3-sol", "cost": map[string]any{"input": json.Number("1"), "output": json.Number("1")}})
		time.Sleep(time.Minute)
		m.Want("gpt-6.3-sol")
		time.Sleep(Floor - time.Minute - time.Second)
		synctest.Wait()
		if len(calls()) != 1 {
			t.Fatal("a check within the floor", calls())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if !slices.Equal(calls(), []time.Duration{0, Floor}) || !m.Snapshot().has("gpt-6.3-sol") {
			t.Fatal(calls())
		}
		// An early check moves the daily one.
		time.Sleep(daily)
		synctest.Wait()
		if !slices.Equal(calls(), []time.Duration{0, Floor, Floor + daily}) {
			t.Fatal(calls())
		}
	})
}

// A model that the source never quotes, read every minute: the waits double
// up to the daily check. Another model does not wait for it.
func TestNeverQuotedModelBacksOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, calls, stop := earlyRun(t, true, func() (int, []byte) { return 200, fixture() })
		defer stop()
		read := func(d time.Duration, ids ...string) {
			for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(time.Minute) {
				m.Want(ids...)
			}
			synctest.Wait()
		}
		read(80*time.Hour, "never-quoted")
		h := time.Hour
		if want := []time.Duration{0, 1 * h, 3 * h, 7 * h, 15 * h, 31 * h, 55 * h, 79 * h}; !slices.Equal(calls(), want) {
			t.Fatal(calls())
		}
		n := len(calls())
		read(2*time.Minute, "never-quoted", "another-new")
		if len(calls()) != n+1 {
			t.Fatal("a new model waited for a never quoted one", calls())
		}
	})
}

func TestEarlyCheckFailureRetriesHourly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, calls, stop := earlyRun(t, true, func() (int, []byte) { return 503, nil })
		defer stop()
		for range 4*60 + 1 {
			m.Want("gpt-6.2-sol")
			time.Sleep(time.Minute)
		}
		synctest.Wait()
		h := time.Hour
		if !slices.Equal(calls(), []time.Duration{0, h, 2 * h, 3 * h, 4 * h}) {
			t.Fatal(calls())
		}
	})
}

func TestEarlyCheckRespectsOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, calls, stop := earlyRun(t, false, func() (int, []byte) { return 200, fixture() })
		defer stop()
		m.Want("gpt-6.2-sol")
		time.Sleep(48 * time.Hour)
		if len(calls()) != 0 || len(m.wanted) != 0 {
			t.Fatal("fetched with price refresh off", calls())
		}
	})
}

// A bad cache value keeps a row unpublished, but its base pair still competes
// for the id: another provider never becomes the owner of a model that two
// providers quote, and history that it backfills never appears.
func TestBadCacheStillCompetes(t *testing.T) {
	now := stamp("2026-12-20T00:00:00Z")
	quotes := func(bad bool) []byte {
		a, b := released("2", "2026-12-01"), released("99", "2026-12-01")
		if bad {
			a["cost"].(map[string]any)["cache_read"] = "bad"
		}
		return withModel(withModel(fixture(), "openai", "gpt-6.2-sol", a), "anthropic", "gpt-6.2-sol", b)
	}
	var body []byte
	m := refresher(t, &body, &now)
	for i, bad := range []bool{false, true, false} {
		body = quotes(bad)
		if r := m.attempt(context.Background()); r.State != "checked" || len(r.Admitted) != 0 || m.Snapshot().has("gpt-6.2-sol") {
			t.Fatalf("step %d: an ambiguous new id was priced: %+v", i, r)
		}
		now = now.Add(time.Hour)
	}
}

// Saved OpenAI history: OpenAI changes its rate while Anthropic's row has a
// bad cache value. The id is ambiguous, so the last rates stay.
func TestBadCacheMakesSavedIDAmbiguous(t *testing.T) {
	now := stamp("2026-12-20T00:00:00Z")
	body := withModel(fixture(), "openai", "gpt-6.2-sol", sol62("2"))
	m := refresher(t, &body, &now)
	checked := m.attempt(context.Background()).CheckedAt
	now = now.Add(time.Hour)
	other := sol62("99")
	other["cost"].(map[string]any)["cache_read"] = "bad"
	body = withModel(withModel(fixture(), "openai", "gpt-6.2-sol", sol62("3")), "anthropic", "gpt-6.2-sol", other)
	r := m.attempt(context.Background())
	rates, ok := m.Snapshot().Lookup("gpt-6.2-sol", now.Format(time.RFC3339Nano))
	if r.State != "partial" || r.CheckedAt != checked || !slices.Equal(r.Unread, []string{"gpt-6.2-sol"}) || len(r.Changed) != 0 || !ok || *rates[0] != 2000000 {
		t.Fatalf("a saved ambiguous id: %+v, %v", r, rates)
	}
}
