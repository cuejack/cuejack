package host_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
)

// synced reads the journal through the link, as the daemon does: the
// records a reader can see.
func (e *env) synced() []host.Record {
	e.t.Helper()
	var out []host.Record
	for cursor := int64(0); ; {
		var p host.JournalPage
		if err := e.call(host.MethodJournal, host.JournalParams{Cursor: cursor}, &p); err != nil {
			e.t.Fatalf("journal read: %v\n%s", err, e.dump())
		}
		if len(p.Records) == 0 {
			return out
		}
		for _, raw := range p.Records {
			var r host.Record
			if err := json.Unmarshal(raw, &r); err != nil {
				e.t.Fatal(err)
			}
			out = append(out, r)
		}
		cursor = p.Next
	}
}

// unsyncedTimeline reports that the journal file holds records after the
// last one a reader sees, all of them timeline records, and that the last
// one a reader sees is a state record.
func (e *env) unsyncedTimeline() bool {
	file, seen := e.records(), e.synced()
	if len(file) <= len(seen) || len(seen) == 0 || host.TimelineKinds[seen[len(seen)-1].Type] {
		return false
	}
	for _, r := range file[len(seen):] {
		if !host.TimelineKinds[r.Type] {
			return false
		}
	}
	return true
}

// The tick is an hour here, so only the rule syncs.
func TestTimelineRecordsWaitForASync(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start("CUEJACK_TEST_TIMELINE_SYNC=1h")
	e.mustPrompt("task-1", "att-1", "nonce-sync-1", "fake:transcript fake:slow")
	e.eventually("timeline records that no reader sees", func() bool {
		return strings.Contains(e.text(), "Run tests") && e.unsyncedTimeline()
	})
	before := len(e.synced())
	if _, err := e.hello(); err != nil {
		t.Fatal(err)
	}
	if !e.unsyncedTimeline() || len(e.synced()) != before {
		t.Fatalf("a read synced the timeline records:\n%s", e.dump())
	}
	// The cancel's record is a state record: it and all before it are
	// synced when the call is answered.
	if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	seen := e.synced()
	at := -1
	for i, r := range seen {
		if r.Type == host.RecCancelRequested {
			at = i
		}
	}
	if at < 0 || at+1 < before {
		t.Fatalf("the cancel is not readable after its answer:\n%s", e.dump())
	}
	timeline := 0
	for _, r := range seen[:at] {
		if host.TimelineKinds[r.Type] {
			timeline++
		}
	}
	if timeline == 0 {
		t.Fatalf("the state record did not sync the timeline records before it:\n%s", e.dump())
	}
	e.phase(host.PhaseCancelled)
}

// lost reads what the power cut took from the journal (journal.jsonl.lost).
func (e *env) lost() []host.Record {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.dir, host.JournalFile+".lost"))
	if err != nil {
		e.t.Fatalf("the power cut was not reached: %v\n%s", err, e.dump())
	}
	var out []host.Record
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, host.MaxRecord+1)
	for sc.Scan() {
		var r host.Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			e.t.Fatalf("lost record: %v", err)
		}
		out = append(out, r)
	}
	return out
}

// cutAndRestart checks what a power cut at the write of a record of type
// typ took, and starts the host again: the journal lost that record and,
// before it, timeline records only; it is a whole prefix of what was
// written.
func (e *env) cutAndRestart(typ string) {
	e.t.Helper()
	e.waitStopped()
	lost := e.lost()
	if len(lost) == 0 || lost[len(lost)-1].Type != typ {
		e.t.Fatalf("the power cut was not at a %s record: %+v", typ, lost)
	}
	for _, r := range lost[:len(lost)-1] {
		if !host.TimelineKinds[r.Type] {
			e.t.Fatalf("a %s record (seq %d) was written and not synced before the %s record", r.Type, r.Seq, typ)
		}
	}
	kept := e.records()
	if n := int64(len(kept)); lost[0].Seq != n+1 {
		e.t.Fatalf("the journal keeps %d records, the lost ones start at seq %d", n, lost[0].Seq)
	}
	if err := os.Remove(filepath.Join(e.dir, host.JournalFile+".lost")); err != nil {
		e.t.Fatal(err)
	}
	e.start()
}

