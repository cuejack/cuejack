package executor

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// The prompt reply is lost and a newer revision is recorded meanwhile.
func TestLostReplyKeepsClearedSpeed(t *testing.T) {
	ctx := context.Background()
	s, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "k", Profile: "claude", Cwd: "/work", Brief: "work", Options: task.Options{Speed: "fast"}, Snapshot: &task.Snapshot{Provider: "claude", Config: json.RawMessage(`{"name":"claude","provider":"claude","speed":"fast","model":"a"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(ctx, tk.ContextID)
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
		t.Fatal(err)
	}
	ses, _ := s.Session(ctx, c.SessionID)
	first, err := s.Adjust(ctx, "orig", c.ID, task.Adjustment{Model: "b"})
	if err != nil {
		t.Fatal(err)
	}
	d := driver{store: s}
	var a task.Attempt
	lost := func(_ time.Duration, method string, params, _ any) error {
		if method != host.MethodPrompt {
			t.Fatal(method)
		}
		a.ID, a.Nonce = params.(host.PromptParams).AttemptID, params.(host.PromptParams).Nonce
		return errors.New("reply lost after the host accepted")
	}
	if _, err := d.send(ctx, ses, lost); err == nil {
		t.Fatal("expected the lost reply")
	}
	// Revision 2 is recorded before the journal is read.
	if _, err := s.Adjust(ctx, "orig", c.ID, task.Adjustment{Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	records := []host.Record{
		{Seq: 1, Type: host.RecSettingsApplied, At: at, Data: json.RawMessage(`{"applied":{"model":"a","speed":"fast"},"targets":{"model":"a","speed":"fast"}}`)},
		{Seq: 2, Type: host.RecSettingsAdjusted, At: at, Data: json.RawMessage(`{"revision":` + strconv.FormatInt(first.AdjustRevision, 10) +
			`,"attemptId":"` + a.ID + `","requested":{"model":"b"},"effective":{"model":"b","thought_level":"low","speed":"normal"},"cleared":{"speed":"normal"},"targets":{"model":"b","speed":"normal"},"unverified":["thought_level"]}`)},
		{Seq: 3, Type: host.RecPromptIntent, Turn: 1, At: at, Data: json.RawMessage(`{"taskId":"` + tk.ID + `","attemptId":"` + a.ID +
			`","nonce":"` + a.Nonce + `","text":"work","sent":"work"}`)},
	}
	replay := func(_ time.Duration, method string, params, result any) error {
		if method != host.MethodJournal {
			t.Fatal(method)
		}
		page := result.(*host.JournalPage)
		if params.(host.JournalParams).Cursor == 0 {
			for _, r := range records {
				b, _ := json.Marshal(r)
				page.Records = append(page.Records, b)
			}
			page.Next = 3
		}
		return nil
	}
	if err := d.importJournal(ctx, c.SessionID, replay); err != nil {
		t.Fatal(err)
	}
	as, err := s.Attempts(ctx, tk.ID)
	if err != nil || len(as) != 1 {
		t.Fatal(as, err)
	}
	st := as[0].Settings
	c, _ = s.Context(ctx, tk.ContextID)
	if st.Adjust.Speed != "normal" || !st.Adjust.SpeedCleared || c.Adjust.Speed != "normal" || !c.Adjust.SpeedCleared {
		t.Fatalf("turn %+v, override %+v", st, c.Adjust)
	}
}

