package service

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/route"
	"github.com/cuejack/cuejack/internal/task"
)

// InvitationTTL is how long a machine invitation works, on B's clock.
const InvitationTTL = 10 * time.Minute

// pairWait bounds one pairing call to another machine.
const pairWait = 8 * time.Second

// Federation is the daemon's federation setup, given at start
// (federation.md).
type Federation struct {
	// StateDir holds machines/, A's credentials per pairing.
	StateDir string
	// RuntimeID is minted at every daemon start; B's health gives it and
	// every other route requires it.
	RuntimeID string
	// Key is this machine's Mac key, the federation room's host key and the pin
	// in its codes: made at the first use and recorded in the ledger.
	Key func(context.Context) (*relay.MacKey, error)
	// Open has the federation room open at the relay and waits for it; the
	// room stays needed until done is called.
	Open func(context.Context) (url string, done func(), err error)
	// Hosting tells the federation room's keeper that an invitation or a
	// grant may have appeared; nil does nothing.
	Hosting func()
	// Transport wraps A's transport to other machines (tests inject
	// faults); nil in the daemon.
	Transport func(http.RoundTripper) http.RoundTripper
	// Wake gives the channel that a wake from sleep or a network change
	// closes (connector.WakeC): it cuts the view and import workers'
	// retry waits; nil cuts none.
	Wake func() <-chan struct{}
	// Routes is what this machine's running direct listener accepts, as
	// its health advertises it: fixed at the start.
	Routes []string
	// Hints gives the IPs of the routes' names on this machine for the
	// health answer; nil gives none.
	Hints *federation.DialHints
	// RouteMemory is the one memory of the routes to every paired machine; nil
	// is a new one (tests give one with their clock).
	RouteMemory *route.Memory
	// DirectClient makes the upgrade request to a direct address; nil is
	// federation's (tests give one that reaches their listener).
	DirectClient *http.Client
}

// SetFederation gives the service the daemon's federation setup.
func (s *Service) SetFederation(f Federation) {
	if f.RouteMemory == nil {
		f.RouteMemory = route.NewMemory()
	}
	s.fed = f
}

// MachineIdentity is this machine's federation identity as the owner sees
// it. RestoredAt set means quarantine.
type MachineIdentity struct {
	MachineID string `json:"machineId"`
	// DisplayName is this machine's display name.
	DisplayName string `json:"displayName,omitempty"`
	Epoch       string `json:"epoch"`
	RestoredAt  string `json:"restoredAt,omitempty"`
	// Pin is the fingerprint of this machine's Mac key, once federation made
	// it.
	Pin string `json:"pin,omitempty"`
}

// MachineGrant is a machine grant this machine gave (B's side).
type MachineGrant struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	MachineID string            `json:"machineId"`
	PairingID string            `json:"pairingId"`
	Scopes    federation.Scopes `json:"scopes"`
	CreatedAt string            `json:"createdAt"`
	UsedAt    string            `json:"usedAt,omitempty"`
	RevokedAt string            `json:"revokedAt,omitempty"`
	// Left counts the handles that left when this revocation took effect.
	Left int `json:"left,omitempty"`
	// NoticesExported is the last sequence of the grant's notice stream
	// under this machine's epoch; NoticesAcked the prefix the paired
	// machine acknowledged.
	NoticesExported int64 `json:"noticesExported,omitempty"`
	NoticesAcked    int64 `json:"noticesAcked,omitempty"`
}

// PairedMachine is a machine this one paired with (A's side).
type PairedMachine struct {
	PairingID string `json:"pairingId"`
	Name      string `json:"name"`
	// DisplayName is the machine's display name; only machine list sets it.
	DisplayName   string            `json:"displayName,omitempty"`
	MachineID     string            `json:"machineId"`
	Address       string            `json:"address"`
	State         string            `json:"state"`
	Reason        string            `json:"reason,omitempty"`
	GrantID       string            `json:"grantId,omitempty"`
	Scopes        federation.Scopes `json:"scopes"`
	AcceptedEpoch string            `json:"acceptedEpoch,omitempty"`
	LastError     string            `json:"lastError,omitempty"`
	// FilesWait says the import from the machine waits for room for its
	// report files; only a pull that gets them clears it, or the end of
	// the pairing's import worker. Shown for an active pairing only.
	FilesWait *FilesWait `json:"filesWait,omitempty"`
	// NoticesImported is the prefix of that machine's notice stream
	// imported under the accepted epoch; NoticesKept counts the notices
	// of it that reached no originator: no forward of this pairing named
	// their task, or their reference is of another history.
	NoticesImported int64  `json:"noticesImported,omitempty"`
	NoticesKept     int    `json:"noticesKept,omitempty"`
	CreatedAt       string `json:"createdAt"`
	UpdatedAt       string `json:"updatedAt"`
	// Made is out for a pairing machine add made, back for one the other
	// machine's invitation to pair back made. Direction is both, "out only" or
	// "in only"; Why says what the missing direction waits for.
	Made      string `json:"made"`
	Direction string `json:"direction,omitempty"`
	Why       string `json:"why,omitempty"`
	// OwnerSync is the owner sync state with the machine; only machine list
	// sets it.
	OwnerSync *OwnerSync `json:"ownerSync,omitempty"`
	// TypedAddresses are the direct addresses that the owner typed;
	// LearnedAddresses are the ones the machine's newest health answer
	// named, and only machine list sets them.
	TypedAddresses   []federation.TypedAddress `json:"typedAddresses,omitempty"`
	LearnedAddresses []string                  `json:"learnedAddresses,omitempty"`
	// UnusableAddresses are the typed entries that are not addresses.
	UnusableAddresses []string `json:"unusableAddresses,omitempty"`
}

