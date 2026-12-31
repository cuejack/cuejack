package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
)

// ownerSwarmScenes are the owner's statuses of swarms as ledgers give
// them (no harness, no daemon): a swarm in a repository directory with no
// worktree, whose live caller decides a member's approval, the owner
// another's (escalated), and whose finalizer ended a turn without a
// report; one in a directory in the Lobby; a form question the live caller
// decides (the task's own owner flag says otherwise); a second approval of
// the escalated member, which the caller decides; a caller working in the
// swarm's repository directory, with a 32-character member name; an approval the
// owner decides because delivery is held (the task's flag says
// otherwise); a member's approval and another's question past the first
// request page (decider unknown); a 32-member swarm in a worktree; and a swarm published,
// then accepted by the owner, in a worktree, a repository directory and
// the Lobby; and four tasks and a swarm of one caller in a repository, each
// in its own directory outside every repository.
func ownerSwarmScenes(t *testing.T) map[string]Status {
	t.Helper()
	ctx := context.Background()
	out := map[string]Status{}
	status := func(svc *Service) Status {
		t.Helper()
		st, err := svc.Status(ctx, Owner, StatusRequest{Usage: true})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	// The caller in the root directory, or in cwd: a project of its own.
	callerAt := func(cwd string) (*Service, *task.Store) {
		t.Helper()
		names := &sync.Map{}
		svc, s := openRoster(t, pullFake{names: names})
		names.Store("lead", "lead")
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:lead", Waiter: "wlead", Cwd: cwd}); err != nil {
			t.Fatal(err)
		}
		report(t, svc, "lead", 1, `{"turnId":"t","running":false,"ended":"end_turn"}`)
		return svc, s
	}
	withCaller := func() (*Service, *task.Store) { return callerAt("/") }
	member := func(m task.Member) Task { return Task{ID: m.TaskID, ContextID: m.ContextID} }

	{
		svc, s := withCaller()
		in := swarmRequest(t, "dir")
		in.Originator, in.Cwd = "pull:lead", gitRepo(t)
		m := recordSwarm(t, s, in, nil).Swarm.Members // modeler, integrator-1 (finalizer), integrator-2
		askApproval(t, s, member(m[0]))
		escalated := askApproval(t, s, member(m[2]))
		if _, err := svc.Decide(ctx, Agent, escalated, DecideRequest{Originator: "pull:lead", Escalate: true, Reason: "the owner decides"}); err != nil {
			t.Fatal(err)
		}
		started(t, s, member(m[1])).add(task.Observation{Kind: task.ObsTurnEnd}, task.Observation{Kind: task.ObsIdle})
		out["directory"] = status(svc)
		// A second approval of the escalated member, which its caller
		// decides: the owner's stays the one selected.
		c, err := s.Context(ctx, m[2].ContextID)
		if err != nil {
			t.Fatal(err)
		}
		options := json.RawMessage(`[{"optionId":"allow","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}]`)
		if err := s.Import(ctx, c.SessionID, 2, 3, []task.Observation{{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_2", Options: options}}}); err != nil {
			t.Fatal(err)
		}
		out["mixed"] = status(svc)
	}
	{
		// The caller works in the swarm's repository directory: a project
		// row, whose planets are the members.
		repo := gitRepo(t)
		svc, s := callerAt(repo)
		in := swarmRequest(t, "project")
		in.Originator, in.Cwd = "pull:lead", repo
		// A 32-character name: the roster wraps it, never widens Home.
		in.Members.Members[0].Name = Of("payments-integration-reviewer-01")
		recordSwarm(t, s, in, nil)
		out["project"] = status(svc)
	}
	{
		svc, s := withCaller()
		in := swarmRequest(t, "lobby")
		in.Originator = "pull:lead"
		recordSwarm(t, s, in, nil)
		out["lobby"] = status(svc)
	}
	{
		svc, s := withCaller()
		in := swarmRequest(t, "form")
		in.Originator, in.Cwd = "pull:lead", gitRepo(t)
		m := recordSwarm(t, s, in, nil).Swarm.Members
		started(t, s, member(m[0])).add(task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "q", Mode: "form", Message: "Which page first?"}})
		out["form"] = status(svc)
	}
	// A member's approval and another's question past the first request
	// page: the caller's 100 tasks, each with an approval and a question,
	// come first, so the status names
	// neither request's decider nor its id (wait unknown).
	{
		svc, s := withCaller()
		in := swarmRequest(t, "paged")
		in.Originator, in.Cwd = "pull:lead", gitRepo(t)
		m := recordSwarm(t, s, in, nil).Swarm.Members
		for i := range 100 {
			tk := delegate(t, svc, "pull:lead", fmt.Sprint(i))
			askApproval(t, s, tk)
			c, err := s.Context(ctx, tk.ContextID)
			if err != nil {
				t.Fatal(err)
			}
			q := task.Observation{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "q", Mode: "form", Message: "Which?"}}
			if err := s.Import(ctx, c.SessionID, 2, 3, []task.Observation{q}); err != nil {
				t.Fatal(err)
			}
		}
		askApproval(t, s, member(m[0]))
		started(t, s, member(m[2])).add(task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "q", Mode: "form", Message: "Which?"}})
		out["paged"] = status(svc)
	}
	{
		svc, s := withCaller()
		in := swarmRequest(t, "held")
		in.Originator, in.Cwd = "pull:lead", gitRepo(t)
		m := recordSwarm(t, s, in, nil).Swarm.Members
		askApproval(t, s, member(m[0]))
		settings, err := svc.Settings(ctx, Owner)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &settings.Revision, Originators: map[string]bool{"pull": false}}); err != nil {
			t.Fatal(err)
		}
		out["held"] = status(svc)
	}
	worktree := func(svc *Service, s *task.Store, key string, members MemberList, finalizer string) task.Task {
		t.Helper()
		repo := gitRepo(t)
		plan := &task.WorkspacePlan{Root: t.TempDir(), Dir: "work", Name: key, Repo: repo, Base: "main", BaseRef: "refs/heads/main", Commit: strings.Repeat("a", 40)}
		in := swarmRequest(t, key)
		in.Originator, in.Cwd, in.Members, in.Finalizer = "pull:lead", repo, members, Of(finalizer)
		return recordSwarm(t, s, in, plan)
	}
	{
		svc, s := withCaller()
		worktree(svc, s, "port-all", MemberList{Set: true, Members: []MemberRequest{{Name: Of("port"), Profile: Of("fake"), Count: Of(32)}}}, "port-1")
		out["big"] = status(svc)
	}
	{
		svc, s := withCaller()
		p := worktree(svc, s, "pay-form", swarmRequest(t, "x").Members, "integrator-1")
		m := p.Swarm.Members
		before := status(svc)
		out["working"] = before
		newJournal(t, s).report(member(m[1]), outputs.Typed{})
		out["published"] = status(svc)
		if _, err := svc.Accept(ctx, Owner, p.ID, OriginatorRequest{}); err != nil {
			t.Fatal(err)
		}
		out["accepted"] = status(svc)
	}
	// The same publication and acceptance in a repository directory and in
	// the Lobby: neither has a card of its own to keep.
	for _, place := range []string{"dir", "lobby"} {
		svc, s := withCaller()
		in := swarmRequest(t, place+"-done")
		in.Originator = "pull:lead"
		if place == "dir" {
			in.Cwd = gitRepo(t)
		}
		p := recordSwarm(t, s, in, nil)
		out[place+"-working"] = status(svc)
		newJournal(t, s).report(member(p.Swarm.Members[1]), outputs.Typed{})
		out[place+"-published"] = status(svc)
		if _, err := svc.Accept(ctx, Owner, p.ID, OriginatorRequest{}); err != nil {
			t.Fatal(err)
		}
		out[place+"-accepted"] = status(svc)
	}
	{
		scratch := t.TempDir()
		repo := filepath.Join(scratch, "harbor")
		if err := os.Rename(gitRepo(t), repo); err != nil {
			t.Fatal(err)
		}
		svc, s := callerAt(repo)
		at := func(name string) string {
			dir := filepath.Join(scratch, name)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			return dir
		}
		for _, name := range []string{"harbor-map", "tide-table", "ferry-times", "pier-photos"} {
			if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", Key: name, Profile: "fake", Brief: "Draft the " + name, Cwd: at(name)}); err != nil {
				t.Fatal(err)
			}
		}
		in := swarmRequest(t, "folders")
		in.Originator, in.Brief, in.Cwd = "pull:lead", "Compare five harbor guides", at("harbor-guides")
		in.Members.Members[1].Count = Of(4)
		recordSwarm(t, s, in, nil)
		out["folders"] = status(svc)
	}
	return out
}

