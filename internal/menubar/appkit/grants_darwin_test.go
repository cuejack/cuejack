//go:build darwin

package appkit

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ebitengine/purego"

	"github.com/cuejack/cuejack/internal/permissions"
	"github.com/cuejack/cuejack/internal/service"
)

func exported(name string) bool {
	_, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
	return err == nil
}

// The guide stands at System Settings while that is in front, and goes for good
// when the daemon has the grant, or when the window closes or never comes.
// It says which grant is missing only when it goes without one.
func TestGuideFollowsSystemSettings(t *testing.T) {
	base, done := islandTest(t)
	defer done()
	n := newEarRun(t, base).n
	f := newFakeScreen(t, n)
	var w settingsWindow
	n.settingsOf = func() settingsWindow { return w }
	at := settingsWindow{there: true, front: true, frame: rect{Origin: point{X: 100, Y: 50}, Size: size{W: 700, H: 500}}}
	behind := at
	behind.front = false
	now := time.Now()
	gone := ""
	step := func(what string, next settingsWindow, shown, waits bool) {
		t.Helper()
		w = next
		gone = n.guideTick(now)
		if n.guide.shown != shown || (n.guide.grant != "") != waits {
			t.Errorf("%s: shown %v, waits %v", what, n.guide.shown, n.guide.grant != "")
		}
	}
	step("nobody asked", at, false, false)
	n.Guide(permissions.Screen)
	step("System Settings opens", settingsWindow{}, false, true)
	step("its window is there", at, true, true)
	step("another window is before it", behind, false, true)
	step("in front again", at, true, true)
	n.model.Setup.Permissions = &service.SetupPermissions{Grants: []service.SystemGrant{{ID: permissions.Screen, State: service.GrantUnknown}}}
	step("unknown is not a grant", at, true, true)
	n.model.Setup.Permissions.Grants[0].State = service.GrantAllowed
	if step("the grant is there", at, false, false); gone != "" {
		t.Errorf("%s is there, and said to be missing", gone)
	}
	n.Guide(permissions.Control)
	step("the next one", at, true, true)
	if step("the window closed", settingsWindow{}, false, false); gone != permissions.Control {
		t.Errorf("the window closed: %q is missing", gone)
	}
	n.Guide(permissions.Control)
	now = now.Add(guideWaits + time.Second)
	if step("it never came", settingsWindow{}, false, false); gone != permissions.Control {
		t.Errorf("it never came: %q is missing", gone)
	}
	// It takes no focus.
	if calls := f.took(); slices.ContainsFunc(calls, func(c string) bool { return strings.Contains(c, "key") }) {
		t.Fatalf("%q", calls)
	}
}

// Under the window, or at its foot when the display ends there.
func TestGuidePlace(t *testing.T) {
	w := rect{Origin: point{X: 100, Y: 50}, Size: size{W: 700, H: 500}}
	if p := guideAt(w, size{W: 1500, H: 1000}); p != (point{X: 100 + 700 - guideW - 12, Y: 450 - guideH - 8}) {
		t.Fatalf("%+v", p)
	}
	if p := guideAt(w, size{W: 1500, H: 560}); p.Y != 10+12 {
		t.Fatalf("%+v", p)
	}
}

// A file that opens is a yes, one that macOS refuses a no; one that is not there or
// that its own mode closes says nothing. This Mac's own list is not opened here.
func TestOpens(t *testing.T) {
	dir := t.TempDir()
	open, shut := filepath.Join(dir, "open"), filepath.Join(dir, "shut")
	for path, mode := range map[string]os.FileMode{open: 0o600, shut: 0} {
		if err := os.WriteFile(path, nil, mode); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string][2]bool{open: {true, true}, shut: {false, false}, filepath.Join(dir, "none"): {false, false}} {
		if yes, ok := opens(path); yes != want[0] || ok != want[1] {
			t.Errorf("%s: %v, %v", filepath.Base(path), yes, ok)
		}
	}
	if yes, ok := granted(&os.PathError{Op: "open", Err: syscall.EPERM}); yes || !ok {
		t.Errorf("refused by macOS: %v, %v", yes, ok)
	}
}

// The functions that Grants calls are there; the test calls none of them, as
// their answers are this Mac's.
func TestGrantFunctionsExist(t *testing.T) {
	if err := loadFrameworks(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CGPreflightScreenCaptureAccess", "CGRequestScreenCaptureAccess", "AXIsProcessTrusted", "AXIsProcessTrustedWithOptions", "CGWindowListCopyWindowInfo"} {
		if !exported(name) {
			t.Errorf("%s is not there", name)
		}
	}
	for name, want := range map[string]string{"kAXTrustedCheckOptionPrompt": "AXTrustedCheckOptionPrompt", "kCGWindowOwnerPID": "kCGWindowOwnerPID", "kCGWindowLayer": "kCGWindowLayer", "kCGWindowBounds": "kCGWindowBounds"} {
		if id, err := exportedString(name); err != nil || goString(id) != want {
			t.Errorf("%s is %q, %v", name, goString(id), err)
		}
	}
}

// Every pane that Cuejack names opens, as a web address does; nothing else.
func TestPanesOpen(t *testing.T) {
	for raw, want := range map[string]bool{permissions.PaneScreen: true, permissions.PaneControl: true, permissions.PaneFullDisk: true, permissions.PaneDesktop: true, permissions.PaneBackground: true, permissions.PaneNotifications: true,
		"https://example.com/a": true, "https:": false, "file:///etc/hosts": false, "x-apple.systempreferences:": false, "": false} {
		if opensHere(raw) != want {
			t.Errorf("%q opens: %v", raw, !want)
		}
	}
}
