package antigravity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/testenv"
)

// stubAgy points lookAgy at a script that prints version 1.5.12 for
// --version, exits 0 (signed in) for login --status and else runs body
// with "$2" the slash command, and records
// each call's arguments, one line each, in the returned file. Tests that
// use it are not parallel (lookAgy is shared).
func stubAgy(t *testing.T, body string) (args string) {
	return stubAgyVersion(t, "echo 1.5.12", body)
}

func stubAgyVersion(t *testing.T, version, body string) (args string) {
	t.Helper()
	return stubAgyFull(t, version, "exit 0", body)
}

// stubAgyFull is stubAgy with the --version and login --status commands
// given.
func stubAgyFull(t *testing.T, version, status, body string) (args string) {
	t.Helper()
	dir := t.TempDir()
	args = filepath.Join(dir, "args")
	bin := filepath.Join(dir, "agy")
	script := "#!/bin/sh\necho \"$*\" >> " + args + "\nif [ \"$1\" = --version ]; then " + version + "; exit $?; fi\n" +
		"if [ \"$1 $2\" = \"login --status\" ]; then " + status + "; exit $?; fi\n" + body + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := lookAgy
	lookAgy = func() (string, error) { return bin, nil }
	t.Cleanup(func() { lookAgy = old })
	return args
}

// stubbed is the plugin for reads of a stubAgy script: a shell script can
// take more than versionBound to start on a loaded machine (seen in a full
// gate), and no test here is about that bound.
var stubbed = Plugin{VersionBound: time.Minute, Environ: os.Environ}

// fixture is the absolute path of a recorded shape.
func fixture(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("testdata", "limits", name))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// answers prints usage for /usage and credits for /credits ("" fails it
// with a secret-looking line on both outputs).
func answers(t *testing.T, usage, credits string) string {
	part := func(f string) string {
		if f == "" {
			return "echo 'ya29.SYNTHETIC_SECRET'; echo 'ya29.SYNTHETIC_SECRET' >&2; exit 1"
		}
		return "cat " + fixture(t, f)
	}
	return "case \"$2\" in /usage) " + part(usage) + ";; /credits) " + part(credits) + ";; *) exit 9;; esac"
}

