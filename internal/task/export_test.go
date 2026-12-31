package task

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"
)

// CountStatements calls run with each statement that a ledger in dir runs,
// opened by Open while t runs. A test that calls it is not parallel: it
// replaces the driver of every ledger opened meanwhile.
func CountStatements(t *testing.T, dir string, run func(query string)) {
	t.Helper()
	plain, err := sql.Open(ledgerDriver, "")
	if err != nil {
		t.Fatal(err)
	}
	name, was := "count:"+dir, ledgerDriver
	sql.Register(name, countDriver{plain.Driver(), dir, run})
	plain.Close()
	ledgerDriver = name
	t.Cleanup(func() { ledgerDriver = was })
}

type countDriver struct {
	driver.Driver
	dir string
	run func(string)
}

func (d countDriver) Open(dsn string) (driver.Conn, error) {
	c, err := d.Driver.Open(dsn)
	if err != nil || !strings.Contains(dsn, d.dir) {
		return c, err
	}
	return countConn{c.(ledgerConn), d.run}, nil
}

type countConn struct {
	ledgerConn
	run func(string)
}

func (c countConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.run(q)
	return c.ledgerConn.ExecContext(ctx, q, args)
}

func (c countConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.run(q)
	return c.ledgerConn.QueryContext(ctx, q, args)
}

func (c countConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	st, err := c.ledgerConn.PrepareContext(ctx, q)
	if err != nil {
		return nil, err
	}
	return countStmt{st.(ledgerStmt), q, c.run}, nil
}

type ledgerStmt interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
}

type countStmt struct {
	ledgerStmt
	query string
	run   func(string)
}

func (s countStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	s.run(s.query)
	return s.ledgerStmt.ExecContext(ctx, args)
}

func (s countStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	s.run(s.query)
	return s.ledgerStmt.QueryContext(ctx, args)
}

// write runs a test's own statement as the store writes.
func (s *Store) write(query string, args ...any) (sql.Result, error) {
	return s.exec(context.Background(), query, args...)
}

func (r reader) Query(query string, args ...any) (*sql.Rows, error) {
	return r.QueryContext(context.Background(), query, args...)
}

func (r reader) QueryRow(query string, args ...any) *sql.Row {
	return r.QueryRowContext(context.Background(), query, args...)
}

// unlocked is the ledger for a test's own transaction or connection: it may
// write until the store's next commit ends.
func (s *Store) unlocked() *sql.DB {
	_, _ = s.writes.Exec(`PRAGMA query_only=OFF`)
	return s.writes
}
