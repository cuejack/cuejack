package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/task"
)

// The delegating machine's side of federation (A).

// remoteWait bounds one call that reaches another machine: within the
// agent socket's write timeout, so the answer is not lost locally.
const remoteWait = 8 * time.Second

// reachWait bounds the health read that tells whether a machine is
// reachable, when providers lists the paired machines.
const reachWait = 2 * time.Second

// MachineReach is a paired machine as providers lists it.
type MachineReach struct {
	Name      string `json:"name"`
	Reachable bool   `json:"reachable"`
}

// errOtherKey: a pairing's key file is not the key it recorded.
var errOtherKey = errors.New("the credential of this pairing is not the key it was made with")

// A fedLink is a pairing's kept transport: one channel to the machine, by a
// direct address or its room, multiplexed by all of the pairing's loops and
// opened again after a drop.
type fedLink struct {
	address, pin string
	rt           http.RoundTripper
	// lat is the channel's in-memory record.
	lat *federation.Latency
	// addrs is the machine's direct addresses, as its newest health
	// answer named them.
	addrs *federation.Addresses
}

// linkIdle closes a pairing's channel after it carried no request for
// that long: the loops of an active pairing never leave it idle, so only
// a pairing that ended (or waits in quarantine) loses its channel.
const linkIdle = 2 * time.Minute

// linkTransport is the pairing's kept transport, made at its first use from
// the pairing's own key (which must be the one it recorded, at every call),
// the room's URL and the pinned key of the other machine. Its one
// DialContext is the pairing's dialer: each dial is one race of the
// machine's direct addresses and its room, in the service's route memory
// under the pairing's id.
func (s *Service) linkTransport(m task.Machine) (*fedLink, error) {
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	// The key file is checked before every call, so a replaced key is never
	// used, kept transport or not.
	key, err := relay.LoadKey(s.fed.StateDir, filepath.Join("machines", m.PairingID), pairingKey)
	if err != nil {
		return nil, err
	}
	if federation.Fingerprint(key.Public()) != m.Fingerprint {
		return nil, errOtherKey
	}
	if l := s.links[m.PairingID]; l != nil && l.address == m.Address && l.pin == m.Pin {
		return l, nil
	}
	host, err := federation.ParseKey(m.Pin)
	if err != nil {
		return nil, err
	}
	name, pairing := m.Name, m.PairingID
	lat := &federation.Latency{}
	addrs := &federation.Addresses{}
	races := &federation.RaceLog{}
	dialer := &federation.Dialer{
		Room:      federation.Room{URL: m.Address, HostKey: host, Key: key.Private()},
		Addresses: addrs, Memory: s.fed.RouteMemory, Peer: m.PairingID, Client: s.fed.DirectClient,
		// The owner's typed addresses, from the ledger at each race.
		Typed: func(ctx context.Context) ([]federation.TypedAddress, error) {
			m, err := s.store.MachineByRef(ctx, pairing)
			return typedOf(m.Typed), err
		},
		// One line per race, a repeated failure counted.
		Raced: func(r federation.RaceRecord) {
			if line, ok := races.Line(r); ok {
				s.logf("federation: route race to machine %s: %s", name, line)
			}
		},
		// One line per channel's end, whoever ended it.
		Ended: func(e federation.ChannelEnd) {
			s.logf("federation: the channel to machine %s ended: %s", name, e)
		},
		Logf: s.logf,
	}
	// One open and end path: the record counts each channel the dialer
	// returns and hears its end.
	tr := federation.NewTransport(lat.Dial(dialer.Dial, nil))
	tr.Idle = linkIdle
	// A relay channel gives way to a direct one that may work.
	tr.Better = dialer.Better
	var rt http.RoundTripper = tr
	if s.fed.Transport != nil {
		rt = s.fed.Transport(tr)
	}
	rt = lat.Measure(rt)
	if s.links == nil {
		s.links = map[string]*fedLink{}
	}
	l := &fedLink{address: m.Address, pin: m.Pin, rt: rt, lat: lat, addrs: addrs}
	s.links[m.PairingID] = l
	return l, nil
}

