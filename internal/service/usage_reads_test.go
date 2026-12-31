package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// usageStub declares what its synthetic turns do not hold. The fixture
// reported stores that declaration with each row, as the executor's
// import does; the read takes notCounted from the stored value.
type usageStub struct{}

func (usageStub) Name() string                             { return "fake" }
func (usageStub) Kind() harness.Kind                       { return harness.Pull }
func (usageStub) CheckAddress(json.RawMessage) error       { return nil }
func (usageStub) UsageProjection() harness.UsageProjection { return harness.UsageProjection{} }
func (usageStub) UsageReports() harness.UsageDeclaration {
	return harness.UsageDeclaration{NotCounted: []string{harness.NotCountedAfterTurn}}
}
func (usageStub) DecodeTurnUsage(harness.TurnEnvelope, []harness.UsageValue) harness.TurnUsage {
	return harness.TurnUsage{}
}

func openTokenUsage(t *testing.T) (*Service, *task.Store) {
	t.Helper()
	return tokenUsageOn(t, openFresh(t))
}

// tokenUsageOn is openTokenUsage on ledger s.
func tokenUsageOn(t *testing.T, s *task.Store) (*Service, *task.Store) {
	t.Helper()
	plugins, err := newRegistry(stubPlugin{}, usageStub{})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(s, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), plugins)
	// The tests' days do not follow the zone of the computer that runs
	// them.
	if err := svc.SetLocalZone("UTC"); err != nil {
		t.Fatal(err)
	}
	return svc, s
}

func tokenCount(state string, n int64) harness.TokenCount {
	return harness.TokenCount{State: state, Value: n}
}

// row is a synthetic token row: input and output reported, cache read
// unreadable, cache write 0, reasoning not given.
func row(model string, in, out int64) harness.ModelUsage {
	return harness.ModelUsage{Model: model, ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn,
		Input: tokenCount(harness.TokensReported, in), Output: tokenCount(harness.TokensReported, out), CacheRead: tokenCount(harness.TokensUnreadable, 0),
		CacheWrite: tokenCount(harness.TokensReported, 0), Reasoning: tokenCount(harness.TokensNotGiven, 0)}
}

func reported(rows ...harness.ModelUsage) *task.ObservedUsage {
	declared := usageStub{}.UsageReports().Recorded()
	return &task.ObservedUsage{State: task.UsageReported, Provider: "fake", Declared: &declared, TurnUsage: harness.TurnUsage{Decoder: "fake.1",
		Source: harness.SourceModelUsage, Models: rows}}
}

// usageTurn runs one prompted turn of tk that ends with usage u; with
// recovered, the turn ends by recovery and has no turn end.
func usageTurn(t *testing.T, s *task.Store, tk Task, u *task.ObservedUsage, recovered bool) {
	t.Helper()
	usageTurnAt(t, s, tk, 1, u, recovered)
}

// usageTurnAt runs the session's host turn n (each turn takes two journal
// entries).
func usageTurnAt(t *testing.T, s *task.Store, tk Task, n int, u *task.ObservedUsage, recovered bool) {
	t.Helper()
	ctx := context.Background()
	c, err := s.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	s.SetIncarnation(ctx, c.SessionID, "inc_"+tk.ID)
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	end := task.Observation{Kind: task.ObsTurnEnd, Turn: n, StopReason: "end_turn", Usage: u}
	if recovered {
		end = task.Observation{Kind: task.ObsRecovery, AttemptID: a.ID, Verdict: task.PhaseInterrupted}
	}
	from := int64(2 * (n - 1))
	end.Seq = from + 2
	if err := s.Import(ctx, c.SessionID, from, from+2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: n, Seq: from + 1}, end}); err != nil {
		t.Fatal(err)
	}
}

