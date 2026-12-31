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
)

// The host accepted the prompt but its reply was lost, and a newer revision
// was recorded meanwhile.
func TestLostPromptReplyKeepsTurnSettings(t *testing.T) {
	ctx := context.Background()
	s, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "k", Profile: "fake", Cwd: "/work", Brief: "work"})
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
		{Seq: 1, Type: host.RecSettingsApplied, At: at, Data: json.RawMessage(`{"applied":{"model":"a"},"targets":{"model":"a"}}`)},
		{Seq: 2, Type: host.RecSettingsAdjusted, At: at, Data: json.RawMessage(`{"revision":` + strconv.FormatInt(first.AdjustRevision, 10) +
			`,"attemptId":"` + a.ID + `","requested":{"model":"b"},"effective":{"model":"b","thought_level":"low"},"unverified":["thought_level"]}`)},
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
	if as[0].Phase != task.PhaseRunning || st == nil || st.Effective["model"] != "b" || st.Effective["thought_level"] != "low" ||
		len(st.Unverified) != 1 || st.Adjust != (task.Adjustment{Model: "b", By: task.AdjustBy{Model: task.AdjustByRequest}}) {
		t.Fatalf("attempt = %s %+v", as[0].Phase, st)
	}
}

// A turn keeps the display name its session gave the model then (an alias
// such as "opus" named "Opus 5.5"): a later report without options keeps
// it while the model is unchanged; a grouped option is read too.
func TestTurnKeepsTheModelNameOfItsTime(t *testing.T) {
	ctx := context.Background()
	s, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "ledger.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tk, _, err := s.Delegate(ctx, task.Delegate{Originator: "orig", Key: "k", Profile: "fake", Cwd: "/work", Brief: "work"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(ctx, tk.ContextID)
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc"); err != nil {
		t.Fatal(err)
	}
	ses, _ := s.Session(ctx, c.SessionID)
	d := driver{store: s}
	var a task.Attempt
	accept := func(_ time.Duration, method string, params, _ any) error {
		if method == host.MethodPrompt {
			a.ID, a.Nonce = params.(host.PromptParams).AttemptID, params.(host.PromptParams).Nonce
		}
		return nil // the journal is empty until replay
	}
	if _, err := d.send(ctx, ses, accept); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	options := `[{"id":"model","name":"Model","category":"model","type":"select","currentValue":"opus","options":[` +
		`{"group":"Current","name":"Current","options":[{"value":"default","name":"Default (recommended)"},{"value":"opus","name":"Opus 5.5"}]}]}]`
	records := []host.Record{
		{Seq: 1, Type: host.RecSettingsApplied, At: at, Data: json.RawMessage(`{"applied":{"model":"opus"},"targets":{"model":"opus"},"configOptions":` + options + `}`)},
		{Seq: 2, Type: host.RecSettingsChanged, At: at, Data: json.RawMessage(`{"changed":{"speed":"normal"},"settings":{"model":"opus","speed":"normal"}}`)},
		{Seq: 3, Type: host.RecPromptIntent, Turn: 1, At: at, Data: json.RawMessage(`{"taskId":"` + tk.ID + `","attemptId":"` + a.ID +
			`","nonce":"` + a.Nonce + `","text":"work","sent":"work"}`)},
	}
	replay := func(_ time.Duration, method string, params, result any) error {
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
	if st := as[0].Settings; st == nil || st.Effective["model"] != "opus" || st.ModelName != "Opus 5.5" {
		t.Fatalf("attempt settings = %+v", st)
	}
	if got := modelName(json.RawMessage(options), map[string]string{"model": "sonnet"}); got != "" {
		t.Fatalf("an unlisted model is named %q", got)
	}
}
