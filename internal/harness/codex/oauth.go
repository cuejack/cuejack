package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// The OAuth usage read (decisions, "Provider usage sources"): where no shared
// app-server runs for a CODEX_HOME, its ChatGPT sign-in (auth.json) is read at
// run time, solely to call ChatGPT's usage endpoint, as magpie does
// (internal/provider/subscription_usage.go codexWindows, account.go
// codexToken). The token is never stored, logged, forwarded, shown or put in an
// error; it is never refreshed and auth.json is never written: Codex owns its
// sign-in, and a refresh that rotates the refresh token while Codex refreshes
// too can sign the owner out.

// chatGPTBase is ChatGPT's backend; a var tests point at a fake. It must
// be https: the request carries the sign-in.
var chatGPTBase = "https://chatgpt.com/backend-api"

// loopbackHTTP lets a test point chatGPTBase at a plain-HTTP server on a
// loopback address; never set outside tests.
var loopbackHTTP = false

// maxAuthFile bounds the auth.json read.
const maxAuthFile = 1 << 20

// oauthSource names the input of a ChatGPT reading.
const oauthSource = "chatgpt"

// userAgent names Cuejack to the endpoint.
const userAgent = "cuejack-usage/1"

// Reasons a ChatGPT read gives, without a credential in them.
var (
	signedOut = "Codex is signed out. " + Plugin{}.SignIn().How()
	expired   = "Codex sign-in expired; Codex renews it on its next use"
)

// oauthClient follows no redirect at all: Go keeps the Authorization and
// account headers on a same-host redirect, also one from https to http,
// so a followed redirect could send the sign-in in clear. A 3xx answer is
// a failure. It has the default TLS settings; each request is bounded by
// its ctx.
var oauthClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// authFile is what the ChatGPT read takes of auth.json.
type authFile struct {
	Tokens *struct {
		IDToken     string `json:"id_token"`
		AccessToken string `json:"access_token"`
		AccountID   string `json:"account_id"`
	} `json:"tokens"`
}

// wham is what /wham/usage says of a ChatGPT account, as far as read.
type wham struct {
	PlanType *string `json:"plan_type"`
	Credits  *struct {
		HasCredits bool   `json:"has_credits"`
		Unlimited  bool   `json:"unlimited"`
		Balance    string `json:"balance"`
	} `json:"credits"`
	RateLimit *struct {
		Primary   *whamWindow `json:"primary_window"`
		Secondary *whamWindow `json:"secondary_window"`
	} `json:"rate_limit"`
	ReachedType *struct {
		Type *string `json:"type"`
	} `json:"rate_limit_reached_type"`
}

type whamWindow struct {
	UsedPercent        *float64 `json:"used_percent"`
	LimitWindowSeconds int64    `json:"limit_window_seconds"`
	ResetAt            int64    `json:"reset_at"`
}

// valid: the window is there with its used percent.
func (w *whamWindow) valid() bool { return w != nil && w.UsedPercent != nil }

