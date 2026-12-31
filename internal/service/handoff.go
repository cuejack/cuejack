package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// HandoffRequest names the session to continue (From: a handle, a name or a
// native session id) and the session that continues it (To: a handle or a
// native session id). Key identifies the request: a repeat with the same key
// and refs returns the recorded answer.
type HandoffRequest struct {
	From string `json:"from"`
	To   string `json:"to"`
	Key  string `json:"key"`
}

// Handoff is a recorded handoff: From (a native session id) retired, and To
// serves its role, with the role's handle and name.
type Handoff struct {
	Harness string `json:"harness"`
	From    string `json:"from"`
	To      string `json:"to"`
	Role    string `json:"role"`
	Handle  string `json:"handle,omitempty"`
	Name    string `json:"name,omitempty"`
	Key     string `json:"key"`
}

// Handoff binds a new session to the role of an older one on the owner's
// word: the binding a verified continuation writes (task.Handoff), so the
// role's tasks, notices, schedules, handle and name follow. Owner only: the
// owner socket is the evidence.
func (s *Service) Handoff(ctx context.Context, role Role, in HandoffRequest) (Handoff, error) {
	if err := require(role, Owner, "handing a session off"); err != nil {
		return Handoff{}, err
	}
	if in.From == "" || in.To == "" || len(in.From) > 256 || len(in.To) > 256 || in.Key == "" || len(in.Key) > 256 {
		return Handoff{}, fail(InvalidArgument, "handoff needs from, to and key, each 1 to 256 bytes")
	}
	request, err := json.Marshal([2]string{in.From, in.To})
	if err != nil {
		return Handoff{}, err
	}
	// An exact repeat is answered from the ledger before any name or handle
	// is resolved: they resolve otherwise after the handoff.
	if out, found, err := s.recordedHandoff(ctx, in, string(request)); err != nil || found {
		return out, err
	}
	if s.afterHandoffKeyMiss != nil {
		s.afterHandoffKeyMiss()
	}
	from, to, err := s.handoffSessions(ctx, in)
	if err != nil {
		// A concurrent exact repeat can commit between the lookup and the
		// resolution, and change what the refs resolve to: its recorded
		// answer is this request's answer.
		if out, found, again := s.recordedHandoff(ctx, in, string(request)); again != nil || found {
			return out, again
		}
		return Handoff{}, err
	}
	got, err := s.store.Handoff(ctx, from, to, in.Key, string(request))
	if err != nil {
		return Handoff{}, handoffError(err, in)
	}
	return s.handoffAnswer(ctx, got, in.Key), nil
}

// recordedHandoff is the answer recorded under the request's key; found is
// false for none.
func (s *Service) recordedHandoff(ctx context.Context, in HandoffRequest, request string) (Handoff, bool, error) {
	got, found, err := s.store.HandoffByKey(ctx, in.Key, request)
	if err != nil {
		return Handoff{}, false, handoffError(err, in)
	}
	if !found {
		return Handoff{}, false, nil
	}
	return s.handoffAnswer(ctx, got, in.Key), true, nil
}

// handoffSessions resolves the request's From and To to session keys of one
// plugin that binds continuations.
func (s *Service) handoffSessions(ctx context.Context, in HandoffRequest) (from, to string, _ error) {
	to, err := s.handoffTo(ctx, in.To)
	if err != nil {
		return "", "", err
	}
	if from, err = s.handoffFrom(ctx, in.From, to); err != nil {
		return "", "", err
	}
	p, _ := s.plugins.For(from)
	if q, _ := s.plugins.For(to); q == nil || p == nil || q.Name() != p.Name() {
		return "", "", fail(InvalidArgument, "Session "+quote(in.To)+" is not a session of the same harness as "+quote(in.From)+". Give a session of that harness.")
	}
	if _, links := p.(harness.Continuations); !links {
		return "", "", fail(InvalidArgument, p.Name()+" sessions cannot be handed off: Cuejack binds only sessions of harnesses that continue conversations. Claim the tasks with the claim tool instead.")
	}
	return from, to, nil
}

// handoffAnswer is a recorded handoff as the owner reads it, with the role's
// handle and its name now.
func (s *Service) handoffAnswer(ctx context.Context, got task.HandoffResult, key string) Handoff {
	out := Handoff{From: harness.SessionNative(got.From), To: harness.SessionNative(got.To), Role: got.Role, Key: key}
	if p, ok := s.plugins.For(got.Role); ok {
		out.Harness = p.Name()
	}
	if a, err := s.store.CurrentAgent(ctx, got.Role); err == nil && a != nil {
		out.Handle, out.Name = a.Handle, a.Name.Name
	}
	return out
}