// A restore or an adjustment follows a change by the harness, also with the
// prompt reply lost.
func TestNewerSettingsSupersedeAHarnessChange(t *testing.T) {
	for _, adjusted := range []bool{false, true} {
		name := "restore"
		if adjusted {
			name = "adjustment"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "ledger.db")))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "k", Profile: "claude", Cwd: "/work", Brief: "work", Options: task.Options{Speed: "fast"}, Snapshot: &task.Snapshot{Provider: "claude", Config: json.RawMessage(`{"name":"claude","provider":"claude","speed":"fast"}`)}})
			if err != nil {
				t.Fatal(err)
			}
			c, _ := s.Context(ctx, tk.ContextID)
			if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
				t.Fatal(err)
			}
			if err := s.SettingsInEffect(ctx, c.ID, map[string]string{"speed": "fast"}, nil, nil); err != nil {
				t.Fatal(err)
			}
			at := time.Now().UTC().Format(time.RFC3339Nano)
			records := []host.Record{
				{Seq: 1, Type: host.RecSettingsApplied, At: at, Data: json.RawMessage(`{"applied":{"speed":"fast"},"targets":{"speed":"fast"}}`)},
				{Seq: 2, Type: host.RecSettingsChanged, At: at, Data: json.RawMessage(`{"by":"harness","changed":{"speed":"normal"},"settings":{"speed":"normal"},"unverified":["speed"]}`)},
			}
			if adjusted {
				if _, err := s.Adjust(ctx, "orig", c.ID, task.Adjustment{Speed: "fast"}); err != nil {
					t.Fatal(err)
				}
				records = append(records, host.Record{Seq: 3, Type: host.RecSettingsAdjusted, At: at, Data: json.RawMessage(`{"revision":1,"requested":{"speed":"fast"},"effective":{"speed":"fast"},"targets":{"speed":"fast"}}`)})
			} else {
				records = append(records, host.Record{Seq: 3, Type: host.RecSettingsApplied, At: at, Data: json.RawMessage(`{"applied":{"speed":"fast"},"targets":{"speed":"fast"}}`)})
			}
			d := driver{store: s}
			ses, _ := s.Session(ctx, c.SessionID)
			var accepted host.PromptParams
			lost := func(_ time.Duration, method string, params, result any) error {
				if method != host.MethodPrompt {
					t.Fatal(method)
				}
				accepted = params.(host.PromptParams)
				return errors.New("prompt reply lost after host acceptance")
			}
			if _, err := d.send(ctx, ses, lost); err == nil {
				t.Fatal("expected lost reply")
			}
			data, _ := json.Marshal(map[string]string{"taskId": tk.ID, "attemptId": accepted.AttemptID, "nonce": accepted.Nonce, "text": "work", "sent": "work"})
			records = append(records, host.Record{Seq: 4, Type: host.RecPromptIntent, Turn: 1, At: at, Data: data})
			replay := func(_ time.Duration, method string, params, result any) error {
				if method != host.MethodJournal {
					t.Fatal(method)
				}
				page := result.(*host.JournalPage)
				if params.(host.JournalParams).Cursor == 0 {
					for _, r := range records {
						b, _ := json.Marshal(r)
						page.Records = append(page.Records, b)
					}
				}
				page.Next = 4
				return nil
			}
			if err := d.importJournal(ctx, c.SessionID, replay); err != nil {
				t.Fatal(err)
			}
			c, _ = s.Context(ctx, c.ID)
			attempts, err := s.Attempts(ctx, tk.ID)
			if err != nil || len(attempts) != 1 || attempts[0].Settings == nil || attempts[0].Settings.Effective["speed"] != "fast" {
				t.Fatalf("attempt settings=%+v err=%v", attempts, err)
			}
			if c.AdjustEffective["speed"] != "fast" || len(c.AdjustUnverified) != 0 {
				t.Fatalf("context now %v, unverified %v", c.AdjustEffective, c.AdjustUnverified)
			}
		})
	}
}

