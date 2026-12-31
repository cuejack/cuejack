package local

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The key is named as the caller, in another spelling of the key, in the
// query, or as a schedule's route.
func TestEntryRefusesAnUnregisteredSessionKey(t *testing.T) {
	t.Parallel()
	plugins, _ := harness.NewRegistry(claude.Plugin{})
	s := openStore(t)
	svc := service.New(s, host.ProfilesConfig(plugins, []host.Profile{fakeProfile}), plugins)
	cwd := t.TempDir()
	delegate := func(originator string) string {
		b, _ := json.Marshal(map[string]any{"originator": originator, "profile": "fake", "brief": "probe", "cwd": cwd, "worktree": false})
		return string(b)
	}
	const fresh = "claude:0b1c2d3e-0000-4000-8000-00000000000b"
	for _, role := range []service.Role{service.Agent, service.Owner} {
		h := newHandler(svc, role, Environment{}, nil, nil)
		// with puts identity members before the rest of a JSON object.
		with := func(members, rest string) string { return "{" + members + "," + rest[1:] }
		task := delegate("me")[len(`{"originator":"me",`)-1:]
		template, _ := json.Marshal(map[string]any{"profile": "fake", "brief": "probe", "cwd": cwd, "worktree": false})
		schedule := `{"name":"probe","every":"1h","tz":"UTC","delegate":` + string(template) + `}`
		id := `"` + fresh + `"`
		for name, req := range map[string][2]string{
			"delegate":                {"/v1/delegate", delegate(fresh)},
			"other spelling":          {"/v1/delegate", strings.Replace(delegate(fresh), `"originator"`, `"Originator"`, 1)},
			"query":                   {"/v1/delegate?originator=" + fresh, delegate("me")},
			"duplicate null":          {"/v1/delegate", with(`"originator":`+id+`,"originator":null`, task)},
			"duplicate spelling null": {"/v1/delegate", with(`"Originator":`+id+`,"Originator":null`, task)},
			"duplicate other":         {"/v1/delegate", with(`"originator":`+id+`,"ORIGINATOR":"me"`, task)},
			"schedule":                {"/v1/schedules", with(`"originator":`+id, schedule)},
			"schedule null":           {"/v1/schedules", with(`"originator":`+id+`,"originator":null`, schedule)},
			"schedule route":          {"/v1/schedules", with(`"route":`+id+`,"originator":"me"`, schedule)},
			"schedule route null":     {"/v1/schedules", with(`"route":`+id+`,"route":null,"originator":"me"`, schedule)},
		} {
			w := serveHTTP(h, "POST", req[0], req[1])
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "it can be used only after that session registered") {
				t.Fatalf("%v %s: %d %s", role, name, w.Code, w.Body)
			}
		}
		if w := serveHTTP(h, "GET", "/v1/tasks?originator="+fresh, ""); w.Code != http.StatusOK {
			t.Fatalf("%v read: %d %s", role, w.Code, w.Body)
		}
		if w := serveHTTP(h, "POST", "/v1/delegate", delegate("me")); w.Code != http.StatusOK {
			t.Fatalf("%v me: %d %s", role, w.Code, w.Body)
		}
	}
	page, err := svc.Tasks(t.Context(), service.Owner, service.TasksQuery{Originator: fresh})
	if err != nil || len(page.Tasks) != 0 {
		t.Fatal(page, err)
	}
	h := newHandler(svc, service.Agent, Environment{}, nil, nil)
	if w := serveHTTP(h, "POST", "/v1/waiters", `{"originator":"`+fresh+`","waiter":"w","cwd":"`+cwd+`"}`); w.Code != http.StatusOK {
		t.Fatalf("registration: %d %s", w.Code, w.Body)
	}
	if w := serveHTTP(h, "POST", "/v1/delegate", delegate(fresh)); w.Code != http.StatusOK {
		t.Fatalf("after registration: %d %s", w.Code, w.Body)
	}
}

