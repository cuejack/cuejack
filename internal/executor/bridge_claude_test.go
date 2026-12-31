package executor_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The fake adapter merges the option servers as claude-agent-acp does.
func TestClaudeBridgeIsAnAlwaysLoadOption(t *testing.T) {
	e := sleepEnv(t, 2, "FAKE_ACP_RESUME=1")
	tk := e.delegate("hello")
	e.wait(tk, "no report", state("input-required/no-report"))
	e.eventually("the adapter asleep", func() bool { return count(e.hostDir(tk), host.RecAdapterSleep) == 1 })
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "go on\nfake:report"}); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "completed", state(task.Completed))
	b, _ := os.ReadFile(filepath.Join(e.agent, "servers.log"))
	want := "session/new acp= options=cuejack_executor+alwaysLoad\nsession/resume acp= options=cuejack_executor+alwaysLoad"
	if got := strings.TrimSpace(string(b)); got != want {
		t.Fatalf("servers.log:\n%s\nwant:\n%s", got, want)
	}
}
