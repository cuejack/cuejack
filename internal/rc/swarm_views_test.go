package rc

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// ownerSwarms is the owner statuses of real swarm ledgers that
// TestOwnerSwarmStatuses writes (OWNER_SWARMS_FIXTURE).
const ownerSwarms = "../ownerview/testdata/owner-swarms.json"

// swarmViews is the file of the phone's views of those statuses that the
// iOS app's tests and shots read.
const swarmViews = "../../apps/ios/CuejackKit/Tests/CuejackKitTests/Fixtures/swarm-views.json"

// viewServer shapes views for a test, with a synthetic person: the real
// account's name would be in the fixtures and in the views' sizes.
func viewServer() *Server {
	return &Server{plugins: plugins, person: func() string { return "Kim" }}
}

// The phone's view of each real swarm status, at its message bound: every
// swarm is a row with its roster; its members' task rows are the
// workspace's swarm rows, never its card's; the view's needs are the
// members' owner waits. The committed file must be what the view gives
// now: a change fails here until it is written again
// (CUEJACK_SWARM_VIEWS_FIXTURE=write), and then the Swift tests read the new shape.
func TestPhoneSwarmViews(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(ownerSwarms)
	if err != nil {
		t.Fatal(err)
	}
	var scenes map[string]service.Status
	if err := json.Unmarshal(raw, &scenes); err != nil {
		t.Fatal(err)
	}
	s := viewServer()
	views := map[string]View{}
	for name, st := range scenes {
		v := s.view(service.Device{Name: "phone", ID: "dev_phone"}, st, nil, relay.MaxMessage-replyHeader)
		// A fixed clock, so the file is the same at every run.
		v.GeneratedAt = "2026-12-16T12:00:00Z"
		owner, rows := 0, 0
		for _, r := range v.Repos {
			for _, w := range r.Workspaces {
				members := map[string]bool{}
				for _, sw := range w.Swarms {
					rows++
					for _, m := range sw.Members {
						if m.TaskID != "" {
							members[m.TaskID] = true
						}
						if m.Wait == service.WaitOwner {
							owner++
						}
					}
				}
				if w.Card != nil {
					for _, row := range w.Card.Rows {
						if members[row.TaskID] {
							t.Fatalf("%s: member task %s is a card row", name, row.TaskID)
						}
					}
				}
				for _, row := range w.SwarmRows {
					if !members[row.TaskID] {
						t.Fatalf("%s: swarm row %s is no member's", name, row.TaskID)
					}
				}
			}
		}
		// An accepted swarm is gone (acceptance closes its members'
		// contexts, so their executors are no longer listed): the read
		// after which the phone gathers it.
		if (rows == 0) != strings.HasSuffix(name, "accepted") {
			t.Fatalf("%s: %d swarm rows", name, rows)
		}
		resolves := 0
		for _, n := range v.Needs {
			if n.Kind != "connection" && n.Kind != "prompt" {
				resolves++
			}
		}
		if owner > resolves {
			t.Fatalf("%s: %d owner waits, %d needs", name, owner, resolves)
		}
		views[name] = v
	}
	got, err := json.MarshalIndent(views, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	testenv.PhoneApp(t, swarmViews)
	if testenv.FixtureOption(t, "CUEJACK_SWARM_VIEWS_FIXTURE") == "write" {
		if err := os.WriteFile(swarmViews, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(swarmViews)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is not the views of %s: write it again with CUEJACK_SWARM_VIEWS_FIXTURE=write", swarmViews, ownerSwarms)
	}
}