// MachineList is the owner's view of federation: this machine's identity,
// the grants it gave and the machines it paired with.
type MachineList struct {
	Identity MachineIdentity `json:"identity"`
	Granted  []MachineGrant  `json:"granted"`
	Paired   []PairedMachine `json:"paired"`
	// OwnerConflicts are the owner settings this machine had set that
	// sync replaced, newest first.
	OwnerConflicts []OwnerConflict `json:"ownerConflicts"`
}

type InviteRequest struct {
	// Name is what this machine calls the invited one.
	Name     string   `json:"name"`
	Projects []string `json:"projects"`
	NoView   bool     `json:"noView,omitempty"`
}

// MachineInvitation is a new invitation with its code, shown once.
type MachineInvitation struct {
	Name string `json:"name"`
	Code string `json:"code"`
	// Relay is the relay whose federation room the code names.
	Relay     string            `json:"relay"`
	Scopes    federation.Scopes `json:"scopes"`
	ExpiresAt string            `json:"expiresAt"`
}

type AddMachineRequest struct {
	Code string `json:"code"`
	// Name is what this machine calls the other one; "" takes the code's.
	Name string `json:"name,omitempty"`
	// Projects are the directories on this machine the back grant may delegate
	// in.
	Projects []string `json:"projects,omitempty"`
}

var machineMessages = messages{
	invalid:  "A machine name is 1 to 32 lower-case letters, digits or hyphens, starting with a letter or digit.",
	notFound: "No machine has this name or id. To list them, give your user this command: cuejack machine list.",
	conflict: "Another machine has this name. Give another one with --name.",
}

func scopesOf(s task.Scopes) federation.Scopes {
	return federation.Scopes{Projects: s.Projects, View: s.View}
}

func wireMachineGrant(g task.Grant) MachineGrant {
	return MachineGrant{ID: g.ID, Name: g.Name, MachineID: g.MachineID, PairingID: g.PairingID, Scopes: scopesOf(g.Scopes),
		CreatedAt: g.CreatedAt, UsedAt: g.UsedAt, RevokedAt: g.RevokedAt}
}

func wireMachine(m task.Machine) PairedMachine {
	return PairedMachine{PairingID: m.PairingID, Name: m.Name, MachineID: m.MachineID, Address: m.Address, State: m.State,
		Reason: m.Reason, GrantID: m.GrantID, Scopes: scopesOf(m.Scopes), AcceptedEpoch: m.AcceptedEpoch,
		LastError: m.LastError, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt, Made: m.Direction, TypedAddresses: typedOf(m.Typed),
		UnusableAddresses: federation.Unusable(typedOf(m.Typed))}
}

func (s *Service) machineIdentity(i task.Identity) MachineIdentity {
	return MachineIdentity{MachineID: i.MachineID, Epoch: i.Epoch, RestoredAt: i.RestoredAt, Pin: i.KeyFingerprint}
}

// Machines lists this machine's identity, the machine grants it gave and
// the machines it paired with. Owner only.
func (s *Service) Machines(ctx context.Context, role Role) (MachineList, error) {
	if err := require(role, Owner, "listing machines"); err != nil {
		return MachineList{}, err
	}
	id, err := s.store.Identity(ctx)
	if err != nil {
		return MachineList{}, translate(err, machineMessages)
	}
	grants, err := s.store.MachineGrants(ctx)
	if err != nil {
		return MachineList{}, translate(err, machineMessages)
	}
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return MachineList{}, translate(err, machineMessages)
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return MachineList{}, translate(err, machineMessages)
	}
	out := MachineList{Identity: s.machineIdentity(id), Granted: []MachineGrant{}, Paired: []PairedMachine{}}
	out.Identity.DisplayName = DisplayName(settings.MachineNames, id.MachineID, HostName())
	names := map[string]string{id.MachineID: out.Identity.DisplayName}
	now := time.Now()
	granted := grantedMachines(grants)
	for _, g := range grants {
		w := wireMachineGrant(g)
		if w.NoticesAcked, w.NoticesExported, err = s.store.LinkStream(ctx, g.ID); err != nil {
			return MachineList{}, translate(err, machineMessages)
		}
		out.Granted = append(out.Granted, w)
	}
	for _, m := range machines {
		w := wireMachine(m)
		w.DisplayName = DisplayName(settings.MachineNames, m.MachineID, m.Name)
		if m.State == "active" {
			// Only an active pairing imports: an ended one waits for nothing.
			w.FilesWait = s.waits.get(m.PairingID)
		}
		if m.AcceptedEpoch != "" {
			in, err := s.store.Imports(ctx, m.PairingID, m.AcceptedEpoch)
			if err != nil {
				return MachineList{}, translate(err, machineMessages)
			}
			w.NoticesImported, w.NoticesKept = in.Cursor, in.Outcomes[task.ImportUnmatched]+in.Outcomes[task.ImportFrozen]
		}
		if w.Direction, w.Why, err = s.direction(ctx, m, granted[m.MachineID]); err != nil {
			return MachineList{}, translate(err, machineMessages)
		}
		if m.State == "active" || names[m.MachineID] == "" {
			names[m.MachineID] = w.DisplayName
		}
		if m.State == "active" {
			seen, reachable := s.views.ownerOf(m.PairingID)
			sync := ownerSync(w.DisplayName, id.Restored(), seen, reachable, now)
			w.OwnerSync = &sync
		}
		w.LearnedAddresses = s.learned(m.PairingID)
		out.Paired = append(out.Paired, w)
	}
	for mid, name := range settings.MachineNames {
		if names[mid] == "" {
			names[mid] = name
		}
	}
	if out.OwnerConflicts, err = s.ownerConflicts(ctx, names); err != nil {
		return MachineList{}, err
	}
	return out, nil
}

