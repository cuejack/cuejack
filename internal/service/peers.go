package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/table"
	"github.com/cuejack/cuejack/internal/task"
)

// SendRequest sends a peer message from the caller's session to another
// agent. To is a handle or a name; the name resolves to a handle now and is
// never stored. Delivery is steer (the default: into the turn the agent
// runs now, where its plugin can, else queue), queue or interrupt.
type SendRequest struct {
	Originator string `json:"originator"`
	To         string `json:"to"`
	Text       string `json:"text"`
	ReplyTo    string `json:"replyTo,omitempty"`
	Delivery   string `json:"delivery,omitempty"`
	Key        string `json:"key,omitempty"`
	// Files are upload tokens (Upload), in order: files.md.
	Files []string `json:"files,omitempty"`
}

// SendReceipt says that a peer message is persisted for delivery. Status is
// the message's state now: queued for a new message, and for a repeat
// whatever the original reached.
type SendReceipt struct {
	MessageID string `json:"messageId"`
	// Delivery is the mode used (queue, steer or interrupt), which may be
	// queue when the recipient could not take the mode asked for;
	// DeliveryNote says why, or what the mode does.
	Delivery     string `json:"delivery"`
	DeliveryNote string `json:"deliveryNote,omitempty"`
	// Thread is the A2A contextId of the conversation; a reply joins it.
	Thread       string         `json:"thread"`
	Status       string         `json:"status"`
	To           string         `json:"to"`
	ToName       task.ShownName `json:"toName,omitempty"`
	Key          string         `json:"key"`
	Hop          int64          `json:"hop"`
	Deduplicated bool           `json:"deduplicated,omitempty"`
	// Note is the loop note from task.HopNote on: time to wrap up.
	Note string `json:"note,omitempty"`
}

// PeerMessage is a peer message as an A2A Message: kind message, role
// agent, no taskId, the thread as its contextId and the text as one part.
// Metadata names the sender and the recipient by handle.
type PeerMessage struct {
	Kind      string       `json:"kind"`
	MessageID string       `json:"messageId"`
	ContextID string       `json:"contextId"`
	Role      string       `json:"role"`
	Parts     []TextPart   `json:"parts"`
	Metadata  PeerMetadata `json:"metadata"`
}

// TextPart is one A2A part of a peer message: kind text with Text, or kind
// file with File, one per attached file after the text.
type TextPart struct {
	Kind string `json:"kind"`
	// Text is "" on a file part: every part keeps the member, so a reader
	// that decodes it strictly reads a file part too.
	Text string    `json:"text"`
	File *FilePart `json:"file,omitempty"`
}

// FilePart is an A2A file part's file: its read-only path on this Mac as a
// file URI for a recipient, none for the sender's own view or a removed
// file, whose Removed says why.
type FilePart struct {
	Name     string `json:"name"`
	MimeType string `json:"mimeType"`
	Size     int64  `json:"size"`
	URI      string `json:"uri,omitempty"`
	Removed  string `json:"removed,omitempty"`
}

// PeerMetadata is Cuejack's part of a peer message.
type PeerMetadata struct {
	// FilesNote says, to a recipient, what the file parts' files are and
	// when they go.
	FilesNote string `json:"filesNote,omitempty"`
	// AskTask is set on an executor's ask: the task that asked.
	AskTask  string         `json:"askTask,omitempty"`
	From     string         `json:"from"`
	FromName task.ShownName `json:"fromName,omitempty"`
	// FromTask and FromContext are set when the sender is an executor:
	// reply with send to FromTask, or delegate with FromContext when its
	// task ended (FromTask empty).
	FromTask    string `json:"fromTask,omitempty"`
	FromContext string `json:"fromContext,omitempty"`
	// Reply is the one selected call that answers it (delivery.ReplyAction),
	// with Cuejack's short tool name, absent when nothing replies (a
	// schedule without a route); every presentation uses it and spells it.
	Reply    *delivery.Action `json:"reply,omitempty"`
	To       string           `json:"to"`
	ToName   task.ShownName   `json:"toName,omitempty"`
	ReplyTo  string           `json:"replyTo,omitempty"`
	Delivery string           `json:"delivery"`
	// Mode is the mode used; TurnID the turn a steer or interrupt is bound
	// to; Control an interrupt's state (pending, sending, ended, stale).
	Mode    string `json:"mode"`
	TurnID  string `json:"turnId,omitempty"`
	Control string `json:"control,omitempty"`
	Hop     int64  `json:"hop"`
	State   string `json:"state"`
	Note    string `json:"note,omitempty"`
	// Held is the age line of a message another machine held.
	Held string `json:"held,omitempty"`
	// Schedule is set for a message a schedule sent.
	Schedule *PeerSchedule `json:"schedule,omitempty"`
	// Table is set for a table message.
	Table *PeerTable `json:"table,omitempty"`
}

