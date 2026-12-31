// Package acptest is a scripted fake ACP agent for tests only. It speaks the
// agent side over the same peer as the client. Directives anywhere in the
// prompt text select behavior:
//
//	fake:permit          tool_call update, then request_permission; the turn ends after the answer
//	fake:bigpermit       like permit, with 2 MiB of rawInput
//	fake:permits=<n>:<b> n concurrent permission requests with b bytes of rawInput each;
//	                     the turn ends after every answer (cancelled if any was)
//	fake:slow            waits for session/cancel, then ends cancelled
//	fake:drip=<ms>       streams a tool_call update every ms until session/cancel, as a
//	                     working model does, then ends cancelled
//	fake:force-cancel    answers session/cancel with cancelled at once but keeps working,
//	                     then reports after fake:late=<ms> (like the Claude adapter's forced stop);
//	                     with fake:ps-pause-at-report it first writes State/ps.slow
//	fake:report          calls task_done on the session's first MCP server
//	fake:files=<a,b>     gives files (absolute paths, comma-separated) to that task_done and to send;
//	                     every prompt's image blocks are logged to images.log (name: mime type, bytes)
//	fake:send=<to>       first calls send on that server, to <to>, with the text
//	                     "hello from <attempt id>" (the result goes to sends.log);
//	                     with fake:send-again it calls again through a new
//	                     bridge, as a model retrying after a lost reply does
//	fake:report-permit   asks permission for that call first, naming the tool
//	fake:report-on-go    waits (up to 60 s, scaled under -race) for State/go, then calls task_done; while a
//	                     result shows waiting messages ("Not recorded:") it calls again,
//	                     as a model that handled them does
//	fake:crash           persists the user message, streams one chunk, exits
//	fake:crash-early     exits before persisting the user message
//	fake:flood=<n>       streams n agent_message_chunk updates
//	fake:calls=<n>       streams n tool_call updates
//	fake:pace=<ms>       waits ms between the updates of flood and calls (a steady
//	                     stream for a measurement)
//	fake:plan-bounded   sends a large plan twice, then 205 tool updates
//	fake:title          sends a session title with large metadata
//	fake:unknown         streams update kinds this client does not know, verbatim
//	fake:bigcalls=<n>    first waits (up to 60 s) for State/bigcalls.start, then streams n
//	                     tool calls with 8 KiB of output each (control characters, six
//	                     bytes each in JSON)
//	fake:tools-fail=<n>  first streams n tool calls that each end with status failed, with
//	                     an error text
//	fake:transcript      first streams thinking, a message in parts, a plan and a tool
//	                     call with input and output (carrying escape sequences)
//	fake:linger          survives stdin EOF for 30 s, as an orphaned harness would
//	fake:forged          like permit, but an Agent tool call titled as the bridge tool
//	fake:escape          starts a setsid'd /bin/sleep child (pid in State/escape.pid), then waits like slow
//	fake:cli-watcher     starts git's file watcher (a stand-in named git) as Claude Code
//	                     2.1.358 does for itself, in a process group of its own; the group's
//	                     pid goes to State/watcher.pid
//	fake:held-watcher    the same once State/watch exists, after the turn
//	fake:own-watcher     the same command under a shell, as an agent's tool command
//	fake:background      starts a /bin/sleep child in its own process group (pid in
//	                     State/background.pid), as a CLI starts a background job, and
//	                     ends the turn; with fake:wake, once State/wake appears (up to
//	                     60 s) it streams two tool calls with no prompt, as a woken CLI does,
//	                     and with fake:wake-send=<to> then calls send to <to>;
//	                     fake:background-report reports after starting it
//	fake:wake-task=, fake:wakeup=, fake:cycle, fake:codex-status: the session's own
//	                     background work and the cycles it starts (wakes.go)
//	fake:capacity        ends the turn at once with the message a harness sends when
//	                     the model is at capacity, as Codex does
//	fake:refusal         streams RefusalText as a model message (with a messageId) and
//	                     ends the turn with stopReason refusal, as claude-agent-acp
//	                     0.117.0 does when a classifier refuses a turn
//	fake:silent-refusal  streams a progress message (with a messageId) and ends the
//	                     turn with stopReason refusal and no explanation, as
//	                     claude-agent-acp does when the classifier gives none
//	fake:codex-refusal   streams CodexRefusalText and "\n\n" without a messageId and
//	                     fails the prompt with -32603, data {message: "Codex turn
//	                     failed.", codexErrorInfo: "cyberPolicy"}, as codex-acp 2.16.0
//	                     does for a cyber policy error; fake:codex-refusal-indented
//	                     indents the text; fake:codex-refusal-warning streams a
//	                     warning in the same framing instead (createWarningEvent)
//	                     and no refusal text; fake:codex-refusal-other names
//	                     serverOverloaded instead; fake:codex-refusal-end-turn
//	                     streams the text and ends with end_turn and no error, as
//	                     codex-acp 2.15.0 did
//	fake:api-error       fails the prompt with an RPC error, as the Claude adapter
//	                     does for an API error
//	fake:prose-limit     streams a usage limit text as a model message (with a
//	                     messageId); fake:plain-prose-limit, without one
//	fake:timed-usage-limit  writes State/error.sent, then fails the prompt with
//	                     codex-acp's typed usage limit error
//	fake:codex-usage-limit  streams Codex's usage limit text and fails the prompt
//	                     with codex-acp's Quota exceeded (-32003), reset at
//	                     CodexResetText
//	fake:claude-usage-limit  sends a rejected rate limit event (reset at
//	                     ClaudeResetsAt) and fails the prompt with the Claude
//	                     adapter's typed error (errorKind rate_limit)
//	fake:claude-rate-limits sends rate limit events of two types (one twice) and an
//	                     allowed one, then ends the turn
//	fake:auth-status=<kind> sends the Claude adapter's account notice (_auth/status_update)
//	                     of that kind before it ends the turn: "account" names the plan
//	                     "max" with an email and an organization (AuthEmail, AuthOrg);
//	                     another kind names no account
//	fake:steerable       waits for a steer (or session/cancel, or State/release); a steer is
//	                     appended to State/steers.log before its answer, joins the turn, and the turn
//	                     ends after it, reporting first when the steered text has fake:report
//	fake:ask             a tool call, then one form question (elicitation/create), as the Claude
//	                     adapter asks AskUserQuestion; the turn ends after the answer
//	                     (cancelled on a cancel action); answers go to State/answers.log
//	fake:ask-secret      like ask, with a Codex request_user_input form whose field is secret
//	                     (fake:ask-secret-int: the secret field is an integer;
//	                     fake:ask-secret-echo: the call then fails with the answer in its output)
//	fake:ask-kinds       like ask, with a form that has a field of each kind of control
//	fake:ask-permit      like ask, with a permission request waiting beside the question
//	fake:asks=<n>        n form questions at once; the turn ends after every answer
//	fake:ask-url         a URL question, then the turn ends at once (as MCP OAuth outlives
//	                     it); an accept is followed by elicitation/complete
//	fake:ask-withdraw=<ms> a form question withdrawn with $/cancel_request after ms, as
//	                     codex-acp does when Codex's autoResolutionMs expires
//	fake:ask-abandon     a request-scoped form question, then the turn ends at once with it open
//	                     (fake:ask-abandon-secret: with the secret form)
//	fake:ask-refused     in one turn, a form with a nested object property, then a form
//	                     of more than 1 MiB (each refused by the client)
//	State/prompt-result.json: a JSON object whose members every prompt result
//	                     carries beside its stop reason (an adapter's `usage` and `_meta`)
//	fake:deaf            stops reading stdin once the prompt is received (for 60 s): a
//	                     large write to it blocks; the turn still runs and answers
//
// Steering (`_session/steering`) follows FAKE_ACP_STEER: unset is the Claude
// adapter (a running turn takes it, injected; with no turn, promptRequired
// when asked, else a new turn); "codex" ignores idleBehavior, as codex-acp
// does; "late" ends the running turn first, then starts a new turn no prompt
// owns, as codex-acp does when the turn ends before the steer lands; "ended"
// ends the running turn first, then answers promptRequired, as the Claude
// adapter does when the turn settled first;
// "hold" takes the request and answers it only once State/steer.release
// exists (up to 60 s), then as the Claude adapter would at that moment;
// "failed" answers codex-acp's failed outcome; "error" answers an RPC error;
// "none" advertises no steering and does not know the method.
//
// Environment switches: FAKE_ACP_STOP_READ=1 stops reading stdin after
// session/new; FAKE_ACP_BLOCK_INIT=1 blocks in initialize (State/init.wait)
// and survives stdin EOF; FAKE_ACP_IGNORE_CONFIG=1 answers
// set_config_option without changing the value; FAKE_ACP_MODES_ONLY=1 offers
// modes through session/set_mode only; FAKE_ACP_RESOLVED_MODELS=1 lists a
// loaded session's model under a resolved id with the same name and accepts
// its alias (=renamed: under another name); FAKE_ACP_ALIASES=1 resolves an
// unlisted model value v to the listed fake-v, as claude-agent-acp resolves
// a family alias; FAKE_ACP_DROP_MODEL=<id> leaves that model out of the list
// and refuses it; FAKE_ACP_LOAD_DEFAULTS=1 loads a
// session with the default settings. For discovery: FAKE_ACP_WRITE_IN_HOMEDIR=1
// writes $HOME/fake-acp-was-here at initialize; FAKE_ACP_SPAWN_AT_START=1
// starts /bin/sleep 60 in its own session at initialize and writes its pid
// to State/spawned.pid; FAKE_ACP_BIG_MODEL=1 lists a model whose id is
// 512 KiB, so a set_config_option naming it fills a pipe.
//
// FAKE_ACP_FAIL names a method that answers -32603 with FAKE_ACP_FAIL_TEXT
// in its message and data (a canary for log tests). FAKE_ACP_SIGNED_OUT names
// a method that answers ACP's typed auth error, with SignedOutCanary in its
// message and data.
//
// FAKE_ACP_DELETE selects session/delete: unset advertises none (an
// older adapter); "1" advertises it, removes the session's State file and
// appends its id to State/deletes.log; "error" answers an RPC error;
// "hang" never answers. Each of "1", "error" and "hang" appends the
// process's working directory to State/delete-cwd.log first.
// FAKE_ACP_UUID=1 gives session/new ids in UUID form, as harnesses that
// name their files by session id have.
// FAKE_ACP_RESUME selects session/resume: unset advertises none (an older
// adapter); "1" advertises it and resumes like session/load without a
// replay (FAKE_ACP_LOAD_DEFAULTS applies), appending the id to
// State/resumes.log; "error" advertises it and answers an RPC error;
// "hang" advertises it and never answers; "hold" first writes
// State/resume.wait and waits (up to 60 s) for State/resume.release, then
// resumes as "1". FAKE_ACP_RESUME_CYCLE=1 arms fake:cycle on each resumed
// session, as a prompt with it does.
// FAKE_ACP_TITLE selects session/set_title: unset advertises none (an
// older adapter); "1" advertises it and answers; "error" advertises it and
// answers an RPC error; "hang" advertises it and never answers. Every valid set_title (params that decode, with a session id and a title) appends "<sessionId> <title>
// prompts=<n>" to State/titles.log as it arrives, n the prompts that arrived
// before it in this process (wire order, not handling order).
// session/close is advertised unless FAKE_ACP_CLOSE=none; it appends the
// id to State/closes.log and answers; with "error" it answers an RPC
// error, and with "hold" it first writes State/close.wait and waits (up to
// 60 s) for State/close.release.
// FAKE_ACP_EXIT_WRITE=1 writes State/<id>.json again at exit for each
// session this process saved, as Claude Code writes its exit metadata into
// the transcript: a delete before the exit leaves the file.
//
// FAKE_ACP_SPEED=<id> offers a speed option as both official adapters do
// (codex-acp "fast-mode", claude-agent-acp "fast"): id <id>, category
// model_config, values "off" and the fast value, listed only while the
// model is fake-a or fake-b. The fast value is "fast" for "fast-mode"
// (codex-acp 2.16.0's speed select) and "on" otherwise (claude-agent-acp's
// toggle); the other is refused. Like codex-acp, a new session starts fast when the
// owner's Codex config ($CODEX_HOME/config.toml, else ~/.codex/config.toml)
// sets service_tier = "fast", the value outlives a model switch, and each
// turn runs fast only when it holds the fast value and the model offers it: each prompt
// appends "speed=<fast|normal> model=<model>" to State/speeds.log. With
// FAKE_ACP_SPEED_SDK=1 the value follows the owner's config at each prompt
// until a set_config_option pins it, as Claude's SDK resolves fast mode
// from the owner's settings below the flag the adapter's setter installs.
// While State/speed.refuse exists, setting the option turns it off,
// sends config_option_update and answers an error. A prompt with
// fake:fast-off turns the option off by itself and sends
// config_option_update, as Claude's adapter does when the SDK cannot serve
// fast mode.
//
// History is persisted under State so a new process serves session/load, and
// every prompt is appended to State/prompts.log once received and persisted,
// so tests can prove a prompt was never resent.
package acptest

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/testenv"
)