// InviteMachine records an invitation for another machine and returns its
// code, once: B's machine id, its federation room at the relay and its
// Mac key (the pin), a 256-bit secret (stored only as its SHA-256) and
// the scopes. The room is open at the relay before there is a code; without
// it there is none. Projects are canonical directories (symlinks resolved).
// Owner only.
func (s *Service) InviteMachine(ctx context.Context, role Role, in InviteRequest) (MachineInvitation, error) {
	if err := require(role, Owner, "inviting a machine"); err != nil {
		return MachineInvitation{}, err
	}
	if !task.MachineName.MatchString(in.Name) {
		return MachineInvitation{}, fail(InvalidArgument, machineMessages.invalid)
	}
	if len(in.Projects) > 16 {
		return MachineInvitation{}, fail(InvalidArgument, "Give at most 16 project directories with --project.")
	}
	if len(in.Projects) == 0 && in.NoView {
		return MachineInvitation{}, fail(InvalidArgument, "The grant gives nothing: give a project directory with --project, or keep the view scope (drop --no-view).")
	}
	roots, err := canonicalRoots(in.Projects)
	if err != nil {
		return MachineInvitation{}, err
	}
	scopes := task.Scopes{View: !in.NoView, Projects: roots}
	secret, err := newSecret()
	if err != nil {
		return MachineInvitation{}, fail(Internal, "internal service error")
	}
	id, err := s.store.Identity(ctx)
	if err != nil {
		return MachineInvitation{}, translate(err, machineMessages)
	}
	room, err := s.ownRoom(ctx)
	if err != nil {
		return MachineInvitation{}, err
	}
	// The code names the relay that has the room, also when the setting changed
	// since.
	base, done, err := s.fed.Open(ctx)
	if err != nil {
		return MachineInvitation{}, fail(Unavailable, relayFailed(base, err))
	}
	// The invitation is stored then, or not: the room's keeper reads it.
	defer done()
	room.Relay = base
	code := federation.Code{MachineID: id.MachineID, Name: HostName(), Relay: room.Relay, Room: room.Room, Key: room.Key,
		Secret: secret, Projects: scopes.Projects, View: scopes.View}
	if !code.Fits() {
		return MachineInvitation{}, fail(InvalidArgument, "The project directories do not fit in the code (4096 bytes). Give fewer or shorter directories with --project.")
	}
	at := time.Now()
	inv, err := s.store.CreateInvitation(ctx, in.Name, task.TokenHash(secret), scopes, at, at.Add(InvitationTTL))
	if err != nil {
		return MachineInvitation{}, translate(err, machineMessages)
	}
	return MachineInvitation{Name: inv.Name, Code: code.String(), Relay: room.Relay, Scopes: scopesOf(scopes), ExpiresAt: inv.ExpiresAt}, nil
}

// newSecret is an invitation secret: cjs_ and 256 random bits.
func newSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return federation.SecretPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// A room is this machine's federation room as its codes name it: the relay
// setting's URL, the room id and the Mac key in hex.
type room struct{ Relay, Room, Key string }

// ownRoom is this machine's federation room; it makes the Mac key at
// the first use.
func (s *Service) ownRoom(ctx context.Context) (room, error) {
	st, err := s.store.Settings(ctx)
	if err != nil {
		return room{}, translate(err, messages{})
	}
	base := st.Relay()
	if len(base) > federation.MaxRelayURL || !task.RelayURLValid(base) {
		return room{}, fail(Unavailable, fmt.Sprintf("The relay URL must be a wss URL of at most %d bytes for federation. To change it, give your user this command: cuejack admin settings --relay-url URL.", federation.MaxRelayURL))
	}
	if s.fed.Key == nil {
		return room{}, fail(Unavailable, "Federation is not available in this daemon.")
	}
	key, err := s.fed.Key(ctx)
	if err != nil {
		return room{}, fail(Unavailable, "This machine's Mac key cannot be used: "+err.Error())
	}
	return room{Relay: base, Room: federation.RoomID(key), Key: hex.EncodeToString(key.Public().Bytes())}, nil
}

// hosting wakes the federation room's keeper.
func (s *Service) hosting() {
	if s.fed.Hosting != nil {
		s.fed.Hosting()
	}
}

// canonicalRoots are project directories as canonical roots, without
// repeats.
func canonicalRoots(projects []string) ([]string, error) {
	roots := []string{}
	for _, p := range projects {
		root, err := canonicalDir(p)
		if err != nil {
			return nil, fail(InvalidArgument, fmt.Sprintf("Project %q is not a directory on this machine.", p))
		}
		if !containsString(roots, root) {
			roots = append(roots, root)
		}
	}
	return roots, nil
}

func canonicalDir(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("not a directory")
	}
	return root, nil
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// HostName is this machine's suggested name in its codes, and its name
// in the menu bar without a display name: the host name's first label in lower case, or
// "machine".
func HostName() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(strings.ToLower(h), ".")
	h = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '-'
	}, h)
	h = strings.Trim(h, "-")
	if len(h) > 32 {
		h = h[:32]
	}
	if !task.MachineName.MatchString(h) {
		return "machine"
	}
	return h
}