// WatchRoutes forgets what the route memory learned at each wake from sleep
// and each network change: an address that failed on the old network may
// work on the new one. It returns when ctx ends, or at once without a wake
// signal.
func (s *Service) WatchRoutes(ctx context.Context) {
	wake := s.wakeC()
	if wake == nil || s.fed.RouteMemory == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			// The next channel before the reset: a wake during the reset
			// resets again.
			wake = s.wakeC()
			s.fed.RouteMemory.Reset()
		}
	}
}

// link reaches a paired machine on the pairing's kept transport and reads
// its health: its runtime id, which every other route needs, its history
// epoch, which A adopts when it changed (the old one's forwards and
// references stay frozen), and its direct addresses, which replace the ones
// A knew. A refused key marks the pairing revoked.
func (s *Service) link(ctx context.Context, m task.Machine) (*federation.Client, federation.Health, error) {
	l, err := s.linkTransport(m)
	if err != nil {
		return nil, federation.Health{}, err
	}
	id, err := s.store.Identity(ctx)
	if err != nil {
		return nil, federation.Health{}, err
	}
	client := federation.NewClient(l.rt, m.MachineID, id.MachineID)
	start := time.Now()
	h, err := client.Health(ctx)
	if err == nil {
		// Also an empty answer: the machine's listener is off, and the set
		// is dropped. The dial hints come and go with their routes.
		l.addrs.Learn(h.Routes, h.Hints)
	}
	var se *federation.StatusError
	if errors.As(err, &se) && se.Status == http.StatusUnauthorized {
		_, _ = s.store.MachineRevoked(ctx, m.PairingID)
	}
	if err == nil && h.Epoch != m.AcceptedEpoch {
		err = s.store.AdoptEpoch(ctx, m.PairingID, h.Epoch)
	}
	if err != nil {
		_ = s.machineOutcome(ctx, m, start, err.Error())
		return nil, federation.Health{}, err
	}
	// The machine answered: an earlier error no longer describes the link.
	_ = s.machineOutcome(ctx, m, start, "")
	return client, h, nil
}

// machineOutcome is the one path by which a call to a paired machine
// records what it found: message, or "" when the machine answered. start is
// when the call began; m is the pairing as the call read it before it went.
// The newest call wins: an error is recorded only when no call that started
// later has reached the machine, and only while the pairing is still in m's
// state, so a call that started before a success or before a newer
// activation, and ends after it, leaves no error. A success clears the
// error m read (MachineReached); an error recorded since stays.
func (s *Service) machineOutcome(ctx context.Context, m task.Machine, start time.Time, message string) error {
	s.reachedMu.Lock()
	defer s.reachedMu.Unlock()
	last := s.reached[m.PairingID]
	if message != "" {
		if !start.After(last) {
			return nil
		}
		_, err := s.store.MachineError(ctx, m.PairingID, m.State, message)
		return err
	}
	if start.After(last) {
		if s.reached == nil {
			s.reached = map[string]time.Time{}
		}
		s.reached[m.PairingID] = start
	}
	return s.store.MachineReached(ctx, m)
}

func unreachable(m task.Machine) error {
	return fail(Unavailable, "Machine "+m.Name+" is not reachable. Nothing was sent.")
}

// pairedMachine is the active pairing named name.
func (s *Service) pairedMachine(ctx context.Context, name string) (task.Machine, error) {
	m, err := s.store.MachineByRef(ctx, name)
	switch {
	case errors.Is(err, task.ErrNotFound):
		return task.Machine{}, fail(NotFound, "No paired machine has this name. providers lists them.")
	case err != nil:
		return task.Machine{}, translate(err, machineMessages)
	case m.State != "active":
		return task.Machine{}, fail(Unavailable, "Machine "+m.Name+" is "+m.State+", not paired. Its owner pairs it again.")
	}
	return m, nil
}

