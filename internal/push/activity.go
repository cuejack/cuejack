package push

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The Live Activity's content and its request. The worker's part is
// activity_worker.go.

// Bounds of an activity's content.
const (
	// maxActivityRows bounds the rows of the expanded presentation.
	maxActivityRows = 3
	// maxActivityName bounds a name in the content, in characters: the
	// Lock Screen shows one line.
	maxActivityName = 64
	// maxNotCounted bounds the machines named as not counted.
	maxNotCounted = 4
)

// Activity events (aps.event).
const (
	activityUpdate = "update"
	activityEnd    = "end"
)

// waitingNeed is a need that counts now: it has passed its grace.
type waitingNeed struct {
	need  attention.Need
	since time.Time
}

// gracedNeeds lists the needs of snapshot st that have waited grace at
// now, and the times of those that have not (by row key). A need begins
// to wait at its own time in the status; first, when not nil, has the
// time the worker first saw an item, which stands in for a time that the
// status does not give or gives later. A need without any time has
// waited since now.
func gracedNeeds(st service.Status, first map[string]time.Time, now time.Time, grace time.Duration) (past []waitingNeed, pending map[string]time.Time) {
	pending = map[string]time.Time{}
	for _, n := range attention.Needs(st) {
		key := itemKey(n)
		at, err := time.Parse(time.RFC3339Nano, n.Since)
		if seen, ok := first[key]; ok && (err != nil || seen.Before(at)) {
			at, err = seen, nil
		}
		if err != nil || at.After(now) {
			at = now
		}
		if now.Sub(at) < grace {
			pending[key] = at
			continue
		}
		past = append(past, waitingNeed{n, at})
	}
	return past, pending
}

// activityPart is one machine's part of the content.
type activityPart struct {
	machine string
	st      service.Status
	names   names
	needs   []waitingNeed
}