// PeerTable names the table of a table message and the teammate's person:
// From for a message from a teammate, To for this side's copy.
type PeerTable struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Person string `json:"person"`
	// Direction is from (a teammate's message) or to (this side's copy).
	Direction string `json:"direction"`
}

// PeerSchedule names the schedule that sent a message: who set it, and
// the session a reply goes to ("" when nothing replies).
type PeerSchedule struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	SetBy   string `json:"setBy"`
	ReplyTo string `json:"replyTo,omitempty"`
}

// Send persists a peer message from the caller's session to another agent and
// returns its receipt; delivery follows on the recipient's notice stream. The
// sender is the caller's roster handle, never a request field.
func (s *Service) Send(ctx context.Context, role Role, in SendRequest) (SendReceipt, error) {
	if err := require(role, Agent, "sending a message"); err != nil {
		return SendReceipt{}, err
	}
	if in.Originator == "" {
		return SendReceipt{}, fail(InvalidArgument, "originator is required")
	}
	if _, err := s.callerOrigin(ctx, role, in.Originator); err != nil {
		return SendReceipt{}, err
	}
	switch in.Delivery {
	case "":
		in.Delivery = task.DeliverySteer
	case task.DeliveryQueue, task.DeliverySteer, task.DeliveryInterrupt:
	default:
		return SendReceipt{}, fail(InvalidArgument, "Delivery must be queue, steer or interrupt.")
	}
	if err := checkText(in.Text); err != nil {
		return SendReceipt{}, err
	}
	if strings.TrimSpace(in.To) == "" || len(in.To) > 256 {
		return SendReceipt{}, fail(InvalidArgument, "Give to: the handle or the name of the agent, at most 256 bytes. The agents tool lists them.")
	}
	sender, err := s.sender(ctx, in.Originator)
	if err != nil {
		return SendReceipt{}, err
	}
	var recent time.Duration
	if in.Key == "" {
		in.Key, recent = task.NewKey(), KeylessWindow
	}
	fs, release, err := s.filesIn(in.Files)
	if err != nil {
		return SendReceipt{}, err
	}
	defer release()
	req := task.SendIn{Sender: sender.Handle, To: in.To, Key: in.Key, Recent: recent, Body: in.Text, ReplyTo: in.ReplyTo, Delivery: in.Delivery, Files: fs}
	// A retry is matched on the request as sent, before "to" is resolved:
	// the name may belong to another session by now.
	m, err := s.store.FindSent(ctx, req)
	dedup := err == nil
	switch {
	case errors.Is(err, task.ErrNotFound) && table.IsQualified(in.To):
		if len(fs) > 0 {
			return SendReceipt{}, fail(InvalidArgument, "A table message takes no files yet. Nothing was sent.")
		}
		return s.sendTable(ctx, req, nil)
	case errors.Is(err, task.ErrNotFound):
		t, err := s.target(ctx, role, in.Originator, in.To)
		if err != nil {
			return SendReceipt{}, err
		}
		if t.remote != nil {
			return s.sendRemote(ctx, sender, req, *t.remote)
		}
		to := t.agent
		req.Recipient = to.Handle
		if req.Mode, req.TurnID, req.Note, err = s.deliveryMode(ctx, to, in.Delivery); err != nil {
			return SendReceipt{}, sendError(err, to)
		}
		if m, dedup, err = s.store.Send(ctx, req); err != nil {
			return SendReceipt{}, sendError(err, to)
		}
	case err != nil:
		return SendReceipt{}, sendError(err, task.Agent{})
	case m.TableDir == task.RemoteTo && m.State == task.MessageDelivered:
		return tableReceipt(m, true), nil
	case m.TableDir == task.RemoteTo:
		// A copy whose outcome is not known: sent again under its id.
		return s.sendTable(ctx, req, &m)
	case m.Remote == task.RemoteTo:
		// A repeat of a send to another machine's session: its forward
		// answers, settled first when unknown.
		return s.sentAgain(ctx, m, task.Forward{})
	}
	return sendReceipt(m, dedup), nil
}

