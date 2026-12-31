package antigravity

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/procrun"
)

// Limit readings (the guards are those that Orca's agy reader has,
// github.com/stablyai/orca): the account windows agy prints
// for `agy -p /usage --output-format json` and the credit balance of
// `/credits`. Each read checks `agy --version` and `agy login --status`,
// then starts agy twice in its default directory (agy -p has no
// --gemini-dir), with agy's own sign-in from the real HOME (agy alone can use its keyring credential); agy makes network
// reads and uses no turn. Cuejack reads no credential and keeps none of agy's
// text but the fields below.

// usageSource names the input of every agy reading.
const usageSource = "agy-usage"

// usageMinAge is the least time between two good reads of the account (as Orca
// polls: the windows are 5 h and a week, and each read is four processes and
// network reads).
const usageMinAge = 15 * time.Minute

// The bounds of one read, within the service's 15 s: the version check
// (also the sign-in check's), agy's own print deadline (so a hung command
// can still print), and each print process past it.
const (
	versionBound = 3 * time.Second
	printTimeout = "9s"
	printBound   = 11 * time.Second
)

// minUsageVersion is the first agy whose print-mode /usage is a command
// that uses no turn (agy's changelog, as Orca reads it); an older one, or
// a prerelease of it, would spend a model turn on it.
var minUsageVersion = version{core: [3]int{1, 1, 11}}

// maxAnswer bounds what one command may print; answers are about 1-2
// KiB.
const maxAnswer = 64 << 10

// signInPrompt is what agy prints when it needs an interactive sign-in
// (Orca's evidence). agy then opens the page itself: it ignores $BROWSER
// and runs `open` from PATH (the module page has the probe), so
// checkSignedIn runs before every print command and this prompt is
// only the guard for a sign-out between the two.
const signInPrompt = "Authentication required. Please visit the URL"

// lookAgy finds the agy binary on the daemon's PATH (tests replace it).
var lookAgy = func() (string, error) { return exec.LookPath(Command) }

func (Plugin) UsageMinAge() time.Duration { return usageMinAge }

// UsageAccount: agy has no attached side, so no registered address names
// an account.
func (Plugin) UsageAccount(json.RawMessage) (string, bool) { return "", false }

// WatchUsage: agy tells Cuejack no usage unasked.
func (Plugin) WatchUsage(func(string, harness.Usage)) {}

// ReadUsage reads the default account's windows and credits. agy reads only its
// default directory, so another account is refused.
func (p Plugin) ReadUsage(ctx context.Context, account string) (harness.Usage, error) {
	if account != "" {
		return harness.Usage{}, errors.New("agy reads usage only for its default directory")
	}
	bin, err := lookAgy()
	if err != nil {
		return harness.Usage{}, fmt.Errorf("agy is not on the daemon's PATH: %v", err)
	}
	bound := versionBound
	if p.VersionBound > 0 {
		bound = p.VersionBound
	}
	env := p.Environ()
	if err := checkVersion(ctx, env, bin, bound); err != nil {
		return harness.Usage{}, err
	}
	if err := checkSignedIn(ctx, env, bin, bound); err != nil {
		return harness.Usage{}, err
	}
	credits := make(chan printRun, 1)
	go func() { credits <- runPrint(ctx, env, bin, "/credits") }()
	started := harness.RequestSent(ctx)
	r := runPrint(ctx, env, bin, "/usage")
	c := <-credits
	if r.signIn || c.signIn {
		return harness.Usage{}, errSignIn
	}
	u, _, unread, uerr := parseUsage(r)
	n, cerr := parseCredits(c)
	if uerr != nil {
		return harness.Usage{}, uerr
	}
	u.ObservedAt = started
	// agy gives no subscription tier: no plan. The credits are their own typed
	// field; a /credits that did not answer leaves them out, the windows stay.
	if cerr == nil {
		u.Credits = &harness.UsageCredits{HasCredits: n > 0, Balance: strconv.FormatInt(n, 10)}
	}
	u.WindowsUnread = unread
	return u, nil
}

