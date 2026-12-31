package task

import (
	"errors"
	"testing"
)

func TestSharedImportKeepsAFailedPageApart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	type sess struct {
		task Task
		id   string
		a    *Attempt
		from int64
	}
	ss := make([]sess, 4)
	for i := range ss {
		tk := f.delegate("k"+string(rune('a'+i)), "work")
		id := f.session(tk)
		a := f.start(id)
		s, err := f.s.Session(f.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		ss[i] = sess{tk, id, a, s.JournalCursor}
	}
	line := func(s sess, text string) Observation {
		return Observation{Kind: ObsActivity, AttemptID: s.a.ID, Line: text}
	}
	pages := []SessionPage{
		{SessionID: ss[0].id, From: ss[0].from, Next: ss[0].from + 2, Obs: []Observation{line(ss[0], "a1"), line(ss[0], "a2")}},
		// A stale cursor.
		{SessionID: ss[1].id, From: ss[1].from + 7, Next: ss[1].from + 9, Obs: []Observation{line(ss[1], "b1")}},
		// A record the ledger refuses, after a line that it took.
		{SessionID: ss[2].id, From: ss[2].from, Next: ss[2].from + 2, Obs: []Observation{line(ss[2], "c1"), {Kind: ObsName}}},
		{SessionID: ss[3].id, From: ss[3].from, Next: ss[3].from + 1, Obs: []Observation{line(ss[3], "d1")}},
	}
	wake := make([]<-chan struct{}, len(ss))
	for i, s := range ss {
		ch, stop := f.s.Wake(s.task.ContextID)
		defer stop()
		wake[i] = ch
	}
	errs, err := f.s.ImportShared(f.ctx, pages)
	if err != nil {
		t.Fatal(err)
	}
	if errs[0] != nil || !errors.Is(errs[1], ErrConflict) || !errors.Is(errs[2], ErrInvalid) || errs[3] != nil {
		t.Fatalf("errors = %v", errs)
	}
	want := [][]string{{"a1", "a2"}, nil, nil, {"d1"}}
	for i, s := range ss {
		got, err := f.s.Session(f.ctx, s.id)
		if err != nil {
			t.Fatal(err)
		}
		cursor := s.from
		if errs[i] == nil {
			cursor = pages[i].Next
		}
		if got.JournalCursor != cursor {
			t.Errorf("session %d: cursor %d, want %d", i, got.JournalCursor, cursor)
		}
		lines, _ := f.s.ActivityAfter(f.ctx, Scope{TaskID: s.task.ID}, 0, 50)
		var texts []string
		for _, l := range lines {
			if l.Text[0] >= 'a' && l.Text[0] <= 'd' && len(l.Text) == 2 {
				texts = append(texts, l.Text)
			}
		}
		if len(texts) != len(want[i]) || (len(texts) > 0 && texts[0] != want[i][0]) {
			t.Errorf("session %d: lines %v, want %v", i, texts, want[i])
		}
		// Only a page that landed wakes its context.
		if woke := len(wake[i]) > 0; woke != (errs[i] == nil) {
			t.Errorf("session %d: woke = %v with error %v", i, woke, errs[i])
		}
	}
	// A repeat of the same pages moves nothing: every cursor fence refuses.
	errs, err = f.s.ImportShared(f.ctx, pages)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range errs {
		if i != 2 && !errors.Is(e, ErrConflict) {
			t.Errorf("repeat, session %d: %v", i, e)
		}
	}
	// The refused page fails the same way alone, as its session's own
	// import reports it.
	if err := f.s.Import(f.ctx, ss[2].id, pages[2].From, pages[2].Next, pages[2].Obs); !errors.Is(err, ErrInvalid) {
		t.Fatalf("the refused page alone: %v", err)
	}
}
