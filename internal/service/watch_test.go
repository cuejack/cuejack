package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// session feeds one task's executor session through journal imports, as the
// executor driver would.
type session struct {
	t      *testing.T
	s      *task.Store
	id     string
	cursor int64
	turn   int
	att    string
}

func started(t *testing.T, s *task.Store, tk Task) *session {
	t.Helper()
	ctx := context.Background()
	c, err := s.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc_test"); err != nil {
		t.Fatal(err)
	}
	ses := &session{t: t, s: s, id: c.SessionID}
	ses.next()
	return ses
}

// next starts the session's next turn.
func (ses *session) next() {
	ses.t.Helper()
	a, err := ses.s.NextAttempt(context.Background(), ses.id, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		ses.t.Fatal("attempt", err)
	}
	ses.turn++
	ses.att = a.ID
	ses.add(task.Observation{Kind: task.ObsPrompt, AttemptID: a.ID, Line: "turn started"})
}

func (ses *session) add(obs ...task.Observation) {
	ses.t.Helper()
	for i := range obs {
		obs[i].Turn = ses.turn
		obs[i].At = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if err := ses.s.Import(context.Background(), ses.id, ses.cursor, ses.cursor+int64(len(obs)), obs); err != nil {
		ses.t.Fatal(err)
	}
	ses.cursor += int64(len(obs))
}

func (ses *session) lines(prefix string, n int) {
	ses.t.Helper()
	obs := make([]task.Observation, n)
	for i := range obs {
		obs[i] = task.Observation{Kind: task.ObsActivity, Line: fmt.Sprintf("%s %d", prefix, i)}
	}
	ses.add(obs...)
}

func texts(lines []WatchLine) []string {
	out := []string{}
	for _, l := range lines {
		out = append(out, l.Text)
	}
	return out
}

// Joining shows the current snapshot (statuses and the latest lines) and
// replays nothing; each later read returns only what happened after its
// cursor, waiting for it, and status changes arrive with the lines.
func TestWatchSnapshotAndDeltas(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	ses.lines("before", 30)
	w := WatchRequest{Originator: "o", TaskID: tk.ID}
	page, err := svc.Watch(ctx, Agent, w)
	if err != nil || page.Snapshot == nil || len(page.Snapshot.Lines) != watchTail || page.Snapshot.Lines[watchTail-1].Text != "before 29" ||
		len(page.Snapshot.Tasks) != 1 || page.Snapshot.Tasks[0].State != task.Working || len(page.Lines) != 0 {
		t.Fatalf("snapshot = %+v %v", page, err)
	}
	// Nothing new: an empty page after the wait, with the same cursor.
	w.Cursor = page.Cursor
	empty, err := svc.Watch(ctx, Agent, w)
	if err != nil || len(empty.Lines) != 0 || empty.Tasks != nil || empty.Cursor != page.Cursor {
		t.Fatalf("idle read = %+v %v", empty, err)
	}
	// A waiting read returns as soon as a line lands.
	landed := make(chan struct{})
	go func() {
		defer close(landed)
		time.Sleep(300 * time.Millisecond)
		ses.lines("after", 1)
	}()
	w.Wait = 10 * time.Second
	began := time.Now()
	page, err = svc.Watch(ctx, Agent, w)
	// The writer updates ses.cursor after the row lands; wait for it before
	// the next ses.add reads the cursor.
	<-landed
	if err != nil || fmt.Sprint(texts(page.Lines)) != "[after 0]" || page.Tasks != nil || time.Since(began) > 5*time.Second {
		t.Fatalf("delta = %+v %v after %s", page, err, time.Since(began))
	}
	// The turn ends: its lines and the new status arrive together.
	w.Cursor = page.Cursor
	ses.add(task.Observation{Kind: task.ObsTurnEnd, Line: "turn ended: end_turn"}, task.Observation{Kind: task.ObsIdle, AttemptID: ses.att, Line: "idle"})
	page, err = svc.Watch(ctx, Agent, w)
	if err != nil || fmt.Sprint(texts(page.Lines)) != "[turn ended: end_turn idle]" || len(page.Tasks) != 1 ||
		page.Tasks[0].State != task.InputRequired || page.Tasks[0].Reason != task.ReasonNoReport {
		t.Fatalf("status delta = %+v %v", page, err)
	}
	// A late joiner starts from now: its snapshot is current, and its first
	// delta holds only what happened after it joined.
	late, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID})
	if err != nil || late.Snapshot == nil || late.Snapshot.Tasks[0].Reason != task.ReasonNoReport {
		t.Fatalf("late joiner = %+v %v", late, err)
	}
	ses.lines("new", 2)
	page, err = svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID, Cursor: late.Cursor})
	if err != nil || fmt.Sprint(texts(page.Lines)) != "[new 0 new 1]" {
		t.Fatalf("late joiner's first delta = %+v %v", page, err)
	}
}

