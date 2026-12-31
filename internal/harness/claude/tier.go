package claude

import (
	"encoding/json"
	"strings"
	"unicode"
)

// authStatusMethod is the Claude adapter's account notice (claude-agent-acp
// since 0.100.0, src/auth-status.ts): pushed at initialize, at each new
// session, after a sign-in or out and when a prompt starts, only when it
// changed.
const authStatusMethod = "_auth/status_update"

// maxTier bounds the tier's runes.
const maxTier = 40

// Tier reads the adapter's account notice. Only the kind and the plan are
// decoded; the email, organization, label and detail are never read.
func (Plugin) Tier(method string, params json.RawMessage) (string, bool) {
	if method != authStatusMethod {
		return "", false
	}
	var v struct {
		AuthStatus *struct {
			Kind    string `json:"kind"`
			Account *struct {
				Plan *string `json:"plan"`
			} `json:"account"`
		} `json:"authStatus"`
	}
	if json.Unmarshal(params, &v) != nil || v.AuthStatus == nil {
		return "", false
	}
	s := v.AuthStatus
	if s.Kind != "account" || s.Account == nil || s.Account.Plan == nil {
		return "", true
	}
	return plainTier(*s.Account.Plan), true
}

// plainTier is a tier as one line of printable text, at most maxTier
// runes.
func plainTier(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s))
	if r := []rune(s); len(r) > maxTier {
		s = strings.TrimSpace(string(r[:maxTier]))
	}
	return s
}
