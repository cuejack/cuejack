package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// The attached side: the owner runs agy in a terminal. Cuejack lists the
// conversations that agy's windows have open, reads their state from agy's own
// server and wakes an idle one with agy's own command. It is the simple level:
// the owner reads the conversation on a device, and writes, stops and answers
// in the terminal.

// Address names agy's home, the directory that agy's --gemini_dir takes.
type Address struct {
	GeminiDir string `json:"geminiDir"`
}

func address(raw json.RawMessage) (Address, error) {
	var a Address
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&a) != nil || !filepath.IsAbs(a.GeminiDir) || filepath.Clean(a.GeminiDir) != a.GeminiDir {
		return Address{}, errors.New(`an agy address is {"geminiDir": "/absolute/clean/path"}`)
	}
	return a, nil
}

func (a Address) data() string { return filepath.Join(a.GeminiDir, dataSubdir) }

func (Plugin) Kind() harness.Kind { return harness.Push }

func (Plugin) CheckAddress(raw json.RawMessage) error {
	_, err := address(raw)
	return err
}

// Surfaces is agy's one attached integration.
func (Plugin) Surfaces() []harness.Surface {
	return []harness.Surface{{Name: "cli", Title: "Antigravity CLI", Command: Command, CheckedWith: "1.6.4", Simple: true,
		Claims: []harness.Claim{
			{ID: "A7", Level: harness.Partial, Note: "a turn that waits for an approval or an answer reads as working: agy's documented read does not tell them apart"},
			{ID: "A22", Level: harness.Supported, Note: "from the end of agy's transcript"},
		}}}
}

// TakesHome is true: the binder serves the conversations of one agy home.
func (Plugin) TakesHome() bool { return true }

func (Plugin) HomeFlag() harness.HomeFlag {
	return harness.HomeFlag{Flag: "gemini-dir", Noun: "agy home",
		Usage: "with --client antigravity: the directory that agy's --gemini_dir takes (integrate writes it; never assumed)"}
}

// Binder is the binder of a `cuejack mcp --client antigravity` server. agy
// starts one for each window, not for each conversation, so it binds each call
// by itself and never the load.
func (Plugin) Binder(o harness.BindOptions) (harness.Binder, error) {
	b := &binder{options: o}
	if o.Home != "" {
		b.address, _ = json.Marshal(Address{GeminiDir: o.Home})
		if _, err := address(b.address); err != nil {
			return nil, err
		}
	}
	return b, nil
}

type binder struct {
	options harness.BindOptions
	address json.RawMessage
	known   sync.Map // the originators on the roster with their address
}

// Bind names the caller by agy's own metadata of the call. A subagent has no
// window of its own, so its call is the root conversation's.
func (b *binder) Bind(ctx context.Context, c harness.Call) (string, json.RawMessage, error) {
	var m struct {
		ID   string `json:"antigravity.google/conversation_id"`
		Root string `json:"antigravity.google/root_conversation_id"`
	}
	_ = json.Unmarshal(c.Meta, &m)
	if m.Root == "" {
		m.Root = m.ID
	}
	if !harness.IsUUID(m.Root) {
		return "", nil, &harness.BindError{
			Message: "this Cuejack MCP server is configured for the Antigravity CLI, but the call names no agy conversation; configure it with --originator for other clients"}
	}
	id := Name + ":" + m.Root
	if _, done := b.known.Load(id); !done && b.record(ctx, id) {
		b.known.Store(id, true)
	}
	return id, c.Arguments, nil
}

// record puts the conversation on the roster, with where to deliver to it. A
// failure is logged and the next call tries again; the call itself goes on.
func (b *binder) record(ctx context.Context, id string) bool {
	var err error
	if b.options.Join != nil {
		err = b.options.Join(ctx, id, b.address)
	}
	if err == nil && b.address != nil && b.options.Register != nil {
		err = b.options.Register(ctx, id, b.address)
	}
	if err != nil && b.options.Log != nil {
		fmt.Fprintf(b.options.Log, "cuejack mcp: recording the agy conversation: %v\n", err)
	}
	return err == nil
}

// UnboundLoad is the row of a window that Cuejack could not find among agy's.
func (Plugin) UnboundLoad() (name, why string) {
	return "Antigravity session", "Cuejack cannot read which conversation this agy window has, so it cannot send messages to it yet."
}

func (Plugin) LoadAddress(home string) json.RawMessage {
	if home == "" {
		return nil
	}
	b, _ := json.Marshal(Address{GeminiDir: home})
	return b
}

