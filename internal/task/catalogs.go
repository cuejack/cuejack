package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"unicode/utf8"
)

// ProviderCatalog is a provider's discovered catalog as the ledger keeps it:
// the last good one (nil before any), when it was read and the fingerprint
// of the adapter and binary it came from, and the last failure, if a later
// run failed.
type ProviderCatalog struct {
	Provider    string
	Fingerprint string
	Catalog     json.RawMessage
	ProbedAt    string
	Error       string
	FailedAt    string
}

// MaxCatalog bounds a stored catalog, and a session configuration whose
// models the providers listing adds to it.
const MaxCatalog = 1 << 20

// SaveCatalog records a successful discovery run, replacing the provider's
// catalog and clearing its failure.
func (s *Store) SaveCatalog(ctx context.Context, provider, fingerprint string, catalog json.RawMessage) error {
	if !profileName.MatchString(provider) || !json.Valid(catalog) || len(catalog) > MaxCatalog {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO provider_catalogs(provider,fingerprint,catalog,probed_at,error,failed_at) VALUES(?,?,?,?,'',NULL)
ON CONFLICT(provider) DO UPDATE SET fingerprint=excluded.fingerprint,catalog=excluded.catalog,probed_at=excluded.probed_at,error='',failed_at=NULL`,
			provider, fingerprint, string(catalog), now())
		return err
	})
}

// CatalogFailed records a failed discovery run; the last good catalog stays.
func (s *Store) CatalogFailed(ctx context.Context, provider, reason string) error {
	if !profileName.MatchString(provider) {
		return ErrInvalid
	}
	if len(reason) > 4096 {
		cut := 4096
		for cut > 0 && !utf8.RuneStart(reason[cut]) {
			cut--
		}
		reason = reason[:cut]
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO provider_catalogs(provider,error,failed_at) VALUES(?,?,?)
ON CONFLICT(provider) DO UPDATE SET error=excluded.error,failed_at=excluded.failed_at`, provider, reason, now())
		return err
	})
}

// Catalog reads a provider's catalog record; a provider never discovered
// returns one with only its name.
func (s *Store) Catalog(ctx context.Context, provider string) (ProviderCatalog, error) {
	c := ProviderCatalog{Provider: provider}
	var catalog sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT fingerprint,catalog,COALESCE(probed_at,''),error,COALESCE(failed_at,'') FROM provider_catalogs WHERE provider=?`,
		provider).Scan(&c.Fingerprint, &catalog, &c.ProbedAt, &c.Error, &c.FailedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if catalog.Valid {
		c.Catalog = json.RawMessage(catalog.String)
	}
	return c, err
}
