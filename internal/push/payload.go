package push

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/display"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// Kinds of a push beyond a need's (attention): the reply to the owner's
// own message, and the summary of what the hourly bound dropped.
const (
	KindReply   = "reply"
	KindSummary = "summary"
	// KindLimit: the provider refused a turn.
	KindLimit = "limit"
)

// OpenLimits is cj.open of a limit push: the app opens its Limits page.
const OpenLimits = "limits"

// PayloadVersion is cj.v: the app ignores a version it does not know.
const PayloadVersion = 1

// maxTitle bounds a title, in characters.
const maxTitle = 128

// noName is the title of an item whose agent the status does not name.
const noName = "Cuejack"

// Alert is one push as the worker decides it, before it is encoded:
// which item, for whom it speaks and what the lock screen shows. It holds
// no text of the item: Title is a name, State a fixed word.
type Alert struct {
	// Item is the row key; Kind and ID are cj.kind and cj.id.
	Item string
	Kind string
	ID   string
	// Handle is the agent's handle, for grouping and routing; iOS does
	// not show it.
	Handle string
	Title  string
	State  string
	// Urgent items block work: they are time-sensitive.
	Urgent bool
	// Open is the page the app opens (cj.open); "" for the item's own.
	Open string
}

// stateWord is the fixed word of a need.
func stateWord(n attention.Need) string {
	switch n.Kind {
	case attention.Approval:
		return "Approval waits"
	case attention.Question:
		return "Question waits"
	case attention.Resolve:
		return "Task uncertain"
	case attention.Connection:
		return "Wants to connect"
	case attention.Prompt:
		switch n.Prompt.Kind {
		case harness.PermissionPrompt:
			return "Permission waits"
		case harness.QuestionPrompt:
			return "Question waits"
		}
		return "Prompt waits"
	}
	return "Waits"
}

// wireID is a need's id as it leaves the machine and as its row keeps
// it. A prompt's id comes from outside the daemon, so only its digest
// goes; the app makes the same digest from the prompt id it reads on
// the channel.
func wireID(n attention.Need) string {
	if n.Kind == attention.Prompt {
		return digest(n.ID)
	}
	return n.ID
}

// digest is the first 16 bytes of text's SHA-256, in hex.
func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:16])
}

// itemKey is a need's row key: its own identity. A prompt id is unique
// only in its session, so the key names the session's handle too.
func itemKey(n attention.Need) string {
	if n.Kind == attention.Prompt {
		return n.Kind + ":" + n.Handle + ":" + wireID(n)
	}
	return n.Kind + ":" + wireID(n)
}

// names gives each agent of a snapshot its push title.
// The handle itself is never a title.
type names map[string]string

// sentName is the name of agent a that may leave the machine, by the
// provenance of its recorded name.
func sentName(a service.StatusAgent) task.ShownName {
	switch a.Source {
	case task.NameOwner, task.NameUser, task.NameAuto:
		if a.Name != "" {
			return task.ShownName(a.Name)
		}
	case task.NameTask:
		if a.TaskTitled {
			shown, _ := a.Shown()
			return shown
		}
		if a.AutoName != "" {
			return task.ShownName(a.AutoName)
		}
	}
	return task.ShownName(task.Nickname(a.Handle))
}

// agentNames names the agents of snapshot st: each one's sentName, with
// the short id of its handle when another agent of the snapshot that
// has not ended has the same name.
func agentNames(st service.Status) names {
	type agent struct {
		handle string
		name   task.ShownName
		live   bool
	}
	var agents []agent
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				if a.Unbound || a.Handle == "" {
					continue
				}
				agents = append(agents, agent{a.Handle, sentName(a), a.Status != task.StatusGone && a.Status != task.StatusStopped && !a.Closed})
			}
		}
	}
	var live []task.ShownName
	for _, a := range agents {
		if a.live {
			live = append(live, a.name)
		}
	}
	shared := display.SharedNames(live)
	out := names{}
	for _, a := range agents {
		name := string(a.name)
		if a.live && shared[a.name] {
			name += " · " + display.ShortID(a.handle)
		}
		out[a.handle] = oneLine(name, maxTitle)
	}
	return out
}

// title is the push title of the agent with handle: its name, else its
// nickname when the snapshot has no row for it, else noName.
func (n names) title(handle string) string {
	if name := n[handle]; name != "" {
		return name
	}
	if handle != "" {
		return task.Nickname(handle)
	}
	return noName
}

// oneLine is s as one line of at most limit characters, without control
// or format characters.
func oneLine(s string, limit int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)), " ")
	if utf8.RuneCountInString(s) > limit {
		s = string([]rune(s)[:limit-1]) + "…"
	}
	return s
}

// needAlert is the alert of a need.
func needAlert(n attention.Need, names names) Alert {
	a := Alert{Item: itemKey(n), Kind: n.Kind, ID: wireID(n), Handle: n.Handle, State: stateWord(n), Urgent: true}
	if n.Kind == attention.Connection {
		if a.Title = oneLine(n.Connection.Client, maxTitle); a.Title == "" {
			a.Title = noName
		}
		return a
	}
	a.Title = names.title(n.Handle)
	return a
}

