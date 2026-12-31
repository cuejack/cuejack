package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

func readHolds(t *testing.T, path string) (cut cutLine, holds []hold) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if i == 0 && json.Unmarshal([]byte(line), &cut) == nil && cut.Dropped > 0 {
			continue
		}
		var h hold
		if err := json.Unmarshal([]byte(line), &h); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		holds = append(holds, h)
	}
	return cut, holds
}

// A holder and the waiter after it, in a lane of one slot.
func TestHoldLogRecordsEachHold(t *testing.T) {
	dir := privateDir(t)
	lock, release := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "release")
	copyPath := filepath.Join(t.TempDir(), "gate-step.holds")
	first := helperCommand("-target", "race", "-lock", lock, "-interval", "100ms", "--", "sh", "-c", waitRelease(release))
	first.Env = append(first.Env, holdsEnv+"="+copyPath)
	holder, holderOut := start(t, first)
	waitFor(t, "the holder's record", fileHas(lock, "make race"))
	waiter, waiterOut := laneHelper(t, lock, "heavy", "smoke", []string{"-urgent"}, "sh", "-c", "exit 3")
	waitFor(t, "the waiter's place", fileHas(waiterOut.path, "place 1 in the queue"))
	time.Sleep(1100 * time.Millisecond)
	os.WriteFile(release, nil, 0o600)
	if err := holder.Wait(); err != nil {
		t.Fatal(err, holderOut.String())
	}
	waiter.Wait()
	if code := waiter.ProcessState.ExitCode(); code != 3 {
		t.Fatalf("waiter exit %d:\n%s", code, waiterOut.String())
	}
	if !strings.Contains(holderOut.String(), "place 1 in the queue of the heavy lane; a slot is free") {
		t.Errorf("the holder did not say its place:\n%s", holderOut.String())
	}
	for _, out := range []*output{holderOut, waiterOut} {
		if !strings.Contains(out.String(), "heavy lane: waited ") || !strings.Contains(out.String(), ", ran ") {
			t.Errorf("no 'waited X, ran Y' line:\n%s", out.String())
		}
	}
	cut, holds := readHolds(t, lock+holdsSuffix)
	if cut.Dropped != 0 || len(holds) != 2 {
		t.Fatalf("hold log: cut %+v, holds %+v", cut, holds)
	}
	race, smoke := holds[0], holds[1]
	wd, _ := os.Getwd()
	if want := []int{0}; !reflect.DeepEqual(race.Slots, want) || !reflect.DeepEqual(smoke.Slots, want) || race.LaneSlots != 1 {
		t.Errorf("slots: holder %v of %d, waiter %v", race.Slots, race.LaneSlots, smoke.Slots)
	}
	if race.Target != "race" || race.Lane != "heavy" || race.Urgent || race.Exit != 0 || race.Worktree != wd || race.Hold < 1 {
		t.Errorf("holder's line: %+v", race)
	}
	if smoke.Target != "smoke" || !smoke.Urgent || smoke.Exit != 3 || smoke.Wait < 1 {
		t.Errorf("waiter's line: %+v", smoke)
	}
	enq, _ := time.Parse(time.RFC3339, smoke.Enqueued)
	got, _ := time.Parse(time.RFC3339, smoke.Got)
	if got.Before(enq) || smoke.Ended < smoke.Got {
		t.Errorf("waiter's times out of order: %+v", smoke)
	}
	_, copied := readHolds(t, copyPath)
	if len(copied) != 1 || !reflect.DeepEqual(copied[0], race) {
		t.Errorf("HEAVYSLOT_HOLDS got %+v, want only the holder's line", copied)
	}
}

