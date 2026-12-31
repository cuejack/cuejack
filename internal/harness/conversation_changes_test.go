package harness

import "testing"

func TestConversationSignalsCoalesceAndRelease(t *testing.T) {
	var signals ConversationSignals
	one, stopOne := signals.Watch("one", "old")
	two, stopTwo := signals.Watch("one", "old")
	other, stopOther := signals.Watch("other", "old")
	defer stopOther()
	for _, rev := range []string{"start", "item", "end"} {
		signals.Report("one", rev)
	}
	for _, ch := range []chan struct{}{one, two} {
		if len(ch) != 1 {
			t.Fatal("signals did not coalesce", len(ch))
		}
		<-ch
	}
	if len(other) != 0 {
		t.Fatal("signal crossed sessions")
	}
	signals.Report("one", "end")
	if len(one) != 0 || len(two) != 0 {
		t.Fatal("same revision woke readers")
	}
	stopOne()
	stopOne()
	signals.Report("one", "next")
	if len(one) != 0 || len(two) != 1 {
		t.Fatal("stopped watch received a hint")
	}
	stopTwo()
	if _, ok := signals.open["one"]; ok {
		t.Fatal("closed conversation kept subscriptions")
	}
	signals.Report("closed", "new")
	if _, ok := signals.open["closed"]; ok {
		t.Fatal("report created a closed conversation")
	}
}
