// Package rc serves Remote Control (rc.md): the native channel of a
// paired device on the owner web listener and through the relay. It holds no state between channels but its epoch and
// the registry of live channels; a device is the key that Noise
// authenticated, checked against the ledger.
package rc

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/plan"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
)

const (
	// maxInflight bounds the calls served at once across channels, and
	// the upgrades in progress; one more is 503.
	maxInflight = 16
	// MaxWait bounds the status stream's long poll.
	MaxWait = service.MaxStatusWait
)

// Server is the owner web listener's handler and the relay connector's
// channel handler.
type Server struct {
	// plugins name the harnesses in the view.
	plugins *harness.Registry
	owner   Owner
	// person is the default name at a table (service.PersonName, set by
	// New); a test of the view gives a synthetic one.
	person func() string
	// origins maps each accepted Host value to the exact Origin a browser
	// request from it must carry.
	origins map[string]string
	// epoch names this handler's life (one daemon start): a device whose
	// epoch differs gets a snapshot at once.
	epoch string
	slots chan struct{}
	// macKey is the Mac's static key for the direct route;
	// nil leaves every path off.
	macKey *relay.MacKey
	// hosts are the owner's https Host names in New's order (HTTPSHosts).
	hosts []string
	// advertised is the direct addresses that this machine advertises. It
	// is set at most once, before serving: the device takes an answer
	// without a body as "the routes of this epoch did not change", so the
	// value must not change while the epoch stays.
	advertised    []string
	advertisedSet bool
	// routes are the direct listener's paths, set before serving: the
	// native channel, and those of SetChannelRoute.
	routes map[string]*channelRoute
	// channels holds the live native channels of both routes by device
	// key.
	chMu     sync.Mutex
	channels map[string]*channel
	// seen is each device key's newest channel; chMu guards it.
	seen        seenChannels
	silence     time.Duration
	callTimeout time.Duration
	// replySent, set only by tests, runs after each reply's send.
	replySent func()
	// workerDone, set only by tests, runs when a stream worker has
	// returned, before its goroutine gives back a place it holds.
	workerDone func()
	// clock, set only by tests, is the time of a usage view.
	clock func() time.Time
	// log takes bounded channel diagnostics for both routes.
	log *channelLog
}

// New serves the native channel over owner. port is the listener's
// loopback port: its loopback authority is accepted with http origins;
// hosts are the owner's other Host names (ownerWebHosts), reached through
// an HTTPS proxy such as tailscale serve, so their origin is https.
func New(plugins *harness.Registry, owner Owner, port int, hosts []string) *Server {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	s := &Server{plugins: plugins, owner: owner, person: service.PersonName, origins: map[string]string{}, epoch: hex.EncodeToString(b), slots: make(chan struct{}, maxInflight),
		channels: map[string]*channel{}, silence: ChannelSilence, callTimeout: CallTimeout, routes: map[string]*channelRoute{}}
	s.SetChannelRoute(ChannelPath, relay.ProtocolV2, ChannelBudget, directChannel{s})
	for _, h := range []string{fmt.Sprintf("127.0.0.1:%d", port), fmt.Sprintf("localhost:%d", port)} {
		s.origins[h] = "http://" + h
	}
	for _, h := range hosts {
		h = httpsHost(h)
		if _, ok := s.origins[h]; !ok {
			s.hosts = append(s.hosts, h)
		}
		s.origins[h] = "https://" + h
	}
	return s
}

// HTTPSHosts is the owner's Host names that this server accepts with an
// https origin, as New got them: normalized, each once, in the owner's
// order. They are what a direct address can name; a later change of the
// setting does not change them.
func (s *Server) HTTPSHosts() []string { return slices.Clone(s.hosts) }

// SetAdvertisedRoutes gives the server the direct addresses that the
// machine advertises: the daemon passes the one value that its
// federation health also names. Call it once, before serving: a second
// call panics. A change that must set it later has to move the epoch
// with it, or make every answer to a sub carry a body.
func (s *Server) SetAdvertisedRoutes(routes []string) {
	if s.advertisedSet {
		panic("rc: the advertised routes are fixed for the server's epoch")
	}
	s.advertisedSet, s.advertised = true, slices.Clone(routes)
}

// SetLog gives the server the daemon's log. Call it before serving.
func (s *Server) SetLog(w io.Writer) {
	if w == nil {
		s.log = nil
		return
	}
	s.log = &channelLog{w: w, buckets: make(map[string]channelLogBucket)}
}