func TestHoldLogKeepsTheNewest(t *testing.T) {
	dir := privateDir(t)
	base := filepath.Join(dir, "slot.lock")
	line := func(i int) []byte {
		h := hold{Target: fmt.Sprintf("t%06d", i), Lane: "heavy", Ended: fmt.Sprintf("2026-11-17T00:00:%02dZ", i%60)}
		b, _ := json.Marshal(h)
		return append(b, '\n')
	}
	var n int
	for size := 0; size+len(line(n)) <= holdsMax; n++ {
		size += len(line(n))
		if err := appendHold(base, line(n)); err != nil {
			t.Fatal(err)
		}
	}
	if cut, holds := readHolds(t, base+holdsSuffix); cut.Dropped != 0 || len(holds) != n {
		t.Fatalf("below the bound: cut %+v, %d holds, want %d", cut, len(holds), n)
	}
	if err := appendHold(base, line(n)); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(base + holdsSuffix)
	if info.Size() > holdsKeep+200 {
		t.Fatalf("the cut log has %d bytes, keep is %d", info.Size(), holdsKeep)
	}
	cut, holds := readHolds(t, base+holdsSuffix)
	if last := holds[len(holds)-1]; last.Target != fmt.Sprintf("t%06d", n) {
		t.Fatalf("the newest line is %+v", last)
	}
	firstKept := holds[0].Target
	if cut.Dropped+len(holds) != n+1 || firstKept != fmt.Sprintf("t%06d", cut.Dropped) {
		t.Fatalf("cut %+v, %d kept from %s, %d written", cut, len(holds), firstKept, n+1)
	}
	if want := string(bytes.TrimSpace(line(cut.Dropped - 1))); !strings.Contains(want, cut.DroppedTill) {
		t.Errorf("droppedTill %s is not the newest dropped end (%s)", cut.DroppedTill, want)
	}
	// A second cut adds to the first.
	before := cut.Dropped
	for i := n + 1; ; i++ {
		info, _ := os.Stat(base + holdsSuffix)
		if info.Size()+int64(len(line(i))) > holdsMax {
			appendHold(base, line(i))
			break
		}
		appendHold(base, line(i))
	}
	if again, _ := readHolds(t, base+holdsSuffix); again.Dropped <= before {
		t.Errorf("the second cut did not add to the first: %d then %d", before, again.Dropped)
	}
}

// A FIFO without a reader at HEAVYSLOT_HOLDS and at the lane's log path.
func TestHoldLogFIFODoesNotBlock(t *testing.T) {
	for _, at := range []string{"copy", "primary"} {
		dir := privateDir(t)
		lock, fifo := filepath.Join(dir, "slot.lock"), filepath.Join(dir, "copy.fifo")
		if at == "primary" {
			fifo = lock + holdsSuffix
		}
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := helperCommand("-target", "test", "-lock", lock, "-max-hold", "8s", "--", "sh", "-c", "exit 7")
		if at == "copy" {
			cmd.Env = append(cmd.Env, holdsEnv+"="+fifo)
		}
		helperRun, out := start(t, cmd)
		done := make(chan error, 1)
		go func() { done <- helperRun.Wait() }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			syscall.Kill(-helperRun.Process.Pid, syscall.SIGKILL)
			<-done
			t.Fatalf("%s: the helper blocked on a FIFO log:\n%s", at, out.String())
		}
		if code := helperRun.ProcessState.ExitCode(); code != 7 {
			t.Errorf("%s: exit %d, want 7:\n%s", at, code, out.String())
		}
		// The refusal is the open's (ENXIO: a FIFO without a reader) or
		// the file check's; either way one warning.
		warning := map[string]string{"copy": "heavyslot: " + holdsEnv + ": ", "primary": "heavyslot: hold log: "}[at]
		if strings.Count(out.String(), warning) != 1 {
			t.Errorf("%s: want one warning %q:\n%s", at, warning, out.String())
		}
		if at == "copy" {
			if _, holds := readHolds(t, lock+holdsSuffix); len(holds) != 1 || holds[0].Exit != 7 {
				t.Errorf("the lane's log lost the line: %+v", holds)
			}
		}
	}
}
