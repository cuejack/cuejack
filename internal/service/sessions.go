package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// The sessions of paired machines. A machine whose grant to this one has the
// view scope shares its live sessions (not its executors).

const (
	// remoteStale is the age past which a reachable machine's view no
	// longer vouches for its sessions (the view worker confirms an idle
	// view every viewWait seconds).
	remoteStale = 30 * time.Second
	// maxRemoteSessions bounds the remote sessions one listing carries.
	maxRemoteSessions = 500
	// remoteRead bounds the live read of one remote session, health
	// included.
	remoteRead = 3 * time.Second
	// The machine that answers a read ends it sooner: its report wait,
	// then its live reads, all within linkAgentWait.
	linkAgentWait = 2500 * time.Millisecond
	linkReport    = time.Second
	linkLive      = 2200 * time.Millisecond
)

// remoteSession is one session of a paired machine as its view lists it:
// handle is the session's handle there, name its recorded name there (what
// a name resolves by), view its line here (qualified, with the shown name).
type remoteSession struct {
	pairingID, machine string
	handle             string
	name               task.RecordedName
	view               AgentView
}

// remoteList is every session of the paired machines that share them
// (resolution reads all; a listing shows the first maxRemoteSessions),
// and what the listing could not see.
type remoteList struct {
	sessions   []remoteSession
	notCovered []string
	// answered holds the pairings whose view has a snapshot.
	answered map[string]bool
	// quarantine: this machine is in quarantine and shows no session of
	// another machine.
	quarantine bool
}

// inQuarantine is the notCovered line of a quarantined machine.
const inQuarantine = "This machine is in quarantine, so it shows no session of another machine. To end it, give your user this command: cuejack machine release."

// remoteFor reports whether the caller sees other machines' sessions: the
// owner and the agents of this machine do; a grant's conversations only
// with Use all my Macs (remote-oauth.md).
func (s *Service) remoteFor(ctx context.Context, role Role, originator string) (bool, error) {
	return s.allMacs(ctx, role, originator)
}

// remoteSessions lists the sessions of every active pairing whose grant
// has view, from its view's last snapshot. A view that is unreachable or
// older than remoteStale makes its sessions unverifiable. In quarantine
// the list is empty: the owner's views go on, the agents see nothing new.
func (s *Service) remoteSessions(ctx context.Context) (remoteList, error) {
	out := remoteList{answered: map[string]bool{}}
	id, err := s.store.Identity(ctx)
	if err != nil {
		return remoteList{}, err
	}
	if id.Restored() {
		out.quarantine, out.notCovered = true, []string{inQuarantine}
		return out, nil
	}
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return remoteList{}, err
	}
	snaps, now := s.views.snaps(), time.Now()
	for _, m := range machines {
		if m.State != "active" || !m.Scopes.View {
			continue
		}
		v, ok := snaps[m.PairingID]
		if !ok || v.status == nil || v.name != m.Name {
			out.notCovered = append(out.notCovered, "Machine "+m.Name+" did not answer yet, so its sessions are not listed.")
			continue
		}
		out.answered[m.PairingID] = true
		why := ""
		if !v.reachable || now.Sub(v.observed) > remoteStale {
			since := v.observed
			if !v.unreachable.IsZero() {
				since = v.unreachable
			}
			why = "Machine " + m.Name + " is unreachable since " + since.UTC().Format(time.RFC3339) + ". " + MayStillRun
		}
		for _, r := range v.status.Repositories {
			for _, w := range r.Workspaces {
				for _, a := range w.Agents {
					// A row kept only for its live task is the
					// owner's to see, never a target.
					if a.Kind == task.KindExecutor || a.Holding || !remoteHandle(a.Handle) {
						continue
					}
					out.sessions = append(out.sessions, remoteLine(m, a, cmp.Or(a.Cwd, w.Path), why, now))
				}
			}
		}
	}
	return out, nil
}

// remoteHandle reports whether a handle another machine gave can be
// qualified here: one bounded token without @.
func remoteHandle(h string) bool {
	return h != "" && len(h) <= 128 && !strings.ContainsAny(h, "@ \t\r\n")
}

