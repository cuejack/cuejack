package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ContextSwarm is the kind of a swarm's parent context: it holds the
// parent task and has no session, executor or attempt.
const ContextSwarm = "swarm"

// ErrSwarm refuses to continue a swarm parent's context: a swarm is
// always new work.
var ErrSwarm = fmt.Errorf("the task is a swarm: %w", ErrConflict)

// MaxMembers bounds the members of one swarm after count expands them: a
// bound of the request, as for references, not a budget.
const MaxMembers = 32

// MemberAll is the reserved name that stands for every other member.
const MemberAll = "all"

// memberName is a member's name as given: a letter or digit, then letters,
// digits, "_" or "-", at most 32 characters. count adds "-N".
var memberName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

// hasPublishedReport matches a swarm parent t whose publication names a
// result: the parent's own report, apart from the member's.
const hasPublishedReport = `EXISTS(SELECT 1 FROM swarm_publications p WHERE p.parent_task=t.id AND p.attempt_id IS NOT NULL)`

// unacceptedPublication matches a reported swarm parent t whose report the
// parent's own acceptance has not taken (swarm_publications.accepted_at,
// never the member result's).
const unacceptedPublication = `EXISTS(SELECT 1 FROM swarm_publications p WHERE p.parent_task=t.id AND p.attempt_id IS NOT NULL
  AND p.accepted_at IS NULL AND t.state IN ('` + Completed + `','` + Failed + `'))`

// notMember is the condition of a task notice's insert from tasks: a
// member's notices stay inside its swarm.
const notMember = `NOT EXISTS(SELECT 1 FROM swarm_members m WHERE m.context_id=tasks.context_id)`

// publicTask is the task others see for task t: a member's parent, else t
// itself. Waits and turns that name a task in a shared workspace use it.
const publicTask = `COALESCE((SELECT m.parent_task FROM swarm_members m WHERE m.context_id=t.context_id),t.id)`

// notMemberContext keeps a member's context out of a workspace's open
// contexts: its parent's context stands for the swarm.
const notMemberContext = `NOT EXISTS(SELECT 1 FROM swarm_members m WHERE m.context_id=contexts.id)`

// MemberIn is a member as the caller gave it: its name, role, count and
// per-executor fields. Count 0 is 1.
type MemberIn struct {
	Name, Role        string
	Count             int
	Profile, Provider string
	Options           Options
}

// SwarmIn is a swarm's delegation. Delegate carries the shared fields
// (originator, key, brief, title, cwd, references and the workspace choice);
// its per-executor fields stay empty. Members and Finalizer are as given,
// part of the digest. Snapshots are the resolved configurations of the
// expanded members (ExpandMembers), in order; not digested.
type SwarmIn struct {
	Delegate
	Members   []MemberIn
	Finalizer string
	Snapshots []*Snapshot
}

// Member is one member of a swarm: its position, name and role, its
// context, its executor's handle and what runs it, and its newest task.
// Finalizer marks the member that hands in the swarm's result.
type Member struct {
	Position  int
	Name      string
	Role      string
	Finalizer bool
	ContextID string
	Handle    string
	Profile   string
	Provider  string
	Options   Options
	// TaskID, State, Reason and UpdatedAt are the member's newest task,
	// its state, its reason and its last change.
	TaskID    string
	State     string
	Reason    string
	UpdatedAt string
}

// Publication is the parent's result as committed: the member context it
// came from, the exact result (AttemptID; "" when the swarm failed without
// a usable report), its outcome and, for a failure, what is known.
// AcceptedAt is the parent's own acceptance, "" before it.
type Publication struct {
	ContextID  string
	AttemptID  string
	Outcome    string
	Detail     string
	CreatedAt  string
	AcceptedAt string
	// Verdict is that result's verdict, "" for none.
	Verdict string
}

// SwarmFacts is what a parent task carries about its swarm.
type SwarmFacts struct {
	Members     []Member
	Publication *Publication
}