// checkVersion runs `agy --version` within bound and refuses an agy older than
// minUsageVersion, a prerelease of it, or one whose version it cannot read. It
// runs on each read: agy updates itself.
func checkVersion(ctx context.Context, env []string, bin string, bound time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	var out capped
	cmd := command(ctx, env, bin, "--version")
	cmd.Stdout = &out
	if err := procrun.RunGroup(ctx, cmd); err != nil || out.over {
		return errors.New("agy --version did not answer, so Cuejack did not ask agy for usage")
	}
	v, ok := parseVersion(out.buf.String())
	switch {
	case !ok:
		return errors.New("Cuejack cannot read the version agy printed, so it did not ask agy for usage")
	case v.before(minUsageVersion):
		// The numbers only: agy's suffix is its text.
		name := fmt.Sprintf("agy %d.%d.%d", v.core[0], v.core[1], v.core[2])
		if v.pre != "" {
			name = "a prerelease of " + name
		}
		return fmt.Errorf("%s spends a model turn on /usage; update agy to %s or newer", name, minUsageVersion)
	}
	return nil
}

// errSignIn is the answer of a read while agy is signed out.
var errSignIn = errors.New("agy asks for a sign-in; sign in with agy")

// checkSignedIn runs `agy login --status` within bound (agy's own check:
// exit 0 signed in, 1 signed out; it opens nothing).
// Only exit 0 lets the print commands run: a signed-out agy would open a
// sign-in page in the owner's browser on each read, and an unknown state
// (no answer in time, another exit, no start) must not risk that either.
// Its output is not kept.
func checkSignedIn(ctx context.Context, env []string, bin string, bound time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	var out, errOut capped
	cmd := command(ctx, env, bin, "login", "--status")
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := procrun.RunGroup(ctx, cmd)
	exit := -1
	if cmd.ProcessState != nil && ctx.Err() == nil {
		exit = cmd.ProcessState.ExitCode()
	}
	switch {
	case exit == 0 && err == nil:
		return nil
	case exit == 1:
		return errSignIn
	default:
		return errors.New("agy login --status did not answer, so Cuejack cannot tell whether agy is signed in and did not ask agy for usage")
	}
}

// version is a semantic version: its core and its prerelease ("" for a
// release). Build metadata does not order, so it is not kept.
type version struct {
	core [3]int
	pre  string
}

func (v version) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.core[0], v.core[1], v.core[2])
	if v.pre != "" {
		s += "-" + v.pre
	}
	return s
}

// before orders v below w as far as a release floor needs it: by the
// core, then a prerelease below the release of its core; two prereleases
// of one core are compared as text.
func (v version) before(w version) bool {
	for i := range v.core {
		if v.core[i] != w.core[i] {
			return v.core[i] < w.core[i]
		}
	}
	switch {
	case v.pre == w.pre, v.pre == "":
		return false
	case w.pre == "":
		return true
	}
	return v.pre < w.pre
}

var versionPattern = regexp.MustCompile(`(?:^|[^\w.])v?(\d{1,6})\.(\d{1,6})\.(\d{1,6})(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?(?:[^\w.+-]|$)`)

// parseVersion reads the first x.y.z[-pre][+build] of agy's --version
// output.
func parseVersion(s string) (version, bool) {
	m := versionPattern.FindStringSubmatch(s)
	if m == nil {
		return version{}, false
	}
	var v version
	for i := range v.core {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return version{}, false
		}
		v.core[i] = n
	}
	v.pre = m[4]
	return v, true
}