// deliveryMode decides the mode a send uses. A queue message stays one; its why
// is only that it does not wake the recipient now (wakeless). A steer or an interrupt goes by what
// the recipient's plugin observes now: it binds to the turn running now
// when the plugin takes that mode (originator.Moder) and reports a running
// turn by id; otherwise the message falls back to queue, and why says so:
// no turn runs, or the agent shows as working but no turn can be bound.
func (s *Service) deliveryMode(ctx context.Context, a task.Agent, want string) (mode, turn, why string, err error) {
	who, queue := agentLabel(a), want == task.DeliveryQueue
	if queue && a.Kind != task.KindSession {
		return want, "", "", nil
	}
	if a.Kind == task.KindJoined {
		// A joined client has no turn to steer or end.
		return task.DeliveryQueue, "", "Agent " + who + " joined through MCP and reads its messages with notices. " +
			"It has no turn to " + want + ", so Cuejack delivers the message as queue.", nil
	}
	p, ok := s.plugins.For(a.Originator)
	if queue && !ok {
		return want, "", "", nil
	}
	m, takes := p.(harness.Moder)
	if a.Kind != task.KindSession || !ok || !queue && (!takes || !slices.Contains(m.Modes(), want)) {
		return task.DeliveryQueue, "", "Agent " + who + " cannot take " + want + " messages, so it is queued: the agent gets it when it is idle.", nil
	}
	pass := harness.NewPass()
	defer pass.Close()
	observed, err := s.observe(ctx, pass, []task.Agent{a}, true)
	if err != nil {
		return "", "", "", err
	}
	o := observed[a.Handle]
	if note := wakeless(who, o); note != "" {
		return task.DeliveryQueue, "", note, nil
	}
	if queue {
		return want, "", "", nil
	}
	if o.Status != task.StatusWorking {
		return task.DeliveryQueue, "", reached + "Cuejack saw no turn running in agent " + who + ", so the message is queued: the agent gets it when it is idle.", nil
	}
	if o.Activity == nil || !o.Activity.Running || o.Activity.TurnID == "" || len(o.Activity.TurnID) > 256 {
		// Working is an observation, not a turn Cuejack could bind: the note
		// claims no running turn and no delivery time (harness rules own it).
		return task.DeliveryQueue, "", reached + "agent " + who + " showed as working, but Cuejack could not send the message into a running turn, so it is queued.", nil
	}
	return want, o.Activity.TurnID, "", nil
}

// reached begins a note of what was seen when the message was decided. The
// receipt keeps the note and a repeat returns it, so it must stay true.
const reached = "When your message reached Cuejack, "

// wakeless is the note of a message to a session that was idle and that
// messages did not wake then, with its plugin's reason; "" for any other.
func wakeless(who string, o harness.Observation) string {
	if o.Status != task.StatusIdle || o.Why == "" {
		return ""
	}
	return reached + "agent " + who + " was idle, but messages did not wake it. Its status said: " + o.Why
}

// ResolveSends decides the delivery of each message the ledger stored
// unresolved, as a send from a session is decided (deliveryMode). The ledger
// records each decision once; nothing is observed inside its transactions.
func (s *Service) ResolveSends(ctx context.Context) error {
	list, err := s.store.UnresolvedSends(ctx)
	if err != nil {
		return err
	}
	for _, m := range list {
		to, err := s.store.AgentByHandle(ctx, m.To)
		if err != nil {
			return err
		}
		mode, turn, why, err := s.deliveryMode(ctx, to, m.Delivery)
		if err != nil {
			return err
		}
		if _, err := s.store.ResolveSend(ctx, m.ID, mode, turn, why); err != nil {
			return err
		}
	}
	return nil
}