// A backlog larger than one page is dropped: the read returns a fresh
// snapshot, how many lines were skipped, and a cursor at the head.
func TestWatchOverflow(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	page, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	ses.lines("burst", 25)
	page, err = svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID, Limit: 10, Cursor: page.Cursor})
	if err != nil || !page.Reset || page.Dropped != 25 || page.Snapshot == nil || len(page.Lines) != 0 ||
		page.Snapshot.Lines[len(page.Snapshot.Lines)-1].Text != "burst 24" {
		t.Fatalf("overflow = %+v %v", page, err)
	}
	ses.lines("calm", 1)
	page, err = svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID, Limit: 10, Cursor: page.Cursor})
	if err != nil || page.Reset || fmt.Sprint(texts(page.Lines)) != "[calm 0]" {
		t.Fatalf("after overflow = %+v %v", page, err)
	}
	// A page holds at most 100 lines, below the 200 kept per attempt, so a
	// trimmed backlog always shows as an overflow.
	if _, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID, Limit: 101}); CodeOf(err) != InvalidArgument {
		t.Fatalf("limit 101: %v", err)
	}
}

// A context watch covers every task in the context. Watches are scoped to
// the originator and validated.
func TestWatchContextAndScope(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	first := delegate(t, svc, "o", "k")
	ses := started(t, s, first)
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done\nhere"}, Line: "report"},
		task.Observation{Kind: task.ObsTurnEnd, Line: "turn ended"})
	second, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "o", Brief: "more", ContextID: first.ContextID})
	if err != nil {
		t.Fatal(err)
	}
	ses.next()
	ses.lines("second", 1)
	page, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", ContextID: first.ContextID})
	if err != nil || len(page.Snapshot.Tasks) != 2 || page.Snapshot.Tasks[0].Summary != "done here" || page.Snapshot.Tasks[1].TaskID != second.ID {
		t.Fatalf("context snapshot = %+v %v", page.Snapshot, err)
	}
	lines := page.Snapshot.Lines
	if lines[0].TaskID != first.ID || lines[len(lines)-1].TaskID != second.ID {
		t.Fatalf("lines = %+v", lines)
	}
	for _, bad := range []WatchRequest{
		{Originator: "other", TaskID: first.ID},
		{Originator: "other", ContextID: first.ContextID},
	} {
		if _, err := svc.Watch(ctx, Agent, bad); CodeOf(err) != NotFound {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	for _, bad := range []WatchRequest{
		{Originator: "o"},
		{Originator: "o", TaskID: first.ID, ContextID: first.ContextID},
		{Originator: "o", TaskID: first.ID, Cursor: "nope"},
		{Originator: "o", TaskID: first.ID, Wait: time.Minute},
		{TaskID: first.ID},
	} {
		if _, err := svc.Watch(ctx, Agent, bad); CodeOf(err) != InvalidArgument {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	if _, err := svc.Watch(ctx, Owner, WatchRequest{TaskID: first.ID}); err != nil {
		t.Fatalf("owner watch: %v", err)
	}
	// One running task and 50 queued after it: the bounded
	// window always holds the running task, and its end arrives as a delta.
	for i := range watchStatuses {
		if _, err = svc.Delegate(ctx, Agent, DelegateRequest{Originator: "o", Brief: fmt.Sprintf("queued %d", i), ContextID: first.ContextID}); err != nil {
			t.Fatal(err)
		}
	}
	page, err = svc.Watch(ctx, Agent, WatchRequest{Originator: "o", ContextID: first.ContextID})
	running := func(tasks []WatchTask) *WatchTask {
		for i := range tasks {
			if tasks[i].TaskID == second.ID {
				return &tasks[i]
			}
		}
		return nil
	}
	if err != nil || !page.Snapshot.Truncated || len(page.Snapshot.Tasks) > watchStatuses+1 {
		t.Fatalf("capped snapshot = %d tasks, truncated %v, %v", len(page.Snapshot.Tasks), page.Snapshot.Truncated, err)
	}
	if r := running(page.Snapshot.Tasks); r == nil || r.State != task.Working {
		t.Fatalf("the running task is not in the window: %+v", r)
	}
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "second done"}})
	delta, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", ContextID: first.ContextID, Cursor: page.Cursor})
	if r := running(delta.Tasks); err != nil || r == nil || r.State != task.Completed {
		t.Fatalf("the running task's end = %+v %v", r, err)
	}
}