type entry struct {
	Role string `json:"role"`
	Text string `json:"text"`
	ID   string `json:"id"`
}

type session struct {
	ID      string            `json:"id"`
	Cwd     string            `json:"cwd"`
	Servers []acp.StdioServer `json:"servers"`
	History []entry           `json:"history"`
	Config  map[string]string `json:"config"`
}

type Agent struct {
	State string
	Exit  func(code int)

	peer    *acp.Peer
	ready   chan struct{} // closed once peer is set; handle waits for it
	mu      sync.Mutex
	turns   map[string]*turn
	linger  bool
	caps    json.RawMessage // the client's capabilities at initialize
	prompts int             // session/prompt requests arrived (titles.log)
	raw     map[string]bool // sessions that asked for raw SDK messages (wakes.go)
	saved   sync.Map        // ids of the sessions this process saved
	lost    sync.Map        // ids of the sessions whose agent process ended
}

type turn struct {
	cancel chan struct{}
	once   sync.Once
	force  bool
	result chan acp.PromptResponse
	steer  chan string   // steered text the turn takes
	end    chan struct{} // closed to end a steerable turn at once (FAKE_ACP_STEER=late)
	done   chan struct{} // closed when the prompt answered
}

var (
	attemptLine  = regexp.MustCompile(`(?m)^Cuejack attempt: (\S+)$`)
	floodArg     = regexp.MustCompile(`fake:flood=(\d+)`)
	callsArg     = regexp.MustCompile(`fake:calls=(\d+)`)
	paceArg      = regexp.MustCompile(`fake:pace=(\d+)`)
	dripArg      = regexp.MustCompile(`fake:drip=(\d+)`)
	typedArg     = regexp.MustCompile(`fake:typed-report=(GO|NOGO) head=([0-9a-f]+)`)
	bigCallsArg  = regexp.MustCompile(`fake:bigcalls=(\d+)`)
	failCallsArg = regexp.MustCompile(`fake:tools-fail=(\d+)`)
	permitsArg   = regexp.MustCompile(`fake:permits=(\d+):(\d+)`)
	lateArg      = regexp.MustCompile(`fake:late=(\d+)`)
	sendArg      = regexp.MustCompile(`fake:send=(\S+)`)
	filesArg     = regexp.MustCompile(`fake:files=(\S+)`)
	wakeSendArg  = regexp.MustCompile(`fake:wake-send=(\S+)`)
)

// Serve starts the agent on the given streams.
func Serve(r io.Reader, w io.Writer, state string, exit func(int)) *Agent {
	a := &Agent{State: state, Exit: exit, turns: map[string]*turn{}, raw: map[string]bool{}, ready: make(chan struct{})}
	// The peer reads at once; a frame waits in handle until the peer is
	// published, so every request goroutine sees it.
	a.peer = acp.NewPeer(r, w, a.handle)
	close(a.ready)
	return a
}

func (a *Agent) Done() <-chan struct{} { return a.peer.Done() }

// Main serves stdio for a subprocess fake agent configured by FAKE_ACP_STATE.
func Main() {
	state := os.Getenv("FAKE_ACP_STATE")
	if path := os.Getenv("CODEX_PATH"); path != "" && state != "" {
		// Lets host tests see the Codex wrapper the adapter was given.
		_ = writeAtomic(filepath.Join(state, "codex_path"), []byte(path+"\n"))
	}
	if state != "" {
		// Lets tests see the arguments of each start, one line each.
		if f, err := os.OpenFile(filepath.Join(state, "argv.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.WriteString(strings.Join(os.Args[1:], " ") + "\n")
			_ = f.Close()
		}
	}
	// FAKE_ACP_STDERR_LINES numbered lines go to stderr before serving;
	// with FAKE_ACP_STDERR_EXIT=1 the agent then fails to start.
	if n, _ := strconv.Atoi(os.Getenv("FAKE_ACP_STDERR_LINES")); n > 0 {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "fake stderr line %06d\n", i)
		}
		_, _ = os.Stderr.WriteString(b.String())
		if os.Getenv("FAKE_ACP_STDERR_EXIT") == "1" {
			os.Exit(1)
		}
	}
	a := Serve(os.Stdin, os.Stdout, state, os.Exit)
	<-a.Done()
	if os.Getenv("FAKE_ACP_EXIT_WRITE") == "1" && state != "" {
		a.saved.Range(func(id, _ any) bool {
			b, _ := json.Marshal(map[string]any{"id": id, "exit": true})
			_ = writeAtomic(filepath.Join(state, id.(string)+".json"), b)
			return true
		})
	}
	a.mu.Lock()
	linger := a.linger || os.Getenv("FAKE_ACP_BLOCK_INIT") == "1"
	a.mu.Unlock()
	if linger {
		time.Sleep(30 * time.Second)
	}
	os.Exit(0)
}