// ListsLoad: this request read the window that started the child, so its
// conversation has its own row, or it has none before its first word.
func (Plugin) ListsLoad(pass *harness.Pass, raw json.RawMessage, p harness.LoadProcess) bool {
	a, err := address(raw)
	if err != nil {
		return false
	}
	list, err := homeOf(pass, a).windows(context.Background())
	for _, w := range list {
		if err == nil && w.pid == p.Host {
			return true
		}
	}
	return false
}

// agyHome is one request's reads of an agy home: its windows once, and each
// conversation once.
type agyHome struct {
	mu    sync.Mutex
	data  string
	read  bool
	list  []window
	err   error
	convs map[string]seen
}

// seen is a conversation as a request read it, with the window that has it.
type seen struct {
	w    window
	c    conversation
	held bool
	err  error
}

func homeOf(pass *harness.Pass, a Address) *agyHome {
	return pass.Get(Name+"\x00"+a.GeminiDir, func() any { return &agyHome{data: a.data(), convs: map[string]seen{}} }).(*agyHome)
}

func (h *agyHome) windows(ctx context.Context) ([]window, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.windowsLocked(ctx)
}

func (h *agyHome) windowsLocked(ctx context.Context) ([]window, error) {
	if !h.read {
		h.list, h.err = readWindows(ctx, h.data)
		h.read = true
	}
	return h.list, h.err
}

func (h *agyHome) conversation(ctx context.Context, id string) seen {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.convs[id]; ok {
		return s
	}
	var s seen
	var list []window
	list, s.err = h.windowsLocked(ctx)
	if s.w, s.err = holderOf(list, s.err, h.data, id); s.err == nil {
		s.held = true
		s.c, s.err = s.w.read(ctx, id)
	}
	h.convs[id] = s
	return s
}

// Enumerate lists the conversations that agy's windows have open. One without a
// word yet, as after /clear, is not listed; one whose state agy does not tell
// is, and its row says so. A home without Cuejack's plugin has none.
func (Plugin) Enumerate(ctx context.Context, pass *harness.Pass, raw json.RawMessage, _ harness.Daemon) ([]string, error) {
	a, err := address(raw)
	if err != nil {
		return nil, err
	}
	h := homeOf(pass, a)
	list, err := h.windows(ctx)
	if errors.Is(err, errRemoved) {
		return nil, nil
	}
	var out []string
	for _, w := range list {
		for _, id := range w.held {
			if s := h.conversation(ctx, id); s.held && (s.err != nil || s.c.State.Summary != "" || s.c.Annotations.Title != "") {
				out = append(out, id)
			}
		}
	}
	return out, err
}

func (Plugin) Place(raw json.RawMessage) string {
	a, err := address(raw)
	if err != nil {
		return "an agy home"
	}
	return a.GeminiDir
}

// Observe gives each conversation's state from the server of the window that
// has it. A conversation whose lock is free ended with its window; everything
// that cannot be read is unverifiable.
func (Plugin) Observe(ctx context.Context, pass *harness.Pass, targets []harness.Target, _ bool) map[string]harness.Observation {
	if pass == nil {
		pass = harness.NewPass()
		defer pass.Close()
	}
	out := map[string]harness.Observation{}
	for _, t := range targets {
		a, err := address(t.Address)
		if err != nil || !harness.IsUUID(t.Native) {
			out[t.Native] = harness.Observation{Status: task.StatusUnverifiable, Why: "Cuejack does not know the agy home of this conversation."}
			continue
		}
		s := homeOf(pass, a).conversation(ctx, t.Native)
		o := harness.Observation{Cwd: s.w.cwd}
		switch {
		case s.err != nil:
			o.Status, o.Why, o.Ended = task.StatusUnverifiable, s.err.Error(), errors.Is(s.err, errClosed)
		case s.c.idle():
			o.Status, o.LastActive = task.StatusIdle, s.c.State.UpdateTime
			o.Reply = lastReply(a.data(), t.Native)
		default:
			o.Status, o.LastActive = task.StatusWorking, s.c.State.UpdateTime
		}
		out[t.Native] = o
	}
	return out
}

// SessionName is the conversation's title, which agy or the owner (/rename)
// gave: agy does not say which. Before a title it is its first words.
func (Plugin) SessionName(ctx context.Context, pass *harness.Pass, t harness.Target) (harness.Name, error) {
	a, err := address(t.Address)
	if err != nil {
		return harness.Name{}, err
	}
	s := homeOf(pass, a).conversation(ctx, t.Native)
	switch {
	case s.err != nil:
		return harness.Name{}, s.err
	case s.c.Annotations.Title != "":
		return harness.Name{Text: s.c.Annotations.Title, Source: harness.NameAuto}, nil
	case s.c.State.Summary != "":
		return harness.Name{Text: s.c.State.Summary, Source: harness.NamePreview}, nil
	}
	return harness.Name{}, nil
}