// SetMacKey gives the server the Mac's static key, which turns on the
// direct route's native channel. Call it before serving.
func (s *Server) SetMacKey(key *relay.MacKey) { s.macKey = key }

// ServeHTTP serves the listener's channel routes by path, behind the
// Host check.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// DNS rebinding: only the owner's names and the loopback authority.
	origin, ok := s.origins[strings.ToLower(r.Host)]
	if !ok {
		// Behind an HTTPS proxy, host and host:443 are one origin.
		origin, ok = s.origins[httpsHost(r.Host)]
		ok = ok && strings.HasPrefix(origin, "https://")
	}
	if !ok {
		reply(w, http.StatusForbidden, "This host name is not accepted. Add it with cuejack admin settings --owner-web-host.")
		return
	}
	rt := s.routes[r.URL.Path]
	if rt == nil || s.macKey == nil || !open(rt.h) {
		reply(w, http.StatusNotFound, "Not found.")
		return
	}
	s.channelUpgrade(w, r, origin, rt)
}

// open says whether h serves now: a handler that is no Opener always does.
func open(h relay.Handler) bool {
	o, ok := h.(Opener)
	return !ok || o.Open()
}

// httpsHost is an https Host value without its default port, lower case:
// a browser leaves :443 out of the origin, and a proxy may or may not
// keep it in Host. Another port stays and must match exactly.
func httpsHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(h), ":443")
}

// paired answers a pairing: the device's name, the fingerprint of the
// relay key it now has and where the device reaches the Mac at the relay.
type paired struct {
	Device              string              `json:"device"`
	RelayKeyFingerprint string              `json:"relayKeyFingerprint,omitempty"`
	Relay               *service.PhoneRelay `json:"relay,omitempty"`
}

// View is what a device reads: the menu bar's shaping of the snapshot
// (ownerview.Shape), without its actions.
type View struct {
	Epoch       string                   `json:"epoch"`
	Revision    string                   `json:"revision"`
	GeneratedAt string                   `json:"generatedAt"`
	Device      string                   `json:"device"`
	DeviceID    string                   `json:"deviceId"`
	AgentCount  string                   `json:"agentCount"`
	Attention   service.StatusAttention  `json:"attention"`
	Approvals   []service.StatusApproval `json:"approvals"`
	Questions   []service.StatusQuestion `json:"questions"`
	// Needs are the items that wait for the owner: the shared selection
	// (attention.Needs) of this view's records, so the phone's Need you
	// and its count read it and keep no rule of their own.
	Needs      []ViewNeed             `json:"needs"`
	Devices    []service.StatusDevice `json:"devices"`
	NotCovered []string               `json:"notCovered"`
	// NotShown counts what the view left out to fit its message; absent
	// when nothing was.
	NotShown *service.StatusNotShown `json:"notShown,omitempty"`
	// Complete is the status's Complete after the fit: nothing was left
	// out of this view, on the Mac or to fit the message.
	Complete bool                               `json:"complete,omitempty"`
	Repos    []ownerview.RepositoryPresentation `json:"repositories"`
	// Other is the menu bar's Other section: each row that belongs to no
	// workspace group, with its tag.
	Other []ownerview.OtherPresentation `json:"other"`
	// Connected is the menu bar's Connected agents section.
	Connected []ownerview.ConnectedPresentation `json:"connected"`
	// ConnectedHidden counts this Mac's hidden connected agents' handles.
	ConnectedHidden int `json:"connectedHidden"`
	// Routes is the machine's advertised direct addresses.
	Routes []string `json:"routes,omitempty"`
	// Tables are this Mac's tables as the status has them; TablePerson
	// is the default name for a new table or a join, TableFingerprint
	// this Mac's owner key once a table exists.
	Tables      []table.View `json:"tables"`
	TablePerson string       `json:"tablePerson,omitempty"`
	// Connections are the agents' connection requests that wait for the
	// owner; CloudURL is the connector URL while the endpoint is open
	// beyond this Mac.
	Connections      []service.Connection `json:"connections"`
	CloudURL         string               `json:"cloudURL,omitempty"`
	TableFingerprint string               `json:"tableFingerprint,omitempty"`
	// DoneToday is the snapshot's work done today: the
	// count on the phone's done pile; absent at 0.
	DoneToday int `json:"doneToday,omitempty"`
}

