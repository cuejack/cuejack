package task

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A Grant is the owner's permission for one application or installation to
// call the remote MCP endpoint, or (kind "machine") for a paired machine to
// call the federation listener: the principal its calls bind to. Its
// credential is kept only as a SHA-256 hash: an app's bearer token, a
// machine's client key (SPKI). A machine grant is bound to the machine id
// and pairing id it paired with and carries its scopes.
type Grant struct {
	ID        string
	Name      string
	CreatedAt string
	RevokedAt string
	UsedAt    string
	Kind      string
	MachineID string
	PairingID string
	Scopes    Scopes
	// AllMacs and Risky are an app grant's scope (remote-oauth.md): whether
	// it may reach the owner's paired machines, and its Risky steps level.
	AllMacs bool
	Risky   string
	// ClientID and Resource are set for a grant made by OAuth consent: the
	// client it was made for and the resource its tokens are bound to.
	ClientID string
	Resource string
	// Channel is "webhook" while one of its handles has a webhook
	// subscription that has not expired, "" for none; LastPushAt is when a push last
	// reached one of its subscriptions (remote-channels.md).
	Channel    string
	LastPushAt string
}

// The Risky steps levels of an app grant.
const (
	// RiskyAsk: its executors run in no high-permission mode, and only the
	// owner decides their approvals. The default.
	RiskyAsk = "ask"
	// RiskyAgents: it may decide its executors' approvals (one-time
	// options), but its executors run in no high-permission mode.
	RiskyAgents = "agents"
	// RiskyNever: high-permission modes are allowed too.
	RiskyNever = "never"
)

// ValidRisky reports whether v is a Risky steps level.
func ValidRisky(v string) bool { return v == RiskyAsk || v == RiskyAgents || v == RiskyNever }

// GrantScope is the scope of an app grant.
type GrantScope struct {
	AllMacs bool
	Risky   string
}

var (
	// ErrGrantRevoked: the grant of the call was revoked; it binds nothing.
	ErrGrantRevoked = fmt.Errorf("the grant was revoked: %w", ErrDenied)
	// ErrOtherGrant: the handle or task belongs to another grant (or to a
	// local caller). It reads as not found, so a leaked id says nothing.
	ErrOtherGrant = fmt.Errorf("it belongs to another grant: %w", ErrNotFound)
)

// TokenHash is the stored form of a bearer token.
func TokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

const grantColumns = `id,name,created_at,COALESCE(revoked_at,''),COALESCE(used_at,''),kind,machine_id,pairing_id,scopes,all_macs,risky,client_id,resource,
COALESCE((SELECT 'webhook' FROM channel_subscriptions c WHERE c.grant_id=grants.id AND c.terminated_at IS NULL AND c.expires_at>strftime('%Y-%m-%dT%H:%M:%f000000Z','now') LIMIT 1),''),
COALESCE((SELECT MAX(c.last_push_at) FROM channel_subscriptions c WHERE c.grant_id=grants.id),'')`

func scanGrant(row scanner) (Grant, error) {
	var g Grant
	var scopes string
	err := row.Scan(&g.ID, &g.Name, &g.CreatedAt, &g.RevokedAt, &g.UsedAt, &g.Kind, &g.MachineID, &g.PairingID, &scopes, &g.AllMacs, &g.Risky, &g.ClientID, &g.Resource, &g.Channel, &g.LastPushAt)
	g.Scopes = decodeScopes(scopes)
	return g, notFound(err)
}