// RevokeMachine revokes a machine grant this machine gave, by grant id or by
// the name of exactly one active machine grant. Owner only.
func (s *Service) RevokeMachine(ctx context.Context, role Role, ref string) (MachineGrant, error) {
	// The federation room closes when its last grant ends.
	defer s.hosting()
	if err := require(role, Owner, "revoking a machine"); err != nil {
		return MachineGrant{}, err
	}
	grants, err := s.store.MachineGrants(ctx)
	if err != nil {
		return MachineGrant{}, translate(err, machineMessages)
	}
	var match []task.Grant
	for _, g := range grants {
		if g.ID == ref {
			match = []task.Grant{g}
			break
		}
		if g.Name == ref && g.RevokedAt == "" {
			match = append(match, g)
		}
	}
	switch len(match) {
	case 0:
		return MachineGrant{}, fail(NotFound, "No machine grant has this id, and no active one this name. To list them, give your user this command: cuejack machine list.")
	case 1:
	default:
		return MachineGrant{}, fail(InvalidArgument, "Two active machine grants have this name. Give the grant id.")
	}
	g, left, removed, err := s.store.RevokeMachineGrant(ctx, match[0].ID)
	if err != nil {
		return MachineGrant{}, translate(err, machineMessages)
	}
	for _, m := range removed {
		if err := os.RemoveAll(s.machineDir(m.PairingID)); err != nil {
			return MachineGrant{}, fail(Internal, "The grant is revoked and pairing "+m.Name+" removed, but its credential could not be deleted: "+err.Error())
		}
	}
	out := wireMachineGrant(g)
	out.Left = left
	return out, nil
}

// ReleaseRestore ends the quarantine of a declared restore. The history
// epoch stays the one the restore minted. Owner only.
func (s *Service) ReleaseRestore(ctx context.Context, role Role) (MachineIdentity, error) {
	if err := require(role, Owner, "releasing the quarantine"); err != nil {
		return MachineIdentity{}, err
	}
	id, err := s.store.ReleaseRestored(ctx)
	if err != nil {
		return MachineIdentity{}, translate(err, machineMessages)
	}
	s.wakePairings()
	return s.machineIdentity(id), nil
}

// ErrUnpaired: a presented key or pairing secret that names no active
// grant or invitation. The reason is not told to the caller.
var ErrUnpaired = errors.New("the key or secret names no active machine grant or invitation")

var quarantine = fail(Unavailable, "This machine's ledger was restored. Its links are in quarantine until the owner releases it; give your user this command: cuejack machine release.")

// Pair is B's pair route: presented is the fingerprint of the key A presented
// on the connection, target the machine id A expects.
func (s *Service) Pair(ctx context.Context, presented, target string, in federation.PairRequest) (federation.PairAnswer, error) {
	id, err := s.store.Identity(ctx)
	if err != nil {
		return federation.PairAnswer{}, translate(err, machineMessages)
	}
	if target != id.MachineID {
		return federation.PairAnswer{}, wrongMachine
	}
	if in.Fingerprint != presented || !strings.HasPrefix(in.Secret, federation.SecretPrefix) || len(in.Secret) > 256 {
		return federation.PairAnswer{}, ErrUnpaired
	}
	if !federation.MachineID(in.MachineID) || in.MachineID == id.MachineID {
		return federation.PairAnswer{}, fail(InvalidArgument, "The pairing needs the calling machine's own id.")
	}
	g, reason, err := s.store.Pair(ctx, task.PairRequest{SecretHash: task.TokenHash(in.Secret), PairingID: in.PairingID,
		MachineID: in.MachineID, Fingerprint: presented}, time.Now())
	switch {
	case errors.Is(err, task.ErrNotFound):
		return federation.PairAnswer{}, ErrUnpaired
	case errors.Is(err, task.ErrQuarantine):
		return federation.PairAnswer{}, quarantine
	case err != nil:
		return federation.PairAnswer{}, translate(err, messages{invalid: "The pairing id must be 1 to 64 bytes."})
	case reason != "":
		return federation.PairAnswer{Reason: reason}, nil
	}
	return federation.PairAnswer{GrantID: g.ID, MachineID: id.MachineID, Epoch: id.Epoch, Scopes: scopesOf(g.Scopes)}, nil
}

var wrongMachine = fail(Conflict, "This is not the machine you expect.")

// Admission is what a federation request presents before any handler
// runs: the key's fingerprint and the identity headers.
type Admission struct {
	Fingerprint string
	Target      string
	Runtime     string
	Epoch       string
	Source      string
	// NeedRuntime: every route but health requires the runtime id.
	NeedRuntime bool
	// Mutation: a change, a pull or an ack; it requires the epoch, and
	// quarantine refuses it.
	Mutation bool
}

// Admit is B's admission of one federation request, on every request of a
// connection. Later routes check the epoch again in the transaction of their
// effect.
func (s *Service) Admit(ctx context.Context, a Admission) (MachineGrant, federation.Health, error) {
	g, err := s.store.GrantByKey(ctx, a.Fingerprint)
	switch {
	case errors.Is(err, task.ErrGrantRevoked):
		// The refusal does not depend on the record: without it the room stays.
		if err := s.store.MachineTold(ctx, a.Fingerprint); err != nil {
			s.logf("federation: record a refused machine: %v", err)
		}
		return MachineGrant{}, federation.Health{}, ErrUnpaired
	case errors.Is(err, task.ErrNotFound):
		return MachineGrant{}, federation.Health{}, ErrUnpaired
	case err != nil:
		return MachineGrant{}, federation.Health{}, translate(err, machineMessages)
	}
	h, err := s.FederationHealth(ctx)
	if err != nil {
		return MachineGrant{}, federation.Health{}, err
	}
	switch {
	case a.Source != g.MachineID:
		return MachineGrant{}, h, fail(PermissionDenied, "The source machine id is not the one this key paired as.")
	case a.Target != h.MachineID:
		return MachineGrant{}, h, wrongMachine
	case a.NeedRuntime && a.Runtime != h.RuntimeID:
		return MachineGrant{}, h, fail(Conflict, "This machine restarted or is another one. Read its health again.")
	case a.Mutation && h.Restored:
		return MachineGrant{}, h, quarantine
	case a.Mutation && a.Epoch != h.Epoch:
		return MachineGrant{}, h, fail(Conflict, "This machine's history changed.")
	}
	return wireMachineGrant(g), h, nil
}