// qualifiedHandle splits a qualified handle, <handle>@<machine name>, at
// its last @: the handle one token (remoteHandle), the machine a pairing
// name (task.MachineName). Anything else, such as the name "API @ v2", is
// no qualified handle and resolves as a handle or name of this machine.
func qualifiedHandle(to string) (handle, machine string, ok bool) {
	i := strings.LastIndexByte(to, '@')
	if i < 0 || !remoteHandle(to[:i]) || !task.MachineName.MatchString(to[i+1:]) {
		return "", "", false
	}
	return to[:i], to[i+1:], true
}

// wireName is the recorded name another machine gives for its agent handle,
// bounded and decoded (task.WireName), for the status view and the agent route
// alike.
func wireName(r task.RecordedName, handle string) task.RecordedName {
	line := func(s string, n int) string { return clipBytes(oneLine(clean(s, n)), n) }
	return task.WireName(task.RecordedName{Name: line(r.Name, 512), Source: line(r.Source, 16)}, handle)
}

// remoteLine is a session of machine m as this machine lists it. why,
// when set, is the stale view's reason: the session is unverifiable.
func remoteLine(m task.Machine, a StatusAgent, cwd, why string, now time.Time) remoteSession {
	// name is the recorded name (decoded when the view came, observed), the one
	// a name resolves by; the view shows the name made from it here.
	r := remoteSession{pairingID: m.PairingID, machine: m.Name, handle: a.Handle, name: a.RecordedName}
	shown, source := task.Shown(r.name, a.Handle)
	v := AgentView{Handle: a.Handle + "@" + m.Name, Name: shown, NameSource: source, Status: a.Status, Why: a.Why,
		Kind: a.Kind, Harness: a.Harness, Surface: a.Surface, Cwd: cwd, LastActive: a.LastActive, Machine: m.Name, Step: a.Step}
	if why != "" {
		v.Status, v.Why = task.StatusUnverifiable, why
	}
	if t, err := time.Parse(time.RFC3339, a.LastActive); err == nil {
		v.LastActiveAgo = Ago(t, now)
	}
	r.view = boundView(v)
	return r
}

// boundView cleans a view another machine gave: one line per field, each
// bounded. Its name is made here from the recorded name (wireName).
func boundView(v AgentView) AgentView {
	line := func(s string, n int) string { return clipBytes(oneLine(clean(s, n)), n) }
	v.Status, v.Why = line(v.Status, 32), line(v.Why, 512)
	v.Kind, v.Harness, v.Surface, v.Cwd = line(v.Kind, 16), line(v.Harness, 64), line(v.Surface, 64), line(v.Cwd, 4096)
	v.LastActive, v.Delivery, v.DeliveryDetail, v.Repository = line(v.LastActive, 64), line(v.Delivery, 16), line(v.DeliveryDetail, 512), line(v.Repository, 4096)
	v.Step = boundStep(v.Status, v.Step)
	v.NativeKey, v.Originator, v.Grant, v.MCP, v.You, v.ForgetReason, v.ForgotAt, v.Profile = "", "", "", nil, false, "", "", ""
	return v
}

// A target is what a handle or name resolves to: an agent of this
// machine, or (remote set) a session of a paired machine.
type target struct {
	agent  task.Agent
	remote *remoteSession
	// unseen: remote names a qualified session of a machine whose view has no
	// snapshot yet. Only send takes it (the other machine decides not_found);
	// every other call gives notAnswered.
	unseen bool
}

// isNamed reports whether an address means the agent with the recorded name
// name. What has the form of a handle is a handle only: a stale one never
// reaches another agent that has it as its name.
func isNamed(name, address string) bool {
	return name != "" && name == address && !task.IsHandle(address)
}