func TestUsageScope(t *testing.T) {
	t.Parallel()
	svc, s := openTokenUsage(t)
	ctx := context.Background()
	mine, theirs := delegate(t, svc, "me", "k1"), delegate(t, svc, "other", "k2")
	usageTurn(t, s, mine, reported(row("model-a", 10, 20)), false)
	usageTurn(t, s, theirs, reported(row("model-a", 1, 2)), false)

	own, err := svc.Usage(ctx, Owner, UsageQuery{})
	if err != nil || own.Total.Records != 2 || *own.Total.Input.Tokens != 11 {
		t.Fatalf("owner = %+v, %v", own.Total, err)
	}
	me, err := svc.Usage(ctx, Agent, UsageQuery{Originator: "me"})
	if err != nil || me.Total.Records != 1 || *me.Total.Input.Tokens != 10 || *me.Total.Output.Tokens != 20 {
		t.Fatalf("me = %+v, %v", me.Total, err)
	}
	if m := me.Machines[0]; m.ItemsSince != "" || m.Loss != nil || len(m.Ranges) != 3 {
		t.Fatalf("an agent's read states the sessions' items: %+v", m)
	}
	if _, err := svc.Usage(ctx, Agent, UsageQuery{}); !isCode(err, InvalidArgument) {
		t.Fatalf("an agent without its originator: %v", err)
	}
	// The originator's task view, and no other.
	d, err := svc.Task(ctx, Agent, mine.ID, TaskQuery{Originator: "me"})
	if err != nil || d.Usage == nil || d.Usage.Total.Records != 1 || *d.Usage.Total.Input.Tokens != 10 || d.Usage.Groups != nil {
		t.Fatalf("task view usage = %+v, %v", d.Usage, err)
	}
	if len(d.Attempts) != 1 || d.Attempts[0].Usage != nil {
		t.Fatalf("an agent's view has per-turn rows: %+v", d.Attempts)
	}
	if _, err := svc.Task(ctx, Agent, mine.ID, TaskQuery{Originator: "other"}); err == nil {
		t.Fatal("another originator read the task")
	}
	// The owner's view has the rows and the same total.
	if o, err := svc.Task(ctx, Owner, mine.ID, TaskQuery{}); err != nil || o.Usage == nil || o.Usage.Total.Records != 1 ||
		*o.Usage.Total.Input.Tokens != 10 || len(o.Attempts[0].Usage) != 1 {
		t.Fatalf("owner's view = %+v %+v, %v", o.Usage, o.Attempts, err)
	}
	// A paired machine's read of the task it delegated here has none.
	link := task.LinkOriginator("grant_1")
	if _, _, err := s.Delegate(ctx, task.Delegate{Originator: link, Key: "fwd_1", Profile: "fake", Brief: "b", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	linked, _, err := s.List(ctx, task.TaskFilter{Originator: link})
	if err != nil || len(linked) != 1 {
		t.Fatal(linked, err)
	}
	if d, err := svc.Task(ctx, Agent, linked[0].ID, TaskQuery{Originator: link}); err != nil || d.Usage != nil {
		t.Fatalf("a link read = %+v, %v", d.Usage, err)
	}
	// A claim moves the task's usage to its new holder.
	if _, err := svc.Claim(ctx, Agent, ClaimRequest{Originator: "next", TaskIDs: []string{mine.ID}}); err != nil {
		t.Fatal(err)
	}
	if me, _ = svc.Usage(ctx, Agent, UsageQuery{Originator: "me"}); me.Total.Records != 0 || me.Total.Input.Tokens != nil {
		t.Fatalf("the old holder = %+v", me.Total)
	}
	if next, _ := svc.Usage(ctx, Agent, UsageQuery{Originator: "next"}); next.Total.Records != 1 {
		t.Fatalf("the new holder = %+v", next.Total)
	}
}

func TestUsageAnswer(t *testing.T) {
	t.Parallel()
	svc, s := openTokenUsage(t)
	ctx := context.Background()
	if a, err := svc.Usage(ctx, Owner, UsageQuery{}); err != nil || a.Total.Records != 0 || a.Total.Input.Tokens != nil ||
		len(a.Machines) != 1 || a.Machines[0].CapturedSince == "" || a.Machines[0].Coverage != UsageCoveragePartial {
		t.Fatalf("empty = %+v, %v", a, err)
	}
	two := reported(row("model-a", 10, 20), row("model-b", 5, 5))
	two.Partial, two.Caveat = harness.PartialSubagents, harness.CaveatZeroOrMissing
	usageTurn(t, s, delegate(t, svc, "me", "k1"), two, false)
	fallback := reported(row("model-a", 1, 1))
	fallback.Models[0].ModelFrom = harness.ModelFromTurnEnd
	usageTurn(t, s, delegate(t, svc, "me", "k2"), fallback, false)
	usageTurn(t, s, delegate(t, svc, "me", "k3"), &task.ObservedUsage{State: task.UsageAbsent, Provider: "fake"}, false)
	usageTurn(t, s, delegate(t, svc, "me", "k4"), nil, false)
	usageTurn(t, s, delegate(t, svc, "me", "k5"), nil, true)

	a, err := svc.Usage(ctx, Owner, UsageQuery{By: UsageByModel})
	if err != nil {
		t.Fatal(err)
	}
	tt := a.Total
	if tt.Records != 5 || *tt.Input.Tokens != 16 || *tt.Output.Tokens != 26 || tt.CacheRead.Tokens != nil || tt.CacheRead.Incomplete != 3 ||
		*tt.CacheWrite.Tokens != 0 || tt.Reasoning.Tokens != nil || tt.Reasoning.NotGiven != 3 || tt.PartialRecords[harness.PartialSubagents] != 1 ||
		tt.Caveats[harness.CaveatZeroOrMissing] != 1 || tt.FallbackModelRecords != 1 || len(tt.UnknownRecords) != 3 ||
		tt.UnknownRecords[task.UsageRecovered] != 1 || tt.UnknownRecords[task.UsageNotCaptured] != 1 || tt.UnknownRecords[task.UsageAbsent] != 1 {
		t.Fatalf("total = %+v", tt)
	}
	// By model: the two-model turn is in both groups; tokens add up, turns
	// do not; the turns without rows are in the "" group.
	byKey := map[string]UsageGroup{}
	for _, g := range a.Groups {
		byKey[g.Key] = g
	}
	if len(a.Groups) != 3 || byKey["model-a"].Records != 2 || *byKey["model-a"].Input.Tokens != 11 || byKey["model-b"].Records != 1 ||
		byKey[""].Records != 3 || byKey[""].Input.Tokens != nil || a.Rest != nil || a.GroupsCut != nil {
		t.Fatalf("groups = %+v", a.Groups)
	}
	// The two reported turns name the stored declaration; the three
	// others (no row, or a row whose fixture stated none) name none.
	if len(a.NotCounted) != 1 || a.NotCounted[0].Source != harness.NotCountedAfterTurn || a.NotCounted[0].Harness != "fake" ||
		*a.NotCounted[0].Records != 2 || a.Declared.Records != 2 || a.Declared.NotRecorded != 3 {
		t.Fatalf("notCounted = %+v, declared %+v", a.NotCounted, a.Declared)
	}
	m := a.Machines[0]
	id, _ := s.Identity(ctx)
	if m.ID != id.MachineID || m.State != "answered" || m.CapturedSince == "" || m.Coverage != UsageCoveragePartial || m.AsOf == "" {
		t.Fatalf("machine = %+v", m)
	}
	raw, _ := json.Marshal(a.Total)
	if !strings.Contains(string(raw), `"reasoning":{"tokens":null,"partial":true,"incomplete":0,"notGiven":3}`) {
		t.Fatalf("an unreported kind is not null: %s", raw)
	}
	// A range from now on is not clipped and holds no turn.
	later, err := svc.Usage(ctx, Owner, UsageQuery{Since: "2999-01-01T00:00:00Z"})
	if err != nil || later.Machines[0].Coverage != UsageCoveragePartial || later.Machines[0].ItemsSince != "" || later.Total.Records != 0 {
		t.Fatalf("later = %+v, %v", later, err)
	}
	if week, err := svc.Usage(ctx, Owner, UsageQuery{Since: "7d", By: UsageByDay}); err != nil || week.Total.Records != 5 || len(week.Groups) != 1 {
		t.Fatalf("7d by day = %+v, %v", week, err)
	}
	for _, q := range []UsageQuery{{By: "week"}, {Limit: 5}, {By: UsageByTask, Limit: 201}, {Since: "yesterday"},
		{Since: "2026-01-02T00:00:00Z", Until: "2026-01-01T00:00:00Z"}} {
		if _, err := svc.Usage(ctx, Owner, q); !isCode(err, InvalidArgument) {
			t.Fatalf("%+v: %v", q, err)
		}
	}
}

func TestUsageReadBounds(t *testing.T) {
	t.Parallel()
	svc, s := openTokenUsage(t)
	ctx := context.Background()
	for i := range 6 {
		usageTurn(t, s, delegate(t, svc, "me", fmt.Sprint("k", i)), reported(row("model-a", int64(i+1), 1)), false)
	}
	a, err := svc.Usage(ctx, Owner, UsageQuery{By: UsageByTask, Limit: 3})
	if err != nil || len(a.Groups) != 3 || a.GroupsCut == nil || !reflect.DeepEqual(*a.GroupsCut, UsageCut{Shown: 3, Of: 6, Reason: "limit", Kept: "largest"}) ||
		a.Rest == nil || a.Rest.Records != 3 || *a.Groups[0].Input.Tokens != 6 {
		t.Fatalf("limit 3 = %+v %+v, %v", a.GroupsCut, a.Rest, err)
	}
	// Without a limit, 50 groups (the read passes its limit to boundGroups).
	many := UsageAnswer{By: UsageByTask, Groups: []UsageGroup{}, NotCounted: []NotCounted{}}
	for i := range 55 {
		n := int64(i + 1)
		g := UsageGroup{Key: fmt.Sprint("task", i), UsageSum: UsageSum{Records: 1}}
		g.Input.Tokens = &n
		many.Total.merge(g.UsageSum)
		many.Groups = append(many.Groups, g)
	}
	boundGroups(&many, 0, UsageAnswerMax, usageSize)
	if len(many.Groups) != 50 || many.GroupsCut == nil || !reflect.DeepEqual(*many.GroupsCut, UsageCut{Shown: 50, Of: 55, Reason: "limit", Kept: "largest"}) ||
		many.Rest == nil || many.Rest.Records != 5 || *many.Groups[0].Input.Tokens != 55 {
		t.Fatalf("default = %+v %+v", many.GroupsCut, many.Rest)
	}
	// The size bound, on groups with long keys.
	big := UsageAnswer{By: UsageByRepository, Groups: []UsageGroup{}, NotCounted: []NotCounted{}}
	for i := range UsageGroupsMax {
		n := int64(i + 1)
		g := UsageGroup{Key: fmt.Sprintf("/%04d/", i) + strings.Repeat("r", 4000), UsageSum: UsageSum{Records: 1}}
		g.Input.Tokens = &n
		big.Total.merge(g.UsageSum)
		big.Groups = append(big.Groups, g)
	}
	total := big.Total
	boundGroups(&big, UsageGroupsMax, UsageAnswerMax, usageSize)
	if size := usageSize(big); size > UsageAnswerMax || big.GroupsCut == nil || big.GroupsCut.Reason != "size" || big.GroupsCut.Of != UsageGroupsMax {
		t.Fatalf("size %d, cut %+v", size, big.GroupsCut)
	}
	sum := *big.Rest
	for _, g := range big.Groups {
		sum.merge(g.UsageSum)
	}
	if fmt.Sprint(big.Total) != fmt.Sprint(total) || *sum.Input.Tokens != *total.Input.Tokens || sum.Records != total.Records {
		t.Fatalf("total %+v, groups and rest %+v", big.Total, sum)
	}
}

func isCode(err error, code Code) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// claimOnPrewake claims a task to another originator and imports that
// holder's turn at the point where a task read pre-wakes: after the read's
// holder check, before its usage.
type claimOnPrewake struct {
	t     *testing.T
	s     *task.Store
	tk    Task
	to    string
	fired bool
}

func (c *claimOnPrewake) Asleep(string) bool                     { return false }
func (c *claimOnPrewake) Awake(string) *host.AwakeReason         { return nil }
func (c *claimOnPrewake) Prewakes() map[string]host.PrewakeCount { return nil }
func (c *claimOnPrewake) Prewake(string, string) {
	if c.fired {
		return
	}
	c.fired = true
	ctx := context.Background()
	if _, err := c.s.Claim(ctx, c.to, []string{c.tk.ID}); err != nil {
		c.t.Fatal(err)
	}
	if _, _, err := c.s.Message(ctx, task.MessageIn{Originator: c.to, TaskID: c.tk.ID, Key: "next", Text: "go on", WhenBusy: task.FollowUp}); err != nil {
		c.t.Fatal(err)
	}
	usageTurnAt(c.t, c.s, c.tk, 2, reported(row("model-b", 99, 7)), false)
}

// A claim lands between the view's holder check and its usage read.
func TestTaskUsageUnderItsHolder(t *testing.T) {
	t.Parallel()
	svc, s := openTokenUsage(t)
	ctx := context.Background()
	tk := delegate(t, svc, "a", "k1")
	usageTurn(t, s, tk, reported(row("model-a", 10, 20)), false)
	svc.SetSleepers(&claimOnPrewake{t: t, s: s, tk: tk, to: "b"})
	d, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "a", Prewake: true})
	if err != nil {
		t.Fatal(err)
	}
	if d.Usage == nil || d.Usage.Total.Records != 0 || d.Usage.Total.Input.Tokens != nil {
		t.Fatalf("the old holder's view has %+v", d.Usage)
	}
	if mine, _ := svc.Usage(ctx, Agent, UsageQuery{Originator: "a"}); mine.Total.Records != 0 {
		t.Fatalf("the old holder's read = %+v", mine.Total)
	}
	b, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "b"})
	if err != nil || b.Usage == nil || b.Usage.Total.Records != 2 || *b.Usage.Total.Input.Tokens != 109 {
		t.Fatalf("the new holder's view = %+v, %v", b.Usage, err)
	}
}