// GrantedKey says whether fingerprint is the key of an active machine grant:
// the direct route's handshake admits only those. Any other key is ErrUnpaired.
// It records the use as Admit does.
func (s *Service) GrantedKey(ctx context.Context, fingerprint string) error {
	_, err := s.store.GrantByKey(ctx, fingerprint)
	switch {
	case errors.Is(err, task.ErrNotFound), errors.Is(err, task.ErrGrantRevoked):
		return ErrUnpaired
	case err != nil:
		return translate(err, machineMessages)
	}
	return nil
}

// FederationHealth is this machine's identity on the federation link.
func (s *Service) FederationHealth(ctx context.Context) (federation.Health, error) {
	id, err := s.store.Identity(ctx)
	if err != nil {
		return federation.Health{}, translate(err, machineMessages)
	}
	return federation.Health{API: federation.API, MachineID: id.MachineID, Epoch: id.Epoch, RuntimeID: s.fed.RuntimeID,
		Restored: id.Restored(), Routes: s.fed.Routes, Hints: s.fed.Hints.Get()}, nil
}

// machineDir holds one pairing's credential and, until it pairs, its code.
func (s *Service) machineDir(pairingID string) string {
	return filepath.Join(s.fed.StateDir, "machines", pairingID)
}

// AddMachine pairs this machine with the one whose code in.Code is. A new
// pairing writes its key and code to a private directory before it commits,
// then calls the other machine. Owner only.
func (s *Service) AddMachine(ctx context.Context, role Role, in AddMachineRequest) (PairedMachine, error) {
	if err := require(role, Owner, "adding a machine"); err != nil {
		return PairedMachine{}, err
	}
	text := strings.TrimSpace(in.Code)
	code, err := federation.ParseCode(text)
	if errors.Is(err, federation.ErrOldCode) {
		return PairedMachine{}, fail(InvalidArgument, "This code is of the earlier transport (cjm1.). Pair again: once the other machine runs this version, add the code that its invite prints; on that machine, give your user this command: cuejack machine invite.")
	}
	if err != nil || !task.RelayURLValid(code.Relay) {
		return PairedMachine{}, fail(InvalidArgument, "Not a machine code. Copy the whole code that the other machine's invite printed; on that machine, give your user this command: cuejack machine invite.")
	}
	name := in.Name
	if name == "" {
		name = code.Name
	}
	if !task.MachineName.MatchString(name) {
		return PairedMachine{}, fail(InvalidArgument, machineMessages.invalid)
	}
	id, err := s.store.Identity(ctx)
	if err != nil {
		return PairedMachine{}, translate(err, machineMessages)
	}
	if code.MachineID == id.MachineID {
		return PairedMachine{}, fail(InvalidArgument, "This code is for this machine. Add it on the other machine.")
	}
	if len(in.Projects) > 16 {
		return PairedMachine{}, fail(InvalidArgument, "Give at most 16 project directories with --project.")
	}
	roots, err := canonicalRoots(in.Projects)
	if err != nil {
		return PairedMachine{}, err
	}
	if !backCodeFits(roots) {
		return PairedMachine{}, fail(InvalidArgument, backTooLong)
	}
	// recorded answers with the code's pairing: one in progress is tried
	// again, any other returned as it is.
	recorded := func(m task.Machine) (PairedMachine, error) {
		if m.State != "pairing" {
			return wireMachine(m), nil
		}
		return s.paired(s.pair(ctx, m, code, id.MachineID))
	}
	// A repeat prepares no credential. The insert looks again, for an add of
	// the same code that overlaps this one.
	codeHash := task.TokenHash(text)
	switch m, err := s.store.MachineByCode(ctx, codeHash); {
	case err == nil:
		return recorded(m)
	case !errors.Is(err, task.ErrNotFound):
		return PairedMachine{}, translate(err, machineMessages)
	}
	pairingID, err := newID("pai_")
	if err != nil {
		return PairedMachine{}, fail(Internal, "internal service error")
	}
	dir := s.machineDir(pairingID)
	key, err := writeCredential(s.fed.StateDir, pairingID, text)
	if err != nil {
		os.RemoveAll(dir)
		return PairedMachine{}, fail(Internal, "Cannot write the machine credential: "+err.Error())
	}
	m, found, err := s.store.AddMachine(ctx, task.Machine{PairingID: pairingID, Name: name, MachineID: code.MachineID, Address: code.RoomURL(),
		Pin: code.Key, Fingerprint: key, Scopes: task.Scopes{Projects: code.Projects, View: code.View},
		BackScopes: task.Scopes{Projects: roots, View: true}}, codeHash)
	if err != nil {
		os.RemoveAll(dir)
		if held := (*task.PairedError)(nil); errors.As(err, &held) {
			return PairedMachine{}, alreadyPaired(held)
		}
		return PairedMachine{}, translate(err, machineMessages)
	}
	if found {
		if err := os.RemoveAll(dir); err != nil {
			s.logf("federation: the unused credential %s could not be deleted, the next start tries again: %v", dir, err)
		}
	}
	return recorded(m)
}

// alreadyPaired refuses a second pairing with a machine: it names the pairing
// that holds it, whose name need not be the new one's.
func alreadyPaired(held *task.PairedError) error {
	return fail(Conflict, "This machine already pairs with that machine, as "+held.Name+". Remove that pairing first; give your user this command: cuejack machine remove "+held.Name+".")
}

const backTooLong = "The project directories do not fit in the code that pairs back (4096 bytes). Give fewer or shorter directories with --project."