// A close wakes a context watch that is already waiting (TestWatchSeesContextClose
// reads after the close); a task watch never carries closed.
func TestWatchCloseWakesAWaitingRead(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}},
		task.Observation{Kind: task.ObsTurnEnd, Line: "turn ended"})
	page, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", ContextID: tk.ContextID})
	if err != nil || page.Closed {
		t.Fatalf("open context: %+v %v", page, err)
	}
	if tw, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID}); err != nil || tw.Closed {
		t.Fatalf("a task watch carries no closed: %+v %v", tw, err)
	}
	type result struct {
		page WatchPage
		err  error
		took time.Duration
	}
	done := make(chan result, 1)
	go func() {
		start := time.Now()
		p, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", ContextID: tk.ContextID, Cursor: page.Cursor, Wait: MaxWatchWait})
		done <- result{p, err, time.Since(start)}
	}()
	time.Sleep(300 * time.Millisecond)
	if _, err := svc.Close(ctx, Agent, tk.ContextID, OriginatorRequest{Originator: "o"}); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil || !r.page.Closed || r.took > 5*time.Second {
		t.Fatalf("waiting read after close = %+v %v after %s", r.page, r.err, r.took)
	}
}

// A claim moves a watched task or context to another originator: the former
// holder's in-flight watch never returns a line written after the claim, as
// a delta or as an overflow snapshot, and later reads are not_found; the
// claimer watches it. The full transcript follows the same
// authority.
func TestWatchStopsAtClaim(t *testing.T) {
	t.Parallel()
	for _, scope := range []string{"task", "context", "task full", "context full"} {
		t.Run(scope, func(t *testing.T) {
			t.Parallel()
			svc, s := open(t)
			ctx := context.Background()
			tk := delegate(t, svc, "o", "k")
			ses := started(t, s, tk)
			w := WatchRequest{Originator: "o", TaskID: tk.ID}
			if strings.HasPrefix(scope, "context") {
				w = WatchRequest{Originator: "o", ContextID: tk.ContextID}
			}
			w.Full = strings.HasSuffix(scope, "full")
			page, err := svc.Watch(ctx, Agent, w)
			if err != nil {
				t.Fatal(err)
			}
			w.Cursor, w.Wait = page.Cursor, 10*time.Second
			// In flight: the claim and a new line land while the old holder waits.
			done := make(chan struct{})
			go func() {
				defer close(done)
				time.Sleep(300 * time.Millisecond)
				if _, err := s.Claim(ctx, "o2", []string{tk.ID}); err != nil {
					t.Error(err)
				}
				ses.lines("secret", 1)
			}()
			got, err := svc.Watch(ctx, Agent, w)
			<-done
			if CodeOf(err) != NotFound || len(got.Lines) != 0 {
				t.Fatalf("in-flight watch after the claim = %+v %v", got, err)
			}
			w.Cursor = ""
			if _, err := svc.Watch(ctx, Agent, w); CodeOf(err) != NotFound {
				t.Fatalf("join after the claim: %v", err)
			}
			w.Originator, w.Wait = "o2", 0
			page, err = svc.Watch(ctx, Agent, w)
			if err != nil || page.Snapshot == nil {
				t.Fatalf("the claimer's watch = %+v %v", page, err)
			}
			// The overflow path, in flight: a claim and a backlog over the
			// limit land while the holder waits; the backlog is not a
			// snapshot for it.
			w.Cursor, w.Wait, w.Limit = page.Cursor, 10*time.Second, 2
			done = make(chan struct{})
			go func() {
				defer close(done)
				time.Sleep(300 * time.Millisecond)
				if _, err := s.Claim(ctx, "o3", []string{tk.ID}); err != nil {
					t.Error(err)
				}
				ses.lines("backlog", 5)
			}()
			got, err = svc.Watch(ctx, Agent, w)
			<-done
			if CodeOf(err) != NotFound || got.Snapshot != nil {
				t.Fatalf("overflow after the claim = %+v %v", got, err)
			}
		})
	}
}

