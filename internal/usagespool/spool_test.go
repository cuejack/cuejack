package usagespool

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// fake records what a pass hands it; fail makes every apply a ledger
// error.
type fake struct {
	mu      sync.Mutex
	reports map[string][]byte
	losses  map[string]string
	counts  map[string]int
	seen    map[string]bool
	fail    error
	delay   time.Duration // each apply takes this long
	// unregistered makes every young report wait, as a session that has
	// not registered yet; held counts those answers.
	unregistered bool
	held         int
}

func newFake() *fake {
	return &fake{reports: map[string][]byte{}, losses: map[string]string{}, counts: map[string]int{}, seen: map[string]bool{}}
}

func (f *fake) ApplySpoolReport(ctx context.Context, name string, body []byte, young bool) (bool, error) {
	time.Sleep(f.delay)
	// A ledger transaction cancelled half way fails, as the store's does.
	if err := ctx.Err(); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return false, f.fail
	}
	if young && f.unregistered {
		f.held++
		return true, nil
	}
	f.reports[name] = body
	return false, nil
}

func (f *fake) ApplySpoolLoss(_ context.Context, name, session string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.losses[name] = session
	return nil
}

// CountSpool counts once per name, as the ledger does.
func (f *fake) CountSpool(_ context.Context, reason, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	if !f.seen[name] {
		f.seen[name] = true
		f.counts[reason]++
	}
	return nil
}

func spool(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "agent", Name)
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := Prepare(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range list {
		out = append(out, e.Name())
	}
	return out
}

// A ledger error on the first pass.
func TestSpoolPublishAndDrain(t *testing.T) {
	t.Parallel()
	dir := spool(t)
	if err := Publish(dir, "x:s1", []byte(`{"tokens":{}}`)); err != nil {
		t.Fatal(err)
	}
	list := names(t, dir)
	if len(list) != 1 || !reportName.MatchString(list[0]) {
		t.Fatalf("spool %v", list)
	}
	f := newFake()
	f.fail = errors.New("ledger down")
	if p := NewDrainer(dir, f).Pass(context.Background()); p.Err == nil || p.Left != 1 || len(names(t, dir)) != 1 {
		t.Fatalf("a ledger error: %+v %v", p, names(t, dir))
	}
	f.fail = nil
	if p := NewDrainer(dir, f).Pass(context.Background()); p.Err != nil || p.Applied != 1 || len(names(t, dir)) != 0 || len(f.reports) != 1 {
		t.Fatalf("pass %+v, spool %v", p, names(t, dir))
	}
	if err := Publish(dir, "x:s1", make([]byte, MaxFile+1)); err == nil {
		t.Fatal("a report over the bound was written")
	}
}

// A crash after the temporary write: a young and an old tmp-<nonce>.
func TestSpoolCrashTemp(t *testing.T) {
	t.Parallel()
	dir := spool(t)
	temp := filepath.Join(dir, "tmp-"+fmt.Sprintf("%032x", 1))
	if err := os.WriteFile(temp, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	f := newFake()
	if p := NewDrainer(dir, f).Pass(context.Background()); p.Refused != 0 || len(names(t, dir)) != 1 {
		t.Fatalf("a young temporary file: %+v", p)
	}
	old := time.Now().Add(-2 * TempAge)
	if err := os.Chtimes(temp, old, old); err != nil {
		t.Fatal(err)
	}
	if p := NewDrainer(dir, f).Pass(context.Background()); p.Refused != 1 || len(names(t, dir)) != 0 || f.counts[CountStaleTemp] != 1 || len(f.reports) != 0 {
		t.Fatalf("an old temporary file: %+v %v", p, f.counts)
	}
}

// A full spool, then one without room for the session's flag.
func TestSpoolFull(t *testing.T) {
	t.Parallel()
	dir := spool(t)
	for i := range MaxEntries - 1 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032x.json", i)), []byte(`{}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Publish(dir, "x:s1", []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Publish(dir, "x:s1", []byte(`{"a":2}`)); !errors.Is(err, ErrFull) {
			t.Fatal(err)
		}
	}
	// No room left even for a flag: lost-any.
	if _, err := os.Stat(filepath.Join(dir, LostAny)); err != nil {
		t.Fatalf("lost-any: %v", err)
	}
	// The bytes are full and an entry is free: the session's flag, made
	// once.
	dir = spool(t)
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032x.json", 0)), make([]byte, MaxBytes-10), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Publish(dir, "x:s2", []byte(`{"a":3,"b":4}`)); !errors.Is(err, ErrFull) {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, FlagName("x:s2")))
	if err != nil || string(b) != "x:s2" || len(names(t, dir)) != 2 {
		t.Fatalf("flag %q %v, %d entries", b, err, len(names(t, dir)))
	}
	f := newFake()
	NewDrainer(dir, f).Pass(context.Background())
	NewDrainer(dir, f).Pass(context.Background())
	if f.losses[FlagName("x:s2")] != "x:s2" {
		t.Fatalf("losses %v", f.losses)
	}
}

