package permissions

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeFS answers reads and statfs from tables and records the reads; a
// path in block waits until its channel closes.
type fakeFS struct {
	mu       sync.Mutex
	errs     map[string]error
	network  map[string]bool
	statErrs map[string]error
	block    map[string]chan struct{}
	read     []string
}

func (f *fakeFS) Read(dir string) error {
	f.mu.Lock()
	f.read = append(f.read, dir)
	wait := f.block[dir]
	f.mu.Unlock()
	if wait != nil {
		<-wait
	}
	return f.errs[dir]
}

func (f *fakeFS) IsNetwork(root string) (bool, error) {
	if wait := f.block["statfs:"+root]; wait != nil {
		<-wait
	}
	return f.network[root], f.statErrs[root]
}

func (f *fakeFS) reads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.read)
}

// Each use lands in its protected folder. A read that names no folder
// reads none: a used one is not checked. A checked used folder is read (a
// denied read is denied, another failure unreadable), an unused one only
// when named; a later unasked read shows the last check.
func TestCheckPlacesUsesAndReadsOnlyUsedFolders(t *testing.T) {
	home := "/Users/o"
	f := &fakeFS{errs: map[string]error{
		home + "/Documents": &fs.PathError{Op: "open", Path: home + "/Documents", Err: syscall.EPERM},
		"/Volumes/share":    errors.New("stale handle"),
	}, network: map[string]bool{"/Volumes/share": true}}
	uses := []Use{
		{Path: home + "/Documents/Projects/repo/.git", Why: "repository"},
		{Path: home + "/Documents/Projects/repo/", Why: "workspace"},
		{Path: home + "/Documents/Projects/Scripts", Why: "service PATH entry"},
		{Path: home + "/Downloads/tools", Why: "service PATH entry"},
		{Path: home + "/Downloads/tools", Why: "service PATH entry"},
		{Path: home + "/DesktopNot/x", Why: "workspace"},
		{Path: "/Volumes/share/code", Why: "workspace"},
		{Path: "/Volumes/local/code", Why: "workspace"},
	}
	c := NewChecker(f)
	got := c.Check(context.Background(), home, uses, nil)
	if len(f.reads()) != 0 {
		t.Fatalf("an unasked read read %v", f.reads())
	}
	if got[1].State != NotChecked || len(got[1].Uses) != 3 || got[0].State != NotUsed || got[3].State != NotChecked {
		t.Fatalf("unasked: %+v", got)
	}
	all := []string{home + "/Desktop", home + "/Documents", home + "/Downloads", "/Volumes/share", "/Volumes/local"}
	got = c.Check(context.Background(), home, uses, all)
	by := map[string]Folder{}
	for _, g := range got {
		by[g.Name] = g
	}
	if len(got) != 4 || by["Desktop"].State != Allowed || len(by["Desktop"].Uses) != 0 {
		t.Fatalf("folders: %+v", got)
	}
	if d := by["Documents"]; d.State != Denied || len(d.Uses) != 3 || d.Pane != PaneDocuments || d.Uses[1].Path != home+"/Documents/Projects/repo" {
		t.Fatalf("documents: %+v", d)
	}
	if d := by["Downloads"]; d.State != Allowed || len(d.Uses) != 1 {
		t.Fatalf("downloads: %+v", d)
	}
	if v := by["Network volume share"]; v.State != Unreadable || v.Detail != "stale handle" || v.Path != "/Volumes/share" || len(v.Uses) != 1 {
		t.Fatalf("network: %+v", v)
	}
	read := f.reads()
	slices.Sort(read)
	if !slices.Equal(read, []string{"/Users/o/Desktop", "/Users/o/Documents", "/Users/o/Downloads", "/Volumes/share"}) {
		t.Fatalf("read %v", read)
	}
	if again := c.Check(context.Background(), home, uses, nil); again[0].State != Allowed || again[1].State != Denied || again[2].State != Allowed ||
		again[3].Detail != "stale handle" || len(f.reads()) != 4 {
		t.Fatalf("after the check: %+v read %v", again, f.reads())
	}
	// No network volume in use: one row, never read.
	f = &fakeFS{}
	got = NewChecker(f).Check(context.Background(), home, nil, []string{"/Volumes/share"})
	if len(got) != 4 || got[3].Name != "Network volumes" || got[3].State != NotUsed || len(f.reads()) != 0 {
		t.Fatalf("nothing used: %+v read %v", got, f.reads())
	}
}

