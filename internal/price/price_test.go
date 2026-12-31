package price

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/safehttp"
)

func ptr(s string) *string { return &s }
func stamp(s string) time.Time {
	t, e := time.Parse(time.RFC3339Nano, s)
	if e != nil {
		panic(e)
	}
	return t
}
func fixture() []byte {
	root := map[string]any{}
	for id, list := range floor.Models {
		e := list[0]
		p, ok := root[e.Provider].(map[string]any)
		if !ok {
			p = map[string]any{"models": map[string]any{}}
			root[e.Provider] = p
		}
		cost := map[string]any{}
		for k, v := range e.RawCost {
			cost[k] = json.Number(v)
		}
		p["models"].(map[string]any)[id] = map[string]any{"id": id, "cost": cost, "release_date": "2000-01-01"}
	}
	b, _ := json.Marshal(root)
	return b
}
func changed(body []byte, id, kind string, v any) []byte {
	var root map[string]any
	d := json.NewDecoder(strings.NewReader(string(body)))
	d.UseNumber()
	d.Decode(&root)
	models := root[floor.Models[id][0].Provider].(map[string]any)["models"].(map[string]any)
	cost := models[id].(map[string]any)["cost"].(map[string]any)
	if v == nil {
		delete(cost, kind)
	} else {
		cost[kind] = v
	}
	b, _ := json.Marshal(root)
	return b
}

func TestDatedReference(t *testing.T) {
	s := Embedded()
	start := stamp("2026-11-13T05:13:15Z")
	for _, delta := range []time.Duration{-1, 0, 1} {
		r, ok := s.Lookup("gpt-6.1-sol", start.Add(delta).Format(time.RFC3339Nano))
		if !ok || *r[0] != 2000000 {
			t.Fatalf("boundary %s: %v %v", delta, r, ok)
		}
	}
	if _, ok := s.Lookup("gpt-6.1-sol", "2026-11-13T13:13:15+08:00"); !ok {
		t.Fatal("compared RFC3339 text")
	}
	for _, at := range []string{"2026-11-30T23:59:59.999999999Z", "2026-12-01T00:00:00Z", "2026-12-01T00:00:00.000000001Z"} {
		_, ok := s.Lookup("gpt-5.6-sol", at)
		if ok != (at[8:10] == "30") {
			t.Fatal(at, ok)
		}
	}
	for _, id := range []string{"gpt-6.1-sol-latest", "openai/gpt-6.1-sol", "", "gpt-6.1-sol-2026-11-13"} {
		if _, ok := s.Lookup(id, start.Format(time.RFC3339)); ok {
			t.Fatal("fuzzy ID", id)
		}
	}
	saved := map[string][]Entry{"gpt-6.1-sol": {floor.Models["gpt-6.1-sol"][0]}}
	saved["gpt-6.1-sol"][0].Input = ptr("999")
	s = snapshot(saved, Info{State: "checked"})
	rates, _ := s.Lookup("gpt-6.1-sol", start.Format(time.RFC3339))
	if *rates[0] != 2000000 {
		t.Fatal("saved same-date data defeated embedded correction")
	}
}

func TestPresetCoverage(t *testing.T) {
	cases := []struct {
		id, date string
		rates    [4]string
	}{
		{"claude-fable-5-2", "2026-11-09", [4]string{"8", "40", "0.2", "16"}},
		{"claude-opus-5-5", "2026-09-22", [4]string{"4", "20", "0.2", "8"}},
		{"claude-sonnet-5-5", "2026-09-28", [4]string{"2", "10", "0.2", "4"}},
		{"claude-sonnet-5-5", "2026-10-07", [4]string{"2", "10", "0.1", "4"}},
		{"claude-haiku-5-5", "2026-10-07", [4]string{"0.1", "0.5", "0.01", "0.2"}},
		{"gpt-6.1-sol", "2026-09-29", [4]string{"2", "10", "0.1", "2.5"}},
		{"gpt-6-sol", "2026-09-22", [4]string{"2", "10", "0.2", "2.5"}},
		{"gpt-6-luna", "2026-09-22", [4]string{"0.1", "0.5", "0.01", "0.125"}},
		{"gpt-6-astra", "2026-09-03", [4]string{"10", "50", "1", "12.5"}},
		{"gpt-5.6-sol", "2026-07-09", [4]string{"5", "30", "0.5", "6.25"}},
		{"gpt-5.6-sol", "2026-08-21", [4]string{"4", "20", "0.4", "5"}},
		{"gpt-5.6-terra", "2026-07-09", [4]string{"2.5", "15", "0.25", "3.125"}},
		{"gpt-5.6-terra", "2026-07-30", [4]string{"2", "12", "0.2", "2.5"}},
		{"gpt-5.6-luna", "2026-07-09", [4]string{"1", "6", "0.1", "1.25"}},
		{"gpt-5.6-luna", "2026-07-30", [4]string{"0.2", "1.2", "0.02", "0.25"}},
		{"gpt-5.5", "2026-04-23", [4]string{"5", "30", "0.5", ""}},
	}
	s := Embedded()
	previous := map[string][4]string{}
	for _, tc := range cases {
		t.Run(tc.id+"/"+tc.date, func(t *testing.T) {
			at := stamp(tc.date + "T00:00:00Z")
			before := at.Add(-time.Nanosecond).Format(time.RFC3339Nano)
			if old, ok := previous[tc.id]; ok {
				assertReferenceRates(t, s, tc.id, before, old)
			} else if _, ok := s.Lookup(tc.id, before); ok {
				t.Fatal("priced before public release")
			}
			assertReferenceRates(t, s, tc.id, at.Format(time.RFC3339Nano), tc.rates)
			assertReferenceRates(t, s, tc.id, at.Add(time.Hour).Format(time.RFC3339Nano), tc.rates)
			// Check the actual preset's normalization, including historical writes.
			for _, e := range s.models[tc.id] {
				if e.From != at.Format(time.RFC3339) {
					continue
				}
				if e.Basis != "preset" || e.Source == "" || e.Read != "2026-11-13" {
					t.Fatal("missing preset evidence", e)
				}
				if e.CacheWrite != nil {
					v, err := normalize(e.RawCost["cache_write"], e.CacheWritePolicy.Multiply)
					got, _ := rate(v)
					want, _ := rate(tc.rates[3])
					if err != nil || got != want {
						t.Fatal("preset write recipe", v, err)
					}
				}
			}
		})
		previous[tc.id] = tc.rates
	}
}