func TestUsageReading(t *testing.T) {
	stubAgy(t, answers(t, "usage.json", "credits.json"))
	u, err := stubbed.ReadUsage(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	want := []harness.UsageWindow{
		{ID: "Group A/a-5h", Group: "Group A", Label: "5h", WindowMinutes: 300, UsedPercent: 25, ResetsAt: "2099-01-01T05:00:00Z"},
		{ID: "Group A/a-week", Group: "Group A", Label: "week", WindowMinutes: 10080, UsedPercent: 60, ResetsAt: "2099-01-07T00:00:00Z"},
		{ID: "Group B/b-5h", Group: "Group B", Label: "5h", WindowMinutes: 300, UsedPercent: 0, ResetsAt: "2099-01-01T05:00:00Z", Unused: true},
		{ID: "Group B/b-week", Group: "Group B", Label: "week", WindowMinutes: 10080, UsedPercent: 100, ResetsAt: "2099-01-07T00:00:00Z"},
		// A fraction under 1 rounds down to 0: no evidence of no use.
		{ID: "Group C/c-week", Group: "Group C", Label: "week", WindowMinutes: 10080, UsedPercent: 0, ResetsAt: "2099-01-06T22:00:00Z"},
	}
	if !reflect.DeepEqual(u.Windows, want) {
		t.Fatalf("windows = %+v", u.Windows)
	}
	if u.Source != usageSource || u.Plan != "" || u.Credits == nil || *u.Credits != (harness.UsageCredits{HasCredits: true, Balance: "1200"}) ||
		u.WindowsUnread != 0 || u.Reached != "" || u.ObservedAt.IsZero() {
		t.Fatalf("reading = %+v", u)
	}
}

func TestUsageReadKeepsWhatItSaw(t *testing.T) {
	stubAgy(t, answers(t, "usage-partial.json", "credits.json"))
	u, err := stubbed.ReadUsage(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	want := []harness.UsageWindow{
		{ID: "Group A/a-5h", Group: "Group A", Label: "5h", WindowMinutes: 300, UsedPercent: 50},
		{ID: "group2/x-day", Group: "group2", Label: "daily", UsedPercent: 10, ResetsAt: "2099-01-02T00:00:00Z"},
	}
	if !reflect.DeepEqual(u.Windows, want) {
		t.Fatalf("windows = %+v", u.Windows)
	}
	if u.Plan != "" || u.WindowsUnread != 3 {
		t.Fatalf("plan = %q, unread = %d", u.Plan, u.WindowsUnread)
	}
}

func TestUsageReadFailures(t *testing.T) {
	if _, err := stubbed.ReadUsage(context.Background(), "/tmp/other"); err == nil || !strings.Contains(err.Error(), "default directory") {
		t.Fatalf("another account: %v", err)
	}
	for name, c := range map[string]struct{ body, want string }{
		"api key":       {"echo 'ya29.SYNTHETIC_SECRET' >&2; exit 2", "no account quota"},
		"exit":          {"echo 'ya29.SYNTHETIC_SECRET'; exit 1", "(not one complete JSON document), then exited 1"},
		"status":        {`echo '{"status":"ERROR ya29.SYNTHETIC_SECRET","command":{"name":"usage","data":{}}}'`, "did not answer with status SUCCESS"},
		"other command": {`echo '{"status":"SUCCESS","command":{"name":"credits","data":{}}}'`, "without its command data"},
		"not json":      {"echo 'ya29.SYNTHETIC_SECRET'", "printed no JSON document"},
		"none readable": {`echo '{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"g","buckets":[{"id":"a"}]}]}}}'`, "1 buckets and none was readable"},
		"too long":      {"head -c 70000 /dev/zero | tr '\\0' ' '", "more than 64 KiB"},
	} {
		stubAgy(t, "case \"$2\" in /usage) "+c.body+";; *) cat "+fixture(t, "credits.json")+";; esac")
		_, err := stubbed.ReadUsage(context.Background(), "")
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: %v", name, err)
		}
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	// Only /usage writes the pid: /credits runs at the same time, and its
	// `>` truncated the file while it was read (an empty pid in make
	// affected).
	stubAgy(t, "sleep 30 & [ \"$2\" = /usage ] && echo $! > "+pidFile+"; wait")
	// The bound ends once a command runs, not after a fixed time: on a busy
	// machine `agy --version` alone took longer than a 300 ms bound (in a
	// full run) and the read stopped before it asked for usage.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if raw, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(raw), "\n") {
				break
			}
		}
		cancel()
	}()
	start := time.Now()
	_, err := stubbed.ReadUsage(ctx, "")
	if err == nil || !strings.Contains(err.Error(), "did not answer in time") || time.Since(start) > 35*time.Second {
		t.Fatalf("deadline: %v after %v", err, time.Since(start))
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("agy's child %d outlived the deadline", pid)
		}
	}
}