func TestUsageCoverage(t *testing.T) {
	t.Parallel()
	svc, s := openTokenUsage(t)
	ctx := context.Background()
	usageTurn(t, s, delegate(t, svc, "me", "k1"), nil, true) // recovered, no usage row in the ledger
	a, err := svc.Usage(ctx, Owner, UsageQuery{})
	if err != nil || a.Total.Records != 1 || a.Total.UnknownRecords[task.UsageRecovered] != 1 {
		t.Fatalf("a recovery-only ledger = %+v, %v", a.Total, err)
	}
	m := a.Machines[0]
	if m.CapturedSince == "" || m.Coverage != UsageCoveragePartial ||
		len(m.Ranges) != 3 || m.Ranges[0] != (UsageRange{Source: UsageSourceTurnRows}) ||
		m.Ranges[1] != (UsageRange{Source: UsageSourceRecovered, Since: m.CapturedSince}) ||
		m.Ranges[2] != (UsageRange{Source: NotCountedRemoteDelegations}) {
		t.Fatalf("machine = %+v", m)
	}
	since := m.CapturedSince
	// No session reported an item: the usage of sessions is not known,
	// so the owner's read stays partial.
	if b, err := svc.Usage(ctx, Owner, UsageQuery{Since: since}); err != nil || b.Machines[0].Coverage != UsageCoveragePartial || b.Total.UnknownRecords[task.UsageRecovered] != 1 {
		t.Fatalf("from the capture start = %+v %+v, %v", b.Machines[0], b.Total, err)
	}
	// Before the capture start: recovered turns have an empty range there.
	if c, err := svc.Usage(ctx, Owner, UsageQuery{Until: since}); err != nil || c.Machines[0].Coverage != UsageCoveragePartial ||
		c.Total.Records != 0 || c.Machines[0].Ranges[1] != (UsageRange{Source: UsageSourceRecovered, Since: since, Until: since}) {
		t.Fatalf("before the capture start = %+v %+v, %v", c.Machines[0], c.Total, err)
	}
}