// useName goes with an address that resolves to nothing: a name works
// too, but not one in the form of a handle. find is how to find the agent.
func useName(address, find string) string {
	if task.IsHandle(address) {
		return "Cuejack reads this spelling as a handle, never as a name. Take the current handle from the agents tool (scope all for a paired machine)."
	}
	if strings.HasPrefix(address, "task_") {
		return "If it is a task id, give the whole id: task_ and 32 hex digits."
	}
	return "A handle can change; the agent's name works too. " + find
}

// notAnswered is the refusal of a call that needs machine name's view
// before it answered once.
func notAnswered(name string) error {
	return fail(Unavailable, "Machine "+name+" did not answer yet. Try again in a few seconds.")
}

// resolve resolves to over local (the agents of this machine that match it, as
// the caller's request reads them) and, when remote, the sessions of the paired
// machines that share them. h@b names the session of machine b with the
// handle or unique name h; a bare handle or name must match one session
// anywhere (choose).
func (s *Service) resolve(ctx context.Context, to string, local []task.Agent, remote bool) (target, error) {
	if !remote {
		return choose(to, local, nil)
	}
	if h, name, ok := qualifiedHandle(to); ok {
		return s.qualified(ctx, h, name)
	}
	others, err := s.remoteSessions(ctx)
	if err != nil {
		return target{}, err
	}
	var found []remoteSession
	for _, r := range others.sessions {
		if r.handle == to || isNamed(r.name.Name, to) {
			found = append(found, r)
		}
	}
	// A name can have spaces: name@machine, once no session has the whole
	// of it as its name.
	if i := strings.LastIndexByte(to, '@'); len(local)+len(found) == 0 && i > 0 && strings.TrimSpace(to[:i]) == to[:i] && task.MachineName.MatchString(to[i+1:]) {
		return s.qualified(ctx, to[:i], to[i+1:])
	}
	return choose(to, local, found)
}

// qualified resolves the session with the handle or unique name h of the
// machine paired as name.
func (s *Service) qualified(ctx context.Context, h, name string) (target, error) {
	m, err := s.store.MachineByRef(ctx, name)
	if errors.Is(err, task.ErrNotFound) || (err == nil && (m.Name != name || m.State != "active")) {
		return target{}, fail(NotFound, "No paired machine has the name "+quote(name)+". Use the agents tool with scope all to see the sessions.")
	}
	if err != nil {
		return target{}, err
	}
	if !m.Scopes.View {
		return target{}, fail(PermissionDenied, "Machine "+name+" does not share its sessions.")
	}
	others, err := s.remoteSessions(ctx)
	if err != nil {
		return target{}, err
	}
	if others.quarantine {
		return target{}, fail(Unavailable, inQuarantine)
	}
	var named []remoteSession
	for _, r := range others.sessions {
		if r.pairingID != m.PairingID {
			continue
		}
		if r.handle == h {
			return target{remote: &r}, nil
		}
		if isNamed(r.name.Name, h) {
			named = append(named, r)
		}
	}
	if len(named) > 0 {
		return choose(h+"@"+name, nil, named)
	}
	if !others.answered[m.PairingID] {
		if !remoteHandle(h) {
			return target{}, notAnswered(name)
		}
		name, source := task.Shown(task.RecordedName{}, h)
		v := AgentView{Handle: h + "@" + m.Name, Name: name, NameSource: source, Machine: m.Name}
		return target{remote: &remoteSession{pairingID: m.PairingID, machine: m.Name, handle: h, view: v}, unseen: true}, nil
	}
	return target{}, fail(NotFound, "Machine "+name+" has no session "+quote(h)+". "+useName(h, "Use the agents tool with scope all to see the sessions."))
}