func (a *Agent) handle(f acp.Frame) error {
	<-a.ready
	switch {
	case f.IsNotification() && f.Method == acp.MethodSessionCancel:
		var p acp.CancelNotification
		_ = json.Unmarshal(f.Params, &p)
		a.mu.Lock()
		t := a.turns[p.SessionID]
		force := t != nil && t.force
		a.mu.Unlock()
		if t != nil {
			t.once.Do(func() { close(t.cancel) })
			if force {
				t.result <- acp.PromptResponse{StopReason: "cancelled"}
			}
		}
	case f.IsRequest() && f.Method == acp.MethodSessionNew && os.Getenv("FAKE_ACP_STOP_READ") == "1":
		// Answer, then stop reading stdin: a stuck adapter.
		a.request(f)
		time.Sleep(60 * time.Second)
	case f.IsRequest() && f.Method == acp.MethodSessionPrompt:
		// Register the turn in wire order so a following session/cancel finds it.
		var p acp.PromptRequest
		_ = json.Unmarshal(f.Params, &p)
		// A forced cancel is known at registration, before a cancel can come.
		t := &turn{cancel: make(chan struct{}), result: make(chan acp.PromptResponse, 2), steer: make(chan string, 8),
			end: make(chan struct{}), done: make(chan struct{}), force: strings.Contains(string(f.Params), "fake:force-cancel")}
		a.mu.Lock()
		a.turns[p.SessionID] = t
		a.prompts++ // in arrival order, as set_title reads it
		a.mu.Unlock()
		go a.request(f)
		if strings.Contains(string(f.Params), "fake:deaf") {
			// Blocking the reader stops reading stdin, as a stuck CLI does.
			time.Sleep(60 * time.Second)
		}
	case f.IsRequest() && f.Method == acp.MethodSessionSetTitle:
		// A valid one is logged in arrival order: the prompts counted are
		// those the wire carried before it, whichever request goroutine
		// runs first. An invalid one is only answered with its error.
		if p, err := setTitleParams(f); err == nil {
			a.mu.Lock()
			n := a.prompts
			a.mu.Unlock()
			a.logLine("titles.log", fmt.Sprintf("%s %s prompts=%d", p.SessionID, p.Title, n))
		}
		go a.request(f)
	case f.IsRequest():
		go a.request(f)
	}
	return nil
}

// setTitle is a session/set_title request's params.
type setTitle struct {
	SessionID string `json:"sessionId"`
	Title     string `json:"title"`
}

// setTitleParams decodes and checks a set_title request: params that
// decode in full, with a session id and a title.
func setTitleParams(f acp.Frame) (setTitle, error) {
	var p setTitle
	if err := json.Unmarshal(f.Params, &p); err != nil {
		return setTitle{}, err
	}
	if p.SessionID == "" || p.Title == "" {
		return setTitle{}, errors.New("set_title needs a sessionId and a title")
	}
	return p, nil
}

func (a *Agent) request(f acp.Frame) {
	result, err := a.dispatch(f)
	var rpc *acp.RPCError
	if errors.As(err, &rpc) {
		_ = a.peer.RespondError(f.ID, rpc)
		return
	}
	if err != nil {
		_ = a.peer.RespondError(f.ID, &acp.RPCError{Code: acp.CodeInternalError, Message: err.Error()})
		return
	}
	_ = a.peer.Respond(f.ID, result)
	if f.Method == acp.MethodSessionPrompt {
		var p acp.PromptRequest
		if json.Unmarshal(f.Params, &p) == nil {
			a.sessionState(p.SessionID, "idle")
			a.endOpenCallsAfterResponse(p.SessionID, string(f.Params))
		}
	}
}

// SignedOutCanary stands for an account in an adapter's auth error.
const SignedOutCanary = "canary-account-7Kq"

func (a *Agent) dispatch(f acp.Frame) (any, error) {
	if text := os.Getenv("FAKE_ACP_FAIL_TEXT"); text != "" && f.Method == os.Getenv("FAKE_ACP_FAIL") {
		data, _ := json.Marshal(map[string]string{"detail": text})
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "Internal error: " + text, Data: data}
	}
	if f.Method == os.Getenv("FAKE_ACP_SIGNED_OUT") {
		return nil, &acp.RPCError{Code: acp.CodeAuthRequired, Message: "Authentication required: " + SignedOutCanary, Data: json.RawMessage(`{"account":"` + SignedOutCanary + `"}`)}
	}
	switch f.Method {
	case acp.MethodInitialize:
		var p struct {
			ClientCapabilities json.RawMessage `json:"clientCapabilities"`
		}
		_ = json.Unmarshal(f.Params, &p)
		a.mu.Lock()
		a.caps = p.ClientCapabilities
		a.mu.Unlock()
		if os.Getenv("FAKE_ACP_BLOCK_INIT") == "1" {
			_ = writeAtomic(filepath.Join(a.State, "init.wait"), []byte("ready"))
			time.Sleep(30 * time.Second)
		}
		if os.Getenv("FAKE_ACP_WRITE_IN_HOMEDIR") == "1" {
			_ = os.WriteFile(filepath.Join(os.Getenv("HOME"), "fake-acp-was-here"), []byte("x"), 0o600)
		}
		if os.Getenv("FAKE_ACP_SPAWN_AT_START") == "1" {
			c := exec.Command("/bin/sleep", "60")
			c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err := c.Start(); err == nil {
				_ = writeAtomic(filepath.Join(a.State, "spawned.pid"), []byte(strconv.Itoa(c.Process.Pid)))
			}
		}
		out := map[string]any{
			"protocolVersion": acp.ProtocolVersion,
			"agentCapabilities": map[string]any{"loadSession": true, "sessionCapabilities": map[string]any{"close": map[string]any{}},
				"promptCapabilities": map[string]any{"image": os.Getenv("FAKE_ACP_IMAGE") != "none", "embeddedContext": true}},
			"agentInfo":   map[string]any{"name": agentName(), "version": "0"},
			"authMethods": []any{},
		}
		caps := out["agentCapabilities"].(map[string]any)["sessionCapabilities"].(map[string]any)
		if os.Getenv("FAKE_ACP_DELETE") != "" {
			caps["delete"] = map[string]any{}
		}
		if os.Getenv("FAKE_ACP_RESUME") != "" {
			caps["resume"] = map[string]any{}
		}
		if os.Getenv("FAKE_ACP_TITLE") != "" {
			caps["title"] = map[string]any{}
		}
		if os.Getenv("FAKE_ACP_CLOSE") == "none" {
			delete(caps, "close")
		}
		if os.Getenv("FAKE_ACP_STEER") != "none" {
			out["_meta"] = map[string]any{"steering": map[string]any{"supported": true}}
		}
		return out, nil
	case acp.MethodSteering:
		if os.Getenv("FAKE_ACP_STEER") == "none" {
			break
		}
		return a.steered(f)
	case acp.MethodSessionDelete:
		if os.Getenv("FAKE_ACP_DELETE") == "" {
			break
		}
		return a.delete(f)
	case acp.MethodSessionNew:
		var p acp.NewSessionRequest
		if err := json.Unmarshal(f.Params, &p); err != nil {
			return nil, err
		}
		id := fmt.Sprintf("fake-%d-%d", os.Getpid(), time.Now().UnixNano())
		if os.Getenv("FAKE_ACP_UUID") == "1" {
			var b [16]byte
			_, _ = rand.Read(b[:])
			id = fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
		}
		s := &session{ID: id, Cwd: p.Cwd, Servers: sessionServers(p.McpServers, f.Params), Config: map[string]string{"mode": "default", "model": "fake-a", "effort": "low"}}
		if id := speedID(); id != "" {
			s.Config[id] = ownerSpeed()
		}
		a.mu.Lock()
		caps := a.caps
		a.mu.Unlock()
		if a.State != "" && caps != nil {
			// Written with the session, so discovery leaves no state.
			_ = writeAtomic(filepath.Join(a.State, "client_capabilities.json"), caps)
		}
		if err := a.save(s); err != nil {
			return nil, err
		}
		a.setRaw(s.ID, f.Params)
		a.logOptions(f.Method, f.Params)
		return setup(s, true), nil
	case acp.MethodSessionClose:
		if os.Getenv("FAKE_ACP_CLOSE") == "none" {
			break
		}
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(f.Params, &p); err != nil {
			return nil, err
		}
		a.logLine("closes.log", p.SessionID)
		switch os.Getenv("FAKE_ACP_CLOSE") {
		case "error":
			return nil, errors.New("close failed")
		case "hold":
			_ = writeAtomic(filepath.Join(a.State, "close.wait"), []byte("ready"))
			for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(a.State, "close.release")); err == nil {
					break
				}
			}
		}
		return map[string]any{}, nil
	case acp.MethodSessionResume:
		switch os.Getenv("FAKE_ACP_RESUME") {
		case "":
			return nil, fmt.Errorf("method not found: %s", f.Method)
		case "error":
			return nil, errors.New("resume failed")
		case "hang":
			select {}
		case "hold":
			_ = writeAtomic(filepath.Join(a.State, "resume.wait"), []byte("ready"))
			for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(a.State, "resume.release")); err == nil {
					break
				}
			}
		}
		fallthrough
	case acp.MethodSessionLoad:
		var p acp.LoadSessionRequest
		if err := json.Unmarshal(f.Params, &p); err != nil {
			return nil, err
		}
		resume := f.Method == acp.MethodSessionResume
		if resume {
			a.logLine("resumes.log", p.SessionID)
		}
		s, err := a.load(p.SessionID)
		if err != nil {
			return nil, err
		}
		s.Servers = sessionServers(p.McpServers, f.Params)
		// Like Codex, a loaded session may come back with its configured
		// settings rather than those it had.
		if os.Getenv("FAKE_ACP_LOAD_DEFAULTS") == "1" {
			s.Config = map[string]string{"mode": "default", "model": "fake-a", "effort": "low"}
			if id := speedID(); id != "" {
				s.Config[id] = ownerSpeed()
			}
		}
		// Like the Claude adapter, a loaded session may run its model under
		// the resolved id, which is not one of the listed aliases.
		if os.Getenv("FAKE_ACP_RESOLVED_MODELS") != "" && !strings.HasSuffix(s.Config["model"], resolvedSuffix) {
			s.Config["model"] += resolvedSuffix
		}
		if err := a.save(s); err != nil {
			return nil, err
		}
		for _, e := range s.History {
			if resume {
				break // a resume replays no history
			}
			a.update(s.ID, map[string]any{"sessionUpdate": e.Role + "_message_chunk", "messageId": e.ID, "content": acp.TextBlock(e.Text)})
		}
		a.setRaw(s.ID, f.Params)
		a.logOptions(f.Method, f.Params)
		if resume && os.Getenv("FAKE_ACP_RESUME_CYCLE") == "1" {
			a.backgroundWork(s, "fake:cycle")
		}
		return setup(s, false), nil
	case acp.MethodSessionSetConfig:
		var p acp.SetConfigOptionRequest
		if err := json.Unmarshal(f.Params, &p); err != nil {
			return nil, err
		}
		s, err := a.load(p.SessionID)
		if err != nil {
			return nil, err
		}
		resolvedAlias := p.ConfigID == "model" && s.Config["model"] == p.Value+resolvedSuffix
		offered := optionValues[p.ConfigID]
		if p.ConfigID == "model" {
			offered = modelValues()
			// Like claude-agent-acp resolving a family alias ("fable" names
			// claude-fable-5-2): "b" names fake-b.
			if os.Getenv("FAKE_ACP_ALIASES") == "1" && !contains(offered, p.Value) && contains(offered, "fake-"+p.Value) {
				p.Value = "fake-" + p.Value
			}
		}
		if p.ConfigID == "effort" {
			offered = efforts(s.Config["model"])
		}
		if id := speedID(); id != "" && p.ConfigID == id && fastModel(s.Config["model"]) {
			offered = []string{"off", fastValue()}
			if _, err := os.Stat(filepath.Join(a.State, "speed.refuse")); err == nil {
				// As Claude's adapter whose SDK control is rejected after the
				// SDK turned fast mode off: the update, then an error.
				s.Config[id] = "off"
				if err := a.save(s); err != nil {
					return nil, err
				}
				a.update(s.ID, map[string]any{"sessionUpdate": "config_option_update", "configOptions": configOptions(s)})
				return nil, fmt.Errorf("fast mode control rejected")
			}
		}
		if !contains(offered, p.Value) && !resolvedAlias {
			return nil, fmt.Errorf("invalid value %q for %s", p.Value, p.ConfigID)
		}
		if resolvedAlias {
			p.Value = s.Config["model"] // the alias of the running model resolves to its id
		}
		if os.Getenv("FAKE_ACP_IGNORE_CONFIG") != "1" {
			s.Config[p.ConfigID] = p.Value
		}
		if p.ConfigID == speedID() {
			s.Config[p.ConfigID+"-pinned"] = "yes"
		}
		// A model switch keeps the effort only if the new model offers it,
		// else the model's first level, as Codex resets it per model.
		if p.ConfigID == "model" {
			if levels := efforts(s.Config["model"]); len(levels) > 0 && !contains(levels, s.Config["effort"]) {
				s.Config["effort"] = levels[0]
			}
		}
		// Like a real adapter clamping the mode on a model switch: fake-c
		// runs only in the default mode.
		if p.ConfigID == "model" && p.Value == "fake-c" {
			s.Config["mode"] = "default"
		}
		// Like Claude's adapter moving the effort with the model
		// (FAKE_ACP_MODEL_SETS_THINKING=1): fake-b starts at high.
		if p.ConfigID == "model" && p.Value == "fake-b" && os.Getenv("FAKE_ACP_MODEL_SETS_THINKING") == "1" {
			s.Config["effort"] = "high"
		}
		if err := a.save(s); err != nil {
			return nil, err
		}
		return map[string]any{"configOptions": configOptions(s)}, nil
	case acp.MethodSessionSetMode:
		var p acp.SetModeRequest
		if err := json.Unmarshal(f.Params, &p); err != nil {
			return nil, err
		}
		s, err := a.load(p.SessionID)
		if err != nil {
			return nil, err
		}
		if !contains(optionValues["mode"], p.ModeID) {
			return nil, fmt.Errorf("invalid mode %q", p.ModeID)
		}
		s.Config["mode"] = p.ModeID
		return map[string]any{}, a.save(s)
	case acp.MethodSessionSetTitle:
		p, err := setTitleParams(f)
		if err != nil {
			return nil, err
		}
		switch os.Getenv("FAKE_ACP_TITLE") {
		case "":
			return nil, &acp.RPCError{Code: acp.CodeMethodNotFound, Message: "method not found: " + f.Method}
		case "error":
			return nil, errors.New("set_title failed")
		case "hang":
			select {}
		}
		return map[string]any{"title": p.Title}, nil
	case acp.MethodSessionPrompt:
		return a.withResultExtras(a.prompt(f))
	}
	return nil, fmt.Errorf("method not found: %s", f.Method)
}