// MachineProviders is providers: without machine, this machine's list
// and the paired machines with whether each answers now; with machine,
// that machine's list and the project roots it granted.
func (s *Service) MachineProviders(ctx context.Context, role Role, machine string) (ProviderList, error) {
	if machine == "" {
		list, err := s.Providers(ctx, role)
		if err != nil {
			return list, err
		}
		list.Machines, err = s.reach(ctx)
		return list, err
	}
	if err := require(role, Agent, "listing providers"); err != nil {
		return ProviderList{}, err
	}
	m, err := s.pairedMachine(ctx, machine)
	if err != nil {
		return ProviderList{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.remoteWait)
	defer cancel()
	p, err := s.remoteProviders(ctx, m)
	if err != nil {
		return ProviderList{}, err
	}
	var list ProviderList
	if err := json.Unmarshal(p.List, &list); err != nil {
		return ProviderList{}, fail(Unavailable, "Machine "+m.Name+" answered a list this machine cannot read.")
	}
	list.Machine, list.Projects = m.Name, p.Projects
	return list, nil
}

func (s *Service) remoteProviders(ctx context.Context, m task.Machine) (federation.Providers, error) {
	client, h, err := s.link(ctx, m)
	if err != nil {
		return federation.Providers{}, unreachable(m)
	}
	p, err := client.Providers(ctx, h.RuntimeID)
	if err != nil {
		return federation.Providers{}, unreachable(m)
	}
	return p, nil
}

// reach lists the active pairings and reads each one's health at once.
func (s *Service) reach(ctx context.Context) ([]MachineReach, error) {
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return nil, translate(err, machineMessages)
	}
	var active []task.Machine
	for _, m := range machines {
		if m.State == "active" {
			active = append(active, m)
		}
	}
	out := make([]MachineReach, len(active))
	var wg sync.WaitGroup
	for i, m := range active {
		out[i].Name = m.Name
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(ctx, reachWait)
			defer cancel()
			if _, _, err := s.link(ctx, m); err == nil {
				out[i].Reachable = true
			}
		}()
	}
	wg.Wait()
	return out, nil
}

