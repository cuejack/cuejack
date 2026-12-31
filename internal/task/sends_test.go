package task

import (
	"strings"
	"testing"
)

// To the originator and to a sibling alike; a repeat, a refused send and a
// send id seen again.
func TestSendsListedUnderTheSendingTask(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	lead := f.peer("lead")
	mine := func(d *Delegate) { d.Originator = "claude:lead" }
	a := f.delegate("a", "work a", mine)
	b := f.delegate("b", "work b", mine)
	hb := f.executor(b.ContextID)
	ses := f.session(a)
	att, err := f.s.NextAttempt(f.ctx, ses, compose)
	if err != nil || att == nil {
		t.Fatal(att, err)
	}
	f.observe(ses, Observation{Kind: ObsPrompt, AttemptID: att.ID, Turn: 1})
	send := func(id, to, text string) {
		f.observe(ses, Observation{Kind: ObsSend, AttemptID: att.ID, Send: &ObservedSend{SendID: id, To: to, Text: text, At: "2026-10-26T10:00:00Z"}})
	}
	send("s1", lead, "first finding")
	send("s2", hb, "to the sibling")
	send("s1", lead, "first finding")           // the same send id
	send("s3", lead, "first finding")           // a model's retry within the window
	send("s4", "nobody-000000", "not a target") // refused
	list, counts, err := f.s.Sends(f.ctx, []string{a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	got := list[a.ID]
	if counts[a.ID] != 2 || len(got) != 2 || len(list[b.ID]) != 0 {
		t.Fatalf("sends = %+v %v", list, counts)
	}
	if v := got[0]; v.AttemptID != att.ID || v.To != lead || v.Sibling || v.Text != "first finding" || v.State != "queued" || v.At == "" ||
		!strings.HasPrefix(v.MessageID, "msg_") {
		t.Fatalf("originator send = %+v", v)
	}
	if v := got[1]; v.AttemptID != att.ID || v.To != hb || !v.Sibling || v.Text != "to the sibling" || v.State != "queued" {
		t.Fatalf("sibling send = %+v", v)
	}
	if m, _ := f.s.Messages(f.ctx, b.ID); len(m) != 1 || m[0].ID != got[1].MessageID {
		t.Fatalf("sibling message = %+v", m)
	}
	// The task ends; its sends stay. Then the list keeps the newest.
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "claude:lead", TaskID: a.ID, Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	if list, _, _ = f.s.Sends(f.ctx, []string{a.ID}); len(list[a.ID]) != 2 {
		t.Fatalf("after the end = %+v", list)
	}
	c := f.delegate("c", "work c", mine)
	ses = f.session(c)
	att, err = f.s.NextAttempt(f.ctx, ses, compose)
	if err != nil || att == nil {
		t.Fatal(att, err)
	}
	f.observe(ses, Observation{Kind: ObsPrompt, AttemptID: att.ID, Turn: 1})
	for i := range SendsShown + 2 {
		id := "m" + string(rune('a'+i))
		f.observe(ses, Observation{Kind: ObsSend, AttemptID: att.ID, Send: &ObservedSend{SendID: id, To: lead, Text: "finding " + id}})
	}
	list, counts, err = f.s.Sends(f.ctx, []string{c.ID})
	if err != nil || counts[c.ID] != SendsShown+2 || len(list[c.ID]) != SendsShown || list[c.ID][0].Text != "finding mc" ||
		list[c.ID][SendsShown-1].Text != "finding m"+string(rune('a'+SendsShown+1)) {
		t.Fatalf("bounded = %d of %d %v", len(list[c.ID]), counts[c.ID], err)
	}
}
