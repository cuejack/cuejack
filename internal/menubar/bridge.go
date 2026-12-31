package menubar

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

type Action struct {
	Action string `json:"action"`
	ID     string `json:"id,omitempty"`
	// IDs are the sessions to hide or to show again.
	IDs            []string `json:"ids,omitempty"`
	Option         string   `json:"option,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	Generation     *int64   `json:"generation,omitempty"`
	ConfirmStopped bool     `json:"confirmStopped,omitempty"`
	Value          *bool    `json:"value,omitempty"`
	Revision       *int64   `json:"revision,omitempty"`
	Path           string   `json:"path,omitempty"`
	Text           string   `json:"text,omitempty"`
	Key            string   `json:"key,omitempty"`
	// Agent is the session a table action seats; Seconds a new table's
	// duration, 0 for a durable one.
	Agent   string `json:"agent,omitempty"`
	Seconds *int64 `json:"seconds,omitempty"`
	// AllMacs and Risky are a connected agent's scope.
	AllMacs *bool  `json:"allMacs,omitempty"`
	Risky   string `json:"risky,omitempty"`
	// Days is the activity retention a keep-activity action sets, 0 for
	// forever.
	Days *int `json:"days,omitempty"`
	// Period, From, To, By and Machine are the Tokens page's selection.
	Period  string `json:"period,omitempty"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	By      string `json:"by,omitempty"`
	Machine string `json:"machine,omitempty"`
	// Seq is the page's number of a tokens ask; the view of its read
	// carries it back.
	Seq *int64 `json:"seq,omitempty"`
	// Inputs are a form answer, by position (acp.Input).
	Inputs []acp.Input `json:"inputs,omitempty"`
}

// MaxCopyText bounds the text of a copy action; the largest MCP
// configuration is well under 1 KiB.
const MaxCopyText = 16 << 10

// maxMessage bounds one page message before decoding: a copy action's text
// at its bound, every character escaped (\u00XX), with room for the rest.
// Every other argument has its own, smaller bound.
const maxMessage = 6*MaxCopyText + 1024

// Pasteboard is the native general pasteboard (AppKit; fakes in tests).
type Pasteboard interface {
	WriteText(string) bool
}

// CopyAnswer writes a decoded copy action's text to the pasteboard and
// returns the page call that answers it: only a write the pasteboard
// accepted is shown as copied.
func CopyAnswer(a Action, p Pasteboard) string {
	ok := a.Action == "copy" && p.WriteText(a.Text)
	return fmt.Sprintf("window.cuejackCopied&&window.cuejackCopied(%t)", ok)
}

