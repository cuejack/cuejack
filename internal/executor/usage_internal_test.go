package executor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// usageFake is a provider that reports token usage, for the import tests:
// the daemon decodes through the plugin's interface alone. Only its usage
// methods are called.
type usageFake struct{ harness.Hosted }

// fakePlugins is a registry with usageFake alone.
func fakePlugins(t *testing.T) *harness.Registry {
	t.Helper()
	r, err := harness.NewRegistry(usageFake{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

var usageFakeShapes = harness.UsageShapes{{
	ID:       "usagefake.1",
	Adapters: []string{"usagefake-acp"},
	Model:    "rows.*.model",
	Rows:     harness.UsageKinds{Input: "rows.*.in", Output: "rows.*.out"},
}}

func (usageFake) Name() string                             { return "usagefake" }
func (usageFake) UsageProjection() harness.UsageProjection { return usageFakeShapes.Projection() }
func (usageFake) UsageReports() harness.UsageDeclaration   { return usageFakeShapes.Declaration() }
func (usageFake) DecodeTurnUsage(env harness.TurnEnvelope, kept []harness.UsageValue) harness.TurnUsage {
	return usageFakeShapes.Decode(env, kept)
}

// turnEndData is a turn_end's data as a host writes it, with the usage
// part that the projection keeps of result.
func turnEndData(t *testing.T, provider, result string) json.RawMessage {
	t.Helper()
	p := usageFakeShapes.Projection()
	kept, dropped, _ := p.Keep(json.RawMessage(result), 256)
	seen := host.UsageKept
	if len(kept) == 0 {
		seen = host.UsageNone
	}
	b, err := json.Marshal(map[string]any{"stopReason": "end_turn", "usage": map[string]any{
		"seen": seen, "dropped": dropped, "provider": provider, "account": "/home/a", "adapter": "usagefake-acp", "adapterVersion": "1.0.0",
		"projection": p.ID, "modelUnknown": true, "values": kept}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type usageLedger struct {
	t   *testing.T
	ctx context.Context
	s   *task.Store
	n   int
}

// turn delegates a task, sends its attempt and returns the session with
// the two records of one ended turn: the prompt intent and the turn end.
func (l *usageLedger) turn(end json.RawMessage, more ...host.Record) (task.Session, task.Task, string, []host.Record) {
	l.t.Helper()
	l.n++
	tk, _, err := l.s.Delegate(l.ctx, task.Delegate{Originator: "orig", Key: string(rune('a' + l.n)), Profile: "fake", Cwd: "/work", Brief: "work",
		Snapshot: &task.Snapshot{Config: json.RawMessage(`{"name":"fake"}`)}})
	if err != nil {
		l.t.Fatal(err)
	}
	c, _ := l.s.Context(l.ctx, tk.ContextID)
	if _, err := l.s.SetIncarnation(l.ctx, c.SessionID, "inc"); err != nil {
		l.t.Fatal(err)
	}
	ses, _ := l.s.Session(l.ctx, c.SessionID)
	d := driver{store: l.s}
	var attempt, nonce string
	lost := func(_ time.Duration, _ string, params, _ any) error {
		attempt, nonce = params.(host.PromptParams).AttemptID, params.(host.PromptParams).Nonce
		return errors.New("reply lost")
	}
	if _, err := d.send(l.ctx, ses, lost); err == nil || attempt == "" {
		l.t.Fatal("the attempt was not sent")
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	intent, _ := json.Marshal(map[string]string{"taskId": tk.ID, "attemptId": attempt, "nonce": nonce, "text": "work", "sent": "work"})
	records := []host.Record{{Seq: 1, At: at, Type: host.RecPromptIntent, Turn: 1, Data: intent}, {Seq: 2, At: at, Type: host.RecTurnEnd, Turn: 1, Data: end}}
	for i, r := range more {
		r.Seq, r.At = int64(3+i), at
		records = append(records, r)
	}
	return ses, tk, attempt, records
}

func (l *usageLedger) usage(tk task.Task, attempt string) task.TurnUsage {
	l.t.Helper()
	got, err := l.s.AttemptUsage(l.ctx, tk.ID)
	if err != nil || len(got[attempt]) != 1 {
		l.t.Fatalf("attempt usage = %+v, %v", got, err)
	}
	return got[attempt][0]
}

func writeJournal(t *testing.T, root, session string, records []host.Record) string {
	t.Helper()
	dir, _ := host.Dir(root, session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var b []byte
	for _, r := range records {
		line, _ := json.Marshal(r)
		b = append(append(b, line...), '\n')
	}
	if err := os.WriteFile(filepath.Join(dir, host.JournalFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

const fakeResult = `{"note":"PRIVATE","rows":[{"model":"model-a","in":10,"out":"many"},{"model":"model-b","in":0,"out":7}]}`

func TestUsageImportBothPaths(t *testing.T) {
	plugins := fakePlugins(t)
	ctx, root := context.Background(), t.TempDir()
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l := &usageLedger{t: t, ctx: ctx, s: s}
	check := func(path string, u task.TurnUsage) {
		t.Helper()
		if u.State != task.UsageReported || u.Provider != "usagefake" || u.Account != "/home/a" || u.Adapter != "usagefake-acp" || u.AdapterVersion != "1.0.0" ||
			u.Projection != "usagefake.1" || u.Decoder != "usagefake.1" || u.Source != harness.SourceModelUsage || len(u.Models) != 2 {
			t.Fatalf("%s: usage = %+v", path, u)
		}
		a, b := u.Models[0], u.Models[1]
		if a.Model != "model-a" || *a.Input.Tokens != 10 || a.Output.State != harness.TokensUnreadable || a.Output.Tokens != nil || a.CacheRead.State != harness.TokensNotGiven {
			t.Fatalf("%s: model-a = %+v", path, a)
		}
		if b.Model != "model-b" || *b.Input.Tokens != 0 || *b.Output.Tokens != 7 {
			t.Fatalf("%s: model-b = %+v", path, b)
		}
	}
	end := turnEndData(t, "usagefake", fakeResult)

	ses, tk, attempt, records := l.turn(end)
	calls := 0
	link := func(_ time.Duration, method string, params, result any) error {
		if method != host.MethodJournal {
			t.Fatal(method)
		}
		calls++
		page := result.(*host.JournalPage)
		if params.(host.JournalParams).Cursor == 0 {
			for _, r := range records {
				b, _ := json.Marshal(r)
				page.Records = append(page.Records, b)
			}
			page.Next = int64(len(records))
		}
		return nil
	}
	d := driver{store: s, opt: Options{Plugins: plugins}}
	if err := d.importJournal(ctx, ses.ID, link); err != nil {
		t.Fatal(err)
	}
	check("link", l.usage(tk, attempt))
	// The journal read again from the start (a replay): nothing is added.
	if err := d.importJournal(ctx, ses.ID, link); err != nil {
		t.Fatal(err)
	}
	check("link, read again", l.usage(tk, attempt))

	ses, tk, attempt, records = l.turn(end)
	dir := writeJournal(t, root, ses.ID, records)
	for i := 0; i < 2; i++ { // the second read finds the cursor at the end
		if err := importFileErr(ctx, plugins, s, ses.ID, dir); err != nil {
			t.Fatal(err)
		}
		check("file", l.usage(tk, attempt))
	}
}

func TestUsageStates(t *testing.T) {
	plugins := fakePlugins(t)
	end := func(usage string) host.Record {
		data := `{"stopReason":"end_turn"}`
		if usage != "" {
			data = `{"stopReason":"end_turn","usage":` + usage + `}`
		}
		return host.Record{Seq: 1, Type: host.RecTurnEnd, Turn: 1, Data: json.RawMessage(data)}
	}
	kept := `"adapter":"usagefake-acp","values":[{"p":"rows.*.model","i":[0],"s":"m"},{"p":"rows.*.in","i":[0],"n":5}]`
	for name, c := range map[string]struct{ usage, state, reason, decoder string }{
		"an older host":                 {"", "", "", ""},
		"no projection":                 {`{"seen":"none","adapter":"some-acp"}`, task.UsageNotCaptured, "", ""},
		"nothing in the answer":         {`{"seen":"none","provider":"usagefake","projection":"usagefake.1"}`, task.UsageAbsent, "", ""},
		"cut":                           {`{"seen":"cut","provider":"usagefake","projection":"usagefake.1"}`, task.UsageCut, "", ""},
		"kept":                          {`{"seen":"kept","provider":"usagefake","projection":"usagefake.1",` + kept + `}`, task.UsageReported, "", "usagefake.1"},
		"a projection no decoder knows": {`{"seen":"kept","provider":"usagefake","projection":"usagefake.0",` + kept + `}`, task.UsageUnreadable, harness.ReasonUnknownProjection, ""},
		"another adapter":               {`{"seen":"kept","provider":"usagefake","projection":"usagefake.1","adapter":"other-acp","values":[{"p":"rows.*.model","i":[0],"s":"m"},{"p":"rows.*.in","i":[0],"n":5}]}`, task.UsageUnreadable, harness.ReasonAdapterMismatch, ""},
		"no adapter name":               {`{"seen":"kept","provider":"usagefake","projection":"usagefake.1","values":[{"p":"rows.*.in","i":[0],"n":5}]}`, task.UsageUnreadable, harness.ReasonAdapterMismatch, ""},
		// A provider without a projector is read by the ACP standard
		// reader, which knows only its own projection.
		"a provider without a projector":         {`{"seen":"kept","provider":"other","projection":"other.1",` + kept + `}`, task.UsageUnreadable, harness.ReasonUnknownProjection, ""},
		"the standard projection, scope unknown": {`{"seen":"kept","provider":"","projection":"acp-usage.1","adapter":"any-acp","model":"m","values":[{"p":"usage.inputTokens","n":5},{"p":"usage.outputTokens","n":1},{"p":"usage.cachedReadTokens","n":0},{"p":"usage.cachedWriteTokens","n":0},{"p":"usage.totalTokens","n":6}]}`, task.UsageUnreadable, harness.ReasonScopeUnknown, "acp-usage.1"},
		"no usable kind":                         {`{"seen":"kept","provider":"usagefake","projection":"usagefake.1","adapter":"usagefake-acp","values":[{"p":"rows.*.model","i":[0],"s":"m"}]}`, task.UsageUnreadable, harness.ReasonNoNumber, "usagefake.1"},
		"an unknown seen":                        {`{"seen":"later","provider":"usagefake","projection":"usagefake.1"}`, task.UsageUnreadable, harness.ReasonInvalidRow, ""},
	} {
		o, ok, err := observe(plugins, end(c.usage))
		if err != nil || !ok || o.Kind != task.ObsTurnEnd {
			t.Fatalf("%s: %v %v %+v", name, ok, err, o)
		}
		if c.state == "" {
			if o.Usage != nil { // the ledger writes not_captured for it
				t.Fatalf("%s: usage = %+v", name, o.Usage)
			}
			continue
		}
		if o.Usage == nil || o.Usage.State != c.state || o.Usage.Reason != c.reason || o.Usage.Decoder != c.decoder || (c.state != task.UsageReported) != (len(o.Usage.Models) == 0) {
			t.Fatalf("%s: usage = %+v, want state %s, reason %q", name, o.Usage, c.state, c.reason)
		}
	}
}

// Projection, decoder and ledger together. A model row's name is missing,
// empty, of another type or over the string slot's bound; a valid name beside
// it is the control.
func TestUsageUnnamedModelImports(t *testing.T) {
	plugins := fakePlugins(t)
	ctx, root := context.Background(), t.TempDir()
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l := &usageLedger{t: t, ctx: ctx, s: s}
	long, _ := json.Marshal(strings.Repeat("m", harness.MaxUsageString+1))
	for name, model := range map[string]string{"missing": "", "empty": `"model":"",`, "wrong type": `"model":7,`, "over limit": `"model":` + string(long) + `,`} {
		result := `{"rows":[{` + model + `"in":10,"out":20},{"model":"named","in":1,"out":2}]}`
		ses, tk, attempt, records := l.turn(turnEndData(t, "usagefake", result),
			host.Record{Type: host.RecClosed}, host.Record{Type: host.RecSessionDeleted, Data: json.RawMessage(`{"sessionId":"h-1"}`)})
		dir := writeJournal(t, root, ses.ID, records)
		if done, err := retireHost(ctx, plugins, s, root, ses.ID); !done || err != nil {
			t.Fatalf("%s: retire = %v %v", name, done, err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("%s: the directory is still there: %v", name, err)
		}
		if got, _ := s.Session(ctx, ses.ID); got.JournalCursor != int64(len(records)) || !got.Retired {
			t.Fatalf("%s: session = %+v", name, got)
		}
		u := l.usage(tk, attempt)
		if u.State != task.UsageReported || u.Reason != "" || len(u.Models) != 2 {
			t.Fatalf("%s: usage = %+v", name, u)
		}
		unnamed, named := u.Models[0], u.Models[1] // ordered by model: "" first
		if unnamed.Model != "" || unnamed.ModelFrom != harness.ModelFromUnknown || unnamed.Use != harness.UseTurn || *unnamed.Input.Tokens != 10 || *unnamed.Output.Tokens != 20 {
			t.Fatalf("%s: the unnamed row = %+v", name, unnamed)
		}
		if named.Model != "named" || named.ModelFrom != harness.ModelFromAdapter || *named.Input.Tokens != 1 {
			t.Fatalf("%s: the named row = %+v", name, named)
		}
	}
	// Two rows without a name are the same row twice: the turn is
	// unreadable with the reason, and the import still goes on.
	ses, tk, attempt, records := l.turn(turnEndData(t, "usagefake", `{"rows":[{"in":10},{"in":20}]}`), host.Record{Type: host.RecClosed})
	dir := writeJournal(t, root, ses.ID, records)
	if err := importFileErr(ctx, plugins, s, ses.ID, dir); err != nil {
		t.Fatal(err)
	}
	if u := l.usage(tk, attempt); u.State != task.UsageUnreadable || u.Reason != harness.ReasonRepeatedRow || len(u.Models) != 0 {
		t.Fatalf("two unnamed rows: %+v", u)
	}
}

func TestUsageSurvivesDelete(t *testing.T) {
	plugins := fakePlugins(t)
	ctx, root := context.Background(), t.TempDir()
	s, err := task.Open(freshPath(t, filepath.Join(root, "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l := &usageLedger{t: t, ctx: ctx, s: s}
	ses, tk, attempt, records := l.turn(turnEndData(t, "usagefake", fakeResult),
		host.Record{Type: host.RecClosed}, host.Record{Type: host.RecSessionDeleted, Data: json.RawMessage(`{"sessionId":"h-1"}`)})
	dir := writeJournal(t, root, ses.ID, records)
	if done, err := retireHost(ctx, plugins, s, root, ses.ID); !done || err != nil {
		t.Fatalf("retire = %v %v", done, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the deleted session's directory is still there: %v", err)
	}
	if got, _ := s.Session(ctx, ses.ID); got.Cleanup != task.CleanupDeleted || !got.Retired {
		t.Fatalf("session = %+v", got)
	}
	u := l.usage(tk, attempt)
	if u.State != task.UsageReported || len(u.Models) != 2 || *u.Models[1].Output.Tokens != 7 {
		t.Fatalf("usage after the delete = %+v", u)
	}
}

// A turn end that carries a tier, imported late from an older session after
// a live clear.
func TestOldTierCannotUndoClear(t *testing.T) {
	var got []string
	d := &driver{opt: Options{Tier: func(p, a, tier string) { got = append(got, tier) }}, tiers: map[string]tierSeen{}}
	d.launchedTiers("s1", "inc-1")
	d.tierNotice("s1", host.Hello{Incarnation: "inc-1", Generation: 1, Tier: &host.TierNotice{Provider: "claude", Tier: "", Seq: 1}})
	old, _ := json.Marshal(host.Record{Seq: 7, Type: host.RecTurnEnd, Turn: 1,
		Data: json.RawMessage(`{"stopReason":"end_turn","tier":"max","tierAt":"2026-10-09T10:00:00Z","provider":"claude","account":""}`)})
	_, usage, _, err := readPage(plugins, []json.RawMessage{old})
	if err != nil {
		t.Fatal(err)
	}
	if len(usage) != 0 || !slices.Equal(got, []string{""}) {
		t.Fatalf("usage = %+v, tiers = %q", usage, got)
	}
}

// A relaunch (a new generation) counts again from 0.
func TestTierFromLiveNotices(t *testing.T) {
	var got []string
	d := &driver{opt: Options{Tier: func(p, a, tier string) { got = append(got, p+" "+a+" "+tier) }}, tiers: map[string]tierSeen{}}
	hello := func(session, inc string, gen int, tier string, seq int64) {
		h := host.Hello{Incarnation: inc, Generation: gen}
		if seq > 0 {
			h.Tier = &host.TierNotice{Provider: "claude", Account: "/u", Tier: tier, Seq: seq}
		}
		d.tierNotice(session, h)
	}
	want := func(step string, w ...string) {
		t.Helper()
		if w == nil {
			w = []string{}
		}
		if got == nil {
			got = []string{}
		}
		if !slices.Equal(got, w) {
			t.Fatalf("%s: tiers = %q, want %q", step, got, w)
		}
	}
	d.launchedTiers("a", "inc-a")
	hello("a", "inc-a", 1, "", 0)
	want("before a notice")
	hello("a", "inc-a", 1, "max", 1)
	want("first notice", "claude /u max")
	hello("a", "inc-a", 1, "max", 1)
	want("a repeat", "claude /u max")
	// A host from before this daemon: its notices so far are history.
	hello("b", "inc-b", 4, "", 3)
	want("found after a restart", "claude /u max")
	hello("b", "inc-b", 4, "", 4)
	want("its next notice", "claude /u max", "claude /u ")
	// Its first hello already had a notice of this daemon's launch.
	d.launchedTiers("a", "inc-a")
	hello("a", "inc-a", 2, "pro", 1)
	want("relaunched", "claude /u max", "claude /u ", "claude /u pro")
	// A new generation this daemon did not start: looked at only.
	hello("a", "inc-a", 3, "max", 2)
	want("another process", "claude /u max", "claude /u ", "claude /u pro")
}
