package codex

import (
	"encoding/json"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// Codex gives no record that a session will be woken: a background
// terminal's exit starts no turn, and child agents report without one. It does report the
// running and idle edges of turns it starts itself (goal continuation):
// codex-acp forwards app-server `thread/status/changed` as a
// session_info_update with `_meta.codex.threadStatus`
// (CodexEventHandler.ts). Those are cycle edges only, never wakes.

// SessionMeta is nil: codex-acp takes no session options in `_meta`; the
// leave-out list goes in the wrapper (LaunchEnv).
func (Plugin) SessionMeta(harness.Launch, *harness.BridgeEnv) json.RawMessage { return nil }

func (Plugin) WakeReader() harness.WakeReader { return &statusReader{} }

// AnnouncesSelfStarts is false: a goal continuation comes with no wake first,
// so a Codex session never sleeps.
func (Plugin) AnnouncesSelfStarts() bool { return false }

// ComesBackAfterBackground is no: a background terminal that ends after the
// turn starts no turn. The declaration changes nothing: codex-acp's v1 stream
// can drop an unfinished item without a final status, so its open tool calls
// are no evidence; the backstop waits for ACP v2.
func (Plugin) ComesBackAfterBackground() (bool, string) {
	return false, "background-list probe run 3 (codex-acp 2.10.0): " +
		"no frame for 90 s after the command ended"
}

type statusReader struct{ last harness.Wakes }

func (r *statusReader) Wakes() harness.Wakes { return r.last }

func (r *statusReader) Notify(method string, params json.RawMessage, now time.Time) bool {
	if method != "session/update" {
		return false
	}
	var p struct {
		Update struct {
			SessionUpdate string `json:"sessionUpdate"`
			Meta          struct {
				Codex struct {
					ThreadStatus struct {
						Type string `json:"type"`
					} `json:"threadStatus"`
				} `json:"codex"`
			} `json:"_meta"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &p) != nil || p.Update.SessionUpdate != "session_info_update" {
		return false
	}
	// ThreadStatus (app-server v2): notLoaded, idle, systemError or active
	// with flags. Only active and idle are edges; a flag change is none.
	edge := ""
	switch p.Update.Meta.Codex.ThreadStatus.Type {
	case "active":
		edge = harness.CycleRunning
	case "idle":
		edge = harness.CycleIdle
	}
	if edge == "" || edge == r.last.Cycle {
		return false
	}
	r.last = harness.Wakes{Cycle: edge, CycleAt: now.UTC()}
	return true
}