// ViewNeed names one item of the view that waits for the owner. Kind is
// an attention kind (approval, question, resolve, prompt, connection);
// ID is the item's own id within it (the approval, question or task id,
// the prompt id, the connection code); Handle is a prompt's session,
// with which its id is unique. Face is the face of the gold card beside it
// (attention.Need.Face).
type ViewNeed struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Handle string `json:"handle,omitempty"`
	Face   string `json:"face"`
}

// view shapes snapshot st for device d, with the machine list, to fit
// room bytes of its body as encodeBody writes it. When it is over room
// with no task and no prompt, the message's own encode is the gate: the
// event writer and replyFrame send a 500 "too large", never a cut or
// oversized message. Routes are the advertised addresses of a sub's
// first event.
func (s *Server) view(d service.Device, st service.Status, routes []string, room int) View {
	// The view's revision is its delivery cursor, read before the fit, so
	// the cursor is the snapshot's, whatever the bound leaves out.
	cursor := service.DeliveryCursor(st)
	// The phone's status has a byte bound; its task screen reads the
	// whole title.
	st = service.ShortTitles(st)
	// The agent count is the snapshot's, also when the fit leaves agents
	// out.
	count := ownerview.Shape(s.plugins, st).Presentation.AgentCount
	generated := time.Now().UTC().Format(time.RFC3339)
	shape := func(st service.Status) View {
		v := s.shape(d, st, cursor, generated)
		v.AgentCount, v.Routes = count, routes
		return v
	}
	size := func(st service.Status) int { return len(encodeBody(shape(st))) }
	if size(st) > room {
		// What the agents last said goes before any task or prompt does.
		st = noReplyLines(st)
		service.FitStatus(&st, size, room)
	}
	return shape(st)
}

// noReplyLines is st without its replies' lines; the names and times stay.
func noReplyLines(st service.Status) service.Status {
	st.Repositories = slices.Clone(st.Repositories)
	for i := range st.Repositories {
		ws := slices.Clone(st.Repositories[i].Workspaces)
		st.Repositories[i].Workspaces = ws
		for j := range ws {
			ws[j].Agents = slices.Clone(ws[j].Agents)
			for k, a := range ws[j].Agents {
				if a.Reply != nil {
					ws[j].Agents[k].Reply = &service.StatusReply{ID: a.Reply.ID, At: a.Reply.At}
				}
			}
		}
	}
	return st
}

// shape is the view of st as it is.
func (s *Server) shape(d service.Device, st service.Status, cursor, generated string) View {
	m := ownerview.Shape(s.plugins, st)
	v := View{Epoch: s.epoch, Revision: cursor, GeneratedAt: generated, Device: d.Name, DeviceID: d.ID,
		AgentCount: m.Presentation.AgentCount, Attention: st.Attention, Approvals: st.Approvals, Questions: st.Questions, Devices: st.Devices,
		NotCovered: shownNotCovered(m.Presentation), NotShown: st.NotShown, Complete: st.Complete, Repos: m.Presentation.Repositories, Other: m.Presentation.Other,
		Connected: m.Presentation.Connected, ConnectedHidden: st.ConnectedHidden}
	if v.Approvals == nil {
		v.Approvals = []service.StatusApproval{}
	}
	if v.Questions == nil {
		v.Questions = []service.StatusQuestion{}
	}
	for _, r := range v.Repos {
		for _, w := range r.Workspaces {
			for i := range w.Agents {
				w.Agents[i].Reply = w.Agents[i].StatusAgent.Reply
			}
		}
	}
	v.Needs = needs(st)
	if v.Devices == nil {
		v.Devices = []service.StatusDevice{}
	}
	v.Tables, v.TablePerson = []table.View{}, s.person()
	if t := st.Tables; t != nil {
		v.Tables = append(v.Tables, t.Tables...)
		v.TableFingerprint = t.Fingerprint
	}
	v.Connections, v.CloudURL, v.DoneToday = st.Connections, st.CloudURL, st.DoneToday
	if v.Connections == nil {
		v.Connections = []service.Connection{}
	}
	return v
}

// needs is attention.Needs of st as the view names them, in its order;
// a list, never null.
func needs(st service.Status) []ViewNeed {
	out := []ViewNeed{}
	for _, n := range attention.Needs(st) {
		v := ViewNeed{Kind: n.Kind, ID: n.ID, Face: n.Face()}
		if n.Kind == attention.Prompt {
			v.Handle = n.Handle
		}
		out = append(out, v)
	}
	return out
}