func assertReferenceRates(t *testing.T, s *Snapshot, id, at string, want [4]string) {
	t.Helper()
	rates, ok := s.Lookup(id, at)
	if !ok {
		t.Fatal("unpriced", id, at)
	}
	for i, value := range want {
		if value == "" {
			if rates[i] != nil {
				t.Fatalf("%s at %s kind %d: quoted unknown kind", id, at, i)
			}
			continue
		}
		n, err := rate(value)
		if err != nil || rates[i] == nil || *rates[i] != n {
			t.Fatalf("%s at %s kind %d: want %s, got %v", id, at, i, value, rates[i])
		}
	}
}

func TestSavedObservationStartsAtObservation(t *testing.T) {
	e := floor.Models["gpt-6.1-sol"][0]
	e.Source = Source
	c := cache{Models: map[string][]Entry{"gpt-6.1-sol": {e}}, State: "checked"}
	if err := validateCache(c); err != nil {
		t.Fatal("refused observation at the coverage boundary", err)
	}
	c.Models["gpt-6.1-sol"][0].From = "2026-09-29T00:00:00Z"
	if err := validateCache(c); err == nil {
		t.Fatal("accepted a saved observation in the preset interval")
	}
}

func TestPresetObservationUnion(t *testing.T) {
	for id, list := range floor.Models {
		t.Run(id, func(t *testing.T) {
			observed := list[0]
			tie := observed
			tie.Source = Source
			tie.Input = ptr("999")
			after := tie
			after.From = instant(observed.From).Add(time.Nanosecond).Format(time.RFC3339Nano)
			after.Input = ptr("888")
			c := cache{Models: map[string][]Entry{id: {after, tie}}, State: "checked"}
			if err := validateCache(c); err != nil {
				t.Fatal("invalid saved fixture", err)
			}
			s := snapshot(c.Models, Info{State: "checked"})
			for _, e := range list {
				if e.Basis == "preset" {
					want := [4]string{}
					for i, v := range e.values() {
						if v != nil {
							want[i] = *v
						}
					}
					assertReferenceRates(t, s, id, e.From, want)
				}
			}
			for _, tc := range []struct{ at, input string }{
				{instant(observed.From).Add(-time.Nanosecond).Format(time.RFC3339Nano), *observed.Input},
				{observed.From, *observed.Input},
				{after.From, "888"},
			} {
				want, _ := rate(tc.input)
				r, ok := s.Lookup(id, tc.at)
				if !ok || r[0] == nil || *r[0] != want {
					t.Fatalf("%s: want %s, got %v", tc.at, tc.input, r)
				}
			}
		})
	}
}

func TestExactAmounts(t *testing.T) {
	var a, b Amount
	a.Add(1250, 2000000)
	b.Add(1250, 2000000)
	if *a.USD != "0.00" || *b.USD != "0.00" {
		t.Fatal(a, b)
	}
	a.Merge(b)
	if *a.PicoUSD != 5000000000 || *a.USD != "0.01" {
		t.Fatal(a)
	}
	var zero Amount
	zero.Add(1, 0)
	if zero.USD == nil || *zero.USD != "0.00" {
		t.Fatal(zero)
	}
	var empty Amount
	if empty.PicoUSD != nil || empty.USD != nil {
		t.Fatal(empty)
	}
	for _, f := range []func(*Amount){func(a *Amount) { a.Add(math.MaxInt64, 2) }, func(a *Amount) { a.Add(math.MaxInt64, 1); a.Add(1, 1) }, func(a *Amount) { a.Add(math.MaxInt64, 1); b := Amount{}; b.Add(1, 1); a.Merge(b) }} {
		a := Amount{}
		f(&a)
		a.Add(1, 1)
		a.Merge(zero)
		if !a.Overflow || !a.Partial || a.PicoUSD != nil || a.USD != nil {
			t.Fatal(a)
		}
	}
	max := Amount{}
	max.Add(math.MaxInt64, 1)
	if *max.USD != "9223372.04" {
		t.Fatal(*max.USD)
	}
	for _, raw := range []string{`-1`, `"-1"`, `"01"`, `"9223372036854775808"`, `"1.0"`} {
		var n Units
		if json.Unmarshal([]byte(raw), &n) == nil {
			t.Fatal(raw)
		}
	}
	for raw, want := range map[string]int64{"1e-6": 1, "1E3": 1000000000, "0e999999999999999": 0} {
		if got, err := rate(raw); err != nil || got != want {
			t.Fatal(raw, got, err)
		}
	}
	for _, s := range []string{"1e-7", "1e10000000", "-1", "1000.000001", "0.0000001", "NaN", "1/2"} {
		if _, err := rate(s); err == nil {
			t.Fatal(s)
		}
	}
}

