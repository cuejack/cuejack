package ownerview

import (
	"cmp"
	"fmt"
	"time"
	"unicode"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
)

// TablePresentation is one table in the Tables section under Workspaces.
type TablePresentation struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Host marks a table this Mac hosts: Invite and Close; a player's
	// table offers Leave.
	Host     bool          `json:"host,omitempty"`
	People   []TablePerson `json:"people"`
	Agents   int           `json:"agents"`
	Working  int           `json:"working"`
	HostName string        `json:"hostName"`
	Offline  bool          `json:"offline,omitempty"`
	Left     string        `json:"left,omitempty"`
	Hot      bool          `json:"hot,omitempty"`
	// Newest is the newest table message, "from → to: text".
	Newest string `json:"newest,omitempty"`
	// Seatable are this Mac's live sessions not seated here yet.
	Seatable []TableSeat `json:"seatable"`
}

// TablePerson is one person's avatar: an initial, dimmed while away.
type TablePerson struct {
	Initial   string `json:"initial"`
	Name      string `json:"name"`
	Connected bool   `json:"connected,omitempty"`
}

// TableSeat is a session the owner can seat.
type TableSeat struct {
	Handle string `json:"handle"`
	Label  string `json:"label"`
}

// shortLeft is the time left under which a table's end shows hot.
const shortLeft = 2 * time.Hour

// presentTables shapes the status's tables; repos are this Mac's shaped
// workspaces, for the sessions it can seat.
func presentTables(st *service.StatusTables, repos []RepositoryPresentation, now time.Time) []TablePresentation {
	out := []TablePresentation{}
	if st == nil {
		return out
	}
	var sessions []TableSeat
	for _, r := range repos {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				if a.Kind == "session" && liveStatus(a.Status) {
					sessions = append(sessions, TableSeat{Handle: a.Handle, Label: a.Label})
				}
			}
		}
	}
	for _, t := range st.Tables {
		p := TablePresentation{ID: t.ID, Name: t.Name, Host: t.Role == "host", Seatable: []TableSeat{}}
		for _, who := range append([]table.Person{t.Host}, t.Players...) {
			p.People = append(p.People, TablePerson{Initial: Initial(who.Name), Name: who.Name, Connected: who.Connected || who.You})
		}
		seated, working := map[string]bool{}, 0
		for _, s := range t.Seats {
			if s.You {
				seated[s.Handle] = true
			}
			if s.Presence == table.PresenceWorking {
				working++
			}
		}
		for _, s := range sessions {
			if !seated[s.Handle] {
				p.Seatable = append(p.Seatable, s)
			}
		}
		p.Agents, p.Working, p.HostName = len(t.Seats), working, t.Host.Name
		p.Offline = t.Link == nil || !t.Link.Connected
		p.Left, p.Hot = TimeLeft(t.ExpiresAt, now)
		if n := len(t.Messages); n > 0 {
			m := t.Messages[n-1]
			p.Newest = cmp.Or(m.FromName, m.From) + " → " + cmp.Or(m.ToName, m.To) + ": " + m.Text
		}
		out = append(out, p)
	}
	return out
}

// TimeLeft is a temporary table's time left: "45m", "5h" (rounded
// down), "7d" (rounded to the nearest day); short
// below shortLeft. A durable table or an end that cannot be read has none.
func TimeLeft(expiresAt string, now time.Time) (string, bool) {
	at, err := time.Parse(time.RFC3339Nano, expiresAt)
	if expiresAt == "" || err != nil {
		return "", false
	}
	d := at.Sub(now)
	switch {
	case d < time.Minute:
		return "<1m", true
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute)), true
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour)), d < shortLeft
	}
	// Days round to the nearest: a fresh 7-day table says 7d.
	return fmt.Sprintf("%dd", int((d+12*time.Hour)/(24*time.Hour))), false
}

// Initial is a name's first letter, upper case.
func Initial(name string) string {
	for _, r := range name {
		return string(unicode.ToUpper(r))
	}
	return "?"
}