// backCodeFits reports whether a back code with roots fits MaxCode whatever its
// relay URL (at most MaxRelayURL bytes), name and secret: machine add checks it
// before it commits or sends anything.
func backCodeFits(roots []string) bool {
	return federation.Code{MachineID: "mch_" + strings.Repeat("0", 32), Name: strings.Repeat("n", 32),
		Relay: "wss://" + strings.Repeat("h", federation.MaxRelayURL-6), Room: strings.Repeat("0", 64), Key: strings.Repeat("0", 64),
		Secret:   federation.SecretPrefix + strings.Repeat("0", 43),
		Projects: roots, View: true}.Fits()
}

// paired passes on a pairing call's outcome; an active pairing wakes the
// pairing loop, which asks the other machine to pair back.
func (s *Service) paired(m PairedMachine, err error) (PairedMachine, error) {
	if err == nil && m.State == "active" {
		s.wakePairings()
	}
	return m, err
}

func newID(prefix string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + fmt.Sprintf("%x", b), nil
}

// pairingKey is the name of a pairing's own static key in its private
// directory.
const pairingKey = "key"

// writeCredential makes a pairing's private directory with a new X25519 key of
// the pairing (the relay key file rules) and the code, each synced before the
// directory. It gives the key's fingerprint.
func writeCredential(stateDir, pairingID, code string) (string, error) {
	dir := filepath.Join(stateDir, "machines", pairingID)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return "", err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	key, err := relay.LoadOrCreateKey(stateDir, filepath.Join("machines", pairingID), pairingKey)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(filepath.Join(dir, "code"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(code + "\n")
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	if err := atomicfile.SyncDir(dir); err != nil {
		return "", err
	}
	return federation.Fingerprint(key.Public()), atomicfile.SyncDir(filepath.Dir(dir))
}

// pair calls the other machine's pair route for a pairing in state
// pairing and commits its answer.
func (s *Service) pair(ctx context.Context, m task.Machine, code federation.Code, self string) (PairedMachine, error) {
	start := time.Now()
	dir := s.machineDir(m.PairingID)
	l, err := s.linkTransport(m)
	// The key must be the one the pairing recorded before its first send:
	// another key is never paired in its place (boundary 8).
	if errors.Is(err, errOtherKey) {
		msg := "The credential of this pairing is not the key it was made with. Put that key back, or remove the pairing and ask for a new code; to remove it, give your user this command: cuejack machine remove."
		if err := s.machineOutcome(ctx, m, start, msg); err != nil {
			return PairedMachine{}, translate(err, machineMessages)
		}
		return PairedMachine{}, fail(Conflict, msg)
	}
	if err != nil {
		return s.pairError(ctx, m, start, "The credential of this pairing cannot be read: "+err.Error())
	}
	client := federation.NewClient(l.rt, m.MachineID, self)
	callCtx, cancel := context.WithTimeout(ctx, pairWait)
	defer cancel()
	ans, err := client.Pair(callCtx, federation.PairRequest{Secret: code.Secret, PairingID: m.PairingID, MachineID: self,
		Fingerprint: m.Fingerprint})
	var se *federation.StatusError
	switch {
	case errors.As(err, &se) && se.Status == http.StatusUnauthorized:
		ans.Reason = "refused"
	case err != nil:
		return s.pairError(ctx, m, start, err.Error())
	case ans.Reason == "" && ans.MachineID != m.MachineID:
		return s.pairError(ctx, m, start, "The machine answered with another machine id than its code.")
	}
	if ans.Reason != "" {
		done, err := s.store.MachineFailed(ctx, m.PairingID, ans.Reason)
		if err != nil {
			return PairedMachine{}, translate(err, machineMessages)
		}
		os.Remove(filepath.Join(dir, "code"))
		return wireMachine(done), nil
	}
	done, err := s.store.MachinePaired(ctx, m.PairingID, ans.GrantID, ans.Epoch, task.Scopes{Projects: ans.Scopes.Projects, View: ans.Scopes.View})
	if err != nil {
		return PairedMachine{}, translate(err, machineMessages)
	}
	// The machine answered: a later error of an older call is not
	// written (machineOutcome).
	_ = s.machineOutcome(ctx, done, start, "")
	os.Remove(filepath.Join(dir, "code"))
	return wireMachine(done), nil
}

// pairError records why a pairing call got no answer; the pairing stays
// in state pairing.
func (s *Service) pairError(ctx context.Context, m task.Machine, start time.Time, message string) (PairedMachine, error) {
	if err := s.machineOutcome(ctx, m, start, message); err != nil {
		return PairedMachine{}, translate(err, machineMessages)
	}
	return PairedMachine{}, fail(Unavailable, fmt.Sprintf("Machine %s did not answer the pairing: %s. The pairing stays and is tried again in the background.", m.Name, message))
}

// RemoveMachine ends a pairing on this side. Owner only.
func (s *Service) RemoveMachine(ctx context.Context, role Role, ref string) (PairedMachine, error) {
	// The federation room closes when its last grant ends.
	defer s.hosting()
	if err := require(role, Owner, "removing a machine"); err != nil {
		return PairedMachine{}, err
	}
	m, err := s.store.MachineByRef(ctx, ref)
	if err != nil {
		return PairedMachine{}, translate(err, machineMessages)
	}
	m, err = s.store.RemoveMachine(ctx, m.PairingID)
	if err != nil {
		return PairedMachine{}, translate(err, machineMessages)
	}
	if err := os.RemoveAll(s.machineDir(m.PairingID)); err != nil {
		return PairedMachine{}, fail(Internal, "The machine is removed, but its credential could not be deleted: "+err.Error())
	}
	return wireMachine(m), nil
}

// CleanCredentials runs once at the daemon's start, to completion before the
// owner socket serves, so it never meets an add that is writing a credential.
// It returns the errors it met.
func (s *Service) CleanCredentials(ctx context.Context) []error {
	var errs []error
	root := filepath.Join(s.fed.StateDir, "machines")
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return []error{err}
	}
	for _, e := range entries {
		m, err := s.store.MachineByRef(ctx, e.Name())
		switch {
		case errors.Is(err, task.ErrNotFound) || err == nil && (m.State == "removed" || m.PairingID != e.Name()):
			if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
				errs = append(errs, err)
			}
		case err != nil:
			errs = append(errs, err)
		case m.State != "pairing":
			if err := os.Remove(filepath.Join(root, e.Name(), "code")); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			// A back code is kept only while its invitation waits for an
			// answer.
			inv, err := s.store.BackInvitation(ctx, m.PairingID)
			if err != nil && !errors.Is(err, task.ErrNotFound) {
				errs = append(errs, err)
				continue
			}
			if m.State == "active" && err == nil && inv.AnsweredAt == "" {
				continue
			}
			if err := os.Remove(filepath.Join(root, e.Name(), backCode)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	return errs
}

// The pairing loop's backoff while a pairing or a pairing back waits for
// the other machine.
const (
	pairingBackoff    = time.Second
	pairingBackoffMax = 30 * time.Second
)

func (s *Service) wakePairings() {
	select {
	case s.pairWake <- struct{}{}:
	default:
	}
}

// RunPairings is the pairing loop, in the background from the daemon's start.
// It runs again at once when woken, else with a capped backoff while anything
// waits. logf gets each new error of a pairing.
func (s *Service) RunPairings(ctx context.Context, logf func(pairingID string, err error)) {
	backoff, last := pairingBackoff, map[string]string{}
	for ctx.Err() == nil {
		pending, errs := s.pairingsOnce(ctx)
		for id, err := range errs {
			if ctx.Err() == nil && err.Error() != last[id] {
				logf(id, err)
			}
			last[id] = err.Error()
		}
		var wait <-chan time.Time
		if pending {
			wait = time.After(backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.pairWake:
			backoff = pairingBackoff
		case <-wait:
			backoff = min(2*backoff, pairingBackoffMax)
		}
	}
}

// pairingsOnce runs one round of the pairing loop; pending reports that
// something still waits for another machine.
func (s *Service) pairingsOnce(ctx context.Context) (pending bool, errs map[string]error) {
	errs = map[string]error{}
	machines, err := s.store.Machines(ctx)
	if err != nil {
		errs[""] = err
		return true, errs
	}
	id, err := s.store.Identity(ctx)
	if err != nil {
		errs[""] = err
		return true, errs
	}
	grants, err := s.store.MachineGrants(ctx)
	if err != nil {
		errs[""] = err
		return true, errs
	}
	if id.Restored() {
		// In quarantine no pairing call leaves this machine; machine release
		// wakes the loop.
		return false, errs
	}
	granted := grantedMachines(grants)
	for _, m := range machines {
		if m.State == "pairing" {
			if err := s.retryPairing(ctx, m, id.MachineID); err != nil {
				errs[m.PairingID] = err
			}
			if m, err = s.store.MachineByRef(ctx, m.PairingID); err != nil || m.State == "pairing" {
				pending = true
				continue
			}
		}
		if m.State != "active" || m.Direction != task.DirectionOut {
			continue
		}
		wait, err := s.pairBack(ctx, m, id.MachineID, granted[m.MachineID])
		pending = pending || wait
		if err != nil {
			errs[m.PairingID] = err
		}
	}
	return pending, errs
}

// grantedMachines are the machine ids that hold an active grant of this
// machine.
func grantedMachines(grants []task.Grant) map[string]bool {
	out := map[string]bool{}
	for _, g := range grants {
		if g.RevokedAt == "" {
			out[g.MachineID] = true
		}
	}
	return out
}

// retryPairing calls the other machine again for a pairing in progress,
// with its stored code.
func (s *Service) retryPairing(ctx context.Context, m task.Machine, self string) error {
	start := time.Now()
	text, err := os.ReadFile(filepath.Join(s.machineDir(m.PairingID), "code"))
	if err != nil {
		_, err = s.pairError(ctx, m, start, "The stored code of this pairing cannot be read: "+err.Error())
		return err
	}
	code, err := federation.ParseCode(string(text))
	if err != nil {
		_, err = s.pairError(ctx, m, start, "The stored code of this pairing is not valid.")
		return err
	}
	_, err = s.paired(s.pair(ctx, m, code, self))
	return err
}

// backCode holds an out pairing's code to pair back until the other
// machine answers it, so every send repeats the same request.
const backCode = "back"

// pairBack asks the machine of an active out pairing to pair back. With granted
// (the machine holds an active grant of this one already) it makes no back
// invitation, but still finishes an unanswered one: it reads its receipt and
// deletes the code. wait reports that it is to be tried again.
func (s *Service) pairBack(ctx context.Context, m task.Machine, self string, granted bool) (wait bool, _ error) {
	if s.fed.Key == nil {
		return false, nil
	}
	path := filepath.Join(s.machineDir(m.PairingID), backCode)
	inv, err := s.store.BackInvitation(ctx, m.PairingID)
	var text string
	switch {
	case errors.Is(err, task.ErrNotFound) && granted:
		return false, nil
	case errors.Is(err, task.ErrNotFound):
		secret, err := newSecret()
		if err != nil {
			return true, err
		}
		room, err := s.ownRoom(ctx)
		if err != nil {
			// The relay setting may change at any time.
			return true, err
		}
		code := federation.Code{MachineID: self, Name: HostName(), Relay: room.Relay, Room: room.Room, Key: room.Key, Secret: secret,
			Projects: m.BackScopes.Projects, View: m.BackScopes.View}
		if !code.Fits() {
			// machine add checked the worst case; nothing else can grow it.
			return false, errors.New(backTooLong)
		}
		text = code.String()
		if err := atomicfile.Write(path, []byte(text+"\n"), 0o600); err != nil {
			return true, err
		}
		if inv, err = s.store.CreateBackInvitation(ctx, m.PairingID, task.TokenHash(secret)); err != nil {
			return true, err
		}
		s.hosting()
	case err != nil:
		return true, err
	case inv.AnsweredAt != "":
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		return false, nil
	default:
		b, rerr := os.ReadFile(path)
		code, perr := federation.ParseCode(string(b))
		if rerr != nil || perr != nil || task.TokenHash(code.Secret) != inv.SecretHash {
			msg := "The stored invitation to pair back cannot be read. Remove the pairing and pair again; to remove it, give your user this command: cuejack machine remove."
			_ = s.store.BackError(ctx, inv.ID, msg)
			return false, errors.New(msg)
		}
		text = strings.TrimSpace(string(b))
	}
	callCtx, cancel := context.WithTimeout(ctx, pairWait)
	defer cancel()
	r, err := s.sendPairBack(callCtx, m, text)
	octx, ocancel := outcomeContext(ctx)
	defer ocancel()
	var se *federation.StatusError
	switch {
	case err == nil && r.Outcome == federation.Committed:
		if err := s.store.BackAnswered(octx, inv.ID); err != nil {
			return true, err
		}
		os.Remove(path)
		return false, nil
	case errors.As(err, &se) && se.Status == http.StatusUnauthorized:
		_, err = s.store.MachineRevoked(octx, m.PairingID)
		return false, err
	case err == nil:
		err = fmt.Errorf("machine %s answered %s: %s", m.Name, r.Outcome, r.Reason)
	}
	_ = s.store.BackError(octx, inv.ID, err.Error())
	return true, err
}

func (s *Service) sendPairBack(ctx context.Context, m task.Machine, code string) (federation.Receipt, error) {
	client, h, err := s.link(ctx, m)
	if err != nil {
		return federation.Receipt{}, err
	}
	return client.PairBack(ctx, h.RuntimeID, h.Epoch, federation.PairBack{Code: code})
}

// direction tells which ways a pairing works: granted reports that its machine
// holds an active grant of this one.
func (s *Service) direction(ctx context.Context, m task.Machine, granted bool) (direction, why string, _ error) {
	switch {
	case m.State == "active" && granted:
		return "both", "", nil
	case m.State == "active" && m.Direction != task.DirectionOut:
		return "out only", "Machine " + m.Name + " holds no active grant of this machine.", nil
	case m.State == "active":
		inv, err := s.store.BackInvitation(ctx, m.PairingID)
		switch {
		case errors.Is(err, task.ErrNotFound):
			return "out only", "Machine " + m.Name + " is not asked to pair back yet.", nil
		case err != nil:
			return "", "", err
		case inv.AnsweredAt == "":
			return "out only", "Machine " + m.Name + " has not answered the invitation to pair back: " + cmp.Or(inv.LastError, "not sent yet") + ".", nil
		}
		return "out only", "Machine " + m.Name + " cannot reach this machine's federation room yet.", nil
	case granted && m.State == "pairing":
		return "in only", "This machine cannot reach machine " + m.Name + ": " + cmp.Or(m.LastError, "not tried yet") + ".", nil
	case granted && m.State == "failed":
		return "in only", "Machine " + m.Name + " refused the pairing: " + m.Reason + ".", nil
	}
	return "", "", nil
}

var pairBackMessages = messages{
	invalid: "The code is not of the machine this key paired as.",
}

// LinkPairBack is the pairback route: the calling machine's invitation to pair
// back, keyed by its secret, through the one receipt gate.
func (s *Service) LinkPairBack(ctx context.Context, g MachineGrant, epoch string, in federation.PairBack) (federation.Receipt, error) {
	text := strings.TrimSpace(in.Code)
	code, err := federation.ParseCode(text)
	if err != nil || !task.RelayURLValid(code.Relay) {
		return federation.Receipt{}, fail(InvalidArgument, "The body must carry one machine code.")
	}
	if code.MachineID != g.MachineID {
		return federation.Receipt{}, fail(PermissionDenied, pairBackMessages.invalid)
	}
	return s.linkRequest(ctx, g, epoch, task.ReceiptPairBack, task.TokenHash(code.Secret), federation.PairBack{Code: text},
		func(rin *task.ReceiptIn) (string, error) {
			pairingID, err := newID("pai_")
			if err != nil {
				return "", fail(Internal, "internal service error")
			}
			dir := s.machineDir(pairingID)
			key, err := writeCredential(s.fed.StateDir, pairingID, text)
			if err != nil {
				os.RemoveAll(dir)
				return "", fail(Internal, "Cannot write the machine credential: "+err.Error())
			}
			m, found, err := s.store.PairBack(ctx, *rin, task.Machine{PairingID: pairingID, Name: g.Name, MachineID: code.MachineID,
				Address: code.RoomURL(), Pin: code.Key, Fingerprint: key, Scopes: task.Scopes{Projects: code.Projects, View: code.View}},
				task.TokenHash(text))
			if err != nil || found {
				os.RemoveAll(dir)
			}
			held := (*task.PairedError)(nil)
			switch {
			case errors.Is(err, task.ErrGrantRevoked):
				return "", ErrUnpaired
			case errors.As(err, &held):
				return "", alreadyPaired(held)
			case errors.Is(err, task.ErrMachineName):
				return "", fail(Conflict, "This machine keeps another pairing named "+g.Name+". To remove it, give your user this command: cuejack machine remove "+g.Name+".")
			case err != nil:
				return "", translate(err, pairBackMessages)
			}
			s.wakePairings()
			return m.PairingID, nil
		})
}
