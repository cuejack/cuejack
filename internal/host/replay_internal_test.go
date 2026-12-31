package host

import (
	"encoding/json"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
)

// A synthetic peer replays two history frames; the sink holds the second one.
// It must stay history after an answer, an error answer, the stream's end,
// and a timeout that ends the wait while the reader holds the frame; the
// replay ends once the reader has ended.
func TestLoadReplayLastsWhileTheReaderHoldsIt(t *testing.T) {
	old := setupTimeout
	setupTimeout = 2 * time.Second
	defer func() { setupTimeout = old }()
	for _, mode := range []string{"answer", "error", "exit", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			j, _, err := OpenJournal(filepath.Join(dir, JournalFile))
			if err != nil {
				t.Fatal(err)
			}
			defer j.Close()
			h := &Host{plugins: plugins, dir: dir, prof: Profile{Name: "replay"}, j: j, st: NewState(), spec: Spec{Cwd: dir}}
			h.st.ACPSessionID = "s"
			p := &adapterProc{}
			h.ad = p
			out, outW := io.Pipe()
			in, inW := io.Pipe()
			defer out.Close()
			defer outW.Close()
			defer in.Close()
			defer inW.Close()
			held, release, passed, stop := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			sink := h.sink(p)
			p.client = acp.NewClient(out, inW, func(f acp.Inbound) error {
				hold := false
				if f.Update != nil {
					if text, ok := f.Update.Text(); ok && text == "held-history" {
						hold = true
						close(held)
						<-release
					}
				}
				err := sink(f)
				if hold {
					close(passed)
				}
				return err
			})
			peerDone := make(chan struct{})
			go func() {
				defer close(peerDone)
				dec, enc := json.NewDecoder(in), json.NewEncoder(outW)
				for {
					var f acp.Frame
					if dec.Decode(&f) != nil {
						return
					}
					answer := map[string]any{"jsonrpc": "2.0", "id": f.ID}
					switch f.Method {
					case acp.MethodInitialize:
						answer["result"] = map[string]any{"protocolVersion": acp.ProtocolVersion, "agentCapabilities": map[string]any{"loadSession": true}}
					case acp.MethodSessionLoad:
						for _, text := range []string{"first-history", "held-history"} {
							_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "s",
								"update": map[string]any{"sessionUpdate": "user_message_chunk", "content": acp.TextBlock(text)}}})
						}
						switch mode {
						case "answer":
							answer["result"] = map[string]any{"sessionId": "s"}
						case "error":
							answer["error"] = map[string]any{"code": -32603, "message": "load refused"}
						case "exit":
							outW.Close()
							return
						case "timeout":
							<-stop
							outW.Close()
							return
						}
					default:
						return
					}
					if enc.Encode(answer) != nil {
						return
					}
				}
			}()
			replaying := func() bool {
				h.mu.Lock()
				defer h.mu.Unlock()
				return h.replay != nil && h.replay.adapter == p
			}
			done := make(chan error, 1)
			go func() { done <- h.setupSession(p, nil, "", nil) }()
			select {
			case <-held:
			case err := <-done:
				t.Fatalf("setup returned before the held frame: %v", err)
			case <-time.After(8 * time.Second):
				t.Fatal("the load did not reach the held frame")
			}
			if !replaying() {
				t.Fatal("no replay while the reader holds history")
			}
			var setupErr error
			if mode == "timeout" {
				select {
				case setupErr = <-done:
				case <-time.After(8 * time.Second):
					t.Fatal("the setup did not reach its bound")
				}
				if !replaying() {
					t.Fatal("the timeout ended the replay while the reader holds history")
				}
				close(stop) // as stopping the failed adapter: the held frame stays read
			}
			close(release)
			select {
			case <-passed:
			case <-time.After(8 * time.Second):
				t.Fatal("the held frame did not pass")
			}
			if mode != "timeout" {
				select {
				case setupErr = <-done:
				case <-time.After(8 * time.Second):
					t.Fatal("the setup did not end")
				}
			}
			if (mode == "answer") != (setupErr == nil) {
				t.Fatalf("setup: %v", setupErr)
			}
			in.Close()
			outW.Close()
			<-p.client.Done()
			<-peerDone
			h.mu.Lock()
			_ = h.flushActivityLocked()
			_ = h.j.Sync()
			h.mu.Unlock()
			for _, rec := range readRecords(t, j) {
				if rec.Type == RecActivity {
					t.Fatalf("history was journaled as activity after %s", mode)
				}
			}
			deadline := time.Now().Add(20 * time.Second)
			for replaying() {
				if time.Now().After(deadline) {
					t.Fatal("the replay did not end with the reader")
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}