// A link, a directory, a FIFO, a large file, a bad name, and a flag whose
// content is not its session.
func TestSpoolHostileFile(t *testing.T) {
	t.Parallel()
	dir := spool(t)
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte(`{"tokens":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Symlink(outside, filepath.Join(dir, fmt.Sprintf("%032x.json", 1))))
	must(os.Mkdir(filepath.Join(dir, fmt.Sprintf("%032x.json", 2)), 0700))
	must(syscall.Mkfifo(filepath.Join(dir, fmt.Sprintf("%032x.json", 3)), 0600))
	must(os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032x.json", 4)), make([]byte, MaxFile+1), 0600))
	must(os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(`{}`), 0600))
	must(os.WriteFile(filepath.Join(dir, FlagName("x:s1")), []byte("x:s2"), 0600))
	f := newFake()
	p := NewDrainer(dir, f).Pass(context.Background())
	if p.Err != nil || len(names(t, dir)) != 0 || f.counts[CountHostile] != 5 || f.counts[CountInvalidFlag] != 1 || len(f.reports) != 0 || len(f.losses) != 0 {
		t.Fatalf("pass %+v, counts %v, left %v", p, f.counts, names(t, dir))
	}
	if b, err := os.ReadFile(outside); err != nil || len(b) == 0 {
		t.Fatal("the link's target changed", err)
	}
	// A spool directory that is a link is not drained.
	link := filepath.Join(t.TempDir(), "spool")
	must(os.Symlink(dir, link))
	if p := NewDrainer(link, f).Pass(context.Background()); p.Err == nil {
		t.Fatal("a linked spool directory was drained")
	}
}

func TestSpoolPassBound(t *testing.T) {
	t.Parallel()
	// In a bubble only a sleep moves the clock, so the files' own time does
	// not end the pass by PassTime before PassEntries (TestSpoolPassTime).
	synctest.Test(t, spoolPassBound)
}

func spoolPassBound(t *testing.T) {
	dir := spool(t)
	for i := range PassEntries + 10 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032x.json", i)), []byte(`{}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f := newFake()
	if p := NewDrainer(dir, f).Pass(context.Background()); p.Applied != PassEntries {
		t.Fatalf("pass %+v", p)
	}
	if p := NewDrainer(dir, f).Pass(context.Background()); p.Applied != 10 || len(f.reports) != PassEntries+10 {
		t.Fatalf("pass %+v", p)
	}
}

// A report published while Run waits.
func TestSpoolTimerOnly(t *testing.T) {
	t.Parallel()
	dir := spool(t)
	f := newFake()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); Run(ctx, dir, f, 20*time.Millisecond, nil) }()
	if err := Publish(dir, "x:s1", []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		n := len(f.reports)
		f.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the timer did not drain the report")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
}

// A ledger error with every refused kind (a bad name, a link, an oversized
// report, a stale temporary file, an invalid flag), then a repeat pass.
func TestSpoolRefusalCommitsBeforeRemoval(t *testing.T) {
	t.Parallel()
	dir := spool(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(`{}`), 0600))
	must(os.Symlink(filepath.Join(t.TempDir(), "x"), filepath.Join(dir, fmt.Sprintf("%032x.json", 1))))
	must(os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032x.json", 2)), make([]byte, MaxFile+1), 0600))
	temp := filepath.Join(dir, "tmp-"+fmt.Sprintf("%032x", 3))
	must(os.WriteFile(temp, []byte(`{}`), 0600))
	old := time.Now().Add(-2 * TempAge)
	must(os.Chtimes(temp, old, old))
	must(os.WriteFile(filepath.Join(dir, FlagName("x:s1")), []byte("x:other"), 0600))
	f := newFake()
	f.fail = errors.New("ledger down")
	for range len(names(t, dir)) {
		if p := NewDrainer(dir, f).Pass(context.Background()); p.Err == nil || p.Refused != 0 {
			t.Fatalf("a refusal on a ledger error: %+v", p)
		}
	}
	if len(names(t, dir)) != 5 || len(f.seen) != 0 {
		t.Fatalf("removed before the count: %v", names(t, dir))
	}
	f.fail = nil
	if p := NewDrainer(dir, f).Pass(context.Background()); p.Err != nil || p.Refused != 5 || len(names(t, dir)) != 0 {
		t.Fatalf("pass %+v, left %v", p, names(t, dir))
	}
	if f.counts[CountHostile] != 3 || f.counts[CountStaleTemp] != 1 || f.counts[CountInvalidFlag] != 1 {
		t.Fatalf("counts %v", f.counts)
	}
	// A crash after the count and before the removal: the same entry again
	// counts nothing and is removed.
	must(os.WriteFile(filepath.Join(dir, "notes.txt"), []byte(`{}`), 0600))
	if p := NewDrainer(dir, f).Pass(context.Background()); p.Refused != 1 || f.counts[CountHostile] != 3 || len(names(t, dir)) != 0 {
		t.Fatalf("a replay %+v %v", p, f.counts)
	}
	if got := settled(strings.Repeat("n", 255)); len(got) > 128 || got != settled(strings.Repeat("n", 255)) {
		t.Fatalf("settled name %q", got)
	}
}

