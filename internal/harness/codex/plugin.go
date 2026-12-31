// Package codex is the Codex originator plugin. It pushes notice digests into
// a Codex thread, through the app-server control socket of a CODEX_HOME
// reported by its MCP server or proved by roster enumeration, as structured
// input; it never types into a terminal. Originator ids are
// "codex:<threadId>".
package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Name is the plugin name and the originator binding prefix.
const Name = "codex"

// Address names a CODEX_HOME pinned by the session's MCP configuration or
// proved by a matching roster thread/read, never a guessed default.
type Address struct {
	CodexHome string `json:"codexHome"`
}

// SocketPath is the app-server control socket of a CODEX_HOME.
func SocketPath(codexHome string) string {
	return filepath.Join(codexHome, "app-server-control", "app-server-control.sock")
}

// Plugin is the Codex push plugin. bells, when set (New), rings doorbells
// into threads outside the shared app-server (doorbell.go).
type Plugin struct {
	changes *harness.ConversationSignals
	bells   *bells
	// names reads thread names without a shared app-server; nil reads none.
	names *names
	// prompts are the running prompt watches (prompts.go); nil watches
	// none.
	prompts *watches
}

func (Plugin) Name() string       { return Name }
func (Plugin) Kind() harness.Kind { return harness.Push }

// Modes: turn/steer with expectedTurnId and turn/interrupt with turnId,
// which the app-server refuses for any turn but the running one (phase-c
// probes 3).
func (Plugin) Modes() []string { return []string{task.DeliverySteer, task.DeliveryInterrupt} }

func (Plugin) CheckAddress(raw json.RawMessage) error {
	_, err := address(raw)
	return err
}

func address(raw json.RawMessage) (Address, error) {
	var a Address
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&a); err != nil {
		return a, fmt.Errorf("a Codex address is {\"codexHome\": \"/absolute/path\"}")
	}
	if !filepath.IsAbs(a.CodexHome) || filepath.Clean(a.CodexHome) != a.CodexHome {
		return a, fmt.Errorf("codexHome must be a clean absolute path")
	}
	return a, nil
}

// Open connects to the app-server of the target's CODEX_HOME. A missing
// socket means the thread's Codex runs without the shared app-server, or not
// at all; the notices wait, nothing is guessed.
func (Plugin) Open(ctx context.Context, t harness.Target) (harness.Session, error) {
	a, err := address(t.Address)
	if err != nil {
		return nil, err
	}
	return open(ctx, a.CodexHome, t.Native)
}

func open(ctx context.Context, codexHome, thread string) (*session, error) {
	path := SocketPath(codexHome)
	if err := checkSocket(path); err != nil {
		return nil, err
	}
	c, err := dial(ctx, "unix://"+path, experimental)
	if err != nil {
		return nil, fmt.Errorf("cannot reach the Codex app-server at %s: %v", path, err)
	}
	c.notify = mergeUpdates(codexHome)
	return &session{c: c, thread: thread, socket: path}, nil
}

// embeddedRemedy describes the fallback routes without claiming they ran.
const embeddedRemedy = "Content hooks can hand notices at a turn's start or end; a queued wake-up message can wake an idle thread. This check verifies neither route. " +
	hookAdvice

func checkSocket(path string) error {
	st, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return &notShared{msg: fmt.Sprintf("no Codex app-server control socket at %s. %s", path, embeddedRemedy)}
	case err != nil:
		return err
	case st.Mode()&os.ModeSocket == 0:
		return fmt.Errorf("%s is not a socket", path)
	}
	return nil
}

// Probe reports why notices cannot be pushed into a thread now: no shared
// app-server for codexHome, or one that does not host the thread. It checks
// hosting only; Ready also checks that the thread does not wait on its user.
func Probe(ctx context.Context, codexHome, thread string) error {
	s, err := open(ctx, codexHome, thread)
	if err != nil {
		return err
	}
	defer s.Close()
	v, err := s.read(ctx, false)
	if err != nil {
		return err
	}
	return hosted(v, s.socket)
}

