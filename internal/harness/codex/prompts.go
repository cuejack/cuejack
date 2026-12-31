package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"slices"
	"sync"
	"syscall"

	"github.com/cuejack/cuejack/internal/harness"
)

// Session prompts of a Codex TUI thread.
// While the roster sees a thread wait on its user, the core runs WatchPrompts:
// a connection on the shared app-server subscribes with thread/resume, which
// replays the thread's pending server requests; each one the plugin maps is a
// prompt, and serverRequest/resolved closes it. Codex itself decides that the
// first answer wins. Answer replies on that connection.

// watchOptOut is every notification method Codex 0.164.0 sends but a
// watch does not need: it keeps thread/status/changed, thread/closed and
// serverRequest/resolved, and drains whatever else still comes.
var watchOptOut = []string{
	"error", "thread/started", "thread/readState/changed", "thread/archived", "thread/deleted",
	"thread/unarchived", "thread/reverted", "skills/changed", "thread/name/updated",
	"thread/attachment/updated", "thread/goal/updated", "thread/prediction/updated", "thread/goal/cleared",
	"thread/queue/changed", "project/changed", "thread/project/updated", "thread/environment/connected",
	"thread/environment/disconnected", "thread/settings/updated", "thread/tokenUsage/updated", "turn/started",
	"hook/started", "turn/completed", "hook/completed", "turn/diff/updated", "turn/plan/updated",
	"item/started", "item/autoApprovalReview/started", "item/autoApprovalReview/completed",
	"autoApprovalReview/strictReviewRequired", "item/completed", "rawResponseItem/completed",
	"rawResponse/completed", "item/agentMessage/delta", "item/plan/delta", "command/exec/outputDelta",
	"process/outputDelta", "process/exited", "item/commandExecution/outputDelta",
	"item/commandExecution/terminalInteraction", "item/fileChange/outputDelta", "item/fileChange/patchUpdated",
	"item/mcpToolCall/progress", "mcpServer/oauthLogin/completed", "mcpServer/startupStatus/updated",
	"mcpServer/event/stream/notification", "account/updated", "account/gatewayOAuth/changed",
	"account/rateLimits/updated", "app/list/updated", "remoteControl/status/changed",
	"externalAgentConfig/import/progress", "externalAgentConfig/import/completed", "fs/changed",
	"item/reasoning/summaryTextDelta", "item/reasoning/summaryPartAdded", "item/reasoning/textDelta",
	"thread/compacted", "model/rerouted", "model/verification", "modelProvider/authRecoveryStarted",
	"modelProvider/authRecoveryCompleted", "turn/moderationMetadata", "model/safetyBuffering/updated",
	"warning", "guardianWarning", "deprecationNotice", "configWarning", "fuzzyFileSearch/sessionUpdated",
	"fuzzyFileSearch/sessionCompleted", "thread/realtime/started", "thread/realtime/itemAdded",
	"thread/realtime/item/started", "thread/realtime/item/transcript/delta", "thread/realtime/item/completed",
	"thread/realtime/transcript/delta", "thread/realtime/transcript/done", "thread/realtime/outputAudio/delta",
	"thread/realtime/sdp", "thread/realtime/error", "thread/realtime/closed", "windows/worldWritableWarning",
	"windowsSandbox/setupCompleted", "account/login/completed",
}

// watches are the plugin's running prompt watches, by originator: Answer
// replies on the connection of the watch that opened the prompt.
type watches struct {
	mu   sync.Mutex
	live map[string]*watch
}

func newWatches() *watches { return &watches{live: map[string]*watch{}} }

func (ws *watches) get(originator string) *watch {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	return ws.live[originator]
}

// watch is one subscription to a thread's server requests.
type watch struct {
	c      *Client
	thread string
	// incarnation names the app-server process (incarnation); prompt ids
	// carry it, since Codex numbers requests per process.
	incarnation string
	mu          sync.Mutex
	open        map[string]pending
}

// pending is an open request: its JSON-RPC id and the reply of each
// choice (nil: no device may answer it).
type pending struct {
	id     json.RawMessage
	answer reply
}

// incarnation names the app-server process that serves the socket at
// path: the socket file's device, inode and modification time, which a
// new process's bind replaces.
func incarnation(path string) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	h := fnv.New64a()
	fmt.Fprint(h, st.ModTime().UnixNano())
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		fmt.Fprint(h, " ", sys.Dev, " ", sys.Ino)
	}
	return fmt.Sprintf("%016x", h.Sum64()), nil
}

// waiting reports whether a thread's active flags say it waits on its user.
func waiting(flags []string) bool {
	return slices.Contains(flags, "waitingOnApproval") || slices.Contains(flags, "waitingOnUserInput")
}

