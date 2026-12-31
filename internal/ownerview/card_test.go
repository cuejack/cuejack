package ownerview

import (
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview/ownerviewtest"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// One function decides each card from typed facts: its face, its state and
// its words. A NOGO is not a failure in words, and queued, silent, waiting
// and working are told apart.
func TestCardOfFacts(t *testing.T) {
	at := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name               string
		f                  cardFacts
		face, state, words string
	}{
		{"approval", cardFacts{state: task.InputRequired, reason: task.ReasonApproval, wait: service.WaitOwner}, FaceApproval, CardNeeds, "needs your approval"},
		{"question", cardFacts{state: task.InputRequired, reason: task.ReasonQuestion, wait: service.WaitOwner}, FaceQuestion, CardNeeds, "asks you a question"},
		{"an owner need of a task that reported", cardFacts{state: task.Completed, reported: true, reason: task.ReasonApproval, wait: service.WaitOwner}, FaceApproval, CardNeeds, "needs your approval, reported"},
		{"uncertain", cardFacts{state: task.InputRequired, reason: task.ReasonOwnerResolution}, FaceUncertain, CardNeeds, "status unknown, needs you"},
		{"a need of no known kind", cardFacts{state: task.Working, wait: service.WaitOwner}, FaceUncertain, CardNeeds, "status unknown, needs you"},
		{"caller's approval", cardFacts{state: task.InputRequired, reason: task.ReasonApproval, wait: service.WaitCaller}, FaceAsk, CardCaller, "needs an approval, its caller decides"},
		{"caller's question after the report", cardFacts{state: task.Completed, reported: true, reason: task.ReasonQuestion, wait: service.WaitCaller}, FaceQuery, CardCaller, "asks a question, its caller decides, reported"},
		{"caller's question", cardFacts{state: task.InputRequired, reason: task.ReasonQuestion, wait: service.WaitCaller}, FaceQuery, CardCaller, "asks a question, its caller decides"},
		{"an approval of nobody known", cardFacts{state: task.InputRequired, reason: task.ReasonApproval, wait: service.WaitUnknown}, FaceResting, CardRest, "needs an approval"},
		{"a question of nobody known", cardFacts{state: task.InputRequired, reason: task.ReasonQuestion}, FaceResting, CardRest, "asks a question"},
		{"no report", cardFacts{state: task.InputRequired, reason: task.ReasonNoReport}, FaceBack, CardStall, "ended its turn without a report"},
		{"asked", cardFacts{state: task.InputRequired, reason: task.ReasonNoReport, held: true}, FaceResting, CardRest, "waits"},
		{"working", cardFacts{state: task.Working}, FaceWorking, CardLive, "working"},
		{"starting", cardFacts{state: task.Working, held: true}, FaceResting, CardRest, "waits"},
		{"stopping", cardFacts{state: task.Working, stopping: true}, FaceResting, CardStopping, "stopping"},
		{"queued", cardFacts{state: task.Submitted}, FaceQueued, CardRest, "queued"},
		{"no task yet", cardFacts{}, FaceQueued, CardRest, "queued"},
		{"reported", cardFacts{state: task.Completed, reported: true}, FaceOK, CardDone, "reported"},
		{"GO", cardFacts{state: task.Completed, reported: true, verdict: "GO"}, FaceGo, CardDone, "verdict GO"},
		{"NOGO", cardFacts{state: task.Completed, reported: true, verdict: "NOGO"}, FaceNogo, CardDone, "verdict NOGO"},
		{"failed", cardFacts{state: task.Failed}, FaceFail, CardFailed, "failed"},
		{"failed with a NOGO", cardFacts{state: task.Failed, verdict: "NOGO"}, FaceNogo, CardDone, "verdict NOGO"},
		{"failed with a GO", cardFacts{state: task.Failed, verdict: "GO"}, FaceFail, CardFailed, "failed"},
		{"canceled", cardFacts{state: task.Canceled}, FaceCanceled, CardCanceled, "canceled"},
		{"ended", cardFacts{state: task.Completed}, FaceResting, CardEnded, "ended"},
	} {
		c.f.harness = "claude"
		got := cardOf(plugins, c.f)
		if got.Face != c.face || got.State != c.state || got.Label != "Claude Code task, "+c.words || got.Silent != nil {
			t.Errorf("%s: %+v", c.name, got)
		}
		// The word beside a result is the face's, and stays beside a need.
		want := map[string]string{FaceNogo: "NOGO", FaceGo: "GO", FaceOK: "Succeeded", FaceFail: "Failed"}[c.face]
		if c.f.reported && c.f.wait != "" {
			want = "Succeeded"
		}
		if got.Result != want {
			t.Errorf("%s: the word %q, want %q", c.name, got.Result, want)
		}
	}
	quiet := cardOf(plugins, cardFacts{state: task.Working, name: "port", activeAt: at})
	if s := quiet.Silent; s == nil || s.At != "2026-11-03T10:10:00Z" || s.Face != FaceSilent || s.Urgency >= quiet.Urgency || s.Label != "port task, working, silent" {
		t.Fatalf("a card at work turns silent by its value: %+v %+v", quiet, s)
	}
}

// A request that needs the owner makes its task's row and card a need also
// while the task's state still says that it works.
func TestOwnerNeedOfAWorkingTask(t *testing.T) {
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	s := ownerviewtest.Home(now)
	s.Approvals = append(s.Approvals, service.StatusApproval{ID: "apr_w", TaskID: "s1", Summary: "Run make", OwnerOnly: true})
	for _, r := range homeCards(t, ShapeAt(plugins, s, true, now))["wsp_2"].Rows {
		if r.TaskID == "s1" && (r.Card.Face != FaceApproval || !r.NeedsOwner() || r.Line != "Run make" || r.Need.ID != "apr_w" || r.Clock != "") {
			t.Fatalf("%+v, card %+v", r, r.Card)
		}
	}
}