// The adjustment is imported from the journal before a retried prompt's
// reply, or from the reply first.
func TestImportedAdjustmentKeepsSideEffects(t *testing.T) {
	for _, importFirst := range []bool{false, true} {
		name := "reply first"
		if importFirst {
			name = "import before the retry"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "ledger.db")))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "k", Profile: "claude", Cwd: "/work", Brief: "work", Options: task.Options{Speed: "fast"}, Snapshot: &task.Snapshot{Provider: "claude", Config: json.RawMessage(`{"name":"claude","provider":"claude","speed":"fast","model":"a"}`)}})
			if err != nil {
				t.Fatal(err)
			}
			c, _ := s.Context(ctx, tk.ContextID)
			if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
				t.Fatal(err)
			}
			before := map[string]string{"model": "a", "thought_level": "high", "speed": "fast"}
			after := map[string]string{"model": "b", "thought_level": "low", "speed": "normal"}
			if err := s.SettingsInEffect(ctx, c.ID, before, nil, nil); err != nil {
				t.Fatal(err)
			}
			adj, err := s.Adjust(ctx, "orig", c.ID, task.Adjustment{Model: "b"})
			if err != nil {
				t.Fatal(err)
			}
			if adj.AdjustRevision != 1 {
				t.Fatal(adj)
			}
			ses, _ := s.Session(ctx, c.SessionID)
			d := driver{store: s}
			var first host.PromptParams
			lost := func(_ time.Duration, method string, params, result any) error {
				if method != host.MethodPrompt {
					t.Fatal(method)
				}
				first = params.(host.PromptParams)
				return errors.New("reply lost after durable settings, before prompt intent")
			}
			if _, err := d.send(ctx, ses, lost); err == nil {
				t.Fatal("expected lost reply")
			}
			at := time.Now().UTC().Format(time.RFC3339Nano)
			data, _ := json.Marshal(map[string]any{"revision": 1, "attemptId": first.AttemptID, "requested": map[string]string{"model": "b"}, "before": before, "effective": after, "targets": map[string]string{"model": "b", "speed": "normal"}, "cleared": map[string]string{"speed": "normal"}})
			records := []host.Record{{Seq: 1, Type: host.RecSettingsApplied, At: at, Data: json.RawMessage(`{"applied":{"model":"a","thought_level":"high","speed":"fast"},"targets":{"model":"a","speed":"fast"}}`)}, {Seq: 2, Type: host.RecSettingsAdjusted, At: at, Data: data}}
			journal := func(_ time.Duration, method string, params, result any) error {
				if method != host.MethodJournal {
					t.Fatal(method)
				}
				page := result.(*host.JournalPage)
				cursor := params.(host.JournalParams).Cursor
				for _, rec := range records {
					if rec.Seq > cursor {
						b, _ := json.Marshal(rec)
						page.Records = append(page.Records, b)
					}
				}
				page.Next = int64(len(records))
				return nil
			}
			if importFirst {
				if err := d.importJournal(ctx, c.SessionID, journal); err != nil {
					t.Fatal(err)
				}
			}
			retry := func(timeout time.Duration, method string, params, result any) error {
				if method == host.MethodJournal {
					return journal(timeout, method, params, result)
				}
				if method != host.MethodPrompt {
					t.Fatal(method)
				}
				p := params.(host.PromptParams)
				if p.AttemptID != first.AttemptID || p.Nonce != first.Nonce {
					t.Fatal("retry created a new attempt")
				}
				*result.(*host.TurnView) = host.TurnView{Settings: after, SettingsRevision: 1, SettingsCleared: map[string]string{"speed": "normal"}}
				intent, _ := json.Marshal(map[string]string{"taskId": tk.ID, "attemptId": p.AttemptID, "nonce": p.Nonce, "text": "work", "sent": "work"})
				records = append(records, host.Record{Seq: 3, Type: host.RecPromptIntent, Turn: 1, At: at, Data: intent})
				return nil
			}
			if _, err := d.send(ctx, ses, retry); err != nil {
				t.Fatal(err)
			}
			c, _ = s.Context(ctx, c.ID)
			if len(c.AdjustSideEffects) != 2 || c.AdjustSideEffects["speed"] != "model" || c.AdjustSideEffects["thought_level"] != "model" || c.AdjustApplied != 1 {
				t.Fatalf("side effects %v, applied %d", c.AdjustSideEffects, c.AdjustApplied)
			}
		})
	}
}