// steered answers `_session/steering` as FAKE_ACP_STEER selects.
func (a *Agent) steered(f acp.Frame) (any, error) {
	var p acp.SteerRequest
	if err := json.Unmarshal(f.Params, &p); err != nil {
		return nil, err
	}
	var text strings.Builder
	for _, b := range p.Prompt {
		text.WriteString(b.Text)
	}
	mode := os.Getenv("FAKE_ACP_STEER")
	switch mode {
	case "error":
		return nil, fmt.Errorf("steer refused")
	case "failed":
		return acp.SteerResponse{Outcome: acp.SteerFailed}, nil
	}
	if mode == "hold" {
		a.logLine("steers.log", "held: "+strconv.Quote(text.String()))
		release := filepath.Join(a.State, "steer.release")
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(release); err == nil {
				break
			}
		}
	}
	a.mu.Lock()
	t := a.turns[p.SessionID]
	a.mu.Unlock()
	if t != nil && (mode == "late" || mode == "ended") {
		// The turn ends before the steer lands; the steer starts a new turn.
		close(t.end)
		<-t.done
		t = nil
	}
	if t != nil {
		// Logged before the answer: a host that crashes once it records
		// the answer must still find the steer that the adapter took.
		a.logLine("steers.log", strconv.Quote(text.String()))
		t.steer <- text.String()
		return acp.SteerResponse{Outcome: acp.SteerInjected}, nil
	}
	if mode != "codex" && mode != "late" && p.Meta != nil && p.Meta.Steering.IdleBehavior == acp.SteerPromptRequired {
		return acp.SteerResponse{Outcome: acp.SteerPromptRequired, Reason: "noRunningTurn"}, nil
	}
	a.logLine("steers.log", "new turn: "+strconv.Quote(text.String()))
	go func() {
		time.Sleep(20 * time.Millisecond)
		a.chunk(p.SessionID, "a turn no prompt owns")
	}()
	return acp.SteerResponse{Outcome: acp.SteerStartedNewTurn}, nil
}

var optionValues = map[string][]string{
	"mode":  {"default", "plan", "workspace-write"},
	"model": {"fake-a", "fake-b", "fake-c"},
}

// modelValues are the models a session lists: all but FAKE_ACP_DROP_MODEL,
// as a session whose harness configuration changed lists other models.
func modelValues() []string {
	drop := os.Getenv("FAKE_ACP_DROP_MODEL")
	var out []string
	for _, v := range optionValues["model"] {
		if v != drop {
			out = append(out, v)
		}
	}
	return out
}

// efforts are the effort levels a model offers, which differ per model as
// the real adapters' do: fake-b adds max, fake-c offers none.
func efforts(model string) []string {
	switch strings.TrimSuffix(model, resolvedSuffix) {
	case "fake-b":
		return []string{"low", "high", "max"}
	case "fake-c":
		return nil
	}
	return []string{"low", "high"}
}

// resolvedSuffix marks a model id a loaded session runs under
// (FAKE_ACP_RESOLVED_MODELS=1).
const resolvedSuffix = "-resolved"

// The reset times the fake's usage limits give: Codex's in its local text
// form (a date far ahead, so it is never "today"), the Claude SDK's in
// epoch seconds.
const (
	CodexResetText = "Oct 9th, 2099 3:05 PM"
	ClaudeResetsAt = 4099999999
)

// The refusal texts of the fake's refusals: the Claude classifier's
// explanation (fake:refusal) and the Codex cyber policy message as the
// server sent it in a real session (fake:codex-refusal).
const (
	RefusalText      = "This request was refused by the safety classifier."
	CodexRefusalText = "This content was flagged for possible cybersecurity risk. If this seems wrong, try rephrasing your request. If you’re doing authorized security work, you can apply for trusted access."
)

// The account details of the fake's account notice (fake:auth-status):
// a test checks that none of them is kept.
const (
	AuthEmail = "owner@example.invalid"
	AuthOrg   = "Example Org"
)