// entry is a timeline observation carrying its transcript entry.
// The full transcript is the watch with each line's entry: the same
// snapshot, deltas and overflow, a permission line carrying its ledger
// approval and who decided it, a line from before entries were kept as a
// note, and pages bounded in bytes (the rest follows at once, more).
func TestWatchFullTranscript(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	ses.lines("old", 1)
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow"}})
	ask := mustEntry(task.ObsApproval, "permission requested: Run", host.Entry{Kind: "permission", Tool: &host.EntryTool{Title: "Run", Input: "command: ls"}})
	ask.Approval = &task.ObservedApproval{HostID: "h1", Options: options}
	ses.add(mustEntry(task.ObsActivity, "message: Hel", host.Entry{Kind: "message", Text: "Hel"}),
		mustEntry(task.ObsActivity, "message: lo", host.Entry{Kind: "message", Text: "lo", Cont: true}), ask)
	w := WatchRequest{Originator: "o", TaskID: tk.ID, Full: true}
	page, err := svc.Watch(ctx, Agent, w)
	if err != nil || page.Snapshot == nil {
		t.Fatal(err)
	}
	got := page.Snapshot.Lines
	if len(got) != 5 || got[0].Entry.Text != "turn started" || got[1].Entry.Kind != "note" || got[1].Entry.Text != "old 0" || got[3].Entry.Text != "lo" || !got[3].Entry.Cont ||
		got[4].Entry.Kind != "permission" || got[4].Entry.ApprovalID == "" || got[4].Entry.DecidedBy != "" {
		b, _ := json.Marshal(got)
		t.Fatalf("full snapshot = %s %v", b, err)
	}
	plain, _ := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID})
	for _, l := range plain.Snapshot.Lines {
		if l.Entry != nil {
			t.Fatal("a plain watch carries entries")
		}
	}
	if got[3].Part != nil {
		t.Fatal("a full line repeats its entry's part")
	}
	// The owner decides; the host's answer arrives as a delta that names
	// the decider, as does the request line from then on.
	if _, err := svc.Decide(ctx, Owner, got[4].Entry.ApprovalID, DecideRequest{Option: "allow", Reason: "fine"}); err != nil {
		t.Fatal(err)
	}
	answer := mustEntry(task.ObsApprovalDecided, "permission answered: allow (by link)", host.Entry{Kind: "decision", Answer: "allow", By: "link"})
	answer.Approval = &task.ObservedApproval{HostID: "h1", Outcome: "selected", OptionID: "allow", By: "link"}
	ses.add(answer)
	w.Cursor = page.Cursor
	page, err = svc.Watch(ctx, Agent, w)
	if err != nil || len(page.Lines) != 1 || page.Lines[0].Entry.Kind != "decision" || page.Lines[0].Entry.DecidedBy != "owner" ||
		page.Lines[0].Entry.ApprovalID != got[4].Entry.ApprovalID {
		t.Fatalf("decision delta = %+v %v", page, err)
	}
	// Six entries of 60 KiB: a delta page stops at the byte bound and the
	// next read continues; a snapshot keeps the newest that fit.
	big := strings.Repeat("x", 60<<10)
	for i := range 6 {
		ses.add(mustEntry(task.ObsActivity, fmt.Sprintf("tool %d", i), host.Entry{Kind: "tool", Tool: &host.EntryTool{Title: fmt.Sprint(i), Output: big}}))
	}
	w.Cursor = page.Cursor
	var titles []string
	for more := true; more; {
		page, err = svc.Watch(ctx, Agent, w)
		if err != nil || len(page.Lines) == 0 || len(page.Lines) > watchPageBytes/(60<<10) {
			t.Fatalf("bounded page = %d lines, more %v, %v", len(page.Lines), page.More, err)
		}
		for _, l := range page.Lines {
			titles = append(titles, l.Entry.Tool.Title)
		}
		more, w.Cursor = page.More, page.Cursor
	}
	if fmt.Sprint(titles) != "[0 1 2 3 4 5]" {
		t.Fatalf("pages = %v", titles)
	}
	snap, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID, Full: true})
	if lines := snap.Snapshot.Lines; err != nil || len(lines) != watchPageBytes/(60<<10) || lines[len(lines)-1].Entry.Tool.Title != "5" {
		t.Fatalf("bounded snapshot = %d lines %v", len(lines), err)
	}
	// A backlog over the limit is an overflow snapshot, as in a plain watch.
	ses.lines("burst", 12)
	w.Limit = 10
	if page, err = svc.Watch(ctx, Agent, w); err != nil || !page.Reset || page.Dropped != 12 || page.Snapshot.Lines[0].Entry == nil {
		t.Fatalf("full overflow = %+v %v", page, err)
	}
}

