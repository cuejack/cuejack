package host_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/testenv"
)

// spoolFiles lists the session's spool files.
func (e *env) spoolFiles() []string {
	got, _ := filepath.Glob(filepath.Join(e.dir, files.SpoolDir, "sp_*"))
	return got
}

// attach writes two files the fake agent attaches to its report.
func (e *env) attach() string {
	in := filepath.Join(e.root, "in")
	os.MkdirAll(in, 0o700)
	var paths []string
	for _, n := range []string{"a.txt", "b.txt"} {
		p := filepath.Join(in, n)
		if err := os.WriteFile(p, []byte("file "+n), 0o600); err != nil {
			e.t.Fatal(err)
		}
		paths = append(paths, p)
	}
	return "fake:report fake:files=" + strings.Join(paths, ",")
}

// A crash at each step of a report with files: after a
// spool file is synced and before its record, the restarted host removes
// it and the bridge stores the files again, so the report is recorded once
// with files it holds; after the record, the files stay until the daemon
// imports it, and hello names them.
func TestCrashAtEachSpoolStep(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"spool", host.RecReport} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, func(s *host.Spec) { s.DrainMillis, s.RecoveryMillis = 100, 5000 })
			e.start("CUEJACK_TEST_CRASH_AT=" + at)
			_, _ = e.prompt("task-1", "att-1", "nonce-crash-1", e.attach())
			e.waitStopped()
			// The crash came at its step: one synced spool file and no
			// report, or the report and both files.
			want := map[string][2]int{"spool": {1, 0}, host.RecReport: {2, 1}}[at]
			if got := [2]int{len(e.spoolFiles()), e.count(host.RecReport)}; got != want {
				t.Fatalf("at the crash: spool files and reports %v, want %v\n%s", got, want, e.dump())
			}
			e.start()
			v := settled(e)
			if v.ReportSeq == 0 || e.count(host.RecReport) != 1 {
				t.Fatalf("turn = %+v\n%s", v, e.dump())
			}
			var rep struct {
				Report host.Report `json:"report"`
			}
			for _, r := range e.records() {
				if r.Type == host.RecReport {
					if err := json.Unmarshal(r.Data, &rep); err != nil {
						t.Fatal(err)
					}
				}
			}
			if len(rep.Report.Files) != 2 || rep.Report.Files[0].Name != "a.txt" || rep.Report.Files[1].Name != "b.txt" {
				t.Fatalf("report files = %+v", rep.Report.Files)
			}
			// Exactly the files the record names are in the spool.
			named := map[string]bool{rep.Report.Files[0].ID: true, rep.Report.Files[1].ID: true}
			e.eventually("the spool holds the named files only", func() bool {
				left := e.spoolFiles()
				return len(left) == 2 && named[filepath.Base(left[0])] && named[filepath.Base(left[1])]
			})
			h, err := e.hello()
			if err != nil || len(h.Spooled) != 2 || h.Spooled[rep.Report.Files[0].ID] != v.ReportSeq {
				t.Fatalf("hello spooled = %+v %v", h.Spooled, err)
			}
		})
	}
}

// A report or send that names a spool file this host does not hold is
// refused, and a call that records nothing leaves no spool file.
func TestUnheldSpoolFileIsRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-spool-1", "hello")
	var sp files.Spooled
	if err := e.call(host.MethodSpool, host.SpoolParams{Incarnation: "inc_test", Name: "x.txt", Data: []byte("x")}, &sp); err != nil {
		t.Fatal(err)
	}
	fake := sp
	fake.ID = "sp_000000000000000000000000"
	err := e.call(host.MethodReport, host.ReportParams{Incarnation: "inc_test", Report: host.Report{AttemptID: "att-1", Outcome: "succeeded", Summary: "s",
		Files: []files.Spooled{sp, fake}}}, nil)
	if rpcCode(err) != host.CodeSpoolLost {
		t.Fatalf("err = %v", err)
	}
	if left := e.spoolFiles(); len(left) != 0 {
		t.Fatalf("the refused call left %v", left)
	}
}

// A report with files refused for a held followUp records
// nothing and leaves no spool file; the next call stores its files again
// and is recorded with them.
func TestHeldFollowUpWithFiles(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-follow-1", "fake:slow")
	e.phase(host.PhaseRunning)
	if v, err := e.followUp("task-1", "att-1", "msg_1", "also look at this"); err != nil || !v.Held {
		t.Fatalf("hold = %+v %v", v, err)
	}
	report := func(attempt string) error {
		var sp files.Spooled
		if err := e.call(host.MethodSpool, host.SpoolParams{Incarnation: "inc_test", Name: "shot.png", Data: []byte("png")}, &sp); err != nil {
			t.Fatal(err)
		}
		return e.call(host.MethodReport, host.ReportParams{Incarnation: "inc_test", Report: host.Report{AttemptID: attempt, Outcome: "succeeded",
			Summary: "done", Files: []files.Spooled{sp}}}, nil)
	}
	if err := report("att-1"); rpcCode(err) != host.CodeFollowUp {
		t.Fatalf("first report = %v", err)
	}
	if left := e.spoolFiles(); len(left) != 0 || e.count(host.RecReport) != 0 {
		t.Fatalf("the refused report left %v\n%s", left, e.dump())
	}
	if err := report("att-1"); err != nil {
		t.Fatalf("second report = %v", err)
	}
	if left := e.spoolFiles(); len(left) != 1 || e.count(host.RecReport) != 1 {
		t.Fatalf("after the recorded report: %v", left)
	}
}

// A host whose spool is a link does not start, and touches nothing there.
func TestHostRefusesALinkedSpool(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	outside := t.TempDir()
	kept := filepath.Join(outside, ".w-kept")
	spool := filepath.Join(e.dir, files.SpoolDir)
	if err := errors.Join(os.WriteFile(kept, []byte("x"), 0o600), os.Symlink(outside, spool)); err != nil {
		t.Fatal(err)
	}
	if err := host.Launch(e.dir, []string{e.bin, "__host", "--dir", e.dir}, append(os.Environ(), roleEnv+"=host", testenv.EnvOwned+"="+e.owned)); err != nil {
		t.Fatal(err)
	}
	e.eventually("the refusal", func() bool {
		b, _ := os.ReadFile(filepath.Join(e.dir, "host.log"))
		return strings.Contains(string(b), spool+" must be a real folder")
	})
	if _, err := os.Stat(kept); err != nil {
		t.Fatal(err)
	}
}