// command is an agy process for procrun.RunGroup (its own process group,
// ended whole on every end), with env (Plugin.Environ) and agy's
// updater off during the read (as Orca: no update while it probes).
func command(ctx context.Context, env []string, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(slices.Clone(env), "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	return cmd
}

// printRun is one print-mode command's run: what it printed (at most
// maxAnswer bytes), whether its output had agy's sign-in prompt or a
// typed unauthenticated error, the class of agy's typed stderr error
// line, and how it ended: in time or not, the exit code when agy was
// reaped (-1 when not), whether an output went past the bound, and an
// error when agy did not start.
type printRun struct {
	slash  string
	out    []byte
	signIn bool
	class  string
	late   bool
	exit   int
	cut    bool
	// incomplete: the read of the outputs did not reach their end before
	// the bound (procrun.ErrOutputIncomplete), so out may be partial. Only
	// a late run can be incomplete; whether a late run's drain finished
	// first is a race, so its facts say what this run's drain saw.
	incomplete bool
	startErr   error
}

// runPrint runs `agy -p COMMAND --output-format json --print-timeout 9s
// --log-file <temporary file>` within printBound through procrun.RunGroup,
// which ends the process group when agy is reaped or the bound ends, so
// nothing of it runs on when runPrint returns and removes the temporary
// log directory. It never passes
// --disable-slash-commands: agy would then send the command as a billed
// prompt. The sign-in prompt is looked for on both outputs whatever the
// exit. The exit is read from the reaped process, so a cut output never
// hides it.
func runPrint(ctx context.Context, env []string, bin, slash string) printRun {
	r := printRun{slash: slash, exit: -1}
	dir, err := os.MkdirTemp("", "cuejack-agy-usage-")
	if err != nil {
		r.startErr = fmt.Errorf("cannot make a temporary log directory for agy: %v", err)
		return r
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, printBound)
	defer cancel()
	cmd := command(ctx, env, bin, "-p", slash, "--output-format", "json", "--print-timeout", printTimeout,
		"--log-file", filepath.Join(dir, "agy.log"))
	var out, errOut capped
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = procrun.RunGroup(ctx, cmd)
	r.out, r.cut = out.buf.Bytes(), out.over || errOut.over
	var authErr bool
	r.class, authErr = errorClass(errOut.buf.Bytes())
	r.signIn = authErr || bytes.Contains(errOut.buf.Bytes(), []byte(signInPrompt)) || bytes.Contains(r.out, []byte(signInPrompt))
	r.late = ctx.Err() != nil
	r.incomplete = errors.Is(err, procrun.ErrOutputIncomplete)
	if cmd.ProcessState != nil {
		r.exit = cmd.ProcessState.ExitCode()
	} else if err != nil && !r.late {
		r.startErr = fmt.Errorf("agy %s did not run: %v", slash, err)
	}
	return r
}

// outcome is the failure of a run that gave no answer to parse, else nil, in
// Cuejack's words from the run's typed fields: nothing printed, agy's own error
// answer (errorAnswer, with the class of agy's typed stderr error line), or
// typed facts of other output (printedFacts), never agy's text. Exit 2 of
// /usage is no account quota.
func (r printRun) outcome() error {
	if r.startErr != nil {
		return r.startErr
	}
	if r.exit == 2 && r.slash == "/usage" && !r.late {
		// An API-key sign-in exits 2, having no account quota.
		return errors.New("agy /usage exited 2: no account quota (an API-key sign-in has none)")
	}
	printed := len(r.out) > 0 || r.cut
	switch {
	case !printed && r.late:
		return fmt.Errorf("agy %s did not answer in time and printed nothing", r.slash)
	case !printed && r.exit != 0:
		return r.failed(fmt.Sprintf("exited %d and printed nothing", r.exit))
	case r.cut:
		return unread(r.slash, r.printedFacts())
	case r.late:
		return unread(r.slash, r.printedFacts()+", then did not end in time")
	case errorAnswer(r.out):
		return r.failed("answered with an error")
	case r.exit != 0:
		return unread(r.slash, fmt.Sprintf("%s, then exited %d", r.printedFacts(), r.exit))
	}
	return nil
}

// failed is a plain failure of the run in Cuejack's words, with the class
// of agy's stderr error line when known.
func (r printRun) failed(how string) error {
	if r.class != "" {
		how += " (" + r.class + ")"
	}
	return fmt.Errorf("agy %s %s", r.slash, how)
}

// errorAnswer reports whether out is agy's own error answer: exactly one JSON
// object with status "ERROR" and nothing else (Orca's captured error envelope);
// agy's error text is never read.
func errorAnswer(out []byte) bool {
	var a struct {
		Status *string `json:"status"`
	}
	d := json.NewDecoder(bytes.NewReader(out))
	if d.Decode(&a) != nil {
		return false
	}
	if _, err := d.Token(); err != io.EOF {
		return false
	}
	return a.Status != nil && *a.Status == "ERROR"
}

// agyErrorPrefix starts agy's typed error line on stderr (Orca's capture
// of agy 1.2.11: `AGY_ERROR: {"status":"RESOURCE_EXHAUSTED",
// "error_code":429,...}`); maxAgyError bounds the JSON after it.
const (
	agyErrorPrefix = "AGY_ERROR: "
	maxAgyError    = 4 << 10
)

// errorClass reads agy's typed stderr error line: the first line that starts
// with agyErrorPrefix and is followed by one JSON object of at most maxAgyError
// bytes. The class is Cuejack's words, never agy's.
func errorClass(stderr []byte) (class string, signIn bool) {
	for _, line := range bytes.Split(stderr, []byte("\n")) {
		payload, ok := bytes.CutPrefix(bytes.TrimRight(line, "\r"), []byte(agyErrorPrefix))
		if !ok || len(payload) > maxAgyError {
			continue
		}
		var e struct {
			Status    *string `json:"status"`
			ErrorCode *int    `json:"error_code"`
		}
		d := json.NewDecoder(bytes.NewReader(payload))
		if d.Decode(&e) != nil || e.Status == nil && e.ErrorCode == nil {
			continue
		}
		if _, err := d.Token(); err != io.EOF {
			continue
		}
		var status string
		code := 0
		if e.Status != nil {
			status = *e.Status
		}
		if e.ErrorCode != nil {
			code = *e.ErrorCode
		}
		switch {
		case status == "UNAUTHENTICATED" || code == 401:
			return "", true
		case status == "RESOURCE_EXHAUSTED" || code == 429:
			return "rate limited", false
		case status == "PERMISSION_DENIED" || code == 403:
			return "no access", false
		case code >= 500 && code < 600:
			return "server error", false
		}
		return "", false
	}
	return "", false
}

// unread is the failure of an answer Cuejack does not take as the command's.
// how is Cuejack's own words, never agy's text. What happens next is the
// service's to say.
func unread(slash, how string) error {
	return fmt.Errorf("agy %s %s, not an answer Cuejack reads", slash, how)
}

// errTooLong is a capped writer's refusal past maxAnswer: its pipe is
// closed, so agy gets EPIPE instead of blocking.
var errTooLong = errors.New("output past the bound")

// capped keeps the first max bytes (0 is maxAnswer), marks more and refuses it. It
// has no ReadFrom, so every byte goes through Write.
type capped struct {
	buf  bytes.Buffer
	over bool
	max  int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := cmp.Or(c.max, maxAnswer) - c.buf.Len(); len(p) > room {
		c.over = true
		c.buf.Write(p[:max(room, 0)])
		return max(room, 0), errTooLong
	}
	return c.buf.Write(p)
}

// printAnswer is the one JSON document of `agy -p ... --output-format
// json`, as far as read.
type printAnswer struct {
	Status  string `json:"status"`
	Command *struct {
		Name string          `json:"name"`
		Data json.RawMessage `json:"data"`
	} `json:"command"`
}

// commandData is the strict parse of a run's answer: one JSON document and
// nothing else, status SUCCESS, the command's name and a data object. Any
// other answer is unread; a run with a known outcome fails with it.
func commandData(r printRun) (json.RawMessage, error) {
	if err := r.outcome(); err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(r.out))
	var a printAnswer
	if err := d.Decode(&a); err != nil {
		return nil, unread(r.slash, "printed no JSON document")
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, unread(r.slash, "printed more than one JSON document")
	}
	if a.Status != "SUCCESS" {
		return nil, unread(r.slash, "did not answer with status SUCCESS")
	}
	name := strings.TrimPrefix(r.slash, "/")
	if a.Command == nil {
		return nil, unread(r.slash, "answered without command data")
	}
	data := bytes.TrimSpace(a.Command.Data)
	if a.Command.Name != name || len(data) == 0 || data[0] != '{' {
		return nil, unread(r.slash, "answered without its command data")
	}
	return data, nil
}

