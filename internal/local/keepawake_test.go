package local

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/awake"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// The keep-awake child follows the setting through the daemon. The child
// is a fake caffeinate.
func TestKeepAwakeThroughTheDaemon(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cuejack-awake-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshLedger(t, dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fake, starts := filepath.Join(dir, "caffeinate"), filepath.Join(dir, "starts")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho $$ >> "+starts+"\nexec sleep 600\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	running := func() (started, alive int) {
		b, _ := os.ReadFile(starts)
		for _, line := range strings.Fields(string(b)) {
			started++
			if pid, _ := strconv.Atoi(line); pid > 0 && syscall.Kill(pid, 0) == nil {
				alive++
			}
		}
		return started, alive
	}
	on := true
	stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error {
		return ServeWithOptions(ctx, dir, ready, Options{Config: host.ProfilesConfig(plugins, []host.Profile{fakeProfile}),
			KeepAwake: &awake.Options{Command: fake, Supported: &on, Poll: 20 * time.Millisecond}})
	})
	owner, agent := NewClient(dir, service.Owner), NewClient(dir, service.Agent)
	defer owner.Close()
	defer agent.Close()
	ctx := context.Background()
	state := func() awake.View {
		st, err := owner.Status(ctx, service.StatusRequest{})
		if err != nil || st.KeepAwake == nil {
			t.Fatalf("status: %v %+v", err, st.KeepAwake)
		}
		return *st.KeepAwake
	}
	waitFor := func(want awake.View, started, alive int) {
		t.Helper()
		testenv.Eventually(t, want.Setting+" "+want.State, 5*time.Second, func() bool {
			s, a := running()
			return state() == want && s == started && a == alive
		})
	}
	patch := func(value string) {
		s, err := owner.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if s, err = owner.UpdateSettings(ctx, service.SettingsPatch{Revision: &s.Revision, KeepAwake: &value}); err != nil || s.KeepAwake != value {
			t.Fatalf("patch %s: %+v %v", value, s, err)
		}
	}
	waitFor(awake.View{Setting: awake.OnPower, State: awake.Holding}, 1, 1)
	patch(task.KeepAwakeOff)
	waitFor(awake.View{Setting: awake.SettingOff, State: awake.Off}, 1, 0)
	if s, err := agent.Settings(ctx); err != nil || s.KeepAwake != "" {
		t.Fatalf("agent settings show keepAwake: %+v %v", s, err)
	}
	patch(task.KeepAwakeOnPower)
	waitFor(awake.View{Setting: awake.OnPower, State: awake.Holding}, 2, 1)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if started, alive := running(); started != 2 || alive != 0 {
		t.Fatalf("after the daemon stopped: %d started, %d alive", started, alive)
	}
}