// delegateRemote is delegate(machine). A repeat finds its forward first,
// offline too. A new request is checked against the other machine's
// providers (advice: that machine decides), committed as a forward, then
// sent once. Without a definite answer the forward is unknown and settles
// by its key, never sent again.
func (s *Service) delegateRemote(ctx context.Context, role Role, in DelegateRequest) (Task, error) {
	if in.To != "" || in.ContextID != "" || len(in.ReferenceTaskIDs) > 0 || in.Workspace != "" || in.Start != "" {
		return Task{}, fail(InvalidArgument, "With machine, give cwd, brief and a provider or profile, and optionally model, effort, mode, speed, title, name, worktree and base.")
	}
	if in.Cwd == "" || strings.TrimSpace(in.Brief) == "" || (in.Profile == "" && in.Provider == "") {
		return Task{}, fail(InvalidArgument, "With machine, give cwd (a directory on that machine), brief, and a provider or profile.")
	}
	fs, release, err := s.filesIn(in.Files)
	if err != nil {
		return Task{}, err
	}
	defer release()
	o, err := s.callerOrigin(ctx, role, in.Originator)
	if err != nil {
		return Task{}, err
	}
	if !reaches(o) {
		return Task{}, onlyThisMac
	}
	m, err := s.pairedMachine(ctx, in.Machine)
	if err != nil {
		return Task{}, err
	}
	req := federation.Delegate{Profile: in.Profile, Provider: in.Provider, Model: in.Model, Effort: in.Effort, Mode: in.Mode,
		Speed: in.Speed, Cwd: in.Cwd, Brief: in.Brief, Title: in.Title, Name: in.Name, Worktree: in.Worktree, Base: in.Base, Files: fileRefs(fs)}
	digest := digestOf(struct {
		Machine string
		Request federation.Delegate
	}{m.MachineID, req})
	f, err := s.store.FindForward(ctx, in.Originator, in.Key, digest, KeylessWindow)
	switch {
	case err == nil:
		return s.delegateOutcome(ctx, f, callDelegate, true, nil)
	case errors.Is(err, task.ErrConflict):
		return Task{}, fail(Conflict, "The key was used for another request. Give the same arguments to read it, or use a new key.")
	case !errors.Is(err, task.ErrNotFound):
		return Task{}, translate(err, delegateMessages)
	}
	id, err := s.store.Identity(ctx)
	if err != nil {
		return Task{}, translate(err, messages{})
	}
	if id.Restored() {
		return Task{}, sendsNothing
	}
	ctx, cancel := context.WithTimeout(ctx, s.remoteWait)
	defer cancel()
	client, h, err := s.link(ctx, m)
	if err != nil {
		return Task{}, unreachable(m)
	}
	if h.Restored {
		return Task{}, fail(Unavailable, "Machine "+m.Name+"'s ledger was restored. It takes no requests until its owner releases it. Nothing was sent.")
	}
	p, err := client.Providers(ctx, h.RuntimeID)
	if err != nil {
		return Task{}, unreachable(m)
	}
	if err := preflight(m.Name, p, req); err != nil {
		return Task{}, err
	}
	// Not in the digest: a repeat is the same request whatever the scope
	// is now. That machine enforces the chain's scope itself (admitMode
	// there).
	if o.Risky != "" {
		req.Origin = &federation.Origin{Risky: o.Risky, AllMacs: o.AllMacs, Revision: o.Revision}
	}
	if req.Origin != nil && !p.Origins {
		return Task{}, fail(Unavailable, "Machine "+m.Name+" runs a Cuejack that cannot keep a connected agent's limits. Update it first. Nothing was sent.")
	}
	// The files first, within the call's bound: the request goes only once
	// that machine holds them all (federation-files.md). A cut keeps what
	// arrived there, and a repeat sends the rest.
	if err := s.pushWithin(ctx, client, h, req.Files); err != nil {
		return Task{}, pushNote(m.Name, err)
	}
	f, existed, err := s.store.CreateForward(ctx, m.PairingID, in.Originator, in.Key, "delegate", digest, KeylessWindow)
	switch {
	case errors.Is(err, task.ErrQuarantine):
		return Task{}, sendsNothing
	case err != nil:
		return Task{}, translate(err, delegateMessages)
	case existed:
		return s.delegateOutcome(ctx, f, callDelegate, true, nil)
	}
	req.Key = f.ID
	r, err := client.Delegate(ctx, h.RuntimeID, f.Epoch, req)
	// The send's outcome is recorded whatever ended the send: a deadline
	// or the caller's cancellation must not leave the forward sending.
	ctx, done := outcomeContext(ctx)
	defer done()
	// A 4xx is B's answer before any effect: admission, or its own checks.
	refusal, err := s.recordOutcome(ctx, m, f, r, err, false)
	if err != nil {
		return Task{}, err
	}
	return s.delegateOutcome(ctx, f, callDelegate, false, refusal)
}

// outcomeWait bounds the ledger write of a request's outcome, which runs
// after the request's own deadline or its caller's cancellation.
const outcomeWait = 5 * time.Second

// outcomeContext is a context for recording the outcome of a request that
// may have left this machine: neither ctx's deadline nor its cancellation
// ends it, only outcomeWait.
func outcomeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), outcomeWait)
}

var sendsNothing = fail(Unavailable, "This machine's ledger was restored. It sends nothing to other machines until the owner releases it; give your user this command: cuejack machine release.")

// statusCodes are the codes B's refusal may carry back.
var statusCodes = map[Code]bool{InvalidArgument: true, NotFound: true, Conflict: true, PermissionDenied: true, Unavailable: true}