// modesOnly reports the FAKE_ACP_MODES_ONLY switch: modes are offered as
// session modes (session/set_mode), not as a config option.
func modesOnly() bool { return os.Getenv("FAKE_ACP_MODES_ONLY") == "1" }

// configOptions lists the session's options in the shape the official
// adapters use:
// mode and model values with names and descriptions, and an effort option (id
// "effort", category thought_level) whose levels depend on the model. Model
// fake-c offers no effort, like a real model without reasoning effort, and
// resets the mode.
func configOptions(s *session) []map[string]any {
	var out []map[string]any
	for _, id := range []string{"mode", "model", "effort"} {
		values := optionValues[id]
		if id == "model" {
			values = modelValues()
		}
		if id == "model" && os.Getenv("FAKE_ACP_BIG_MODEL") == "1" {
			values = append([]string{strings.Repeat("m", 512<<10)}, values...) // first: its set_config_option is written first
		}
		if id == "effort" {
			values = efforts(s.Config["model"])
		}
		if (id == "effort" && len(values) == 0) || (id == "mode" && modesOnly()) {
			continue
		}
		category := id
		if id == "effort" {
			category = "thought_level"
		}
		var options []map[string]string
		for _, v := range values {
			name := v
			if id == "model" {
				// Display names, as real adapters send ("Fable 5.1").
				name = "Fake " + strings.ToUpper(strings.TrimPrefix(v, "fake-"))
				if s.Config["model"] == v+resolvedSuffix {
					// Listed under the resolved id, with the same name unless
					// FAKE_ACP_RESOLVED_MODELS=renamed.
					v = s.Config["model"]
					if os.Getenv("FAKE_ACP_RESOLVED_MODELS") == "renamed" {
						name += " (renamed)"
					}
				}
			}
			option := map[string]string{"value": v, "name": name}
			if id != "effort" { // as Claude's: effort levels carry names only
				option["description"] = name + " fixture"
			}
			options = append(options, option)
		}
		out = append(out, map[string]any{"id": id, "name": id, "category": category, "type": "select", "currentValue": s.Config[id], "options": options})
	}
	if id := speedID(); id != "" && fastModel(s.Config["model"]) {
		out = append(out, map[string]any{"id": id, "name": "Fast mode", "category": "model_config", "type": "select", "currentValue": s.Config[id],
			"options": []map[string]string{{"value": "off", "name": "Off"}, {"value": fastValue(), "name": "Fast"}}})
	}
	return out
}

// speedID is the speed option's id (FAKE_ACP_SPEED), or "".
func speedID() string { return os.Getenv("FAKE_ACP_SPEED") }

// fastValue is the speed option's fast value: codex-acp's "fast-mode" select
// takes "fast" (2.16.0), claude-agent-acp's "fast" toggle takes "on".
func fastValue() string {
	if speedID() == "fast-mode" {
		return "fast"
	}
	return "on"
}

// fastModel reports whether a model offers the fast speed.
func fastModel(model string) bool {
	model = strings.TrimSuffix(model, resolvedSuffix)
	return model == "fake-a" || model == "fake-b"
}

// ownerSpeed is the speed option's value a new session starts with: the
// fast value when the owner's Codex config sets service_tier = "fast", as
// Codex's /fast writes it.
func ownerSpeed() string {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		home = filepath.Join(os.Getenv("HOME"), ".codex")
	}
	b, _ := os.ReadFile(filepath.Join(home, "config.toml"))
	if regexp.MustCompile(`(?m)^\s*service_tier\s*=\s*"fast"`).Match(b) {
		return fastValue()
	}
	return "off"
}