func TestUsageReadArguments(t *testing.T) {
	args := stubAgy(t, `[ "$AGY_CLI_DISABLE_AUTO_UPDATE" = true ] || exit 7; log=""; prev=""; for a in "$@"; do [ "$prev" = --log-file ] && log=$a; prev=$a; done; echo log > "$log"; `+answers(t, "usage.json", "credits.json"))
	if _, err := stubbed.ReadUsage(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 4 || lines[0] != "--version" || lines[1] != "login --status" {
		t.Fatalf("calls = %q", lines)
	}
	seen := map[string]bool{}
	for _, l := range lines[2:] {
		f := strings.Fields(l)
		if len(f) != 8 || f[0] != "-p" || f[2] != "--output-format" || f[3] != "json" || f[4] != "--print-timeout" || f[5] != "9s" ||
			f[6] != "--log-file" || strings.Contains(l, "gemini-dir") || strings.Contains(l, "disable-slash-commands") {
			t.Fatalf("call %q", l)
		}
		seen[f[1]] = true
		if _, err := os.Stat(filepath.Dir(f[7])); !os.IsNotExist(err) {
			t.Fatalf("the temporary log of %s stays: %v", f[1], err)
		}
	}
	if !seen["/usage"] || !seen["/credits"] {
		t.Fatalf("calls = %q", lines)
	}
}

func TestUsageDeclarations(t *testing.T) {
	var r harness.UsageReader = Plugin{}
	if harness.UsageMinAgeOf(r) != 15*time.Minute {
		t.Fatalf("least age = %v", harness.UsageMinAgeOf(r))
	}
	if _, ok := r.UsageAccount([]byte(`{}`)); ok {
		t.Fatal("an address named an account")
	}
	if _, ok := any(Plugin{}).(harness.UsagePusher); ok {
		t.Fatal("agy pushes usage")
	}
}

// The bound also covers the script's start, so the script may not have recorded
// its call when the bound ends: no record or only --version, never a usage
// call.
func TestUsageVersionBound(t *testing.T) {
	if New(os.Environ).VersionBound != 0 || versionBound != 3*time.Second {
		t.Fatalf("daemon version bound = %v, default %v", New(os.Environ).VersionBound, versionBound)
	}
	args := stubAgyVersion(t, "exec sleep 30", answers(t, "usage.json", "credits.json"))
	start := time.Now()
	_, err := New(os.Environ).ReadUsage(context.Background(), "")
	raw, _ := os.ReadFile(args)
	if err == nil || !strings.Contains(err.Error(), "agy --version did not answer") || !slices.Contains([]string{"", "--version"}, strings.TrimSpace(string(raw))) || time.Since(start) > 20*time.Second {
		t.Fatalf("hung --version: %v after %v; calls %q", err, time.Since(start), raw)
	}
}

func TestUsageGuards(t *testing.T) {
	for name, c := range map[string]struct{ version, want string }{
		"old":        {"echo 'agy 1.1.10'", "agy 1.1.10 spends a model turn on /usage; update agy to 1.1.11 or newer"},
		"unreadable": {"echo 'ya29.SYNTHETIC_SECRET'", "cannot read the version"},
		"fails":      {"exit 3", "agy --version did not answer"},
	} {
		args := stubAgyVersion(t, c.version, answers(t, "usage.json", "credits.json"))
		_, err := stubbed.ReadUsage(context.Background(), "")
		raw, _ := os.ReadFile(args)
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "SECRET") || strings.TrimSpace(string(raw)) != "--version" {
			t.Errorf("%s: %v; calls %q", name, err, raw)
		}
	}
	for text, below := range map[string]bool{"1.1.11\n": false, "v1.10.0": false, "agy 1.1.11-rc.1": true, "1.1.11+build.5": false,
		"1.1.12-rc.1": false, "1.1.10": true, "1.1.11-rc.1+b": true} {
		if v, ok := parseVersion(text); !ok || v.before(minUsageVersion) != below {
			t.Errorf("%q = %v %v, below %v", text, v, ok, below)
		}
	}

	stubAgy(t, "echo 'Authentication required. Please visit the URL https://example.invalid/ya29.SYNTHETIC_SECRET' >&2; exit 1")
	_, err := stubbed.ReadUsage(context.Background(), "")
	if err == nil || err.Error() != "agy asks for a sign-in; sign in with agy" || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("sign-in: %v", err)
	}
}

