package ownerview

import (
	"cmp"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The task card: what a card shows is
// decided here once, by cardOf, from the typed facts of one read of its
// task. A page draws the value and infers nothing.

// Faces of a card: the names of the drawings (appkit/card_table.go).
const (
	FaceApproval  = attention.FaceApproval
	FaceQuestion  = attention.FaceQuestion
	FaceUncertain = attention.FaceUncertain
	FaceAsk       = "ask"
	FaceQuery     = "query"
	FaceFail      = "fail"
	FaceNogo      = "nogo"
	FaceGo        = "go"
	FaceOK        = "ok"
	FaceBack      = "back"
	FaceSilent    = "silent"
	FaceWorking   = "working"
	FaceResting   = "resting"
	FaceQueued    = "queued"
	FaceCanceled  = "canceled"
)

// States of a card: how it moves (a need hops, a card at work breathes, a
// result turns up) and which words stand beside it.
const (
	CardNeeds    = "needs"    // the owner must act
	CardCaller   = "caller"   // its caller decides
	CardStall    = "stall"    // its turn ended without a report
	CardDone     = "done"     // it reported, whatever the verdict
	CardFailed   = "fail"     // it failed
	CardLive     = "live"     // it works
	CardStopping = "stopping" // its swarm ends and it has not stopped
	CardRest     = "rest"     // it waits
	CardCanceled = "canceled"
	CardEnded    = "ended" // over, with no result of its own to show
)

// TaskCard is one task's card as every place draws it: its face, its state,
// the harness whose logo it bears (Name's initial stands in for a harness
// without one), a finalizer's rim, its place among other cards (Urgency, 0
// first) and what VoiceOver says.
type TaskCard struct {
	Face      string `json:"face"`
	State     string `json:"state"`
	Harness   string `json:"harness,omitempty"`
	Name      string `json:"name,omitempty"`
	Finalizer bool   `json:"finalizer,omitempty"`
	Urgency   int    `json:"urgency"`
	Label     string `json:"label"`
	// Result is the word of the task's result, which stands beside the card,
	// also beside a need: the verdict (GO, NOGO), else Succeeded or Failed.
	Result string `json:"result,omitempty"`
	// Open: the task has not ended, so its stop can be asked for.
	Open bool `json:"open,omitempty"`
	// Silent is, on a card at work, what it shows from a time on when
	// nothing happens before: a client's clock moves it without a new read.
	Silent *CardLater `json:"silent,omitempty"`
}

// CardLater is a card's face, place and words from At on.
type CardLater struct {
	At      string `json:"at"`
	Face    string `json:"face"`
	Urgency int    `json:"urgency"`
	Label   string `json:"label"`
}

// TaskNeed is what a task waits for, as every place shows it beside the task's
// card: the request's own card, who decides it (For: service.WaitOwner,
// WaitCaller or WaitUnknown), its kind and id (an attention kind), its words
// and what it asks. Action is the word of the button that opens it, absent when
// the read does not have the request. Command is, for work that no host can
// resolve, what the owner runs on the task's Mac to end the task.
type TaskNeed struct {
	Card TaskCard `json:"card"`
	For  string   `json:"for"`
	Kind string   `json:"kind"`
	ID   string   `json:"id,omitempty"`
	// Word names the request ("Approval"); Asks says it after a name
	// ("needs approval").
	Word   string `json:"word"`
	Asks   string `json:"asks"`
	Line   string `json:"line,omitempty"`
	Action string `json:"action,omitempty"`

	Command string `json:"command,omitempty"`
}

// needWords are a need's kind, words and action by the reason of its wait.
var needWords = map[string]TaskNeed{
	task.ReasonApproval:        {Kind: attention.Approval, Word: "Approval", Asks: "needs approval", Action: "Review"},
	task.ReasonQuestion:        {Kind: attention.Question, Word: "Question", Asks: "needs an answer", Action: "Answer"},
	task.ReasonOwnerResolution: {Kind: attention.Resolve, Word: "Status unknown", Asks: "status unknown", Action: "Resolve"},
}

// NeedWords says a need after a name, by its card's face: "asks a question".
func NeedWords(face string) string {
	switch face {
	case FaceQuestion:
		return looks[lookOpenQuestion].words
	case FaceUncertain:
		return needWords[task.ReasonOwnerResolution].Asks
	}
	return needWords[task.ReasonApproval].Asks
}

// silentAfter is how long a task at work shows no activity before it is
// silent; the clients' row clocks use the same time (ClockLive).
const silentAfter = 10 * time.Minute

// look is one way a card can look; looks lists them, the most urgent first:
// what the owner must do, what went wrong, what is there to see, what runs,
// what waits, what is over.
type look int

const (
	lookApproval look = iota
	lookQuestion
	lookUncertain
	lookFail
	lookNogo
	lookBack
	lookGo
	lookOK
	lookAsk
	lookQuery
	lookSilent
	lookWorking
	lookOpenApproval
	lookOpenQuestion
	lookResting
	lookStopping
	lookQueued
	lookCanceled
	lookEnded
)

var looks = [...]struct{ face, state, words, result string }{
	lookApproval:  {FaceApproval, CardNeeds, "needs your approval", ""},
	lookQuestion:  {FaceQuestion, CardNeeds, "asks you a question", ""},
	lookUncertain: {FaceUncertain, CardNeeds, "status unknown, needs you", ""},
	lookFail:      {FaceFail, CardFailed, "failed", "Failed"},
	lookNogo:      {FaceNogo, CardDone, "verdict NOGO", VerdictNogo},
	lookBack:      {FaceBack, CardStall, "ended its turn without a report", ""},
	lookGo:        {FaceGo, CardDone, "verdict GO", VerdictGo},
	lookOK:        {FaceOK, CardDone, "reported", "Succeeded"},
	lookAsk:       {FaceAsk, CardCaller, "needs an approval, its caller decides", ""},
	lookQuery:     {FaceQuery, CardCaller, "asks a question, its caller decides", ""},
	lookSilent:    {FaceSilent, CardLive, "working, silent", ""},
	lookWorking:   {FaceWorking, CardLive, "working", ""},
	// Who decides is not known: the words claim nobody.
	lookOpenApproval: {FaceResting, CardRest, "needs an approval", ""},
	lookOpenQuestion: {FaceResting, CardRest, "asks a question", ""},
	lookResting:      {FaceResting, CardRest, "waits", ""},
	lookStopping:     {FaceResting, CardStopping, "stopping", ""},
	lookQueued:       {FaceQueued, CardRest, "queued", ""},
	lookCanceled:     {FaceCanceled, CardCanceled, "canceled", ""},
	lookEnded:        {FaceResting, CardEnded, "ended", ""},
}

// A reported card's review verdict: GO, NOGO, or none (a report without
// one), as the task row has it.
const (
	VerdictNone = ""
	VerdictGo   = "GO"
	VerdictNogo = "NOGO"
)

// resultLook is a finished task's look: a NOGO is its verdict, also when the
// task failed too.
func resultLook(verdict string, failed bool) look {
	switch {
	case verdict == VerdictNogo:
		return lookNogo
	case failed:
		return lookFail
	case verdict == VerdictGo:
		return lookGo
	}
	return lookOK
}

// ResultFace is the face a report's card turns to: the island's and the
// strip's plays ask it, as cardOf does.
func ResultFace(verdict string, failed bool) string { return looks[resultLook(verdict, failed)].face }

// cardFacts are what one read says of a task, for its card.
type cardFacts struct {
	harness, name string
	finalizer     bool
	// state and reason are the ledger's; "" is a member with no task yet.
	state, reason string
	// wait is whom it waits for: WaitOwner, WaitCaller, else not known. A
	// request that waits stands before a result.
	wait string
	// reported: it has a report, whose verdict is verdict.
	reported bool
	verdict  string
	// held: it works in the ledger, and its executor starts, asked or is
	// idle. stopping: its swarm ends.
	held, stopping bool
	// activeAt is its last activity; zero when not known.
	activeAt time.Time
}

// over is the look of a task that ended; false for an open one.
func (f cardFacts) over() (look, bool) {
	switch {
	case f.state == task.Canceled || f.state == task.Rejected:
		return lookCanceled, true
	case f.state == task.Failed || f.state == task.Completed && f.reported:
		return resultLook(f.verdict, f.state == task.Failed), true
	}
	return lookEnded, f.state == task.Completed
}

func (f cardFacts) look() look {
	over, ended := f.over()
	if f.wait == service.WaitOwner || !ended && f.reason == task.ReasonOwnerResolution {
		switch f.reason {
		case task.ReasonApproval:
			return lookApproval
		case task.ReasonQuestion:
			return lookQuestion
		}
		return lookUncertain
	}
	ask, asks := map[string]look{task.ReasonApproval: lookAsk, task.ReasonQuestion: lookQuery}[f.reason]
	asks = asks && f.wait == service.WaitCaller
	switch {
	case ended && !asks:
		return over
	case ended:
		return ask
	case f.stopping:
		return lookStopping
	case f.state == "" || f.state == task.Submitted:
		return lookQueued
	case f.state == task.Working && !f.held:
		return lookWorking
	case asks:
		return ask
	case f.reason == task.ReasonApproval:
		return lookOpenApproval
	case f.reason == task.ReasonQuestion:
		return lookOpenQuestion
	case f.reason == task.ReasonNoReport && !f.held:
		return lookBack
	}
	return lookResting
}

// cardOf decides a task's card.
func cardOf(plugins *harness.Registry, f cardFacts) TaskCard {
	who := f.name
	if f.harness != "" {
		who = plugins.DisplayName(f.harness)
	}
	l := f.look()
	over, ended := f.over()
	say := func(l look) string {
		words := looks[l].words
		if ended && over != l {
			words += ", " + looks[over].words
		}
		if who == "" {
			return words
		}
		return who + " task, " + words
	}
	c := TaskCard{Face: looks[l].face, State: looks[l].state, Harness: f.harness, Name: f.name, Finalizer: f.finalizer, Urgency: int(l), Label: say(l), Open: !ended}
	if ended {
		c.Result = looks[over].result
	}
	if l == lookWorking && !f.activeAt.IsZero() {
		c.Silent = &CardLater{At: f.activeAt.Add(silentAfter).UTC().Format(time.RFC3339Nano), Face: looks[lookSilent].face, Urgency: int(lookSilent), Label: say(lookSilent)}
	}
	return c
}

// needOf is what the task of f waits for by w, nil when it waits for nobody.
func needOf(plugins *harness.Registry, f cardFacts, w service.TaskWait) *TaskNeed {
	n, ok := needWords[w.Reason]
	if !ok || w.For == "" {
		return nil
	}
	f.state, f.reason, f.wait, f.reported, f.stopping = task.InputRequired, w.Reason, w.For, false, false
	n.Card, n.For, n.ID, n.Line = cardOf(plugins, f), w.For, w.ID, w.Line
	switch {
	case n.ID == "":
		n.Action = ""
	case w.Close != "":
		n.Word, n.Asks, n.Action, n.Command = "Delivery unknown", "delivery unknown", "Show", "cuejack session close "+w.Close
	}
	return &n
}

// taskCard is the card of task t of agent a; state is the ledger's (t.State
// may be the display word), w whom it waits for.
func taskCard(plugins *harness.Registry, a service.StatusAgent, t service.StatusTask, state string, w service.TaskWait) (TaskCard, *TaskNeed) {
	f := cardFacts{harness: a.Harness, name: roleOf(plugins, a), state: state, reason: cmp.Or(w.Reason, t.Reason), wait: w.For, reported: true, verdict: t.Verdict,
		held: t.Wait == service.WaitStarting || t.AskedAt != "", activeAt: activityAt(t)}
	return cardOf(plugins, f), needOf(plugins, f, w)
}

// linkCard is a chain link's card, whose small faces do not say what a task
// waits for: an open one runs or waits, as its card listed says (nil when the
// read has none: its state does); one that was canceled says so and shows as a card at rest.
func linkCard(l service.StatusLink, listed *TaskCard) TaskCard {
	f := cardFacts{state: l.State, reported: l.Reported, verdict: l.Verdict}
	switch l.State {
	case task.Working, task.InputRequired:
		f.state = task.Working
		f.held = l.State != task.Working
		if listed != nil {
			f.held = listed.State != CardLive
		}
	}
	return cardOf(nil, f)
}

// memberCard is the card of member m of swarm s and what m waits for by w;
// activeAt is its task's last activity. The published result is the finalizer's, as the swarm has it;
// another member that ended has no result of its own.
func memberCard(plugins *harness.Registry, s service.StatusSwarm, m service.SwarmMember, w service.TaskWait, activeAt time.Time) (TaskCard, *TaskNeed) {
	f := cardFacts{harness: m.Harness, name: m.Name, finalizer: m.Finalizer, state: m.State, reason: cmp.Or(w.Reason, m.Reason), wait: w.For, stopping: s.Ending, activeAt: activeAt}
	if f.harness == "" {
		f.harness = m.Provider
	}
	switch {
	case m.TaskID == "":
		f = cardFacts{harness: f.harness, name: f.name, finalizer: f.finalizer}
	case m.Finalizer && s.Report && task.Terminal(s.State):
		f.state, f.reported, f.verdict = s.State, true, s.Verdict
	case m.Finalizer && s.State == task.Failed:
		// The swarm failed with no report, however its finalizer ended.
		f.state = task.Failed
	case !m.Finalizer && m.State == task.Failed:
		f.state = task.Completed
	case m.State == task.Working:
		f.held = m.Status != task.StatusWorking
	}
	return cardOf(plugins, f), needOf(plugins, f, w)
}

// SwarmPresentation is a swarm with each member's card.
type SwarmPresentation struct {
	service.StatusSwarm
	Members []MemberPresentation `json:"members"`
}

// MemberPresentation is a swarm member with its card and what it waits for.
type MemberPresentation struct {
	service.SwarmMember
	Card TaskCard  `json:"card"`
	Need *TaskNeed `json:"need,omitempty"`
}

// memberWait is the request that m waits by in waits, the read's; one that the
// read does not have is known by m's own wait alone and has no id, except a
// resolution, whose id is the task's. The request can outlive the task's row in
// a cut status.
func memberWait(m service.SwarmMember, waits map[string]service.TaskWait) service.TaskWait {
	if w := waits[m.TaskID]; w.For != "" {
		return w
	}
	w := service.TaskWait{For: m.Wait, Reason: m.Reason}
	if w.Reason == task.ReasonOwnerResolution {
		w.ID = m.TaskID
	}
	return w
}

// presentSwarm gives each member of s its card and need; active is the last
// activity of the tasks the read places, waits what its tasks wait for.
func presentSwarm(plugins *harness.Registry, s service.StatusSwarm, active map[string]time.Time, waits map[string]service.TaskWait) SwarmPresentation {
	out := SwarmPresentation{StatusSwarm: s, Members: []MemberPresentation{}}
	for _, m := range s.Members {
		p := MemberPresentation{SwarmMember: m}
		p.Card, p.Need = memberCard(plugins, s, m, memberWait(m, waits), active[m.TaskID])
		out.Members = append(out.Members, p)
	}
	return out
}

// presentSwarms are the swarms of w with their members' cards.
func presentSwarms(plugins *harness.Registry, w service.StatusWorkspace, waits map[string]service.TaskWait) []SwarmPresentation {
	active := map[string]time.Time{}
	for _, a := range w.Agents {
		for _, t := range a.Tasks {
			active[t.TaskID] = activityAt(t)
		}
	}
	var out []SwarmPresentation
	for _, s := range w.Swarms {
		out = append(out, presentSwarm(plugins, s, active, waits))
	}
	return out
}

// linkOf is the card a swarm's link follows: it runs while a member works.
func (s SwarmPresentation) linkOf() *TaskCard {
	c := TaskCard{State: CardRest}
	for _, m := range s.Members {
		if m.Card.State == CardLive {
			c.State = CardLive
		}
	}
	return &c
}

// PageValue is what a task's page shows of its task, of the page's own read
// alone: its card (its result's once it reported) and beside it what it waits
// for.
type PageValue struct {
	Card TaskCard  `json:"card"`
	Need *TaskNeed `json:"need,omitempty"`
}

// PageCards are the cards of the page of task d, whose A2A state is state:
// the page's value, its link in its branch's chain and, on a swarm's parent,
// its swarm. The list may say another state until the next read of either.
func PageCards(plugins *harness.Registry, d service.TaskDetail, state string) (v PageValue, own TaskCard, swarm *SwarmPresentation) {
	facts := d.Page
	if facts == nil {
		facts = &service.PageFacts{}
	}
	active := map[string]time.Time{}
	for id, at := range facts.ActivityAt {
		active[id], _ = time.Parse(time.RFC3339Nano, at)
	}
	link := service.StatusLink{State: state, Reported: d.Report != nil}
	if d.Report != nil {
		link.Verdict = d.Report.Verdict
		if !task.Terminal(link.State) {
			// The task still works until its turn ends.
			link.State = task.Completed
		}
	}
	open := &v.Card
	if facts.Swarm != nil {
		s := service.StatusSwarm{TaskID: d.ID, ContextID: d.ContextID, Title: d.Title, State: state, Reason: d.Reason, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt, SwarmRoster: *facts.Swarm}
		s.Report, s.Verdict = link.Reported, link.Verdict
		sw := presentSwarm(plugins, s, active, facts.Waits)
		swarm, open = &sw, sw.linkOf()
		for _, m := range s.Members {
			if m.Finalizer {
				w := memberWait(m, facts.Waits)
				if link.Reported {
					w = service.TaskWait{}
				}
				v.Card, _ = memberCard(plugins, s, m, w, active[m.TaskID])
			}
		}
	} else {
		w := facts.Waits[d.ID]
		f := cardFacts{harness: d.Provider, name: d.Profile, finalizer: facts.Finalizer, state: state, reason: cmp.Or(w.Reason, d.Reason), wait: w.For, held: d.AskedAt != "", activeAt: active[d.ID]}
		for _, a := range d.Attempts {
			f.held = f.held || a.ID == d.AttemptID && a.Phase == task.PhasePending
		}
		v.Need = needOf(plugins, f, w)
		if d.Report != nil {
			f.state, f.wait, f.reported, f.verdict = link.State, "", true, link.Verdict
		}
		v.Card = cardOf(plugins, f)
	}
	return v, linkCard(link, open), swarm
}

// PageOf is the value of the page of task d, for the phone's page.
func PageOf(plugins *harness.Registry, d service.TaskDetail) PageValue {
	v, _, _ := PageCards(plugins, d, d.State)
	return v
}