// eventHeader is the size of ev's message without its body, as the
// relay encodes it.
func eventHeader(ev relay.Event) int {
	ev.Seq, ev.Sub, ev.Body = 1, 1, nil
	b, err := ev.Encode()
	if err != nil {
		return relay.MaxMessage
	}
	return len(b)
}

// replyHeader is the size of a reply's message without its body.
var replyHeader = func() int {
	b, _ := relay.Reply{ID: 1, Status: http.StatusOK, Body: []byte("{}")}.Encode()
	return len(b) - 2
}()

// shownNotCovered is the view's notCovered: the full texts of the
// menu bar's Not checked items, so an unlisted home without an unknown
// session there is left out.
func shownNotCovered(p ownerview.Presentation) []string {
	out := []string{}
	for _, n := range p.NotChecked {
		out = append(out, n.Text)
	}
	return out
}

// TaskView is what a device reads of a task.
type TaskView struct {
	LatestPlan      *plan.Snapshot  `json:"latestPlan,omitempty"`
	TaskID          string          `json:"taskId"`
	Title           string          `json:"title,omitempty"`
	State           string          `json:"state"`
	Reason          string          `json:"reason,omitempty"`
	CancelRequested bool            `json:"cancelRequested,omitempty"`
	CancelBasis     string          `json:"cancelBasis,omitempty"`
	Turn            string          `json:"turn,omitempty"`
	AttemptID       string          `json:"attemptId"`
	Generation      int64           `json:"generation"`
	Report          *service.Report `json:"report,omitempty"`
	// Activity starts with the statement of a retention cut when
	// DeletedActivity is set.
	Activity        []string                 `json:"activity"`
	DeletedActivity *service.DeletedActivity `json:"deletedActivity,omitempty"`
	// Now is the task's Now lines for its page, Page its cards and what it
	// waits for (ownerview.PageOf) and AskedAt its open ask's time; a cancel's
	// answer has none of them.
	Now     []service.StatusLine `json:"now,omitempty"`
	Page    *ownerview.PageValue `json:"page,omitempty"`
	AskedAt string               `json:"askedAt,omitempty"`
	// Executor is the handle that the task's conversation is read by
	// (service.PageFacts); a cancel's answer has none.
	Executor string `json:"executor,omitempty"`
}

func taskView(t service.Task, activity []string) TaskView {
	if activity == nil {
		activity = []string{}
	}
	return TaskView{LatestPlan: t.LatestPlan, TaskID: t.ID, Title: t.Title, State: t.State, Reason: t.Reason, CancelRequested: t.CancelRequested, CancelBasis: t.CancelBasis,
		Turn: t.Turn, AttemptID: t.AttemptID, Generation: t.Generation, Report: t.Report, Activity: activity}
}

// Call bodies: each write's fields.
type (
	cancelRequest struct {
		AttemptID  string `json:"attemptId"`
		Generation *int64 `json:"generation"`
	}
	decideRequest struct {
		Option string `json:"option"`
	}
	answerRequest struct {
		Content json.RawMessage `json:"content,omitempty"`
		Inputs  []acp.Input     `json:"inputs,omitzero"`
		Decline bool            `json:"decline,omitempty"`
	}
	inputRequest struct {
		Timing string `json:"timing,omitempty"`
		TurnID string `json:"turnId,omitempty"`
		Text   string `json:"text"`
		Key    string `json:"key"`
		// Files are held by the Mac already (files.push).
		Files []federation.FileRef `json:"files,omitempty"`
	}
	stopRequest struct {
		TurnID string `json:"turnId"`
		Key    string `json:"key"`
	}
)

// errorStatus is the status and message of a service error, the same on
// both routes; anything but a service error says only that the daemon
// could not answer.
func errorStatus(err error) (int, string) {
	var e *service.Error
	if !errors.As(err, &e) || e.Code == service.Internal {
		return http.StatusInternalServerError, "The daemon could not answer."
	}
	code := http.StatusServiceUnavailable
	switch e.Code {
	case service.InvalidArgument:
		code = http.StatusBadRequest
	case service.NotFound:
		code = http.StatusNotFound
	case service.Conflict:
		code = http.StatusConflict
	case service.PermissionDenied:
		code = http.StatusForbidden
	}
	return code, e.Message
}

func reply(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = service.EncodeJSON(w, v)
}
