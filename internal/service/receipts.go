package service

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// The routes another machine calls through its machine grant, on the machine
// that runs the work (B). Admission (Admit) ran first. The grant's link handle
// is the originator of its tasks.

// LinkProviders is the providers route: what this machine offers to
// delegate with, as its own agents see it, and the grant's project roots.
func (s *Service) LinkProviders(ctx context.Context, g MachineGrant) (federation.Providers, error) {
	list, err := s.Providers(ctx, Agent)
	if err != nil {
		return federation.Providers{}, err
	}
	list = agentProviders(list)
	out := federation.Providers{Projects: g.Scopes.Projects, Origins: true}
	fitSessionModels(&list, func() int {
		raw, err := json.Marshal(list)
		if err != nil {
			return federation.MaxBody + 1
		}
		out.List = raw
		return encodedSize(out)
	}, federation.MaxBody)
	if out.List, err = json.Marshal(list); err != nil {
		return federation.Providers{}, translate(err, messages{})
	}
	return out, nil
}

// fitSessionModels fits the providers answer to bound, as size measures it
// sent, by leaving out models that a provider's last session added
// beside its catalog, never a probe or seed model: fitSlots keeps each
// provider's session order, and the count left out is added to the
// provider's sessionModelsLeftOut. A provider that keeps none of its added
// models is sent as if its session had added none: without the session
// note and without a count. So when no added model fits, the answer is the
// one without session additions, never larger.
func fitSessionModels(list *ProviderList, size func() int, bound int) {
	list.Providers = slices.Clone(list.Providers)
	var slots []fitSlot[ModelView]
	added := make([][]ModelView, len(list.Providers))
	dropped := make([]int, len(list.Providers))
	offered := make([]bool, len(list.Providers))
	for i := range list.Providers {
		a := &list.Providers[i].Adapter
		first := slices.IndexFunc(a.Models, func(m ModelView) bool { return m.Source == SourceSession })
		if first < 0 {
			continue
		}
		added[i], offered[i] = slices.Clone(a.Models[first:]), true
		slots = append(slots, fitSlot[ModelView]{Items: &added[i], NotShown: &dropped[i]})
	}
	if len(slots) == 0 {
		return
	}
	// size measures the list with its added models in place.
	base := make([][]ModelView, len(list.Providers))
	for i := range list.Providers {
		a := &list.Providers[i].Adapter
		base[i] = a.Models[:len(a.Models)-len(added[i])]
	}
	left := make([]int, len(list.Providers))
	for i := range list.Providers {
		left[i] = list.Providers[i].Adapter.SessionModelsLeftOut
	}
	place := func() {
		for i := range list.Providers {
			a := &list.Providers[i].Adapter
			a.Models = append(slices.Clip(base[i]), added[i]...)
			a.SessionModelsLeftOut = left[i] + dropped[i]
		}
	}
	fitSlots(slots, func(ModelView, ModelView) int { return 0 }, 0, func() int {
		place()
		return size()
	}, bound)
	place()
	// Leaving the note and count out only makes the answer smaller: it
	// still fits when the fit did, and is the answer without additions when
	// it did not.
	for i := range list.Providers {
		if a := &list.Providers[i].Adapter; offered[i] && len(added[i]) == 0 {
			a.Note, a.SessionModelsLeftOut = a.catalogNote, 0
		}
	}
}

// agentProviders drops what helps the owner but not an agent choosing:
// how a provider was configured and a profile's raw capabilities.
func agentProviders(list ProviderList) ProviderList {
	for i := range list.Providers {
		list.Providers[i].Configured, list.Providers[i].Derived = false, false
	}
	for i := range list.Profiles {
		list.Profiles[i].Capabilities = nil
	}
	return list
}

