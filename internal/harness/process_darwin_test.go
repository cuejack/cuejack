package harness

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// A start is compared string-equal with what Claude Code and an earlier ps
// wrote, so the kernel's table must give the text of ps.
func TestProcessStartIsTheTextOfPS(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, pid := range []int{1, os.Getppid(), os.Getpid()} {
		cmd := exec.Command("/bin/ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
		cmd.Env = []string{"LC_ALL=C", "TZ=UTC"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		want := strings.TrimSpace(string(out))
		got, err := ProcessStart(ctx, pid)
		if err != nil || got != want {
			t.Errorf("pid %d: %q, %v; ps says %q", pid, got, err, want)
		}
		if CheckProcess(ctx, pid, want) != ProcessSame || CheckProcess(ctx, pid, "Mon Jan  1 00:00:00 2001") != ProcessGone {
			t.Errorf("pid %d: the check does not follow its start", pid)
		}
	}
	gone := exec.Command("/usr/bin/true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	if got, err := ProcessStart(ctx, gone.Process.Pid); err == nil {
		t.Errorf("an ended process has the start %q", got)
	}
}
