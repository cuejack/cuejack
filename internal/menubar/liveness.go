package menubar

import "github.com/cuejack/cuejack/internal/service"

type evidence struct{ live, gone, unknown bool }
type livenessEvidence map[string]evidence

func (m livenessEvidence) add(key string, live, known bool) {
	if key == "" {
		return
	}
	e := m[key]
	if !known {
		e.unknown = true
	} else if live {
		e.live = true
	} else {
		e.gone = true
	}
	m[key] = e
}
func (m livenessEvidence) agents(agents []service.AgentView) {
	for _, a := range agents {
		var key string
		if a.Kind == "joined" && a.Handle != "" {
			key = "joined:" + a.Handle
		} else if a.Kind != "executor" && a.Originator != "" {
			// A session's evidence is keyed by its role, as tasks and
			// delivery records name it.
			key = a.Originator
		} else {
			continue
		}
		switch a.Status {
		case "working", "idle", "waiting-on-user":
			m.add(key, true, true)
		case "gone":
			m.add(key, false, true)
		default:
			m.add(key, false, false)
		}
	}
}
func (m livenessEvidence) known() map[string]bool {
	out := map[string]bool{}
	for key, e := range m {
		if e.live {
			out[key] = true
		} else if e.gone && !e.unknown {
			out[key] = false
		}
	}
	return out
}
