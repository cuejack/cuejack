package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/cuejack/cuejack/internal/harness"
)

// Usage reads a CODEX_HOME's account rate limits from its shared app-server,
// which reads them with Codex's own login, when one runs; else from ChatGPT's
// usage endpoint with the home's sign-in (oauth.go). Cuejack starts no
// process.

// usageSource names the input of every Codex reading.
const usageSource = "app-server"

// mainLimit is the limit id of Codex's main bucket.
const mainLimit = "codex"

// usageMerge is where sparse readings received on held connections go
// (WatchUsage); nil drops them.
var usageMerge atomic.Pointer[func(string, harness.Usage)]

// UsageAccount is the account of a registered address: its CODEX_HOME, ""
// when that is the default home.
func (Plugin) UsageAccount(raw json.RawMessage) (string, bool) {
	a, err := address(raw)
	if err != nil {
		return "", false
	}
	return accountOf(a.CodexHome), true
}

func (Plugin) WatchUsage(merge func(string, harness.Usage)) {
	if merge == nil {
		usageMerge.Store(nil)
		return
	}
	usageMerge.Store(&merge)
}

// defaultHome is the CODEX_HOME of the daemon's environment, else
// $HOME/.codex, which is what codex itself would use there; "" when
// neither is a clean absolute path.
func defaultHome() string {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		if h := os.Getenv("HOME"); filepath.IsAbs(h) {
			home = filepath.Join(h, ".codex")
		}
	}
	if !filepath.IsAbs(home) || filepath.Clean(home) != home {
		return ""
	}
	return home
}

func accountOf(home string) string {
	if home == defaultHome() {
		return ""
	}
	return home
}

// homeOf is an account's CODEX_HOME.
func homeOf(account string) (string, error) {
	home := account
	if home == "" {
		if home = defaultHome(); home == "" {
			return "", errors.New("the daemon's environment has neither CODEX_HOME nor HOME as an absolute path")
		}
	}
	if !filepath.IsAbs(home) || filepath.Clean(home) != home {
		return "", errors.New("the Codex home is not a clean absolute path")
	}
	return home, nil
}

// ReadUsage reads the account's rate limits: account/rateLimits/read on
// the shared app-server of its home when one runs, else ChatGPT's
// usage endpoint with the home's sign-in (oauth.go). Only a confirmed
// absence of the control socket selects it: a socket that cannot be
// checked, or a path that is not a socket, is a failure, never a silent
// fallback to another source (boundary 8).
func (Plugin) ReadUsage(ctx context.Context, account string) (harness.Usage, error) {
	home, err := homeOf(account)
	if err != nil {
		return harness.Usage{}, err
	}
	path := SocketPath(home)
	st, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return readOAuth(ctx, home)
	case err != nil:
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return harness.Usage{}, fmt.Errorf("cannot check the shared Codex app-server of %s: %v", home, err)
	case st.Mode()&os.ModeSocket == 0:
		return harness.Usage{}, fmt.Errorf("cannot check the shared Codex app-server of %s: %s is not a socket", home, path)
	}
	c, err := Dial(ctx, "unix://"+path)
	if err != nil {
		return harness.Usage{}, fmt.Errorf("the shared Codex app-server of %s does not answer: %v", home, err)
	}
	defer c.Close()
	return readRateLimits(ctx, c)
}

// rateLimitsRead is account/rateLimits/read's answer, as far as read.
type rateLimitsRead struct {
	RateLimits          *limitSnapshot           `json:"rateLimits"`
	RateLimitsByLimitID map[string]limitSnapshot `json:"rateLimitsByLimitId"`
}

// limitSnapshot is a RateLimitSnapshot; every field may be null.
type limitSnapshot struct {
	LimitID   *string `json:"limitId"`
	LimitName *string `json:"limitName"`
	Primary   *window `json:"primary"`
	Secondary *window `json:"secondary"`
	Credits   *struct {
		HasCredits bool    `json:"hasCredits"`
		Unlimited  bool    `json:"unlimited"`
		Balance    *string `json:"balance"`
	} `json:"credits"`
	PlanType             *string `json:"planType"`
	RateLimitReachedType *string `json:"rateLimitReachedType"`
}

type window struct {
	UsedPercent        int    `json:"usedPercent"`
	WindowDurationMins *int64 `json:"windowDurationMins"`
	ResetsAt           *int64 `json:"resetsAt"`
}

