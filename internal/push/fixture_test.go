package push

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// payloadFixture is the file of push payloads that the iOS app's tests read.
const payloadFixture = "../../apps/ios/CuejackKit/Tests/CuejackKitTests/Fixtures/push-payloads.json"

// One payload for each kind of the fixture status (every push row, a
// reply and a summary), keyed by its row key. CUEJACK_PUSH_FIXTURE=write
// rewrites the committed file.
func TestPayloadFixture(t *testing.T) {
	st := fixture()
	names := agentNames(st)
	// The limit push too, so the app reads its kind and cj.open.
	alerts := []Alert{replyAlert(task.OwnerInput{ID: "inp_1", To: hGeneral1}, names), summaryAlert(fixtureAt.Add(20*time.Minute), 3),
		limitAlert(usageLimit("", fixtureAt.Add(80*time.Minute).UTC().Format(time.RFC3339), fixtureAt), time.UTC, fixtureAt)}
	for _, n := range attention.Needs(st) {
		alerts = append(alerts, needAlert(n, names))
	}
	sort.Slice(alerts, func(i, j int) bool { return alerts[i].Item < alerts[j].Item })
	kinds := map[string]bool{}
	var doc bytes.Buffer
	doc.WriteString("{\n")
	for i, a := range alerts {
		req, err := a.Encode(testMachine, deviceToken(1), task.PushProduction, fixtureAt)
		if err != nil {
			t.Fatal(a.Item, err)
		}
		kinds[a.Kind] = true
		item, _ := json.Marshal(a.Item)
		doc.Write(item)
		doc.WriteString(": ")
		doc.Write(req.Payload)
		if i < len(alerts)-1 {
			doc.WriteString(",")
		}
		doc.WriteString("\n")
	}
	doc.WriteString("}\n")
	if !json.Valid(doc.Bytes()) {
		t.Fatal("the fixture is not one JSON document")
	}
	for _, k := range []string{attention.Approval, attention.Question, attention.Resolve, attention.Prompt, attention.Connection, KindReply, KindSummary, KindLimit} {
		if !kinds[k] {
			t.Fatalf("the fixture has no %s payload", k)
		}
	}
	testenv.PhoneApp(t, payloadFixture)
	if testenv.FixtureOption(t, "CUEJACK_PUSH_FIXTURE") == "write" {
		if err := os.MkdirAll(filepath.Dir(payloadFixture), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(payloadFixture, doc.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	committed, err := os.ReadFile(payloadFixture)
	if err != nil || !bytes.Equal(committed, doc.Bytes()) {
		t.Fatalf("%s is not what the sender writes now (%v). Write it again: CUEJACK_PUSH_FIXTURE=write make test PKGS=./internal/push RUN=TestPayloadFixture GATE_FRESH=1; then run the checks of the phone app.", payloadFixture, err)
	}
}
