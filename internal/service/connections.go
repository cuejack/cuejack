package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// Connections are the agents' consents that wait for the owner
// (remote-oauth.md): a browser opened the daemon's authorization page,
// which shows a short code; the owner compares it and approves or denies
// it in the menu bar, the app or the CLI, choosing the grant's scope. They
// live in memory only: a daemon restart drops them, and the browser's
// page then says the request expired.

// The states of a connection request.
const (
	ConnectionWaiting  = "waiting"
	ConnectionApproved = "approved"
	ConnectionDenied   = "denied"
	ConnectionExpired  = "expired"
	// ConnectionDone: approved, and the browser was sent back to the client
	// with its authorization code.
	ConnectionDone = "done"
)

const (
	// ConnectionTTL is how long a connection request waits for the owner.
	ConnectionTTL = 10 * time.Minute
	// maxWaitingConnections bounds the requests that wait at once, so an
	// unknown caller cannot fill the owner's Need you.
	maxWaitingConnections = 8
	// connectionKeep is how long an ended request still answers its page.
	connectionKeep = 10 * time.Minute
	// codeAlphabet has no 0, 1, I, L or O, which read alike.
	codeAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"
)

// ConnectionRequest is what the authorization server knows of the client
// that asks: its name and the host it is known by (its metadata document's
// or its redirect address's).
type ConnectionRequest struct {
	Client     string
	ClientHost string
}

// Connection is one connection request as the owner sees it.
type Connection struct {
	// Code is the short code the browser shows (K7Q-49M); the owner names
	// the request by it.
	Code       string `json:"code"`
	Client     string `json:"client"`
	ClientHost string `json:"clientHost,omitempty"`
	State      string `json:"state"`
	CreatedAt  string `json:"createdAt"`
	ExpiresAt  string `json:"expiresAt"`
	// AllMacs and Risky are the scope the owner approved.
	AllMacs bool   `json:"allMacs"`
	Risky   string `json:"risky,omitempty"`
}

// ConnectionDecision is the owner's answer to a connection request:
// approve with a scope, or deny.
type ConnectionDecision struct {
	Approve bool `json:"approve"`
	// AllMacs: the grant may delegate to and reach the owner's paired
	// machines; nil is on, the default.
	AllMacs *bool `json:"allMacs,omitempty"`
	// Risky is the Risky steps level: ask, agents (the default) or never.
	Risky string `json:"risky,omitempty"`
}

type ConnectionList struct {
	Connections []Connection `json:"connections"`
}

type connection struct {
	Connection
	created, expires time.Time
	ended            time.Time
}

type connectionBook struct {
	mu sync.Mutex
	// byRequest holds requests by the browser's request id, which only the
	// authorization page knows.
	byRequest map[string]*connection
	rev       *memoryRevision
}

// sweep ends what expired and forgets what ended long ago. Hold mu.
func (b *connectionBook) sweep(now time.Time) {
	for id, c := range b.byRequest {
		if (c.State == ConnectionWaiting || c.State == ConnectionApproved) && !now.Before(c.expires) {
			c.State, c.ended = ConnectionExpired, now
			b.rev.add()
		}
		if !c.ended.IsZero() && now.Sub(c.ended) > connectionKeep {
			delete(b.byRequest, id)
		}
	}
}

var errTooManyConnections = errors.New("too many connection requests wait")

// OpenConnection records a connection request for the owner and returns
// the browser's request id and the code it shows. It is called by the
// authorization server for a browser it does not know; it grants nothing.
func (s *Service) OpenConnection(in ConnectionRequest) (request string, out Connection, err error) {
	b := &s.connections
	b.mu.Lock()
	defer b.mu.Unlock()
	now := s.now()
	b.sweep(now)
	waiting := 0
	codes := map[string]bool{}
	for _, c := range b.byRequest {
		if c.State == ConnectionWaiting {
			waiting++
		}
		codes[c.Code] = true
	}
	if waiting >= maxWaitingConnections {
		return "", Connection{}, errTooManyConnections
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", Connection{}, err
	}
	request = hex.EncodeToString(raw)
	code := ""
	for code == "" || codes[code] {
		if code, err = connectionCode(); err != nil {
			return "", Connection{}, err
		}
	}
	if b.byRequest == nil {
		b.byRequest = map[string]*connection{}
	}
	c := &connection{Connection: Connection{Code: code, Client: oneLine(clean(in.Client, 80)), ClientHost: oneLine(clean(in.ClientHost, 253)),
		State: ConnectionWaiting, CreatedAt: task.Stamp(now), ExpiresAt: task.Stamp(now.Add(ConnectionTTL))}, created: now, expires: now.Add(ConnectionTTL)}
	b.byRequest[request] = c
	b.rev.add()
	return request, c.Connection, nil
}