// ExpandMembers expands the members as given (count makes name-1 …
// name-n) and marks the finalizer: the named member, else the first. A
// name, a role or the finalizer that no rule admits is a Cause (Invalid),
// each member's field named by its place (members[0].name). Each member's
// own fields are checked first; a member's names are known only when its
// count is in range (0 is one member), and repeats, the total and the
// finalizer are judged only when every member's names are known.
func ExpandMembers(given []MemberIn, finalizer string) ([]Member, error) {
	var c causes
	if len(given) == 0 {
		c.add(Cause{Field: "members", Rule: RuleMissing})
	}
	complete := true
	for i, g := range given {
		field := func(name string) string { return "members[" + strconv.Itoa(i) + "]." + name }
		if !memberName.MatchString(g.Name) || strings.EqualFold(g.Name, MemberAll) {
			c.add(Cause{Field: field("name"), Rule: RuleBadValue, Given: g.Name})
		}
		if g.Count < 0 || g.Count > MaxMembers {
			c.add(Cause{Field: field("count"), Rule: RuleBadValue, Given: strconv.Itoa(g.Count)})
			complete = false
		}
		if len(g.Role) > 4096 {
			c.add(Cause{Field: field("role"), Rule: RuleTooLong, Size: len(g.Role), Limit: 4096})
		}
		for _, f := range []struct{ field, v string }{{"profile", g.Profile}, {"provider", g.Provider}} {
			if f.v != "" && !profileName.MatchString(f.v) {
				c.add(Cause{Field: field(f.field), Rule: RuleBadValue, Given: f.v})
			}
		}
		if g.Profile == "" && g.Provider == "" {
			c.add(Cause{Field: field("provider"), Rule: RuleMissing})
		}
		for _, f := range []struct{ field, v string }{{"model", g.Options.Model}, {"effort", g.Options.Effort}, {"mode", g.Options.Mode}, {"speed", g.Options.Speed}} {
			if len(f.v) > 256 {
				c.add(Cause{Field: field(f.field), Rule: RuleTooLong, Size: len(f.v), Limit: 256})
			}
		}
	}
	if !complete {
		return nil, c.err()
	}
	var out []Member
	seen := map[string]bool{}
	total := 0
	for i, g := range given {
		names := []string{g.Name}
		if g.Count > 1 {
			names = names[:0]
			for n := 1; n <= g.Count; n++ {
				names = append(names, g.Name+"-"+strconv.Itoa(n))
			}
		}
		// Each name is checked, also after a repeat, so the finalizer is
		// looked up among every name; a member says its first repeat.
		repeated := false
		total += len(names)
		for _, n := range names {
			if seen[strings.ToLower(n)] {
				if !repeated {
					c.add(Cause{Field: "members[" + strconv.Itoa(i) + "].name", Rule: RuleRepeated, Given: n})
				}
				repeated = true
				continue
			}
			seen[strings.ToLower(n)] = true
			out = append(out, Member{Position: len(out), Name: n, Role: g.Role, Profile: g.Profile, Provider: g.Provider, Options: g.Options})
		}
	}
	if total > MaxMembers {
		c.add(Cause{Field: "members", Rule: RuleTooMany, Size: total, Limit: MaxMembers})
	}
	at := 0
	if finalizer != "" {
		at = -1
		for i, m := range out {
			if m.Name == finalizer {
				at = i
			}
		}
		if at < 0 {
			c.add(Cause{Field: "finalizer", Rule: RuleBadValue, Given: finalizer})
		}
	}
	if err := c.err(); err != nil {
		return nil, err
	}
	out[at].Finalizer = true
	return out, nil
}

// Check refuses a swarm request as given that no rule admits, with no
// lookup: a workspace it names counts as one it joins.
func (in SwarmIn) Check() error {
	if in.Workspace != "" && in.Join == "" {
		in.Join = in.Workspace
	}
	_, err := in.check()
	return err
}