// printedFacts is what a failed run printed in typed facts only, never its
// text. It judges no answer.
func (r printRun) printedFacts() string {
	switch {
	case r.cut:
		return fmt.Sprintf("printed more than %d KiB", maxAnswer>>10)
	case r.incomplete:
		return fmt.Sprintf("printed %d bytes (incomplete: the output was not read to its end)", len(r.out))
	case json.Valid(r.out):
		return fmt.Sprintf("printed %d bytes (one complete JSON document)", len(r.out))
	}
	return fmt.Sprintf("printed %d bytes (not one complete JSON document)", len(r.out))
}

// windows are the lengths and labels of agy's window names.
var windows = map[string]struct {
	minutes int
	label   string
}{
	"5h":     {300, "5h"},
	"weekly": {10080, "week"},
}

// bucket is one /usage bucket, decoded alone.
type bucket struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         string   `json:"reset_time"`
}

// usedPercent is the used part of a remaining fraction in whole percent,
// never more than it is: rounded down, and 100 only when nothing remains.
// The small allowance keeps a float such as (1 − 0.9) × 100 = 9.999… at
// 10.
func usedPercent(remaining float64) int {
	used := int(math.Floor((1-remaining)*100 + 1e-9))
	if remaining > 0 {
		used = min(used, 99)
	}
	return max(used, 0)
}