// LinkDelegate is the delegate route: a new context and task for the link
// handle, in one transaction with its receipt.
func (s *Service) LinkDelegate(ctx context.Context, g MachineGrant, epoch string, in federation.Delegate) (federation.Receipt, error) {
	if !strings.HasPrefix(in.Key, "fwd_") || len(in.Key) > 64 {
		return federation.Receipt{}, fail(InvalidArgument, "The request key must be a forward id.")
	}
	if in.To != "" || in.From != "" || in.FromName != "" {
		return s.linkPeerDelegate(ctx, g, epoch, in)
	}
	return s.linkRequest(ctx, g, epoch, task.ReceiptDelegate, in.Key, in, func(rin *task.ReceiptIn) (string, error) {
		cwd, ok := grantedDir(g.Scopes.Projects, in.Cwd)
		if !ok {
			return "", fail(PermissionDenied, "cwd is outside the projects this machine granted: "+strings.Join(g.Scopes.Projects, ", ")+".")
		}
		dctx := ctx
		if in.Origin != nil {
			if !task.ValidRisky(in.Origin.Risky) {
				return "", fail(InvalidArgument, "origin.risky is ask, agents or never.")
			}
			// The work stays under the sending chain's scope here
			// (admitMode, mayDecide, reaches), recorded with its context.
			dctx = withOrigin(ctx, task.Origin{Risky: in.Origin.Risky, AllMacs: in.Origin.AllMacs, Revision: in.Origin.Revision})
		}
		fs, release, err := s.linkFiles(ctx, in.Files)
		if err != nil {
			return "", err
		}
		defer release()
		// Delegate answers only the id here; the receipt is the answer.
		t, err := s.Delegate(dctx, Agent, DelegateRequest{Originator: task.LinkOriginator(g.ID), Key: in.Key, Profile: in.Profile,
			Provider: in.Provider, Model: in.Model, Effort: in.Effort, Mode: in.Mode, Speed: in.Speed, Brief: in.Brief, Title: in.Title,
			Cwd: cwd, Name: in.Name, Worktree: in.Worktree, Base: in.Base, receipt: rin, linked: fs})
		return t.ID, err
	})
}

// linkRequest is the one receipt gate of every request a machine sends with a
// key (delegate, message, cancel, accept, send). Only a request without a
// receipt goes on to effect, whose transaction judges the receipt again first
// (task's linked); no local repeat answers it.
func (s *Service) linkRequest(ctx context.Context, g MachineGrant, epoch, kind, key string, wire any,
	effect func(*task.ReceiptIn) (id string, err error)) (federation.Receipt, error) {
	rin := task.ReceiptIn{Grant: g.ID, Key: key, Digest: digestOf(wire), Epoch: epoch}
	switch r, found, err := s.store.CheckReceipt(ctx, rin); {
	case err != nil:
		return federation.Receipt{}, translate(err, messages{invalid: "Give a request key and the epoch."})
	case found:
		return s.receipt(ctx, g, r)
	}
	id, err := effect(&rin)
	if err != nil {
		return federation.Receipt{}, err
	}
	r := task.Receipt{Key: key, Kind: kind, Outcome: task.ReceiptCommitted, TaskID: id, Epoch: epoch}
	if kind == task.ReceiptSend {
		r.TaskID, r.MessageID = "", id
	}
	return s.receipt(ctx, g, r)
}

// digestOf identifies a federation request's content.
func digestOf(v any) string {
	b, _ := json.Marshal(v)
	return task.TokenHash(string(b))
}

// grantedDir is cwd with symlinks resolved, when that is a directory
// inside one of the canonical roots.
func grantedDir(roots []string, cwd string) (string, bool) {
	if !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd {
		return "", false
	}
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", false
	}
	for _, root := range roots {
		if dir == root || strings.HasPrefix(dir, strings.TrimSuffix(root, "/")+"/") {
			return dir, true
		}
	}
	return "", false
}