// The scenes have what each case is for, as the status gives it; with
// OWNER_SWARMS_FIXTURE=FILE they are written for the menu bar's
// page tests (internal/ownerview/testdata/owner-swarms.json).
func TestOwnerSwarmStatuses(t *testing.T) {
	t.Parallel()
	scenes := ownerSwarmScenes(t)
	member := func(scene, name string) (SwarmMember, StatusTask) {
		t.Helper()
		row, ws := statusSwarm(t, scenes[scene])
		for _, m := range row.Members {
			if m.Name == name {
				for _, a := range ws.Agents {
					for _, tk := range a.Tasks {
						if tk.TaskID == m.TaskID {
							return m, tk
						}
					}
				}
				return m, StatusTask{}
			}
		}
		t.Fatalf("%s: no member %s", scene, name)
		return SwarmMember{}, StatusTask{}
	}
	if m, _ := member("directory", "modeler"); m.Wait != WaitCaller {
		t.Fatalf("a live caller's approval: %+v", m)
	}
	if m, _ := member("directory", "integrator-2"); m.Wait != WaitOwner {
		t.Fatalf("an escalated approval: %+v", m)
	}
	if m, _ := member("mixed", "integrator-2"); m.Wait != WaitOwner {
		t.Fatalf("an escalated approval beside the caller's: %+v", m)
	}
	if m, _ := member("directory", "integrator-1"); m.State != task.InputRequired || m.Reason != task.ReasonNoReport || m.Wait != WaitUnknown {
		t.Fatalf("a turn without a report: %+v", m)
	}
	if m, _ := member("form", "modeler"); m.Wait != WaitCaller {
		t.Fatalf("a form question the caller decides: wait %q", m.Wait)
	}
	for _, name := range []string{"modeler", "integrator-2"} {
		if m, _ := member("paged", name); m.State != task.InputRequired || m.Wait != WaitUnknown {
			t.Fatalf("a request past the page: %+v", m)
		}
	}
	if m, _ := member("held", "modeler"); m.Wait != WaitOwner {
		t.Fatalf("an approval while delivery is held: wait %q", m.Wait)
	}
	if _, ws := statusSwarm(t, scenes["big"]); len(ws.Chain) != 1 || ws.ChainMore != 0 {
		t.Fatalf("32 members: chain %d, more %d", len(ws.Chain), ws.ChainMore)
	}
	if row, _ := statusSwarm(t, scenes["published"]); !row.Report {
		t.Fatalf("published: %+v", row)
	}
	path := os.Getenv("OWNER_SWARMS_FIXTURE")
	if path == "" {
		return
	}
	raw, err := json.MarshalIndent(scenes, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	// The test's temporary folders, not this machine's.
	raw = bytes.ReplaceAll(raw, []byte(filepath.Clean(os.TempDir())), []byte("/tmp"))
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