// RunSendResolver runs ResolveSends until ctx ends: at the start, after
// commits at least gap apart, and gap after a pass that failed.
func (s *Service) RunSendResolver(ctx context.Context, gap time.Duration, log func(error)) {
	_, _ = task.Await(ctx, s.store, task.Wait{Key: task.WakeCommit, Gap: gap}, func(l *task.Look) (_ struct{}, done bool, _ error) {
		if err := s.ResolveSends(ctx); err != nil {
			l.Again = time.Now().Add(gap)
			if ctx.Err() == nil && log != nil {
				log(err)
			}
		}
		return
	})
}

// modeNote says what a bound or undecided message's mode means for its delivery now.
func modeNote(m task.PeerMessage) string {
	switch {
	case m.Control == task.ControlResolving:
		return "Cuejack has not decided yet whether the message can go into the agent's running turn; if not, the agent gets it when it is idle."
	case m.Mode == task.DeliverySteer && m.Control == "":
		return "Bound to the turn that runs now: the message goes into it. If that turn ends first, the agent gets it when it is idle."
	case m.Mode == task.DeliveryInterrupt && (m.Control == task.ControlPending || m.Control == task.ControlSending):
		return "Bound to the turn that runs now: Cuejack ends that turn, then delivers the message. If that turn ends first, the agent gets it when it is idle."
	case m.Mode == task.DeliveryInterrupt && m.Control == task.ControlEnded:
		return "Cuejack ended the bound turn; the message is delivered next, alone."
	case m.Delivery != task.DeliveryQueue && m.Control == task.ControlStale:
		return "The message did not go into its bound turn, so it is queued: the agent gets it when it is idle."
	}
	return ""
}

// checkText refuses a body that cannot be sent, saying what to change.
func checkText(text string) error {
	switch {
	case strings.TrimSpace(text) == "":
		return fail(InvalidArgument, "Give text: the message to send.")
	case len(text) > task.MaxMessageBody:
		return fail(InvalidArgument, fmt.Sprintf("The text has %d bytes. The limit is %d bytes (16 KiB). "+
			"Send a shorter text, or write the content to a file and send its path.", len(text), task.MaxMessageBody))
	case !task.CheckBody(text):
		return fail(InvalidArgument, "The text must be UTF-8 without control characters. Tab and newline are allowed.")
	}
	return nil
}

// sender is the caller's own roster entry: a session the daemon knows. An
// originator with no entry (an explicit --originator, or a session whose
// plugin did not put it on the roster) cannot be named as a sender.
func (s *Service) sender(ctx context.Context, originator string) (task.Agent, error) {
	mine, err := s.store.AgentsOf(ctx, originator)
	if err != nil {
		return task.Agent{}, translate(err, agentMessages)
	}
	for _, a := range mine {
		if a.State == task.AgentActive {
			return a, nil
		}
	}
	if len(mine) > 0 {
		return mine[0], nil
	}
	_, titles := integration.Named(s.plugins)
	return task.Agent{}, fail(PermissionDenied, "Cuejack cannot name you as the sender, because your session is not on the agent roster. "+
		titles+" sessions join it through the Cuejack plugin; to check this, give your user this command: cuejack integrate status.")
}

// target resolves to: a handle anywhere, else a name among the agents on
// this machine that have not ended. Names resolve on the machine, not in
// the caller's workspace, so a send never needs the caller's directory; a
// name that two agents share is refused with their handles. The sessions
// of paired machines take part in resolution (resolve), for a grant's
// caller only with Use all my Macs.
func (s *Service) target(ctx context.Context, role Role, originator, to string) (target, error) {
	remote, err := s.remoteFor(ctx, role, originator)
	if err != nil {
		return target{}, err
	}
	var local []task.Agent
	if _, _, ok := qualifiedHandle(to); ok && !remote {
		return target{}, onlyThisMac
	} else if !ok {
		a, err := s.store.AgentByHandle(ctx, to)
		if err == nil {
			local = []task.Agent{a}
		} else if !errors.Is(err, task.ErrNotFound) {
			return target{}, translate(err, agentMessages)
		} else {
			pass := harness.NewPass()
			defer pass.Close()
			list, _, _, _, err := s.roster(ctx, pass, false, nil)
			if err != nil {
				return target{}, translate(err, agentMessages)
			}
			for _, a := range list {
				if isNamed(a.Name.Name, to) && !a.Untried() {
					local = append(local, a)
				}
			}
		}
	}
	t, err := s.resolve(ctx, to, local, remote)
	if err != nil {
		return target{}, translate(err, agentMessages)
	}
	return t, nil
}