// receipt is the answer for a receipt: a committed one with its task now
// and a note on what is not done, a refused one with its reason.
func (s *Service) receipt(ctx context.Context, g MachineGrant, r task.Receipt) (federation.Receipt, error) {
	out := federation.Receipt{Key: r.Key, Epoch: r.Epoch, Outcome: r.Outcome}
	if r.Outcome != task.ReceiptCommitted {
		out.Reason = "It did not commit before it was settled."
		return out, nil
	}
	switch r.Kind {
	case task.ReceiptPairBack:
		return out, nil
	case task.ReceiptSend:
		m, err := s.store.PeerMessageByID(ctx, r.MessageID)
		if err != nil {
			return federation.Receipt{}, translate(err, messages{})
		}
		out.Sent = sentMessage(m)
		return out, nil
	}
	t, d, err := s.linkTask(ctx, g, r.TaskID, false)
	if err != nil {
		return federation.Receipt{}, err
	}
	out.Task = &t
	switch r.Kind {
	case task.ReceiptMessage:
		// A message as it is now.
		if m, err := s.store.MessageOf(ctx, task.LinkOriginator(g.ID), r.Key); err == nil {
			if out.Message, err = json.Marshal(receiptMessage(wireMessage(m))); err != nil {
				return federation.Receipt{}, translate(err, messages{})
			}
		}
	case task.ReceiptCancel, task.ReceiptAccept:
		c, err := s.store.Context(ctx, d.ContextID)
		if err != nil {
			return federation.Receipt{}, translate(err, contextMessages)
		}
		out.Closed = c.Closed
	default:
		out.Note = clipBytes(partialNote(d.Workspace), snapshotText)
	}
	return out, nil
}

// receiptMessage is a message as a receipt carries it: without its text,
// which the other machine sent and keeps, every other text cut to
// snapshotText, so a receipt holds no payload of the request.
func receiptMessage(m Message) Message {
	return Message{ID: clip(m.ID), TaskID: clip(m.TaskID), Key: clip(m.Key), State: clip(m.State),
		AttemptID: clip(m.AttemptID), CreatedAt: clip(m.CreatedAt), Delivery: clip(m.Delivery), DeliveryNote: clip(m.DeliveryNote),
		Steer: clip(m.Steer)}
}

// LinkControl is the control route: a message, cancel or accept of one of the
// link's tasks, with close for the last two.
func (s *Service) LinkControl(ctx context.Context, g MachineGrant, epoch string, in federation.Control) (federation.Receipt, error) {
	switch {
	case !strings.HasPrefix(in.Key, "fwd_") || len(in.Key) > 64:
		return federation.Receipt{}, fail(InvalidArgument, "The request key must be a forward id.")
	case in.TaskID == "" || in.Generation < 0:
		return federation.Receipt{}, fail(InvalidArgument, "Give the task, its attempt and its generation.")
	case in.Kind == federation.ControlMessage && (in.Close || in.Reason != ""):
		return federation.Receipt{}, fail(InvalidArgument, "A message takes no close or reason.")
	case in.Kind != federation.ControlMessage && (in.Text != "" || in.WhenBusy != "" || len(in.Files) > 0):
		return federation.Receipt{}, fail(InvalidArgument, "Only a message takes text, whenBusy or files.")
	case in.Kind == federation.ControlAccept && in.Reason != "":
		return federation.Receipt{}, fail(InvalidArgument, "An accept takes no reason.")
	}
	switch in.Kind {
	case federation.ControlMessage, federation.ControlCancel, federation.ControlAccept:
	default:
		return federation.Receipt{}, fail(InvalidArgument, "kind must be message, cancel or accept.")
	}
	delivery, ok := messageDelivery(in.WhenBusy)
	if !ok {
		return federation.Receipt{}, fail(InvalidArgument, "whenBusy is steer, followUp, interrupt or reject.")
	}
	link := task.LinkOriginator(g.ID)
	if in.Origin != nil {
		if !task.ValidRisky(in.Origin.Risky) || in.Origin.Revision < 0 {
			return federation.Receipt{}, fail(InvalidArgument, "origin.risky is ask, agents or never, and origin.revision is not negative.")
		}
		// The sending chain's scope now holds for this request
		// (contextOrigin), and its transaction records it on the chain's
		// root here only when the request is accepted: its receipt, its
		// fence and its effect first (task.ReceiptIn.Carried). A refused
		// request changes nothing.
		ctx = withOrigin(ctx, task.Origin{Risky: in.Origin.Risky, AllMacs: in.Origin.AllMacs, Revision: in.Origin.Revision})
	}
	return s.linkRequest(ctx, g, epoch, in.Kind, in.Key, in, func(rin *task.ReceiptIn) (string, error) {
		if in.Origin != nil {
			rin.Carried = &task.Carried{TaskID: in.TaskID, Risky: in.Origin.Risky, AllMacs: in.Origin.AllMacs, Revision: in.Origin.Revision}
		}
		var err error
		switch in.Kind {
		case federation.ControlMessage:
			fs, release, ferr := s.linkFiles(ctx, in.Files)
			if ferr != nil {
				return "", ferr
			}
			defer release()
			_, err = s.Message(ctx, Agent, in.TaskID, MessageRequest{Originator: link, Key: in.Key, Text: in.Text, Delivery: delivery,
				receipt: rin, fence: &fence{in.AttemptID, in.Generation}, linked: fs})
		case federation.ControlCancel:
			_, err = s.store.Cancel(ctx, task.CancelRequest{Originator: link, TaskID: in.TaskID, Reason: in.Reason, AttemptID: in.AttemptID,
				Generation: &in.Generation, Receipt: rin, CloseLast: in.Close})
			err = controlError(err, longReason, "The task already ended with another state.")
		default:
			_, _, err = s.store.AcceptTask(ctx, task.AcceptIn{Originator: link, TaskID: in.TaskID, AttemptID: in.AttemptID,
				Generation: &in.Generation, Receipt: rin, CloseLast: in.Close})
			err = controlError(err, "Give the task.", "The task has no report to accept yet.")
		}
		return in.TaskID, err
	})
}