func setup(s *session, withID bool) map[string]any {
	out := map[string]any{"configOptions": configOptions(s)}
	if modesOnly() {
		var modes []map[string]string
		for _, m := range optionValues["mode"] {
			modes = append(modes, map[string]string{"id": m, "name": m})
		}
		out["modes"] = map[string]any{"currentModeId": s.Config["mode"], "availableModes": modes}
	}
	if withID {
		out["sessionId"] = s.ID
	}
	return out
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (a *Agent) update(sessionID string, u map[string]any) {
	_ = a.peer.Notify(acp.MethodSessionUpdate, map[string]any{"sessionId": sessionID, "update": u})
}

func (a *Agent) chunk(sessionID, text string) {
	a.update(sessionID, map[string]any{"sessionUpdate": "agent_message_chunk", "content": acp.TextBlock(text)})
}

// agentName is the name the fake gives at initialize: FAKE_ACP_AGENT_NAME
// when a test stands in for a named adapter, else its own.
func agentName() string {
	if name := os.Getenv("FAKE_ACP_AGENT_NAME"); name != "" {
		return name
	}
	return "cuejack-fake-agent"
}

// withResultExtras adds the members of State/prompt-result.json, when that
// file holds a JSON object, to a prompt's result, as an adapter adds
// `usage` and `_meta` to its answer. The stop reason stays the turn's own.
func (a *Agent) withResultExtras(result any, err error) (any, error) {
	resp, ok := result.(acp.PromptResponse)
	if err != nil || !ok || a.State == "" {
		return result, err
	}
	b, readErr := os.ReadFile(filepath.Join(a.State, "prompt-result.json"))
	out := map[string]any{}
	if readErr != nil || json.Unmarshal(b, &out) != nil {
		return result, nil
	}
	out["stopReason"] = resp.StopReason
	return out, nil
}

func (a *Agent) prompt(f acp.Frame) (any, error) {
	var p acp.PromptRequest
	if err := json.Unmarshal(f.Params, &p); err != nil {
		return nil, err
	}
	var text strings.Builder
	for _, b := range p.Prompt {
		text.WriteString(b.Text)
		if b.Type == "image" {
			data, _ := base64.StdEncoding.DecodeString(b.Data)
			a.logLine("images.log", fmt.Sprintf("%s %d", b.MimeType, len(data)))
		}
	}
	body := text.String()
	if _, lost := a.lost.Load(p.SessionID); lost {
		// As ACP's SDKs answer for a session they do not hold.
		data, _ := json.Marshal(map[string]string{"sessionId": p.SessionID})
		return nil, &acp.RPCError{Code: acp.CodeNotFound, Message: "Resource not found", Data: data}
	}
	s, err := a.load(p.SessionID)
	if err != nil {
		return nil, err
	}
	has := func(d string) bool { return strings.Contains(body, "fake:"+d) }
	pace := func() {
		if m := paceArg.FindStringSubmatch(body); m != nil {
			ms, _ := strconv.Atoi(m[1])
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
	}
	if has("crash-early") {
		a.Exit(3)
		return nil, fmt.Errorf("crash requested")
	}
	if has("linger") {
		a.mu.Lock()
		a.linger = true
		a.mu.Unlock()
	}
	s.History = append(s.History, entry{"user", body, fmt.Sprintf("u%d", len(s.History))})
	if err := a.save(s); err != nil {
		return nil, err
	}
	a.logPrompt(body) // received and persisted
	a.sessionState(s.ID, "running")
	if id := speedID(); id != "" {
		if os.Getenv("FAKE_ACP_SPEED_SDK") == "1" && s.Config[id+"-pinned"] != "yes" {
			s.Config[id] = ownerSpeed() // the owner's setting, until the setter pins the session's
		}
		speed := "normal"
		if s.Config[id] == fastValue() && fastModel(s.Config["model"]) {
			speed = "fast"
		}
		a.logLine("speeds.log", "speed="+speed+" model="+s.Config["model"])
		if has("fast-off") {
			// As Claude's adapter does when the SDK cannot serve fast mode.
			s.Config[id] = "off"
			if err := a.save(s); err != nil {
				return nil, err
			}
			a.update(s.ID, map[string]any{"sessionUpdate": "config_option_update", "configOptions": configOptions(s)})
		}
	}
	a.mu.Lock()
	t := a.turns[s.ID]
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.turns, s.ID)
		a.mu.Unlock()
		close(t.done)
	}()
	finish := func(answer string) (any, error) {
		a.chunk(s.ID, answer)
		if s, err := a.load(s.ID); err == nil {
			s.History = append(s.History, entry{"agent", answer, fmt.Sprintf("a%d", len(s.History))})
			_ = a.save(s)
		}
		// fake:agent-dies: the agent process ends in this turn; with
		// fake:agent-dies-after right after it. The adapter lives on
		// without the session (claude-agent-acp 0.119.2).
		if has("agent-dies") {
			a.lost.Store(s.ID, true)
			if !has("agent-dies-after") {
				return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "Internal error: The Claude Agent process exited unexpectedly. Please start a new session."}
			}
		}
		return acp.PromptResponse{StopReason: "end_turn"}, nil
	}
	if m := bigCallsArg.FindStringSubmatch(body); m != nil {
		n, _ := strconv.Atoi(m[1])
		start := filepath.Join(a.State, "bigcalls.start")
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(start); err == nil {
				break
			}
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("%s never appeared", start)
			}
		}
		out := strings.Repeat("\x01", 8<<10)
		for i := range n {
			a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": fmt.Sprintf("big%d", i), "title": "big", "status": "completed",
				"content": []any{map[string]any{"type": "content", "content": acp.TextBlock(out)}}})
		}
	}
	if has("plan-bounded") {
		entries := make([]map[string]string, 75)
		for i := range entries {
			status := "pending"
			if i%3 == 0 {
				status = "completed"
			}
			if i%3 == 1 {
				status = "in_progress"
			}
			entries[i] = map[string]string{"content": strings.Repeat("中\x00<>&", 100), "status": status, "priority": "medium"}
		}
		for range 2 {
			a.update(s.ID, map[string]any{"sessionUpdate": "plan", "entries": entries})
		}
		for i := range 205 {
			a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": fmt.Sprint(i), "title": "Check fixture", "status": "completed"})
		}
	}
	if has("title") {
		a.update(s.ID, map[string]any{"sessionUpdate": "session_info_update", "title": "Adapter title", "_meta": strings.Repeat("x", 4096)})
	}
	if m := failCallsArg.FindStringSubmatch(body); m != nil {
		n, _ := strconv.Atoi(m[1])
		for i := range n {
			id := fmt.Sprintf("fail%d", i)
			a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": "Run fixture", "kind": "execute", "status": "pending"})
			a.update(s.ID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "failed",
				"content": []any{map[string]any{"type": "content", "content": acp.TextBlock(fmt.Sprintf(toolFailText, i))}}})
		}
	}
	if has("transcript") {
		a.transcript(s.ID)
	}
	if m := sendArg.FindStringSubmatch(body); m != nil {
		attempt := attemptLine.FindStringSubmatch(body)
		if attempt == nil {
			return nil, fmt.Errorf("prompt does not state an attempt id")
		}
		calls := 1
		if has("send-again") {
			calls = 2
		}
		for range calls {
			args := map[string]any{"to": m[1], "text": "hello from " + attempt[1]}
			if f := filesArg.FindStringSubmatch(body); f != nil {
				args["files"] = strings.Split(f[1], ",")
			}
			result, err := a.callBridge(s, attempt[1], "send", args)
			a.logLine("sends.log", string(result))
			if err != nil {
				return nil, err
			}
		}
	}
	switch {
	case has("crash"):
		a.chunk(s.ID, "partial before crash")
		time.Sleep(50 * time.Millisecond)
		a.Exit(3)
		return nil, fmt.Errorf("crash requested")
	case has("ask"):
		return a.ask(s, t, body)
	case has("permits="):
		m := permitsArg.FindStringSubmatch(body)
		n, _ := strconv.Atoi(m[1])
		size, _ := strconv.Atoi(m[2])
		return a.permits(s, n, size)
	case has("permit") || has("forged") || has("bigpermit"):
		return a.permit(s, t, has("forged"), has("bigpermit"), has("permit-described"))
	case has("escape"):
		c := exec.Command("/bin/sleep", "60")
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := c.Start(); err != nil {
			return nil, err
		}
		// Recorded while it is this agent's unreaped child, so test cleanup
		// can stop it by identity.
		if err := testenv.Record("escape", c.Process.Pid); err != nil {
			return nil, err
		}
		if a.State != "" {
			if err := writeAtomic(filepath.Join(a.State, "escape.pid"), []byte(strconv.Itoa(c.Process.Pid)+"\n")); err != nil {
				return nil, err
			}
		}
		<-t.cancel
		return acp.PromptResponse{StopReason: "cancelled"}, nil
	case has("open-call="):
		a.openCalls(s, body)
		return finish("background command started")
	case has("wake-task=") || has("wakeup=") || has("codex-status") || has("cycle"):
		a.backgroundWork(s, body)
		return finish("background work started")
	case has("cli-watcher") || has("own-watcher"):
		var above []string
		if has("own-watcher") {
			above = []string{"/bin/sh", "-c", `"$@"; true`, "sh"}
		}
		if err := a.fileWatcher(above...); err != nil {
			return nil, err
		}
		return finish("file watcher started")
	case has("held-watcher"):
		go func() {
			for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(a.State, "watch")); err == nil {
					_ = a.fileWatcher()
					return
				}
			}
		}()
		return finish("file watcher waits")
	case has("background"):
		c := exec.Command("/bin/sleep", "60")
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := c.Start(); err != nil {
			return nil, err
		}
		go c.Wait()
		if err := testenv.Record("background", c.Process.Pid); err != nil {
			return nil, err
		}
		if a.State != "" {
			if err := writeAtomic(filepath.Join(a.State, "background.pid"), []byte(strconv.Itoa(c.Process.Pid)+"\n")); err != nil {
				return nil, err
			}
		}
		if has("wake") {
			go func() {
				wake := filepath.Join(a.State, "wake")
				for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
					if _, err := os.Stat(wake); err == nil {
						a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "woke", "title": "woke up", "status": "completed"})
						a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "woke2", "title": "still working", "status": "completed"})
						if m := wakeSendArg.FindStringSubmatch(body); m != nil {
							if attempt := attemptLine.FindStringSubmatch(body); attempt != nil {
								result, err := a.callBridge(s, attempt[1], "send", map[string]any{"to": m[1], "text": "woke up in " + attempt[1]})
								a.logLine("sends.log", fmt.Sprintf("%s %v", result, err))
							}
						}
						return
					}
				}
			}()
		}
		if has("background-report") {
			if err := a.report(s, body, "fake report with a background job"); err != nil {
				return nil, err
			}
		}
		return finish("background job started")
	case has("api-error"):
		return nil, fmt.Errorf("API Error: 529 Overloaded")
	case has("prose-limit"):
		// Model prose that quotes a limit text, as a model message (with a
		// messageId, as both adapters give model messages).
		a.update(s.ID, map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "msg-prose",
			"content": acp.TextBlock("You’ve hit your usage limit in this test fixture, not on this account.")})
		return acp.PromptResponse{StopReason: "end_turn"}, nil
	case has("plain-prose-limit"):
		// The same prose as a message without a messageId.
		return finish("You’ve hit your usage limit in this test fixture, not on this account.")
	case has("timed-usage-limit"):
		// As codex-usage-limit, after writing State/error.sent.
		if err := writeAtomic(filepath.Join(a.State, "error.sent"), []byte(time.Now().UTC().Format(time.RFC3339Nano))); err != nil {
			return nil, err
		}
		return nil, &acp.RPCError{Code: acp.CodeQuotaExceeded, Message: "You’ve hit your usage limit."}
	case has("codex-usage-limit"):
		// codex-acp 2.14.0: the Codex message as text, then ACP's Quota
		// exceeded with that message; data {poolId} when the adapter knew
		// the pool but no meter of it (AccountQuota.ts bindingMeter).
		msg := "You’ve hit your usage limit. Visit https://chatgpt.com/settings/usage to purchase more credits or try again at " + CodexResetText + "."
		a.chunk(s.ID, msg+"\n\n")
		data, _ := json.Marshal(map[string]any{"poolId": "codex"})
		return nil, &acp.RPCError{Code: acp.CodeQuotaExceeded, Message: msg, Data: data}
	case has("claude-usage-limit"):
		// claude-agent-acp 0.90.0: the SDK's rejected rate limit event as a
		// usage update's _meta, then the typed error.
		a.update(s.ID, map[string]any{"sessionUpdate": "usage_update", "used": 10, "size": 1000,
			"_meta": map[string]any{"_claude/rateLimit": map[string]any{"status": "rejected", "resetsAt": ClaudeResetsAt, "rateLimitType": "five_hour"}}})
		data, _ := json.Marshal(map[string]any{"errorKind": "rate_limit"})
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "Internal error: You've hit your limit · resets 3pm", Data: data}
	case has("auth-status="):
		// claude-agent-acp's authStatus notice (src/auth-status.ts), sent
		// mid-turn as a prompt's probe may land.
		kind := ""
		if f := strings.Fields(strings.SplitN(body, "fake:auth-status=", 2)[1]); len(f) > 0 {
			kind = f[0]
		}
		status := map[string]any{"kind": kind, "label": "Claude Max"}
		if kind == "account" {
			status["account"] = map[string]any{"email": AuthEmail, "organization": AuthOrg, "plan": "max"}
		}
		_ = a.peer.Notify("_auth/status_update", map[string]any{"authStatus": status})
		return finish("done")
	case has("claude-rate-limits"):
		// claude-agent-acp 0.90.0 forwards each rate limit event as a usage
		// update's _meta: two of five_hour (the last wins), one of
		// seven_day, and an allowed one, which carries no type.
		for _, info := range []map[string]any{
			{"status": "allowed_warning", "rateLimitType": "five_hour", "utilization": 0.5, "resetsAt": ClaudeResetsAt},
			{"status": "allowed_warning", "rateLimitType": "seven_day", "utilization": 0.25},
			{"status": "allowed_warning", "rateLimitType": "five_hour", "utilization": 0.81, "resetsAt": ClaudeResetsAt},
			{"status": "allowed"},
		} {
			a.update(s.ID, map[string]any{"sessionUpdate": "usage_update", "used": 10, "size": 1000, "_meta": map[string]any{"_claude/rateLimit": info}})
		}
		return finish("done")
	case has("codex-refusal-end-turn"):
		return finish(CodexRefusalText + "\n\n")
	case has("codex-refusal"):
		text, info := CodexRefusalText, "cyberPolicy"
		if has("codex-refusal-indented") {
			text = "    " + text
		}
		if has("codex-refusal-warning") {
			text = "Warning: local setup notice"
		}
		if has("codex-refusal-other") {
			info = "serverOverloaded"
		}
		a.chunk(s.ID, text+"\n\n")
		data, _ := json.Marshal(map[string]any{"message": "Codex turn failed.", "codexErrorInfo": info})
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "Internal error", Data: data}
	case has("silent-refusal"):
		a.update(s.ID, map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "msg-progress",
			"content": acp.TextBlock("I am checking the example now.")})
		return acp.PromptResponse{StopReason: "refusal"}, nil
	case has("refusal"):
		a.chunk(s.ID, "working on it")
		a.update(s.ID, map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "msg-refusal",
			"content": acp.TextBlock(RefusalText)})
		return acp.PromptResponse{StopReason: "refusal"}, nil
	case has("capacity"):
		return finish("Selected model is at capacity. Please try a different model.")
	case has("steerable"):
		a.chunk(s.ID, "working, open to steering")
		release := time.NewTicker(20 * time.Millisecond)
		defer release.Stop()
		for {
			select {
			case <-release.C:
				if _, err := os.Stat(filepath.Join(a.State, "release")); err == nil {
					return finish("released")
				}
			case text := <-t.steer:
				if s, err := a.load(s.ID); err == nil {
					s.History = append(s.History, entry{"user", text, fmt.Sprintf("u%d", len(s.History))})
					_ = a.save(s)
				}
				if strings.Contains(text, "fake:report") {
					if err := a.report(s, body, "report after a steer"); err != nil {
						return nil, err
					}
				}
				return finish("took the steer")
			case <-t.end:
				return finish("ended before the steer")
			case <-t.cancel:
				return acp.PromptResponse{StopReason: "cancelled"}, nil
			}
		}
	case has("drip="):
		ms, _ := strconv.Atoi(dripArg.FindStringSubmatch(body)[1])
		tick := time.NewTicker(time.Duration(max(ms, 1)) * time.Millisecond)
		defer tick.Stop()
		for i := 0; ; i++ {
			select {
			case <-t.cancel:
				return acp.PromptResponse{StopReason: "cancelled"}, nil
			case <-tick.C:
				a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": fmt.Sprintf("d%d", i), "title": "step", "status": "completed"})
			}
		}
	case has("slow"):
		<-t.cancel
		return acp.PromptResponse{StopReason: "cancelled"}, nil
	case t.force:
		a.chunk(s.ID, "working")
		go func() {
			<-t.cancel
			late := 0
			if m := lateArg.FindStringSubmatch(body); m != nil {
				late, _ = strconv.Atoi(m[1])
			}
			time.Sleep(time.Duration(late) * time.Millisecond)
			if has("ps-pause-at-report") && a.State != "" {
				// A ps stub sleeps once when it finds this marker: the first
				// process listing after the report call is slow.
				_ = writeAtomic(filepath.Join(a.State, "ps.slow"), nil)
			}
			_ = a.report(s, body, "late report after forced cancel")
		}()
		return <-t.result, nil
	case has("flood="):
		n, _ := strconv.Atoi(floodArg.FindStringSubmatch(body)[1])
		for i := 0; i < n; i++ {
			a.chunk(s.ID, fmt.Sprintf("chunk %d\n", i))
			pace()
		}
		return finish("flood done")
	case has("calls="):
		n, _ := strconv.Atoi(callsArg.FindStringSubmatch(body)[1])
		for i := 0; i < n; i++ {
			a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": fmt.Sprintf("c%d", i), "title": "step", "status": "completed"})
			pace()
		}
		return finish("calls done")
	case has("unknown"):
		a.update(s.ID, map[string]any{"sessionUpdate": "compaction_update", "compactionId": "c1", "status": "completed", "summary": "compacted"})
		a.update(s.ID, map[string]any{"sessionUpdate": "future_kind", "payload": map[string]any{"nested": []int{1, 2}}})
		a.update(s.ID, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "future_block", "data": 1}})
		return finish("unknown done")
	case has("report-permit"):
		// Announce the MCP call, then ask without a title, like codex-acp.
		a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-report", "title": "Report the task", "kind": "execute", "status": "pending"})
		pending, err := a.peer.Start(acp.MethodRequestPermission, map[string]any{
			"sessionId": s.ID, "toolCall": map[string]any{"toolCallId": "call-report", "name": "fake__cuejack__task_done", "title": "Report the task"},
			"options": []map[string]string{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}, {"optionId": "cancel", "name": "Cancel", "kind": "reject_once"}},
		})
		if err != nil {
			return nil, err
		}
		f, err := pending.Wait(context.Background())
		var out struct {
			Outcome acp.PermissionOutcome `json:"outcome"`
		}
		if err != nil || acp.Decode(f, &out) != nil || out.Outcome.OptionID != "allow" {
			return finish("report not permitted")
		}
		if err := a.report(s, body, "fake report"); err != nil {
			return nil, err
		}
		return finish("reported")
	case has("report-on-go"):
		a.chunk(s.ID, "working until State/go")
		// A safety bound, not a step limit: under -race a test that sends
		// many large messages first takes longer.
		deadline := time.Now().Add(testenv.Scale(60 * time.Second))
		for {
			if _, err := os.Stat(filepath.Join(a.State, "go")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				return finish("no go")
			}
			time.Sleep(20 * time.Millisecond)
		}
		m := attemptLine.FindStringSubmatch(body)
		if m == nil {
			return nil, fmt.Errorf("prompt does not state an attempt id")
		}
		args := map[string]any{"attemptId": m[1], "outcome": "succeeded", "summary": "fake report"}
		for range 200 {
			out, err := a.callBridge(s, m[1], "task_done", args)
			a.logLine("reports.log", string(out))
			if err != nil {
				return nil, err
			}
			if !strings.Contains(string(out), "Not recorded:") {
				break
			}
			args["summary"] = "fake report after the message"
		}
		return finish("reported")
	case has("typed-invalid-twice"):
		// Invalid typed fields twice: refused, then recorded without them.
		m := attemptLine.FindStringSubmatch(body)
		if m == nil {
			return nil, fmt.Errorf("prompt does not state an attempt id")
		}
		for range 2 {
			out, err := a.callBridge(s, m[1], "task_done", map[string]any{"attemptId": m[1], "outcome": "succeeded", "summary": "fake review", "verdict": "maybe"})
			a.logLine("reports.log", string(out))
			if err != nil {
				return nil, err
			}
		}
		return finish("reported")
	case has("typed-report="):
		// A reviewer's typed report: first with an invalid verdict, which
		// the bridge refuses, then fixed in the same turn.
		m := attemptLine.FindStringSubmatch(body)
		arg := typedArg.FindStringSubmatch(body)
		if m == nil || arg == nil {
			return nil, fmt.Errorf("typed-report needs an attempt id, a verdict and a head")
		}
		args := map[string]any{"attemptId": m[1], "outcome": "succeeded", "summary": "fake review", "verdict": "maybe", "head": arg[2]}
		bad, err := a.callBridge(s, m[1], "task_done", args)
		a.logLine("reports.log", string(bad))
		if err != nil {
			return nil, err
		}
		args["verdict"] = arg[1]
		args["run"] = []string{"make check: pass"}
		args["notRun"] = []map[string]string{{"check": "make race", "reason": "no shared state"}}
		if arg[1] == "NOGO" {
			args["findings"] = []map[string]string{{"id": "F1", "severity": "P2", "location": "a.go:1", "scenario": "empty input", "cause": "unknown is not no", "fix": "keep unknown"}}
		}
		good, err := a.callBridge(s, m[1], "task_done", args)
		a.logLine("reports.log", string(good))
		if err != nil {
			return nil, err
		}
		if strings.Contains(string(good), "is not a commit in this repository") {
			// A head the host refused: the same head again is recorded
			// not verified.
			again, err := a.callBridge(s, m[1], "task_done", args)
			a.logLine("reports.log", string(again))
			if err != nil {
				return nil, err
			}
		}
		return finish("reported")
	case has("report"):
		if err := a.report(s, body, "fake report"); err != nil {
			return nil, err
		}
		return finish("reported")
	}
	return finish("done")
}

