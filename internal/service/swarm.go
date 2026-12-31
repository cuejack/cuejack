package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// ErrNotOneDocument: a body that holds more than one JSON document.
var ErrNotOneDocument = errors.New("request body must hold exactly one JSON object")

// DecodeStrict reads exactly one JSON document of value's form from body:
// no member it does not know, nothing after it. The local API decodes each
// request body with it, and a swarm request's fields decode their values
// with it, so a member's unknown field is refused as the request's is.
func DecodeStrict(body io.Reader, value any) error {
	d := json.NewDecoder(body)
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return err
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return ErrNotOneDocument
	}
	return nil
}

// Given is a request field that keeps whether the request named it: a
// field named as null or with its empty value is refused, so only an
// omitted field takes its default.
type Given[T comparable] struct {
	V   T
	Set bool
}

// Of is a field given as v.
func Of[T comparable](v T) Given[T] { return Given[T]{V: v, Set: true} }

func (g *Given[T]) UnmarshalJSON(b []byte) error {
	var zero T
	if string(b) == "null" {
		return fail(InvalidArgument, "A swarm field is null. Omit a field to take its default.")
	}
	if err := DecodeStrict(bytes.NewReader(b), &g.V); err != nil {
		return err
	}
	if g.V == zero {
		return fail(InvalidArgument, "A swarm field is empty. Omit a field to take its default.")
	}
	g.Set = true
	return nil
}

func (g Given[T]) MarshalJSON() ([]byte, error) { return json.Marshal(g.V) }

func (g Given[T]) IsZero() bool { return !g.Set }

// MemberRequest is one member of a swarm as the caller gives it: its name,
// role and count, and the per-executor fields of a new context. Each field
// keeps whether it was given (Given); only an omitted count is 1.
type MemberRequest struct {
	Name     Given[string] `json:"name,omitzero"`
	Role     Given[string] `json:"role,omitzero"`
	Count    Given[int]    `json:"count,omitzero"`
	Profile  Given[string] `json:"profile,omitzero"`
	Provider Given[string] `json:"provider,omitzero"`
	Model    Given[string] `json:"model,omitzero"`
	Effort   Given[string] `json:"effort,omitzero"`
	Mode     Given[string] `json:"mode,omitzero"`
	Speed    Given[string] `json:"speed,omitzero"`
}

// MemberList is a request's members as given: Set when the request named
// members. Null or an empty list is refused; each member decodes strictly.
type MemberList struct {
	Members []MemberRequest
	Set     bool
}

func (l *MemberList) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return fail(InvalidArgument, "members is null. Give at least one member, or omit members.")
	}
	if err := DecodeStrict(bytes.NewReader(b), &l.Members); err != nil {
		return err
	}
	if len(l.Members) == 0 {
		return fail(InvalidArgument, "members is empty. Give at least one member, or omit members.")
	}
	l.Set = true
	return nil
}

func (l MemberList) MarshalJSON() ([]byte, error) { return json.Marshal(l.Members) }

func (l MemberList) IsZero() bool { return !l.Set }

