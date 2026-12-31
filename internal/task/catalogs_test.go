package task

import (
	"strings"
	"testing"
)

// A provider's catalog: the last good one with its time and fingerprint; a
// failure keeps it and is recorded with its time; a success clears it.
func TestCatalogRecords(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if c, err := f.s.Catalog(f.ctx, "claude"); err != nil || c.Catalog != nil || c.ProbedAt != "" {
		t.Fatalf("never read = %+v %v", c, err)
	}
	if err := f.s.CatalogFailed(f.ctx, "claude", "first run failed"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SaveCatalog(f.ctx, "claude", "fp1", []byte(`{"models":[]}`)); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.s.Catalog(f.ctx, "claude"); c.Error != "" || c.Fingerprint != "fp1" || c.ProbedAt == "" {
		t.Fatalf("after success = %+v", c)
	}
	if err := f.s.CatalogFailed(f.ctx, "claude", strings.Repeat("é", 3000)); err != nil {
		t.Fatal(err)
	}
	c, _ := f.s.Catalog(f.ctx, "claude")
	if string(c.Catalog) != `{"models":[]}` || len(c.Error) > 4096 || c.FailedAt == "" {
		t.Fatalf("after failure = %+v", c)
	}
	if err := f.s.SaveCatalog(f.ctx, "Bad Name", "", []byte(`{}`)); err != ErrInvalid {
		t.Fatal(err)
	}
}