// Every crash point of TestCrashAtEachJournalStep is a power-cut point.
func TestPowerCutAtEachJournalStep(t *testing.T) {
	t.Parallel()
	for typ, c := range crashCases {
		typ, c := typ, c
		t.Run(typ, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(s *host.Spec) {
				s.DrainMillis, s.RecoveryMillis = 100, 5000
				if typ == host.RecAdapterSleep || typ == host.RecAdapterPrewake {
					s.Profile.Provider = "claude" // only its sessions sleep
				}
			})
			e.start("CUEJACK_TEST_POWER_CUT_AT=" + typ)
			c.drive(e)
			e.cutAndRestart(typ)
			sent := e.promptsSent("nonce-crash-1")
			if e.count(host.RecPromptIntent) == 0 {
				// Nothing reached the adapter without a durable intent.
				if sent != 0 {
					t.Fatalf("the prompt was sent %d times without a durable intent\n%s", sent, e.dump())
				}
				if typ == host.RecPromptIntent {
					e.mustPrompt("task-1", "att-1", "nonce-crash-1", "hello")
					settled(e)
					if n := e.promptsSent("nonce-crash-1"); n != 1 {
						t.Fatalf("the prompt admitted afresh was sent %d times", n)
					}
				}
			} else {
				v := settled(e)
				if n := e.promptsSent("nonce-crash-1"); n > 1 {
					t.Fatalf("prompt sent %d times", n)
				}
				switch typ {
				case host.RecReport:
					// The lost report is not in the journal. Its bridge
					// was not answered and may deliver it again: then it
					// is recorded once, by a write after the restart.
					if n := e.count(host.RecReport); n > 1 {
						t.Fatalf("the report is recorded %d times\n%s", n, e.dump())
					}
				case host.RecTurnEnd, host.RecIdle:
					// The end, or the idle observation, was lost: the turn
					// is settled by recovery's evidence, and idle only by a
					// record written after the restart.
					if v.Phase == host.PhaseEnded && typ == host.RecTurnEnd {
						t.Fatalf("the turn ended without a durable end: %+v\n%s", v, e.dump())
					}
				case host.RecApprovalDecided:
					if strings.Contains(e.text(), "permission allowed") || e.count(host.RecApprovalDecided) != 0 {
						t.Fatalf("a decision that was never durable took effect:\n%s", e.dump())
					}
				case host.RecSteerIntent:
					if strings.Contains(e.steers(), "steered text") {
						t.Fatal("a steer reached the adapter without a durable intent")
					}
				}
			}
			var restart int64
			for _, r := range e.records() {
				if r.Type == host.RecHostStarted {
					restart = r.Seq
				}
			}
			for _, r := range e.records() {
				if r.Type == host.RecApprovalDecided && r.Seq > restart {
					t.Fatalf("approval decided after the restart: %s", r.Data)
				}
			}
		})
	}
}

func TestPowerCutTakesOnlyUnsyncedTimelineRecords(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.DrainMillis, s.RecoveryMillis = 100, 5000 })
	e.start("CUEJACK_TEST_POWER_CUT_AT="+host.RecActivity+":40", "CUEJACK_TEST_TIMELINE_SYNC=100ms")
	e.mustPrompt("task-1", "att-1", "nonce-crash-1", "fake:calls=200 fake:pace=10")
	// A reader beside the stream, as the daemon is: the highest record it saw.
	var seen int64
	for {
		var p host.JournalPage
		if err := e.call(host.MethodJournal, host.JournalParams{Cursor: seen, WaitMillis: 200}, &p); err != nil {
			break // the host is gone
		}
		seen = p.Next
	}
	e.waitStopped()
	if kept := int64(len(e.records())); seen > kept {
		t.Fatalf("a reader saw %d records, the journal keeps %d", seen, kept)
	}
	if seen < 5 {
		t.Fatalf("the reader saw only %d records before the cut", seen)
	}
	e.cutAndRestart(host.RecActivity)
	v := settled(e)
	if v.Phase == host.PhaseEnded || v.ReportSeq != 0 || e.count(host.RecTurnEnd) != 0 || e.count(host.RecReport) != 0 {
		t.Fatalf("turn after the cut = %+v\n%s", v, e.dump())
	}
	if n := e.promptsSent("nonce-crash-1"); n != 1 {
		t.Fatalf("prompt sent %d times", n)
	}
}

func TestTickSyncsWhatWaits(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start("CUEJACK_TEST_TIMELINE_SYNC=100ms")
	e.mustPrompt("task-1", "att-1", "nonce-tick-1", "fake:transcript fake:slow")
	// The stream stopped (the agent waits for a cancel) and no state
	// record follows: only the tick can make its last lines readable.
	e.eventually("the tick synced the stream's last records", func() bool {
		file, seen := e.records(), e.synced()
		return strings.Contains(e.text(), "Then I report.") && len(seen) == len(file) && host.TimelineKinds[seen[len(seen)-1].Type]
	})
	// A second stream after a quiet time arms a tick again.
	if _, err := e.steer("task-1", "att-1", "msg_1", "more"); err != nil {
		t.Fatal(err)
	}
	e.eventually("the tick synced after the quiet time", func() bool {
		file, seen := e.records(), e.synced()
		return len(seen) == len(file)
	})
}