// choose picks the one agent among those that match to: local agents and
// remote sessions. None is not found; more than one is a conflict that
// lists each handle, with the machine of a remote one and the known cwd.
func choose(to string, local []task.Agent, remote []remoteSession) (target, error) {
	switch {
	case len(local)+len(remote) == 0:
		return target{}, fail(NotFound, "No agent has the handle or name "+quote(to)+". "+useName(to, "Use the agents tool to find it."))
	case len(local) == 1 && len(remote) == 0:
		return target{agent: local[0]}, nil
	case len(local) == 0 && len(remote) == 1:
		return target{remote: &remote[0]}, nil
	}
	options := make([]string, 0, len(local)+len(remote))
	for _, a := range local {
		option := a.Handle
		if a.Cwd != "" {
			option += " (cwd " + a.Cwd + ")"
		}
		options = append(options, option)
	}
	for _, r := range remote {
		option := r.view.Handle + " (machine " + r.machine
		if r.view.Cwd != "" {
			option += ", cwd " + r.view.Cwd
		}
		options = append(options, option+")")
	}
	return target{}, fail(Conflict, "More than one agent has the name "+quote(to)+". Use one of these handles: "+strings.Join(options, ", "))
}

// remoteAgent reads a remote session live from its machine. The authority to
// read is checked before the read and again before its answer is given.
func (s *Service) remoteAgent(ctx context.Context, r remoteSession) (AgentDetail, error) {
	no := false
	fallback := AgentDetail{AgentView: r.view, Tasks: []AgentTaskView{}}
	fallback.Reachable = &no
	m, err := s.mayRead(ctx, r, "")
	if err != nil {
		return AgentDetail{}, err
	}
	read, cancel := context.WithTimeout(ctx, remoteRead)
	defer cancel()
	d, err := s.readSession(read, m, r.handle)
	if _, again := s.mayRead(ctx, r, m.MachineID); again != nil {
		return AgentDetail{}, again
	}
	var se *federation.StatusError
	if errors.As(err, &se) {
		switch se.Code {
		case string(PermissionDenied):
			return AgentDetail{}, fail(PermissionDenied, "Machine "+r.machine+" does not share its sessions.")
		case string(NotFound):
			return AgentDetail{}, fail(NotFound, "Machine "+r.machine+" has no session "+quote(r.handle)+" now. Use the agents tool with scope all to see the sessions.")
		}
	}
	if err != nil {
		return fallback, nil
	}
	return d, nil
}

// mayRead checks that this machine may read r now: it is not in
// quarantine, and r's pairing is active, has view and (when machineID is
// set) still pairs with that machine.
func (s *Service) mayRead(ctx context.Context, r remoteSession, machineID string) (task.Machine, error) {
	id, err := s.store.Identity(ctx)
	if err != nil {
		return task.Machine{}, translate(err, agentMessages)
	}
	if id.Restored() {
		return task.Machine{}, fail(Unavailable, inQuarantine)
	}
	m, err := s.store.MachineByRef(ctx, r.pairingID)
	if err != nil && !errors.Is(err, task.ErrNotFound) {
		return task.Machine{}, translate(err, agentMessages)
	}
	if err != nil || m.PairingID != r.pairingID || m.State != "active" || !m.Scopes.View || (machineID != "" && m.MachineID != machineID) {
		return task.Machine{}, fail(PermissionDenied, "Machine "+r.machine+" does not share its sessions.")
	}
	return m, nil
}

// readSession reads session handle from machine m and bounds the answer
// as its machine had to (boundAgent).
func (s *Service) readSession(ctx context.Context, m task.Machine, handle string) (AgentDetail, error) {
	client, h, err := s.link(ctx, m)
	if err != nil {
		return AgentDetail{}, err
	}
	raw, err := client.Agent(ctx, h.RuntimeID, handle)
	if err != nil {
		return AgentDetail{}, err
	}
	return readLinkDetail(raw, m.Name, handle)
}

// readLinkDetail reads machine's answer for its session handle, bounded:
// its recorded name decoded as a view's (wireName) and shown here.
func readLinkDetail(raw []byte, machine, handle string) (AgentDetail, error) {
	var ld LinkDetail
	if err := json.Unmarshal(raw, &ld); err != nil || ld.Handle != handle {
		return AgentDetail{}, fmt.Errorf("machine %s answered an agent this machine cannot read", machine)
	}
	d := ld.AgentDetail
	boundAgent(&d)
	d.Handle, d.Machine = handle+"@"+machine, machine
	d.AgentView = boundView(d.AgentView)
	d.Name, d.NameSource = task.Shown(wireName(ld.RecordedName, handle), handle)
	yes := true
	d.Reachable = &yes
	return d, nil
}

