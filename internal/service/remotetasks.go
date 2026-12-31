package service

import (
	"context"
	"errors"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// Peer tasks across machines: delegate(to) to a session of a paired machine is
// a forward of kind delegate with to instead of a profile. Delivery, report and
// decline happen on B under the peer rules; their notices come back in the link
// stream.

// peerDigest identifies a delegate(to) to a session of machine machineID
// as the caller wrote it: to as written, never as it resolved, and its
// files (name, sha256, size, in order).
func peerDigest(machineID string, in DelegateRequest, fs []task.File) string {
	return digestOf(struct {
		Machine, To, Brief, Title string
		Files                     []task.FileKey `json:",omitempty"`
	}{machineID, in.To, in.Brief, in.Title, task.Keys(fs)})
}

// peerForward finds the forward of an earlier identical delegate(to) before to
// resolves. ok is false when there is none.
func (s *Service) peerForward(ctx context.Context, in DelegateRequest, key string, fs []task.File) (_ task.Forward, ok bool, _ error) {
	if key != "" {
		f, err := s.store.KeyedForward(ctx, in.Originator, key)
		switch {
		case errors.Is(err, task.ErrNotFound):
			return task.Forward{}, false, nil
		case err != nil:
			return task.Forward{}, false, translate(err, delegateMessages)
		case f.Digest != peerDigest(f.MachineID, in, fs):
			return task.Forward{}, false, fail(Conflict, "The key was used for another request. Give the same arguments to read it, or use a new key.")
		}
		return f, true, nil
	}
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return task.Forward{}, false, translate(err, machineMessages)
	}
	for _, m := range machines {
		if m.State != "active" {
			continue
		}
		f, err := s.store.FindForward(ctx, in.Originator, "", peerDigest(m.MachineID, in, fs), KeylessWindow)
		if err == nil {
			return f, true, nil
		}
		if !errors.Is(err, task.ErrNotFound) {
			return task.Forward{}, false, translate(err, delegateMessages)
		}
	}
	return task.Forward{}, false, nil
}

// delegatePeerRemote gives a task to session r of another machine; the caller
// must be a roster entry, since the other machine names it as the delegating
// agent.
func (s *Service) delegatePeerRemote(ctx context.Context, in DelegateRequest, key string, fs []task.File, r remoteSession) (Task, error) {
	if err := remotePeerArgs(in, r.machine); err != nil {
		return Task{}, err
	}
	sender, err := s.sender(ctx, in.Originator)
	if err != nil {
		return Task{}, err
	}
	m, err := s.mayRead(ctx, r, "")
	if err != nil {
		return Task{}, err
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
	// The files first, within the call's bound: the request goes only once
	// that machine holds them all (federation-files.md).
	refs := fileRefs(fs)
	if err := s.pushWithin(ctx, client, h, refs); err != nil {
		return Task{}, pushNote(m.Name, err)
	}
	f, existed, err := s.store.CreateForward(ctx, m.PairingID, in.Originator, key, task.ReceiptDelegate, peerDigest(m.MachineID, in, fs), KeylessWindow)
	switch {
	case errors.Is(err, task.ErrQuarantine):
		return Task{}, sendsNothing
	case errors.Is(err, task.ErrNotActive):
		return Task{}, fail(Unavailable, "Machine "+m.Name+" is not paired now. Nothing was sent.")
	case err != nil:
		return Task{}, translate(err, delegateMessages)
	case existed:
		return s.delegateOutcome(ctx, f, callPeer, true, nil)
	}
	rc, err := client.Delegate(ctx, h.RuntimeID, f.Epoch, federation.Delegate{Key: f.ID, To: r.handle, From: sender.Handle,
		FromName: clipBytes(sender.Name.Name, 512), Brief: in.Brief, Title: in.Title, Files: refs})
	// The outcome is recorded whatever ended the send.
	ctx, done := outcomeContext(ctx)
	defer done()
	refusal, err := s.recordOutcome(ctx, m, f, rc, err, false)
	if err != nil {
		return Task{}, err
	}
	return s.delegateOutcome(ctx, f, callPeer, false, refusal)
}

// remotePeerArgs refuses what a peer task to another machine's session
// does not take, on a new request and on a repeat that found its forward
// alike: contextId and referenceTaskIds do not cross machines.
func remotePeerArgs(in DelegateRequest, machine string) error {
	if in.ContextID != "" || len(in.ReferenceTaskIDs) > 0 {
		return fail(InvalidArgument, "The agent is on machine "+machine+
			": give only to, brief and title. contextId and referenceTaskIds do not cross machines. Nothing was sent.")
	}
	return nil
}

// linkPeerDelegate is the delegate route with to: a peer task from a session of
// the paired machine to one of this machine's sessions; no project root is
// needed, since no directory is involved.
func (s *Service) linkPeerDelegate(ctx context.Context, g MachineGrant, epoch string, in federation.Delegate) (federation.Receipt, error) {
	switch {
	case !remoteHandle(in.To) || !remoteHandle(in.From) || len(in.FromName) > 512:
		return federation.Receipt{}, fail(InvalidArgument, "Give to and from, one handle each, and a name of at most 512 bytes.")
	case in.Profile != "" || in.Provider != "" || in.Model != "" || in.Effort != "" || in.Mode != "" || in.Speed != "" || in.Cwd != "" ||
		in.Name != "" || in.Worktree != nil || in.Base != "":
		return federation.Receipt{}, fail(InvalidArgument, "A task for a peer takes only to, brief and title.")
	case in.Title != "" && !task.CheckTitle(in.Title):
		return federation.Receipt{}, badTitle(in.Title)
	case !task.CheckBody(in.Brief):
		return federation.Receipt{}, fail(InvalidArgument, "A peer task's brief is 1 byte to 16 KiB of UTF-8 without control characters.")
	}
	return s.linkRequest(ctx, g, epoch, task.ReceiptDelegate, in.Key, in, func(rin *task.ReceiptIn) (string, error) {
		// What this machine decides now comes after the receipt gate: a
		// repeat of a committed delegate answers it whatever changed since.
		if !g.Scopes.View {
			return "", fail(PermissionDenied, "This machine did not grant view, so its sessions take no tasks from yours.")
		}
		name, err := s.linkName(ctx, g)
		if err != nil {
			return "", err
		}
		fs, release, err := s.linkFiles(ctx, in.Files)
		if err != nil {
			return "", err
		}
		defer release()
		t, _, err := s.store.Delegate(ctx, task.Delegate{Originator: task.LinkOriginator(g.ID), Key: in.Key, To: in.To, Assignee: in.To,
			Brief: in.Brief, Title: in.Title, From: in.From + "@" + name, FromName: oneLine(clean(in.FromName, 512)), Receipt: rin, Files: fs})
		if errors.Is(err, task.ErrNotFound) {
			return "", fail(NotFound, "This machine has no session "+quote(in.To)+".")
		}
		if err != nil {
			return "", peerError(err, task.Agent{Handle: in.To})
		}
		return t.ID, nil
	})
}