// connectionCode is six characters of codeAlphabet as XXX-XXX.
func connectionCode() (string, error) {
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	var out strings.Builder
	for i, v := range raw {
		if i == 3 {
			out.WriteByte('-')
		}
		// 256 % 31 leaves a small bias, which a code to compare by eye
		// does not mind.
		out.WriteByte(codeAlphabet[int(v)%len(codeAlphabet)])
	}
	return out.String(), nil
}

// SetCloudURL sets the connector URL the status shows while the cloud
// ingress serves (Status.CloudURL).
func (s *Service) SetCloudURL(url string) { s.cloudURL = url }

// ConnectionState reads a connection request by the browser's request id.
func (s *Service) ConnectionState(request string) (Connection, bool) {
	b := &s.connections
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweep(s.now())
	c, ok := b.byRequest[request]
	if !ok {
		return Connection{}, false
	}
	return c.Connection, true
}

// RedeemConnection ends an approved request once: the first call gets it
// approved and moves it to done; any later one gets it as it is.
func (s *Service) RedeemConnection(request string) (Connection, bool) {
	b := &s.connections
	b.mu.Lock()
	defer b.mu.Unlock()
	now := s.now()
	b.sweep(now)
	c, ok := b.byRequest[request]
	if !ok {
		return Connection{}, false
	}
	out := c.Connection
	if c.State == ConnectionApproved {
		c.State, c.ended = ConnectionDone, now
		b.rev.add()
	}
	return out, true
}

var connectionMessages = messages{
	invalid:  "Give the code that the browser shows, such as K7Q-49M, and risky ask, agents or never.",
	notFound: "No connection request waits with this code. It may have expired (after 10 minutes) or been answered. cuejack remote connections lists the waiting ones.",
}

// Connections lists the connection requests that wait for the owner,
// oldest first. Owner only.
func (s *Service) Connections(ctx context.Context, role Role) (ConnectionList, error) {
	if err := require(role, Owner, "listing connection requests"); err != nil {
		return ConnectionList{}, err
	}
	return ConnectionList{Connections: s.waitingConnections()}, nil
}

func (s *Service) waitingConnections() []Connection {
	b := &s.connections
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweep(s.now())
	out := []Connection{}
	for _, c := range b.byRequest {
		if c.State == ConnectionWaiting {
			out = append(out, c.Connection)
		}
	}
	slices.SortFunc(out, func(a, b Connection) int { return strings.Compare(a.CreatedAt, b.CreatedAt) })
	return out
}

// DecideConnection approves a waiting connection request with a scope,
// or denies it. The browser's page continues by itself. Owner only.
func (s *Service) DecideConnection(ctx context.Context, role Role, code string, in ConnectionDecision) (Connection, error) {
	if err := require(role, Owner, "answering a connection request"); err != nil {
		return Connection{}, err
	}
	code = strings.ToUpper(strings.TrimSpace(code))
	if len(code) == 6 && !strings.Contains(code, "-") {
		code = code[:3] + "-" + code[3:]
	}
	if in.Risky == "" {
		in.Risky = task.RiskyAgents
	}
	allMacs := in.AllMacs == nil || *in.AllMacs
	if len(code) != 7 || !task.ValidRisky(in.Risky) {
		return Connection{}, fail(InvalidArgument, connectionMessages.invalid)
	}
	b := &s.connections
	b.mu.Lock()
	defer b.mu.Unlock()
	now := s.now()
	b.sweep(now)
	for _, c := range b.byRequest {
		if c.Code != code || c.State != ConnectionWaiting {
			continue
		}
		if in.Approve {
			c.State, c.AllMacs, c.Risky = ConnectionApproved, allMacs, in.Risky
		} else {
			c.State, c.ended = ConnectionDenied, now
		}
		b.rev.add()
		return c.Connection, nil
	}
	return Connection{}, fail(NotFound, connectionMessages.notFound)
}
