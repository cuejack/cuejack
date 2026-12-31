package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/worktree"
)

// Link methods on host.sock.
const (
	MethodHello    = "_cuejack/hello"
	MethodJournal  = "_cuejack/journal"
	MethodPrompt   = "_cuejack/prompt"
	MethodDecide   = "_cuejack/approval/decide"
	MethodApproval = "_cuejack/approval/get"
	MethodCancel   = "_cuejack/cancel"
	MethodClose    = "_cuejack/close"
	MethodReport   = "_cuejack/report"
	MethodSend     = "_cuejack/send"
	// MethodAsk is a send to the originator with the ask mark.
	MethodAsk      = "_cuejack/ask"
	MethodResolve  = "_cuejack/resolve"
	MethodSteer    = "_cuejack/steer"
	MethodFollowUp = "_cuejack/followup"
	maxJournalPage = 500
	// maxHelloApprovals bounds the pending approvals hello summarizes.
	maxHelloApprovals = 1000
)

// Link error codes.
const (
	CodeStale       = -32010 // wrong incarnation, task or attempt
	CodeConflict    = -32011 // repeated identity with different content
	CodeBusy        = -32012 // a turn is running or draining
	CodeBlocked     = -32013 // an uncertain turn blocks the session
	CodeClosed      = -32014
	CodeRejected    = -32015 // invalid or unattributable report
	CodeUnavailable = -32016 // the adapter could not be started
	CodeCancelled   = -32017 // the prompt was cancelled before receipt
	CodeSettings    = -32018 // next-turn settings could not be applied; the turn did not start
	CodeFollowUp    = -32019 // a report not recorded: held followUps were shown instead
)

func rpcErr(code int, format string, args ...any) *acp.RPCError {
	return &acp.RPCError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Control identifies the session incarnation, task and attempt a control
// targets. A control that does not match the host's current turn is stale.
type Control struct {
	Incarnation string `json:"incarnation"`
	TaskID      string `json:"taskId"`
	AttemptID   string `json:"attemptId"`
}

// CloseParams closes the session; DeleteSession asks for the harness
// session's delete after the adapter stops.
type CloseParams struct {
	Control
	DeleteSession bool `json:"deleteSession,omitempty"`
}

type PromptParams struct {
	Control
	Nonce string `json:"nonce"`
	Text  string `json:"text"`
	// Settings, when set, is applied before the turn starts (once per
	// revision); a failure refuses the prompt with CodeSettings.
	Settings *Settings `json:"settings,omitempty"`
	// LeaveOut is the owner's leave-out list now, for an adapter this prompt
	// starts; nil keeps the one before.
	LeaveOut *harness.LeaveOut `json:"leaveOut,omitempty"`
	// HandInTo, on a swarm member's turn that is not the finalizer's, is
	// the finalizer's name: the member hands in by message, so the turn's
	// prompt says so and its task_done is refused.
	HandInTo string `json:"handInTo,omitempty"`
	// Files are the read-only files the text names, in its order: the
	// host gives the images among them natively where the adapter declares
	// images.
	Files []PromptFile `json:"files,omitempty"`
	// FilesNote names the files of the text that are gone now. It follows the
	// text in what the adapter gets and is no part of the prompt's identity:
	// a repeat of the nonce may say more.
	FilesNote string `json:"filesNote,omitempty"`
}

// PromptFile is a stored file a prompt names.
type PromptFile struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Media string `json:"media"`
	Size  int64  `json:"size"`
	// SHA256 is what the file's bytes must hash to: an image an agent
	// changed is not given natively.
	SHA256 string `json:"sha256"`
}

type DecideParams struct {
	Control
	ApprovalID string `json:"approvalId"`
	OptionID   string `json:"optionId,omitempty"`
	Cancelled  bool   `json:"cancelled,omitempty"`
}

// ResolveParams records the owner's verification that an uncertain turn's work
// has stopped. It names the uncertain turn like any other control.
type ResolveParams struct {
	Control
	Reason string `json:"reason"`
	// ConfirmStopped is the owner's assertion that the work stopped. It is
	// accepted only for processes the host could not observe; processes the
	// host can see running are refused regardless.
	ConfirmStopped bool `json:"confirmStopped,omitempty"`
}

// CancelParams cancels one attempt. A prompt this host never received is
// recorded as cancelled by attempt and nonce, and refused from then on; a
// received prompt cancels only its own turn.
type CancelParams struct {
	Control
	Nonce string `json:"nonce,omitempty"`
}

// SteerParams steers a message into the running turn of the attempt it
// names. MessageID fences it: a message is steered at most once.
type SteerParams struct {
	Control
	MessageID string `json:"messageId"`
	Text      string `json:"text"`
}

// SteerView is a steer's state: Outcome is SteerPending while the adapter
// has not answered, then SteerSteered, SteerNewTurn, SteerQueued (not
// delivered, Reason says why) or SteerUnknown.
type SteerView struct {
	MessageID string `json:"messageId"`
	AttemptID string `json:"attemptId"`
	Outcome   string `json:"outcome"`
	Reason    string `json:"reason,omitempty"`
}

type ReportParams struct {
	Incarnation string `json:"incarnation"`
	Report      Report `json:"report"`
}

// SendParams is a message an executor sends through its bridge. SendID is
// minted by the bridge per tool call, so its retries record it once. An
// ask (MethodAsk) has no To: it goes to the originator.
type SendParams struct {
	Incarnation string `json:"incarnation"`
	SendID      string `json:"sendId"`
	To          string `json:"to"`
	Text        string `json:"text"`
	// Files are spool files of this session (MethodSpool), in order.
	Files []files.Spooled `json:"files,omitempty"`
}

// SendResult is the journal receipt of a send: persisted for delivery, not
// delivered.
type SendResult struct {
	Seq       int64  `json:"seq"`
	AttemptID string `json:"attemptId"`
	Duplicate bool   `json:"duplicate"`
}

type JournalParams struct {
	Cursor int64 `json:"cursor"`
	Limit  int   `json:"limit,omitempty"`
	// WaitMillis, when set, holds a read that finds no record after Cursor
	// until one is synced, the host stops or this many milliseconds pass
	// (at most maxJournalWait); the page is empty only then.
	WaitMillis int `json:"waitMillis,omitempty"`
}

// maxJournalWait bounds how long a journal read is held.
const maxJournalWait = 5 * time.Minute