// namesOriginator matches a request key exactly when the routes' encoding/json
// decoder would fill an identity field from it: case variants, Unicode fold
// variants (long s, Kelvin sign, dotted and dotless i) and near misses. No
// identity key has an s or a k, so the same fold is also checked on two probe
// keys that do.
func TestEntryKeyFoldMatchesEncodingJSON(t *testing.T) {
	t.Parallel()
	decodes := func(key, member string) bool {
		typ := reflect.StructOf([]reflect.StructField{{Name: "F", Type: reflect.TypeOf(""), Tag: reflect.StructTag(`json:"` + key + `"`)}})
		v := reflect.New(typ)
		body, _ := json.Marshal(map[string]string{member: "x"})
		return json.Unmarshal(body, v.Interface()) == nil && v.Elem().Field(0).String() == "x"
	}
	subst := map[rune][]string{'s': {"\u017f", "S"}, 'k': {"\u212a", "K"}, 'i': {"\u0130", "\u0131", "I"}, 'o': {"O"}, 'r': {"R"}, 'e': {"E"}, 'u': {"U"}, 't': {"T"}}
	variants := func(key string) []string {
		out := []string{key, strings.ToUpper(key), strings.ToUpper(key[:1]) + key[1:], key + "s", key[1:], key + "_", " " + key}
		for i, r := range key {
			for _, v := range subst[r] {
				out = append(out, key[:i]+v+key[i+1:])
			}
		}
		return out
	}
	for _, probe := range []string{"sender", "key_owner"} {
		for _, m := range variants(probe) {
			if decodes(probe, m) != strings.EqualFold(m, probe) {
				t.Errorf("probe %q, %q: encoding/json %v, EqualFold %v", probe, m, decodes(probe, m), strings.EqualFold(m, probe))
			}
		}
	}
	for _, key := range originatorKeys {
		for _, m := range append(variants(key), "ORIGINATOR", "Route") {
			want := false
			for _, k := range originatorKeys {
				want = want || decodes(k, m)
			}
			if got := namesOriginator(m); got != want {
				t.Errorf("%q: namesOriginator %v, encoding/json %v", m, got, want)
			}
		}
	}
}