// itemSeparator joins a row key's kind and id.
const itemSeparator = ":"

// replyItem is the row key of the reply to owner input in.
func replyItem(in task.OwnerInput) string { return KindReply + itemSeparator + in.ID }

// replyAlert is the alert for the reply to owner input in.
func replyAlert(in task.OwnerInput, names names) Alert {
	return Alert{Item: replyItem(in), Kind: KindReply, ID: in.ID, Handle: in.To, Title: names.title(in.To), State: "Replied"}
}

// summaryHour is the hour of a summary as its row key and cj.id name it.
const summaryHour = "2006-01-02T15"

// summaryItem is the row key of the summary of the hour of at.
func summaryItem(at time.Time) string {
	return KindSummary + ":" + at.UTC().Format(summaryHour)
}

// summaryAlert says that dropped more items wait, for the summary row
// made at created.
func summaryAlert(created time.Time, dropped int) Alert {
	return Alert{Item: summaryItem(created), Kind: KindSummary, ID: created.UTC().Format(summaryHour), Title: noName, State: fmt.Sprintf("%d more wait", dropped)}
}

// limitItem is the row key of an active usage limit. The account is a
// home path: only a digest of provider, account and reset time leaves
// the machine.
func limitItem(l service.LimitView) string {
	return KindLimit + itemSeparator + digest(l.Provider+"\x00"+l.Account+"\x00"+l.ResetsAt)
}

// limitAlert is the alert of an active usage limit, with the reset time
// on loc's clock.
func limitAlert(l service.LimitView, loc *time.Location, now time.Time) Alert {
	state := "Limit reached"
	if at, err := time.Parse(time.RFC3339, l.ResetsAt); err == nil {
		state += " · resets " + clockOf(at.In(loc), now)
	} else if seen, err := time.Parse(time.RFC3339Nano, l.SeenAt); err == nil {
		// A late push (a restart, a new device) is not a fresh fact.
		state += " · reset time unknown · seen " + clockOf(seen.In(loc), now)
	}
	title := oneLine(l.Provider, maxTitle)
	if r, size := utf8.DecodeRuneInString(title); size > 0 {
		title = string(unicode.ToUpper(r)) + title[size:]
	} else {
		title = noName
	}
	id := strings.TrimPrefix(limitItem(l), KindLimit+itemSeparator)
	return Alert{Item: limitItem(l), Kind: KindLimit, ID: id, Title: title, State: state, Open: OpenLimits}
}

// clockOf words at on the clock: "16:50" within a day of now, else
// "Tue 09:00".
func clockOf(at, now time.Time) string {
	if d := at.Sub(now); d < 24*time.Hour && d > -24*time.Hour {
		return at.Format("15:04")
	}
	return at.Format("Mon 15:04")
}

// Machine is this Mac as a payload names it: its machine id, which the
// phone has from its pairing, and its display name.
type Machine struct{ ID, Name string }

type apsAlert struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type aps struct {
	Alert    apsAlert `json:"alert"`
	Sound    string   `json:"sound"`
	ThreadID string   `json:"thread-id"`
	Level    string   `json:"interruption-level"`
}

type cj struct {
	V       int    `json:"v"`
	Machine string `json:"machine"`
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Handle  string `json:"handle,omitempty"`
	Open    string `json:"open,omitempty"`
}

type alertPayload struct {
	APS aps `json:"aps"`
	CJ  cj  `json:"cj"`
}

// Encode is the alert's request for the device token.
func (a Alert) Encode(m Machine, token redact.Secret, env string, at time.Time) (Request, error) {
	// A handle is an identifier the daemon made; one that has another
	// form does not go.
	handle := a.Handle
	if !handleForm.MatchString(handle) {
		handle = ""
	}
	thread := "m:" + m.ID
	if handle != "" {
		thread += "/a:" + handle
	}
	level := "active"
	if a.Urgent {
		level = "time-sensitive"
	}
	body := a.State
	if name := oneLine(m.Name, 64); name != "" {
		body += " · " + name
	}
	raw, err := json.Marshal(alertPayload{
		APS: aps{Alert: apsAlert{Title: a.Title, Body: body}, Sound: "default", ThreadID: thread, Level: level},
		CJ:  cj{V: PayloadVersion, Machine: m.ID, Kind: a.Kind, ID: a.ID, Handle: handle, Open: a.Open},
	})
	if err != nil || len(raw) > MaxPayload {
		return Request{}, errors.New("push: the payload is over Apple's bound")
	}
	return Request{Token: token, Env: env, Type: TypeAlert, Priority: 10, CollapseID: collapseID(a.Item), Expiration: at.Add(Delivery), Payload: raw}, nil
}

// collapseID is an item key as Apple's collapse id, at most 64 bytes: the
// key itself, or a digest of a longer one.
func collapseID(item string) string {
	if len(item) <= 64 {
		return item
	}
	return "h:" + digest(item)
}

// handleForm is a roster handle as the daemon makes it: a profile or
// harness name, a short id, and for a remote agent its machine or table.
var handleForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@#:-]{0,127}$`)