// usageEndpoint is chatGPTBase's /wham/usage, https only (a test may
// allow plain HTTP to a loopback address, loopbackHTTP).
func usageEndpoint() (string, error) {
	u, err := url.Parse(strings.TrimSuffix(chatGPTBase, "/") + "/wham/usage")
	if err != nil || u.Host == "" {
		return "", errors.New("the ChatGPT usage address is not valid")
	}
	if u.Scheme == "https" {
		return u.String(), nil
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme == "http" && loopbackHTTP && ip != nil && ip.IsLoopback() {
		return u.String(), nil
	}
	return "", errors.New("the ChatGPT usage address is not https")
}

// readOAuth reads home's usage from ChatGPT with its sign-in.
func readOAuth(ctx context.Context, home string) (harness.Usage, error) {
	endpoint, err := usageEndpoint()
	if err != nil {
		return harness.Usage{}, err
	}
	token, accountID, err := signIn(ctx, filepath.Join(home, "auth.json"), time.Now())
	if err != nil {
		return harness.Usage{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return harness.Usage{}, errors.New("the ChatGPT usage address is not valid")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if accountID != "" {
		req.Header.Set("chatgpt-account-id", accountID)
	}
	started := harness.RequestSent(ctx) // the answer is at least this new
	res, err := oauthClient.Do(req)
	if err != nil {
		// A url.Error names the method and address only; still, say only
		// what kind of failure it was.
		if ctx.Err() != nil {
			return harness.Usage{}, errors.New("ChatGPT did not answer the usage read in time")
		}
		return harness.Usage{}, errors.New("ChatGPT cannot be reached for the usage read")
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return harness.Usage{}, errors.New(expired)
	case res.StatusCode >= 300 && res.StatusCode <= 399:
		return harness.Usage{}, fmt.Errorf("ChatGPT answered the usage read with a redirect (%d), which Cuejack does not follow", res.StatusCode)
	case res.StatusCode < 200 || res.StatusCode > 299:
		return harness.Usage{}, fmt.Errorf("ChatGPT answered the usage read with %d %s", res.StatusCode, http.StatusText(res.StatusCode))
	case err != nil:
		return harness.Usage{}, errors.New("ChatGPT's usage answer was cut off")
	}
	var w wham
	if json.Unmarshal(body, &w) != nil {
		return harness.Usage{}, errors.New("ChatGPT's usage answer is not readable")
	}
	// An answer without a window (such as {} or null) is not a reading:
	// taken as one, it would replace the last reading with nothing.
	if w.RateLimit == nil || (!w.RateLimit.Primary.valid() && !w.RateLimit.Secondary.valid()) {
		return harness.Usage{}, errors.New("ChatGPT's usage answer holds no usage window")
	}
	u := harness.Usage{Source: oauthSource, ObservedAt: started}
	if w.PlanType != nil {
		u.Plan = oneLine(*w.PlanType, 40)
	}
	if c := w.Credits; c != nil {
		u.Credits = &harness.UsageCredits{HasCredits: c.HasCredits, Unlimited: c.Unlimited, Balance: oneLine(c.Balance, 40)}
	}
	if w.ReachedType != nil && w.ReachedType.Type != nil {
		u.Reached = oneLine(*w.ReachedType.Type, 64)
	}
	if r := w.RateLimit; r != nil {
		for _, x := range []struct {
			which string
			w     *whamWindow
		}{{"primary", r.Primary}, {"secondary", r.Secondary}} {
			if !x.w.valid() {
				continue
			}
			// Unused only for an exact 0: the percent is rounded.
			v := harness.UsageWindow{ID: mainLimit + "." + x.which, UsedPercent: int(*x.w.UsedPercent + 0.5), Unused: *x.w.UsedPercent == 0}
			if x.w.LimitWindowSeconds >= 60 {
				v.WindowMinutes = int(x.w.LimitWindowSeconds / 60)
			}
			if x.w.ResetAt > 0 {
				v.ResetsAt = time.Unix(x.w.ResetAt, 0).UTC().Format(time.RFC3339)
			}
			v.Label = windowLabel(v.WindowMinutes, x.which)
			u.Windows = append(u.Windows, v)
		}
	}
	return u, nil
}

// signIn reads auth.json for its access token and ChatGPT account id
// (tokens.account_id, else the id token's chatgpt_account_id claim). A
// missing file or token is signed out; an access token whose exp has
// passed is expired, and is not sent.
func signIn(ctx context.Context, path string, now time.Time) (token, accountID string, err error) {
	b, err := readAuth(ctx, path)
	if err != nil {
		return "", "", err
	}
	var a authFile
	if json.Unmarshal(b, &a) != nil {
		return "", "", errors.New("Codex's auth.json is not readable")
	}
	if a.Tokens == nil || a.Tokens.AccessToken == "" {
		return "", "", errors.New(signedOut)
	}
	if exp, ok := claims(a.Tokens.AccessToken)["exp"].(float64); ok && exp > 0 && !now.Before(time.Unix(int64(exp), 0)) {
		return "", "", errors.New(expired)
	}
	accountID = a.Tokens.AccountID
	if accountID == "" {
		if auth, ok := claims(a.Tokens.IDToken)["https://api.openai.com/auth"].(map[string]any); ok {
			accountID, _ = auth["chatgpt_account_id"].(string)
		}
	}
	return a.Tokens.AccessToken, accountID, nil
}

// readAuth reads auth.json without blocking: it opens non-blocking (a
// FIFO opens at once instead of waiting for a writer), refuses anything
// but a regular file (a symlink is followed; one to a regular file is
// read), and reads at most maxAuthFile bytes, so it ends whatever the
// path names; ctx is checked first.
func readAuth(ctx context.Context, path string) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, errors.New("the usage read ran out of time")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New(signedOut)
	}
	if err != nil {
		return nil, errors.New("Codex's auth.json cannot be read")
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("Codex's auth.json is not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxAuthFile+1))
	switch {
	case err != nil:
		return nil, errors.New("Codex's auth.json cannot be read")
	case len(b) > maxAuthFile:
		return nil, errors.New("Codex's auth.json is too large")
	}
	return b, nil
}

// claims are a JWT's payload claims, unverified: Cuejack only reads its
// own copy's expiry and account id, and the endpoint checks the token.
func claims(token string) map[string]any {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m
}
