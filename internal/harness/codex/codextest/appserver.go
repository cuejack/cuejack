// Package codextest is a scripted stdio `codex app-server` for tests only:
// enough of it to answer initialize and thread/delete. Threads are the fake
// ACP agent's session files: State/<id>.json (live) and
// State/archived/<id>.json (archived), State being FAKE_ACP_STATE.
//
// thread/delete appends {threadId, codexHome, args} as a JSON line to
// State/codex-deletes.log, then follows FAKE_CODEX_DELETE: unset removes the
// thread's file, live or archived, and answers {} (an unknown thread is
// Codex's -32600 "thread not found: <id>"); "error" answers -32603; "hang"
// never answers; "error-then-hang" answers the first call of the log with
// the error and hangs on later ones; "barrier" holds each call until
// State/codex-release exists, then deletes.
package codextest

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// IsAppServer reports whether this process was started as `... app-server`.
func IsAppServer() bool { return len(os.Args) > 1 && os.Args[len(os.Args)-1] == "app-server" }

// Main serves stdin until it closes, then exits.
func Main() {
	state := os.Getenv("FAKE_ACP_STATE")
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for in.Scan() {
		var req struct {
			ID     *int64          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &req) != nil {
			os.Exit(4)
		}
		if req.ID == nil {
			continue
		}
		result, failure := any(map[string]any{}), map[string]any(nil)
		if req.Method == "thread/delete" {
			var p struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			log := filepath.Join(state, "codex-deletes.log")
			mode := os.Getenv("FAKE_CODEX_DELETE")
			if mode == "error-then-hang" {
				mode = "hang"
				if b, _ := os.ReadFile(log); len(b) == 0 {
					mode = "error"
				}
			}
			line, _ := json.Marshal(map[string]any{"threadId": p.ThreadID, "codexHome": os.Getenv("CODEX_HOME"), "args": os.Args[1:]})
			appendLine(log, string(line))
			switch mode {
			case "hang":
				continue
			case "barrier":
				// Held until State/codex-release exists (up to 60 s).
				for i := 0; i < 3000; i++ {
					if _, err := os.Stat(filepath.Join(state, "codex-release")); err == nil {
						break
					}
					time.Sleep(20 * time.Millisecond)
				}
				failure = remove(state, p.ThreadID)
			case "error":
				failure = map[string]any{"code": -32603, "message": "failed to delete thread: disk full canary-Cd7e-token"}
			default:
				failure = remove(state, p.ThreadID)
			}
		}
		reply := map[string]any{"id": *req.ID}
		if failure != nil {
			reply["error"] = failure
		} else {
			reply["result"] = result
		}
		b, _ := json.Marshal(reply)
		fmt.Println(string(b))
	}
	os.Exit(0)
}

func remove(state, id string) map[string]any {
	if id == "" || filepath.Base(id) != id {
		return map[string]any{"code": -32600, "message": "invalid thread id: " + id}
	}
	for _, p := range []string{filepath.Join(state, id+".json"), filepath.Join(state, "archived", id+".json")} {
		err := os.Remove(p)
		if err == nil {
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return map[string]any{"code": -32603, "message": err.Error()}
		}
	}
	return map[string]any{"code": -32600, "message": "thread not found: " + id}
}

func appendLine(path, line string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintln(f, line)
		f.Close()
	}
}