func TestUsageReadEndsLeftoverChildren(t *testing.T) {
	// agy leaves a helper that would run a minute. It writes the helper's
	// pid, then answers only once the test has recorded the helper's
	// identity: the helper is agy's unreaped child until then, so the
	// record is the test's own process.
	dir := t.TempDir()
	pidFile, gate := filepath.Join(dir, "helper"), filepath.Join(dir, "gate")
	stubAgy(t, "case \"$2\" in /usage) sleep 60 & echo $! > "+pidFile+".tmp && mv "+pidFile+".tmp "+pidFile+
		"; while [ ! -e "+gate+" ]; do sleep 0.01; done; cat "+fixture(t, "usage.json")+"; exit 0;; *) cat "+fixture(t, "credits.json")+";; esac")
	done := make(chan error, 1)
	go func() {
		_, err := stubbed.ReadUsage(context.Background(), "")
		done <- err
	}()
	var pid int
	testenv.Eventually(t, "the helper's pid", 10*time.Second, func() bool {
		b, err := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && pid > 0
	})
	ids, err := host.Identify(pid)
	if err != nil || len(ids) != 1 {
		t.Fatalf("the helper's identity: %v %v", ids, err)
	}
	helper := ids[0]
	t.Cleanup(func() { host.SignalIdentified([]host.Proc{helper}, syscall.SIGKILL, false) })
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// The group's end reaches the helper at once; 10 s is only a failure stop.
	testenv.Eventually(t, "the end of agy's helper", 10*time.Second, func() bool { return !canRun(t, helper) })
}

// canRun reports whether p, the same process (pid, group and start time),
// can still run: a zombie that waits for its parent to reap it cannot. A
// process that cannot be read counts as running: no evidence it ended.
func canRun(t *testing.T, p host.Proc) bool {
	t.Helper()
	ids, err := host.Identify(p.PID)
	if err != nil {
		return true
	}
	if len(ids) == 0 || ids[0].Start != p.Start || ids[0].PGID != p.PGID {
		return false // gone, or another process took the pid
	}
	var state string
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", p.PID))
		i := bytes.LastIndexByte(b, ')')
		if err != nil || i < 0 || i+2 >= len(b) {
			return !errors.Is(err, os.ErrNotExist)
		}
		state = string(b[i+2])
	} else {
		out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(p.PID)).Output()
		if err != nil {
			return len(out) != 0 // ps lists nothing for a pid that is gone
		}
		state = strings.TrimSpace(string(out))
	}
	return !strings.HasPrefix(state, "Z") && !strings.HasPrefix(state, "X")
}

// Only a signed-in agy (login --status exit 0) is asked for usage: signed
// out, agy's print command would open a sign-in page in the owner's
// browser, and an unknown sign-in state must not risk it either.
func TestUsageSignInStatusGates(t *testing.T) {
	for name, c := range map[string]struct{ status, want string }{
		"signed out": {"echo 'ya29.SYNTHETIC_SECRET'; exit 1", "agy asks for a sign-in; sign in with agy"},
		"other exit": {"echo 'ya29.SYNTHETIC_SECRET' >&2; exit 3", "cannot tell whether agy is signed in"},
	} {
		args := stubAgyFull(t, "echo 1.5.12", c.status, answers(t, "usage.json", "credits.json"))
		_, err := stubbed.ReadUsage(context.Background(), "")
		raw, _ := os.ReadFile(args)
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "SECRET") ||
			strings.TrimSpace(string(raw)) != "--version\nlogin --status" {
			t.Errorf("%s: %v; calls %q", name, err, raw)
		}
	}
	args := stubAgyFull(t, "echo 1.5.12", "exit 0", answers(t, "usage.json", "credits.json"))
	if _, err := stubbed.ReadUsage(context.Background(), ""); err != nil {
		t.Fatalf("signed in: %v", err)
	}
	if raw, _ := os.ReadFile(args); strings.Count(string(raw), "-p ") != 2 {
		t.Fatalf("signed in: calls %q", raw)
	}
}

// A login --status that does not answer within its bound is an unknown
// sign-in state. The bound is checked on checkSignedIn alone, so a slow
// --version start cannot use it up (the read path is TestUsageSignInStatusGates).
func TestUsageSignInStatusBound(t *testing.T) {
	stubAgyFull(t, "echo 1.5.12", "exec sleep 30", answers(t, "usage.json", "credits.json"))
	bin, err := lookAgy()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = checkSignedIn(context.Background(), os.Environ(), bin, 500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "cannot tell whether agy is signed in") || time.Since(start) > 20*time.Second {
		t.Fatalf("hung login --status: %v after %v", err, time.Since(start))
	}
}

