package menubar

import (
	"context"
	"encoding/json"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
)

// MacPresentation is one Mac in Settings › Macs and phones: its display name and one
// sync line. Ref is the pairing id ("" for this Mac); Tone is "ok" (synced),
// "wait" (a restore holds sync), "warn" (a failure) or "" (muted). A synced
// pairing has Age, its sync age, and SyncedAt, which orders the ages for the
// All my Macs caption.
type MacPresentation struct {
	Name     string `json:"name"`
	Ref      string `json:"ref,omitempty"`
	This     bool   `json:"this,omitempty"`
	Line     string `json:"line,omitempty"`
	Tone     string `json:"tone,omitempty"`
	Age      string `json:"age,omitempty"`
	SyncedAt string `json:"syncedAt,omitempty"`
}

// SyncConflict is one setting that sync changed: this Mac's value Mine, the
// New one From the Mac whose edit won, When.
type SyncConflict struct {
	Key     string `json:"key"`
	Setting string `json:"setting"`
	Mine    string `json:"mine"`
	New     string `json:"new"`
	From    string `json:"from"`
	When    string `json:"when"`
}

// presentMacs is Settings › Macs and phones from the machine list: this Mac, then
// each active pairing, or nothing without one.
func presentMacs(list service.MachineList, now time.Time) []MacPresentation {
	var peers []MacPresentation
	synced := false
	for _, p := range list.Paired {
		if p.State != "active" || p.OwnerSync == nil {
			continue
		}
		name := p.DisplayName
		if name == "" {
			name = p.Name
		}
		mac := syncLine(*p.OwnerSync, now)
		mac.Name, mac.Ref = name, p.PairingID
		synced = synced || p.OwnerSync.Synced
		peers = append(peers, mac)
	}
	if len(peers) == 0 {
		return nil
	}
	here := MacPresentation{Name: list.Identity.DisplayName, This: true}
	if synced {
		here.Line = "Synced"
	}
	return append([]MacPresentation{here}, peers...)
}

// syncLine is a paired Mac's sync state in plain words.
func syncLine(s service.OwnerSync, now time.Time) MacPresentation {
	last := func(prefix string) string {
		if when := ownerview.WhenLabel(s.SyncedAt, now); when != "" {
			return prefix + " · last synced " + when
		}
		return prefix
	}
	switch {
	case s.Synced:
		when := ownerview.WhenLabel(s.SyncedAt, now)
		return MacPresentation{Line: "Synced · " + when, Tone: "ok", Age: when, SyncedAt: s.SyncedAt}
	case s.Reason == service.OwnerUnreachable:
		return MacPresentation{Line: last("Offline")}
	case s.Reason == service.OwnerQuarantine:
		return MacPresentation{Line: "Not synced · this Mac was restored", Tone: "wait"}
	case s.Reason == service.OwnerPeerRestored:
		return MacPresentation{Line: last("Not synced · that Mac was restored"), Tone: "wait"}
	case s.Reason == service.OwnerNotRead:
		return MacPresentation{Line: last("Checking")}
	case s.Reason == service.OwnerTooLarge:
		return MacPresentation{Line: last("Not synced · its settings are too large"), Tone: "warn"}
	case s.Reason == service.OwnerCannotApply:
		return MacPresentation{Line: last("Not synced · its settings cannot be applied here"), Tone: "warn"}
	}
	return MacPresentation{Line: s.Text}
}

// presentConflicts is the machine list's conflict record as My Macs
// shows it: a value that is not set reads "not set".
func presentConflicts(list service.MachineList, now time.Time) []SyncConflict {
	var out []SyncConflict
	for _, c := range list.OwnerConflicts {
		out = append(out, SyncConflict{Key: c.Key, Setting: c.Setting, Mine: syncValue(c.Mine), New: syncValue(c.Theirs), From: c.From, When: ownerview.WhenLabel(c.At, now)})
	}
	return out
}

func syncValue(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "not set"
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

// resolveConflict runs Use mine or dismiss on a setting that sync
// changed through the owner socket.
func (c *Controller) resolveConflict(ctx context.Context, a Action) error {
	_, err := c.Client.ResolveOwnerConflict(ctx, service.OwnerConflictRequest{Key: a.Key, UseMine: a.Action == "sync-use-mine"})
	return err
}

// rename sets or clears a Mac's display name through the owner socket, which
// checks it as for cuejack machine display-name: ref is a pairing id, "" this
// Mac; an empty name clears it.
func (c *Controller) rename(ctx context.Context, ref, name string) error {
	_, err := c.Client.SetMachineName(ctx, service.MachineNameRequest{Machine: ref, Name: name})
	return err
}