func DecodeAction(raw []byte) (Action, error) {
	var a Action
	if len(raw) > maxMessage {
		return a, errors.New("message is too large")
	}
	// Reject duplicate keys and null arguments instead of accepting the
	// JSON decoder's last-key-wins or zero-value behavior.
	scan := json.NewDecoder(bytes.NewReader(raw))
	token, err := scan.Token()
	if err != nil || token != json.Delim('{') {
		return a, errors.New("expected an action object")
	}
	seen := map[string]bool{}
	for scan.More() {
		token, err := scan.Token()
		if err != nil {
			return a, err
		}
		key, ok := token.(string)
		if !ok || seen[key] {
			return a, errors.New("duplicate argument")
		}
		seen[key] = true
		var value json.RawMessage
		if err := scan.Decode(&value); err != nil {
			return a, err
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return a, errors.New("null argument")
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&a); err != nil {
		return a, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return a, errors.New("expected one message")
	}
	validID := func(s string) bool {
		if len(s) == 0 || len(s) > 128 {
			return false
		}
		for _, c := range s {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
				return false
			}
		}
		return true
	}
	allowed := map[string]bool{"action": true}
	fields := func(names ...string) {
		for _, n := range names {
			allowed[n] = true
		}
	}
	switch a.Action {
	case "dismiss", "ready", "song", "refresh", "quit", "start-look", "start-run", "start-leave", "start-open", "start-continue", "notifications", "setup-check", "service-install", "service-start", "service-restart", "pairing-done", "enroll", "invitation-done", "finished-close":
	case "hide", "unhide":
		fields("ids")
		if len(a.IDs) == 0 || len(a.IDs) > task.MaxRoster || slices.ContainsFunc(a.IDs, func(id string) bool { return !validID(id) }) {
			return a, errors.New("invalid agent handles")
		}
	case "agent-remove", "agent-unhide", "connect":
		fields("id")
		if !validID(a.ID) {
			return a, errors.New("invalid agent handle")
		}
	case "sheet-answer":
		// The answer to the question the popover shows; never the worker's.
		fields("id", "value")
		if !validID(a.ID) || a.Value == nil {
			return a, errors.New("an answer needs the question's id")
		}
	case "conversation":
		fields("id", "text")
		if !validID(a.ID) || len(a.Text) > 4096 {
			return a, errors.New("invalid conversation request")
		}
	case "task":
		fields("id")
		if !validID(a.ID) {
			return a, errors.New("invalid task id")
		}
	case "approve":
		fields("id", "option", "reason")
		validOption := len(a.Option) > 0 && len(a.Option) <= 256
		for _, c := range a.Option {
			if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
				validOption = false
			}
		}
		if !validID(a.ID) || !validOption {
			return a, errors.New("invalid approval or option")
		}
	case "question-accept", "question-decline":
		fields("id")
		if !validID(a.ID) {
			return a, errors.New("invalid question id")
		}
	case "question-open":
		// Opens the question's card, or closes it.
		fields("id", "value")
		if !validID(a.ID) || a.Value == nil {
			return a, errors.New("a card opens or closes by its question id")
		}
	case "question-answer":
		// The daemon checks the inputs against the form.
		fields("id", "inputs")
		if !validID(a.ID) || a.Inputs == nil {
			return a, errors.New("an answer needs a question and its inputs")
		}
	case "task-stop", "accept":
		fields("id", "generation")
		if !validID(a.ID) || a.Generation == nil || *a.Generation < 0 {
			return a, errors.New("this action needs the task and the generation the page shows")
		}
	case "resolve":
		fields("id", "generation", "reason", "confirmStopped")
		if !validID(a.ID) || a.Generation == nil || *a.Generation < 0 || strings.TrimSpace(a.Reason) == "" {
			return a, errors.New("resolution needs task, generation and evidence")
		}
	case "relay-key":
		fields("id", "key")
		if !validID(a.ID) || len(a.Key) != 64 || strings.Trim(a.Key, "0123456789abcdef") != "" {
			return a, errors.New("relay key needs a request id and a key")
		}
	case "device-revoke":
		fields("id")
		if !validID(a.ID) {
			return a, errors.New("invalid device id")
		}
	case "menubar-motion":
		// The menu bar icon motion: one of four words.
		fields("text", "revision")
		if !task.ValidMenuBarMotion(a.Text) || a.Revision == nil || *a.Revision < 0 {
			return a, errors.New("menu bar animation needs strip, island or off, and the revision")
		}
	case "theme":
		fields("text")
		if !ValidTheme(a.Text) {
			return a, errors.New("no such dark theme")
		}
	case "keep-activity":
		fields("days", "revision")
		if a.Days == nil || *a.Days < 0 || *a.Days > service.MaxActivityRetentionDays || a.Revision == nil || *a.Revision < 0 {
			return a, errors.New("keep activity needs days and revision")
		}
	case "tokens":
		// The selection of the Tokens page; the daemon checks the
		// range against today.
		fields("period", "from", "to", "by", "machine", "seq")
		date := func(s string) bool { _, err := time.Parse(time.DateOnly, s); return err == nil }
		ranged := a.Period == PeriodRange
		if !slices.Contains([]string{PeriodToday, Period7, Period30, PeriodRange}, a.Period) ||
			!slices.Contains([]string{service.UsageByModel, service.UsageByHarness, service.UsageByMachine}, a.By) ||
			a.Seq == nil || *a.Seq < 0 || *a.Seq > 1<<53 || a.Machine != "" && !validID(a.Machine) || ranged != (a.From != "") || ranged != (a.To != "") || ranged && (!date(a.From) || !date(a.To)) {
			return a, errors.New("tokens need a number, a period, a grouping and, for a range, two dates")
		}
	case "workspace-kept", "workspace-remove":
		// A kept worktree's detail and its forced removal.
		fields("id")
		if !validID(a.ID) {
			return a, errors.New("invalid workspace id")
		}
	case "finished":
		// Opens the line of a session's finished workspaces in a project, or
		// closes it.
		fields("id", "path", "value")
		if !validID(a.ID) || a.Value == nil || !oneLine(a.Path, 4096) {
			return a, errors.New("a line of finished workspaces needs its session, its project and open or closed")
		}
	case "setup-ask":
		fields("text")
	case "open-pane":
		// A System Settings pane the setup read named.
		fields("text")
		if !strings.HasPrefix(a.Text, "x-apple.systempreferences:") || !oneLine(a.Text, 512) {
			return a, errors.New("a pane needs its System Settings URL")
		}
	case "nested", "keep", "open-to-agents", "keep-awake", "orbit":
		fields("value", "revision")
		if a.Value == nil || a.Revision == nil || *a.Revision < 0 {
			return a, errors.New("setting needs value and revision")
		}
	case "copy":
		fields("text")
		if a.Text == "" || len(a.Text) > MaxCopyText || !utf8.ValidString(a.Text) || strings.ContainsRune(a.Text, 0) {
			return a, errors.New("copy needs text of at most 16 KiB")
		}
	case "table-create":
		fields("text", "seconds")
		if !oneLine(a.Text, 160) || a.Seconds == nil || *a.Seconds < 0 {
			return a, errors.New("a new table needs a name and a duration")
		}
	case "table-join":
		fields("text")
		if !oneLine(a.Text, 2048) {
			return a, errors.New("join needs an invitation code")
		}
	case "table-invite", "table-close", "table-leave":
		fields("id")
		if !validID(a.ID) {
			return a, errors.New("invalid table id")
		}
	case "table-seat":
		fields("id", "agent")
		if !validID(a.ID) || !oneLine(a.Agent, 64) || strings.Trim(a.Agent, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-") != "" {
			return a, errors.New("seating needs a table and a session handle")
		}
	case "connection-decide":
		// The id is the request's code; an approval names its scope.
		fields("id", "value", "allMacs", "risky")
		if !validID(a.ID) || a.Value == nil || *a.Value && riskyLevels[a.Risky] == "" || !*a.Value && (a.AllMacs != nil || a.Risky != "") {
			return a, errors.New("a connection needs its code, approve or deny, and a scope to approve")
		}
	case "grant-scope":
		fields("id", "allMacs", "risky")
		if !validID(a.ID) || a.AllMacs == nil || riskyLevels[a.Risky] == "" {
			return a, errors.New("a scope needs an agent, all Macs and a Risky steps level")
		}
	case "sync-use-mine", "sync-dismiss":
		// Key is a setting that sync changed.
		fields("key")
		if a.Key == "" || !oneLine(a.Key, 256) {
			return a, errors.New("a setting that sync changed needs its key")
		}
	case "machine-rename":
		// The name is checked by the owner socket; "" clears it. No id
		// is this Mac.
		fields("id", "text")
		if a.ID != "" && !validID(a.ID) || a.Text != "" && !oneLine(a.Text, 160) {
			return a, errors.New("rename needs a pairing and a name on one line")
		}
	case "grant-revoke":
		fields("id")
		if !validID(a.ID) {
			return a, errors.New("invalid agent id")
		}
	case "workspace":
		fields("path")
		if !strings.HasPrefix(a.Path, "/") || strings.ContainsAny(a.Path, "\x00\r\n") || len(a.Path) > 4096 {
			return a, errors.New("workspace needs an absolute path")
		}
	default:
		return a, errors.New("unknown action")
	}
	if len(a.Reason) > 4096 || strings.ContainsRune(a.Reason, 0) {
		return a, errors.New("invalid reason")
	}
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(raw, &keys)
	for k := range keys {
		if !allowed[k] {
			return a, errors.New("unexpected argument: " + k)
		}
	}
	return a, nil
}

// oneLine is non-empty text of at most max bytes without control or
// format characters.
func oneLine(s string, max int) bool {
	if s == "" || len(s) > max || !utf8.ValidString(s) {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			return false
		}
	}
	return true
}

// AskScript shows a question in the page; its value is true when it did.
func AskScript(s Sheet) (string, error) {
	b, err := json.Marshal(s)
	return "!!window.cuejackAsk&&window.cuejackAsk(" + string(b) + ")", err
}

// ShownScript tells the page whether the popover is open: its Aurora
// glows move only while it is. With need it opens on Home at the first need.
func ShownScript(open, need bool) string {
	return fmt.Sprintf("window.cuejackShown&&window.cuejackShown(%t,%t)", open, need)
}