// buildActivity is the content a Live Activity shows at now, from this
// Mac's status st and the paired machines' views in it (st.Machines),
// with own as this Mac's needs past their grace. next is when the
// earliest grace of another machine's need ends; zero for none.
func buildActivity(st service.Status, own []waitingNeed, self Machine, now time.Time, grace time.Duration) (c service.ActivityContent, next time.Time) {
	parts := []activityPart{{self.ID, st, agentNames(st), own}}
	c = service.ActivityContent{V: service.ActivityVersion, At: now.Unix(), Rows: []service.ActivityRow{}}
	for _, m := range st.Machines {
		if m.View == nil || !m.Reachable {
			if len(c.NotCounted) < maxNotCounted {
				if name := oneLine(m.Name, 32); name != "" {
					c.NotCounted = append(c.NotCounted, name)
				}
			}
			continue
		}
		past, pending := gracedNeeds(*m.View, nil, now, grace)
		for _, at := range pending {
			if end := at.Add(grace); next.IsZero() || end.Before(next) {
				next = end
			}
		}
		parts = append(parts, activityPart{m.MachineID, *m.View, agentNames(*m.View), past})
	}
	sort.Strings(c.NotCounted)

	type needRow struct {
		n       waitingNeed
		name    string
		machine string
	}
	var needs []needRow
	var working []service.ActivityRow
	var last time.Time
	for _, p := range parts {
		for _, n := range p.needs {
			a := needAlert(n.need, p.names)
			needs = append(needs, needRow{n, oneLine(a.Title, maxActivityName), p.machine})
		}
		for _, r := range p.st.Repositories {
			for _, w := range r.Workspaces {
				for _, a := range w.Agents {
					if a.Unbound || a.Handle == "" {
						continue
					}
					name := oneLine(p.names.title(a.Handle), maxActivityName)
					var began time.Time
					for _, t := range a.Tasks {
						// A task changed last when it ended, or, while
						// it works, when it was given.
						word, stamp := "", t.UpdatedAt
						switch t.State {
						case task.Working:
							word, stamp = "started", t.CreatedAt
						case task.Completed:
							word = "done"
						case task.Failed:
							word = "failed"
						case task.Canceled:
							word = "canceled"
						}
						at, err := time.Parse(time.RFC3339Nano, stamp)
						if word == "" || err != nil || at.After(now) {
							continue
						}
						if t.State == task.Working && (began.IsZero() || at.Before(began)) {
							began = at
						}
						if c.Last == nil || at.After(last) || (at.Equal(last) && name < c.Last.Name) {
							last, c.Last = at, &service.ActivityChange{Name: name, State: word, At: at.Unix()}
						}
					}
					if a.Status != task.StatusWorking {
						continue
					}
					c.Working++
					row := service.ActivityRow{Name: name, State: service.ActivityWorking}
					if !began.IsZero() {
						row.Since = began.Unix()
					}
					working = append(working, row)
				}
			}
		}
	}
	// The needs, the longest wait first; then the agents that have worked
	// longest, those without a known start last. Ties go by name, so the
	// same status gives the same content.
	sort.SliceStable(needs, func(i, j int) bool {
		if !needs[i].n.since.Equal(needs[j].n.since) {
			return needs[i].n.since.Before(needs[j].n.since)
		}
		return needs[i].name < needs[j].name
	})
	sort.SliceStable(working, func(i, j int) bool {
		a, b := working[i], working[j]
		if (a.Since == 0) != (b.Since == 0) {
			return b.Since == 0
		}
		if a.Since != b.Since {
			return a.Since < b.Since
		}
		return a.Name < b.Name
	})
	c.Needs = len(needs)
	if len(needs) > 0 {
		n := needs[0]
		a := needAlert(n.n.need, nil)
		c.Card = n.n.need.Face()
		handle := a.Handle
		if !handleForm.MatchString(handle) {
			handle = ""
		}
		c.Need = &service.ActivityNeed{Word: a.State, Name: n.name, Since: n.n.since.Unix(), Machine: n.machine, Kind: a.Kind, ID: a.ID, Handle: handle}
	}
	for _, n := range needs {
		if len(c.Rows) < maxActivityRows {
			c.Rows = append(c.Rows, service.ActivityRow{Name: n.name, State: service.ActivityNeeds, Since: n.n.since.Unix()})
		}
	}
	for _, r := range working {
		if len(c.Rows) < maxActivityRows {
			c.Rows = append(c.Rows, r)
		}
	}
	return c, next
}

// activityDigest names a content without the time it was built: two
// contents with one digest show the same.
func activityDigest(c service.ActivityContent) string {
	c.At = 0
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

type activityAPS struct {
	Timestamp int64                   `json:"timestamp"`
	Event     string                  `json:"event"`
	Stale     int64                   `json:"stale-date,omitempty"`
	Dismissal int64                   `json:"dismissal-date,omitempty"`
	Content   service.ActivityContent `json:"content-state"`
}

type activityPayload struct {
	APS activityAPS `json:"aps"`
}

// encodeActivity is the request of one activity event for the update
// token. urgent is priority 10. A payload over Apple's bound is sent
// without its rows, which only the expanded presentation shows.
func encodeActivity(c service.ActivityContent, event string, token redact.Secret, env string, at time.Time, urgent bool) (Request, error) {
	aps := activityAPS{Timestamp: at.Unix(), Event: event, Content: c}
	expires := at.Add(ActivityStale)
	if event == activityEnd {
		expires = at.Add(ActivityDismiss)
		aps.Dismissal = expires.Unix()
	} else {
		aps.Stale = expires.Unix()
	}
	raw, err := json.Marshal(activityPayload{aps})
	if err == nil && len(raw) > MaxPayload {
		aps.Content.Rows = []service.ActivityRow{}
		raw, err = json.Marshal(activityPayload{aps})
	}
	if err != nil || len(raw) > MaxPayload {
		return Request{}, errors.New("push: the activity payload is over Apple's bound")
	}
	priority := 5
	if urgent {
		priority = 10
	}
	return Request{Token: token, Env: env, Type: TypeLiveActivity, Priority: priority, Expiration: expires, Payload: raw}, nil
}
