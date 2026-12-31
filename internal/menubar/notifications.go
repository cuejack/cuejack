package menubar

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/service"
)

// Notification is one OS notification. Category names its actions:
// PairedCategory offers RevokeAction; "" offers none.
type Notification struct{ ID, Title, Body, Category string }

const (
	// PairedCategory is a paired device's notification; its ID is
	// "paired:<device id>".
	PairedCategory = "paired"
	// RevokeAction is its "Revoke…" action.
	RevokeAction = "revoke"
)

// NotificationAction is the page action that a notification action asks
// for: Revoke… on a paired device's notification is device-revoke of that
// device, which the controller still confirms with the owner. ok is false
// for any other action or notification.
func NotificationAction(notificationID, actionID string) (raw []byte, ok bool) {
	id, found := strings.CutPrefix(notificationID, "paired:")
	if actionID != RevokeAction || !found {
		return nil, false
	}
	raw, err := json.Marshal(Action{Action: "device-revoke", ID: id})
	if err != nil {
		return nil, false
	}
	if _, err := DecodeAction(raw); err != nil {
		return nil, false
	}
	return raw, true
}

// Policy is process-local deduplication, never a second persistent store.
// Observing an item in the open popover counts as seeing it.
type Policy struct {
	baselined bool
	seen      map[string]bool
	online    bool
	outage    int
}

func (p *Policy) Observe(s service.Status, online, open bool, tasks []service.Task, live map[string]bool) []Notification {
	if p.seen == nil {
		p.seen = map[string]bool{}
	}
	var items []Notification
	items = append(items, p.Connection(online, open)...)
	if online {
		// The owner's needs are the shared selection (attention.Needs),
		// the one the phone's pushes use.
		needs := attention.Needs(s)
		for _, n := range needs {
			switch n.Kind {
			case attention.Approval:
				items = append(items, Notification{"approval:" + n.ID, "Your call · approval", n.Approval.Summary, ""})
			case attention.Question:
				items = append(items, Notification{"question:" + n.ID, "Your call · question", n.Question.Summary, ""})
			case attention.Resolve:
				if !n.Alerts() {
					continue
				}
				items = append(items, Notification{"resolve:" + n.ID, "Your call · resolve", n.Task.Title, ""})
			}
		}
		// A pairing is told once, so a leaked code is noticed; the popover's
		// card has Revoke.
		for _, d := range s.Devices {
			items = append(items, Notification{"paired:" + d.ID, d.Name + " is paired", "If this was not you, choose Revoke…", PairedCategory})
		}
		// A relay key waits for the owner's confirmation.
		for _, k := range s.RelayKeys {
			items = append(items, Notification{"relay-key:" + k.ID, "Device " + k.Name + " asks to use the relay", "Key " + k.Fingerprint + ". Confirm it in the menu bar only if this is your device.", ""})
		}
		// A connection request waits for the owner.
		for _, n := range needs {
			if k := n.Connection; n.Kind == attention.Connection {
				items = append(items, Notification{"connection:" + k.Code, k.Client + " wants to use Cuejack", "Code " + k.Code + ". Approve it in the menu bar only if you started this connection.", ""})
			}
		}
		for _, t := range tasks {
			if t.State == "failed" {
				items = append(items, Notification{"failed:" + t.ID, "A task failed", service.Title(t.Brief), ""})
			}
			// A missing liveness observation is unknown, never proof of absence.
			if alive, known := live[t.Originator]; known && !alive && t.State == "completed" && t.Report != nil && t.Report.AcceptedAt == "" {
				items = append(items, Notification{"waiting:" + t.ID, "A result is waiting", service.Title(t.Brief) + " finished, but the session that delegated it has ended.", ""})
			}
		}
		for _, u := range s.Usage {
			if !u.Supported || u.Stale || u.Error != "" {
				continue
			}
			for _, w := range u.Windows {
				// Without a reset identity there is no verified notification window.
				if w.Reset || w.ResetsAt == "" {
					continue
				}
				for _, threshold := range []int{90, 100} {
					if w.UsedPercent >= threshold {
						id := fmt.Sprintf("usage:%s:%s:%s:%s:%d", u.Provider, u.Account, w.ID, w.ResetsAt, threshold)
						items = append(items, Notification{id, fmt.Sprintf("%s %s at %d%%", u.Provider, w.Title(), threshold), "Resets " + w.ResetsAt + ". You hear again only at 100%.", ""})
					}
				}
			}
		}
	}
	baseline := online && !p.baselined
	if online {
		p.baselined = true
	}
	var fresh []Notification
	for _, n := range items {
		if !p.seen[n.ID] {
			p.seen[n.ID] = true
			if !open && !baseline {
				fresh = append(fresh, n)
			}
		}
	}
	// One OS notification per poll; stable item keys deduplicate each cause.
	// A merged one offers no action: it names more than one cause.
	if len(fresh) > 1 {
		bodies := make([]string, len(fresh))
		for i, n := range fresh {
			bodies[i] = n.Title + ": " + n.Body
		}
		return []Notification{{fresh[0].ID, "Cuejack · your attention", strings.Join(bodies, "\n"), ""}}
	}
	return fresh
}

// Connection tracks health independently of snapshot success. A failed
// status/usage/roster read must not turn an empty snapshot into the baseline.
func (p *Policy) Connection(online, open bool) []Notification {
	wasOnline := p.online
	p.online = online
	if !online && wasOnline {
		p.outage++
		if !open {
			return []Notification{{fmt.Sprintf("daemon:%d", p.outage), "The daemon stopped", "Open Cuejack to start the background service.", ""}}
		}
	}
	return nil
}