// check refuses a swarm delegation no rule admits: the shared fields as
// Delegate checks them, without per-executor fields, a context, a peer, a
// routine, a start, a session choice or a default base.
func (in SwarmIn) check() ([]Member, error) {
	d := in.Delegate
	if d.Assignee != "" || d.Receipt != nil || d.Snapshot != nil || d.Targets != nil {
		return nil, ErrInvalid
	}
	var c causes
	for _, f := range []struct {
		field, v string
		given    bool
	}{{"profile", d.Profile, d.Profile != ""}, {"provider", d.Provider, d.Provider != ""}, {"model", d.Options.Model, d.Options.Model != ""},
		{"effort", d.Options.Effort, d.Options.Effort != ""}, {"mode", d.Options.Mode, d.Options.Mode != ""}, {"speed", d.Options.Speed, d.Options.Speed != ""},
		{"contextId", d.ContextID, d.ContextID != ""}, {"to", d.To, d.To != ""}, {"routine", "", d.Routine != nil},
		{"keepSession", "", d.KeepSession != nil}, {"defaultBase", "", d.DefaultBase}, {"start", d.Start, d.Start != "" && d.Start != StartNow}} {
		c.notWith(f.given, f.field, f.v, "members")
	}
	if d.Cwd == "" {
		c.add(Cause{Field: "cwd", Rule: RuleMissing})
	}
	if err := c.err(); err != nil {
		return nil, err
	}
	// The shared fields pass Delegate's own check with a stand-in provider.
	d.Provider = "swarm"
	if _, err := d.check(); err != nil {
		return nil, err
	}
	members, err := ExpandMembers(in.Members, in.Finalizer)
	if err != nil {
		return nil, err
	}
	if in.Snapshots != nil && len(in.Snapshots) != len(members) {
		return nil, ErrInvalid
	}
	return members, nil
}

// swarmDigest identifies a swarm delegation's content as given: the shared
// fields as delegateDigest reads them, the members in order and the
// finalizer. A repeat with the same key and content returns the swarm; other
// content conflicts.
func swarmDigest(in SwarmIn) string {
	return digest(struct {
		Shared    string
		Members   []MemberIn
		Finalizer string
	}{delegateDigest(in.Delegate), in.Members, in.Finalizer})
}

// DelegateSwarm records a swarm in one transaction: the parent context and
// task (no session, executor or attempt), and for each member its context,
// session, executor handle and task, with the ordered membership, all
// before any member starts (wakes publish after the commit). Any failure
// rolls back all of it. The caller's key makes it idempotent as Delegate's:
// an exact repeat returns the same swarm, other content conflicts.
func (s *Store) DelegateSwarm(ctx context.Context, in SwarmIn) (_ Task, outcome DelegateOutcome, _ error) {
	members, err := in.check()
	if err != nil {
		return Task{}, DelegateCreated, err
	}
	sum := swarmDigest(in)
	var out Task
	var followed []string
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		id, found, err := existing(ctx, tx, in.Delegate, sum)
		if err != nil {
			return err
		}
		if id == "" {
			id, err = s.swarmTx(ctx, tx, in, members, sum, &followed)
			if err != nil {
				return err
			}
		}
		outcome = found
		out, err = load(ctx, tx, id)
		return err
	})
	if err == nil && len(followed) > 0 {
		out.Accepted = followed
	}
	return out, outcome, err
}

// ExistingSwarm returns the swarm of an earlier identical request, as
// Existing does for a task: ErrConflict for a key used for other content,
// ErrNotFound for none.
func (s *Store) ExistingSwarm(ctx context.Context, in SwarmIn) (_ Task, outcome DelegateOutcome, _ error) {
	id, outcome, err := existing(ctx, s.db, in.Delegate, swarmDigest(in))
	if err == nil && id == "" {
		err = ErrNotFound
	}
	if err != nil {
		return Task{}, DelegateCreated, err
	}
	out, err := load(ctx, s.db, id)
	return out, outcome, err
}