// readRateLimits calls account/rateLimits/read without the reset-credit
// details, which Cuejack never shows. A refusal says Codex's reason, such
// as a home that signs in with an API key and so has no ChatGPT limits.
func readRateLimits(ctx context.Context, c *Client) (harness.Usage, error) {
	var out rateLimitsRead
	started := harness.RequestSent(ctx) // the answer is at least this new
	err := c.Call(ctx, "account/rateLimits/read", map[string]any{"excludeResetCreditDetails": true}, &out)
	var ce *callError
	if errors.As(err, &ce) && ce.message != "" {
		return harness.Usage{}, fmt.Errorf("Codex did not read the rate limits: %s", oneLine(ce.message, 200))
	}
	if err != nil {
		return harness.Usage{}, err
	}
	u := harness.Usage{Source: usageSource, ObservedAt: started}
	if out.RateLimits != nil {
		addSnapshot(&u, *out.RateLimits, mainLimit)
	}
	if len(out.RateLimitsByLimitID) > 0 {
		// Every bucket replaces the single-bucket view, which mirrors one.
		u.Windows = nil
		ids := make([]string, 0, len(out.RateLimitsByLimitID))
		for id := range out.RateLimitsByLimitID {
			ids = append(ids, id)
		}
		// The main bucket first, then by id.
		sort.Slice(ids, func(i, j int) bool {
			if (ids[i] == mainLimit) != (ids[j] == mainLimit) {
				return ids[i] == mainLimit
			}
			return ids[i] < ids[j]
		})
		for _, id := range ids {
			s := out.RateLimitsByLimitID[id]
			u.Windows = append(u.Windows, windows(s, id)...)
		}
	}
	return u, nil
}

// addSnapshot adds a snapshot's windows, plan, credits and reached type
// to u.
func addSnapshot(u *harness.Usage, s limitSnapshot, fallback string) {
	u.Windows = append(u.Windows, windows(s, fallback)...)
	if s.PlanType != nil {
		u.Plan = oneLine(*s.PlanType, 40)
	}
	if s.RateLimitReachedType != nil {
		u.Reached = oneLine(*s.RateLimitReachedType, 64)
	}
	if s.Credits != nil {
		u.Credits = &harness.UsageCredits{HasCredits: s.Credits.HasCredits, Unlimited: s.Credits.Unlimited}
		if s.Credits.Balance != nil {
			u.Credits.Balance = oneLine(*s.Credits.Balance, 40)
		}
	}
}

// windows are a bucket's windows, with ids <limitId>.primary and
// <limitId>.secondary; a bucket other than the main one is labelled with
// its name.
func windows(s limitSnapshot, id string) []harness.UsageWindow {
	if s.LimitID != nil && *s.LimitID != "" {
		id = *s.LimitID
	}
	id = oneLine(id, 64)
	name := id
	if s.LimitName != nil && *s.LimitName != "" {
		name = oneLine(*s.LimitName, 40)
	}
	var out []harness.UsageWindow
	for _, w := range []struct {
		which string
		w     *window
	}{{"primary", s.Primary}, {"secondary", s.Secondary}} {
		if w.w == nil {
			continue
		}
		v := harness.UsageWindow{ID: id + "." + w.which, UsedPercent: w.w.UsedPercent}
		if w.w.WindowDurationMins != nil && *w.w.WindowDurationMins > 0 {
			v.WindowMinutes = int(*w.w.WindowDurationMins)
		}
		if w.w.ResetsAt != nil && *w.w.ResetsAt > 0 {
			v.ResetsAt = time.Unix(*w.w.ResetsAt, 0).UTC().Format(time.RFC3339)
		}
		v.Label = windowLabel(v.WindowMinutes, w.which)
		if id != mainLimit {
			v.Label = name + " (" + v.Label + ")"
		}
		out = append(out, v)
	}
	return out
}

// windowLabel names a window by its length: 5h, week, else minutes or
// days; without a length, by which window it is.
func windowLabel(minutes int, which string) string {
	switch {
	case minutes == 300:
		return "5h"
	case minutes == 10080:
		return "week"
	case minutes > 0 && minutes%1440 == 0:
		return fmt.Sprintf("%dd", minutes/1440)
	case minutes > 0:
		return fmt.Sprintf("%dm", minutes)
	}
	return which
}

// mergeUpdates is the notification hook of a held connection to home's
// app-server: a sparse account/rateLimits/updated goes to the merge
// WatchUsage set.
func mergeUpdates(home string) func(string, json.RawMessage) {
	return func(method string, params json.RawMessage) {
		if method != "account/rateLimits/updated" {
			return
		}
		merge := usageMerge.Load()
		if merge == nil {
			return
		}
		var n struct {
			RateLimits *limitSnapshot `json:"rateLimits"`
		}
		if json.Unmarshal(params, &n) != nil || n.RateLimits == nil {
			return
		}
		u := harness.Usage{Source: usageSource, ObservedAt: time.Now()}
		addSnapshot(&u, *n.RateLimits, mainLimit)
		(*merge)(accountOf(home), u)
	}
}

// oneLine keeps the first line of s, printable, at most n runes.
func oneLine(s string, n int) string {
	s, _, _ = strings.Cut(s, "\n")
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
	return bound(strings.TrimSpace(s), n)
}