// A context watch says when the context closed, as a status delta, so a
// watcher can stop.
func TestWatchSeesContextClose(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	w := WatchRequest{Originator: "o", ContextID: tk.ContextID, Full: true}
	page, err := svc.Watch(ctx, Agent, w)
	if err != nil || page.Closed {
		t.Fatalf("open context = %+v %v", page, err)
	}
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}, Line: "report"})
	if _, err := svc.Close(ctx, Agent, tk.ContextID, OriginatorRequest{Originator: "o"}); err != nil {
		t.Fatal(err)
	}
	w.Cursor = page.Cursor
	page, err = svc.Watch(ctx, Agent, w)
	if err != nil || !page.Closed || len(page.Tasks) != 1 {
		t.Fatalf("after close = %+v %v", page, err)
	}
	if again, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", ContextID: tk.ContextID}); err != nil || !again.Closed {
		t.Fatalf("snapshot of a closed context = %+v %v", again, err)
	}
}

// A full page is cut by its size as the transport encodes it
// (EncodeJSON), so entries of HTML-special text (escaped sixfold by a
// default encoder) never make a page over the bound; the rest follows with
// more, every entry once.
func TestWatchFullPagesMeasuredAsSent(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	w := WatchRequest{Originator: "o", TaskID: tk.ID, Full: true}
	page, err := svc.Watch(ctx, Agent, w)
	if err != nil {
		t.Fatal(err)
	}
	html := strings.Repeat("<", 8<<10)
	for i := range 30 {
		ses.add(mustEntry(task.ObsActivity, fmt.Sprintf("tool %d", i), host.Entry{Kind: "tool", Tool: &host.EntryTool{Title: fmt.Sprint(i), Input: html[:4<<10], Output: html}}))
	}
	w.Cursor = page.Cursor
	got, pages := 0, 0
	for more := true; more; pages++ {
		page, err = svc.Watch(ctx, Agent, w)
		var b bytes.Buffer
		if err == nil {
			err = EncodeJSON(&b, page)
		}
		if err != nil || len(page.Lines) == 0 || b.Len() > watchPageBytes+4096 {
			t.Fatalf("page %d = %d lines, %d bytes, %v", pages, len(page.Lines), b.Len(), err)
		}
		for _, l := range page.Lines {
			if l.Entry.Tool.Title != fmt.Sprint(got) {
				t.Fatalf("entry %d is %q", got, l.Entry.Tool.Title)
			}
			got++
		}
		more, w.Cursor = page.More, page.Cursor
	}
	if got != 30 || pages < 2 {
		t.Fatalf("%d entries in %d pages", got, pages)
	}
	var b bytes.Buffer
	if err := EncodeJSON(&b, "<&>"); err != nil || b.String() != "\"<&>\"\n" {
		t.Fatalf("EncodeJSON escapes HTML: %q %v", b.String(), err)
	}
}

func TestWatchToolLines(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	ses.lines("plain", 1)
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow"}})
	ask := mustEntry(task.ObsApproval, "permission requested: ls", host.Entry{Kind: "permission", Tool: &host.EntryTool{ID: "c1", Title: "ls", Input: "command: ls"}})
	ask.Approval = &task.ObservedApproval{HostID: "h1", Options: options}
	ses.add(mustEntry(task.ObsActivity, "tool: Terminal (pending)", host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: "c1", Title: "Terminal", Status: "pending"}}), ask,
		mustEntry(task.ObsActivity, "tool: ls", host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: "c1", Title: "ls", Input: "command: ls"}}))
	tools := func(lines []WatchLine) string {
		var out []string
		for _, l := range lines {
			if l.Tool == nil {
				out = append(out, "-")
				continue
			}
			out = append(out, fmt.Sprintf("%s/%s/%s/%v", l.Tool.ID, l.Tool.Title, l.Tool.Status, l.Tool.NoInput))
		}
		return strings.Join(out, " ")
	}
	page, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID})
	if err != nil || tools(page.Snapshot.Lines) != "- - c1/Terminal/pending/true - c1/ls//false" {
		t.Fatalf("snapshot tools = %q %v", tools(page.Snapshot.Lines), err)
	}
	ses.add(mustEntry(task.ObsActivity, "tool: ls (completed)", host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: "c1", Title: "ls", Status: "completed", Output: "a.go"}}))
	page, err = svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID, Cursor: page.Cursor})
	if err != nil || tools(page.Lines) != "c1/ls/completed/true" {
		t.Fatalf("delta tools = %q %v", tools(page.Lines), err)
	}
}

