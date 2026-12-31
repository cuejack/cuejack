package task

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestCloseWaitsForAConnectionInUse(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.db.QueryContext(context.Background(), `SELECT 1`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + "-wal"); err != nil {
		t.Fatalf("an open ledger has no WAL file: %v", err)
	}
	const hold = 300 * time.Millisecond
	go func() {
		time.Sleep(hold)
		rows.Close()
	}()
	start := time.Now()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + "-wal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Close returned after %s with the connection open: WAL %v", time.Since(start), err)
	}
}

// A statement interrupted by its canceled context leaves SQLite's interrupt
// flag set until the connection's next statement, and a close with the flag
// set does not checkpoint a WAL that holds frames. database/sql discards that
// connection.
func TestCloseCheckpointsAfterAnInterruptedStatement(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.write(`CREATE TABLE scratch(x)`); err != nil {
		t.Fatal(err) // a frame in the WAL
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	_, err = s.exec(ctx, `WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM c) SELECT count(*) FROM c`)
	cancel()
	if err == nil {
		t.Fatal("the endless statement ended without an interruption")
	}
	if _, err := os.Stat(path + "-wal"); err != nil {
		t.Fatalf("no WAL before Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + "-wal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Close left the WAL after an interrupted statement: %v", err)
	}
}