// boundAgent bounds a session's detail for another machine, on the
// machine that sends it and again on the one that reads it: at most
// federation.MaxAgentLines activity lines (prompt, steps, text) and open
// tasks with ids, each line one line of at most federation.MaxAgentLine
// bytes; the tasks past the bound are counted by state.
func boundAgent(d *AgentDetail) {
	line := func(s string) string {
		return clipBytes(oneLine(clean(s, federation.MaxAgentLine)), federation.MaxAgentLine)
	}
	if a := d.Activity; a != nil {
		a.Source, a.TurnID, a.Ended, a.At = line(a.Source), line(a.TurnID), line(a.Ended), line(a.At)
		a.Prompt, a.Text, a.Lines = line(a.Prompt), line(a.Text), nil
		if n := federation.MaxAgentLines - 2; len(a.Steps) > n {
			a.Steps = a.Steps[len(a.Steps)-n:]
		}
		for i := range a.Steps {
			a.Steps[i] = line(a.Steps[i])
		}
	}
	if d.Tasks == nil {
		d.Tasks = []AgentTaskView{}
	}
	if len(d.Tasks) > federation.MaxAgentLines {
		if d.OtherTasks == nil {
			d.OtherTasks = map[string]int{}
		}
		for _, t := range d.Tasks[federation.MaxAgentLines:] {
			d.OtherTasks[line(t.State)]++
		}
		d.Tasks = d.Tasks[:federation.MaxAgentLines]
	}
	for i := range d.Tasks {
		t := &d.Tasks[i]
		t.TaskID, t.State, t.Reason, t.ReasonDetail, t.ActivityAfterIdle = line(t.TaskID), line(t.State), line(t.Reason), line(t.ReasonDetail), nil
	}
	d.AutoName, d.WorkspaceName, d.WorkspaceTitle, d.WorkspacePath = "", "", "", ""
}

// LinkDetail is the agent route's answer: the session's detail with its
// recorded name. The reader shows the name it makes from it (readSession).
type LinkDetail struct {
	AgentDetail
	task.RecordedName
}

// LinkAgent is the agent route: one session of this machine, read live for a
// grant with view, bounded (boundAgent) and within linkAgentWait.
func (s *Service) LinkAgent(ctx context.Context, g MachineGrant, handle string) (LinkDetail, error) {
	// One bound from entry: the ledger reads, the report wait and the live
	// reads share it.
	ctx, cancel := context.WithTimeout(ctx, linkAgentWait)
	defer cancel()
	ctx = withLiveBudget(ctx, time.Now().Add(linkLive), observeTimeout)
	if !g.Scopes.View {
		return LinkDetail{}, fail(PermissionDenied, "This machine did not grant view.")
	}
	if !remoteHandle(handle) {
		return LinkDetail{}, fail(InvalidArgument, "Give the handle of a session on this machine.")
	}
	a, err := s.store.AgentByHandle(ctx, handle)
	if errors.Is(err, task.ErrNotFound) || (err == nil && a.Kind == task.KindExecutor) {
		return LinkDetail{}, fail(NotFound, "No session on this machine has this handle.")
	}
	if err != nil {
		return LinkDetail{}, translate(err, agentMessages)
	}
	pass := harness.NewPass()
	defer pass.Close()
	detail, name, err := s.agentDetail(ctx, pass, Agent, task.LinkOriginator(g.ID), a, s.linkReport)
	if err != nil {
		return LinkDetail{}, err
	}
	boundAgent(&detail)
	d := LinkDetail{AgentDetail: detail, RecordedName: name}
	raw, err := json.Marshal(d)
	if err != nil {
		return LinkDetail{}, translate(err, agentMessages)
	}
	if len(raw) > federation.MaxAgentAnswer {
		return LinkDetail{}, fail(Unavailable, fmt.Sprintf("This session's view is larger than %d KiB, so it is not sent.", federation.MaxAgentAnswer>>10))
	}
	return d, nil
}
