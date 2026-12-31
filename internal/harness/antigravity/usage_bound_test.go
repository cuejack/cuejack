package antigravity

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/testenv"
)

// A /credits with no answer leaves the windows without credits.
func TestUsageCreditsFailureMatrix(t *testing.T) {
	goodUsage := "cat " + fixture(t, "usage.json")
	goodCredits := "cat " + fixture(t, "credits.json")
	big := "head -c 70000 /dev/zero"
	plain := "echo SYNTHETIC_R21_STDERR >&2; exit 1"
	for _, c := range []struct {
		name, usage, credits string
		good                 bool
	}{
		{"newline", "printf '\\n'; exit 1", goodCredits, false},
		{"partial_json_exit_0", "printf '%s' '{\"status\":'", goodCredits, false},
		{"stdout_over_cap", big + "; exit 1", goodCredits, false},
		{"stderr_over_cap_empty_stdout", big + " >&2; exit 1", goodCredits, false},
		{"stderr_only", plain, goodCredits, false},
		{"both_fail", plain, "printf '\\n'; exit 1", false},
		{"usage_good_credits_plain", goodUsage, plain, true},
		{"usage_good_credits_output", goodUsage, "printf '\\n'; exit 1", true},
		{"api_key_exit_2", "exit 2", goodCredits, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			stubAgy(t, "case \"$2\" in /usage) "+c.usage+";; *) "+c.credits+";; esac")
			u, err := stubbed.ReadUsage(context.Background(), "")
			if (err == nil) != c.good {
				t.Fatalf("error = %v, want good=%v", err, c.good)
			}
			if err != nil && strings.Contains(err.Error(), "SYNTHETIC_R21_STDERR") {
				t.Fatal("the error contains the stderr marker")
			}
			if c.good && (len(u.Windows) == 0 || u.Credits != nil) {
				t.Fatalf("good /usage and failed /credits = %+v", u)
			}
			if !c.good && (len(u.Windows) != 0 || u.Credits != nil) {
				t.Fatalf("failed /usage published %d windows, credits present=%v", len(u.Windows), u.Credits != nil)
			}
		})
	}
}

func TestUsageBoundAfterOutput(t *testing.T) {
	for _, c := range []struct {
		name, print, want string
		cut               bool
	}{
		{"empty", ":", "agy /usage did not answer in time and printed nothing", false},
		{"partial", "printf '%s' '{\"status\":'", "then did not end in time, not an answer Cuejack reads", false},
		{"over_cap", "head -c 70000 /dev/zero || : ", "agy /usage printed more than 64 KiB, not an answer Cuejack reads", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ready := filepath.Join(t.TempDir(), "printed")
			stubAgy(t, c.print+"; touch "+ready+"; exec sleep 30")
			bin, err := lookAgy()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan printRun, 1)
			go func() { done <- runPrint(ctx, os.Environ(), bin, "/usage") }()
			testenv.Eventually(t, "stub wrote its output", time.Second*10, func() bool { _, err := os.Stat(ready); return err == nil })
			cancel()
			r := <-done
			if !r.late || r.cut != c.cut || (len(r.out) > 0) != (c.name != "empty") {
				t.Fatalf("late=%v cut=%v stdout bytes=%d", r.late, r.cut, len(r.out))
			}
			_, err = commandData(r)
			if err == nil || !strings.HasSuffix(err.Error(), c.want) {
				t.Fatalf("late=%v cut=%v stdout bytes=%d, error=%v, want %q", r.late, r.cut, len(r.out), err, c.want)
			}
		})
	}
}

// The late run's stdout is a whole strict answer.
func TestLateOutputIsNoAnswer(t *testing.T) {
	usage, err := os.ReadFile(fixture(t, "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	helperPid := filepath.Join(t.TempDir(), "helper")
	t.Cleanup(func() {
		// The detached helper that holds stdout, by its recorded pid only.
		if b, err := os.ReadFile(helperPid); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 1 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	for _, c := range []struct {
		name, slash, print, facts string
	}{
		{"usage_answer", "/usage", "cat " + fixture(t, "usage.json"), fmt.Sprintf("printed %d bytes (one complete JSON document)", len(usage))},
		{"asl02_drain_cut_by_bound", "/credits", "cat " + fixture(t, "credits.json") +
			"; perl -e 'setpgrp(0,0); open(F, \">\", $ARGV[0]); print F $$; close F; sleep 30' " + helperPid + " &" +
			" until [ -s " + helperPid + " ]; do sleep 0.05; done", "(incomplete: the output was not read to its end)"},
		{"partial", "/usage", "printf '%s' '{\"status\":\"SYNTHETIC_R23_TEXT'", "printed 29 bytes (not one complete JSON document)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ready := filepath.Join(t.TempDir(), "printed")
			stubAgy(t, c.print+"; touch "+ready+"; exec sleep 30")
			bin, err := lookAgy()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan printRun, 1)
			go func() { done <- runPrint(ctx, os.Environ(), bin, c.slash) }()
			testenv.Eventually(t, "stub wrote its output", time.Second*10, func() bool { _, err := os.Stat(ready); return err == nil })
			cancel()
			r := <-done
			if !r.late || r.cut {
				t.Fatalf("late=%v cut=%v", r.late, r.cut)
			}
			if c.slash == "/usage" {
				_, _, _, err = parseUsage(r)
			} else {
				_, err = parseCredits(r)
			}
			// The bound has passed, so the drain may stop before it read
			// what the pipe held (procrun Drained.Wait): "incomplete" is a
			// true fact of any late run; the drain case must say it.
			facts := strings.Contains(err.Error(), c.facts+", then did not end in time") ||
				c.name != "asl02_drain_cut_by_bound" && strings.Contains(err.Error(), "(incomplete: the output was not read to its end), then did not end in time")
			if !facts || strings.Contains(err.Error(), "SYNTHETIC_R23_TEXT") {
				t.Fatalf("error = %v, want %q", err, c.facts)
			}
		})
	}
}

func TestFailureIsTypedFacts(t *testing.T) {
	other := `{"status":"SYNTHETIC_R23_TEXT"}`
	for _, c := range []struct {
		name, usage, want string
	}{
		{"exit_document", "printf '%s' '" + other + "'; exit 1", "agy /usage printed 31 bytes (one complete JSON document), then exited 1"},
		{"exit_partial", "printf '%s' '{\"SYNTHETIC_R23_TEXT'; exit 3", "agy /usage printed 20 bytes (not one complete JSON document), then exited 3"},
		{"cut", "head -c 70000 /dev/zero; exit 0", "agy /usage printed more than 64 KiB, not an answer"},
	} {
		t.Run(c.name, func(t *testing.T) {
			stubAgy(t, "case \"$2\" in /usage) "+c.usage+";; *) cat "+fixture(t, "credits.json")+";; esac")
			_, err := stubbed.ReadUsage(context.Background(), "")
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "SYNTHETIC_R23_TEXT") {
				t.Fatalf("error = %v, want %q", err, c.want)
			}
		})
	}
}
