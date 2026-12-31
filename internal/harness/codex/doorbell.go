package codex

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// Doorbell is the one fixed text Cuejack queues into a Codex thread it cannot
// push into. It carries no notice: the Cuejack hooks hand the notices in the
// turn it starts, so a late or repeated doorbell costs an empty turn, never a
// repeated result, and a model that got nothing does nothing. The text is not
// part of a hook entry, so changing it changes no hook's trust.
const Doorbell = "Cuejack: new notices may be waiting. If none were given to you, do nothing."

// notShared is the error of a thread outside the shared app-server of its
// CODEX_HOME: no control socket (shared false), or a shared app-server that has
// not loaded the thread. Only these cases ring.
type notShared struct {
	msg    string
	shared bool
}

func (e *notShared) Error() string { return e.msg }

// Unwrap: such a thread is out of Cuejack's reach.
func (e *notShared) Unwrap() error { return harness.ErrOutOfReach }

// bells is the plugin's in-memory doorbell record for the daemon's lifetime:
// per originator, the sequence of the newest pending notice a doorbell was sent
// for, also when the add's outcome is unknown.
type bells struct {
	mu   sync.Mutex
	rung map[string]int64
	// ops is a one-slot gate per originator: Ring and Withdraw of one thread
	// never interleave their list, add and delete, and a caller whose time
	// ends while it waits gives up (acquire).
	ops map[string]chan struct{}
	// private is Cuejack's own app-server per CODEX_HOME, for homes without a
	// shared app-server.
	private *private
}

// New is the Codex plugin as the daemon registers it: it rings doorbells,
// reads conversations and queues input without a shared app-server through
// the codex binary on the daemon's PATH, started with environ (this
// process's environment without the other harnesses' credentials), and
// watches session prompts.
// The zero Plugin rings and watches none.
func New(environ func() []string) Plugin {
	b := newBells(func() (string, error) { return exec.LookPath("codex") }, environ)
	return Plugin{bells: b, names: newNames(b.stdioRead), prompts: newWatches(), changes: &harness.ConversationSignals{}}
}

func newBells(codex func() (string, error), environ func() []string) *bells {
	return &bells{rung: map[string]int64{}, ops: map[string]chan struct{}{}, private: newPrivate(codex, environ)}
}