// controlError is a cancel's or an accept's ledger error as the control
// route answers it.
func controlError(err error, invalid, conflict string) error {
	if errors.Is(err, task.ErrMovedOn) {
		return movedOn
	}
	return translate(err, messages{invalid: invalid, notFound: "No task of this link has this id.", conflict: conflict})
}

// partialNote names what a committed delegate has not done: its worktree
// not created yet, or closed before it was created. "" when nothing is
// left.
func partialNote(w *Workspace) string {
	switch {
	case w == nil || w.Kind != task.WorktreeKind:
		return ""
	case w.State == task.WorkspacePending && w.Detail != "":
		return "The task is committed. Its worktree is not created yet: " + w.Detail
	case w.State == task.WorkspacePending:
		return "The task is committed. Its worktree is not created yet: its session creates it before the first turn."
	case w.State == task.WorkspaceClosed:
		return "The task is committed, but its worktree was not created: " + w.Detail
	}
	return ""
}

// linkTask reads one of the link's tasks: its version, read first, then
// its detail, which is at least that new.
func (s *Service) linkTask(ctx context.Context, g MachineGrant, id string, head bool) (federation.Task, TaskDetail, error) {
	link := task.LinkOriginator(g.ID)
	t, err := s.store.Get(ctx, id)
	if err == nil && t.Originator != link {
		err = task.ErrNotFound
	}
	if err != nil {
		return federation.Task{}, TaskDetail{}, translate(err, taskMessages)
	}
	d, err := s.Task(ctx, Agent, id, TaskQuery{Originator: link, Head: head})
	if err != nil {
		return federation.Task{}, TaskDetail{}, err
	}
	out, err := fitTask(federation.Task{TaskID: t.ID, ContextID: t.ContextID, Version: t.Version}, d)
	return out, d, err
}

// Bounds of the tasks in an answer to another machine. One task's encoded
// detail is at most detailBytes: its detail cut by fitDetail, else its
// snapshot, which is bounded by construction. A receipt carries one task and
// short fields cut to snapshotText (receiptMessage, the note), and a tasks
// answer adds tasks while they stay within tasksBytes after the first, so every
// answer stays below federation.MaxBody (TestFederationAnswersStayBounded).
const (
	detailBytes = 512 << 10
	tasksBytes  = 640 << 10
)