// SwarmMember is a member on a swarm parent's view. The caller sees the
// roster (name, role, handle, provider, finalizer); the owner also sees
// the member's context, task and state. The owner's rosters of the status
// and the session view add the newest task's reason (the
// kind of the request it waits by, when it waits) and last change, the executor's harness, status and current step, and Wait, why
// the member waits (WaitOwner, WaitCaller or WaitUnknown); there Role is
// the role's first line, cut as a title is.
type SwarmMember struct {
	Name      string `json:"name"`
	Role      string `json:"role,omitempty"`
	Finalizer bool   `json:"finalizer,omitempty"`
	Handle    string `json:"handle"`
	Provider  string `json:"provider,omitempty"`
	Profile   string `json:"profile,omitempty"`
	ContextID string `json:"contextId,omitempty"`
	TaskID    string `json:"taskId,omitempty"`
	State     string `json:"state,omitempty"`
	Reason    string `json:"reason,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
	Harness   string `json:"harness,omitempty"`
	Status    string `json:"status,omitempty"`
	Wait      string `json:"wait,omitempty"`
	Step      string `json:"step,omitempty"`
}

// wireMembers is a parent's roster for role: the owner sees each member's
// context, task and state; an agent the roster only.
func wireMembers(f *task.SwarmFacts, role Role) []SwarmMember {
	if f == nil {
		return nil
	}
	out := make([]SwarmMember, len(f.Members))
	for i, m := range f.Members {
		out[i] = SwarmMember{Name: m.Name, Role: m.Role, Finalizer: m.Finalizer, Handle: m.Handle, Provider: m.Provider, Profile: m.Profile}
		if role == Owner {
			out[i].ContextID, out[i].TaskID, out[i].State = m.ContextID, m.TaskID, m.State
		}
	}
	return out
}

// delegateSwarm answers a delegate with members (swarm.md). The request is
// checked first without any live lookup, so a changed request never
// matches a recorded swarm; an exact repeat of a recorded swarm is
// answered before anything is resolved. A new swarm resolves each member's
// configuration as a new context's (resolveDelegate stage 1) and its one
// workspace, then the ledger records it whole.
func (s *Service) delegateSwarm(ctx context.Context, role Role, in DelegateRequest) (Task, error) {
	if len(in.Members.Members) == 0 {
		return Task{}, fail(InvalidArgument, "members is a list of at least one member. finalizer names one of them.")
	}
	if in.Finalizer.Set && in.Finalizer.V == "" {
		return Task{}, fail(InvalidArgument, "finalizer is empty. Omit it for the first member.")
	}
	var causes []task.Cause
	for _, f := range []string{"profile", "provider", "model", "effort", "mode", "speed", "contextId", "to", "machine", "keepSession", "defaultBase", "routine"} {
		if v, ok := in.given(f); ok {
			causes = append(causes, task.Cause{Field: f, Rule: task.RuleNotWith, Given: v, With: "members"})
		}
	}
	if in.Start != "" && in.Start != task.StartNow {
		causes = append(causes, task.Cause{Field: "start", Rule: task.RuleNotWith, Given: in.Start, With: "members"})
	}
	for _, other := range []string{"worktree false", "workspace"} {
		if !in.gives(other) {
			continue
		}
		for _, f := range []string{"base", "branch", "worktree false"} {
			if v, ok := in.given(f); ok && f != other {
				causes = append(causes, task.Cause{Field: f, Rule: task.RuleNotWith, Given: v, With: other})
			}
		}
	}
	if len(causes) > 0 {
		return Task{}, refused(causes)
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title != "" && !task.CheckTitle(in.Title) {
		return Task{}, badTitle(in.Title)
	}
	var recent time.Duration
	if in.Key == "" {
		in.Key, recent = task.NewKey(), KeylessWindow
	}
	req := task.SwarmIn{Delegate: task.Delegate{Originator: in.Originator, Key: in.Key, Recent: recent, Brief: in.Brief, Title: in.Title,
		Cwd: in.Cwd, ReferenceTaskIDs: in.ReferenceTaskIDs, WorktreeOption: in.Worktree, Base: in.Base, Branch: in.Branch,
		Name: in.Name, Workspace: in.Workspace, Owner: role == Owner}, Finalizer: in.Finalizer.V}
	fs, release, err := s.filesIn(in.Files)
	if err != nil {
		return Task{}, err
	}
	defer release()
	req.Files = fs
	for _, m := range in.Members.Members {
		if m.Count.Set && m.Count.V < 1 {
			return Task{}, fail(InvalidArgument, "count is a whole number of at least 1. Omit it for one member.")
		}
		req.Members = append(req.Members, task.MemberIn{Name: m.Name.V, Role: m.Role.V, Count: m.Count.V, Profile: m.Profile.V, Provider: m.Provider.V,
			Options: task.Options{Model: m.Model.V, Effort: m.Effort.V, Mode: m.Mode.V, Speed: m.Speed.V}})
	}
	// The rest of the request's own rules, the ledger's, before the lookup.
	if err := req.Check(); err != nil {
		return Task{}, translate(err, swarmMessages)
	}
	// A retry finds its swarm first, compared as requested.
	switch out, outcome, err := s.store.ExistingSwarm(ctx, req); {
	case err == nil:
		w := wireTask(out, role)
		w.Deduplicated = outcome == task.DelegateFoundRecent
		w.ReferenceCutsNotRepeated = len(w.ReferenceTaskIDs) > 0
		return w, nil
	case errors.Is(err, task.ErrConflict):
		return Task{}, translate(err, delegateMessages)
	case !errors.Is(err, task.ErrNotFound):
		return Task{}, translate(err, messages{})
	}
	if in.Name != "" && !task.CheckLabel(in.Name) {
		return Task{}, fail(InvalidArgument, "name is the agent's name: one line of at most 80 characters, without control characters.")
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return Task{}, translate(err, messages{})
	}
	o, err := s.callerOrigin(ctx, role, in.Originator)
	if err != nil {
		return Task{}, err
	}
	req.Origin = recorded(o)
	members, err := task.ExpandMembers(req.Members, req.Finalizer)
	if err != nil {
		return Task{}, translate(err, swarmMessages)
	}
	// Each member's configuration as a new context's: provider defaults <
	// profile < the member's options; the mode admitted by the origin.
	root := ""
	for i, m := range members {
		opts := host.Options(m.Options)
		p, err := s.cfg().ResolveLimited(s.plugins, m.Profile, m.Provider, opts, settings.DefaultModes, admitMode(o, true) != nil)
		if err != nil {
			return Task{}, fail(InvalidArgument, "member "+m.Name+": "+err.Error())
		}
		if err := admitMode(o, p.HighPermission(p.Mode)); err != nil {
			return Task{}, err
		}
		config, err := json.Marshal(p)
		if err != nil {
			return Task{}, translate(err, messages{})
		}
		keep := settings.KeepExecutorSessions
		if p.KeepSession != nil {
			keep = *p.KeepSession
		}
		req.Snapshots = append(req.Snapshots, &task.Snapshot{Provider: p.Provider, Config: config, KeepSession: keep})
		if i == 0 {
			root = p.WorktreeRoot
		}
	}
	if st, err := os.Stat(in.Cwd); err != nil || !st.IsDir() {
		return Task{}, notDirectory(in.Cwd)
	}
	// One workspace, only as the request names it: an existing one, or a
	// new worktree for worktree true, base or branch; else none, and every
	// member works in cwd itself.
	var plan *task.WorkspacePlan
	if in.Workspace != "" || (in.Worktree != nil && *in.Worktree) || in.Base != "" || in.Branch != "" {
		if plan, req.Join, err = s.workspacePlan(ctx, role, in, root); err != nil {
			return Task{}, err
		}
		req.Worktree = plan
	}
	req.RosterRepository = worktree.Repository(ctx, in.Cwd)
	var out task.Task
	var outcome task.DelegateOutcome
	stem := ""
	if plan != nil {
		stem = plan.Name
	}
	for try := 0; ; try++ {
		if plan != nil {
			if err := s.freeName(ctx, plan, stem); err != nil {
				return Task{}, err
			}
		}
		out, outcome, err = s.store.DelegateSwarm(ctx, req)
		if !errors.Is(err, task.ErrNameTaken) || try == 3 {
			break
		}
	}
	if err != nil {
		return Task{}, translate(err, swarmDelegateMessages)
	}
	return s.delegateAnswer(ctx, in.Originator, wireTask(out, role), outcome, plan), nil
}

// swarmDelegateMessages are the ledger's refusals of a new swarm.
var swarmDelegateMessages = messages{invalid: swarmMessages.invalid,
	notFound: "A referenceTaskId or the workspace does not name one of this originator's tasks or workspaces.",
	conflict: "the key was already used for a different request, or the workspace can no longer be joined; reuse every field to recover, or choose a new key"}

// swarmMessages: a swarm's own refusals name their causes (task.Invalid,
// refused); invalid is for a field only Cuejack sets.
var swarmMessages = messages{invalid: "The swarm request is not valid."}
