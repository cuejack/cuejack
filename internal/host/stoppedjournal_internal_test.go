package host

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The unsynced timeline record is a late activity after the close.
func TestStoppedJournalIsMadeDurableBeforeItsImport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, JournalFile)
	j, _, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Append(RecClosed, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := j.Sync(); err != nil {
		t.Fatal(err)
	}
	// Written after the last state record; the host dies before its tick.
	if _, err := j.Append(RecActivity, 0, activity{Kind: "tool_call"}); err != nil {
		t.Fatal(err)
	}
	if j.Head() != 1 {
		t.Fatalf("the late record is synced: head %d", j.Head())
	}
	written := j.size
	j.Close()
	// A torn line after it, as a write cut short leaves.
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"seq":3,"type":"activ`)
	f.Close()

	real := stoppedSync
	defer func() { stoppedSync = real }()
	var synced []int64
	stoppedSync = func(f *os.File) error {
		info, err := f.Stat()
		if err != nil {
			return err
		}
		synced = append(synced, info.Size())
		return real(f)
	}
	if recs, _, err := ScanJournal(dir); err != nil || len(recs) != 2 || len(synced) != 0 {
		t.Fatalf("a look read %d records, %v, and synced %d times", len(recs), err, len(synced))
	}
	recs, err := ReadStoppedJournal(dir)
	if err != nil || len(recs) != 2 || recs[1].Type != RecActivity {
		t.Fatalf("read = %d records, %v", len(recs), err)
	}
	if len(synced) != 1 || synced[0] < written {
		t.Fatalf("the file was synced %v, the late record ends at byte %d", synced, written)
	}

	// A sync that fails: nothing to import.
	failure := errors.New("disk I/O error")
	stoppedSync = func(*os.File) error { return failure }
	if recs, err := ReadStoppedJournal(dir); !errors.Is(err, ErrJournalNotDurable) || len(recs) != 0 {
		t.Fatalf("read after a failed sync = %d records, %v", len(recs), err)
	}
	stoppedSync = real

	// A host that owns the directory: its journal is not read from outside.
	held, err := os.OpenFile(filepath.Join(dir, hostLock), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if recs, err := ReadStoppedJournal(dir); !errors.Is(err, ErrHostRunning) || len(recs) != 0 {
		t.Fatalf("read while a host owns the directory = %d records, %v", len(recs), err)
	}
	held.Close()
	if recs, err := ReadStoppedJournal(dir); err != nil || len(recs) != 2 {
		t.Fatalf("read after the host is gone = %d records, %v", len(recs), err)
	}
	// A session without a journal has no records.
	if recs, err := ReadStoppedJournal(t.TempDir()); err != nil || len(recs) != 0 {
		t.Fatalf("read without a journal = %d records, %v", len(recs), err)
	}
}