// hosted reports a thread the app-server has not loaded.
func hosted(v threadView, socket string) error {
	if v.Thread.Status.Type == "notLoaded" {
		return &notShared{shared: true, msg: fmt.Sprintf("the shared Codex app-server at %s has not loaded the thread. %s", socket, embeddedRemedy)}
	}
	return nil
}

// Reach checks that the app-server of a CODEX_HOME answers the handshake.
func Reach(ctx context.Context, codexHome string) error {
	path := SocketPath(codexHome)
	if err := checkSocket(path); err != nil {
		return err
	}
	c, err := Dial(ctx, "unix://"+path)
	if err != nil {
		return fmt.Errorf("cannot reach the Codex app-server at %s: %v", path, err)
	}
	c.Close()
	return nil
}

type session struct {
	c      *Client
	thread string
	socket string
	// receipts maps a delivery id to the turn whose history holds it, as
	// the last Received found it.
	receipts map[string]string
	// target is the conversation's target, for its load's report.
	target harness.Target
}

func (s *session) Close() { s.c.Close() }

type threadView struct {
	Thread struct {
		ID     string `json:"id"`
		Status struct {
			Type        string   `json:"type"`
			ActiveFlags []string `json:"activeFlags"`
		} `json:"status"`
		Turns []struct {
			ID        string `json:"id"`
			ItemsView string `json:"itemsView"`
			Items     []struct {
				Type     string `json:"type"`
				ClientID string `json:"clientId"`
			} `json:"items"`
		} `json:"turns"`
	} `json:"thread"`
}

func (s *session) read(ctx context.Context, history bool) (threadView, error) {
	var v threadView
	if err := s.c.Call(ctx, "thread/read", map[string]any{"threadId": s.thread, "includeTurns": history}, &v); err != nil {
		return v, err
	}
	if v.Thread.ID != s.thread {
		return v, fmt.Errorf("the Codex app-server at %s answered thread/read for another thread", s.socket)
	}
	return v, nil
}

// Ready confirms with thread/read that this app-server hosts the thread and
// that it does not wait on the user. An idle or running thread is ready, also
// with no terminal attached: Cuejack wakes unattended threads. Only an idle
// thread takes a queue digest; nothing in Codex starts a turn only at idle,
// so a turn the human starts can still race the delivery.
func (s *session) Ready(ctx context.Context) (bool, error) {
	v, err := s.read(ctx, false)
	if err != nil {
		return false, err
	}
	if err := hosted(v, s.socket); err != nil {
		return false, err
	}
	status := v.Thread.Status
	switch {
	case len(status.ActiveFlags) > 0:
		return false, fmt.Errorf("the Codex thread waits on its user (%s)", flagWords(status.ActiveFlags))
	case status.Type != "idle" && status.Type != "active":
		return false, fmt.Errorf("the Codex thread cannot take a turn (%s)", statusWords(status.Type))
	}
	return status.Type == "idle", nil
}

// flagWords and statusWords say a thread's active flags and status in
// Cuejack's own words. The values are the app-server's (ThreadActiveFlag,
// ThreadStatus); one Cuejack does not know is named as unknown, never
// quoted.
func flagWords(flags []string) string {
	words := make([]string, 0, len(flags))
	for _, f := range flags {
		switch f {
		case "waitingOnApproval":
			words = append(words, "an approval")
		case "waitingOnUserInput":
			words = append(words, "an answer to a question")
		default:
			words = append(words, "an unknown wait")
		}
	}
	return strings.Join(words, ", ")
}

func statusWords(status string) string {
	switch status {
	case "notLoaded":
		return "not loaded"
	case "systemError":
		return "a system error"
	}
	return "an unknown status"
}

