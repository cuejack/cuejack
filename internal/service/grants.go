package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// grantRevoked is the error text of a call whose grant was revoked.
const grantRevoked = "The grant of this caller was revoked. Ask the owner for a new grant."

// TokenPrefix starts every token the owner issues, so a token found in a
// file or a log can be recognised as Cuejack's.
const TokenPrefix = "cjk_"

// RemoteGrant is a remote grant as the owner sees it: never its token, which only
// its creation returns, once.
type RemoteGrant struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
	RevokedAt string `json:"revokedAt,omitempty"`
	UsedAt    string `json:"usedAt,omitempty"`
	// Left counts the handles that left when this revocation took effect.
	Left int `json:"left,omitempty"`
	// AllMacs and Risky are its scope (remote-oauth.md): whether it may
	// reach the owner's paired machines, and its Risky steps level (ask,
	// agents or never).
	AllMacs bool   `json:"allMacs"`
	Risky   string `json:"risky"`
	// Wakes says how a channel wakes one of its handles (the channel's
	// label, for "Wakes by ..."), "" when none is subscribed; LastWakeAt is
	// when a push last reached it.
	Wakes      string `json:"wakes,omitempty"`
	LastWakeAt string `json:"lastWakeAt,omitempty"`
}

// GrantScopeRequest changes an app grant's scope.
type GrantScopeRequest struct {
	AllMacs bool   `json:"allMacs"`
	Risky   string `json:"risky"`
}

// IssuedGrant is a new grant with its bearer token, shown once.
type IssuedGrant struct {
	RemoteGrant
	Token string `json:"token"`
}

type GrantRequest struct {
	Name string `json:"name"`
}

type GrantList struct {
	Grants []RemoteGrant `json:"grants"`
}

func (s *Service) wireGrant(g task.Grant) RemoteGrant {
	out := RemoteGrant{ID: g.ID, Name: g.Name, CreatedAt: g.CreatedAt, RevokedAt: g.RevokedAt, UsedAt: g.UsedAt,
		AllMacs: g.AllMacs, Risky: g.Risky, LastWakeAt: g.LastPushAt}
	if g.Channel != "" {
		// Every subscription is MCP Events by webhook (events.md).
		out.Wakes = "MCP events"
	}
	return out
}

var grantMessages = messages{
	invalid:  "A grant needs a name: one line of 1 to 128 bytes.",
	notFound: "No grant has this id. List the grants with cuejack grant list.",
}