// handoffTo resolves the continuing session: a handle gives the session
// that serves its role now, else a native session id one registered session.
func (s *Service) handoffTo(ctx context.Context, ref string) (string, error) {
	if key, ok, err := s.handleSession(ctx, ref); ok || err != nil {
		return key, err
	}
	keys, err := s.nativeSessions(ctx, ref)
	if err != nil {
		return "", err
	}
	switch len(keys) {
	case 0:
		return "", fail(NotFound, "No registered session has the handle or session id "+quote(ref)+". Start the new session and let Cuejack load in it, then run the handoff again.")
	case 1:
		return keys[0], nil
	}
	return "", fail(Conflict, "More than one harness has a session with the id "+quote(ref)+": "+strings.Join(keys, ", ")+". Give the handle.")
}

// handoffFrom resolves the session to continue: a handle, a native session
// id, or a name. A name never matches to's own entry, which can already
// carry the same name.
func (s *Service) handoffFrom(ctx context.Context, ref, to string) (string, error) {
	if key, ok, err := s.handleSession(ctx, ref); ok || err != nil {
		return key, err
	}
	keys, err := s.nativeSessions(ctx, ref)
	if err != nil {
		return "", err
	}
	if len(keys) == 1 {
		return keys[0], nil
	}
	if len(keys) > 1 {
		return "", fail(Conflict, "More than one harness has a session with the id "+quote(ref)+": "+strings.Join(keys, ", ")+". Give the handle.")
	}
	handles, err := s.store.SessionsNamed(ctx, ref, to, handoffNames)
	if err != nil {
		return "", translate(err, agentMessages)
	}
	switch len(handles) {
	case 0:
		return "", fail(NotFound, "No session has the handle, name or session id "+quote(ref)+". Use cuejack agent list to find its handle.")
	case 1:
		key, _, err := s.handleSession(ctx, handles[0])
		return key, err
	}
	return "", fail(Conflict, "More than one session has the name "+quote(ref)+". Give one of these handles: "+strings.Join(handles, ", ")+".")
}

// handoffNames bounds the sessions a name conflict lists.
const handoffNames = 10

// handleSession resolves a roster handle to the session key that serves its
// role now; ok is false when no entry has the handle.
func (s *Service) handleSession(ctx context.Context, handle string) (string, bool, error) {
	a, err := s.store.AgentByHandle(ctx, handle)
	switch {
	case errors.Is(err, task.ErrNotFound):
		return "", false, nil
	case err != nil:
		return "", false, translate(err, agentMessages)
	case a.Kind != task.KindSession || a.Originator == "":
		return "", false, fail(InvalidArgument, "Agent "+quote(handle)+" is not a harness session. Give the handle of a session.")
	}
	bound, err := s.store.BoundSession(ctx, a.Originator)
	if err != nil {
		return "", false, translate(err, agentMessages)
	}
	if bound == "" {
		bound = a.Originator
	}
	return bound, true, nil
}

// nativeSessions are the session keys of the attached plugins that the
// ledger knows for a native session id, sorted.
func (s *Service) nativeSessions(ctx context.Context, native string) ([]string, error) {
	var keys []string
	for _, name := range s.plugins.Names() {
		key := name + ":" + native
		known, err := s.store.HasRecord(ctx, key)
		if err != nil {
			return nil, translate(err, agentMessages)
		}
		if known {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys, nil
}

// handoffError is a refused handoff in words, with the step that works next.
func handoffError(err error, in HandoffRequest) error {
	var r *task.HandoffRefused
	if !errors.As(err, &r) {
		return translate(err, messages{invalid: "handoff needs two different sessions"})
	}
	switch r.Reason {
	case task.HandoffRetired:
		return fail(Conflict, "Session "+quote(in.From)+" already continued in session "+harness.SessionNative(r.Other)+". Hand off from that session instead.")
	case task.HandoffBound:
		return fail(Conflict, "Session "+quote(in.To)+" already serves another session's work ("+r.Other+"). Start a new session for the handoff.")
	case task.HandoffOwnRecords:
		return fail(Conflict, "Session "+quote(in.To)+" already has its own work or messages in Cuejack. Cuejack does not merge two sessions' work. Start a new session for the handoff, or claim the tasks with the claim tool.")
	case task.HandoffUnregistered:
		return fail(NotFound, "Session "+quote(harness.SessionNative(r.Other))+" is not registered with Cuejack. Start it and let Cuejack load in it, then run the handoff again.")
	case task.HandoffEnded:
		return fail(Conflict, "Session "+quote(in.To)+" has ended. Resume it, or start a new session, and run the handoff from there.")
	case task.HandoffSameLoad:
		return fail(Conflict, "Session "+quote(in.To)+" runs in the same harness process as "+quote(in.From)+" (for example after /clear). Start the new session in its own process, then run the handoff from it.")
	case task.HandoffBusy:
		return fail(Conflict, "Session "+quote(in.From)+" has task "+r.Other+" from another agent, and the task has not ended. Let it finish, cancel it, or resolve it, then run the handoff again.")
	case task.HandoffKeyReused:
		return fail(Conflict, "Key "+quote(in.Key)+" was used for another handoff. Give a new key.")
	}
	return translate(err, messages{})
}