type TurnView struct {
	Turn       int      `json:"turn"`
	TaskID     string   `json:"taskId"`
	AttemptID  string   `json:"attemptId"`
	Nonce      string   `json:"nonce"`
	Phase      string   `json:"phase"`
	StopReason string   `json:"stopReason,omitempty"`
	Error      string   `json:"error,omitempty"`
	Idle       bool     `json:"idle,omitempty"`
	ReportSeq  int64    `json:"reportSeq,omitempty"`
	Activity   []string `json:"activity,omitempty"`
	// SettingsRevision is the last adjustment revision the session answered;
	// Settings are the settings in effect, by config option category.
	SettingsRevision int64             `json:"settingsRevision,omitempty"`
	Settings         map[string]string `json:"settings,omitempty"`
	// SettingsCleared maps the speed revision SettingsRevision cleared to
	// the normal tier because the new model does not offer the targeted one.
	SettingsCleared map[string]string `json:"settingsCleared,omitempty"`
	// Unverified lists settings in effect the adapter could not confirm.
	Unverified []string `json:"unverified,omitempty"`
}

// ApprovalTool is a permission request's tool call: its summarized ACP fields
// and Detail, a bounded text of what the call will do, a line for each field
// of its own rawInput (else its locations), the same way for every adapter. A
// title can be generic ("Run command"); the detail lets a decider see the
// operation without reading activity.
type ApprovalTool struct {
	acp.ToolCallRef
	Detail string `json:"detail,omitempty"`
}

// ApprovalView is one approval in full (`_cuejack/approval/get`): at most one
// request body (1 MiB) per read.
type ApprovalView struct {
	ApprovalID string                 `json:"approvalId"`
	Turn       int                    `json:"turn"`
	ToolCall   ApprovalTool           `json:"toolCall"`
	Options    []acp.PermissionOption `json:"options"`
	State      string                 `json:"state"`
	Outcome    string                 `json:"outcome,omitempty"`
	OptionID   string                 `json:"optionId,omitempty"`
	// Request is the adapter's request params verbatim while pending.
	Request      json.RawMessage `json:"request,omitempty"`
	RequestBytes int             `json:"requestBytes"`
}

// ApprovalSummary is a pending approval as hello lists it: bounded
// metadata only, so hello stays small however many requests are pending.
// The body is read with ApprovalParams.
type ApprovalSummary struct {
	ApprovalID   string `json:"approvalId"`
	Turn         int    `json:"turn"`
	Name         string `json:"name,omitempty"`
	Kind         string `json:"kind,omitempty"`
	Summary      string `json:"summary"`
	Detail       string `json:"detail,omitempty"`
	RequestBytes int    `json:"requestBytes"`
}

type ApprovalParams struct {
	ApprovalID string `json:"approvalId"`
}

type Hello struct {
	Session       string             `json:"session"`
	Incarnation   string             `json:"incarnation"`
	Generation    int                `json:"generation"`
	PID           int                `json:"pid"`
	Head          int64              `json:"head"`
	ACPSessionID  string             `json:"acpSessionId,omitempty"`
	Capabilities  json.RawMessage    `json:"capabilities,omitempty"`
	ConfigOptions []acp.ConfigOption `json:"configOptions,omitempty"`
	Settings      map[string]string  `json:"settings,omitempty"`
	Unverified    []string           `json:"unverified,omitempty"`
	Turn          *TurnView          `json:"turn,omitempty"`
	Blocked       bool               `json:"blocked"`
	// Approvals are the pending ones, at most 1000 (ApprovalsOmitted
	// counts the rest); Questions likewise.
	Approvals        []ApprovalSummary `json:"approvals"`
	ApprovalsOmitted int               `json:"approvalsOmitted,omitempty"`
	Questions        []QuestionSummary `json:"questions"`
	QuestionsOmitted int               `json:"questionsOmitted,omitempty"`
	Closed           bool              `json:"closed"`
	// Wakes is the last wakes record, when it holds any (host-wakes.md).
	Wakes *SessionWakes `json:"wakes,omitempty"`
	// Adapter is "running" while an adapter process runs, "asleep" after the
	// host stopped an idle one, else empty; QuietSince is when the journal
	// last gained a record.
	Adapter    string    `json:"adapter,omitempty"`
	QuietSince time.Time `json:"quietSince,omitzero"`
	// Prewakes counts the session's pre-wakes by signal; PrewokeAt is when
	// the running adapter was pre-woken while no prompt has followed.
	Prewakes  map[string]PrewakeCount `json:"prewakes,omitempty"`
	PrewokeAt time.Time               `json:"prewokeAt,omitzero"`
	// Tier is the latest account notice of this host's adapters, nil before
	// any. It is live state, never journaled.
	Tier *TierNotice `json:"tier,omitempty"`
	// Spooled are the spool files on disk that records name, with the
	// record's seq.
	Spooled map[string]int64 `json:"spooled,omitempty"`
}

// TierNotice is the subscription tier the session's adapter last told in its
// account notice, "" when it named none, for the profile's provider and
// account. Seq counts this host's notices, from 1: the daemon takes a tier
// only when Seq grew since its last look.
type TierNotice struct {
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Tier     string `json:"tier"`
	Seq      int64  `json:"seq"`
}

type JournalPage struct {
	Records []json.RawMessage `json:"records"`
	Next    int64             `json:"next"`
}

type ReportResult struct {
	Seq       int64 `json:"seq"`
	Duplicate bool  `json:"duplicate"`
	Late      bool  `json:"late"`
	// TypedUnknown says why the typed fields were recorded as unknown: a
	// second invalid report of the attempt.
	TypedUnknown string `json:"typedUnknown,omitempty"`
	// HeadUnverified says why the head was recorded as not verified.
	HeadUnverified string `json:"headUnverified,omitempty"`
}