// acquire takes the originator's gate, or fails when ctx ends first (or has
// ended); it returns the release.
func (b *bells) acquire(ctx context.Context, originator string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	gate := b.ops[originator]
	if gate == nil {
		gate = make(chan struct{}, 1)
		b.ops[originator] = gate
	}
	b.mu.Unlock()
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Withdraw takes back Cuejack's own queued doorbells of a thread after its hook
// took the notices (harness.Withdrawer): one thread/queue/list, then one
// thread/queue/delete per item with the fixed text and a Cuejack client id,
// never an owner's item. It retries nothing. It then forgets the notices the
// doorbells were for, so notices still pending can ring again.
func (p Plugin) Withdraw(ctx context.Context, t harness.Target) error {
	if p.bells == nil {
		return nil
	}
	a, err := address(t.Address)
	if err != nil {
		return err
	}
	b := p.bells
	release, err := b.acquire(ctx, t.Originator)
	if err != nil {
		return err
	}
	defer release()
	defer func() {
		b.mu.Lock()
		delete(b.rung, t.Originator)
		b.mu.Unlock()
	}()
	c, err := b.connect(ctx, a.CodexHome, checkSocket(SocketPath(a.CodexHome)) == nil)
	if err != nil {
		return err
	}
	defer c.Close()
	items, err := queuedDoorbells(ctx, c, t.Native)
	if err != nil {
		return err
	}
	var first error
	for _, d := range items {
		if !d.ours {
			continue
		}
		var out json.RawMessage
		if err := c.Call(ctx, "thread/queue/delete", map[string]any{"threadId": t.Native, "queuedSubmissionId": d.id}, &out); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Ring wakes a thread outside the shared app-server (harness.Ringer). It rings
// at most once for the same newest pending notice. Codex starts a queued turn
// only when the thread is idle, so Cuejack does not track turns.
func (p Plugin) Ring(ctx context.Context, t harness.Target, cause error, newest int64) string {
	var ns *notShared
	if p.bells == nil || !errors.As(cause, &ns) {
		return cause.Error()
	}
	a, err := address(t.Address)
	if err != nil {
		return cause.Error()
	}
	b := p.bells
	release, err := b.acquire(ctx, t.Originator)
	if err != nil {
		return outsideShared + " Another Cuejack queue call for this thread did not end in time (" + err.Error() + "); Cuejack tries again later. " + hookAdvice
	}
	defer release()
	b.mu.Lock()
	sent := b.rung[t.Originator] >= newest
	b.mu.Unlock()
	if sent {
		return outsideShared + " A wake-up attempt was recorded for these notices; queue acceptance, consumption and content-hook handoff are unverified. " + hookAdvice
	}
	c, err := b.connect(ctx, a.CodexHome, ns.shared)
	if err != nil {
		return outsideShared + " Cuejack could not queue a wake-up message (" + err.Error() + "); it tries again later. " + hookAdvice
	}
	defer c.Close()
	items, err := queuedDoorbells(ctx, c, t.Native)
	queued := len(items) > 0
	switch {
	case err != nil:
		return outsideShared + " Cuejack could not read the thread's queue (" + err.Error() + "), so it queues no wake-up message now; it tries again later. " + hookAdvice
	case queued:
		b.mark(t.Originator, newest)
		return outsideShared + " A wake-up message waits in the thread's queue; consumption and content-hook handoff are unverified. " + hookAdvice
	}
	err = addDoorbell(ctx, c, t.Native)
	switch {
	case err == nil:
		b.mark(t.Originator, newest)
		return outsideShared + " Cuejack queued a wake-up message; consumption and content-hook handoff are unverified. " + hookAdvice
	case errors.Is(err, harness.ErrRejected):
		return outsideShared + " Cuejack could not queue a wake-up message (" + err.Error() + "); it tries again later. " + hookAdvice
	}
	b.mark(t.Originator, newest)
	return outsideShared + " The outcome of the wake-up message is unknown (" + err.Error() + "): Cuejack sends no other for these notices; a newer notice can wake the thread. " + hookAdvice
}

func (b *bells) mark(originator string, newest int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if newest > b.rung[originator] {
		b.rung[originator] = newest
	}
}

// outsideShared and hookAdvice are the status words for a thread outside
// the shared app-server.
const (
	outsideShared = "Direct control is unavailable for this thread."
	hookAdvice    = "If notices do not arrive, give your user this command: cuejack integrate codex; it installs the Cuejack hooks and says if Codex trusts them. " +
		"After an interrupted turn (for example Esc on an approval), Codex starts no queued message, so notices wait for the next prompt. " +
		"The notices tool reads them at any time."
)

// doorbellPrefix starts the client id of every doorbell Cuejack adds.
const doorbellPrefix = "cjbell_"

// connect opens the connection the queue calls go through, with the
// experimental API: the control socket when a shared app-server runs, else
// Cuejack's private app-server.
func (b *bells) connect(ctx context.Context, home string, shared bool) (*Client, error) {
	if shared {
		return dial(ctx, "unix://"+SocketPath(home), experimental)
	}
	return b.stdio(ctx, home)
}

// maxQueuePages bounds the pages of a thread's queue Ring reads; Codex keeps
// at most 100 items per thread.
const maxQueuePages = 5

// queuedDoorbell is a doorbell in a thread's queue: its queued submission
// id, and whether a Cuejack client id proves it is Cuejack's own.
type queuedDoorbell struct {
	id   string
	ours bool
}

// queuedDoorbells lists the queued items with the doorbell text whose
// client id, when the listing gives one, is a Cuejack one. Every entry must
// be an object with a submission id and an input list of typed items (Codex's
// QueuedSubmission); one that is not, a listing that is not a list of items,
// or one longer than Ring reads, is an error: then nothing is added or
// deleted.
func queuedDoorbells(ctx context.Context, c *Client, thread string) ([]queuedDoorbell, error) {
	var out []queuedDoorbell
	cursor := any(nil)
	for range maxQueuePages {
		var page struct {
			Data       *[]json.RawMessage `json:"data"`
			NextCursor *string            `json:"nextCursor"`
		}
		params := map[string]any{"threadId": thread}
		if cursor != nil {
			params["cursor"] = cursor
		}
		if err := c.Call(ctx, "thread/queue/list", params, &page); err != nil {
			return nil, err
		}
		if page.Data == nil {
			return nil, errors.New("the Codex app-server answered thread/queue/list without a list")
		}
		for _, raw := range *page.Data {
			item, err := queueItem(raw)
			if err != nil {
				return nil, fmt.Errorf("the Codex app-server listed a queue item Cuejack cannot read: %v", err)
			}
			ours := item.ClientUserMessageID != nil && strings.HasPrefix(*item.ClientUserMessageID, doorbellPrefix)
			if item.ClientUserMessageID != nil && !ours {
				continue
			}
			if len(item.Input) == 1 && item.Input[0].Type == "text" && item.Input[0].Text == Doorbell {
				out = append(out, queuedDoorbell{id: item.ID, ours: ours})
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			return out, nil
		}
		cursor = *page.NextCursor
	}
	return nil, errors.New("the thread's queue is longer than Cuejack reads")
}

// queueEntry is one item of thread/queue/list.
type queueEntry struct {
	ID                  string  `json:"id"`
	ClientUserMessageID *string `json:"clientUserMessageId"`
	Input               []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"input"`
}

// queueItem reads one listed item: an object with a non-empty string id and
// an input list of objects with a type; a client id, when present, a string.
func queueItem(raw json.RawMessage) (queueEntry, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return queueEntry{}, errors.New("not an object")
	}
	var input []map[string]json.RawMessage
	if err := json.Unmarshal(fields["input"], &input); err != nil || input == nil {
		return queueEntry{}, errors.New("no input list")
	}
	for _, part := range input {
		var kind string
		if part == nil || json.Unmarshal(part["type"], &kind) != nil || kind == "" {
			return queueEntry{}, errors.New("an input item without a type")
		}
	}
	var item queueEntry
	if err := json.Unmarshal(raw, &item); err != nil || item.ID == "" {
		return queueEntry{}, errors.New("no submission id")
	}
	return item, nil
}

// addDoorbell queues the doorbell. An error wraps harness.ErrRejected only when
// the app-server refused the add; any other error leaves it unknown.
func addDoorbell(ctx context.Context, c *Client, thread string) error {
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return fmt.Errorf("%w: %v", harness.ErrRejected, err)
	}
	var out struct {
		QueuedSubmission json.RawMessage `json:"queuedSubmission"`
	}
	err := c.Call(ctx, "thread/queue/add", map[string]any{
		"threadId": thread, "clientUserMessageId": doorbellPrefix + hex.EncodeToString(id[:]),
		"input": []map[string]any{{"type": "text", "text": Doorbell, "text_elements": []any{}}},
	}, &out)
	if err == nil && len(out.QueuedSubmission) == 0 {
		return errors.New("the Codex app-server answered thread/queue/add without a queued submission")
	}
	return err
}

// stdio leases Cuejack's private app-server of CODEX_HOME home: a stdio `codex
// app-server` in its own process group, initialized with the experimental API.
// Its sqlite home is the one that home's config.toml names, else the default
// under home, as for any codex started there. Close gives it back.
func (b *bells) stdio(ctx context.Context, home string) (*Client, error) {
	return b.private.lease(ctx, home)
}

// stdioServer starts `bin args...` (a stdio app-server) with env, in its
// own process group, and completes the handshake with the capabilities
// caps. Close ends it: stdin closes, and the group is killed if it
// has not exited within 2 s. Cancellation of an active I/O operation
// closes stdin, kills only this group and reaps it before returning.
// The handshake's context does not own the initialized server's lifetime.
func stdioServer(ctx context.Context, bin string, args, env []string, caps map[string]any) (*Client, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	// Its stderr goes nowhere: it can print a config line or an auth
	// answer, and an early exit is reported by its status.
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	lines, done := make(chan []byte), make(chan struct{})
	go func() {
		defer close(lines)
		r := bufio.NewReaderSize(stdout, 64*1024)
		for {
			line, err := r.ReadBytes('\n')
			if len(bytes.TrimSpace(line)) > 0 {
				select {
				case lines <- line:
				case <-done:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	var once sync.Once
	stop := func(abort bool) {
		once.Do(func() {
			close(done)
			if abort {
				syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
			stdin.Close()
			exited := make(chan struct{})
			go func() { cmd.Wait(); close(exited) }()
			select {
			case <-exited:
			case <-time.After(2 * time.Second):
				syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				<-exited
			}
		})
	}
	abort := func() { stop(true) }
	c := &Client{
		send: func(ctx context.Context, msg []byte) error {
			if err := ctx.Err(); err != nil {
				abort()
				return err
			}
			// A write can fill the pipe before the RPC reaches recv.
			// Cancellation must close it without waiting for Write to end.
			unwatch := context.AfterFunc(ctx, abort)
			_, err := stdin.Write(append(msg, '\n'))
			unwatch()
			if ctx.Err() != nil {
				abort() // join any running cleanup before returning
				return ctx.Err()
			}
			return err
		},
		recv: func(ctx context.Context, v any) error {
			select {
			case <-ctx.Done():
				abort()
				return ctx.Err()
			case line, ok := <-lines:
				if !ok {
					// Its output ended, so Wait may run: stop reaps it.
					stop(false)
					return &exitedError{status: cmd.ProcessState.String()}
				}
				return json.Unmarshal(line, v)
			}
		},
		closeFn: func() { stop(false) },
	}
	if err := c.handshake(ctx, caps); err != nil {
		stop(false)
		return nil, err
	}
	return c, nil
}

func withoutEnv(env []string, name string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	return out
}

// exitedError is a stdio app-server whose output ended before it answered: its
// exit status only, never its output.
type exitedError struct{ status string }

func (e *exitedError) Error() string {
	return "the codex app-server exited before it answered (" + e.status + ")"
}
func (e *exitedError) Describe() string { return e.Error() }