// CreateGrant records a grant named name whose token hashes to tokenHash.
func (s *Store) CreateGrant(ctx context.Context, name, tokenHash string) (Grant, error) {
	if !short(name) || len(name) > 128 || strings.ContainsAny(name, "\n\r") || len(tokenHash) != 64 {
		return Grant{}, ErrInvalid
	}
	id, err := identifier("grant_")
	if err != nil {
		return Grant{}, err
	}
	var out Grant
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO grants(id,name,token_hash,created_at) VALUES(?,?,?,?)`, id, name, tokenHash, now()); err != nil {
			return err
		}
		out, err = scanGrant(tx.QueryRowContext(ctx, `SELECT `+grantColumns+` FROM grants WHERE id=?`, id))
		return err
	})
	return out, err
}

// Grants lists every app grant of the remote MCP endpoint, oldest first.
func (s *Store) Grants(ctx context.Context) ([]Grant, error) {
	return s.grants(ctx, "app")
}

func (s *Store) grants(ctx context.Context, kind string) ([]Grant, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+grantColumns+` FROM grants WHERE kind=? ORDER BY rowid`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Grant{}
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// GrantByToken returns the active app grant whose token hashes to
// tokenHash. An unknown token is ErrNotFound, a revoked one
// ErrGrantRevoked. It records the use at most once a minute, so a busy
// client does not write the ledger on every call.
func (s *Store) GrantByToken(ctx context.Context, tokenHash string) (Grant, error) {
	return s.grantByCredential(ctx, "app", tokenHash)
}

func (s *Store) grantByCredential(ctx context.Context, kind, hash string) (Grant, error) {
	g, err := scanGrant(s.db.QueryRowContext(ctx, `SELECT `+grantColumns+` FROM grants WHERE token_hash=? AND kind=?`, hash, kind))
	switch {
	case err != nil:
		return Grant{}, err
	case g.RevokedAt != "":
		return Grant{}, ErrGrantRevoked
	}
	return s.used(ctx, g)
}

// used records a grant's use at most once a minute, so a busy client does
// not write the ledger on every call.
func (s *Store) used(ctx context.Context, g Grant) (Grant, error) {
	at := time.Now().UTC()
	if used, err := time.Parse(time.RFC3339Nano, g.UsedAt); err != nil || at.Sub(used) > time.Minute {
		g.UsedAt = Stamp(at)
		if _, err := s.exec(ctx, `UPDATE grants SET used_at=? WHERE id=? AND revoked_at IS NULL`, g.UsedAt, g.ID); err != nil {
			return Grant{}, err
		}
	}
	return g, nil
}

// RevokeGrant revokes a grant for good, and in the same transaction every
// handle it joined leaves (LeaveAgent): their unacknowledged messages
// become undeliverable and each sender is told once. A call or a waiting
// read of the grant that commits or re-reads after this fails
// (checkFence). Tasks the grant delegated keep running; revocation does
// not stop work. Revoking again returns the grant as it is. left counts
// the handles that left now.
func (s *Store) RevokeGrant(ctx context.Context, id string) (_ Grant, left int, _ error) {
	if !short(id) {
		return Grant{}, 0, ErrInvalid
	}
	var out Grant
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, left, err = revokeGrant(ctx, tx, id)
		return err
	})
	return out, left, err
}

// revokeGrant revokes grant id in tx; its joined handles leave, and
// leave their table seats, and left counts them. A revoked grant is returned as it is.
func revokeGrant(ctx context.Context, tx *sql.Tx, id string) (Grant, int, error) {
	g, err := scanGrant(tx.QueryRowContext(ctx, `SELECT `+grantColumns+` FROM grants WHERE id=?`, id))
	if err != nil || g.RevokedAt != "" {
		return g, 0, err
	}
	at := now()
	if _, err := tx.ExecContext(ctx, `UPDATE grants SET revoked_at=? WHERE id=?`, at, id); err != nil {
		return Grant{}, 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT originator FROM agents WHERE grant_id=? AND kind='joined' AND state='active'`, id)
	if err != nil {
		return Grant{}, 0, err
	}
	var originators []string
	for rows.Next() {
		var o string
		if err := rows.Scan(&o); err != nil {
			rows.Close()
			return Grant{}, 0, err
		}
		originators = append(originators, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Grant{}, 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE agents SET state='left',updated_at=? WHERE grant_id=? AND kind='joined' AND state='active'`, at, id); err != nil {
		return Grant{}, 0, err
	}
	// Its handles leave their table seats too, so no table lists them
	// (remote-oauth.md).
	if _, err := tx.ExecContext(ctx, `DELETE FROM table_seats WHERE handle IN (SELECT handle FROM agents WHERE grant_id=? AND kind='joined')`, id); err != nil {
		return Grant{}, 0, err
	}
	for _, o := range originators {
		if err := undeliverable(ctx, tx, o); err != nil {
			return Grant{}, 0, err
		}
	}
	g.RevokedAt = at
	return g, len(originators), nil
}

// grantOf is the grant an originator's calls belong to: a joined handle's
// or a link handle's, else "" (a local caller).
func grantOf(ctx context.Context, q querier, originator string) (string, error) {
	if IsLink(originator) {
		return strings.TrimPrefix(originator, linkPrefix), nil
	}
	var grant string
	err := q.QueryRowContext(ctx, `SELECT grant_id FROM agents WHERE originator=? AND kind='joined'`, originator).Scan(&grant)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return grant, err
}

// checkGrant fails when grant is set and not active.
func checkGrant(ctx context.Context, q querier, grant string) error {
	if grant == "" {
		return nil
	}
	var revoked sql.NullString
	err := q.QueryRowContext(ctx, `SELECT revoked_at FROM grants WHERE id=?`, grant).Scan(&revoked)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrGrantRevoked
	case err != nil:
		return err
	case revoked.Valid:
		return ErrGrantRevoked
	}
	return nil
}

// OAuthGrant is a grant made by OAuth consent (remote-oauth.md).
type OAuthGrant struct {
	Name     string
	ClientID string
	Resource string
	Scope    GrantScope
	// RefreshHash and RefreshExpires are its first refresh token's.
	RefreshHash    string
	RefreshExpires time.Time
}

// CreateOAuthGrant records the app grant of one approved consent with
// its first refresh token. Its bearer token column holds the hash of
// random bytes nobody has: the grant authenticates only by OAuth tokens.
func (s *Store) CreateOAuthGrant(ctx context.Context, in OAuthGrant) (Grant, error) {
	if !short(in.Name) || len(in.Name) > 128 || strings.ContainsAny(in.Name, "\n\r") || in.ClientID == "" || len(in.ClientID) > 2048 ||
		in.Resource == "" || len(in.Resource) > 1024 || len(in.RefreshHash) != 64 || !ValidRisky(in.Scope.Risky) {
		return Grant{}, ErrInvalid
	}
	id, err := identifier("grant_")
	if err != nil {
		return Grant{}, err
	}
	unusable, err := identifier("")
	if err != nil {
		return Grant{}, err
	}
	var out Grant
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO grants(id,name,token_hash,created_at,used_at,all_macs,risky,client_id,resource,refresh_hash,refresh_expires)
VALUES(?,?,?,?,?,?,?,?,?,?,?)`, id, in.Name, TokenHash(unusable), now(), now(), in.Scope.AllMacs, in.Scope.Risky, in.ClientID, in.Resource,
			in.RefreshHash, Stamp(in.RefreshExpires)); err != nil {
			return err
		}
		out, err = scanGrant(tx.QueryRowContext(ctx, `SELECT `+grantColumns+` FROM grants WHERE id=?`, id))
		return err
	})
	return out, err
}

