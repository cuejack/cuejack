package ownerview

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

func TestNoticeCards(t *testing.T) {
	t.Parallel()
	ask := func(wait, choice, by, end string) *service.DigestRequest {
		return &service.DigestRequest{Wait: wait, Choice: choice, By: by, End: end}
	}
	for _, c := range []struct {
		kind, outcome, verdict string
		request                *service.DigestRequest
		face, state, word      string // no face: no card
	}{
		{task.NoticeResult, "succeeded", "", nil, FaceOK, CardDone, "Done"},
		{task.NoticeResult, "succeeded", "GO", nil, FaceGo, CardDone, "GO"},
		{task.NoticeUpdate, "succeeded", "NOGO", nil, FaceNogo, CardDone, "NOGO"},
		{task.NoticeResult, "failed", "", nil, FaceFail, CardFailed, "Failed"},
		{task.NoticeResult, "", "", nil, "", "", ""},
		{task.NoticeResult, "succeeded", "MAYBE", nil, "", "", ""},
		{task.NoticeResult, "partly", "", nil, "", "", ""},
		{task.NoticeIdle, "", "", nil, FaceBack, CardStall, "No report"},
		{task.NoticeCanceled, "", "", nil, FaceCanceled, CardCanceled, "Canceled"},
		{task.NoticeMessage, "", "", nil, FaceMessage, CardRest, "Message"},
		{task.NoticeApproval, "", "", ask(service.WaitOwner, "", "", ""), FaceApproval, CardNeeds, "Needs you"},
		{task.NoticeApproval, "", "", ask(service.WaitCaller, "", "", ""), FaceAsk, CardCaller, "Asks this agent"},
		{task.NoticeQuestion, "", "", ask(service.WaitOwner, "", "", ""), FaceQuestion, CardNeeds, "Needs you"},
		{task.NoticeQuestion, "", "", ask(service.WaitCaller, "", "", ""), FaceQuery, CardCaller, "Asks this agent"},
		{task.NoticeQuestion, "", "", ask(service.WaitUnknown, "", "", ""), FaceResting, CardRest, "Asks a question"},
		{task.NoticeApproval, "", "", ask("", service.RequestAllowedOnce, "owner", service.EndAnswered), FaceAsk, CardEnded, "Allowed once by you"},
		{task.NoticeQuestion, "", "", ask("", "", "", service.EndWithdrawn), FaceQuery, CardEnded, "Withdrawn"},
		{task.NoticeQuestion, "", "", ask("", "", "", "new end"), "", "", ""},
		{task.NoticeQuestion, "", "", nil, "", "", ""},
		{task.NoticeUncertain, "", "", ask(service.WaitOwner, "", "", ""), FaceUncertain, CardNeeds, "Not certain"},
		{task.NoticeUncertain, "", "", ask(service.WaitUnknown, "", "", ""), "", "", ""},
		{task.NoticeUncertain, "", "", ask("", "", "", service.EndResolved), FaceResting, CardEnded, "Resolved"},
		{"a new kind", "", "", nil, "", "", ""},
	} {
		item := service.DigestItem{Harness: "codex"}
		item.Notice.Outcome, item.Notice.Verdict = c.outcome, c.verdict
		drawn, word := Cards{}.Notice(service.ConversationNotice{Kind: c.kind, Request: c.request}, item)
		card, _ := drawn.(*TaskCard)
		if (drawn == nil) != (c.face == "") || card != nil && (card.Face != c.face || card.State != c.state) || word != c.word {
			t.Errorf("%+v = %+v %q", c, drawn, word)
		}
	}
	for end, want := range map[string]string{task.MessageNotDelivered: "Not delivered", task.MessageNotAcknowledged: "Not acknowledged"} {
		for _, kind := range []string{task.NoticeDropped, task.NoticeUndeliverable} {
			c, word := noticeCard(nil, service.ConversationNotice{Kind: kind}, service.DigestItem{Notice: service.Notice{MessageEnd: end}})
			if c == nil || c.Face != FaceMessage || c.State != CardRest || word != want {
				t.Errorf("%s %s = %+v %q", kind, end, c, word)
			}
		}
	}
	timed := service.DigestItem{Notice: service.Notice{Message: &service.PeerMessage{Metadata: service.PeerMetadata{Schedule: &service.PeerSchedule{Name: "later"}}}}}
	if c, word := noticeCard(nil, service.ConversationNotice{Kind: task.NoticeMessage}, timed); c == nil || c.Face != FaceMessage || word != "Timer" {
		t.Errorf("a schedule's message = %+v %q", c, word)
	}
	// Without a logo the card bears its profile's initial, as its task's own does.
	if c, _ := noticeCard(nil, service.ConversationNotice{Kind: task.NoticeIdle, Name: "Bellatrix"}, service.DigestItem{Notice: service.Notice{Profile: "fake"}}); c == nil || c.Name != "fake" {
		t.Errorf("%+v", c)
	}
}

// A delegated task's card is its page's.
func TestCallCard(t *testing.T) {
	t.Parallel()
	d := service.TaskDetail{Task: service.Task{ID: "t", State: task.Submitted, Provider: "codex"}}
	if c := (Cards{}).Delegation(d).(TaskCard); c.Face != FaceQueued || !c.Open {
		t.Fatalf("%+v", c)
	}
	// A result is its card while a request of the task still waits, and after it.
	d.State, d.Report = task.InputRequired, &service.Report{Outcome: "succeeded", Verdict: "GO"}
	for _, w := range []service.TaskWait{{For: service.WaitOwner, Reason: task.ReasonApproval, ID: "apr"}, {}} {
		d.Page = &service.PageFacts{Waits: map[string]service.TaskWait{"t": w}}
		if c := (Cards{}).Delegation(d).(TaskCard); c.Face != FaceGo || c.State != CardDone {
			t.Fatalf("%+v = %+v", w, c)
		}
	}
}

// The least that a row carries is what the phone's decoder requires, which has no
// defaults of its own (ConversationCardsTests.theLeastTheMacSendsIsRead).
func TestTheLeastARowCarries(t *testing.T) {
	t.Parallel()
	got, err := json.MarshalIndent([]service.ConversationItem{{Call: &service.ConversationCall{}},
		{Notices: &service.ConversationNotices{Items: []service.ConversationNotice{{Findings: []service.SeverityCount{}}}}}}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	const rows = "../../apps/ios/CuejackKit/Tests/CuejackKitTests/Fixtures/conversation-rows.json"
	testenv.PhoneApp(t, rows)
	want, err := os.ReadFile(rows)
	if err != nil {
		t.Fatal(err)
	}
	if string(got)+"\n" != string(want) {
		t.Fatalf("the Mac sends\n%s", got)
	}
}