// fitTask is t with d as an answer carries it: d cut to fit detailBytes, else
// d's snapshot, marked cut, with the item of a retention cut when d has one:
// the item is small, and the reader of a task whose lines the retention deleted
// must see that, not only that the answer was cut for size. The whole text
// stays on this machine.
func fitTask(t federation.Task, d TaskDetail) (federation.Task, error) {
	// A nickname is display text of this machine: it never crosses a machine
	// wire, nor does a path of its files.
	d.Executor = ""
	d = withoutPaths(d)
	raw, err := json.Marshal(fitDetail(d))
	if err == nil && len(raw) > detailBytes {
		s := snapshot(d)
		s.Cut = true
		if d.DeletedActivity != nil && len(d.Activity) > 0 {
			s.Activity, s.DeletedActivity = []string{clipBytes(d.Activity[0], snapshotText)}, d.DeletedActivity
		}
		raw, err = json.Marshal(s)
	}
	if err != nil {
		return federation.Task{}, translate(err, messages{})
	}
	t.Detail = raw
	return t, nil
}

// fitDetail cuts a task's detail until it fits detailBytes, in steps:
// message bodies to 4 KiB, then activity lines to 256 bytes, then message
// bodies to 256 bytes. Cut marks a detail it cut; their whole text stays
// on this machine. A detail that still does not fit is fitTask's to
// replace with its snapshot.
func fitDetail(d TaskDetail) TaskDetail {
	fits := func() bool {
		b, err := json.Marshal(d)
		return err == nil && len(b) <= detailBytes
	}
	for _, step := range []func(){
		func() { d.Messages = cutMessages(d.Messages, 4<<10) },
		func() { d.Activity = cutLines(d.Activity, snapshotText) },
		func() { d.Messages = cutMessages(d.Messages, snapshotText) },
	} {
		if fits() {
			return d
		}
		step()
		d.Cut = true
	}
	return d
}

func cutMessages(in []Message, n int) []Message {
	out := make([]Message, len(in))
	for i, m := range in {
		m.Text = clipBytes(m.Text, n)
		out[i] = m
	}
	return out
}

func cutLines(in []string, n int) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = clipBytes(s, n)
	}
	return out
}

// LinkTasks is the tasks route: the link's tasks among ids; any other id
// is missing, whoever's it is. head asks for each workspace's head now
// (TaskQuery.Head), as an explicit task read does.
func (s *Service) LinkTasks(ctx context.Context, g MachineGrant, ids []string, head bool) (federation.Tasks, error) {
	if len(ids) == 0 || len(ids) > federation.MaxTaskIDs {
		return federation.Tasks{}, fail(InvalidArgument, "Give 1 to 100 task ids.")
	}
	for _, id := range ids {
		if !taskID.MatchString(id) {
			return federation.Tasks{}, fail(InvalidArgument, "A task id is task_ and at most 64 letters, digits or _.")
		}
	}
	h, err := s.FederationHealth(ctx)
	if err != nil {
		return federation.Tasks{}, err
	}
	out := federation.Tasks{Epoch: h.Epoch, Tasks: []federation.Task{}, Missing: []string{}}
	size := 0
	for i, id := range ids {
		t, _, err := s.linkTask(ctx, g, id, head)
		var e *Error
		switch {
		case errors.As(err, &e) && e.Code == NotFound:
			out.Missing = append(out.Missing, id)
		case err != nil:
			return federation.Tasks{}, err
		case len(out.Tasks) > 0 && size+len(t.Detail) > tasksBytes:
			// The rest waits for the next read.
			out.Later = ids[i:]
			return out, nil
		default:
			out.Tasks = append(out.Tasks, t)
			size += len(t.Detail)
		}
	}
	return out, nil
}

var taskID = regexp.MustCompile(`^task_[A-Za-z0-9_]{1,59}$`)

// LinkSettle is the settle route.
func (s *Service) LinkSettle(ctx context.Context, g MachineGrant, epoch, key string) (federation.Receipt, error) {
	r, err := s.store.Settle(ctx, g.ID, key, epoch)
	if err != nil {
		return federation.Receipt{}, translate(err, messages{invalid: "Give a request key."})
	}
	return s.receipt(ctx, g, r)
}
