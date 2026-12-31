package codex

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// fakeAppServerEnv makes the test binary a scripted stdio `codex
// app-server` (doorbell_test.go): it records each request's method and
// params, with its CODEX_HOME, as a JSON line in the file the variable names.
const fakeAppServerEnv = "CUEJACK_TEST_FAKE_CODEX_APP_SERVER"

// fakeSilentAddEnv makes that fake never answer thread/queue/add: an add
// whose outcome stays unknown.
const fakeSilentAddEnv = "CUEJACK_TEST_FAKE_CODEX_SILENT_ADD"

// TestMain keeps these tests away from the owner's harnesses: temporary
// HOME, CLAUDE_CONFIG_DIR and CODEX_HOME, and failing claude and codex stubs
// first on PATH.
func TestMain(m *testing.M) {
	if log := os.Getenv(fakeAppServerEnv); log != "" {
		fakeStdioAppServer(log)
		return
	}
	testenv.Main(m)
}

func fakeStdioAppServer(path string) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "app-server" {
		os.Exit(2)
	}
	out, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(3)
	}
	defer out.Close()
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var req struct {
			ID     *int           `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &req) != nil {
			os.Exit(4)
		}
		line, _ := json.Marshal(map[string]any{"method": req.Method, "params": req.Params, "codexHome": os.Getenv("CODEX_HOME"),
			"sqliteHome": os.Getenv("CODEX_SQLITE_HOME")})
		fmt.Fprintln(out, string(line))
		if req.ID == nil {
			continue
		}
		var result any = map[string]any{}
		if req.Method == "thread/queue/list" {
			result = map[string]any{"data": []any{}, "nextCursor": nil}
		}
		if req.Method == "thread/queue/add" {
			if os.Getenv(fakeSilentAddEnv) == "1" {
				continue
			}
			result = map[string]any{"queuedSubmission": map[string]any{"id": "q1"}}
		}
		reply, _ := json.Marshal(map[string]any{"id": *req.ID, "result": result})
		fmt.Println(string(reply))
	}
}

// fresh is a migrated ledger, built once per test process by task.Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

// freshPath puts a copy of a fresh ledger, with its own machine identity,
// at path and returns path.
func freshPath(t testing.TB, path string) string {
	t.Helper()
	fresh.CopyLedger(t, path)
	return path
}