// After the adjustment the harness drops fast, and a retried prompt's reply
// reports the settings now. The reply is what a host sends on the wire.
func TestReplyNeverWritesSideEffects(t *testing.T) {
	for _, importFirst := range []bool{false, true} {
		name := "reply first"
		if importFirst {
			name = "import before the retry"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "ledger.db")))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "k", Profile: "claude", Cwd: "/work", Brief: "work", Options: task.Options{Speed: "fast"}, Snapshot: &task.Snapshot{Provider: "claude", Config: json.RawMessage(`{"name":"claude","provider":"claude","speed":"fast","model":"a"}`)}})
			if err != nil {
				t.Fatal(err)
			}
			c, _ := s.Context(ctx, tk.ContextID)
			if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
				t.Fatal(err)
			}
			before := map[string]string{"model": "a", "thought_level": "high", "speed": "fast"}
			after := map[string]string{"model": "b", "thought_level": "low", "speed": "fast"}
			if err := s.SettingsInEffect(ctx, c.ID, before, nil, nil); err != nil {
				t.Fatal(err)
			}
			adj, err := s.Adjust(ctx, "orig", c.ID, task.Adjustment{Model: "b"})
			if err != nil {
				t.Fatal(err)
			}
			if adj.AdjustRevision != 1 {
				t.Fatal(adj)
			}
			ses, _ := s.Session(ctx, c.SessionID)
			d := driver{store: s}
			var first host.PromptParams
			lost := func(_ time.Duration, method string, params, result any) error {
				if method != host.MethodPrompt {
					t.Fatal(method)
				}
				first = params.(host.PromptParams)
				return errors.New("reply lost after durable settings, before prompt intent")
			}
			if _, err := d.send(ctx, ses, lost); err == nil {
				t.Fatal("expected lost reply")
			}
			at := time.Now().UTC().Format(time.RFC3339Nano)
			data, _ := json.Marshal(map[string]any{"revision": 1, "attemptId": first.AttemptID, "requested": map[string]string{"model": "b"}, "before": before, "effective": after, "targets": map[string]string{"model": "b", "speed": "fast"}, "cleared": map[string]string{}})
			records := []host.Record{{Seq: 1, Type: host.RecSettingsApplied, At: at, Data: json.RawMessage(`{"applied":{"model":"a","thought_level":"high","speed":"fast"},"targets":{"model":"a","speed":"fast"}}`)}, {Seq: 2, Type: host.RecSettingsAdjusted, At: at, Data: data}}
			records = append(records, host.Record{Seq: 3, Type: host.RecSettingsChanged, At: at, Data: json.RawMessage(`{"by":"harness","changed":{"speed":"normal"},"settings":{"model":"b","thought_level":"low","speed":"normal"},"unverified":["speed"]}`)})
			journal := func(_ time.Duration, method string, params, result any) error {
				if method != host.MethodJournal {
					t.Fatal(method)
				}
				page := result.(*host.JournalPage)
				cursor := params.(host.JournalParams).Cursor
				for _, rec := range records {
					if rec.Seq > cursor {
						b, _ := json.Marshal(rec)
						page.Records = append(page.Records, b)
					}
				}
				page.Next = int64(len(records))
				return nil
			}
			if importFirst {
				if err := d.importJournal(ctx, c.SessionID, journal); err != nil {
					t.Fatal(err)
				}
			}
			retry := func(timeout time.Duration, method string, params, result any) error {
				if method == host.MethodJournal {
					return journal(timeout, method, params, result)
				}
				if method != host.MethodPrompt {
					t.Fatal(method)
				}
				p := params.(host.PromptParams)
				if p.AttemptID != first.AttemptID || p.Nonce != first.Nonce {
					t.Fatal("retry created a new attempt")
				}
				reply, _ := json.Marshal(map[string]any{"settings": map[string]string{"model": "b", "thought_level": "low", "speed": "normal"}, "unverified": []string{"speed"},
					"settingsBefore": before, "settingsRevision": 1}) // settingsBefore: as an older host sent it
				if err := json.Unmarshal(reply, result); err != nil {
					t.Fatal(err)
				}
				intent, _ := json.Marshal(map[string]string{"taskId": tk.ID, "attemptId": p.AttemptID, "nonce": p.Nonce, "text": "work", "sent": "work"})
				records = append(records, host.Record{Seq: 4, Type: host.RecPromptIntent, Turn: 1, At: at, Data: intent})
				return nil
			}
			if _, err := d.send(ctx, ses, retry); err != nil {
				t.Fatal(err)
			}
			c, _ = s.Context(ctx, c.ID)
			if len(c.AdjustSideEffects) != 1 || c.AdjustSideEffects["thought_level"] != "model" || c.AdjustApplied != 1 {
				t.Fatalf("side effects %v, applied %d", c.AdjustSideEffects, c.AdjustApplied)
			}
		})
	}
}

// fresh is a migrated ledger, built once per test process by task.Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

// freshPath puts a copy of a fresh ledger, with its own machine identity,
// at path and returns path.
func freshPath(t testing.TB, path string) string {
	t.Helper()
	fresh.CopyLedger(t, path)
	return path
}
