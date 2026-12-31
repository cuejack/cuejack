package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// readingsService is a service with the usage fake (codex) and a codex
// profile, so a task can end a turn with a limit.
func readingsService(t *testing.T) (*Service, *task.Store, *usageFake) {
	t.Helper()
	f := newUsageFake()
	svc, s := openUsage(t, f)
	svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{
		"codex": {Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Path: "/bin/sh"}}})
	return svc, s, f
}

func limitTask(t *testing.T, svc *Service, s *task.Store, l task.ObservedLimit) {
	t.Helper()
	tk, err := svc.Delegate(context.Background(), Agent, DelegateRequest{Originator: "me", Provider: "codex", Brief: "b " + l.Kind + l.Model,
		Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	endTurn(t, s, tk, l)
}

func TestOwnReadings(t *testing.T) {
	t.Parallel()
	svc, s, f := readingsService(t)
	ctx := context.Background()
	u := reading
	u.Windows = nil
	for i := range 10 {
		u.Windows = append(u.Windows, harness.UsageWindow{ID: fmt.Sprint(i), Label: "w", WindowMinutes: 300, UsedPercent: i, ResetsAt: "2099-01-01T00:00:00Z"})
	}
	f.answer[""] = u
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	limitTask(t, svc, s, task.ObservedLimit{Provider: "codex", Model: "gpt", Kind: task.LimitUsage, Scope: task.ScopeAccount, Name: "weekly",
		ResetsAt: future, Source: "codexErrorInfo", Detail: "You've hit your usage limit. secret words"})
	limitTask(t, svc, s, task.ObservedLimit{Provider: "codex", Account: "/w", Model: "gpt", Kind: task.LimitUsage, Scope: task.ScopeAccount,
		ResetsAt: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), Source: "codexErrorInfo"})
	limitTask(t, svc, s, task.ObservedLimit{Provider: "codex", Account: "/r", Model: "gpt", Kind: task.LimitRate, Scope: task.ScopeAccount, Source: "codexErrorInfo"})
	r, err := svc.ownReadings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Readings) != 1 || r.Readings[0].Provider != "codex" || len(r.Readings[0].Windows) != ReadingWindows || r.Readings[0].WindowsCut != 2 ||
		r.Readings[0].Plan != "pro" || r.Readings[0].ObservedAt == "" {
		t.Fatalf("readings = %+v", r.Readings)
	}
	if len(r.Reached) != 1 || r.Reached[0].ResetsAt != future || r.Reached[0].Name != "weekly" || r.Reached[0].Model != "gpt" {
		t.Fatalf("reached = %+v", r.Reached)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "codexErrorInfo") {
		t.Fatalf("the harness's text left: %s", raw)
	}
	if _, err := svc.ownReadings(ctx); err != nil {
		t.Fatal(err)
	}
	if n := f.count(""); n != 1 {
		t.Fatalf("reads = %d, want 1 within UsageFresh", n)
	}
}

func TestLinkReadings(t *testing.T) {
	t.Parallel()
	svc, _, f := readingsService(t)
	f.answer[""] = reading
	ctx := context.Background()
	if _, err := svc.LinkReadings(ctx, MachineGrant{}, "2"); !isCode(err, PermissionDenied) {
		t.Fatalf("without view: %v", err)
	}
	view := MachineGrant{Scopes: federation.Scopes{View: true}}
	for _, shape := range []string{"", "1", "3"} {
		if _, err := svc.LinkReadings(ctx, view, shape); !errors.Is(err, ErrReadingsShape) {
			t.Fatalf("shape %q: %v", shape, err)
		}
	}
	body, err := svc.LinkReadings(ctx, view, "2")
	if err != nil {
		t.Fatal(err)
	}
	r, err := readPeerReadings(body)
	if err != nil || len(r.Readings) != 1 || r.Readings[0].Windows[0].ID != "codex.primary" {
		t.Fatalf("readings = %+v, %v", r, err)
	}
}

