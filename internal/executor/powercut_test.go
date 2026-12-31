package executor_test

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// A power cut in the middle of a stream takes the daemon, the host and the
// journal's unsynced timeline records. The ledger holds no record that the
// journal lost, because the driver imports synced records only: after the
// start its cursor is inside the journal, the import goes on from it, and
// recovery settles the turn. The prompt is not sent again, no second attempt
// starts, and no result appears (reliability boundaries 2, 3 and 5).
//
// The cut is made from outside: with the daemon stopped, the test reads the
// host's synced head, kills the host, and cuts the journal file to that
// head. A sync tick between the read and the kill only makes the cut take
// records that were synced and not yet imported; the test checks that they
// are timeline records, which the next tick could as well not have synced.
// The stream (fake:drip) goes on until the kill, and the test kills the host
// only once it wrote a record after the head it read, so a slow shutdown or
// hello cannot end the stream before the cut.
func TestPowerCutMidStreamImportsNoLostRecord(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:drip=10")
	dir := e.hostDir(tk)
	c, err := e.store.Context(e.ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	// The ledger imported timeline lines, and the stream goes on.
	e.eventually("imported timeline lines", func() bool {
		s, err := e.store.Session(e.ctx, c.SessionID)
		return err == nil && s.JournalCursor >= 50
	})
	e.shutdown()
	h, err := hello(dir)
	if err != nil {
		t.Fatal(err)
	}
	e.eventually("a record written after the synced head", func() bool {
		return int64(len(records(dir))) > h.Head
	})
	e.signal(h.PID, syscall.SIGKILL)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if running, err := host.Running(dir); err == nil && !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the host did not stop")
		}
	}
	written := records(dir)
	if int64(len(written)) <= h.Head {
		t.Fatalf("no record was written after the synced head %d (%d written): the stream had ended", h.Head, len(written))
	}
	for _, r := range written[h.Head:] {
		if !host.TimelineKinds[r.Type] {
			t.Fatalf("a %s record (seq %d) was written after the synced head %d", r.Type, r.Seq, h.Head)
		}
	}
	path := filepath.Join(dir, host.JournalFile)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	end := 0
	for n := int64(0); n < h.Head; n++ {
		end += bytes.IndexByte(b[end:], '\n') + 1
	}
	if err := os.Truncate(path, int64(end)); err != nil {
		t.Fatal(err)
	}

	e.daemon()
	s, err := e.store.Session(e.ctx, c.SessionID)
	if err != nil || s.JournalCursor > h.Head {
		t.Fatalf("the ledger's cursor %d is past the journal's %d records: %v", s.JournalCursor, h.Head, err)
	}
	d := e.wait(tk, "settled by recovery", func(d service.TaskDetail) bool {
		return d.State == task.InputRequired && (d.Reason == task.ReasonNoReport || d.Reason == task.ReasonOwnerResolution)
	})
	if len(d.Attempts) != 1 || d.Report != nil {
		t.Fatalf("attempts = %d, report = %+v", len(d.Attempts), d.Report)
	}
	if n := e.prompts("Cuejack task: " + tk.ID); n != 1 {
		t.Fatalf("the prompt was sent %d times", n)
	}
	// The import went on from the cursor: it reached the recovery record.
	e.eventually("the import reaches the journal's head", func() bool {
		s, err := e.store.Session(e.ctx, c.SessionID)
		return err == nil && s.JournalCursor == int64(len(records(dir)))
	})
	if count(dir, host.RecRecovery) != 1 || count(dir, host.RecTurnEnd) != 0 {
		t.Fatalf("journal after the cut:\n%s", e.dump(dir))
	}
}