// preflight checks a delegate against the other machine's providers
// answer before anything is committed: the profile or provider, and cwd
// inside a granted root. The answer is advice; that machine decides.
func preflight(name string, p federation.Providers, req federation.Delegate) error {
	var list ProviderList
	if err := json.Unmarshal(p.List, &list); err != nil {
		return fail(Unavailable, "Machine "+name+" answered a list this machine cannot read. Nothing was sent.")
	}
	if req.Profile != "" {
		i := slices.IndexFunc(list.Profiles, func(v Profile) bool { return v.Name == req.Profile })
		switch {
		case i < 0:
			return fail(InvalidArgument, "Machine "+name+" has no profile "+quote(req.Profile)+". providers with machine "+name+" lists its profiles. Nothing was sent.")
		case !list.Profiles[i].Enabled:
			return fail(InvalidArgument, "Profile "+quote(req.Profile)+" is turned off on machine "+name+". Nothing was sent.")
		case !list.Profiles[i].Available:
			return fail(InvalidArgument, "Profile "+quote(req.Profile)+" cannot run on machine "+name+": "+list.Profiles[i].Unavailable+" Nothing was sent.")
		}
	}
	if req.Provider != "" {
		i := slices.IndexFunc(list.Providers, func(v ProviderView) bool { return v.Name == req.Provider })
		if i < 0 || !list.Providers[i].Available {
			return fail(InvalidArgument, "Provider "+quote(req.Provider)+" cannot run on machine "+name+". providers with machine "+name+" lists what can. Nothing was sent.")
		}
	}
	for _, root := range p.Projects {
		if req.Cwd == root || strings.HasPrefix(req.Cwd, strings.TrimSuffix(root, "/")+"/") {
			return nil
		}
	}
	return fail(PermissionDenied, "cwd must be inside a project that machine "+name+" granted: "+strings.Join(p.Projects, ", ")+". Nothing was sent.")
}

// applyReceipt commits the other machine's receipt of a forward: the task
// and its reference, or the refusal.
//
// A commit that fails returns no forward: the outcome is written for the
// original one, by its id. note, when set, tells the sender of a refusal.
func (s *Service) applyReceipt(ctx context.Context, f task.Forward, r federation.Receipt, note string) (task.Forward, error) {
	var g task.Forward
	var err error
	switch {
	case r.Outcome == federation.Committed && f.Kind == task.ReceiptSend && r.Sent != nil:
		g, err = s.store.CommitSent(ctx, f.ID, r.Epoch, r.Sent.MessageID)
	case r.Outcome == federation.Committed && r.Task != nil && f.Kind != task.ReceiptSend:
		// What the receipt says besides the task, the note included, stays
		// with the forward: a repeat answers it as the receipt said it.
		var answer []byte
		if answer, err = json.Marshal(receiptAnswer(r)); err != nil {
			return f, translate(err, messages{})
		}
		g, err = s.store.CommitControl(ctx, f.ID, confirmed(*r.Task, r.Epoch), answer)
	case r.Outcome == federation.Refused:
		g, err = s.store.ForwardRefused(ctx, f.ID, r.Reason, note)
	default:
		return f, fail(Unavailable, "The machine answered a receipt this machine cannot read.")
	}
	if errors.Is(err, task.ErrEpoch) || errors.Is(err, task.ErrNotActive) {
		// An answer of a history A no longer accepts, or through a pairing
		// no longer active, changes nothing; through a pairing that ended
		// the store writes the end's reason.
		return s.store.ForwardUnknown(ctx, f.ID, "The answer is of a history or a pairing this machine no longer accepts. This forward stays unknown.")
	}
	if err != nil {
		return f, translate(err, messages{})
	}
	return g, nil
}