var (
	identPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,200}$`)
	noncePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)
)

// serve accepts link connections until Run closes the listener. Any other
// Accept error ends the host process at once, as a crash does: a host that
// stopped accepting would keep its lock while every dial waits in the
// backlog, and the daemon would never start one that serves. The next host
// recovers the session from the journal.
func (h *Host) serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "host: the link stopped accepting connections: %v\n", err)
			os.Exit(1)
		}
		var peer *acp.Peer
		ready := make(chan struct{})
		peer = acp.NewPeer(conn, conn, func(f acp.Frame) error {
			if f.IsRequest() {
				<-ready
				go h.handle(peer, f)
			}
			return nil
		})
		close(ready)
		go func() { <-peer.Done(); conn.Close() }()
	}
}

func (h *Host) handle(peer *acp.Peer, f acp.Frame) {
	h.mu.Lock()
	before := h.j.States()
	h.mu.Unlock()
	result, e := h.dispatch(f, peer.Done())
	if e == nil {
		// Every acknowledgement follows a durable journal: each state record
		// was synced at its write. A call that wrote one also syncs the
		// timeline records it wrote after it; a call that wrote none (a read)
		// syncs nothing.
		h.mu.Lock()
		if h.j.States() != before {
			if err := h.syncLocked(); err != nil {
				e = rpcErr(acp.CodeInternalError, "journal: %v", err)
			}
		} else if h.fatal != nil {
			e = rpcErr(acp.CodeInternalError, "journal: %v", h.fatal)
		}
		h.mu.Unlock()
	}
	if e != nil {
		_ = peer.RespondError(f.ID, e)
		return
	}
	_ = peer.Respond(f.ID, result)
	if f.Method == MethodClose {
		h.finish()
	}
}

func decodeParams(f acp.Frame, v any) *acp.RPCError {
	if err := json.Unmarshal(f.Params, v); err != nil {
		return rpcErr(acp.CodeInvalidParams, "invalid params: %v", err)
	}
	return nil
}

// dispatch answers one request; gone closes when its connection does, which
// ends a held journal read.
func (h *Host) dispatch(f acp.Frame, gone <-chan struct{}) (any, *acp.RPCError) {
	switch f.Method {
	case MethodHello:
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.helloLocked(), nil
	case MethodJournal:
		var p JournalParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		if p.Limit <= 0 || p.Limit > maxJournalPage {
			p.Limit = maxJournalPage
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		// A read syncs nothing: it sees the records already synced.
		if h.fatal != nil {
			return nil, rpcErr(acp.CodeInternalError, "journal: %v", h.fatal)
		}
		if p.WaitMillis > 0 {
			grown := h.j.Grown(p.Cursor)
			h.mu.Unlock()
			t := time.NewTimer(min(time.Duration(p.WaitMillis)*time.Millisecond, maxJournalWait))
			select {
			case <-grown:
			case <-t.C:
			case <-h.done:
			case <-gone:
				// Nobody reads the answer: the caller closed its link.
				t.Stop()
				h.mu.Lock()
				return nil, rpcErr(acp.CodeInternalError, "the link closed")
			}
			t.Stop()
			h.mu.Lock()
		}
		records, next := h.j.Read(p.Cursor, p.Limit, JournalPageBytes)
		return JournalPage{Records: records, Next: next}, nil
	case MethodApproval:
		var p ApprovalParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		a := h.st.Approvals[p.ApprovalID]
		if a == nil {
			return nil, rpcErr(acp.CodeInvalidParams, "no approval %q in this session", p.ApprovalID)
		}
		return h.approvalView(a), nil
	case MethodQuestion:
		var p QuestionParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		q := h.st.Questions[p.QuestionID]
		if q == nil {
			return nil, rpcErr(acp.CodeInvalidParams, "no question %q in this session", p.QuestionID)
		}
		return h.questionView(q), nil
	case MethodAnswer:
		var p AnswerParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.answer(p)
	case MethodPrompt:
		var p PromptParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.prompt(p)
	case MethodDecide:
		var p DecideParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.decide(p)
	case MethodCancel:
		var p CancelParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.cancel(p)
	case MethodClose:
		var p CloseParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.close(p)
	case MethodSpool:
		var p SpoolParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.spool(p)
	case MethodReport:
		var p ReportParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.report(p)
	case MethodSend:
		var p SendParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.send(p, false)
	case MethodAsk:
		var p SendParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.send(p, true)
	case MethodSteer:
		var p SteerParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.steer(p)
	case MethodFollowUp:
		var p FollowUpParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.followUp(p)
	case MethodSleep:
		var p SleepParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.sleep(p)
	case MethodWake:
		var p WakeParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.wake(p)
	case MethodResolve:
		var p ResolveParams
		if e := decodeParams(f, &p); e != nil {
			return nil, e
		}
		return h.resolve(p)
	}
	return nil, rpcErr(acp.CodeMethodNotFound, "unknown method %s", f.Method)
}

func (h *Host) helloLocked() Hello {
	out := Hello{Session: h.spec.Session, Incarnation: h.spec.Incarnation, Generation: h.st.Generation, PID: os.Getpid(),
		Head: h.j.Head(), ACPSessionID: h.st.ACPSessionID, Capabilities: h.st.Capabilities,
		ConfigOptions: h.st.ConfigOptions, Settings: maps.Clone(h.st.Settings), Unverified: sortedKeys(h.st.Unverified), Closed: h.st.Closed,
		Approvals: []ApprovalSummary{}, Questions: []QuestionSummary{}, Adapter: h.adapterLocked(), QuietSince: h.quietSince.UTC()}
	out.Prewakes = maps.Clone(h.st.Prewakes)
	out.Spooled = h.spooledLocked()
	if out.Adapter == AdapterRunning {
		out.PrewokeAt = h.st.Prewoke.At
	}
	if !h.st.Wakes.Zero() {
		w := h.st.Wakes
		out.Wakes = &w
	}
	if h.tierSeq > 0 {
		out.Tier = &TierNotice{Provider: h.prof.Provider, Account: h.prof.Account(h.plugins), Tier: h.tier, Seq: h.tierSeq}
	}
	if t := h.st.Last(); t != nil {
		v := h.viewLocked(t)
		out.Turn = &v
		out.Blocked = t.Phase() == PhaseUncertain
	}
	for _, a := range h.st.Pending(0) {
		if len(out.Approvals) == maxHelloApprovals {
			out.ApprovalsOmitted++
			continue
		}
		title := a.ToolCall.Title
		if title == "" {
			title = a.ToolCall.Name
		}
		out.Approvals = append(out.Approvals, ApprovalSummary{ApprovalID: a.ID, Turn: a.Turn, Name: OneLine(a.ToolCall.Name, 128),
			Kind: OneLine(a.ToolCall.Kind, 64), Summary: OneLine(title, LineLimit), Detail: a.ToolCall.Detail, RequestBytes: len(a.Request)})
	}
	for _, q := range h.st.PendingQuestions(0) {
		if len(out.Questions) == maxHelloApprovals {
			out.QuestionsOmitted++
			continue
		}
		out.Questions = append(out.Questions, QuestionSummary{QuestionID: q.ID, Turn: q.Turn, Mode: q.Mode, Summary: OneLine(q.Message, LineLimit),
			RequestBytes: len(q.Request)})
	}
	return out
}

func (h *Host) viewLocked(t *Turn) TurnView {
	return TurnView{Turn: t.N, TaskID: t.TaskID, AttemptID: t.AttemptID, Nonce: t.Nonce, Phase: t.Phase(),
		StopReason: t.StopReason, Error: t.Error, Idle: t.Idle, ReportSeq: t.ReportSeq, Activity: t.Activity,
		SettingsRevision: h.st.AdjustRevision, Settings: maps.Clone(h.st.Settings), SettingsCleared: maps.Clone(h.st.AdjustCleared),
		Unverified: sortedKeys(h.st.Unverified)}
}

// checkLocked rejects a control for another incarnation, a closed session, or
// a task/attempt other than the current turn's.
func (h *Host) checkLocked(c Control) (*Turn, *acp.RPCError) {
	if c.Incarnation != h.spec.Incarnation {
		return nil, rpcErr(CodeStale, "stale incarnation %q", c.Incarnation)
	}
	if h.st.Closed {
		return nil, rpcErr(CodeClosed, "session is closed")
	}
	t := h.st.Last()
	if t == nil || t.TaskID != c.TaskID || t.AttemptID != c.AttemptID {
		return nil, rpcErr(CodeStale, "control for task %q attempt %q is not the current turn", c.TaskID, c.AttemptID)
	}
	return t, nil
}

func (h *Host) prompt(p PromptParams) (any, *acp.RPCError) {
	if !identPattern.MatchString(p.TaskID) || !identPattern.MatchString(p.AttemptID) || !noncePattern.MatchString(p.Nonce) || strings.TrimSpace(p.Text) == "" {
		return nil, rpcErr(acp.CodeInvalidParams, "prompt needs taskId, attemptId, a nonce and text")
	}
	if p.Settings != nil && !p.Settings.valid() {
		return nil, rpcErr(acp.CodeInvalidParams, "settings need a positive revision and mode, model, thought_level or speed values")
	}
	if p.LeaveOut != nil && p.LeaveOut.Check() != nil {
		return nil, rpcErr(acp.CodeInvalidParams, "leaveOut: %v", p.LeaveOut.Check())
	}
	// admit is held through admission and the durable intent, never across
	// the write: a stuck adapter must not block cancel or recovery.
	h.admit.Lock()
	admitted := false
	defer func() {
		if !admitted {
			h.admit.Unlock()
		}
	}()
	h.mu.Lock()
	if p.Incarnation != h.spec.Incarnation {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "stale incarnation %q", p.Incarnation)
	}
	if t := h.st.ByNonce(p.Nonce); t != nil {
		defer h.mu.Unlock()
		if t.TaskID != p.TaskID || t.AttemptID != p.AttemptID || t.Text != p.Text || t.HandInTo != p.HandInTo {
			return nil, rpcErr(CodeConflict, "nonce %s already used with different content", p.Nonce)
		}
		return h.viewLocked(t), nil // a repeated prompt returns the original state
	}
	if e := h.admissibleLocked(p.AttemptID, p.Nonce); e != nil {
		h.mu.Unlock()
		return nil, e
	}
	h.offerLeaveOutLocked(p.LeaveOut)
	h.mu.Unlock()
	// A new turn never starts outside the session's directory (a context
	// worktree deleted meanwhile); a repeated nonce answered above is not
	// affected. The refusal comes before any intent.
	if st, err := os.Stat(h.spec.Cwd); err != nil || !st.IsDir() {
		return nil, rpcErr(CodeUnavailable, "the session's working directory %s is missing; the turn was not started", h.spec.Cwd)
	}
	ad, err := h.ensureAdapter(nil, p.Settings)
	if errors.Is(err, errReaderBusy) {
		return nil, rpcErr(CodeBusy, "%v", err) // the daemon asks again
	}
	if e := signInAsked(err); e != nil {
		return nil, e
	}
	if err != nil {
		return nil, rpcErr(CodeUnavailable, "adapter unavailable: %v", err)
	}
	if e := h.adjustBeforeTurn(ad, p); e != nil {
		return nil, e
	}
	// What runs before the turn is not the turn's: the harness's own
	// helpers (its MCP servers, an app-server) and earlier turns' jobs.
	// Read before the intent and the lock: ps may take seconds.
	before, beforeErr := h.background(ad)
	blocks := []acp.ContentBlock{}
	var images []string
	h.mu.Lock()
	caps := h.st.Capabilities
	h.mu.Unlock()
	if len(p.Files) > 0 && acp.ImageSupported(caps) {
		blocks, images = h.imageBlocks(p.Files)
	}
	h.mu.Lock()
	// Rechecked under the lock that commits the intent, so a cancel before
	// receipt and this prompt cannot both succeed.
	if e := h.admissibleLocked(p.AttemptID, p.Nonce); e != nil {
		h.mu.Unlock()
		return nil, e
	}
	n := len(h.st.Turns) + 1
	text := p.Text
	if p.FilesNote != "" {
		text += "\n\n" + p.FilesNote
	}
	sent := composePrompt(p.AttemptID, p.Nonce, text, h.leaveOutNoteLocked(ad), p.HandInTo)
	// The intent is durable before the first byte reaches the adapter.
	if err := h.commitLocked(RecPromptIntent, n, promptIntent{TaskID: p.TaskID, AttemptID: p.AttemptID, Nonce: p.Nonce, Text: p.Text, Sent: sent,
		HandInTo: p.HandInTo, Images: images}); err != nil {
		h.mu.Unlock()
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	sessionID := h.st.ACPSessionID
	ad.toldLeaveOut = true
	h.running = ad
	h.before.n, h.before.ad, h.before.procs, h.before.err = n, ad, before, beforeErr
	view := h.viewLocked(h.st.Turn(n))
	h.mu.Unlock()
	admitted = true
	h.admit.Unlock()
	go h.sendTurn(ad, n, sessionID, append([]acp.ContentBlock{acp.TextBlock(sent)}, blocks...), before, beforeErr)
	return view, nil
}

func (h *Host) admissibleLocked(attempt, nonce string) *acp.RPCError {
	if h.st.Closed || h.stopping {
		return rpcErr(CodeClosed, "session is closed or the host is stopping")
	}
	if _, ok := h.st.CancelledPrompts[attempt]; ok || h.st.CancelledNonce(nonce) {
		return rpcErr(CodeCancelled, "attempt %s was cancelled before the prompt was received", attempt)
	}
	if h.st.ByAttempt(attempt) != nil {
		return rpcErr(CodeConflict, "attempt %s was already prompted with another nonce", attempt)
	}
	if h.gate.steerOpen() {
		// A steer names only the session: its late answer must not find
		// this prompt's turn running.
		return rpcErr(CodeBusy, "a steer to the adapter is not answered yet")
	}
	if t := h.st.Last(); t != nil && t.Blocking() {
		if t.Phase() == PhaseUncertain {
			return rpcErr(CodeBlocked, "turn %d is uncertain; owner resolution is required", t.N)
		}
		return rpcErr(CodeBusy, "turn %d is %s", t.N, t.Phase())
	}
	return nil
}

func (h *Host) decide(p DecideParams) (any, *acp.RPCError) {
	h.mu.Lock()
	t, e := h.checkLocked(p.Control)
	if e != nil {
		h.mu.Unlock()
		return nil, e
	}
	a := h.st.Approvals[p.ApprovalID]
	if a == nil || a.Turn != t.N {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "approval %q does not belong to the current turn", p.ApprovalID)
	}
	outcome := acp.Selected(p.OptionID)
	if p.Cancelled {
		outcome = acp.Cancelled()
	} else {
		valid := false
		for _, o := range a.Options {
			valid = valid || o.OptionID == p.OptionID
		}
		if !valid {
			h.mu.Unlock()
			return nil, rpcErr(acp.CodeInvalidParams, "option %q is not offered", p.OptionID)
		}
	}
	if a.State != "pending" {
		defer h.mu.Unlock()
		if a.State == "decided" && a.Outcome == outcome.Outcome && a.OptionID == outcome.OptionID {
			return h.approvalView(a), nil // a repeated decision returns the original
		}
		return nil, rpcErr(CodeConflict, "approval %s is %s", a.ID, a.State)
	}
	send, err := h.decideLocked(h.ad, a, outcome, "link")
	view := h.approvalView(a)
	h.mu.Unlock()
	if err != nil {
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	go send() // durable already; a stuck adapter must not hold the approver
	return view, nil
}

// approvalView includes the request verbatim while the approval is pending,
// so an approver that reconnects sees the exact command or patch.
func (h *Host) approvalView(a *Approval) ApprovalView {
	v := ApprovalView{ApprovalID: a.ID, Turn: a.Turn, ToolCall: a.ToolCall, Options: a.Options, State: a.State, Outcome: a.Outcome, OptionID: a.OptionID,
		RequestBytes: len(a.Request)}
	if a.State == "pending" {
		v.Request = a.Request
	}
	return v
}

func (h *Host) cancel(p CancelParams) (any, *acp.RPCError) {
	h.mu.Lock()
	if p.Incarnation != h.spec.Incarnation {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "stale incarnation %q", p.Incarnation)
	}
	if h.st.Closed {
		h.mu.Unlock()
		return nil, rpcErr(CodeClosed, "session is closed")
	}
	t := h.st.ByAttempt(p.AttemptID)
	if t == nil {
		defer h.mu.Unlock()
		return h.cancelUnreceivedLocked(p)
	}
	if t.TaskID != p.TaskID || (p.Nonce != "" && t.Nonce != p.Nonce) {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "attempt %q belongs to another task or nonce", p.AttemptID)
	}
	if t != h.st.Last() {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "attempt %q is not the current turn", p.AttemptID)
	}
	if t.Phase() != PhaseRunning {
		if t.Ended && t.Idle && t.ReportSeq == 0 && !t.CancelRequested && t.Verdict == "" {
			return h.cancelCycle(t) // unlocks
		}
		defer h.mu.Unlock()
		return h.viewLocked(t), nil // already cancelling or finished: nothing to act on
	}
	if err := h.commitLocked(RecCancelRequested, t.N, controlIDs{TaskID: t.TaskID, AttemptID: t.AttemptID}); err != nil {
		h.mu.Unlock()
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	ad, sessionID := h.ad, h.st.ACPSessionID
	var sends []func()
	for _, a := range h.st.Pending(t.N) {
		send, err := h.decideLocked(ad, a, acp.Cancelled(), "cancel")
		if err != nil {
			h.mu.Unlock()
			return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
		}
		sends = append(sends, send)
	}
	for _, q := range h.st.PendingQuestions(t.N) {
		send, err := h.answerLocked(ad, q, acp.ElicitationResponse{Action: acp.ActionCancel}, "cancel")
		if err != nil {
			h.mu.Unlock()
			return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
		}
		sends = append(sends, send)
	}
	view := h.viewLocked(t)
	stopping := h.stopping
	h.mu.Unlock()
	if ad != nil && !stopping {
		// The stop deadline starts now, independent of the writes below,
		// which a stuck adapter may block until it is stopped.
		go h.cancelWatchdog(t.N, ad)
		go func() {
			_ = ad.client.Cancel(sessionID)
			for _, send := range sends {
				send()
			}
		}()
	}
	return view, nil
}

// cancelCycle stops the session's own work after turn t ended idle, with h.mu
// held, which it releases: it cancels the approvals and questions that wait
// and, while a cycle the session started runs, cancels that cycle through the
// adapter (sendCycleCancel); a cycle still running after the cancel timeout
// stops the adapter (cycleWatchdog), whose exit clears the wakes. The end of
// that work settles the ledger's cancel. Each repeat cancels what waits; a
// cycle is cancelled once.
func (h *Host) cancelCycle(t *Turn) (any, *acp.RPCError) {
	ad := h.ad
	var sends []func()
	for _, a := range h.st.Pending(t.N) {
		send, err := h.decideLocked(ad, a, acp.Cancelled(), "cancel")
		if err != nil {
			h.mu.Unlock()
			return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
		}
		sends = append(sends, send)
	}
	for _, q := range h.st.PendingQuestions(t.N) {
		send, err := h.answerLocked(ad, q, acp.ElicitationResponse{Action: acp.ActionCancel}, "cancel")
		if err != nil {
			h.mu.Unlock()
			return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
		}
		sends = append(sends, send)
	}
	// The cycle is named by what makes it this one: the adapter, its
	// session, the turn it follows and its running edge.
	c := &cycleCancel{n: t.N, ad: ad, sessionID: h.st.ACPSessionID, at: h.st.Wakes.CycleAt}
	if old := h.cycleCancel; ad == nil || h.stopping || h.st.Wakes.Cycle != harness.CycleRunning || (old != nil && old.same(c)) {
		c = nil
	} else {
		h.cycleCancel = c
	}
	view := h.viewLocked(t)
	h.mu.Unlock()
	if c != nil {
		go h.sendCycleCancel(c)
		go h.cycleWatchdog(c)
	}
	if ad != nil && len(sends) > 0 {
		go func() {
			for _, send := range sends {
				send()
			}
		}()
	}
	return view, nil
}

// cycleCancel is one cancelled session cycle.
type cycleCancel struct {
	n         int
	ad        *adapterProc
	sessionID string
	at        time.Time // its running edge
	// sending: the session/cancel write is in progress; wedged: it did not
	// end within the cancel timeout, so the watchdog stops ad, and closes
	// stopped once ad is stopped. Guarded by h.mu.
	sending, wedged bool
	stopped         chan struct{}
}

func (c *cycleCancel) same(o *cycleCancel) bool {
	return c.n == o.n && c.ad == o.ad && c.sessionID == o.sessionID && c.at.Equal(o.at)
}

// cycleLocked reports whether c is still the cycle that runs: the same
// adapter and session, no turn admitted since and the same running edge.
func (h *Host) cycleLocked(c *cycleCancel) bool {
	last := h.st.Last()
	return h.ad == c.ad && h.st.ACPSessionID == c.sessionID && last != nil && last.N == c.n && !h.stopping && !h.st.Closed &&
		h.st.Wakes.Cycle == harness.CycleRunning && h.st.Wakes.CycleAt.Equal(c.at)
}

// sendCycleCancel writes session/cancel for cycle c under the gate that
// admits prompts, so no prompt is admitted between its check and its
// write: a cycle that ended, or a turn admitted since, gets nothing. A
// write the watchdog found wedged keeps the gate until the watchdog has
// stopped the adapter, so the next prompt or close never reuses it.
func (h *Host) sendCycleCancel(c *cycleCancel) {
	h.admit.Lock()
	defer h.admit.Unlock()
	h.mu.Lock()
	ok := h.cycleLocked(c)
	c.sending = ok
	h.mu.Unlock()
	if !ok {
		return
	}
	_ = c.ad.client.Cancel(c.sessionID)
	h.mu.Lock()
	c.sending = false
	wedged := c.wedged
	h.mu.Unlock()
	if wedged {
		<-c.stopped
	}
}

// cycleWatchdog bounds a cycle cancel by the cancel timeout. A write still
// in progress then means an adapter that does not read its input: the
// watchdog stops that adapter, whatever the cycle did since; the write
// holds the gate meanwhile, so no prompt can be admitted, and the stop
// ends the write. Otherwise, under the gate, it stops the adapter only
// when the same cycle still runs.
func (h *Host) cycleWatchdog(c *cycleCancel) {
	select {
	case <-time.After(h.millis(h.spec.CancelMillis, defaultCancelMillis)):
	case <-c.ad.exited:
		return
	case <-h.done:
		return
	}
	h.mu.Lock()
	if c.sending {
		c.wedged, c.stopped = true, make(chan struct{})
	}
	wedged := c.wedged
	h.mu.Unlock()
	if wedged {
		// A stop that fails leaves the adapter marked stopping: no prompt
		// reuses it, and no adapter starts while its group remains, so
		// releasing the gate hands over nothing live.
		h.stopAdapter(c.ad)
		close(c.stopped)
		return
	}
	h.admit.Lock()
	defer h.admit.Unlock()
	h.mu.Lock()
	still := h.cycleLocked(c)
	h.mu.Unlock()
	if still {
		h.stopAdapter(c.ad)
	}
}

// resolve unblocks an uncertain turn on the owner's word that its work has
// stopped, after checking that the turn's own execution processes (its
// adapter's group and the descendants this host recorded) are gone. While any
// visibly remain it conflicts and the turn keeps blocking. When the stop could
// not observe them all, it also conflicts unless the owner asserts the stop
// (confirmStopped), which is journaled as owner evidence. A repeated resolve
// returns the resolved turn.
func (h *Host) resolve(p ResolveParams) (any, *acp.RPCError) {
	if strings.TrimSpace(p.Reason) == "" || len(p.Reason) > 4096 {
		return nil, rpcErr(acp.CodeInvalidParams, "resolve needs a reason of at most 4 KiB")
	}
	h.mu.Lock()
	t, e := h.checkLocked(p.Control)
	if e == nil && t.Phase() == PhaseResolved {
		defer h.mu.Unlock()
		return h.viewLocked(t), nil
	}
	if e == nil && t.Phase() != PhaseUncertain {
		e = rpcErr(CodeConflict, "turn %d is %s, not uncertain", t.N, t.Phase())
	}
	if e != nil {
		h.mu.Unlock()
		return nil, e
	}
	n, terminated, group, leader, procs, unverifiable := t.N, t.Terminated, t.ExecGroup, t.ExecLeader, t.ExecProcs, t.ExecUnverifiable
	h.mu.Unlock()
	// The turn's own execution processes must be gone. An adapter started
	// later (for the recovery's history load) is not one of them. Processes
	// the host can see running are refused even with the owner's assertion;
	// the assertion only covers what the host could not observe.
	basis := BasisVerified
	var settled []Proc
	if !terminated {
		if group != 0 && !adapterGroupGone(group, leader) {
			return nil, rpcErr(CodeConflict, "the uncertain turn's adapter process group %d is still running; stop it before resolving", group)
		}
		visible, unreadable, err := classify(procs)
		if len(visible) > 0 {
			return nil, rpcErr(CodeConflict, "%d of the uncertain turn's processes are still running (first pid %d); stop them before resolving", len(visible), visible[0].PID)
		}
		if len(unreadable) > 0 || unverifiable {
			if !p.ConfirmStopped {
				why := "its stop could not observe all of its processes"
				if len(unreadable) > 0 {
					why = fmt.Sprintf("%d cannot be checked now: %v", len(unreadable), err)
				}
				return nil, rpcErr(CodeConflict, "the uncertain turn's processes are unverifiable (%s); verify they stopped yourself, then resolve with confirmStopped", why)
			}
			basis = BasisOwnerAsserted
			// The assertion also settles, for the adapter fence, each process
			// whose recorded start no reading can compare; it would block
			// every later adapter otherwise.
			for _, u := range unreadable {
				if !u.known() {
					settled = append(settled, u)
				}
			}
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	t = h.st.Turn(n)
	if t.Phase() == PhaseResolved {
		return h.viewLocked(t), nil
	}
	if t.Phase() != PhaseUncertain {
		return nil, rpcErr(CodeConflict, "turn %d is %s, not uncertain", t.N, t.Phase())
	}
	if err := h.commitLocked(RecResolved, t.N, resolvedRecord{TaskID: t.TaskID, AttemptID: t.AttemptID, Reason: p.Reason, Basis: basis, Settled: settled, Group: group}); err != nil {
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	return h.viewLocked(t), nil
}

// cancelUnreceivedLocked records cancellation evidence for a prompt this host
// never received. From then on a prompt with that attempt or nonce is refused,
// so the work never starts. A repeat returns the same answer.
func (h *Host) cancelUnreceivedLocked(p CancelParams) (any, *acp.RPCError) {
	view := TurnView{TaskID: p.TaskID, AttemptID: p.AttemptID, Nonce: p.Nonce, Phase: PhaseNeverSent}
	if old, ok := h.st.CancelledPrompts[p.AttemptID]; ok {
		if old.TaskID != p.TaskID || old.Nonce != p.Nonce {
			return nil, rpcErr(CodeConflict, "attempt %s was cancelled with another task or nonce", p.AttemptID)
		}
		return view, nil
	}
	if !identPattern.MatchString(p.TaskID) || !identPattern.MatchString(p.AttemptID) || !noncePattern.MatchString(p.Nonce) {
		return nil, rpcErr(acp.CodeInvalidParams, "cancel of an unreceived prompt needs taskId, attemptId and its nonce")
	}
	if h.st.ByNonce(p.Nonce) != nil || h.st.CancelledNonce(p.Nonce) {
		return nil, rpcErr(CodeConflict, "nonce %s belongs to another attempt", p.Nonce)
	}
	if err := h.commitLocked(RecPromptCancelled, 0, promptCancelled{TaskID: p.TaskID, AttemptID: p.AttemptID, Nonce: p.Nonce}); err != nil {
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	return view, nil
}

func (h *Host) close(p CloseParams) (any, *acp.RPCError) {
	c := p.Control
	h.admit.Lock()
	defer h.admit.Unlock()
	h.mu.Lock()
	if c.Incarnation != h.spec.Incarnation {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "stale incarnation %q", c.Incarnation)
	}
	if h.st.Closed {
		h.mu.Unlock()
		return map[string]bool{"closed": true}, nil
	}
	if t := h.st.Last(); t != nil {
		if t.TaskID != c.TaskID || t.AttemptID != c.AttemptID {
			h.mu.Unlock()
			return nil, rpcErr(CodeStale, "close names task %q attempt %q, not the last turn", c.TaskID, c.AttemptID)
		}
		if t.Blocking() {
			h.mu.Unlock()
			if t.Phase() == PhaseUncertain {
				return nil, rpcErr(CodeBlocked, "turn %d is uncertain", t.N)
			}
			return nil, rpcErr(CodeBusy, "turn %d is %s", t.N, t.Phase())
		}
	} else if c.TaskID != "" || c.AttemptID != "" {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "no turn has run in this session")
	}
	if err := h.commitLocked(RecClosed, 0, nil); err != nil {
		h.mu.Unlock()
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	h.stopping = true
	ad, sid := h.ad, h.st.ACPSessionID
	h.mu.Unlock()
	// No harness deletes a session while its adapter runs: Claude Code writes
	// its exit metadata into the transcript when it stops. The delete runs
	// after the close, in the driver's background queue through the
	// delete-only host: the record says it is pending.
	out := SessionCleanup{SessionID: sid, Reason: KeptDeferred}
	switch {
	case !p.DeleteSession:
		out.Reason = KeptNotAsked
	case out.SessionID == "":
		out.Reason = KeptNoSession
	}
	h.recordCleanup(out)
	if ad != nil {
		ad.stopping.Store(true)
		_ = ad.stdin.Close()
		select {
		case <-ad.exited:
		case <-time.After(3 * time.Second):
		}
		h.stopAdapter(ad)
	}
	return map[string]bool{"closed": true}, nil
}

// report records an executor's task_done report. It must name an attempt this
// session was prompted with; a repeated report returns the original.
func (h *Host) report(p ReportParams) (any, *acp.RPCError) {
	r := p.Report
	// headUnverified is the host's to set, never the executor's.
	r.HeadUnverified = ""
	// git runs before the lock: it can take seconds.
	headErr, unverified := checkHead(h.spec.Cwd, r.Typed)
	h.mu.Lock()
	defer h.mu.Unlock()
	// A call that records nothing leaves its spool files to no one.
	defer h.dropUnrecordedLocked(r.Files)
	if p.Incarnation != h.spec.Incarnation {
		return nil, rpcErr(CodeStale, "stale incarnation %q", p.Incarnation)
	}
	if r.AttemptID == "" {
		return nil, rpcErr(CodeRejected, "attemptId is required")
	}
	t := h.st.ByAttempt(r.AttemptID)
	if t == nil {
		return nil, rpcErr(CodeRejected, "attempt %q was not prompted in this session", r.AttemptID)
	}
	if t.ReportSeq != 0 {
		prev := h.st.Reports[r.AttemptID]
		return ReportResult{Seq: t.ReportSeq, Duplicate: true, Late: prev.Late}, nil
	}
	if t.HandInTo != "" {
		return nil, rpcErr(CodeRejected, "%s", HandIn(t.HandInTo))
	}
	if r.Outcome != "succeeded" && r.Outcome != "failed" {
		return nil, rpcErr(CodeRejected, "outcome must be succeeded or failed")
	}
	if strings.TrimSpace(r.Summary) == "" || len(r.Summary) > 64<<10 || len(r.Commits) > 200 || len(r.Checks) > 200 || len(r.Questions) > 50 ||
		!shortItems(r.Commits, r.Checks, r.Questions) {
		return nil, rpcErr(CodeRejected, "report needs a summary (at most 64 KiB) and bounded lists (items of at most 1 KiB)")
	}
	if e := h.checkSpooledLocked(r.Files); e != nil {
		return nil, e
	}
	// The first invalid typed fields of an attempt are refused, so the
	// executor can fix them in the same turn; the next invalid report is
	// journaled as it is, and the ledger keeps them as unknown.
	typedErr := r.Typed.Check()
	if typedErr != nil && !h.refusedTyped[r.AttemptID] {
		if h.refusedTyped == nil {
			h.refusedTyped = map[string]bool{}
		}
		h.refusedTyped[r.AttemptID] = true
		return nil, rpcErr(CodeRejected, "%v. Fix it and call task_done again, or leave the typed fields out. "+
			"A second invalid call is recorded without the typed fields", typedErr)
	}
	// A head that is not a commit is refused once, on its own count; the next
	// report keeps it, marked not verified.
	if typedErr == nil && headErr != nil {
		if !h.refusedHead[r.AttemptID] {
			if h.refusedHead == nil {
				h.refusedHead = map[string]bool{}
			}
			h.refusedHead[r.AttemptID] = true
			return nil, rpcErr(CodeRejected, "head %s is not a commit in this repository. Run git rev-parse HEAD in the work tree "+
				"and give its full output as head, then call task_done again. A second call with this head is recorded with the head not verified", r.Head)
		}
		unverified = headErr.Error()
	}
	r.HeadUnverified = unverified
	late := t.Ended || t.Verdict != ""
	if err := h.flushActivityLocked(); err != nil {
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	// A followUp held for this running turn is shown instead, once; a cancel
	// keeps its priority.
	if !late && !t.CancelRequested {
		if refusal := h.showFollowUpsLocked(t); refusal != nil {
			return nil, refusal
		}
	}
	if err := h.commitLocked(RecReport, t.N, reportRecord{TaskID: t.TaskID, AttemptID: t.AttemptID, Late: late, Report: r}); err != nil {
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	// The report is durable first: listing its processes is slow and changes
	// nothing about it.
	if b := h.before; t.N == b.n && b.ad != nil && b.ad == h.ad && b.err == nil {
		go h.reportProcesses(t.N, t.TaskID, t.AttemptID, b.ad, b.procs)
	}
	if !late {
		// The model called the bridge: a model response.
		for _, a := range h.comp.reported(t.N, time.Now()) {
			if err := h.appendLocked(RecActivity, h.comp.turn, a); err != nil {
				return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
			}
		}
	}
	out := ReportResult{Seq: t.ReportSeq, Late: late}
	if typedErr != nil {
		out.TypedUnknown = typedErr.Error()
	} else {
		out.HeadUnverified = r.HeadUnverified
	}
	return out, nil
}

// checkHead checks a report's head against the repository at the session's
// working directory: refuse is set when git says it is not a commit there;
// unverified says why git could not tell. A report without a valid head needs
// no check.
func checkHead(cwd string, t outputs.Typed) (refuse error, unverified string) {
	if t.Head == "" || t.Check() != nil {
		return nil, ""
	}
	ok, err := worktree.IsCommit(context.Background(), cwd, t.Head)
	switch {
	case err != nil:
		return nil, clip("git could not check it: "+err.Error(), outputs.MaxItem)
	case !ok:
		return errors.New("not a commit in the repository of the work tree"), ""
	}
	return nil, ""
}

// reportProcesses journals, after a report, the background processes that run
// then, of those its turn started: they stop when the context closes. It
// records them as the adapter's descendants first, so a stop finds them even
// after the adapter exits. A failed listing journals nothing: the count is
// unknown.
func (h *Host) reportProcesses(n int, taskID, attemptID string, ad *adapterProc, before []Proc) {
	h.observeProcesses(ad)
	now, err := h.background(ad)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.st.Closed {
		return
	}
	_ = h.appendLocked(RecReportProcesses, n, reportProcesses{TaskID: taskID, AttemptID: attemptID, Background: startedSince(now, before)})
}

func steerView(r *steerResult) SteerView {
	return SteerView{MessageID: r.MessageID, AttemptID: r.AttemptID, Outcome: r.Outcome, Reason: r.Reason}
}

// MaxSendText bounds a sibling send's text, as a peer message body.
const MaxSendText = 16 << 10

// send journals a message the executor sends to a sibling executor or to
// its originator, attributed to the last turn (running, or ended idle),
// before it answers.
// The host never reads the ledger: the daemon binds the message at import
// (or refuses it). A repeated send id returns the original receipt.
func (h *Host) send(p SendParams, ask bool) (any, *acp.RPCError) {
	h.mu.Lock()
	defer h.mu.Unlock()
	defer h.dropUnrecordedLocked(p.Files)
	if p.Incarnation != h.spec.Incarnation {
		return nil, rpcErr(CodeStale, "stale incarnation %q", p.Incarnation)
	}
	if !identPattern.MatchString(p.SendID) {
		return nil, rpcErr(CodeRejected, "sendId is required")
	}
	if seq, ok := h.st.Sends[p.SendID]; ok {
		return SendResult{Seq: seq, Duplicate: true}, nil
	}
	if ask && p.To != "" {
		return nil, rpcErr(CodeRejected, "an ask goes to your originator; it has no to")
	}
	if !ask && (strings.TrimSpace(p.To) == "" || len(p.To) > 128 || strings.ContainsAny(p.To, " \t\r\n")) {
		return nil, rpcErr(CodeRejected, "to must be one handle from your task prompt: from the siblings list or the line \"Your originator\"")
	}
	if !sendable(p.Text) {
		return nil, rpcErr(CodeRejected, "text must be 1 byte to 16 KiB of UTF-8 without control characters; tab and newline are allowed")
	}
	if ask && len(p.Files) > 0 {
		return nil, rpcErr(CodeRejected, "an ask takes no files. Nothing was sent")
	}
	if e := h.checkSpooledLocked(p.Files); e != nil {
		return nil, e
	}
	// The last turn's attempt sends while it runs, and after it ended idle
	// (no report): a background job can wake the executor, which goes on
	// without a prompt. After that end, a report, a cancel or a verdict
	// makes the attempt stale.
	t := h.st.Last()
	if t == nil || t.Verdict != "" || (t.Ended && (!t.Idle || t.ReportSeq != 0 || t.CancelRequested)) {
		return nil, rpcErr(CodeRejected, "no turn is running in this session, and its last turn is not idle")
	}
	if err := h.flushActivityLocked(); err != nil {
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	if err := h.commitLocked(RecSend, t.N, sendRecord{Ask: ask, TaskID: t.TaskID, AttemptID: t.AttemptID, SendID: p.SendID, To: p.To, Text: p.Text, Files: p.Files}); err != nil {
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	return SendResult{Seq: h.st.Sends[p.SendID], AttemptID: t.AttemptID}, nil
}

// sendable reports whether text can be a message body: 1 byte to
// MaxSendText of UTF-8, with no control character but tab, newline and
// carriage return.
func sendable(text string) bool {
	if strings.TrimSpace(text) == "" || len(text) > MaxSendText || !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0x7f {
			return false
		}
	}
	return true
}

// shortItems reports whether every report list item is at most 1 KiB.
func shortItems(lists ...[]string) bool {
	for _, l := range lists {
		for _, s := range l {
			if len(s) > 1<<10 {
				return false
			}
		}
	}
	return true
}

// Link is a client of a host's socket.
type Link struct {
	conn net.Conn
	peer *acp.Peer
}

func Dial(socket string) (*Link, error) { return DialContext(context.Background(), socket) }

// DialContext connects within ctx's deadline and cancellation.
func DialContext(ctx context.Context, socket string) (*Link, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	return &Link{conn: conn, peer: acp.NewPeer(conn, conn, nil)}, nil
}

// Call sends one request and waits for its answer. The write and the wait
// share ctx: its deadline is the connection's deadline while the call runs,
// and its cancellation unblocks a write that a host which accepted but does
// not read would hold forever. A call cut off that way leaves the link
// unusable, so its caller closes it.
func (l *Link) Call(ctx context.Context, method string, params, result any) error {
	if d, ok := ctx.Deadline(); ok {
		_ = l.conn.SetDeadline(d)
	}
	stop := context.AfterFunc(ctx, func() { _ = l.conn.SetDeadline(time.Unix(1, 0)) })
	defer func() {
		if stop() {
			_ = l.conn.SetDeadline(time.Time{})
		}
	}()
	err := l.peer.Call(ctx, method, params, result)
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return fmt.Errorf("%s: %w", method, ctx.Err())
	case errors.Is(err, os.ErrDeadlineExceeded):
		// The connection's deadline is ctx's and may pass a moment first.
		return fmt.Errorf("%s: %w", method, context.DeadlineExceeded)
	case errors.Is(err, acp.ErrDisconnected) && errors.Is(err, io.EOF):
		// The connection ended at the host's side: its process ended, or
		// the host closed this one connection.
		return fmt.Errorf("the link to the host closed before it answered: %w", err)
	}
	return err
}

func (l *Link) Close() error { return l.conn.Close() }