// permits asks n permissions at once, as parallel tool calls do, each
// with size bytes of input, and answers the turn once all are answered.
func (a *Agent) permits(s *session, n, size int) (any, error) {
	var waits []*acp.Pending
	for i := range n {
		call := fmt.Sprintf("par-%d", i)
		pending, err := a.peer.Start(acp.MethodRequestPermission, map[string]any{
			"sessionId": s.ID,
			"toolCall": map[string]any{"toolCallId": call, "name": "Write", "title": fmt.Sprintf("write file %d", i), "kind": "edit",
				"rawInput": map[string]any{"path": fmt.Sprintf("f%d", i), "content": strings.Repeat("p", size)}},
			"options": []map[string]string{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}, {"optionId": "reject", "name": "Reject", "kind": "reject_once"}},
		})
		if err != nil {
			return nil, err
		}
		waits = append(waits, pending)
	}
	cancelled := false
	for _, p := range waits {
		f, err := p.Wait(context.Background())
		if err != nil {
			return nil, err
		}
		var out struct {
			Outcome acp.PermissionOutcome `json:"outcome"`
		}
		if err := acp.Decode(f, &out); err != nil {
			return nil, err
		}
		cancelled = cancelled || out.Outcome.Outcome == "cancelled"
	}
	if cancelled {
		return acp.PromptResponse{StopReason: "cancelled"}, nil
	}
	a.chunk(s.ID, "permissions answered")
	return acp.PromptResponse{StopReason: "end_turn"}, nil
}