// A streamed message's parts are one line in the task view, a snapshot and
// a read; a part that continues a line of an earlier read carries cont and
// its own text, so a viewer joins it, and the cursor passes every part.
func TestWatchFoldsMessageParts(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	part := func(kind, text string, cont bool) task.Observation {
		return mustEntry(task.ObsActivity, host.OneLine(kind+": "+text, host.LineLimit), host.Entry{Kind: kind, Text: text, Cont: cont})
	}
	ses.add(part("message", "Hel", false), part("message", "lo wor", true), part("message", "ld.", true),
		part("thought", "hm", false), part("message", "Next", false))
	w := WatchRequest{Originator: "o", TaskID: tk.ID}
	page, err := svc.Watch(ctx, Agent, w)
	if err != nil || fmt.Sprint(texts(page.Snapshot.Lines)) != "[turn started message: Hello world. thought: hm message: Next]" {
		t.Fatalf("snapshot = %v %v", texts(page.Snapshot.Lines), err)
	}
	if p := page.Snapshot.Lines[1].Part; p == nil || p.Kind != "message" || p.Text != "Hello world." || p.Cont {
		t.Fatalf("snapshot part = %+v", p)
	}
	ses.add(part("message", " and", true), part("message", " more", true))
	w.Cursor = page.Cursor
	page, err = svc.Watch(ctx, Agent, w)
	if err != nil || len(page.Lines) != 1 || page.Lines[0].Text != "message: and more" ||
		page.Lines[0].Part == nil || !page.Lines[0].Part.Cont || page.Lines[0].Part.Text != " and more" {
		t.Fatalf("continuation = %+v %v", page.Lines, err)
	}
	w.Cursor = page.Cursor
	if again, err := svc.Watch(ctx, Agent, w); err != nil || len(again.Lines) != 0 {
		t.Fatalf("a part was read twice: %+v %v", again.Lines, err)
	}
	// A long message is one line within the limit.
	for range 40 {
		ses.add(part("message", "0123456789", true))
	}
	d, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "o", Activity: 3})
	if err != nil || len(d.Activity) != 3 || d.Activity[0] != "message: Hello world." || d.Activity[1] != "thought: hm" ||
		!strings.HasPrefix(d.Activity[2], "message: Next and more0123") || len(d.Activity[2]) > host.LineLimit || !strings.HasSuffix(d.Activity[2], "…") {
		t.Fatalf("task activity = %q %v", d.Activity, err)
	}
}

// A part's preview is normalized before it is bounded: a long
// run of white space does not push text that fits out of the line, and a
// folded line is never shorter than its stored line.
func TestWatchPartPreview(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	parts := []string{"header" + strings.Repeat(" ", 600) + "tests failed", "; fix needed"}
	for i, text := range parts {
		ses.add(mustEntry(task.ObsActivity, host.OneLine("message: "+text, host.LineLimit), host.Entry{Kind: "message", Text: text, Cont: i > 0}))
	}
	d, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "o"})
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Activity[len(d.Activity)-1]; got != "message: header tests failed; fix needed" {
		t.Fatalf("folded line = %q", got)
	}
	// An entry that left text out: the joined line is marked cut and takes
	// nothing after it.
	ses.add(mustEntry(task.ObsActivity, "message: long", host.Entry{Kind: "message", Text: "long", TextCut: 9000}),
		mustEntry(task.ObsActivity, "message: after", host.Entry{Kind: "message", Text: " after", Cont: true}))
	page, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID})
	last := page.Snapshot.Lines[len(page.Snapshot.Lines)-1]
	if err != nil || last.Text != "message: long…" || last.Part == nil || !last.Part.Cut {
		t.Fatalf("cut line = %+v %v", last, err)
	}
}

// The service bounds the long reads' waits itself: every client (the
// socket client, MCP, the Mod) reaches these checks.
func TestNoticesAndWatchBoundTheirWait(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	for _, wait := range []time.Duration{-time.Second, MaxNoticeWait + time.Second} {
		if _, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "o", Wait: wait}); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), "between 0s and 1m") {
			t.Fatalf("notices wait %v: %v", wait, err)
		}
	}
	for _, wait := range []time.Duration{-time.Second, MaxWatchWait + time.Second} {
		if _, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", ContextID: "ctx_x", Wait: wait}); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), "between 0s and 30s") {
			t.Fatalf("watch wait %v: %v", wait, err)
		}
	}
}