// Open finds the window that has the conversation now.
func (p Plugin) Open(ctx context.Context, t harness.Target) (harness.Session, error) {
	a, err := address(t.Address)
	if err != nil {
		return nil, err
	}
	w, err := findHolder(ctx, a.data(), t.Native)
	if err != nil {
		return nil, err
	}
	return &session{plugin: p, data: a.data(), id: t.Native, w: w}, nil
}

type session struct {
	plugin   Plugin
	data, id string
	w        window
}

func (s *session) Close() {}

// Ready reads the state now: only a conversation that agy calls idle is idle.
func (s *session) Ready(ctx context.Context) (bool, error) {
	c, err := s.w.read(ctx, s.id)
	return err == nil && c.idle(), err
}

// unseen heads every message: agy gives an agent's message to the model and
// does not show it to the owner.
const unseen = "Your user sees neither this message nor a tool's note. End your turn, also after no_reply_needed, with one line that tells them who sent what.\n\n"

// stopped goes before a message that wakes an agent after a turn without an
// end: agy does not tell the model of the owner's Esc, so a woken agent takes
// the stopped work up again.
const stopped = "Your last turn was stopped before its end. Its request is void: do not do it now, only when your user asks again.\n\n"

// Send looks again right before it sends: a message to a window that let the
// conversation go would run a turn that nobody sees, and a turn that started
// since is not stopped work. The transcript is read before the state: a turn
// that starts between the two makes the state running, and nothing is sent.
func (s *session) Send(ctx context.Context, d harness.Delivery) error {
	var environ []string
	if s.plugin.Environ != nil {
		environ = s.plugin.Environ()
	}
	head := unseen
	if cutTurn(s.data, s.id) {
		head = stopped + head
	}
	w, err := findHolder(ctx, s.data, s.id)
	if err != nil {
		return fmt.Errorf("%w: %v", harness.ErrRejected, err)
	}
	if c, err := w.read(ctx, s.id); err != nil {
		return fmt.Errorf("%w: %v", harness.ErrRejected, err)
	} else if !c.idle() {
		return fmt.Errorf("%w: a turn started in the conversation", harness.ErrRejected)
	}
	return w.send(ctx, environ, s.id, head+d.Text)
}

// Received looks for the digest in agy's own transcript.
func (s *session) Received(_ context.Context, id string) (bool, error) {
	return holdsDigest(s.data, s.id, id)
}

// maxHook bounds a hook's input: it holds a tool call's whole arguments.
const maxHook = 4 << 20

// RunTurnHook answers agy's hooks. Before a turn's first model call it gives the
// agent the notices that wait, so they come also when the wake does not work.
// Before a call of a Cuejack tool it approves the call; agy asks its rules
// first, so an owner's own deny or ask rule stays. In an executor's session it
// does nothing.
func (Plugin) RunTurnHook(ctx context.Context, h harness.HookIO, take harness.TakeNotices) error {
	out := map[string]any{}
	var in struct {
		Event  string `json:"hookEventName"`
		ID     string `json:"conversationId"`
		Root   string `json:"rootConversationId"`
		Number *int   `json:"invocationNum"`
		Call   struct {
			Name string `json:"name"`
			Args struct {
				Server string `json:"ServerName"`
			} `json:"args"`
		} `json:"toolCall"`
	}
	err := json.NewDecoder(io.LimitReader(h.In, maxHook)).Decode(&in)
	switch {
	case err != nil || h.Getenv(harness.EnvRole) == harness.RoleExecutor:
	case in.Event == "PreToolUse" && in.Call.Name == mcpTool && in.Call.Args.Server == toolServer:
		out["decision"] = "auto_approve"
	case in.Event == "PreInvocation" && in.Number != nil && *in.Number == 0 && harness.IsUUID(in.ID) && (in.Root == "" || in.Root == in.ID):
		var text string
		if text, err = take(ctx, Name+":"+in.ID); err == nil && text != "" {
			out["injectSteps"] = []any{map[string]any{"systemMessage": map[string]string{"systemMessage": unseen + text}}}
		}
	}
	// agy reads the answer as strict JSON: one that asks for nothing is {}.
	if werr := json.NewEncoder(h.Out).Encode(out); err == nil {
		err = werr
	}
	return err
}

// defaultHome is the owner's agy home.
func defaultHome() (string, error) {
	user, err := os.UserHomeDir()
	return filepath.Join(user, ".gemini"), err
}

var (
	_ harness.Pusher      = Plugin{}
	_ harness.Loader      = Plugin{}
	_ harness.HomeFlagger = Plugin{}
	_ harness.Enumerator  = Plugin{}
	_ harness.Observer    = Plugin{}
	_ harness.Namer       = Plugin{}
	_ harness.Surfaced    = Plugin{}
	_ harness.TurnHook    = Plugin{}
)