// WatchPrompts subscribes to the thread's server requests while it waits on its
// user. It reads the thread first and returns at once when the shared
// app-server has not loaded it (it runs embedded, or its TUI exited: a resume
// would load it) or it no longer waits. Otherwise it resumes the thread with no
// overrides and reads every message until the thread no longer waits, is
// closed, or ctx ends, so the subscription never outlives the wait and the
// daemon never finds it a slow reader.
func (p Plugin) WatchPrompts(ctx context.Context, t harness.Target, sink harness.PromptSink) error {
	if p.prompts == nil {
		return errors.New("this Codex plugin does not watch prompts")
	}
	a, err := address(t.Address)
	if err != nil {
		return err
	}
	path := SocketPath(a.CodexHome)
	if err := checkSocket(path); err != nil {
		return err
	}
	c, err := dial(ctx, "unix://"+path, map[string]any{"experimentalApi": true, "optOutNotificationMethods": watchOptOut})
	if err != nil {
		return fmt.Errorf("cannot reach the Codex app-server at %s: %v", path, err)
	}
	defer c.Close()
	inc, err := incarnation(path)
	if err != nil {
		return err
	}
	s := &session{c: c, thread: t.Native, socket: path}
	v, err := s.read(ctx, false)
	if err != nil {
		return err
	}
	if v.Thread.Status.Type == "notLoaded" || !waiting(v.Thread.Status.ActiveFlags) {
		return nil
	}
	w := &watch{c: c, thread: t.Native, incarnation: inc, open: map[string]pending{}}
	p.prompts.mu.Lock()
	p.prompts.live[t.Originator] = w
	p.prompts.mu.Unlock()
	defer func() {
		p.prompts.mu.Lock()
		if p.prompts.live[t.Originator] == w {
			delete(p.prompts.live, t.Originator)
		}
		p.prompts.mu.Unlock()
	}()
	return w.run(ctx, sink)
}

// resumeID is the watch's thread/resume request id; the Client's own
// calls are numbered.
const resumeID = "cuejack-watch-resume"

func (w *watch) run(ctx context.Context, sink harness.PromptSink) error {
	if err := w.c.write(ctx, map[string]any{"id": resumeID, "method": "thread/resume",
		"params": map[string]any{"threadId": w.thread, "excludeTurns": true}}); err != nil {
		return err
	}
	for {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if err := w.c.recv(ctx, &m); err != nil {
			return err
		}
		var note struct {
			ThreadID  string          `json:"threadId"`
			RequestID json.RawMessage `json:"requestId"`
			Status    threadStatus    `json:"status"`
		}
		switch {
		case m.Method == "":
			if string(m.ID) != `"`+resumeID+`"` {
				continue
			}
			if len(m.Error) > 0 && string(m.Error) != "null" {
				var failure struct {
					Code    int64  `json:"code"`
					Message string `json:"message"`
				}
				_ = json.Unmarshal(m.Error, &failure)
				return &callError{method: "thread/resume", code: failure.Code, message: failure.Message}
			}
			var r struct {
				Thread struct {
					ID     string       `json:"id"`
					Status threadStatus `json:"status"`
				} `json:"thread"`
			}
			if json.Unmarshal(m.Result, &r) != nil || r.Thread.ID != w.thread {
				return errors.New("the Codex app-server answered thread/resume for another thread")
			}
			if !waiting(r.Thread.Status.ActiveFlags) {
				return nil
			}
		case len(m.ID) > 0:
			w.request(m.Method, m.ID, m.Params, sink)
		case json.Unmarshal(m.Params, &note) != nil || note.ThreadID != w.thread:
		case m.Method == "serverRequest/resolved":
			id := w.key(note.RequestID)
			w.mu.Lock()
			_, known := w.open[id]
			delete(w.open, id)
			w.mu.Unlock()
			if known {
				sink.Close(id)
			}
		case m.Method == "thread/closed":
			return nil
		case m.Method == "thread/status/changed" && !waiting(note.Status.ActiveFlags):
			return nil
		}
	}
}

type threadStatus struct {
	Type        string   `json:"type"`
	ActiveFlags []string `json:"activeFlags"`
}

// key is the prompt id of a request id: the app-server's incarnation and
// the id, which Codex counts per process.
func (w *watch) key(id json.RawMessage) string { return w.incarnation + "-" + string(id) }

// request opens the prompt of a server request the plugin maps; it never
// answers any other.
func (w *watch) request(method string, id, params json.RawMessage, sink harness.PromptSink) {
	p, answer, ok := mapRequest(w.thread, method, params)
	if !ok {
		return
	}
	p.ID = w.key(id)
	w.mu.Lock()
	w.open[p.ID] = pending{id: id, answer: answer}
	w.mu.Unlock()
	sink.Open(p)
}

// Answer replies to the request of an open prompt with the TUI's own answer for
// the choice, on the connection of the watch that opened it. A prompt the watch
// does not hold open was resolved (serverRequest/resolved) or belongs to
// another app-server process: harness.ErrSettled. A reply that was written is
// answered; Codex drops a reply that comes after another answer, so one written
// in the same instant as the terminal's is still called answered.
func (p Plugin) Answer(ctx context.Context, t harness.Target, pr harness.Prompt, c harness.PromptChoice) error {
	if p.prompts == nil {
		return errors.New("this Codex plugin does not answer prompts")
	}
	w := p.prompts.get(t.Originator)
	if w == nil {
		return errors.New("Cuejack no longer watches this Codex thread; nothing was sent")
	}
	w.mu.Lock()
	r, ok := w.open[pr.ID]
	w.mu.Unlock()
	if !ok {
		return harness.ErrSettled
	}
	if r.answer == nil {
		return harness.ErrBadChoice
	}
	result, err := r.answer(c)
	if err != nil {
		return err
	}
	return w.c.write(ctx, map[string]any{"id": r.id, "result": result})
}