// A folder read that outlives the read's context is waiting (macOS may be
// asking the owner), a statfs that does is unreadable, and a later read
// reports either at once rather than start another or wait again; a
// statfs failure keeps its detail. An unasked read reports a running
// check as waiting without a read of its own.
func TestChecksAreBoundedAndNeverPileUp(t *testing.T) {
	home := "/Users/o"
	stuck := make(chan struct{})
	f := &fakeFS{block: map[string]chan struct{}{home + "/Documents": stuck, "statfs:/Volumes/slow": stuck},
		statErrs: map[string]error{"/Volumes/gone": errors.New("statfs /Volumes/gone: no such file or directory")}}
	c := NewChecker(f)
	uses := []Use{{Path: home + "/Documents/repo", Why: "workspace"}, {Path: "/Volumes/gone/x", Why: "workspace"},
		{Path: "/Volumes/slow/y", Why: "workspace"}}
	for i := range 3 {
		// The first read waits out its budget; later ones answer at once.
		budget := 50 * time.Millisecond
		if i > 0 {
			budget = time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		start := time.Now()
		check := []string{home + "/Documents"}
		if i == 2 {
			check = nil
		}
		got := c.Check(ctx, home, uses, check)
		cancel()
		if time.Since(start) > 5*time.Second {
			t.Fatalf("read %d: a stuck check held the read", i)
		}
		by := map[string]Folder{}
		for _, g := range got {
			by[g.Name] = g
		}
		if d := by["Documents"]; d.State != Waiting || d.Detail != "macOS may be asking you on screen; answer it, then read again" {
			t.Fatalf("documents: %+v", d)
		}
		if v := by["Volume gone"]; v.State != Unreadable || !strings.Contains(v.Detail, "no such file") {
			t.Fatalf("statfs error: %+v", got)
		}
		if v := by["Volume slow"]; v.State != Unreadable || v.Detail != "the check did not finish in time" {
			t.Fatalf("slow statfs: %+v", got)
		}
	}
	if n := len(f.reads()); n != 1 {
		t.Fatalf("%d reads of a stuck folder: checks piled up", n)
	}
	close(stuck)
	// Once it ends, the next read checks again.
	deadline := time.Now().Add(20 * time.Second)
	for {
		c.mu.Lock()
		n := len(c.inflight)
		c.mu.Unlock()
		if n == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	got := c.Check(context.Background(), home, uses, []string{home + "/Documents"})
	if got[1].State != Allowed || len(f.reads()) != 2 {
		t.Fatalf("after: %+v %v", got[1], f.reads())
	}
}

func TestPathUses(t *testing.T) {
	got := PathUses("/usr/bin:relative:/Users/o/Documents/Scripts::")
	if len(got) != 2 || got[1].Path != "/Users/o/Documents/Scripts" || got[1].Why != "service PATH entry" {
		t.Fatalf("%+v", got)
	}
}

// The real reader reads an entry and reports a permission failure as
// fs.ErrPermission.
func TestDiskRead(t *testing.T) {
	dir := t.TempDir()
	if err := (Disk{}).Read(dir); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	if os.Geteuid() != 0 {
		if err := (Disk{}).Read(locked); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("locked: %v", err)
		}
	}
	if network, err := (Disk{}).IsNetwork(dir); err != nil || network {
		t.Fatalf("a temporary directory: network %v, %v", network, err)
	}
	if _, err := (Disk{}).IsNetwork(filepath.Join(dir, "absent")); runtime.GOOS == "darwin" && (err == nil || !strings.Contains(err.Error(), "absent")) {
		t.Fatalf("statfs of a missing path: %v", err)
	}
}