func TestReadingsKeepGroups(t *testing.T) {
	t.Parallel()
	r := Readings{Readings: []Reading{{Provider: "antigravity", Source: "agy-usage", Arrival: harness.UsagePulled, ObservedAt: "2026-11-20T10:00:00Z", WindowsUnread: 1,
		Windows: []harness.UsageWindow{{ID: "g/five_hour", Group: "Gemini Models", Label: "5h", WindowMinutes: 300, UsedPercent: 3}, {ID: "w", Label: "week", UsedPercent: 1}}}},
		Reached: []Reached{}}
	body, err := fitReadings(r)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readPeerReadings(body)
	if err != nil || !reflect.DeepEqual(got.Readings, r.Readings) {
		t.Fatalf("readings = %+v, %v", got.Readings, err)
	}
}

func TestReadingsBound(t *testing.T) {
	t.Parallel()
	r := Readings{Readings: []Reading{}, Reached: []Reached{}}
	base := time.Now()
	for i := range ReadingAccounts {
		r.Readings = append(r.Readings, Reading{Provider: "codex", Account: fmt.Sprintf("/%02d", i) + strings.Repeat("a", 6000), Arrival: harness.UsagePulled,
			ObservedAt: base.Add(-time.Duration(i) * time.Minute).UTC().Format(time.RFC3339), Windows: []harness.UsageWindow{}})
	}
	body, err := fitReadings(r)
	if err != nil || len(body) > federation.MaxReadings {
		t.Fatalf("%d bytes, %v", len(body), err)
	}
	got, err := readPeerReadings(body)
	if err != nil || got.Cut == 0 || len(got.Readings)+got.Cut != ReadingAccounts || !strings.HasPrefix(got.Readings[0].Account, "/00") {
		t.Fatalf("cut %d of %d, %v", got.Cut, len(got.Readings), err)
	}
	r.Readings = []Reading{{Provider: "codex", Account: strings.Repeat("a", federation.MaxReadings), ObservedAt: base.UTC().Format(time.RFC3339)}}
	r.Readings = r.Readings[:0]
	r.Reached = []Reached{{Provider: strings.Repeat("p", federation.MaxReadings), SeenAt: base.UTC().Format(time.RFC3339)}}
	if _, err := fitReadings(r); !errors.Is(err, ErrReadingsTooLarge) {
		t.Fatalf("over the bound with no reading left: %v", err)
	}
}

func TestReadPeerReadingsIsStrict(t *testing.T) {
	t.Parallel()
	good := `{"readings":[{"provider":"codex","account":"","source":"s","arrival":"pulled","plan":"p","observedAt":"2026-11-14T15:27:00Z","windows":[],"windowsCut":0}],"reached":[],"cut":0}`
	doc := func(shape int, answer string) string { return fmt.Sprintf(`{"shape":%d,"answer":%s}`, shape, answer) }
	if _, err := readPeerReadings([]byte(doc(2, good))); err != nil {
		t.Fatalf("good: %v", err)
	}
	var many []string
	for range 9 {
		many = append(many, `{"id":"a","label":"b","usedPercent":1}`)
	}
	for name, raw := range map[string]string{
		"another shape":   doc(1, good),
		"two documents":   doc(2, good) + doc(2, good),
		"unknown member":  doc(2, strings.Replace(good, `"cut":0`, `"cut":0,"more":1`, 1)),
		"absent member":   doc(2, strings.Replace(good, `,"cut":0`, ``, 1)),
		"bad time":        doc(2, strings.Replace(good, `2026-11-14T15:27:00Z`, `soon`, 1)),
		"too many window": doc(2, strings.Replace(good, `"windows":[]`, `"windows":[`+strings.Join(many, ",")+`]`, 1)),
		"negative unread": doc(2, strings.Replace(good, `"windowsCut":0`, `"windowsCut":0,"windowsUnread":-1`, 1)),
		// An arrival this build does not know is no reading.
		"unknown arrival": doc(2, strings.Replace(good, `"arrival":"pulled"`, `"arrival":"guessed"`, 1)),
		"absent arrival":  doc(2, strings.Replace(good, `"arrival":"pulled",`, ``, 1)),
	} {
		if _, err := readPeerReadings([]byte(raw)); !errors.Is(err, errUsageUnreadable) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