// delegateOutcome is what the caller of delegate(machine), or of
// delegate(to) a remote session (call callPeer), gets for a forward: the
// task it committed, or why there is none (forwardOutcome). A repeat
// settles an unknown forward first.
func (s *Service) delegateOutcome(ctx context.Context, f task.Forward, call string, repeat bool, refusal *federation.StatusError) (Task, error) {
	if repeat && f.State == task.ForwardUnknown {
		s.settle(ctx, f)
	}
	f, err := s.forwardOutcome(ctx, f.ID, call, refusal)
	if err != nil {
		return Task{}, err
	}
	r, err := s.store.RemoteTaskOf(ctx, f.ID)
	if err != nil {
		return Task{}, translate(err, messages{})
	}
	name := s.machineName(ctx, r.PairingID)
	out := remoteDetail(r, name, nil).Task
	out.Deduplicated = repeat && f.Key == ""
	// The first answer, a settled one and a repeat name the same effects
	// not done: the note of the receipt, which a bounded detail may not
	// carry the facts of; a forward committed without one (by a notice)
	// derives it.
	var a controlAnswer
	if f.Answer != "" && json.Unmarshal([]byte(f.Answer), &a) == nil {
		out.Note = a.Note
	} else {
		out.Note = partialNote(out.Workspace)
	}
	return out, nil
}

func (s *Service) machineName(ctx context.Context, pairingID string) string {
	if m, err := s.store.MachineByRef(ctx, pairingID); err == nil {
		return m.Name
	}
	return ""
}

// settle asks the other machine for an unknown forward's outcome by its
// original key and history epoch: its receipt, or a refusal the original
// can no longer pass. It never sends the request again. In quarantine, or
// when that machine is unreachable, in quarantine itself or of another
// history, the forward stays unknown. A send's or message's refusal is told
// to its sender: their drain settles them, so no call answers it.
func (s *Service) settle(ctx context.Context, f task.Forward) task.Forward {
	id, err := s.store.Identity(ctx)
	if err != nil || id.Restored() {
		return f
	}
	m, err := s.store.MachineByRef(ctx, f.PairingID)
	if err != nil || m.State != "active" {
		return f
	}
	ctx, cancel := context.WithTimeout(ctx, s.remoteWait)
	defer cancel()
	client, h, err := s.link(ctx, m)
	if err != nil {
		return f
	}
	if h.Epoch != f.Epoch {
		if g, err := s.store.ForwardUnknown(ctx, f.ID, "Machine "+m.Name+"'s history changed. This forward stays unknown; its owner can check that machine."); err == nil {
			f = g
		}
		return f
	}
	if h.Restored {
		return f
	}
	r, err := client.Settle(ctx, h.RuntimeID, f.Epoch, f.ID)
	ctx, done := outcomeContext(ctx)
	defer done()
	if err != nil {
		if g, err := s.store.ForwardUnknown(ctx, f.ID, unknownReason(err)); err == nil {
			f = g
		}
		return f
	}
	note := ""
	if outboxKind(f.Kind) {
		note = "The connection dropped while it was sent, and machine " + m.Name + " did not get it. Nothing was delivered. Send it again."
	}
	if g, err := s.applyReceipt(ctx, f, r, note); err == nil {
		f = g
	}
	return f
}

// SettleForwards settles every unknown forward once, in the background
// after start, but sends and messages: their drain settles them
// (RunOutbox). It returns the forwards that stay unknown.
func (s *Service) SettleForwards(ctx context.Context) ([]task.Forward, error) {
	forwards, err := s.store.UnknownForwards(ctx)
	if err != nil {
		return nil, err
	}
	var left []task.Forward
	for _, f := range forwards {
		if f = s.settle(ctx, f); f.State == task.ForwardUnknown {
			left = append(left, f)
		}
	}
	return left, nil
}

// remoteDetail is a reference as the caller reads it.
func remoteDetail(r task.RemoteTask, machine string, reachable *bool) TaskDetail {
	var d TaskDetail
	_ = json.Unmarshal(r.Detail, &d)
	d.Machine, d.Reachable, d.ConfirmedAt, d.Version = machine, reachable, r.ConfirmedAt, r.Version
	// A task on another machine shows no executor nickname.
	d.Executor = ""
	d.Key = r.Key
	if d.Key == "" {
		d.Key = r.ForwardID
	}
	return d
}

