package testenv

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenLedgerReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	db, err := OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE fixture(value INTEGER); INSERT INTO fixture VALUES(42)`); err != nil {
		t.Fatal(err)
	}
	ro, err := OpenLedgerReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	var value int
	if err := ro.QueryRow(`SELECT value FROM fixture`).Scan(&value); err != nil || value != 42 {
		t.Fatal(value, err)
	}
	if _, err := ro.Exec(`INSERT INTO fixture VALUES(43)`); err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatal("the read-only fixture connection accepted a write:", err)
	}
}