// parseUsage reads /usage's buckets, each one a window; each group and bucket
// is decoded alone. A full read replaces the last one, so an answer with no
// readable bucket fails rather than become an empty reading.
func parseUsage(r printRun) (u harness.Usage, seen, skipped int, err error) {
	raw, err := commandData(r)
	if err != nil {
		return harness.Usage{}, 0, 0, err
	}
	var d struct {
		Groups json.RawMessage `json:"groups"`
	}
	var groups []json.RawMessage
	if json.Unmarshal(raw, &d) != nil || json.Unmarshal(d.Groups, &groups) != nil || groups == nil {
		return harness.Usage{}, 0, 0, unread("/usage", "gave no quota groups")
	}
	u = harness.Usage{Source: usageSource}
	ids := map[string]bool{}
	for gi, rawGroup := range groups {
		var g struct {
			Name    json.RawMessage `json:"name"`
			Buckets json.RawMessage `json:"buckets"`
		}
		var buckets []json.RawMessage
		if json.Unmarshal(rawGroup, &g) != nil || json.Unmarshal(g.Buckets, &buckets) != nil || buckets == nil {
			// A group whose buckets cannot be read counts as one.
			seen++
			skipped++
			continue
		}
		var name string
		_ = json.Unmarshal(g.Name, &name) // a name that is not a string is none
		group := oneLine(name, 40)
		if group == "" {
			group = fmt.Sprintf("group%d", gi+1)
		}
		for _, rawBucket := range buckets {
			seen++
			var b bucket
			if json.Unmarshal(rawBucket, &b) != nil {
				skipped++
				continue
			}
			id := oneLine(b.ID, 40)
			f := b.RemainingFraction
			if id == "" || f == nil || math.IsNaN(*f) || *f < 0 || *f > 1 || ids[group+"/"+id] {
				skipped++
				continue
			}
			ids[group+"/"+id] = true
			// Unused only when nothing at all was used: a percent rounded
			// down to 0 is no such evidence.
			w := harness.UsageWindow{ID: group + "/" + id, UsedPercent: usedPercent(*f), Unused: *f == 1}
			if at, err := time.Parse(time.RFC3339, b.ResetTime); err == nil {
				w.ResetsAt = at.UTC().Format(time.RFC3339)
			}
			length := oneLine(b.Window, 20)
			if k, ok := windows[b.Window]; ok {
				w.WindowMinutes, length = k.minutes, k.label
			}
			// The group and the window name the row: agy's bucket name repeats
			// across groups and reads "… Limit Remaining" over a used number.
			// The group is its own field; a window of no known name is the
			// bucket id.
			w.Group, w.Label = group, length
			if w.Label == "" {
				w.Label = id
			}
			u.Windows = append(u.Windows, w)
		}
	}
	distinctLabels(u.Windows)
	switch {
	case seen == 0:
		return harness.Usage{}, 0, 0, unread("/usage", "gave no quota buckets")
	case skipped == seen:
		return harness.Usage{}, seen, skipped, unread("/usage", fmt.Sprintf("gave %d buckets and none was readable", seen))
	}
	return u, seen, skipped, nil
}

// distinctLabels adds the bucket id to every label that more than one
// window of a group has, so no two card rows share a name.
func distinctLabels(ws []harness.UsageWindow) {
	n := map[string]int{}
	for _, w := range ws {
		n[w.Title()]++
	}
	for i, w := range ws {
		if n[w.Title()] > 1 {
			_, bucketID, _ := strings.Cut(w.ID, "/")
			ws[i].Label = w.Label + " (" + bucketID + ")"
		}
	}
}

// parseCredits reads /credits' remaining_credits, a whole number from 0; an
// answer the strict parse does not take fails.
func parseCredits(r printRun) (int64, error) {
	raw, err := commandData(r)
	if err != nil {
		return 0, err
	}
	var d struct {
		Remaining *json.Number `json:"remaining_credits"`
	}
	if json.Unmarshal(raw, &d) != nil || d.Remaining == nil {
		return 0, unread("/credits", "gave no remaining_credits")
	}
	n, err := d.Remaining.Int64()
	if err != nil || n < 0 {
		return 0, unread("/credits", "gave remaining_credits that is not a whole number from 0")
	}
	return n, nil
}

// oneLine keeps the first line of s, printable, at most n runes.
func oneLine(s string, n int) string {
	s, _, _ = strings.Cut(s, "\n")
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s))
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