// Through two paired daemons: a remote delegate (a forward to machine b)
// naming an unregistered session key, plainly or followed by a null member, is
// refused on both sockets before anything is forwarded; once the session
// registered, the same request forwards.
func TestEntryRefusesAnUnregisteredForward(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.opts.Harnesses, _ = harness.NewRegistry(claude.Plugin{})
	b.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
	r := runOf(t, a, b)
	svc := a.svc.Load()
	const fresh = "claude:0b1c2d3e-0000-4000-8000-00000000000c"
	body := func(key, members string) string {
		rest, _ := json.Marshal(map[string]any{"machine": "b", "key": key, "profile": "fake", "brief": "forward probe", "cwd": r.proj, "worktree": false})
		return "{" + members + "," + string(rest[1:])
	}
	s, err := task.Open(filepath.Join(a.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, role := range []service.Role{service.Agent, service.Owner} {
		h := newHandler(svc, role, Environment{}, nil, nil)
		for name, members := range map[string]string{"plain": `"originator":"` + fresh + `"`, "duplicate null": `"originator":"` + fresh + `","originator":null`} {
			key := role.String() + " " + name
			w := serveHTTP(h, "POST", "/v1/delegate", body(key, members))
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "only after that session registered") {
				t.Fatalf("%s: %d %s", key, w.Code, w.Body)
			}
			if f, err := s.KeyedForward(ctx, fresh, key); !errors.Is(err, task.ErrNotFound) {
				t.Fatalf("%s: a forward was committed: %+v %v", key, f, err)
			}
		}
	}
	if remote, err := s.OriginatorRemoteTasks(ctx, fresh, false, 100); err != nil || len(remote) != 0 {
		t.Fatal(remote, err)
	}
	if _, err := svc.RegisterWaiter(ctx, service.Agent, service.WaiterRequest{Originator: fresh, Waiter: "w", Cwd: r.proj}); err != nil {
		t.Fatal(err)
	}
	h := newHandler(svc, service.Agent, Environment{}, nil, nil)
	if w := serveHTTP(h, "POST", "/v1/delegate", body("registered", `"originator":"`+fresh+`"`)); w.Code != http.StatusOK {
		t.Fatalf("registered: %d %s", w.Code, w.Body)
	}
	if f, err := s.KeyedForward(ctx, fresh, "registered"); err != nil || f.Originator != fresh {
		t.Fatal(f, err)
	}
}

func TestEntryRefusesAHandleAsTheOriginator(t *testing.T) {
	plugins, _ := harness.NewRegistry()
	svc := service.New(openStore(t), host.ProfilesConfig(plugins, []host.Profile{fakeProfile}), plugins)
	j, err := svc.Join(t.Context(), service.Agent, service.JoinRequest{Client: "claude", Surface: service.SurfaceGeneric, Connection: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	template, _ := json.Marshal(map[string]any{"profile": "fake", "brief": "probe", "cwd": t.TempDir(), "worktree": false})
	schedule := `"name":"nightly","cron":"0 3 * * *","tz":"UTC","delegate":` + string(template) + `}`
	for role, key := range map[service.Role]string{service.Agent: "originator", service.Owner: "route"} {
		w := serveHTTP(newHandler(svc, role, Environment{}, nil, nil), "POST", "/v1/schedules", `{"`+key+`":"`+j.Handle+`",`+schedule)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `Its originator is \"`+j.Originator+`\"`) {
			t.Fatalf("%v %s: %d %s", role, key, w.Code, w.Body)
		}
	}
	if list, err := svc.Schedules(t.Context(), service.Owner, service.ScheduleQuery{}); err != nil || len(list.Schedules) != 0 {
		t.Fatal(list, err)
	}
}

// The store's handle seam forces the draw, so the test runs in parallel.
func TestHandleNeverEqualsKnownOriginator(t *testing.T) {
	t.Parallel()
	reg, _ := harness.NewRegistry()
	s := openStore(t)
	draws := &queuedRandom{}
	s.SetHandleRandom(draws)
	svc := service.New(s, host.ProfilesConfig(plugins, []host.Profile{fakeProfile}), reg)
	const who = "tool-generic-010203"
	body, _ := json.Marshal(map[string]any{"originator": who, "key": "existing-work", "profile": "fake", "brief": "b", "cwd": t.TempDir(), "worktree": false})
	h := newHandler(svc, service.Agent, Environment{}, nil, nil)
	w := serveHTTP(h, "POST", "/v1/delegate", string(body))
	if w.Code != http.StatusOK {
		t.Fatal("before roster", w.Code, w.Body)
	}
	// The join draws who's suffix first, then random bytes.
	draws.queue([]byte{1, 2, 3})
	j, err := svc.Join(t.Context(), service.Agent, service.JoinRequest{Client: "tool", Surface: service.SurfaceGeneric, Connection: "c1", Key: "k1"})
	if err != nil || j.Handle == who || !strings.HasPrefix(j.Handle, "tool-generic-") || draws.pending() != 0 {
		t.Fatalf("join: %+v %v (%d queued bytes left)", j, err, draws.pending())
	}
	if w = serveHTTP(h, "POST", "/v1/delegate", string(body)); w.Code != http.StatusOK {
		t.Fatalf("an exact retry of an existing explicit originator: %d %s", w.Code, w.Body)
	}
}

// queuedRandom returns queued bytes first, then crypto/rand bytes.
type queuedRandom struct {
	mu   sync.Mutex
	next []byte
}

func (q *queuedRandom) queue(b []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.next = append(q.next, b...)
}

func (q *queuedRandom) pending() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.next)
}

func (q *queuedRandom) Read(p []byte) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.next) > 0 {
		n := copy(p, q.next)
		q.next = q.next[n:]
		return n, nil
	}
	return rand.Read(p)
}
