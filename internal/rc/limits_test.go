package rc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/limitsview"
	"github.com/cuejack/cuejack/internal/limitsview/limitstest"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// limitsOwner answers the readings of a rig from a canvas state and
// counts the reads; with hold, a read waits for its context's end.
type limitsOwner struct {
	rc.Owner
	parts []service.ReadingsPart
	reads atomic.Int32
	hold  bool
}

func (l *limitsOwner) LimitReadings(ctx context.Context) ([]service.ReadingsPart, error) {
	l.reads.Add(1)
	if l.hold {
		<-ctx.Done()
		return nil, &service.Error{Code: service.Unavailable, Message: "The call ended before an answer."}
	}
	return l.parts, nil
}

func (*limitsOwner) ProviderName(provider string) string { return plugins.ShortName(provider) }

func limitsRig(t *testing.T, l *limitsOwner) *peer {
	t.Helper()
	r := newRigWith(t, rigOptions{owner: func(o rc.Owner) rc.Owner { l.Owner = o; return l }})
	rc.SetClock(r.server, func() time.Time { return limitstest.Now })
	p, _ := r.device("phone")
	return p
}

func TestLimitsViewCall(t *testing.T) {
	t.Parallel()
	l := &limitsOwner{parts: limitstest.States()[1].Parts}
	p := limitsRig(t, l)
	body := p.expect("ok", "limits.view", `{"seq":9007199254740992}`, 200)
	want, err := limitsview.Read(context.Background(), &limitstest.Reader{Parts: l.parts, Names: plugins}, 1<<53, limitstest.Now)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := service.EncodeJSON(&b, want); err != nil {
		t.Fatal(err)
	}
	if body != b.String() || want.Seq != 1<<53 {
		t.Fatalf("the phone's document is not the owner's:\n%s\n%s", body, b.String())
	}
	for name, args := range map[string]string{
		"unknown field": `{"seq":1,"machine":"m"}`,
		"negative seq":  `{"seq":-1}`,
		"seq over 2^53": `{"seq":9007199254740993}`,
		"seq as text":   `{"seq":"1"}`,
	} {
		errorOf(t, p.expect(name, "limits.view", args, 400))
	}
	if n := l.reads.Load(); n != 1 {
		t.Fatalf("%d reads, want 1", n)
	}
}

func TestLimitsViewWaitIsBounded(t *testing.T) {
	t.Parallel()
	defer rc.SetUsageWait(200 * time.Millisecond)()
	l := &limitsOwner{hold: true}
	p := limitsRig(t, l)
	start := time.Now()
	errorOf(t, p.expect("held", "limits.view", `{"seq":1}`, 503))
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the refusal took %s", d)
	}
}

// limitsFixture is the file of limits documents that the iOS app's
// tests read.
const limitsFixture = "../../apps/ios/CuejackKit/Tests/CuejackKitTests/Fixtures/limits-views.json"

// The committed file must be what the call answers now
// (CUEJACK_LIMITS_FIXTURE=write writes it again).
func TestLimitsViewFixture(t *testing.T) {
	l := &limitsOwner{}
	p := limitsRig(t, l)
	var doc bytes.Buffer
	doc.WriteString("{\n")
	views := map[string]limitsview.View{}
	states := limitstest.States()
	for i, s := range states {
		l.parts = s.Parts
		args, _ := json.Marshal(map[string]any{"seq": i + 1})
		body := p.expect(s.Name, "limits.view", string(args), 200)
		var v limitsview.View
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatal(s.Name, err)
		}
		views[s.Name] = v
		name, _ := json.Marshal(s.Name)
		doc.Write(name)
		doc.WriteString(": ")
		doc.WriteString(body[:len(body)-1])
		if i < len(states)-1 {
			doc.WriteString(",")
		}
		doc.WriteString("\n")
	}
	doc.WriteString("}\n")
	// The canvases' states.
	over := views["over"].Accounts[0].Windows[0]
	if over.Project == nil || limitsview.FullIn(over.Project.FullAt, views["over"].Accounts[0].Windows[0].ResetsAt, limitstest.Now) != "full in 1 h 10 min" || views["over"].Soon == nil || views["over"].Soon.Kind != limitsview.SoonFull {
		t.Fatalf("over: %+v %+v", over.Project, views["over"].Soon)
	}
	if views["early"].Accounts[0].Windows[0].Project != nil || views["stale"].Accounts[0].Freshness != limitsview.Stale || views["old"].Accounts[0].Freshness != limitsview.Old || !views["reset"].Accounts[0].Windows[0].Reset ||
		views["nolen"].Accounts[0].Windows[1].Project != nil || views["out"].Soon.Kind != limitsview.SoonReached || len(views["away"].Away) != 1 ||
		views["newer"].Accounts[0].Machine.ID != limitstest.MBP || len(views["accounts"].Accounts) != 2 || len(views["none"].Accounts) != 0 ||
		views["old"].Accounts[0].Windows[0].Project == nil || views["old"].Soon == nil ||
		views["old"].Soon.ObservedAt != views["old"].Accounts[0].ObservedAt || views["stale"].Accounts[0].Windows[0].Project != nil || views["stale"].Soon != nil {
		t.Fatal("a state is not the canvas's")
	}
	testenv.PhoneApp(t, limitsFixture)
	if testenv.FixtureOption(t, "CUEJACK_LIMITS_FIXTURE") == "write" {
		if err := os.MkdirAll(filepath.Dir(limitsFixture), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(limitsFixture, doc.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	committed, err := os.ReadFile(limitsFixture)
	if err != nil || !bytes.Equal(committed, doc.Bytes()) {
		t.Fatalf("%s is not what the call answers now (%v). Write it again: CUEJACK_LIMITS_FIXTURE=write make test PKGS=./internal/rc RUN=TestLimitsViewFixture GATE_FRESH=1; then run the checks of the phone app.", limitsFixture, err)
	}
}
