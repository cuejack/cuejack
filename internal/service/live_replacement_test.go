package service

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/task"
)

// A spare's sighted process dies and another live process holds its id. A scan
// that cannot prove no holder (an incomparable start, a partial record, a
// record past the bound) gives no ProcessGone; a newer sighting, a
// registration, a report or a bound call before the release keeps the waiter.
func TestLiveReplacementCannotBeReleased(t *testing.T) {
	for _, mode := range []string{"checked record", "uncomparable start", "incomplete record", "cut record", "resumed before release", "new sighting before release", "report before release", "MCP before release"} {
		t.Run(mode, func(t *testing.T) {
			f := newEndEvidenceFixture(t)
			const native = "spare"
			child := func() (string, string, func()) {
				t.Helper()
				cmd := exec.Command("sleep", "600")
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				stop := func() {
					if cmd.ProcessState == nil {
						cmd.Process.Kill()
						cmd.Wait()
					}
				}
				t.Cleanup(stop)
				start, err := harness.ProcessStart(f.ctx, cmd.Process.Pid)
				if err != nil {
					t.Fatal(err)
				}
				return strconv.Itoa(cmd.Process.Pid), start, stop
			}
			pid, start, stop := child()
			dir := filepath.Dir(f.record)
			file := func(pid string) string { return filepath.Join(dir, pid+".json") }
			write := func(pid, start, session string) {
				t.Helper()
				n, err := strconv.Atoi(pid)
				if err != nil {
					t.Fatal(err)
				}
				b, _ := json.Marshal(map[string]any{"pid": n, "procStart": start, "sessionId": session, "version": "2.1.327", "pidDomain": "darwin", "status": "idle"})
				if err := os.WriteFile(file(pid), b, 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(pid, start, native)
			var parentAddress claude.Address
			if err := json.Unmarshal(f.address, &parentAddress); err != nil {
				t.Fatal(err)
			}
			addr, _ := json.Marshal(claude.Address{TranscriptPath: filepath.Join(filepath.Dir(parentAddress.TranscriptPath), native+".jsonl")})
			req := WaiterRequest{Originator: "claude:" + native, Waiter: "same-load", Cwd: "/", Address: addr}
			register := func() {
				t.Helper()
				if _, err := f.svc.RegisterWaiter(f.ctx, Agent, req); err != nil {
					t.Fatal(err)
				}
			}
			read := func() task.Agent {
				t.Helper()
				rows, err := f.store.AgentsOf(f.ctx, req.Originator)
				if err != nil || len(rows) != 1 {
					t.Fatal(rows, err)
				}
				return rows[0]
			}
			pass := func() {
				t.Helper()
				list, err := f.svc.Agents(f.ctx, Owner, AgentsRequest{Scope: ScopeMachine})
				if err != nil {
					t.Fatal(err)
				}
				for _, row := range list.Agents {
					if row.Handle == read().Handle {
						t.Fatal("untried spare was listed", row)
					}
				}
			}
			register()
			pass()
			before := read()
			if len(before.Sighting) == 0 || !before.Untried() {
				t.Fatal(before)
			}
			stop()

			next, nextStart, _ := child()
			write(next, nextStart, native)
			switch mode {
			case "uncomparable start":
				at, err := time.Parse(time.ANSIC, nextStart)
				if err != nil {
					t.Fatal(err)
				}
				write(next, at.Format(time.RFC3339), native)
			case "incomplete record":
				text := []byte(fmt.Sprintf(`{"pid":%s,"sessionId":"%s","procStart":`, next, native))
				if err := os.WriteFile(file(next), text, 0600); err != nil {
					t.Fatal(err)
				}
			case "cut record":
				for i := 0; i < 256; i++ {
					n := strconv.Itoa(1000000000 + i)
					if filepath.Base(file(n)) >= filepath.Base(file(next)) {
						t.Fatal("fixture would not cut the replacement")
					}
					write(n, start, "other")
				}
			case "resumed before release", "new sighting before release", "report before release", "MCP before release":
				if err := os.Remove(file(next)); err != nil {
					t.Fatal(err)
				}
				*f.p.during = func() {
					switch mode {
					case "resumed before release":
						write(next, nextStart, native)
						register()
					case "new sighting before release":
						write(next, nextStart, native)
						pass()
						fresh := read()
						var sight struct {
							PID int `json:"pid"`
						}
						if err := json.Unmarshal(fresh.Sighting, &sight); err != nil || strconv.Itoa(sight.PID) != next || fresh.Incarnation != before.Incarnation {
							t.Fatalf("replacement was not positively sighted under the same incarnation: %+v %v", fresh, err)
						}
					case "report before release":
						out, err := f.svc.Observe(f.ctx, Agent, ObserveRequest{Originator: req.Originator, Waiter: req.Waiter, Seq: 1, Activity: json.RawMessage(`{"state":"working","turnId":"first"}`)})
						if err != nil || !out.Recorded || !read().Turned {
							t.Fatal(out, err)
						}
					case "MCP before release":
						out, err := f.svc.RecordMCP(f.ctx, Agent, MCPRequest{Originator: req.Originator, Era: EraModern})
						if err != nil || !out.Recorded || !read().Turned {
							t.Fatal(out, err)
						}
					}
				}
			}
			pass()
			after := read()
			p, _ := strconv.Atoi(next)
			if got := harness.CheckProcess(f.ctx, p, nextStart); got != harness.ProcessSame {
				t.Fatal("replacement process is no longer live", got)
			}
			t.Logf("before=%d after=%d released=%t turned=%t", before.Incarnation, after.Incarnation, after.ReleasedAt != "", after.Turned)
			if after.State != task.AgentActive || after.ReleasedAt != "" {
				t.Errorf("sighted process died but a live replacement with the same native session was released")
			}
			if mode != "resumed before release" && mode != "report before release" && mode != "MCP before release" {
				if mode == "cut record" {
					for i := 0; i < 256; i++ {
						if err := os.Remove(file(strconv.Itoa(1000000000 + i))); err != nil {
							t.Fatal(err)
						}
					}
				}
				write(next, nextStart, native)
				register()
				pass()
				revived := read()
				if revived.Handle != before.Handle || revived.State != task.AgentActive || !revived.Untried() || revived.ReleasedAt != "" || len(revived.Sighting) == 0 {
					t.Fatalf("replacement registration did not restore the hidden row: %+v", revived)
				}
			}
		})
	}
}