// A row's card, line and action are of the one request that its task waits by,
// whatever kind the task's reason names and whatever request comes last.
func TestRowIsOfOneRequest(t *testing.T) {
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	s := ownerviewtest.Home(now) // s3's reason is approval
	at := func(m int) string { return now.Add(time.Duration(m) * time.Minute).Format(time.RFC3339Nano) }
	once := func(id, text string, owner bool, m int) service.StatusApproval {
		return service.StatusApproval{ID: id, TaskID: "s3", Summary: text, Escalated: owner, OwnerOnly: owner, AgentAnswers: true, CreatedAt: at(m), Options: []service.StatusOption{{ID: id + "_yes", Kind: "allow_once"}}}
	}
	link := service.StatusQuestion{ID: "q_link", TaskID: "s3", Mode: "url", Summary: "Visit to confirm", CreatedAt: at(9)}
	for _, c := range []struct {
		name           string
		approvals      []service.StatusApproval
		questions      []service.StatusQuestion
		face, line, id string
	}{
		{"the caller's approval, the owner's question", []service.StatusApproval{once("a1", "One", false, 1)}, []service.StatusQuestion{link}, FaceQuestion, "Visit to confirm", "q_link"},
		{"two approvals, the owner's first", []service.StatusApproval{once("a1", "One", true, 1), once("a2", "Two", false, 2)}, nil, FaceApproval, "One", "a1"},
		{"two approvals, the owner's last", []service.StatusApproval{once("a1", "One", false, 1), once("a2", "Two", true, 2)}, nil, FaceApproval, "Two", "a2"},
		{"two of the caller's: the oldest", []service.StatusApproval{once("a1", "One", false, 1), once("a2", "Two", false, 2)}, nil, FaceAsk, "One", "a1"},
	} {
		s.Approvals, s.Questions = c.approvals, c.questions
		for _, r := range homeCards(t, ShapeAt(plugins, s, true, now))["wsp_2"].Rows {
			if r.TaskID != "s3" {
				continue
			}
			if n := r.Need; r.Card.Face != c.face || r.Line != c.line || n.Card.Face != c.face || n.Line != c.line || n.ID != c.id || (n.Kind == "question") != (c.face == FaceQuestion) {
				t.Errorf("%s: %+v, card %+v", c.name, r, r.Card)
			}
		}
	}
}

// A chain link says whether an open task runs or waits, as the task's card
// says it; a failed task's report is no plain paper.
func TestLinkCards(t *testing.T) {
	for _, c := range []struct {
		l           service.StatusLink
		listed      *TaskCard
		face, label string
	}{
		{service.StatusLink{State: task.Submitted}, nil, FaceQueued, "queued"},
		{service.StatusLink{State: task.InputRequired, Reason: task.ReasonApproval}, nil, FaceResting, "waits"},
		{service.StatusLink{State: task.Working}, nil, FaceWorking, "working"},
		{service.StatusLink{State: task.Working}, &TaskCard{State: CardLive}, FaceWorking, "working"},
		{service.StatusLink{State: task.Working}, &TaskCard{State: CardRest}, FaceResting, "waits"},
		{service.StatusLink{State: task.Completed, Reported: true, Verdict: "GO"}, nil, FaceGo, "verdict GO"},
		{service.StatusLink{State: task.Failed, Reported: true}, nil, FaceFail, "failed"},
		{service.StatusLink{State: task.Failed, Reported: true, Verdict: "NOGO"}, nil, FaceNogo, "verdict NOGO"},
		{service.StatusLink{State: task.Canceled}, nil, FaceCanceled, "canceled"},
		{service.StatusLink{State: task.Completed}, nil, FaceResting, "ended"},
	} {
		if got := linkCard(c.l, c.listed); got.Face != c.face || got.Label != c.label || got.Open == task.Terminal(c.l.State) {
			t.Errorf("%+v: %+v", c.l, got)
		}
	}
}

// The words beside a card say what the card says: a chain's link of a task
// that waits does not run, and a swarm that failed without a report has a
// failed finalizer, however that one ended.
func TestWordsAgreeWithTheirCards(t *testing.T) {
	now := time.Now()
	links := map[string]string{}
	for _, l := range homeCards(t, ShapeAt(plugins, ownerviewtest.AskChain(now), true, now))["wsp_ask"].Chain {
		links[l.TaskID] = l.Card.Face
	}
	if links["task_w"] != FaceResting || links["task_i"] != FaceResting || links["task_a"] != FaceResting || links["task_rev"] != FaceQueued {
		t.Errorf("the chain of tasks that wait: %v", links)
	}
	s := ownerviewtest.Swarms(now)
	for i, want := range map[int]string{0: FaceWorking, 1: FaceWorking, 2: FaceResting, 4: FaceOK} {
		if got := ShapeAt(plugins, s, true, now).Presentation.Repositories[0].Workspaces[i].Card.Chain[0].Card.Face; got != want {
			t.Errorf("swarm %d's link: %s, want %s", i, got, want)
		}
	}
	s.Repositories[0].Workspaces[5].Swarms[0].Members[0].State = task.Canceled
	if c := ShapeAt(plugins, s, true, now).Presentation.Repositories[0].Workspaces[5].Swarms[0].Members[0].Card; c.Face != FaceFail {
		t.Errorf("the finalizer of a failed swarm: %+v", c)
	}
}