func TestUsageSignInFromEitherCommand(t *testing.T) {
	prompt := "echo 'Authentication required. Please visit the URL https://example.invalid' >&2"
	for name, body := range map[string]string{
		"credits, quota fine": "case \"$2\" in /usage) cat " + fixture(t, "usage.json") + ";; *) " + prompt + "; cat " + fixture(t, "credits.json") + ";; esac",
		"usage, exit 0":       "case \"$2\" in /usage) " + prompt + "; echo '{}';; *) cat " + fixture(t, "credits.json") + ";; esac",
		"usage, on stdout":    "case \"$2\" in /usage) echo 'Authentication required. Please visit the URL x'; exit 1;; *) cat " + fixture(t, "credits.json") + ";; esac",
	} {
		stubAgy(t, body)
		if _, err := stubbed.ReadUsage(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "sign in with agy") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUsageCollections(t *testing.T) {
	for name, data := range map[string]string{
		"null data":   `null`,
		"empty data":  `{}`,
		"null groups": `{"groups":null}`,
		"no groups":   `{"groups":[]}`,
		"no buckets":  `{"groups":[{"name":"g","buckets":[]}]}`,
		"groups text": `{"groups":"x"}`,
	} {
		out := []byte(`{"status":"SUCCESS","command":{"name":"usage","data":` + data + `}}`)
		if _, _, _, err := parseUsage(printRun{slash: "/usage", out: out}); err == nil {
			t.Errorf("%s: a reading", name)
		}
	}
	out := []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"g","buckets":[{"id":"a","name":"A","window":"5h","remaining_fraction":0.5},{"id":"b","remaining_fraction":"0.5"},null]},
		{"name":7,"buckets":[{"id":"c","name":"C","window":"weekly","remaining_fraction":1}]},
		{"name":"h","buckets":null},
		"text"]}}}`)
	u, seen, unread, err := parseUsage(printRun{slash: "/usage", out: out})
	want := []harness.UsageWindow{{ID: "g/a", Group: "g", Label: "5h", WindowMinutes: 300, UsedPercent: 50}, {ID: "group2/c", Group: "group2", Label: "week", WindowMinutes: 10080, Unused: true}}
	if err != nil || seen != 6 || unread != 4 || !reflect.DeepEqual(u.Windows, want) {
		t.Fatalf("partial: %+v %d %d %v", u.Windows, seen, unread, err)
	}
}

func TestUsedPercent(t *testing.T) {
	for f, want := range map[float64]int{0: 100, 0.004: 99, 0.0000001: 99, 0.4: 60, 0.75: 25, 0.9: 10, 0.995: 0, 0.999: 0, 1: 0} {
		if got := usedPercent(f); got != want {
			t.Errorf("usedPercent(%v) = %d, want %d", f, got, want)
		}
	}
}

func TestUsageCardLabels(t *testing.T) {
	stubAgy(t, answers(t, "usage-names-2026-11-19.json", "credits-zero.json"))
	u, err := stubbed.ReadUsage(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, w := range u.Windows {
		labels = append(labels, w.Title())
	}
	want := []string{"Gemini Models · week", "Gemini Models · 5h", "Claude and GPT models · week",
		"Claude and GPT models · 5h", "Gemini 4 Argon · week"}
	if !reflect.DeepEqual(labels, want) {
		t.Fatalf("labels = %q", labels)
	}
	if u.Plan != "" || u.Credits == nil || *u.Credits != (harness.UsageCredits{Balance: "0"}) {
		t.Fatalf("plan = %q, credits = %+v", u.Plan, u.Credits)
	}
	for _, w := range u.Windows {
		if strings.Contains(w.Label, "Remaining") || strings.Contains(w.Label, "Limit") {
			t.Errorf("label %q quotes agy's bucket text", w.Label)
		}
	}
	twin := []harness.UsageWindow{{ID: "G/a", Group: "G", Label: "5h"}, {ID: "G/b", Group: "G", Label: "5h"}, {ID: "H/a", Group: "H", Label: "5h"}}
	distinctLabels(twin)
	if twin[0].Label != "5h (a)" || twin[1].Label != "5h (b)" || twin[2].Label != "5h" {
		t.Fatalf("twins = %+v", twin)
	}
}
