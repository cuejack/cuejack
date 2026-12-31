package rc_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/service"
)

// promptOwner records the prompt answers the channel passes on.
type promptOwner struct {
	rc.Owner
	mu     sync.Mutex
	device string
	got    []service.PromptAnswerRequest
}

func (o *promptOwner) AnswerPrompt(_ context.Context, deviceID string, in service.PromptAnswerRequest) (service.PromptResult, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.device = deviceID
	o.got = append(o.got, in)
	return service.PromptResult{Outcome: service.PromptAnswered}, nil
}

func TestChannelAnswersAPrompt(t *testing.T) {
	t.Parallel()
	o := &promptOwner{}
	r := newRigWith(t, rigOptions{owner: func(base rc.Owner) rc.Owner { o.Owner = base; return o }})
	p, _ := r.device("phone")
	body := p.expect("answer", "prompt.answer", `{"handle":"claude-1","promptId":"toolu_1","choice":{"answers":[{"labels":["Red"]},{"text":"Saw"}]}}`, 200)
	var res service.PromptResult
	if json.Unmarshal([]byte(body), &res) != nil || res.Outcome != service.PromptAnswered {
		t.Fatalf("reply = %s", body)
	}
	devices, err := r.svc.Devices(context.Background(), service.Owner)
	if err != nil || len(devices.Devices) != 1 {
		t.Fatalf("devices = %v %v", devices, err)
	}
	want := harness.PromptChoice{Answers: []harness.PromptAnswer{{Labels: []string{"Red"}}, {Text: "Saw"}}}
	got := o.got[0]
	if o.device != devices.Devices[0].ID || got.Handle != "claude-1" || got.PromptID != "toolu_1" || got.DeviceID != "" ||
		len(got.Choice.Answers) != 2 || got.Choice.Answers[0].Labels[0] != "Red" || got.Choice.Answers[1].Text != want.Answers[1].Text {
		t.Fatalf("passed %q %+v", o.device, got)
	}
	// A form action without answers passes as it is.
	p.expect("decline", "prompt.answer", `{"handle":"codex-1","promptId":"req-7","choice":{"action":"decline"}}`, 200)
	if got := o.got[1]; got.Choice.Action != "decline" || len(got.Choice.Answers) != 0 {
		t.Fatalf("passed %+v", got)
	}
	for _, bad := range []string{`{"handle":"h","promptId":"p"}`, `{"handle":"h","promptId":"p","choice":{},"device":"d"}`,
		`{"handle":"h","promptId":"p","choice":{"option":"allow","extra":1}}`} {
		p.expect("bad "+bad, "prompt.answer", bad, 400)
	}
	if len(o.got) != 2 {
		t.Fatalf("a bad call reached the owner: %+v", o.got)
	}
}