// Send submits the digest as one structured user input whose client id is the
// digest id. The caller has committed the send intent and never retries an
// uncertain send.
func (s *session) Send(ctx context.Context, d harness.Delivery) error {
	var out json.RawMessage
	return s.c.Call(ctx, "turn/start", map[string]any{
		"threadId": s.thread, "clientUserMessageId": d.ID,
		"input": []map[string]string{{"type": "text", "text": d.Text}},
	}, &out)
}

// Steer puts the delivery into the running turn turnID with turn/steer; the
// app-server refuses (-32600, ErrRejected) when turnID is not the active
// turn, and nothing reaches the model. The client id is the digest id.
func (s *session) Steer(ctx context.Context, turnID string, d harness.Delivery) error {
	var out json.RawMessage
	return s.c.Call(ctx, "turn/steer", map[string]any{
		"threadId": s.thread, "expectedTurnId": turnID, "clientUserMessageId": d.ID,
		"input": []map[string]string{{"type": "text", "text": d.Text}},
	}, &out)
}

// Input gives the owner's text as user input under client id id
// (inputs.md): into the running turn with turn/steer when the thread's
// newest turn is in progress, else as a new turn with turn/start. A steer
// whose turn ended meanwhile is refused (-32600, ErrRejected) and nothing
// reaches the model. Neither method answers an approval or a question:
// Codex takes those only as answers to its own server requests.
// Only a well-formed answer counts: the history must be a list of turns
// with ids and statuses, and the acceptance must name the turn (a
// turn/start's turn.id, a turn/steer's turnId, the steered turn). Any other
// answer is an error that leaves the outcome unknown.
func (s *session) Input(ctx context.Context, id string, in harness.UserInput) error {
	return s.input(ctx, id, in, "")
}