// remoteTask reads a task another machine runs for the caller: live when
// that machine answers, applied to the reference by version, else the
// reference with reachable false. ok is false when the caller has no such
// reference. head asks that machine for the workspace's head now
// (TaskQuery.Head).
func (s *Service) remoteTask(ctx context.Context, who, id string, head bool) (_ TaskDetail, ok bool, _ error) {
	r, ok, err := s.remoteRef(ctx, who, id)
	if !ok || err != nil {
		return TaskDetail{}, ok, err
	}
	m, err := s.store.MachineByRef(ctx, r.PairingID)
	if err != nil {
		return TaskDetail{}, true, translate(err, machineMessages)
	}
	reachable := false
	if m.State == "active" {
		if fresh, err := s.readRemote(ctx, m, r, head); err == nil {
			r, reachable = fresh, true
		}
	}
	d := remoteDetail(r, m.Name, &reachable)
	s.localReportFiles(ctx, &d)
	return d, true, nil
}

// readRemote reads a referenced task live and applies it by version. A
// reference of another history than the machine's is frozen: no read.
func (s *Service) readRemote(ctx context.Context, m task.Machine, r task.RemoteTask, head bool) (task.RemoteTask, error) {
	ctx, cancel := context.WithTimeout(ctx, s.remoteWait)
	defer cancel()
	client, h, err := s.link(ctx, m)
	if err != nil {
		return r, err
	}
	if h.Epoch != r.Epoch {
		return r, task.ErrEpoch
	}
	ts, err := client.Tasks(ctx, h.RuntimeID, []string{r.TaskID}, head)
	if err != nil {
		return r, err
	}
	for _, t := range ts.Tasks {
		if t.TaskID == r.TaskID {
			return s.store.ApplyRemote(ctx, m.MachineID, confirmed(t, ts.Epoch))
		}
	}
	return r, task.ErrNotFound
}

// recordOutcome writes what the one send of forward f to machine m got: a
// receipt (applyReceipt), a 4xx refusal, which it returns so that the
// answer keeps its code, or else unknown with the error. The answer is
// forwardOutcome's, read after this write. It owns the forward's
// diagnostic: one log line when the forward the store returns is unknown,
// none when the store kept a committed or refused outcome. A settle, which
// shares applyReceipt, logs none. tell is set when the drain sent it: a
// refusal is told to the sender.
func (s *Service) recordOutcome(ctx context.Context, m task.Machine, f task.Forward, r federation.Receipt, sendErr error, tell bool) (*federation.StatusError, error) {
	var (
		se  *federation.StatusError
		g   task.Forward
		err error
		why string
	)
	refused := func(reason string) string {
		if !tell {
			return ""
		}
		return "Machine " + m.Name + " refused it: " + reason
	}
	switch {
	case sendErr == nil:
		g, err = s.applyReceipt(ctx, f, r, refused(r.Reason))
		why = "answer not accepted (an old history or a pairing no longer active)"
	case errors.As(sendErr, &se) && se.Status < 500:
		// Unknown here: the pairing ended before the refusal was written.
		g, err = s.store.ForwardRefused(ctx, f.ID, se.Message, refused(se.Message))
		why = "pairing no longer active, " + federation.Diagnose(sendErr).String()
	default:
		se = nil
		g, err = s.store.ForwardUnknown(ctx, f.ID, unknownReason(sendErr))
		why = federation.Diagnose(sendErr).String()
	}
	if err == nil && g.State == task.ForwardUnknown {
		s.logUnknown(m, f, why)
	}
	if sendErr == nil {
		return nil, err
	}
	return se, translate(err, messages{})
}

// unknownReason is the reason an unknown forward keeps: the typed diagnosis
// of err, never its text, which for a 5xx is the peer's message.
func unknownReason(err error) string {
	return "outcome unknown: " + federation.Diagnose(err).String()
}

func (s *Service) logUnknown(m task.Machine, f task.Forward, why string) {
	s.logf("federation: forward %s to machine %s: outcome unknown: %s", f.ID, m.Name, why)
}