// CreateGrant records a grant for one application or installation of the
// remote MCP endpoint and returns its bearer token: 256 random bits, stored
// only as a SHA-256 hash. Owner only.
func (s *Service) CreateGrant(ctx context.Context, role Role, in GrantRequest) (IssuedGrant, error) {
	if err := require(role, Owner, "creating a grant"); err != nil {
		return IssuedGrant{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 128 || strings.ContainsAny(name, "\n\r") {
		return IssuedGrant{}, fail(InvalidArgument, grantMessages.invalid)
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return IssuedGrant{}, fail(Internal, "internal service error")
	}
	token := TokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	g, err := s.store.CreateGrant(ctx, name, task.TokenHash(token))
	if err != nil {
		return IssuedGrant{}, translate(err, grantMessages)
	}
	return IssuedGrant{RemoteGrant: s.wireGrant(g), Token: token}, nil
}

// Grants lists every grant, revoked ones included. Owner only.
func (s *Service) Grants(ctx context.Context, role Role) (GrantList, error) {
	if err := require(role, Owner, "listing grants"); err != nil {
		return GrantList{}, err
	}
	list, err := s.store.Grants(ctx)
	if err != nil {
		return GrantList{}, translate(err, grantMessages)
	}
	out := GrantList{Grants: make([]RemoteGrant, 0, len(list))}
	for _, g := range list {
		out.Grants = append(out.Grants, s.wireGrant(g))
	}
	return out, nil
}

// RevokeGrant revokes a grant for good: its token stops at the next
// request, its calls and waiting reads fail at their next commit or
// re-read, and its handles leave. Work it delegated is not stopped.
// Owner only.
func (s *Service) RevokeGrant(ctx context.Context, role Role, id string) (RemoteGrant, error) {
	if err := require(role, Owner, "revoking a grant"); err != nil {
		return RemoteGrant{}, err
	}
	g, left, err := s.store.RevokeGrant(ctx, id)
	if err != nil {
		return RemoteGrant{}, translate(err, grantMessages)
	}
	if s.tables != nil {
		// Its handles left their seats in the revocation's transaction.
		s.tables.SeatsChanged(ctx)
	}
	out := s.wireGrant(g)
	out.Left = left
	return out, nil
}

// SetGrantScope changes an active app grant's scope: Use all my Macs and
// Risky steps. It applies from the grant's next call. Owner only.
func (s *Service) SetGrantScope(ctx context.Context, role Role, id string, in GrantScopeRequest) (RemoteGrant, error) {
	if err := require(role, Owner, "changing a grant's scope"); err != nil {
		return RemoteGrant{}, err
	}
	if !task.ValidRisky(in.Risky) {
		return RemoteGrant{}, fail(InvalidArgument, "risky is ask, agents or never.")
	}
	g, err := s.store.SetGrantScope(ctx, id, task.GrantScope{AllMacs: in.AllMacs, Risky: in.Risky})
	if errors.Is(err, task.ErrGrantRevoked) {
		return RemoteGrant{}, fail(Conflict, "The grant was revoked. Its scope does not change.")
	}
	return s.wireGrant(g), translate(err, grantMessages)
}

// CreateConsentGrant records the grant of an approved agent connection with its first refresh token. The authorization server calls
// it when the client redeems its authorization code: the code, PKCE and
// the owner's approval are its authority.
func (s *Service) CreateConsentGrant(ctx context.Context, in task.OAuthGrant) (RemoteGrant, error) {
	g, err := s.store.CreateOAuthGrant(ctx, in)
	return s.wireGrant(g), err
}

// RefreshConsentGrant rotates a consent grant's refresh token (task.RotateRefresh).
func (s *Service) RefreshConsentGrant(ctx context.Context, oldHash, clientID, resource, newHash string, expires time.Time) (RemoteGrant, error) {
	g, err := s.store.RotateRefresh(ctx, oldHash, clientID, resource, newHash, expires)
	return s.wireGrant(g), err
}

// ActiveGrant returns an app grant while it is active and records its use:
// the check of an OAuth access token's grant at each request. Any other is
// ErrUnauthenticated.
func (s *Service) ActiveGrant(ctx context.Context, id string) (RemoteGrant, error) {
	g, err := s.store.ActiveGrant(ctx, id)
	switch {
	case errors.Is(err, task.ErrNotFound), errors.Is(err, task.ErrGrantRevoked):
		return RemoteGrant{}, ErrUnauthenticated
	case err != nil:
		return RemoteGrant{}, err
	}
	return s.wireGrant(g), nil
}

// ErrUnauthenticated: a bearer token that names no active grant.
var ErrUnauthenticated = errors.New("the token names no active grant")

// Authenticate returns the active grant of an owner-issued bearer token
// and records its use. Any other token, a revoked one included, is
// ErrUnauthenticated; the reason is not told to the caller. It is the
// opaque-token check of the remote MCP endpoint (mcp.Tokens); a later
// OAuth verifier takes its place behind the same interface.
func (s *Service) Authenticate(ctx context.Context, token string) (RemoteGrant, error) {
	if !strings.HasPrefix(token, TokenPrefix) || len(token) > 256 {
		return RemoteGrant{}, ErrUnauthenticated
	}
	g, err := s.store.GrantByToken(ctx, task.TokenHash(token))
	switch {
	case errors.Is(err, task.ErrNotFound), errors.Is(err, task.ErrGrantRevoked):
		return RemoteGrant{}, ErrUnauthenticated
	case err != nil:
		return RemoteGrant{}, err
	}
	return s.wireGrant(g), nil
}
