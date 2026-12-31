//go:build darwin

package appkit

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/ebitengine/purego/objc"
)

// pageMessage is a script message of the page: one object is all its parts.
func pageMessage(t *testing.T, raw string, main bool) objc.ID {
	t.Helper()
	class, err := objc.RegisterClass(fmt.Sprintf("CuejackTestMessage%d", testBridgeSequence.Add(1)), objc.Class(cls("NSObject")), nil, nil, []objc.MethodDef{
		{Cmd: sel("frameInfo"), Fn: func(self objc.ID, _ objc.SEL) objc.ID { return self }},
		{Cmd: sel("isMainFrame"), Fn: func(objc.ID, objc.SEL) bool { return main }},
		{Cmd: sel("body"), Fn: func(objc.ID, objc.SEL) objc.ID { return str(raw) }},
	})
	if err != nil {
		t.Fatal(err)
	}
	return objc.ID(class).Send(sel("new"))
}

// The question through the event thread itself: the page shows it, its own
// main frame answers it past the busy worker, and a close is Cancel.
func TestQuestionInThePopover(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	for name, c := range map[string]struct {
		do   func(f *fakeScreen, answer func(id string, yes, main bool), id string)
		want bool
	}{
		"yes": {func(_ *fakeScreen, answer func(string, bool, bool), id string) { answer(id, true, true) }, true},
		"another id": {func(_ *fakeScreen, answer func(string, bool, bool), id string) {
			answer("OLD", true, true)
			answer(id, false, true)
		}, false},
		"another frame": {func(_ *fakeScreen, answer func(string, bool, bool), id string) {
			answer(id, true, false)
			answer(id, false, true)
		}, false},
		"the popover closes": {func(f *fakeScreen, answer func(string, bool, bool), id string) {
			f.closed()
			answer(id, true, true)
		}, false},
		"a new page": {func(f *fakeScreen, answer func(string, bool, bool), id string) {
			f.scripts = nil
			f.delegate.Send(sel("userContentController:didReceiveScriptMessage:"), objc.ID(0), pageMessage(t, `{"action":"ready"}`, true))
			if all := strings.Join(f.scripts, "\n"); !strings.Contains(all, "cuejackShown(true") || !strings.Contains(all, "cuejackUpdate(") {
				t.Errorf("the new page got %q", all)
			}
			answer(id, true, true)
		}, false},
		"the page's process ends": {func(f *fakeScreen, answer func(string, bool, bool), id string) {
			f.loads = 0
			f.delegate.Send(sel("webViewWebContentProcessDidTerminate:"), objc.ID(0))
			if f.loads != 1 {
				t.Error("it does not load again")
			}
			answer(id, true, true)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			n := islandNative(&displays{focus: 1})
			f := newFakeScreen(t, n)
			q := menubar.NewUIQueue(t.Context(), n.IsOpen)
			n.asks = q
			n.toggle()
			if !n.IsOpen() {
				t.Fatal("the popover is not open")
			}
			f.scripts = nil
			got := make(chan bool, 1)
			go func() { got <- q.Ask(menubar.Sheet{Title: "Stop “</script>”?", Act: "Stop task"}) }()
			const call = "!!window.cuejackAsk&&window.cuejackAsk("
			var shown menubar.Sheet
			for end := time.Now().Add(5 * time.Second); shown.ID == "" && time.Now().Before(end); time.Sleep(time.Millisecond) {
				q.RunNext(n)
				if i := slices.IndexFunc(f.scripts, func(s string) bool { return strings.HasPrefix(s, call) }); i >= 0 {
					if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(f.scripts[i], call), ")")), &shown); err != nil {
						t.Fatal(err)
					}
				}
			}
			if shown.Title != "Stop “</script>”?" || shown.Act != "Stop task" {
				t.Fatalf("shown: %+v, %q", shown, f.scripts)
			}
			c.do(f, func(id string, yes, main bool) {
				raw := fmt.Sprintf(`{"action":"sheet-answer","id":%q,"value":%t}`, id, yes)
				f.delegate.Send(sel("userContentController:didReceiveScriptMessage:"), objc.ID(0), pageMessage(t, raw, main))
			}, shown.ID)
			select {
			case yes := <-got:
				if yes != c.want {
					t.Errorf("the answer is %v", yes)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("it still waits")
			}
		})
	}
}

// A question that the page does not show is canceled at once.
func TestQuestionThePageDoesNotShow(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := islandNative(&displays{focus: 1})
	f := newFakeScreen(t, n)
	f.fails = true
	q := menubar.NewUIQueue(t.Context(), n.IsOpen)
	n.asks = q
	n.toggle()
	got := make(chan bool, 1)
	go func() { got <- q.Ask(menubar.Sheet{Title: "Stop?"}) }()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		q.RunNext(n)
		select {
		case yes := <-got:
			if yes {
				t.Error("it said yes")
			}
			return
		default:
		}
	}
	t.Fatal("it still waits")
}

// The page asks for its Chinese font when it has a name for it, which can be
// while the popover is closed; nothing else of a closed popover is heard.
func TestTheFontForAClosedPopover(t *testing.T) {
	_, done := islandTest(t)
	defer done()
	n := islandNative(&displays{focus: 1})
	f := newFakeScreen(t, n)
	say := func(raw string, main bool) int {
		f.scripts = nil
		f.delegate.Send(sel("userContentController:didReceiveScriptMessage:"), objc.ID(0), pageMessage(t, raw, main))
		return len(f.scripts)
	}
	if n.IsOpen() || say(`{"action":"ready"}`, true) != 0 || say(`{"action":"song"}`, false) != 0 {
		t.Errorf("a closed popover was heard: %.80q", f.scripts)
	}
	if say(`{"action":"song"}`, true) != 1 || f.scripts[0] != menubar.SongScript() {
		t.Errorf("the page got %.80q", f.scripts)
	}
}