// A pass between the flag's write and its rename.
func TestSpoolFlagIsWholeWhenVisible(t *testing.T) {
	dir := spool(t)
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032x.json", 0)), make([]byte, MaxBytes-10), 0600); err != nil {
		t.Fatal(err)
	}
	f := newFake()
	// The big report is refused first, so the staged pass sees the flag's
	// publication alone.
	NewDrainer(dir, f).Pass(context.Background())
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032x.json", 1)), make([]byte, MaxBytes-10), 0600); err != nil {
		t.Fatal(err)
	}
	var staged Pass
	beforeRename = func() { staged = NewDrainer(dir, f).Pass(context.Background()) }
	t.Cleanup(func() { beforeRename = func() {} })
	if err := Publish(dir, "x:s1", []byte(`{"a":1,"b":2}`)); !errors.Is(err, ErrFull) {
		t.Fatal(err)
	}
	beforeRename = func() {}
	if staged.Applied != 0 || f.counts[CountInvalidFlag] != 0 || len(f.losses) != 0 {
		t.Fatalf("a pass during the publication: %+v, %v", staged, f.counts)
	}
	b, err := os.ReadFile(filepath.Join(dir, FlagName("x:s1")))
	if err != nil || string(b) != "x:s1" {
		t.Fatalf("flag %q %v", b, err)
	}
	NewDrainer(dir, f).Pass(context.Background())
	if f.losses[FlagName("x:s1")] != "x:s1" {
		t.Fatalf("losses %v", f.losses)
	}
}

// Slow applies, on the bubble's clock: only they take time.
func TestSpoolPassTime(t *testing.T) {
	t.Parallel()
	synctest.Test(t, spoolPassTime)
}

func spoolPassTime(t *testing.T) {
	dir := spool(t)
	for i := range 8 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032x.json", i)), []byte(`{}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f := newFake()
	f.delay = PassTime * 2 / 5 // the third entry starts before the budget ends and runs past it
	start := time.Now()
	p := NewDrainer(dir, f).Pass(context.Background())
	took := time.Since(start)
	if p.Err != nil || p.Applied != 3 || p.Left != 5 || took != 3*f.delay {
		t.Fatalf("pass %+v in %s", p, took)
	}
}