// transcriptOutput is tool output that tries to drive the terminal: a title
// change (OSC), screen clear (CSI), a hyperlink and a C1 CSI.
// toolFailText is the error of fake:tools-fail's call %d.
const toolFailText = "failed to spawn host %d: not found"

const transcriptOutput = "ok\x1b]0;pwned\x07 tests\x1b[2J passed\x1b]8;;http://evil\x1b\\link\x1b]8;;\x1b\\ \u009b31mred\r\nend"

// transcript streams what a transcript shows, pausing between the message
// parts so the host journals them as separate records.
func (a *Agent) transcript(sessionID string) {
	a.update(sessionID, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": acp.TextBlock("Considering the tests")})
	for _, part := range []string{"Running the ", "tests now.\nThen I report."} {
		a.update(sessionID, map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "m1", "content": acp.TextBlock(part)})
		time.Sleep(300 * time.Millisecond)
	}
	a.update(sessionID, map[string]any{"sessionUpdate": "plan", "entries": []map[string]string{
		{"content": "Run the tests", "status": "completed", "priority": "high"}, {"content": "Report", "status": "pending", "priority": "medium"}}})
	a.update(sessionID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-test", "title": "Run tests", "kind": "execute", "status": "pending",
		"rawInput": map[string]any{"command": "go test ./...", "timeout": 60}})
	a.update(sessionID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-test", "status": "completed",
		"content": []any{map[string]any{"type": "content", "content": acp.TextBlock(transcriptOutput)}}})
}

// permit asks permission for a command and a patch, as the Claude adapter
// does: the request carries the tool name, rawInput and diff content. forged
// gives an Agent tool call the bridge tool's title, which is model text;
// described gives the input a description, on the call's own update too.
func (a *Agent) permit(s *session, t *turn, forged, big, described bool) (any, error) {
	call := "call-" + strconv.Itoa(len(s.History))
	title, name := "fixture command", "Bash"
	if forged {
		title, name = "mcp__cuejack_executor__task_done", "Agent"
	}
	a.update(s.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": call, "title": title, "kind": "execute", "status": "pending"})
	rawInput := map[string]any{"command": "printf fixture > effect-fixture"}
	if big {
		rawInput["content"] = strings.Repeat("b", 2<<20)
	}
	if described {
		rawInput["description"] = "Tidy the notes"
		a.update(s.ID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": call, "rawInput": rawInput})
	}
	pending, err := a.peer.Start(acp.MethodRequestPermission, map[string]any{
		"sessionId": s.ID,
		"toolCall": map[string]any{"toolCallId": call, "name": name, "title": title, "kind": "execute",
			"rawInput": rawInput,
			"content":  []any{map[string]any{"type": "diff", "path": "fixture.txt", "oldText": "old line", "newText": "FIXTURE_PATCH_BODY"}}},
		"options": []map[string]string{
			{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
			{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
		},
	})
	if err != nil {
		return nil, err
	}
	// ACP: after session/cancel the client answers pending requests with the
	// cancelled outcome, so the agent waits for that answer.
	f, err := pending.Wait(context.Background())
	if err != nil {
		return nil, err
	}
	var out struct {
		Outcome acp.PermissionOutcome `json:"outcome"`
	}
	if err := acp.Decode(f, &out); err != nil {
		return nil, err
	}
	status, answer := "failed", "permission rejected"
	switch {
	case out.Outcome.Outcome == "cancelled":
		a.update(s.ID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": call, "status": "failed"})
		return acp.PromptResponse{StopReason: "cancelled"}, nil
	case out.Outcome.OptionID == "allow":
		status, answer = "completed", "permission allowed"
	}
	a.update(s.ID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": call, "status": status})
	a.chunk(s.ID, answer)
	return acp.PromptResponse{StopReason: "end_turn"}, nil
}

// report calls task_done on the session's first MCP server, as a harness CLI
// would after the model chose the tool.
func (a *Agent) report(s *session, body, summary string) error {
	m := attemptLine.FindStringSubmatch(body)
	if m == nil {
		return fmt.Errorf("prompt does not state an attempt id")
	}
	args := map[string]any{
		"attemptId": m[1], "outcome": "succeeded", "summary": summary, "branch": "fake/branch",
		"commits": []string{"abc123"}, "checks": []string{"go test ./..."},
	}
	if f := filesArg.FindStringSubmatch(body); f != nil {
		args["files"] = strings.Split(f[1], ",")
	}
	result, err := a.callBridge(s, m[1], "task_done", args)
	a.logLine("reports.log", string(result))
	return err
}

// callBridge starts the session's first MCP server and calls one tool.
func (a *Agent) callBridge(s *session, attempt, tool string, args map[string]any) (json.RawMessage, error) {
	if len(s.Servers) == 0 {
		return nil, fmt.Errorf("no MCP server to call")
	}
	// trace.log times each step of the call, so a test that times out
	// shows which hop stalled: the bridge start, its initialize or the call.
	trace := func(step string) { a.logLine("trace.log", time.Now().Format(time.RFC3339Nano)+" "+attempt+" "+step) }
	srv := s.Servers[0]
	cmd := exec.Command(srv.Command, srv.Args...)
	cmd.Env = os.Environ()
	for _, e := range srv.Env {
		cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
	}
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	trace("bridge starting")
	if err := cmd.Start(); err != nil {
		trace("bridge start failed: " + err.Error())
		return nil, err
	}
	defer func() { in.Close(); _ = cmd.Wait(); trace("bridge exited") }()
	peer := acp.NewPeer(out, in, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := peer.Call(ctx, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "fake", "version": "0"}}, nil); err != nil {
		trace("initialize failed: " + err.Error())
		return nil, err
	}
	trace("initialized")
	_ = peer.Notify("notifications/initialized", nil)
	var result json.RawMessage
	err := peer.Call(ctx, "tools/call", map[string]any{"name": tool, "arguments": args}, &result)
	if err != nil {
		trace(tool + " failed: " + err.Error())
	} else {
		trace(tool + " answered")
	}
	return result, err
}

func (a *Agent) logPrompt(text string) { a.logLine("prompts.log", strconv.Quote(text)) }

func (a *Agent) logLine(name, line string) {
	if a.State == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(a.State, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintln(f, line)
		f.Close()
	}
}

var memory sync.Map

// delete serves session/delete as FAKE_ACP_DELETE selects.
func (a *Agent) delete(f acp.Frame) (any, error) {
	var p struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(f.Params, &p); err != nil {
		return nil, err
	}
	if wd, err := os.Getwd(); err == nil {
		a.logLine("delete-cwd.log", wd)
	}
	switch os.Getenv("FAKE_ACP_DELETE") {
	case "error":
		return nil, errors.New("delete failed")
	case "hang":
		select {}
	}
	if a.State == "" {
		memory.Delete(p.SessionID)
	} else if err := os.Remove(filepath.Join(a.State, p.SessionID+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	a.logLine("deletes.log", p.SessionID)
	return map[string]any{}, nil
}

func (a *Agent) save(s *session) error {
	a.saved.Store(s.ID, true)
	if a.State == "" {
		b, _ := json.Marshal(s)
		memory.Store(s.ID, b)
		return nil
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	// Atomic, so a loading process never reads a half-written session.
	return writeAtomic(filepath.Join(a.State, s.ID+".json"), b)
}

// writeAtomic replaces path with b by rename, so a reader that sees the file
// sees all of it.
func writeAtomic(path string, b []byte) error {
	tmp := fmt.Sprintf("%s.%d.%d.tmp", path, os.Getpid(), time.Now().UnixNano())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (a *Agent) load(id string) (*session, error) {
	var b []byte
	if a.State == "" {
		v, ok := memory.Load(id)
		if !ok {
			return nil, fmt.Errorf("unknown session %s", id)
		}
		b = v.([]byte)
	} else {
		var err error
		if b, err = os.ReadFile(filepath.Join(a.State, id+".json")); err != nil {
			return nil, fmt.Errorf("unknown session %s", id)
		}
	}
	var s session
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// fileWatcher starts Claude Code 2.1.358's file watcher command, after the
// arguments of above. Its git is this binary, which only sleeps: it does not
// record itself, since the ps of a record would be a foreign process in the
// group for a moment, and its group's leader is recorded. As the CLI's own, it ends when this process does: its stdin closes.
func (a *Agent) fileWatcher(above ...string) error {
	git := filepath.Join(a.State, "git")
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.Symlink(self, git); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	args := append(above, "/bin/sh", "-c",
		`exec 3<&0; "$@" & watcher=$!; (read -r _ <&3; kill 0) & stopper=$!; wait $watcher; kill $stopper`,
		"sh", git, "-c", "core.fsmonitor=", "fsmonitor--daemon", "run")
	c := exec.Command(args[0], args[1:]...)
	c.Env = append(os.Environ(), "CUEJACK_HOST_TEST_ROLE=watcher-git")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if _, err := c.StdinPipe(); err != nil { // open until this process ends
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait()
	if err := testenv.Record("watcher", c.Process.Pid); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(a.State, "watcher.pid"), []byte(strconv.Itoa(c.Process.Pid)+"\n"))
}
