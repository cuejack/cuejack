package menubar

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// quietHome is the Lobby at rest: on this Mac live
// sessions, one silent for three hours, two silent with work or messages,
// four silent for a day and one stopped; two silent for a day on a paired
// Mac. One more is in a project.
func quietHome(now time.Time) service.Status {
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }
	place := func(path string, lobby bool, agents ...service.StatusAgent) service.StatusRepository {
		return service.StatusRepository{Workspaces: []service.StatusWorkspace{{Kind: service.WorkspaceLocal, Lobby: lobby, Path: path, Agents: agents}}}
	}
	session := func(handle, name, harness, status string, seen time.Duration) service.StatusAgent {
		a := service.StatusAgent{Handle: handle, RecordedName: task.RecordedName{Name: name, Source: "user"}, Kind: "session", Harness: harness, Status: status, LastSeen: at(seen), LastActive: at(seen)}
		if status == task.StatusUnverifiable {
			a.Why, a.DaySilent = "It has not polled for a while. It may still run.", seen > 24*time.Hour
		}
		return a
	}
	holds, waits := session("s_holds", "Release notes", "claude", task.StatusUnverifiable, 30*time.Hour), session("s_waits", "Photo import", "codex", task.StatusUnverifiable, 5*time.Hour)
	holds.OpenTasks, waits.WaitingMessages = 2, 1
	project := place("/Users/owner/cuejack", false, session("s_lead", "cuejack-orchestrator", "claude", "idle", 0), session("s_old", "Old spike", "codex", task.StatusUnverifiable, 60*time.Hour))
	project.Repository, project.Kind = "/Users/owner/cuejack/.git", service.RepositoryGit
	project.Workspaces[0].InMain, project.Workspaces[0].Branch = ".", "main"
	st := service.Status{Complete: true, Repositories: []service.StatusRepository{project,
		place("/Users/owner/notes", true, session("s_notes", "Reading notes", "claude", "idle", 2*time.Minute)),
		place("/Users/owner/chat", true, holds, waits, session("s_atlas", "Atlas", "codex", task.StatusUnverifiable, 3*time.Hour),
			session("s_regor", "Regor", "claude", task.StatusUnverifiable, 50*time.Hour), session("s_nash", "Nashira", "claude", task.StatusUnverifiable, 74*time.Hour),
			session("s_tabit", "Tabit", "claude", task.StatusUnverifiable, 51*time.Hour), session("s_dzib", "Dziban", "codex", task.StatusUnverifiable, 98*time.Hour),
			session("s_mizar", "Mizar", "claude", task.StatusStopped, 4*time.Hour)),
	}}
	far := service.Status{Complete: true, Repositories: []service.StatusRepository{place("/Users/owner/trip", true, session("s_trip", "Trip plan", "claude", "idle", 40*time.Minute),
		session("s_sadr", "Sadr", "claude", task.StatusUnverifiable, 49*time.Hour), session("s_menk", "Menkar", "codex", task.StatusUnverifiable, 76*time.Hour))}}
	st.Machines = []service.MachineView{{Name: "mbp", MachineID: "m_mbp", Reachable: true, View: &far}}
	return st
}

// Both screens read the same facts of the Lobby: which rows fold, and what a
// silent one says. With CUEJACK_HOME_FIXTURE it writes them for
// quiet-render.cjs and for the phone's shots.
func TestQuietLobby(t *testing.T) {
	now := time.Now()
	st := quietHome(now)
	m := shapeAt(plugins, st, now)
	m.Online, m.StatusRead = true, true
	m.Settings.MachineNames = map[string]string{"mch_self": "Mac mini", "m_mbp": "MacBook Pro"}
	shapeMachines(plugins, &m, "mch_self", now)
	folded := func(p *ownerview.Presentation) (day, stopped, signs int) {
		for _, r := range p.Repositories {
			for _, w := range r.Workspaces {
				for _, a := range w.Agents {
					switch u := a.Unheard; {
					case a.Folded && u != nil && u.Day:
						day++
					case a.Folded:
						stopped++
					case u != nil && u.Sign:
						signs++
					}
				}
			}
		}
		return
	}
	if d, s, n := folded(&m.Presentation); d != 5 || s != 1 || n != 2 {
		t.Fatal("this Mac", d, s, n)
	}
	if d, s, n := folded(m.Machines[0].Tree); d != 2 || s != 0 || n != 0 {
		t.Fatal("the paired Mac", d, s, n)
	}
	dir := testenv.FixtureOption(t, "CUEJACK_HOME_FIXTURE")
	if dir == "" {
		return
	}
	// The models after a hide of ids: the rows are marked, and work came for one.
	hidden := func(work string, ids ...string) Model {
		st := quietHome(now)
		for i, r := range st.Repositories {
			for j, a := range r.Workspaces[0].Agents {
				row := &st.Repositories[i].Workspaces[0].Agents[j]
				if row.Hidden = slices.Contains(ids, a.Handle); a.Handle == work {
					row.OpenTasks = 1
				}
			}
		}
		h := m
		h.Presentation = shapeAt(plugins, st, now).Presentation
		return h
	}
	day := []string{"s_regor", "s_tabit", "s_nash", "s_dzib"}
	scenes := map[string]Model{"hidden": hidden("", day...), "back": hidden("s_tabit", day...), "one": hidden("", "s_tabit"), "project": hidden("", "s_old")}
	view := func(p *ownerview.Presentation) map[string]any {
		return map[string]any{"epoch": "e", "revision": "r", "generatedAt": now.UTC().Format(time.RFC3339), "device": "Synthetic phone", "deviceId": "dev",
			"agentCount": p.AgentCount, "attention": st.Attention, "approvals": []any{}, "needs": []any{}, "questions": []any{}, "devices": []any{}, "notCovered": []any{},
			"repositories": p.Repositories, "other": p.Other, "connected": p.Connected, "connectedHidden": 0, "tables": []any{}, "connections": []any{}, "complete": true}
	}
	for name, v := range map[string]any{"quiet.json": map[string]any{"now": now.UTC().Format(time.RFC3339Nano), "model": m, "scenes": scenes},
		"ios-quiet.json": map[string]any{"machines": []map[string]any{{"name": "Mac mini", "view": view(&m.Presentation)}, {"name": "MacBook Pro", "view": view(m.Machines[0].Tree)}}}} {
		b, err := json.Marshal(v)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, name), b, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}
