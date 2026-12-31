//go:build darwin

package appkit

import (
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/ebitengine/purego/objc"
)

// Every refresh is due here (resample). The stand-in button answers only
// what a still icon sends, and records each tooltip.
func TestStatusItemLabelChangesOnlyWithTheState(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := loadFrameworks(); err != nil {
		t.Fatal(err)
	}
	pool := newObject("NSAutoreleasePool")
	defer pool.Send(sel("drain"))
	var labels, tips []string
	images := 0
	none := func(objc.ID, objc.SEL) objc.ID { return 0 }
	class, err := objc.RegisterClass(fmt.Sprintf("CuejackTestButton%d", testBridgeSequence.Add(1)), objc.Class(cls("NSObject")), nil, nil, []objc.MethodDef{
		{Cmd: sel("effectiveAppearance"), Fn: none},
		{Cmd: sel("window"), Fn: none},
		{Cmd: sel("setImage:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { images++ }},
		{Cmd: sel("setAccessibilityLabel:"), Fn: func(_ objc.ID, _ objc.SEL, s objc.ID) { labels = append(labels, goString(s)) }},
		{Cmd: sel("setToolTip:"), Fn: func(_ objc.ID, _ objc.SEL, s objc.ID) { tips = append(tips, goString(s)) }},
	})
	if err != nil {
		t.Fatal(err)
	}
	button := objc.ID(class).Send(sel("new"))
	defer button.Send(sel("release"))
	n := &native{button: button, assets: filepath.Join("..", "..", "..", "assets", "brand")}
	for _, state := range []string{"", "idle", "working", "working", "working", "needs-you", "needs-you", "working"} {
		n.iconRefresh.resample()
		if err := n.icon(state); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"Cuejack · idle", "Cuejack · working", "Cuejack · needs-you", "Cuejack · working"}; !reflect.DeepEqual(labels, want) {
		t.Errorf("labels %q, want %q", labels, want)
	}
	if images != 4 {
		t.Errorf("%d images set, want 4: the refreshes did not run", images)
	}
	if len(tips) != 0 {
		t.Errorf("the status item has a tooltip: %q", tips)
	}
}