func (s *Store) swarmTx(ctx context.Context, tx *sql.Tx, in SwarmIn, members []Member, sum string, accepted *[]string) (string, error) {
	if err := followable(ctx, tx, in.ReferenceTaskIDs, in.Originator); err != nil {
		return "", err
	}
	if in.Name != "" && !CheckLabel(in.Name) {
		return "", ErrInvalid
	}
	// One workspace for the whole swarm: the one it joins, a new one, or
	// none.
	w, err := newWorkspaceOf(ctx, tx, in.Delegate)
	if err != nil {
		return "", err
	}
	var workspace any
	if w.ID != "" {
		workspace = w.ID
	}
	parentCtx, err := identifier("ctx_")
	if err != nil {
		return "", err
	}
	at := now()
	o := in.Origin
	if _, err := tx.ExecContext(ctx, `INSERT INTO contexts(id,originator,profile,provider,cwd,workspace_id,created_at,kind,origin_grant,origin_risky,origin_all_macs,origin_context,origin_revision)
VALUES(?,?,'','',?,?,?,'swarm',?,?,?,?,?)`, parentCtx, in.Originator, in.Cwd, workspace, at, o.Grant, o.Risky, o.Risky == "" || o.AllMacs, o.Context, o.Revision); err != nil {
		return "", err
	}
	parent, err := identifier("task_")
	if err != nil {
		return "", err
	}
	title := in.Title
	if title == "" {
		title = in.Name
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,title,state,start,options,created_at,updated_at)
VALUES(?,?,?,?,?,'',?,?,?,?,'now','{}',?,?)`, parent, parentCtx, in.Originator, in.Key, sum, in.Cwd, in.Brief, title, Submitted, at, at); err != nil {
		return "", err
	}
	for i, ref := range in.ReferenceTaskIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_references(task_id,position,reference_id) VALUES(?,?,?)`, parent, i, ref); err != nil {
			return "", err
		}
	}
	if err := event(ctx, tx, parent, "", "task.submitted", ""); err != nil {
		return "", err
	}
	// The parent keeps the brief's files for its caller's view; each
	// member gets its own uses of them and of the parent's references.
	if _, err := insertUses(ctx, tx, OwnerBrief, parent, parentCtx, in.Files, nil); err != nil {
		return "", err
	}
	names := make([]string, len(members))
	for i, m := range members {
		names[i] = m.Name
	}
	// Each member is an ordinary executor task in its own context, held by
	// the parent: its originator is the parent's id, which no agent has, so
	// no caller reads or controls it.
	for i, m := range members {
		// A member's handle is never another member's name in any case.
		d := Delegate{Originator: parent, Profile: m.Profile, Provider: m.Provider, Options: m.Options, Cwd: in.Cwd,
			RosterRepository: in.RosterRepository, Origin: in.Origin, notHandles: names}
		if in.Snapshots != nil {
			d.Snapshot = in.Snapshots[i]
		}
		c, err := s.executorContext(ctx, tx, d, w)
		if err != nil {
			return "", err
		}
		task, err := identifier("task_")
		if err != nil {
			return "", err
		}
		options, err := json.Marshal(m.Options)
		if err != nil {
			return "", err
		}
		key := memberKey(m.Name)
		if _, err := tx.ExecContext(ctx, `INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,title,state,start,options,created_at,updated_at)
VALUES(?,?,?,?,?,?,?,?,?,?,'now',?,?,?)`, task, c.ID, parent, key, digest(m), c.Profile, c.Cwd, in.Brief, m.Name, Submitted, string(options), at, at); err != nil {
			return "", err
		}
		if err := event(ctx, tx, task, "", "task.submitted", ""); err != nil {
			return "", err
		}
		if _, err := insertUses(ctx, tx, OwnerBrief, task, c.ID, in.Files, nil); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO swarm_members(parent_task,position,name,role,context_id,finalizer) VALUES(?,?,?,?,?,?)`,
			parent, m.Position, m.Name, m.Role, c.ID, m.Finalizer); err != nil {
			return "", err
		}
	}
	if err := event(ctx, tx, parent, "", "swarm.created", strconv.Itoa(len(members))+" members"); err != nil {
		return "", err
	}
	if *accepted, err = acceptFollowedUp(ctx, tx, in.Originator, "", parent); err != nil {
		return "", err
	}
	return parent, nil
}

// memberKey is a member task's request key in its parent's namespace.
func memberKey(name string) string { return "member:" + name }

// IsFinalizer reports whether context contextID is a swarm's finalizer's.
func (s *Store) IsFinalizer(ctx context.Context, contextID string) (yes bool, _ error) {
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM swarm_members WHERE context_id=? AND finalizer=1)`, contextID).Scan(&yes)
	return yes, err
}