// A task view's attempts, their usage rows and its usage total are one
// snapshot: a turn end that another connection commits between the rows
// and the total is in neither.
func TestTaskViewUsageIsOneSnapshot(t *testing.T) {
	svc, writer := executorSnapshotFixture(t)
	ctx := context.Background()
	for i, role := range []Role{Owner, Agent} {
		tk := delegate(t, svc, "a", fmt.Sprint("k", i))
		ses := started(t, writer, tk)
		commits := 0
		svc.afterTaskRows = func() {
			if commits++; commits == 1 {
				ses.add(task.Observation{Kind: task.ObsTurnEnd, Seq: ses.cursor + 1, StopReason: "end_turn", Usage: reported(row("model-a", 10, 20))})
			}
		}
		q := TaskQuery{}
		if role == Agent {
			q.Originator = "a"
		}
		d, err := svc.Task(ctx, role, tk.ID, q)
		if err != nil || d.Usage == nil || commits != 1 || len(d.Attempts) != 1 {
			t.Fatalf("%v: %+v %+v, %v", role, d.Attempts, d.Usage, err)
		}
		a := d.Attempts[0]
		running := slices.ContainsFunc(d.Usage.NotCounted, func(n NotCounted) bool { return n.Source == NotCountedRunningTurns && *n.Records == 1 })
		if a.Phase != task.PhaseRunning || a.Usage != nil || d.Usage.Total.Records != 0 || !running {
			t.Fatalf("%v: the view mixes snapshots: attempt %+v, total %+v, notCounted %+v", role, a, d.Usage.Total, d.Usage.NotCounted)
		}
		svc.afterTaskRows = nil
		d, err = svc.Task(ctx, Owner, tk.ID, TaskQuery{})
		if err != nil || d.Attempts[0].Phase != task.PhaseEnded || len(d.Attempts[0].Usage) != 1 || d.Usage.Total.Records != 1 {
			t.Fatalf("%v: after the turn end: %+v %+v, %v", role, d.Attempts, d.Usage, err)
		}
	}
}