// pinned fills dir with n non-empty directories whose names sort before
// every spool name: refused, counted, and never removable by a pass.
func pinned(t *testing.T, dir string, n int) {
	t.Helper()
	for i := range n {
		sub := filepath.Join(dir, fmt.Sprintf("!pin-%03d", i))
		if err := os.Mkdir(sub, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, "x"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func publishN(t *testing.T, dir string, n int) {
	t.Helper()
	for i := range n {
		if err := Publish(dir, "x:s1", []byte(fmt.Sprintf(`{"n":%d}`, i))); err != nil {
			t.Fatal(err)
		}
	}
}

// 256 directories that cannot be removed fill the first selection.
func TestSpoolRetainedEntriesDoNotStarve(t *testing.T) {
	t.Parallel()
	synctest.Test(t, spoolRetainedEntries)
}

func spoolRetainedEntries(t *testing.T) {
	dir := spool(t)
	pinned(t, dir, PassEntries)
	publishN(t, dir, 16)
	f := newFake()
	d := NewDrainer(dir, f)
	if p := d.Pass(context.Background()); p.Err != nil || p.Refused != 0 || p.Kept != PassEntries || p.Problem == nil {
		t.Fatalf("first pass %+v", p)
	}
	if p := d.Pass(context.Background()); p.Err != nil || p.Applied != 16 || len(f.reports) != 16 {
		t.Fatalf("second pass %+v, %d reports", p, len(f.reports))
	}
	if p := d.Pass(context.Background()); p.Err != nil || p.Kept != PassEntries || f.counts[CountHostile] != PassEntries {
		t.Fatalf("a pass from the start again %+v, counts %v", p, f.counts)
	}
}

// A report behind an unreadable entry.
func TestSpoolUnreadableEntryIsKept(t *testing.T) {
	t.Parallel()
	dir := spool(t)
	first := filepath.Join(dir, fmt.Sprintf("%032x.json", 1))
	second := filepath.Join(dir, fmt.Sprintf("%032x.json", 2))
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(first, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(first); err == nil {
		t.Skip("the test runs with a user that reads a file of mode 000")
	}
	f := newFake()
	d := NewDrainer(dir, f)
	p := d.Pass(context.Background())
	if p.Err != nil || p.Applied != 1 || p.Kept != 1 || p.Problem == nil || f.reports[filepath.Base(second)] == nil {
		t.Fatalf("pass %+v", p)
	}
	if err := os.Chmod(first, 0600); err != nil {
		t.Fatal(err)
	}
	if p := d.Pass(context.Background()); p.Err != nil || p.Applied != 1 || len(names(t, dir)) != 0 {
		t.Fatalf("after the mode is back %+v, left %v", p, names(t, dir))
	}
}

// A Drainer made after a restart, with retained entries.
func TestSpoolRestartInTheMiddle(t *testing.T) {
	t.Parallel()
	synctest.Test(t, spoolRestartInTheMiddle)
}

func spoolRestartInTheMiddle(t *testing.T) {
	dir := spool(t)
	pinned(t, dir, PassEntries)
	publishN(t, dir, 8)
	f := newFake()
	NewDrainer(dir, f).Pass(context.Background())
	restarted := NewDrainer(dir, f)
	if p := restarted.Pass(context.Background()); p.Applied != 0 || p.Kept != PassEntries {
		t.Fatalf("the restarted drainer's first pass %+v", p)
	}
	if p := restarted.Pass(context.Background()); p.Applied != 8 || f.counts[CountHostile] != PassEntries {
		t.Fatalf("the restarted drainer's second pass %+v, counts %v", p, f.counts)
	}
}

// Young, old and future-dated reports whose session or load is not
// registered yet.
func TestSpoolReportWait(t *testing.T) {
	t.Parallel()
	dir := spool(t)
	for range 3 {
		if err := Publish(dir, "x:s1", []byte(`{"tokens":{}}`)); err != nil {
			t.Fatal(err)
		}
	}
	f := newFake()
	f.unregistered = true
	d := NewDrainer(dir, f)
	for range 2 {
		if p := d.Pass(context.Background()); p.Err != nil || p.Kept != 3 || p.Applied != 0 || p.Refused != 0 || len(names(t, dir)) != 3 {
			t.Fatalf("young reports: %+v, spool %v", p, names(t, dir))
		}
	}
	if len(f.reports) != 0 || len(f.counts) != 0 || f.held != 6 {
		t.Fatalf("a kept report was settled: %+v", f)
	}
	if entries, _, _ := measure(dir); entries != 3 {
		t.Fatalf("kept entries count in the bounds: %d", entries)
	}
	// One file is old, one says a time in the future: neither is young.
	list := names(t, dir)
	old, future := time.Now().Add(-ReportWait-time.Second), time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(dir, list[0]), old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(dir, list[1]), future, future); err != nil {
		t.Fatal(err)
	}
	if p := d.Pass(context.Background()); p.Applied != 2 || p.Kept != 1 || len(names(t, dir)) != 1 || len(f.reports) != 2 {
		t.Fatalf("after the wait: %+v, spool %v", p, names(t, dir))
	}
	// The session registers: the young one is applied at the next pass.
	f.unregistered = false
	if p := d.Pass(context.Background()); p.Applied != 1 || len(names(t, dir)) != 0 || len(f.reports) != 3 {
		t.Fatalf("after the registration: %+v", p)
	}
}

// Also in a full spool.
func TestSpoolPublishLostAny(t *testing.T) {
	t.Parallel()
	dir := spool(t)
	for i := 0; i < MaxEntries; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032x.json", i)), []byte(`{}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := PublishLostAny(dir); err != nil {
			t.Fatal(err)
		}
	}
	if list := names(t, dir); len(list) != MaxEntries+1 || !slices.Contains(list, LostAny) {
		t.Fatalf("spool has %d entries", len(list))
	}
	f := newFake()
	d := NewDrainer(dir, f)
	for range 4 {
		d.Pass(context.Background())
	}
	if session, ok := f.losses[LostAny]; !ok || session != "" || len(names(t, dir)) != 0 {
		t.Fatalf("losses %+v, left %d", f.losses, len(names(t, dir)))
	}
}