// swarmMembersSelect is the members of the parents in a JSON list (?1),
// by parent and in order, each with its executor's handle, configuration
// and newest task. One read serves one parent (swarmOf) and many
// (SwarmRosters).
const swarmMembersSelect = `SELECT m.parent_task,m.position,m.name,m.role,m.finalizer,m.context_id,
COALESCE((SELECT handle FROM agents WHERE kind='executor' AND native_key=c.id),''),c.profile,c.provider,c.options,
COALESCE(t.id,''),COALESCE(t.state,''),COALESCE(t.reason,''),COALESCE(t.updated_at,'')
FROM swarm_members m JOIN contexts c ON c.id=m.context_id
LEFT JOIN tasks t ON t.id=(SELECT id FROM tasks WHERE context_id=c.id ORDER BY sequence DESC LIMIT 1)
WHERE m.parent_task IN (SELECT value FROM json_each(?1)) ORDER BY m.parent_task,m.position`

// swarmPublicationsSelect is the publications of the parents in a JSON
// list (?1).
const swarmPublicationsSelect = `SELECT parent_task,context_id,attempt_id,outcome,detail,created_at,accepted_at,
  COALESCE((SELECT json_extract(r.outputs,'$.verdict') FROM results r WHERE r.attempt_id=swarm_publications.attempt_id),'')
FROM swarm_publications WHERE parent_task IN (SELECT value FROM json_each(?1))`