func TestSourceRates(t *testing.T) {
	now := stamp("2026-11-14T00:00:00Z")
	all, unread, err := observations(fixture(), now, nil)
	if err != nil || len(unread) != 0 || len(all) != 12 {
		t.Fatal(len(all), unread, err)
	}
	if *all["claude-opus-5-5"].CacheWrite != "8.000000" || all["gpt-5.5"].CacheWrite != nil {
		t.Fatal(all)
	}
	for _, kind := range []string{"cache_read", "cache_write"} {
		for _, v := range []any{nil, json.RawMessage("null"), json.Number("0"), json.Number("0.0000001"), json.Number("1001"), "5", json.Number("-1")} {
			body := changed(fixture(), "gpt-6.1-sol", kind, v)
			out, unread, err := observations(body, now, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := out["gpt-6.1-sol"].CacheRead
			if kind == "cache_write" {
				got = out["gpt-6.1-sol"].CacheWrite
			}
			isZero := v == json.Number("0")
			// A missing or null value is no quote; any other one was given
			// and could not be used.
			null, _ := v.(json.RawMessage)
			partial := v != nil && null == nil && !isZero
			if isZero != (got != nil) || isZero && func() bool { n, _ := rate(*got); return n != 0 }() || partial != slices.Equal(unread, []string{"gpt-6.1-sol"}) || !partial && len(unread) != 0 {
				t.Fatalf("%s %v: %v unread %v", kind, v, got, unread)
			}
		}
	}
	for _, raw := range []string{`{} {}`, `null`, `[]`, `{"openai":null}`, `{"openai":{"models":[]}}`, `{"openai":{},"openai":{}}`} {
		if _, _, err := observations([]byte(raw), now, nil); err == nil {
			t.Fatal(raw)
		}
	}
	raw := strings.Replace(string(fixture()), `"input":2`, `"input":2,"input":3`, 1)
	out, unread, err := observations([]byte(raw), now, nil)
	if err == nil && (len(unread) == 0 || len(out) == 12) {
		t.Fatal("duplicate selected rate accepted")
	}
	after, _, err := observations(fixture(), stamp("2026-12-02T00:00:00Z"), nil)
	if err != nil || len(after) != 11 {
		t.Fatal(len(after), err)
	}
}

func TestRefreshHistory(t *testing.T) {
	dir := t.TempDir()
	now := stamp("2026-11-14T01:00:00Z")
	body := fixture()
	var failure error
	m := New(dir, true, Options{Now: func() time.Time { return now }, Fetch: func(context.Context) (safehttp.Response, error) {
		return safehttp.Response{Status: 200, Body: body}, failure
	}})
	old := m.Snapshot()
	m.attempt(context.Background())
	if m.Snapshot().Info().State != "checked" || m.Snapshot().Info().CheckedAt != now.Format(time.RFC3339Nano) || len(m.saved.Models) != 0 {
		t.Fatal(m.saved)
	}
	now = now.Add(time.Hour)
	body = changed(body, "gpt-6.1-sol", "input", json.Number("3"))
	m.attempt(context.Background())
	first := m.Snapshot()
	before, _ := first.Lookup("gpt-6.1-sol", now.Add(-1).Format(time.RFC3339Nano))
	at, _ := first.Lookup("gpt-6.1-sol", now.Format(time.RFC3339Nano))
	unchanged, _ := old.Lookup("gpt-6.1-sol", now.Format(time.RFC3339Nano))
	if *before[0] != 2000000 || *at[0] != 3000000 || *unchanged[0] != 2000000 {
		t.Fatal("mutable or backdated snapshot")
	}
	now = now.Add(time.Hour)
	body = changed(body, "gpt-6.1-sol", "input", json.Number("4"))
	m.attempt(context.Background())
	if len(m.saved.Models["gpt-6.1-sol"]) != 2 {
		t.Fatal(m.saved)
	}
	now = now.Add(time.Hour)
	m.attempt(context.Background())
	if len(m.saved.Models["gpt-6.1-sol"]) != 2 {
		t.Fatal("unchanged observation appended")
	}
	checked := m.Snapshot().Info().CheckedAt
	failure = errors.New("offline")
	m.attempt(context.Background())
	if m.Snapshot().Info().State != "failed" || m.Snapshot().Info().CheckedAt != checked {
		t.Fatal(m.Snapshot().Info())
	}
	off := New(dir, false, Options{})
	r, _ := off.Snapshot().Lookup("gpt-6.1-sol", now.Format(time.RFC3339Nano))
	if off.Snapshot().Info().State != "disabled" || *r[0] != 4000000 {
		t.Fatal(off.Snapshot().Info())
	}
	failure = nil
	now = now.Add(-time.Hour)
	m.attempt(context.Background())
	if m.Snapshot().Info().State != "failed" {
		t.Fatal("non-advancing clock accepted")
	}
	path := filepath.Join(dir, "prices-fetched.json")
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0600 {
		t.Fatal(st.Mode())
	}
	b, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(`{broken`), 0600); err != nil {
		t.Fatal(err)
	}
	corrupt := New(dir, false, Options{})
	if corrupt.Snapshot().Available() || corrupt.Snapshot().Info().State != "unavailable" {
		t.Fatal("corrupt history fell back to floor")
	}
	after, _ := os.ReadFile(path)
	if string(after) != `{broken` {
		t.Fatal("corrupt cache overwritten")
	}
	os.WriteFile(path, b, 0600)
	// Refuse appends at capacity. Never evict the first observation.
	list := make([]Entry, MaxEntries)
	base := floor.Models["gpt-6.1-sol"][0]
	base.Source = Source
	start := stamp(base.From)
	for i := range list {
		list[i] = base
		list[i].From = start.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
	}
	m.saved = cache{Models: map[string][]Entry{"gpt-6.1-sol": list}, State: "checked"}
	m.current.Store(snapshot(m.saved.Models, Info{State: "checked"}))
	now = start.Add(24 * time.Hour)
	m.attempt(context.Background())
	if m.Snapshot().Info().State != "failed" || len(m.saved.Models["gpt-6.1-sol"]) != MaxEntries {
		t.Fatal("capacity evicted history")
	}
}