func (s *session) input(ctx context.Context, id string, in harness.UserInput, expected string) error {
	var raw json.RawMessage
	if err := s.c.Call(ctx, "thread/turns/list", map[string]any{"threadId": s.thread, "limit": 1, "sortDirection": "desc"}, &raw); err != nil {
		if errors.Is(err, harness.ErrRejected) {
			return err
		}
		// Nothing was given: a failed read is a proven non-acceptance.
		return fmt.Errorf("%w: the turns could not be read: %v", harness.ErrRejected, err)
	}
	var turns struct {
		Data *[]turnInfo `json:"data"`
	}
	if json.Unmarshal(raw, &turns) != nil || turns.Data == nil {
		return errors.New("the Codex app-server answered thread/turns/list without a turn list")
	}
	for _, t := range *turns.Data {
		if t.ID == "" || t.Status == "" {
			return errors.New("the Codex app-server answered thread/turns/list with a turn without an id or a status")
		}
	}
	if expected != "" {
		if len(*turns.Data) == 0 || (*turns.Data)[0].Status != "inProgress" {
			return s.queueOwnerInput(ctx, id, in, true, true)
		}
		if (*turns.Data)[0].ID != expected {
			return harness.ErrTurnMovedOn
		}
	}
	input := userInput(in)
	if list := *turns.Data; len(list) > 0 && list[0].Status == "inProgress" {
		var out struct {
			TurnID string `json:"turnId"`
		}
		if err := s.c.Call(ctx, "turn/steer", map[string]any{
			"threadId": s.thread, "expectedTurnId": list[0].ID, "clientUserMessageId": id, "input": input,
		}, &out); err != nil {
			return err
		}
		if out.TurnID != list[0].ID {
			// The ids are the app-server's text: not quoted.
			return errors.New("the Codex app-server's turn/steer answer names another turn")
		}
		return nil
	}
	var out struct {
		Turn *struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := s.c.Call(ctx, "turn/start", map[string]any{"threadId": s.thread, "clientUserMessageId": id, "input": input}, &out); err != nil {
		return err
	}
	if out.Turn == nil || out.Turn.ID == "" {
		return errors.New("the Codex app-server's turn/start answer names no turn")
	}
	return nil
}

// userInput is an owner input as Codex's user input: its text, then each
// picture as a local image, which Codex reads itself.
func userInput(in harness.UserInput) []map[string]any {
	out := []map[string]any{{"type": "text", "text": in.Text, "text_elements": []any{}}}
	for _, path := range in.Images {
		out = append(out, map[string]any{"type": "localImage", "path": path})
	}
	return out
}

// InputFiles: a Codex session reads files by their paths.
func (Plugin) InputFiles() {}

// QueueInput gives the owner's text to a thread out of Cuejack's reach: one
// thread/queue/add with the input id as clientUserMessageId,
// through the shared app-server when one answers, else Cuejack's private one.
// Codex runs it as a user turn when the thread is idle; its userMessage keeps
// the id as clientId. No connection sends nothing, a rejection. Only an answer
// that names the queued submission confirms; any other answer leaves the
// outcome unknown.
func (p Plugin) QueueInput(ctx context.Context, t harness.Target, id string, in harness.UserInput) error {
	a, err := address(t.Address)
	if err != nil {
		return fmt.Errorf("%w: %v", harness.ErrRejected, err)
	}
	if p.bells == nil {
		return fmt.Errorf("%w: Cuejack has no codex to queue the message", harness.ErrRejected)
	}
	c, err := dial(ctx, "unix://"+SocketPath(a.CodexHome), experimental)
	if err != nil {
		if c, err = p.bells.private.lease(ctx, a.CodexHome); err != nil {
			return fmt.Errorf("%w: %v", harness.ErrRejected, err)
		}
	}
	defer c.Close()
	var out struct {
		QueuedSubmission *struct {
			ID string `json:"id"`
		} `json:"queuedSubmission"`
	}
	if err := c.Call(ctx, "thread/queue/add", map[string]any{
		"threadId": t.Native, "clientUserMessageId": id,
		"input": userInput(in),
	}, &out); err != nil {
		return err
	}
	if out.QueuedSubmission == nil || out.QueuedSubmission.ID == "" {
		return errors.New("the Codex app-server answered thread/queue/add without a queued submission")
	}
	return nil
}

// Interrupt ends the running turn turnID with turn/interrupt; the app-server
// refuses (ErrRejected) any other turn id.
func (s *session) Interrupt(ctx context.Context, turnID string) error {
	var out json.RawMessage
	return s.c.Call(ctx, "turn/interrupt", map[string]any{"threadId": s.thread, "turnId": turnID}, &out)
}

// Stop ends turn turnID for the owner: it reads the thread's newest turn and
// refuses (harness.ErrTurnMovedOn) when that is not turnID or not in progress;
// else it sends turn/interrupt, which the app-server refuses with -32600 for a
// turn that is not the active one (ErrRejected).
func (s *session) Stop(ctx context.Context, turnID string) error {
	var turns struct {
		Data *[]turnInfo `json:"data"`
	}
	if err := s.c.Call(ctx, "thread/turns/list", map[string]any{"threadId": s.thread, "limit": 1, "sortDirection": "desc"}, &turns); err != nil {
		return fmt.Errorf("%w: the turns could not be read: %v", harness.ErrRejected, err)
	}
	if turns.Data == nil {
		return fmt.Errorf("%w: the Codex app-server answered thread/turns/list without a turn list", harness.ErrRejected)
	}
	if list := *turns.Data; len(list) == 0 || list[0].ID != turnID || list[0].Status != "inProgress" {
		return harness.ErrTurnMovedOn
	}
	return s.Interrupt(ctx, turnID)
}

// TurnStatus reads turnID's status among the thread's last turns
// (thread/turns/list, descending), "" when they do not include it.
func (s *session) TurnStatus(ctx context.Context, turnID string) (string, error) {
	var turns struct {
		Data []turnInfo `json:"data"`
	}
	if err := s.c.Call(ctx, "thread/turns/list", map[string]any{"threadId": s.thread, "limit": 10, "sortDirection": "desc"}, &turns); err != nil {
		return "", err
	}
	for _, t := range turns.Data {
		if t.ID == turnID {
			return t.Status, nil
		}
	}
	return "", nil
}

// RecentTurns reads the thread's last turns (thread/turns/list, descending)
// with their statuses, in one call.
func (s *session) RecentTurns(ctx context.Context) (map[string]string, error) {
	var turns struct {
		Data []turnInfo `json:"data"`
	}
	if err := s.c.Call(ctx, "thread/turns/list", map[string]any{"threadId": s.thread, "limit": harness.RecentTurnsLimit,
		"sortDirection": "desc"}, &turns); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, t := range turns.Data {
		out[t.ID] = t.Status
	}
	return out, nil
}

// Received is true when the thread's full history holds exactly one user
// item with the digest id. Incomplete or ambiguous history is an error, never
// a receipt.
func (s *session) Received(ctx context.Context, id string) (bool, error) {
	v, err := s.read(ctx, true)
	if err != nil {
		return false, err
	}
	matches, turnID := 0, ""
	for _, turn := range v.Thread.Turns {
		if turn.ItemsView != "" && turn.ItemsView != "full" {
			return false, fmt.Errorf("the Codex thread's history is incomplete")
		}
		for _, item := range turn.Items {
			if item.Type == "userMessage" && item.ClientID == id {
				matches++
				turnID = turn.ID
			}
		}
	}
	if matches > 1 {
		return false, fmt.Errorf("the Codex thread holds digest %s %d times", id, matches)
	}
	if matches == 1 {
		if s.receipts == nil {
			s.receipts = map[string]string{}
		}
		s.receipts[id] = turnID
	}
	return matches == 1, nil
}

// ReceiptTurn is the turn whose history holds delivery id, as Received last
// found it: the turn a peer task's attempt is bound to.
func (s *session) ReceiptTurn(id string) string { return s.receipts[id] }

// NoProjectLabel names the app's date/slug chat folders, never an arbitrary
// folder named Codex or a project below it.
func (Plugin) NoProjectLabel(cwd string) string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(cwd) {
		return ""
	}
	rel, err := filepath.Rel(filepath.Join(home, "Documents", "Codex"), cwd)
	if err != nil {
		return ""
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 2 || parts[1] == "" || parts[1] == ".." {
		return ""
	}
	date, err := time.Parse("2006-01-02", parts[0])
	if err != nil {
		return ""
	}
	return "Codex chat · " + date.Format("2006-01-02")
}

// InputAt uses the native input queue for after-turn input and the exact
// current turn for a steer or an interrupt. The input was claimed once
// before this call: a lost interrupt answer never causes another interrupt.
func (s *session) InputAt(ctx context.Context, id string, in harness.UserInput, timing, turnID string) error {
	if timing == "steer" {
		if turnID == "" {
			// Explicit idle Now has no target. Unlike legacy Input, it must
			// never enter a human turn that starts before this request acts.
			return s.queueOwnerInput(ctx, id, in, true, true)
		}
		return s.input(ctx, id, in, turnID)
	}
	if timing == "queue" {
		idle, err := s.Ready(ctx)
		if err != nil {
			return fmt.Errorf("%w: %v", harness.ErrRejected, err)
		}
		return s.queueOwnerInput(ctx, id, in, idle, false)
	}
	if timing != "interrupt" {
		return fmt.Errorf("%w: unsupported input timing", harness.ErrRejected)
	}
	if turnID == "" {
		idle, err := s.Ready(ctx)
		if err != nil {
			return fmt.Errorf("%w: %v", harness.ErrRejected, err)
		}
		if idle {
			return s.queueOwnerInput(ctx, id, in, true, true)
		}
		return fmt.Errorf("%w: stop-and-send needs the current turn id", harness.ErrRejected)
	}
	if err := s.Stop(ctx, turnID); err != nil && !errors.Is(err, harness.ErrTurnMovedOn) {
		return err
	}
	// Wait for the interrupted turn to finish before starting the input.
	// A concurrent user turn is never steered or stopped by this operation.
	for {
		var turns struct {
			Data *[]turnInfo `json:"data"`
		}
		if err := s.c.Call(ctx, "thread/turns/list", map[string]any{"threadId": s.thread, "limit": 1, "sortDirection": "desc"}, &turns); err != nil {
			return err
		}
		if turns.Data == nil {
			return errors.New("Codex returned no turn list after the stop")
		}
		if list := *turns.Data; len(list) > 0 && (list[0].ID == "" || list[0].Status == "") {
			return errors.New("Codex returned a turn without an id or status after the stop")
		}
		if list := *turns.Data; len(list) > 0 && list[0].Status == "inProgress" {
			if list[0].ID != turnID {
				return fmt.Errorf("%w: another turn is running; the message was not sent", harness.ErrTurnMovedOn)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		return s.queueOwnerInput(ctx, id, in, true, true)
	}
}

// queueOwnerInput queues the input and starts only this queued submission,
// atomically at idle. Codex itself starts an item added to an idle thread,
// before it answers the add, unless the last turn was interrupted; its start
// is then refused here, because the item left the queue. Queue timing may
// wait for a concurrent turn. Other timings remove their own pending item on
// a proven start rejection, so they never fall back to a later queued send.
// Without a proven start or removal, the thread's history decides.
func (s *session) queueOwnerInput(ctx context.Context, id string, in harness.UserInput, start, requireStart bool) error {
	var queued struct {
		QueuedSubmission *struct {
			ID string `json:"id"`
		} `json:"queuedSubmission"`
	}
	if err := s.c.Call(ctx, "thread/queue/add", map[string]any{"threadId": s.thread, "clientUserMessageId": id,
		"input": userInput(in)}, &queued); err != nil {
		return err
	}
	if queued.QueuedSubmission == nil || queued.QueuedSubmission.ID == "" {
		return errors.New("Codex returned no queued submission for the message")
	}
	if !start {
		return nil
	}
	var out struct {
		Turn *struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	params := map[string]any{"threadId": s.thread, "queuedSubmissionId": queued.QueuedSubmission.ID}
	if err := s.c.Call(ctx, "thread/queue/start", params, &out); err != nil {
		if !requireStart {
			return nil
		} // queue acceptance is this timing's receipt
		if errors.Is(err, harness.ErrRejected) {
			var removed struct {
				Deleted bool `json:"deleted"`
			}
			if s.c.Call(ctx, "thread/queue/delete", params, &removed) == nil && removed.Deleted {
				return fmt.Errorf("%w: the message could not start; its queued input was removed: %v", harness.ErrRejected, err)
			}
		}
		return s.turnHolds(ctx, id, err)
	}
	if out.Turn == nil || out.Turn.ID == "" {
		return s.turnHolds(ctx, id, errors.New("Codex returned no turn for the message"))
	}
	return nil
}

// turnHolds waits until one of the thread's newest turns holds the user
// message with client id id: Codex took the queued input. Codex records a
// turn's message a moment after the turn starts. Without that proof before
// ctx ends the outcome stays unknown; cause is why the start was not
// confirmed.
func (s *session) turnHolds(ctx context.Context, id string, cause error) error {
	for {
		var turns struct {
			Data []struct {
				Items []struct {
					Type     string `json:"type"`
					ClientID string `json:"clientId"`
				} `json:"items"`
			} `json:"data"`
		}
		// The summary of a turn has its first user message, which is the
		// queued input of a turn that the queue started.
		err := s.c.Call(ctx, "thread/turns/list", map[string]any{"threadId": s.thread, "limit": 5, "sortDirection": "desc", "itemsView": "summary"}, &turns)
		if err != nil && ctx.Err() == nil {
			return fmt.Errorf("Codex queued the message, but its start was not confirmed (%v) and its history could not be read: %v", cause, err)
		}
		for _, t := range turns.Data {
			for _, item := range t.Items {
				if item.Type == "userMessage" && item.ClientID == id {
					return nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("Codex queued the message, but no turn showed it in time: %v", cause)
		case <-time.After(50 * time.Millisecond):
		}
	}
}
