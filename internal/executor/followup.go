package executor

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// FollowUpHold is what the host answered for a followUp: Held for the
// running turn, else Reason says why not.
type FollowUpHold struct {
	Held   bool
	Reason string
}

// Holder hands a followUp to the host of its task's running turn when the
// service admits it. It only talks to the host link.
type Holder struct {
	store *task.Store
	root  string
}

func NewHolder(store *task.Store, root string) *Holder { return &Holder{store: store, root: root} }

// HoldFollowUp hands message id to its host and waits for the answer
// until ctx ends. ok is false when the message is not a followUp to a
// running turn; an error means the answer is unknown.
func (h *Holder) HoldFollowUp(ctx context.Context, id string) (out FollowUpHold, ok bool, err error) {
	fu, ok, err := h.store.FollowUpToHold(ctx, id)
	if err != nil || !ok {
		return out, ok, err
	}
	dir, err := host.Dir(h.root, fu.Session)
	if err != nil {
		return out, true, err
	}
	link, err := host.DialContext(ctx, filepath.Join(dir, host.SocketFile))
	if err != nil {
		return out, true, err
	}
	defer link.Close()
	if fu.Files, err = h.store.HandOver(ctx, fu.Files); err != nil {
		return out, true, err
	}
	out, err = holdFollowUp(fu, func(method string, params, result any) error { return link.Call(ctx, method, params, result) })
	return out, true, err
}

// holdFollowUp asks the host to hold fu for its attempt's running turn. A
// stale incarnation means another host runs the session now: it does not
// hold it. Any other refusal is an error.
func holdFollowUp(fu task.FollowUpControl, call func(method string, params, result any) error) (FollowUpHold, error) {
	var v host.FollowUpView
	p := host.FollowUpParams{Control: host.Control{Incarnation: fu.Incarnation, TaskID: fu.TaskID, AttemptID: fu.Attempt},
		MessageID: fu.Message.ID, Text: followUpText(fu)}
	err := call(host.MethodFollowUp, p, &v)
	if rpcCode(err) == host.CodeStale {
		return FollowUpHold{Reason: "the executor's host was replaced"}, nil
	}
	if err != nil {
		return FollowUpHold{}, err
	}
	return FollowUpHold{Held: v.Held, Reason: v.Reason}, nil
}

// handOverFollowUps checks the files of the followUps that this step hands to
// the host (task.HandOver). A step runs at each change of a running turn, and
// a followUp the host holds is checked no more: its text is there.
func (d *driver) handOverFollowUps(ctx context.Context, s task.Session, fus []task.FollowUpControl) error {
	d.mu.Lock()
	held := d.followUps[s.ID]
	d.mu.Unlock()
	for i := range fus {
		if held[followUpKey(fus[i])] {
			continue
		}
		var err error
		if fus[i].Files, err = d.store.HandOver(ctx, fus[i].Files); err != nil {
			return err
		}
	}
	return nil
}

// followUpKey names a followUp at one host.
func followUpKey(fu task.FollowUpControl) string { return fu.Incarnation + " " + fu.Message.ID }

// followUpText is a held followUp as a refused report shows it: the
// message fenced and labelled, and the attempt to report again with.
func followUpText(fu task.FollowUpControl) string {
	return fmt.Sprintf("Cuejack message %s for task %s.\n%s%s%s\nIt is part of attempt %s. When the task is done, call task_done with that attemptId.",
		fu.Message.ID, fu.TaskID, fenced("Message "+from(fu.Message), fu.Message.Text), threadLine(fu.Message), fileLines(fu.Files), fu.Attempt)
}