func sendError(err error, to task.Agent) error {
	who := agentLabel(to)
	switch {
	case errors.Is(err, task.ErrNotTarget):
		return fail(PermissionDenied, "Agent "+who+" is an executor. To reach it, use the id of its task in to; the tasks tool lists yours.")
	case errors.Is(err, task.ErrRecipientEnded):
		// The words name the agents tool already; Next types it.
		agents := &delivery.Action{Tool: "agents"}
		if to.Kind != task.KindSession || to.Forgotten {
			return &Error{Code: Conflict, Next: agents,
				Message: "Agent " + who + " ended. Cuejack does not deliver messages to an agent that ended. Use the agents tool to find another agent."}
		}
		return &Error{Code: Conflict, Next: agents,
			Message: "Agent " + who + " is stopped. Cuejack refuses messages to a stopped agent. Nothing was queued. Use the agents tool to find another agent."}
	case errors.Is(err, task.ErrQueueFull):
		return fail(Conflict, fmt.Sprintf("Agent %s has %d messages that it did not read yet, the limit. Nothing was sent. "+
			"Send again after it reads them; agents with agent shows what it does.", who, task.MaxQueued))
	case errors.Is(err, task.ErrSelf):
		return fail(InvalidArgument, "You cannot send a message to yourself.")
	case errors.Is(err, task.ErrUnknownReply):
		return fail(NotFound, "replyTo must be the id of a message that you sent or received.")
	case errors.Is(err, task.ErrIDUsed):
		return fail(Conflict, "The message or thread id is used for another message on this machine. Nothing was sent.")
	}
	return translate(err, messages{
		invalid:  "The send request is not valid.",
		notFound: "No agent has this handle. Use the agents tool to find the handle.",
		conflict: "The key was used for a different message. Use a new key for new content.",
	})
}

func wirePeerMessage(kind string, m task.PeerMessage, body bool, files []task.FileUse, paths bool) *PeerMessage {
	out := &PeerMessage{Kind: "message", MessageID: m.ID, ContextID: m.Thread, Role: "agent", Parts: []TextPart{},
		Metadata: PeerMetadata{AskTask: m.AskTask, From: m.From, FromName: shown(m.FromName, m.From), FromTask: m.FromTask, FromContext: m.FromContext, Reply: delivery.ReplyAction(m), To: m.To, ToName: shown(m.ToName, m.To), ReplyTo: m.ReplyTo,
			Delivery: m.Delivery, Mode: m.Mode, TurnID: m.TurnID, Control: m.Control, Hop: m.Hop, State: m.State}}
	if kind == task.NoticeMessage {
		out.Metadata.Note, out.Metadata.Held = delivery.HopNote(m.Hop), delivery.Held(m)
	}
	if kind == task.NoticeUndeliverable && (m.PairingEnded() || m.State == task.MessageRefused) {
		// The note says why, not the session's end.
		out.Metadata.Note = m.DeliveryNote
	}
	if m.Schedule != "" {
		out.Metadata.Schedule = &PeerSchedule{ID: m.Schedule, Name: m.ScheduleName, SetBy: delivery.ScheduleSetBy(m.SetBy, m.SetByName), ReplyTo: m.ReplyHandle}
	}
	if m.Table != "" {
		out.Metadata.Table = &PeerTable{ID: m.Table, Name: m.TableName, Person: m.TablePerson, Direction: m.TableDir}
	}
	if body {
		out.Parts = append(out.Parts, TextPart{Kind: "text", Text: m.Body})
		for _, f := range wireFiles(files, paths) {
			out.Parts = append(out.Parts, TextPart{Kind: "file", File: &FilePart{Name: f.Name, MimeType: f.Type, Size: f.Size, URI: fileURI(f.Path), Removed: f.Removed}})
		}
		if len(files) > 0 && paths {
			out.Metadata.FilesNote = task.FilesNote(files)
		}
	}
	return out
}
