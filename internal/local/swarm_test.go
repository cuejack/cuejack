package local

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// A delegate that names any swarm field (members, finalizer, a member's
// field) as null or empty, or a member field the request does not know, is
// refused through the local handler. A new swarm accepts its referenced
// reports as a delegate does. A request changed from a recorded swarm by an option
// a swarm does not take is refused, never answered as the recorded swarm;
// the exact repeat is.
func TestDelegateSwarmFieldsThroughTheHandler(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openStore(t)
	h := handler(s, service.Agent)
	cwd := t.TempDir()
	body := func(edit map[string]any) string {
		m := map[string]any{"originator": "me", "key": "g", "profile": "fake", "brief": "test", "cwd": cwd, "worktree": false}
		for k, v := range edit {
			m[k] = v
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
	// A completed ordinary task with a report, for the reference checks.
	w := serveHTTP(h, "POST", "/v1/delegate", body(map[string]any{"key": "done"}))
	if w.Code != http.StatusOK {
		t.Fatalf("ordinary delegate: %d %s", w.Code, w.Body)
	}
	var done struct {
		ID        string `json:"taskId"`
		ContextID string `json:"contextId"`
	}
	json.Unmarshal(w.Body.Bytes(), &done)
	c, err := s.Context(ctx, done.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	s.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, c.SessionID, 0, 3, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}},
		{Kind: task.ObsTurnEnd, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	// A new swarm that names references follows them up: it accepts
	// their reports once, as a delegate does.
	b := strings.Replace(body(map[string]any{"members": []any{map[string]any{"name": "a", "profile": "fake"}}, "profile": nil,
		"referenceTaskIds": []string{done.ID}, "key": "k-refs"}), `"profile":null,`, "", 1)
	if w := serveHTTP(h, "POST", "/v1/delegate", b); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"accepted":["`+done.ID+`"]`) {
		t.Errorf("new swarm with refs: %d %s", w.Code, w.Body)
	}
	all, _, err := s.List(ctx, task.TaskFilter{})
	if err != nil || len(all) != 3 {
		t.Fatalf("tasks = %d %v, want the ordinary one, the parent and its member", len(all), err)
	}
	if got, _ := s.Get(ctx, done.ID); got.Result == nil || got.Result.AcceptedAt == "" {
		t.Fatalf("the referenced report = %+v, want accepted", got.Result)
	}
	// A recorded swarm: an exact repeat is answered; a changed one is not.
	p, _, err := s.DelegateSwarm(ctx, task.SwarmIn{Delegate: task.Delegate{Originator: "me", Key: "g", Brief: "test", Cwd: cwd},
		Members: []task.MemberIn{{Name: "a", Profile: "fake", Count: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	swarm := func(edit map[string]any) string {
		m := map[string]any{"originator": "me", "key": "g", "brief": "test", "cwd": cwd, "members": []any{map[string]any{"name": "a", "profile": "fake", "count": 2}}}
		for k, v := range edit {
			m[k] = v
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
	if w := serveHTTP(h, "POST", "/v1/delegate", swarm(nil)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), p.ID) {
		t.Fatalf("exact repeat: %d %s", w.Code, w.Body)
	}
	// The exact retry with one field given as null or with its empty
	// value: each is refused as invalid, never read as omitted, so never
	// answered as the recorded swarm.
	member := func(edit map[string]any) []any {
		m := map[string]any{"name": "a", "profile": "fake", "count": 2}
		for k, v := range edit {
			m[k] = v
		}
		return []any{m}
	}
	for name, edit := range map[string]map[string]any{
		"finalizer null":  {"finalizer": nil},
		"finalizer empty": {"finalizer": ""},
		"members null":    {"members": nil},
		"members empty":   {"members": []any{}},
		"name empty":      {"members": member(map[string]any{"name": ""})},
		"name null":       {"members": member(map[string]any{"name": nil})},
		"role empty":      {"members": member(map[string]any{"role": ""})},
		"role null":       {"members": member(map[string]any{"role": nil})},
		"provider empty":  {"members": member(map[string]any{"provider": ""})},
		"model null":      {"members": member(map[string]any{"model": nil})},
		"model empty":     {"members": member(map[string]any{"model": ""})},
		"effort null":     {"members": member(map[string]any{"effort": nil})},
		"mode empty":      {"members": member(map[string]any{"mode": ""})},
		"speed null":      {"members": member(map[string]any{"speed": nil})},
		"count 0":         {"members": member(map[string]any{"count": 0})},
		"count null":      {"members": member(map[string]any{"count": nil})},
		"count -1":        {"members": member(map[string]any{"count": -1})},
		"count string":    {"members": member(map[string]any{"count": "2"})},
		"unknown field":   {"members": member(map[string]any{"bogus": true})},
	} {
		if w := serveHTTP(h, "POST", "/v1/delegate", swarm(edit)); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, w.Code, w.Body)
		}
	}
	for name, edit := range map[string]map[string]any{
		"start":        {"start": "workspaceIdle"},
		"to":           {"to": "other"},
		"machine":      {"machine": "elsewhere"},
		"keep session": {"keepSession": false},
		"default base": {"defaultBase": true, "base": "main"},
		"routine":      {"routine": map[string]any{"every": "1h"}},
		"profile":      {"profile": "fake"},
	} {
		if w := serveHTTP(h, "POST", "/v1/delegate", swarm(edit)); w.Code == http.StatusOK || strings.Contains(w.Body.String(), p.ID) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}