// RotateRefresh replaces an OAuth grant's refresh token: oldHash must be
// its current one, not expired, for clientID and resource. The token used
// is spent in the same transaction, so a second use of it is ErrNotFound.
// An unknown, spent or expired token, another client or another resource
// is ErrNotFound; a revoked grant is ErrGrantRevoked.
func (s *Store) RotateRefresh(ctx context.Context, oldHash, clientID, resource, newHash string, expires time.Time) (Grant, error) {
	if len(oldHash) != 64 || len(newHash) != 64 {
		return Grant{}, ErrInvalid
	}
	var out Grant
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var exp string
		g, err := scanGrant(tx.QueryRowContext(ctx, `SELECT `+grantColumns+` FROM grants WHERE refresh_hash=? AND kind='app'`, oldHash))
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT refresh_expires FROM grants WHERE id=?`, g.ID).Scan(&exp); err != nil {
			return err
		}
		at, perr := time.Parse(TimeLayout, exp)
		switch {
		case g.RevokedAt != "":
			return ErrGrantRevoked
		case g.ClientID != clientID || g.Resource != resource || perr != nil || !time.Now().Before(at):
			return ErrNotFound
		}
		g.UsedAt = now()
		if _, err := tx.ExecContext(ctx, `UPDATE grants SET refresh_hash=?,refresh_expires=?,used_at=? WHERE id=?`, newHash, Stamp(expires), g.UsedAt, g.ID); err != nil {
			return err
		}
		out = g
		return nil
	})
	return out, err
}

// ActiveGrant returns app grant id while it is active, recording its use
// at most once a minute: a revoked grant is ErrGrantRevoked, an unknown
// one ErrNotFound.
func (s *Store) ActiveGrant(ctx context.Context, id string) (Grant, error) {
	g, err := scanGrant(s.db.QueryRowContext(ctx, `SELECT `+grantColumns+` FROM grants WHERE id=? AND kind='app'`, id))
	switch {
	case err != nil:
		return Grant{}, err
	case g.RevokedAt != "":
		return Grant{}, ErrGrantRevoked
	}
	return s.used(ctx, g)
}

// SetGrantScope changes an active app grant's scope. It takes effect at
// the grant's next call; work it started keeps what it started with.
func (s *Store) SetGrantScope(ctx context.Context, id string, scope GrantScope) (Grant, error) {
	if !short(id) || !ValidRisky(scope.Risky) {
		return Grant{}, ErrInvalid
	}
	var out Grant
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		g, err := scanGrant(tx.QueryRowContext(ctx, `SELECT `+grantColumns+` FROM grants WHERE id=? AND kind='app'`, id))
		switch {
		case err != nil:
			return err
		case g.RevokedAt != "":
			return ErrGrantRevoked
		}
		if _, err := tx.ExecContext(ctx, `UPDATE grants SET all_macs=?,risky=?,scope_revision=scope_revision+1 WHERE id=?`, scope.AllMacs, scope.Risky, id); err != nil {
			return err
		}
		g.AllMacs, g.Risky = scope.AllMacs, scope.Risky
		out = g
		return nil
	})
	return out, err
}

// OriginOf is the scope origin of an originator's own calls: its app
// grant's for a connected agent's joined handle (ErrGrantRevoked when
// revoked); none for a local caller or a machine's link handle.
func (s *Store) OriginOf(ctx context.Context, originator string) (Origin, error) {
	if IsLink(originator) {
		return Origin{}, nil
	}
	id, err := grantOf(ctx, s.db, originator)
	if err != nil || id == "" {
		return Origin{}, err
	}
	return grantOrigin(ctx, s.db, id)
}

// Origin is the scope origin of a task chain (service-grants.md): the app
// grant a connected agent's chain started from (Grant), or the level and
// reach the requests of another machine carry (Risky, AllMacs), kept on
// the chain's root context on this machine (Context). The zero Origin is
// none: the owner's own chain, with no limit.
type Origin struct {
	Grant   string
	Context string
	Risky   string
	AllMacs bool
	// Revision orders the levels of one grant: its scope_revision when
	// read from the grant, the one a request carried otherwise.
	Revision int64
}

// Key names an origin's chain: its grant, its root context, or "" for
// none. Two contexts of one key belong to one chain.
func (o Origin) Key() string {
	switch {
	case o.Grant != "":
		return "grant:" + o.Grant
	case o.Context != "":
		return "context:" + o.Context
	}
	return ""
}

// ContextOrigin reads the scope origin a context was created under, with
// its scope now: a grant's from the grant (ErrGrantRevoked when revoked:
// its chain stops), a carried one from the chain's root context.
func (s *Store) ContextOrigin(ctx context.Context, contextID string) (Origin, error) {
	return contextOrigin(ctx, s.db, contextID)
}

func contextOrigin(ctx context.Context, q querier, contextID string) (Origin, error) {
	var o Origin
	err := q.QueryRowContext(ctx, `SELECT origin_grant,origin_context,origin_risky,origin_all_macs,origin_revision FROM contexts WHERE id=?`, contextID).
		Scan(&o.Grant, &o.Context, &o.Risky, &o.AllMacs, &o.Revision)
	switch {
	case err != nil:
		return Origin{}, notFound(err)
	case o.Grant != "":
		return grantOrigin(ctx, q, o.Grant)
	case o.Context != "":
		err := q.QueryRowContext(ctx, `SELECT origin_risky,origin_all_macs,origin_revision FROM contexts WHERE id=?`, o.Context).Scan(&o.Risky, &o.AllMacs, &o.Revision)
		return o, notFound(err)
	case o.Risky != "":
		o.Context = contextID
	}
	return o, nil
}

// originKey is the key of the chain a context belongs to (Origin.Key),
// from its own columns: a revoked grant's chain keeps its key.
func originKey(ctx context.Context, q querier, contextID string) (string, error) {
	var grant, root, risky string
	err := q.QueryRowContext(ctx, `SELECT origin_grant,origin_context,origin_risky FROM contexts WHERE id=?`, contextID).Scan(&grant, &root, &risky)
	switch {
	case err != nil:
		return "", notFound(err)
	case risky != "" && root == "" && grant == "":
		root = contextID
	}
	return Origin{Grant: grant, Context: root}.Key(), nil
}

// Carried is the level and reach a request of another machine carried for
// a task's chain (federation.Origin), with the sending grant's scope
// revision.
type Carried struct {
	TaskID   string
	Risky    string
	AllMacs  bool
	Revision int64
}

// recordCarried records an accepted request's carried level on the root of
// its task's chain here, in the request's transaction, unless the root
// holds a newer revision: an older request never restores an older level.
// A context with a grant or without a carried level is not changed.
func recordCarried(ctx context.Context, tx *sql.Tx, c Carried) error {
	if !ValidRisky(c.Risky) || c.Revision < 0 {
		return ErrInvalid
	}
	var id, root string
	if err := tx.QueryRowContext(ctx, `SELECT c.id,c.origin_context FROM tasks t JOIN contexts c ON c.id=t.context_id WHERE t.id=?`, c.TaskID).Scan(&id, &root); err != nil {
		return notFound(err)
	}
	if root == "" {
		root = id
	}
	_, err := tx.ExecContext(ctx, `UPDATE contexts SET origin_risky=?,origin_all_macs=?,origin_revision=? WHERE id=? AND origin_grant='' AND origin_context='' AND origin_risky<>''
AND origin_revision<=?`, c.Risky, c.AllMacs, c.Revision, root, c.Revision)
	return err
}

// grantOrigin is an app grant's origin with its scope now.
func grantOrigin(ctx context.Context, q querier, grant string) (Origin, error) {
	o := Origin{Grant: grant}
	var revoked sql.NullString
	err := q.QueryRowContext(ctx, `SELECT all_macs,risky,scope_revision,revoked_at FROM grants WHERE id=? AND kind='app'`, grant).Scan(&o.AllMacs, &o.Risky, &o.Revision, &revoked)
	switch {
	case errors.Is(err, sql.ErrNoRows), err == nil && revoked.Valid:
		return Origin{}, ErrGrantRevoked
	case err != nil:
		return Origin{}, err
	}
	return o, nil
}

// ContextOfIncarnation returns the context whose executor session has the
// host incarnation inc: the context an executor's own calls come from.
func (s *Store) ContextOfIncarnation(ctx context.Context, inc string) (string, error) {
	return contextOfIncarnation(ctx, s.db, inc)
}

func contextOfIncarnation(ctx context.Context, q querier, inc string) (string, error) {
	if !short(inc) {
		return "", ErrNotFound
	}
	var id string
	err := q.QueryRowContext(ctx, `SELECT context_id FROM sessions WHERE incarnation=?`, inc).Scan(&id)
	return id, notFound(err)
}