func TestRefreshFailuresAndStop(t *testing.T) {
	now := stamp("2026-11-14T00:00:00Z")
	body := fixture()
	dir := t.TempDir()
	m := New(dir, true, Options{Now: func() time.Time { return now }, Fetch: func(context.Context) (safehttp.Response, error) {
		return safehttp.Response{Status: 200, Body: body}, nil
	}})
	m.attempt(context.Background())
	checked := m.Snapshot().Info().CheckedAt
	now = now.Add(time.Hour)
	body = changed(body, "gpt-6.1-sol", "input", "invalid")
	m.attempt(context.Background())
	if m.Snapshot().Info().State != "partial" || m.Snapshot().Info().CheckedAt != checked {
		t.Fatal(m.Snapshot().Info())
	}
	for _, response := range []safehttp.Response{{Status: 302, Body: fixture()}, {Status: 200, Body: []byte(`{} {}`)}, {Status: 200, Body: make([]byte, 16<<20+1)}} {
		m.options.Fetch = func(context.Context) (safehttp.Response, error) { return response, nil }
		m.attempt(context.Background())
		if m.Snapshot().Info().State != "failed" {
			t.Fatal(response.Status)
		}
	}
	m.options.Fetch = func(context.Context) (safehttp.Response, error) {
		return safehttp.Response{Status: 200, Body: fixture()}, nil
	}
	m.path = filepath.Join(dir, "missing", "cache")
	m.attempt(context.Background())
	if m.Snapshot().Info().State != "failed" {
		t.Fatal("write failure published")
	}
	m.path = filepath.Join(dir, "is-dir")
	os.Mkdir(m.path, 0700)
	m.attempt(context.Background())
	if m.Snapshot().Info().State != "failed" {
		t.Fatal("rename failure published")
	}
	entered, exited := make(chan struct{}), make(chan struct{})
	m = New(t.TempDir(), true, Options{Now: func() time.Time { return now }, Fetch: func(ctx context.Context) (safehttp.Response, error) {
		close(entered)
		<-ctx.Done()
		close(exited)
		return safehttp.Response{}, ctx.Err()
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("refresh did not start")
	}
	for i := 0; i < 100; i++ {
		if _, ok := m.Snapshot().Lookup("gpt-6.1-sol", now.Format(time.RFC3339Nano)); !ok {
			t.Fatal("read awaited fetch")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("refresh did not join")
	}
	<-exited
	if _, err := os.Stat(m.path); !os.IsNotExist(err) {
		t.Fatal("cancelled fetch wrote cache", err)
	}
	// A successful fresh check does not fetch again during this run or restart.
	calls := 0
	m = New(dir, true, Options{Now: func() time.Time { return now }, Fetch: func(context.Context) (safehttp.Response, error) {
		calls++
		return safehttp.Response{}, fmt.Errorf("unexpected")
	}})
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	m.Run(ctx)
	if calls != 0 {
		t.Fatal("stopped loop fetched")
	}
}

// Duplicate saved members, including the same instant written in different
// time zones.
func TestCorruptCacheKeepsHistoryVisible(t *testing.T) {
	for _, raw := range []string{
		`{"state":"checked","models":{"gpt-6.1-sol":[]},"models":{}}`,
		`{"state":"checked","models":{"gpt-6.1-sol":[{"from":"2026-11-14T00:00:00Z","provider":"openai","source":"https://models.dev/api.json","read":"2026-11-14","basis":"observed","input":"2","output":"10"},{"from":"2026-11-14T08:00:00+08:00","provider":"openai","source":"https://models.dev/api.json","read":"2026-11-14","basis":"observed","input":"3","output":"10"}]}}`,
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "prices-fetched.json")
		os.WriteFile(path, []byte(raw), 0600)
		m := New(dir, true, Options{})
		if m.Snapshot().Available() {
			t.Fatal("ambiguous history fell back", raw)
		}
		b, _ := os.ReadFile(path)
		if string(b) != raw {
			t.Fatal("corrupt file replaced")
		}
	}
	// A missing cache kind replaces only its future interval with unknown. It
	// never inherits a known rate or turns that absence into a zero price.
	now := stamp("2026-11-14T00:00:00Z")
	body := changed(fixture(), "gpt-6.1-sol", "cache_write", nil)
	m := New(t.TempDir(), true, Options{Now: func() time.Time { return now }, Fetch: func(context.Context) (safehttp.Response, error) {
		return safehttp.Response{Status: 200, Body: body}, nil
	}})
	m.attempt(context.Background())
	before, _ := m.Snapshot().Lookup("gpt-6.1-sol", now.Add(-1).Format(time.RFC3339Nano))
	after, _ := m.Snapshot().Lookup("gpt-6.1-sol", now.Format(time.RFC3339Nano))
	if before[3] == nil || after[3] != nil {
		t.Fatal("missing cache rate was inherited or zero")
	}
}

// withModel adds one model object under provider, creating the provider.
func withModel(body []byte, provider, id string, model any) []byte {
	var root map[string]any
	d := json.NewDecoder(strings.NewReader(string(body)))
	d.UseNumber()
	d.Decode(&root)
	p, ok := root[provider].(map[string]any)
	if !ok {
		p = map[string]any{"models": map[string]any{}}
		root[provider] = p
	}
	p["models"].(map[string]any)[id] = model
	b, _ := json.Marshal(root)
	return b
}

// without removes one model object of provider.
func without(body []byte, provider, id string) []byte {
	var root map[string]any
	d := json.NewDecoder(strings.NewReader(string(body)))
	d.UseNumber()
	d.Decode(&root)
	delete(root[provider].(map[string]any)["models"].(map[string]any), id)
	b, _ := json.Marshal(root)
	return b
}

// sol62 is the shape models.dev quotes for gpt-6.2-sol on 2026-11-18: base
// rates, a 272k context tier and the legacy over-200k band.
func sol62(input string) map[string]any {
	return map[string]any{"id": "gpt-6.2-sol", "cost": map[string]any{"input": json.Number(input), "output": json.Number("10"), "cache_read": json.Number("0.1"), "cache_write": json.Number("2.5"),
		"tiers":             []any{map[string]any{"input": json.Number("4"), "output": json.Number("15"), "tier": map[string]any{"type": "context", "size": 272000}}},
		"context_over_200k": map[string]any{"input": json.Number("4"), "output": json.Number("15")}}}
}

func TestAdmitQuotedModels(t *testing.T) {
	body := withModel(fixture(), "openai", "gpt-6.2-sol", sol62("2"))
	body = withModel(body, "anthropic", "claude-new-9", map[string]any{"id": "claude-new-9", "cost": map[string]any{"input": json.Number("1"), "output": json.Number("5"), "cache_read": json.Number("0.1"), "cache_write": json.Number("1.25")}})
	body = withModel(body, "openai", "gpt-image-x", map[string]any{"id": "gpt-image-x"})
	body = withModel(body, "openai", "shared-1", map[string]any{"id": "shared-1", "cost": map[string]any{"input": json.Number("1"), "output": json.Number("1")}})
	body = withModel(body, "anthropic", "shared-1", map[string]any{"id": "shared-1", "cost": map[string]any{"input": json.Number("1"), "output": json.Number("1")}})
	body = withModel(body, "anthropic", "gpt-6.1-sol", map[string]any{"id": "gpt-6.1-sol", "cost": map[string]any{"input": json.Number("99"), "output": json.Number("99")}})
	body = withModel(body, "google-vertex", "gemini-x", map[string]any{"id": "gemini-x", "cost": map[string]any{"input": json.Number("1"), "output": json.Number("1")}})
	body = withModel(body, "openai", "gpt-alias", map[string]any{"id": "gpt-other", "cost": map[string]any{"input": json.Number("1"), "output": json.Number("1")}})
	now := stamp("2026-11-18T12:00:00Z")
	out, unread, err := observations(body, now, nil)
	if err != nil || len(unread) != 0 || len(out) != 14 {
		t.Fatal(len(out), unread, err)
	}
	sol := out["gpt-6.2-sol"]
	if sol.Basis != Admitted || sol.Provider != "openai" || *sol.Input != "2" || *sol.Output != "10" || *sol.CacheWrite != "2.5" || sol.CacheWritePolicy != nil {
		t.Fatalf("%+v", sol)
	}
	if c := out["claude-new-9"]; c.Basis != Admitted || *c.CacheWrite != "2.000000" || c.RawCost["cache_write"] != "1.25" {
		t.Fatalf("the provider recipe was not applied: %+v", c)
	}
	if out["gpt-6.1-sol"].Provider != "openai" || *out["gpt-6.1-sol"].Input != "2" || out["gpt-6.1-sol"].Basis != Observed {
		t.Fatal("another provider replaced a reviewed entry", out["gpt-6.1-sol"])
	}
	for _, id := range []string{"gpt-image-x", "shared-1", "gemini-x", "gpt-alias", "gpt-other"} {
		if _, ok := out[id]; ok {
			t.Fatal("admitted", id)
		}
	}

	dir := t.TempDir()
	m := New(dir, true, Options{Now: func() time.Time { return now }, Fetch: func(context.Context) (safehttp.Response, error) {
		return safehttp.Response{Status: 200, Body: body}, nil
	}})
	m.attempt(context.Background())
	s := m.Snapshot()
	if s.Info().State != "checked" || len(m.saved.Models) != 2 {
		t.Fatal(s.Info(), m.saved.Models)
	}
	if _, ok := s.Lookup("gpt-6.2-sol", now.Add(-time.Nanosecond).Format(time.RFC3339Nano)); ok {
		t.Fatal("admission backfilled before its observation")
	}
	r, ok := s.Lookup("gpt-6.2-sol", now.Format(time.RFC3339Nano))
	if !ok || *r[0] != 2000000 || *r[1] != 10000000 || *r[2] != 100000 || *r[3] != 2500000 {
		t.Fatal("not priced from the base band", r)
	}
	// A restart reads the admitted history back.
	if r, ok := New(dir, false, Options{}).Snapshot().Lookup("gpt-6.2-sol", now.Format(time.RFC3339Nano)); !ok || *r[0] != 2000000 {
		t.Fatal("saved admission not read back")
	}
	// Unchanged rates append nothing; a changed quote appends at its instant.
	now = now.Add(time.Hour)
	m.attempt(context.Background())
	if len(m.saved.Models["gpt-6.2-sol"]) != 1 {
		t.Fatal(m.saved.Models["gpt-6.2-sol"])
	}
	body = withModel(body, "openai", "gpt-6.2-sol", sol62("3"))
	now = now.Add(time.Hour)
	m.attempt(context.Background())
	if len(m.saved.Models["gpt-6.2-sol"]) != 2 || m.Snapshot().Info().State != "checked" {
		t.Fatal(m.saved.Models["gpt-6.2-sol"])
	}
	// A quote that left the source keeps the last rates in effect, and the
	// check is full.
	body = without(body, "openai", "gpt-6.2-sol")
	now = now.Add(time.Hour)
	m.attempt(context.Background())
	if r, ok := m.Snapshot().Lookup("gpt-6.2-sol", now.Format(time.RFC3339Nano)); m.Snapshot().Info().State != "checked" || m.Snapshot().Info().CheckedAt != now.Format(time.RFC3339Nano) || !ok || *r[0] != 3000000 {
		t.Fatal(m.Snapshot().Info(), r)
	}
}

func TestAdmittedHistoryValidation(t *testing.T) {
	admitted := Entry{From: "2026-11-18T12:00:00Z", Input: ptr("2"), Output: ptr("10"), Provider: "openai", Source: Source, Read: "2026-11-18", Basis: Admitted}
	for _, tc := range []struct {
		id   string
		edit func(*Entry)
		ok   bool
	}{
		{"gpt-6.2-sol", func(*Entry) {}, true},
		{"gpt-6.2-sol", func(e *Entry) { e.Basis = Observed }, false},
		{"gpt-6.2-sol", func(e *Entry) { e.Provider = "google-vertex" }, false},
		{"gpt-6.2-sol", func(e *Entry) { e.Source = "https://example.invalid" }, false},
		{"gpt-6.1-sol", func(e *Entry) { e.From = "2026-10-01T00:00:00Z" }, true},
		{"gpt-6.1-sol", func(e *Entry) { e.From, e.Basis = "2026-10-01T00:00:00Z", Observed }, false},
		{"gpt-6.1-sol", func(e *Entry) { e.Provider = "anthropic" }, false},
	} {
		e := admitted
		tc.edit(&e)
		err := validateCache(cache{Models: map[string][]Entry{tc.id: {e}}, State: "checked"})
		if (err == nil) != tc.ok {
			t.Fatalf("%s %+v: %v", tc.id, e, err)
		}
	}
}

// refresher is a manager over a temporary cache whose fetch returns *body at *now.
func refresher(t *testing.T, body *[]byte, now *time.Time) *Manager {
	return New(t.TempDir(), true, Options{Now: func() time.Time { return *now }, Fetch: func(context.Context) (safehttp.Response, error) {
		return safehttp.Response{Status: 200, Body: *body}, nil
	}})
}

func TestEmptyQuoteIDIsSkipped(t *testing.T) {
	for _, id := range []any{nil, ""} {
		now := stamp("2026-11-18T12:00:00Z")
		body := withModel(withModel(fixture(), "openai", "gpt-6.2-sol", sol62("2")), "openai", "", map[string]any{"id": id, "cost": map[string]any{"input": json.Number("3"), "output": json.Number("10")}})
		m := refresher(t, &body, &now)
		m.attempt(context.Background())
		r, ok := m.Snapshot().Lookup("gpt-6.2-sol", now.Format(time.RFC3339Nano))
		if m.Snapshot().Info().State != "checked" || !ok || *r[0] != 2000000 {
			t.Fatalf("id %v: %v %v", id, m.Snapshot().Info(), r)
		}
		if _, ok := m.Snapshot().Lookup("", now.Format(time.RFC3339Nano)); ok {
			t.Fatal("an empty id was priced")
		}
	}
}

func TestOnlyUsableQuotesCompete(t *testing.T) {
	for _, tc := range []struct {
		name  string
		other map[string]any
		price bool
	}{
		{"no cost", map[string]any{"id": "gpt-6.2-sol"}, true},
		{"other id", map[string]any{"id": "other-model", "cost": map[string]any{"input": json.Number("1"), "output": json.Number("1")}}, true},
		{"usable", map[string]any{"id": "gpt-6.2-sol", "cost": map[string]any{"input": json.Number("1"), "output": json.Number("1")}}, false},
	} {
		now := stamp("2026-11-18T12:00:00Z")
		body := withModel(withModel(fixture(), "openai", "gpt-6.2-sol", sol62("2")), "anthropic", "gpt-6.2-sol", tc.other)
		m := refresher(t, &body, &now)
		m.attempt(context.Background())
		r, ok := m.Snapshot().Lookup("gpt-6.2-sol", now.Format(time.RFC3339Nano))
		if m.Snapshot().Info().State != "checked" || ok != tc.price || ok && (*r[0] != 2000000 || m.saved.Models["gpt-6.2-sol"][0].Provider != "openai") {
			t.Fatalf("%s: %v %v %v", tc.name, m.Snapshot().Info(), ok, r)
		}
	}
}

func TestLostKindIsUnknown(t *testing.T) {
	now := stamp("2026-11-18T12:00:00Z")
	body := withModel(fixture(), "openai", "gpt-6.2-sol", sol62("2"))
	m := refresher(t, &body, &now)
	m.attempt(context.Background())
	if m.Snapshot().Info().State != "checked" {
		t.Fatal(m.Snapshot().Info())
	}
	noWrite := sol62("2")
	delete(noWrite["cost"].(map[string]any), "cache_write")
	body = withModel(body, "openai", "gpt-6.2-sol", noWrite)
	for range 2 {
		now = now.Add(24 * time.Hour)
		m.attempt(context.Background())
		r, ok := m.Snapshot().Lookup("gpt-6.2-sol", now.Format(time.RFC3339Nano))
		if info := m.Snapshot().Info(); info.State != "checked" || info.CheckedAt != now.Format(time.RFC3339Nano) || !ok || r[3] != nil || *r[0] != 2000000 {
			t.Fatalf("%s: %v %v", now, info, r)
		}
	}
	if r, _ := m.Snapshot().Lookup("gpt-6.2-sol", "2026-11-18T12:00:00Z"); *r[3] != 2500000 {
		t.Fatal("history changed", r)
	}
	// A restored quote has its price again.
	body = withModel(body, "openai", "gpt-6.2-sol", sol62("2"))
	now = now.Add(24 * time.Hour)
	m.attempt(context.Background())
	if r, _ := m.Snapshot().Lookup("gpt-6.2-sol", now.Format(time.RFC3339Nano)); m.Snapshot().Info().State != "checked" || r[3] == nil || *r[3] != 2500000 {
		t.Fatal(m.Snapshot().Info(), r)
	}
}

// released is sol62 with a models.dev release_date.
func released(input, day string) map[string]any {
	m := sol62(input)
	m["release_date"] = day
	return m
}

func TestReleasePreset(t *testing.T) {
	now := stamp("2026-11-18T12:00:00Z")
	body := withModel(fixture(), "openai", "gpt-6.2-sol", released("2", "2026-11-17"))
	m := refresher(t, &body, &now)
	m.attempt(context.Background())
	list := m.saved.Models["gpt-6.2-sol"]
	if m.Snapshot().Info().State != "checked" || len(list) != 2 || list[0].Basis != Preset || list[0].From != "2026-11-17T00:00:00Z" || list[1].Basis != Admitted || *list[0].Input != "2" {
		t.Fatalf("%+v", list)
	}
	s := m.Snapshot()
	if _, ok := s.Lookup("gpt-6.2-sol", "2026-11-16T23:59:59Z"); ok {
		t.Fatal("priced before the release day")
	}
	if r, ok := s.Lookup("gpt-6.2-sol", "2026-11-17T00:00:00Z"); !ok || *r[0] != 2000000 || *r[3] != 2500000 {
		t.Fatal("no release preset", r)
	}
	// A later change appends an observation; the preset keeps the first quote.
	body = withModel(body, "openai", "gpt-6.2-sol", released("3", "2026-11-17"))
	now = now.Add(24 * time.Hour)
	m.attempt(context.Background())
	if list := m.saved.Models["gpt-6.2-sol"]; len(list) != 3 || *list[0].Input != "2" {
		t.Fatalf("%+v", list)
	}
	if r, _ := New(filepath.Dir(m.path), false, Options{}).Snapshot().Lookup("gpt-6.2-sol", "2026-11-17T06:00:00Z"); r[0] == nil || *r[0] != 2000000 {
		t.Fatal("preset not read back", r)
	}

	// History saved without a preset gets one at its first observation's quote.
	now = stamp("2026-11-20T12:00:00Z")
	body = withModel(fixture(), "openai", "gpt-6.2-sol", released("3", "2026-11-17"))
	m = refresher(t, &body, &now)
	first := Entry{From: "2026-11-18T12:00:00Z", Input: ptr("2"), Output: ptr("10"), Provider: "openai", Source: Source, Read: "2026-11-18", Basis: Admitted}
	m.saved = cache{Models: map[string][]Entry{"gpt-6.2-sol": {first}}, State: "checked"}
	m.current.Store(snapshot(m.saved.Models, Info{State: "checked"}))
	m.attempt(context.Background())
	if r, ok := m.Snapshot().Lookup("gpt-6.2-sol", "2026-11-17T00:00:00Z"); !ok || *r[0] != 2000000 || len(m.saved.Models["gpt-6.2-sol"]) != 3 {
		t.Fatal("no preset at the first quote", r, m.saved.Models["gpt-6.2-sol"])
	}

	for _, day := range []any{nil, "2026-11", "17.11.2026", json.Number("20261117")} {
		now := stamp("2026-11-18T12:00:00Z")
		model := sol62("2")
		if day != nil {
			model["release_date"] = day
		}
		body := withModel(fixture(), "openai", "gpt-6.2-sol", model)
		m := refresher(t, &body, &now)
		m.attempt(context.Background())
		if list := m.saved.Models["gpt-6.2-sol"]; m.Snapshot().Info().State != "checked" || len(list) != 1 || list[0].Basis != Admitted {
			t.Fatalf("release %v: %+v", day, list)
		}
	}
}

func TestReleasePresetValidation(t *testing.T) {
	obs := Entry{From: "2026-11-18T12:00:00Z", Input: ptr("2"), Output: ptr("10"), Provider: "openai", Source: Source, Read: "2026-11-18", Basis: Admitted}
	pre := obs
	pre.From, pre.Basis = "2026-11-17T00:00:00Z", Preset
	late := pre
	late.From = "2026-11-19T00:00:00Z"
	early := pre
	early.From = "2026-11-16T00:00:00Z"
	for _, tc := range []struct {
		id   string
		list []Entry
		ok   bool
	}{
		{"gpt-6.2-sol", []Entry{obs, pre}, true},
		{"gpt-6.2-sol", []Entry{pre, early, obs}, false},
		{"gpt-6.2-sol", []Entry{obs, late}, false},
		{"gpt-6.1-sol", []Entry{pre, obs}, true},
	} {
		if err := validateCache(cache{Models: map[string][]Entry{tc.id: tc.list}, State: "checked"}); (err == nil) != tc.ok {
			t.Fatalf("%s %+v: %v", tc.id, tc.list, err)
		}
	}
}

func TestFutureReleaseIsLowerBound(t *testing.T) {
	now := stamp("2026-11-18T12:00:00Z")
	body := withModel(fixture(), "openai", "gpt-6.2-sol", released("2", "2026-11-19"))
	m := refresher(t, &body, &now)
	lookup := func(s *Snapshot, at string) *int64 {
		r, ok := s.Lookup("gpt-6.2-sol", at)
		if !ok {
			return nil
		}
		return r[0]
	}
	m.attempt(context.Background())
	if m.Snapshot().Info().State != "checked" || len(m.saved.Models["gpt-6.2-sol"]) != 1 || m.saved.Models["gpt-6.2-sol"][0].Basis != Preset {
		t.Fatal(m.Snapshot().Info(), m.saved.Models["gpt-6.2-sol"])
	}
	for _, s := range []*Snapshot{m.Snapshot(), New(filepath.Dir(m.path), false, Options{}).Snapshot()} {
		if r := lookup(s, "2026-11-18T13:00:00Z"); r != nil {
			t.Fatal("priced before the release", *r)
		}
		if r := lookup(s, "2026-11-19T00:00:00Z"); r == nil || *r != 2000000 {
			t.Fatal("no price from the release", r)
		}
	}
	// A changed quote before the release publishes nothing early.
	body = withModel(body, "openai", "gpt-6.2-sol", released("3", "2026-11-19"))
	now = stamp("2026-11-18T18:00:00Z")
	m.attempt(context.Background())
	if r := lookup(m.Snapshot(), "2026-11-18T19:00:00Z"); m.Snapshot().Info().State != "checked" || r != nil || *lookup(m.Snapshot(), "2026-11-19T06:00:00Z") != 2000000 {
		t.Fatal(m.Snapshot().Info(), r)
	}
	// The first check after the release publishes the changed quote.
	now = stamp("2026-11-19T12:00:00Z")
	m.attempt(context.Background())
	if m.Snapshot().Info().State != "checked" || *lookup(m.Snapshot(), "2026-11-19T06:00:00Z") != 2000000 || *lookup(m.Snapshot(), "2026-11-19T12:00:00Z") != 3000000 {
		t.Fatal(m.Snapshot().Info(), m.saved.Models["gpt-6.2-sol"])
	}
}

// googleRecording is models.dev's google and google-vertex entries for three
// Gemini models as fetched on 2026-11-19, merged into the reviewed fixture.
func googleRecording(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "models-dev-google-2026-11-19.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]map[string]any
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	if err := d.Decode(&rec); err != nil {
		t.Fatal(err)
	}
	body := fixture()
	for provider, p := range rec {
		for id, model := range p["models"].(map[string]any) {
			body = withModel(body, provider, id, model)
		}
	}
	return body
}

func TestGoogleReviewedWithRawRecipe(t *testing.T) {
	if _, ok := floor.Providers["google"]; !ok || floor.Providers["google"].CacheWritePolicy != nil {
		t.Fatal("google is not reviewed with the raw recipe", floor.Providers)
	}
	if _, ok := floor.Providers["google-vertex"]; ok {
		t.Fatal("google-vertex is reviewed")
	}
	body := googleRecording(t)
	vertex := map[string]any{"id": "gemini-4-neon", "cost": map[string]any{"input": json.Number("99"), "output": json.Number("99")}}
	body = withModel(body, "google-vertex", "gemini-4-neon", vertex)
	body = withModel(body, "google-vertex", "gemini-vertex-only", map[string]any{"id": "gemini-vertex-only", "cost": map[string]any{"input": json.Number("1"), "output": json.Number("1")}})
	body = withModel(body, "openai", "gpt-6.2-sol", sol62("2"))
	body = withModel(body, "google", "gpt-6.2-sol", sol62("2"))
	now := stamp("2026-11-19T12:00:00Z")
	m := refresher(t, &body, &now)
	m.attempt(context.Background())
	s := m.Snapshot()
	if s.Info().State != "checked" {
		t.Fatal("an unquoted google cache write made the check partial", s.Info())
	}
	neon := m.saved.Models["gemini-4-neon"]
	if len(neon) != 2 || neon[0].Basis != Preset || neon[0].From != "2026-11-18T00:00:00Z" || neon[1].Basis != Admitted || neon[1].Provider != "google" || neon[1].CacheWritePolicy != nil {
		t.Fatalf("%+v", neon)
	}
	if _, ok := s.Lookup("gemini-4-neon", "2026-11-17T23:59:59Z"); ok {
		t.Fatal("priced before the release day")
	}
	for _, tc := range []struct {
		id                string
		input, output, rd int64
	}{
		{"gemini-4-neon", 3000000, 15000000, 150000},
		{"gemini-3.8-flash", 750000, 3750000, 75000},
		// Base band: tiers and context_over_200k (4, 18, 0.4) are not read.
		{"gemini-3.1-pro-preview", 2000000, 12000000, 200000},
	} {
		r, ok := s.Lookup(tc.id, now.Format(time.RFC3339Nano))
		if !ok || *r[0] != tc.input || *r[1] != tc.output || r[2] == nil || *r[2] != tc.rd || r[3] != nil {
			t.Fatal(tc.id, ok, r)
		}
	}
	for _, id := range []string{"gemini-vertex-only", "gpt-6.2-sol", "gemini-pro-orchestrator-neon", "gemini-4-neon-preview"} {
		if _, ok := s.Lookup(id, now.Format(time.RFC3339Nano)); ok {
			t.Fatal("priced", id)
		}
	}
}