// swarmsOf reads the swarms of the given parent tasks: each parent's
// members in order and its publication. A task that is not a swarm's
// parent has no entry.
func swarmsOf(ctx context.Context, q querier, parents []string) (map[string]*SwarmFacts, error) {
	out := map[string]*SwarmFacts{}
	if len(parents) == 0 {
		return out, nil
	}
	list := jsonList(parents)
	rows, err := q.QueryContext(ctx, swarmMembersSelect, list)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var parent, options string
		var m Member
		if err := rows.Scan(&parent, &m.Position, &m.Name, &m.Role, &m.Finalizer, &m.ContextID, &m.Handle, &m.Profile, &m.Provider, &options,
			&m.TaskID, &m.State, &m.Reason, &m.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		if err := json.Unmarshal([]byte(options), &m.Options); err != nil {
			rows.Close()
			return nil, err
		}
		f := out[parent]
		if f == nil {
			f = &SwarmFacts{}
			out[parent] = f
		}
		f.Members = append(f.Members, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	rows, err = q.QueryContext(ctx, swarmPublicationsSelect, list)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var parent string
		var p Publication
		var attempt, accepted sql.NullString
		if err := rows.Scan(&parent, &p.ContextID, &attempt, &p.Outcome, &p.Detail, &p.CreatedAt, &accepted, &p.Verdict); err != nil {
			return nil, err
		}
		p.AttemptID, p.AcceptedAt = attempt.String, accepted.String
		if f := out[parent]; f != nil {
			f.Publication = &p
		}
	}
	return out, rows.Err()
}

// swarmOf reads a parent task's members in order and its publication; nil
// for a task that is not a swarm's parent.
func swarmOf(ctx context.Context, q querier, parentID string) (*SwarmFacts, error) {
	f, err := swarmsOf(ctx, q, []string{parentID})
	if err != nil {
		return nil, err
	}
	return f[parentID], nil
}

// followable checks that originator holds each referenced task. A
// swarm's parent may be referenced: its report is its publication.
func followable(ctx context.Context, tx *sql.Tx, refs []string, originator string) error {
	for _, ref := range refs {
		if err := heldBy(ctx, tx, ref, originator); err != nil {
			return err
		}
	}
	return nil
}

// isSwarmParent reports whether the task is a swarm's parent.
func isSwarmParent(ctx context.Context, q querier, taskID string) (bool, error) {
	var yes bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM swarm_members WHERE parent_task=?)`, taskID).Scan(&yes)
	return yes, err
}

// publishSwarm commits a parent's result in tx: its publication
// (the member context it came from and that member's exact result, or a
// failure with what is known), the parent's terminal state, its event and
// its one outcome notice. The result must govern the member's task now:
// the report of the newest task of a member context of this parent, its
// current attempt's, the task ended with it; a result an attempt lost
// authority over, or a task that a newer task of its context superseded, is not one. The notice
// is the parent's own: no member attempt. A publication never changes but
// for the parent's acceptance. swarmStep decides to publish.
func publishSwarm(ctx context.Context, tx *sql.Tx, parentID, contextID, attemptID, outcome, detail string) error {
	if (outcome != "succeeded" && outcome != "failed") || (attemptID == "" && outcome != "failed") || len(detail) > 4096 {
		return ErrInvalid
	}
	var member bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM swarm_members WHERE parent_task=? AND context_id=?)`, parentID, contextID).Scan(&member); err != nil {
		return err
	}
	if !member {
		return ErrNotFound
	}
	var attempt any
	if attemptID != "" {
		var got string
		err := tx.QueryRowContext(ctx, `SELECT r.outcome FROM results r JOIN tasks t ON t.id=r.task_id AND t.current_attempt=r.attempt_id
WHERE r.attempt_id=?1 AND t.context_id=?2 AND t.state IN ('`+Completed+`','`+Failed+`')
  AND t.id=(SELECT id FROM tasks WHERE context_id=?2 ORDER BY sequence DESC LIMIT 1)`, attemptID, contextID).Scan(&got)
		if err != nil {
			return notFound(err)
		}
		if got != outcome {
			return ErrInvalid
		}
		attempt = attemptID
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO swarm_publications(parent_task,context_id,attempt_id,outcome,detail,created_at) VALUES(?,?,?,?,?,?)`,
		parentID, contextID, attempt, outcome, detail, now()); err != nil {
		return err
	}
	state := Completed
	if outcome == "failed" {
		state = Failed
	}
	if err := finish(ctx, tx, parentID, state); err != nil {
		return err
	}
	if err := event(ctx, tx, parentID, "", "swarm.published", outcome); err != nil {
		return err
	}
	return notifyDetail(ctx, tx, parentID, "", NoticeResult, "swarm:"+parentID, detail)
}

// publishedReport is a swarm parent's report: the result its publication
// names, with the parent's own acceptance; nil for none.
func publishedReport(ctx context.Context, q querier, parentID string) (*Result, error) {
	var attempt, accepted sql.NullString
	err := q.QueryRowContext(ctx, `SELECT attempt_id,accepted_at FROM swarm_publications WHERE parent_task=?`, parentID).Scan(&attempt, &accepted)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !attempt.Valid) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r, err := attemptResult(ctx, q, attempt.String)
	if r != nil {
		r.AcceptedAt = accepted.String
	}
	return r, err
}

// MemberContexts reports which of the contexts are swarm members' contexts.
func (s *Store) MemberContexts(ctx context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	err := each(s.db.QueryContext(ctx, `SELECT context_id FROM swarm_members WHERE context_id IN (SELECT value FROM json_each(?))`, jsonList(ids)))(
		func(id string) { out[id] = true })
	return out, err
}
