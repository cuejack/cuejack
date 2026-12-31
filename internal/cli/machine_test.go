package cli

import (
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// The machine commands and admin restore: list shows the identity, invite
// needs the listener, add without --yes sends nothing, restore takes a
// backup or --declare (not both) and needs the daemon stopped, and the
// listen setting takes IP:PORT only.
func TestMachineCommands(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshPath(t, filepath.Join(dir, "tasks.db"))
	srv := httptest.NewServer(&devrelay.Server{})
	defer srv.Close()
	relayURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error {
		return local.ServeWithOptions(ctx, dir, ready, local.Options{})
	})
	defer stop()
	code := federation.Code{MachineID: "mch_" + strings.Repeat("a", 32), Name: "mini", Relay: "wss://relay.example", Room: strings.Repeat("d", 64),
		Key: strings.Repeat("b", 64), Secret: federation.SecretPrefix + strings.Repeat("C", 43), Projects: []string{"/w"}, View: true}
	for _, c := range []struct {
		args []string
		want string
		fail bool
	}{
		{[]string{"machine", "list"}, "this machine mch_", false},
		// The invitation names this machine's room at its relay (a loopback
		// relay here, so nothing leaves the machine); no relay, no code.
		{[]string{"admin", "settings", "--relay-url", "ws://127.0.0.1:9"}, "relay", false},
		{[]string{"machine", "invite", "--name", "mini", "--project", dir}, "The relay 127.0.0.1:9 does not answer. No code was made.", true},
		{[]string{"admin", "settings", "--relay-url", relayURL}, "relay", false},
		{[]string{"machine", "invite", "--name", "mini", "--project", dir}, "through " + relayURL, false},
		{[]string{"machine", "list"}, "Mac key ", false},
		{[]string{"machine", "invite", "--name", "air"}, "view: air may read every task and agent", false},
		{[]string{"machine", "invite", "--name", "air", "--no-view"}, "The grant gives nothing", true},
		{[]string{"machine", "add", code.String()}, "machine mini (mch_" + strings.Repeat("a", 32) + ") through wss://relay.example", false},
		{[]string{"machine", "add", code.String()}, "Nothing was sent", false},
		{[]string{"machine", "add", code.String()}, "view: this machine may read", false},
		{[]string{"machine", "add", "cjm1.nope", "--yes"}, "earlier transport (cjm1.). Pair again", true},
		{[]string{"machine", "add", "cjm9.nope", "--yes"}, "not a Cuejack machine code", true},
		{[]string{"machine", "release"}, "quarantine ended", false},
		{[]string{"machine", "display-name", "Basement Mac mini"}, `shows as "Basement Mac mini" (its name now)`, false},
		{[]string{"machine", "list"}, "(Basement Mac mini), history", false},
		{[]string{"machine", "display-name", "--clear"}, "(the default name)", false},
		{[]string{"machine", "list"}, "(" + service.HostName() + "), history", false},
		{[]string{"machine", "display-name", "x", "--clear"}, "either a name or --clear", true},
		{[]string{"machine", "display-name"}, "either a name or --clear", true},
		{[]string{"machine", "display-name", strings.Repeat("x", 41)}, "1 to 40 characters", true},
		{[]string{"machine", "display-name", "Air", "--machine", "air"}, "No machine has this name or id", true},
		// The clear command named by the too-many-names error parses.
		{[]string{"machine", "display-name", "--clear", "--machine", "MACHINE"}, "No machine has this name or id", true},
		{[]string{"admin", "restore"}, "either a backup file or --declare", true},
		{[]string{"admin", "restore", "x.db", "--declare"}, "either a backup file or --declare", true},
		{[]string{"admin", "restore", "--declare"}, "stop the daemon first", true},
		{[]string{"admin", "settings", "--federation-listen", "127.0.0.1:7443"}, "federation-listen", true},
	} {
		out, stderr, err := run(dir, c.args...)
		if (err != nil) != c.fail || !strings.Contains(strings.Join(strings.Fields(out+stderr+errText(err)), " "), c.want) {
			t.Errorf("%v: %v\n%s%s", c.args, err, out, stderr)
		}
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// hotLedger writes to path a ledger with a hot rollback journal
// (testenv.HotJournal): committed at step at, with other uncommitted.
func hotLedger(t *testing.T, path string, at, other int) {
	t.Helper()
	src := freshPath(t, filepath.Join(t.TempDir(), "src.db"))
	db, err := testenv.OpenLedger(src)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(fmt.Sprintf(`PRAGMA user_version=%d`, at))
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	testenv.HotJournal(t, src, path, fmt.Sprintf(`PRAGMA user_version=%d`, other))
}

// files reads path and every sidecar beside it.
func files(path string) map[string]string {
	out := map[string]string{}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if b, err := os.ReadFile(path + suffix); err == nil {
			out[suffix] = string(b)
		}
	}
	return out
}

// committedState reads the ledger's step and whether the uncommitted
// filler table is there, from the ledger at path.
func committedState(t *testing.T, path string) (step, filler int) {
	t.Helper()
	db, err := testenv.OpenLedgerReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`SELECT (SELECT user_version FROM pragma_user_version),(SELECT count(*) FROM sqlite_master WHERE name='hot_filler')`).Scan(&step, &filler); err != nil {
		t.Fatal(err)
	}
	return step, filler
}

func TestRestoreJudgesAHotJournalByItsCommittedState(t *testing.T) {
	t.Parallel()
	state := func(t *testing.T) string {
		dir, err := os.MkdirTemp("/tmp", "cj-cli-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		return dir
	}
	const older = 78 // below the floor
	for name, c := range map[string]struct{ committed, uncommitted int }{
		"older ledger": {older, task.LedgerStep()}, "good ledger": {task.LedgerStep(), older}} {
		t.Run(name, func(t *testing.T) {
			// --declare, on the state directory's own ledger.
			dir := state(t)
			ledger := filepath.Join(dir, "tasks.db")
			hotLedger(t, ledger, c.committed, c.uncommitted)
			before := files(ledger)
			out, stderr, err := run(dir, "admin", "restore", "--declare")
			if c.committed == older {
				if err == nil || !strings.Contains(out+stderr+errText(err), "older Cuejack") {
					t.Fatalf("declare: %v\n%s%s", err, out, stderr)
				}
				after := files(ledger)
				if len(after) != len(before) || after[""] != before[""] || after["-journal"] != before["-journal"] {
					t.Fatal("declare changed the refused ledger")
				}
			} else {
				if err != nil {
					t.Fatalf("declare: %v\n%s%s", err, out, stderr)
				}
				if step, filler := committedState(t, ledger); step != task.LedgerStep() || filler != 0 {
					t.Fatalf("declared state: step=%d filler=%d", step, filler)
				}
			}
			// admin restore BACKUP, over a current ledger.
			dir = state(t)
			ledger = freshPath(t, filepath.Join(dir, "tasks.db"))
			current := files(ledger)
			backup := filepath.Join(t.TempDir(), "backup.db")
			hotLedger(t, backup, c.committed, c.uncommitted)
			saved := files(backup)
			out, stderr, err = run(dir, "admin", "restore", backup)
			if after := files(backup); len(after) != len(saved) || after[""] != saved[""] || after["-journal"] != saved["-journal"] {
				t.Fatal("restore changed the backup")
			}
			if c.committed == older {
				if err == nil || !strings.Contains(out+stderr+errText(err), "older Cuejack") {
					t.Fatalf("restore: %v\n%s%s", err, out, stderr)
				}
				if after := files(ledger); len(after) != len(current) || after[""] != current[""] {
					t.Fatal("a refused restore changed the current ledger")
				}
				if _, err := os.Stat(filepath.Join(dir, "replaced")); !os.IsNotExist(err) {
					t.Fatalf("a refused restore moved the ledger: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("restore: %v\n%s%s", err, out, stderr)
			}
			if step, filler := committedState(t, ledger); step != task.LedgerStep() || filler != 0 {
				t.Fatalf("restored state: step=%d filler=%d", step, filler)
			}
		})
	}
}

// A clean backup restored over a destination ledger with a hot rollback
// journal.
func TestRestoreOverAHotDestinationKeepsTheBackup(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ledger := filepath.Join(dir, "tasks.db")
	identity := func(path string) (epoch string, restored bool, backupRows int) {
		t.Helper()
		db, err := testenv.OpenLedgerReadOnly(path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var at *string
		if err := db.QueryRow(`SELECT history_epoch,restored_at,(SELECT count(*) FROM contexts WHERE id='ctx_backup') FROM federation WHERE id=1`).Scan(&epoch, &at, &backupRows); err != nil {
			t.Fatal(err)
		}
		return epoch, at != nil, backupRows
	}
	// The destination: a current ledger left hot by a crashed writer.
	src := filepath.Join(t.TempDir(), "dest.db")
	s, err := task.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	oldEpoch, _, _ := identity(src)
	testenv.HotJournal(t, src, ledger, `UPDATE settings SET revision=revision+1`)
	// The backup: a clean ledger with its own row.
	backup := filepath.Join(t.TempDir(), "backup.db")
	if s, err = task.Open(backup); err != nil {
		t.Fatal(err)
	}
	s.Close()
	db, err := testenv.OpenLedger(backup)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO contexts(id,originator,profile,cwd,created_at,closed,closed_at) VALUES('ctx_backup','o','fake','/w','2026-11-01T00:00:00.000000000Z',1,'2026-11-01T00:00:00.000000000Z')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	backupEpoch, _, _ := identity(backup)
	if out, stderr, err := run(dir, "admin", "restore", backup); err != nil {
		t.Fatalf("restore: %v\n%s%s", err, out, stderr)
	}
	for _, suffix := range task.Sidecars {
		if _, err := os.Stat(ledger + suffix); !os.IsNotExist(err) {
			t.Fatalf("the replaced ledger left %s beside the new one: %v", suffix, err)
		}
	}
	// The next open, as the daemon's start: nothing is replayed onto it.
	if s, err = task.Open(ledger); err != nil {
		t.Fatal(err)
	}
	s.Close()
	epoch, restored, rows := identity(ledger)
	if epoch == oldEpoch || epoch == backupEpoch || !restored || rows != 1 {
		t.Fatalf("after reopen: epoch %s (old %s, backup %s), restored %v, backup rows %d", epoch, oldEpoch, backupEpoch, restored, rows)
	}
	moved, _ := filepath.Glob(filepath.Join(dir, "replaced", "*", "tasks.db-journal"))
	if len(moved) != 1 {
		t.Fatalf("the replaced ledger's journal was not moved with it: %v", moved)
	}
}

func TestMachineAddressCommand(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := freshPath(t, filepath.Join(dir, "tasks.db"))
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddMachine(context.Background(), task.Machine{PairingID: "pai_00001", Name: "mini", MachineID: "mch_" + strings.Repeat("b", 32),
		Address: "wss://relay.example/v1/table/x", Pin: strings.Repeat("c", 64), Fingerprint: strings.Repeat("d", 64)}, strings.Repeat("e", 64)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error {
		return local.ServeWithOptions(ctx, dir, ready, local.Options{})
	})
	defer stop()
	cases := []struct {
		args []string
		want string
		fail bool
	}{
		{[]string{"machine", "address", "mini"}, "machine mini: typed addresses (0 of 8), tried first in this order: learned addresses: none", false},
		{[]string{"machine", "address", "mini", "--add", "WSS://Mini.Example:443"},
			"machine mini: typed addresses (1 of 8), tried first in this order: wss://mini.example learned addresses: none The change applies when the next channel to the machine opens. A live channel keeps its route.", false},
		{[]string{"machine", "address", "mini", "--add", "wss://mini.example/v1"}, "An address is wss://host or wss://host:port", true},
		{[]string{"machine", "address", "mini", "--add", "wss://b.example:8443"}, "(2 of 8)", false},
		{[]string{"machine", "list"}, "mini: addresses: typed wss://mini.example, wss://b.example:8443; learned none", false},
		{[]string{"machine", "address", "mini", "--remove", "wss://mini.example"}, "(1 of 8), tried first in this order: wss://b.example:8443 learned", false},
		{[]string{"machine", "address", "mini", "--add", "wss://b.example:8443", "--dial", "100.64.57.30"},
			"(1 of 8), tried first in this order: wss://b.example:8443 (dial 100.64.57.30) learned", false},
		{[]string{"machine", "list"}, "mini: addresses: typed wss://b.example:8443 (dial 100.64.57.30); learned none", false},
		{[]string{"machine", "address", "mini", "--add", "wss://b.example:8443", "--dial", "FD7A::1"},
			"wss://b.example:8443 (dial fd7a::1) learned addresses: none Replaced the dial IP 100.64.57.30 of wss://b.example:8443 with fd7a::1.", false},
		{[]string{"machine", "address", "mini", "--add", "wss://b.example:8443"},
			"(1 of 8), tried first in this order: wss://b.example:8443 learned addresses: none Removed the dial IP fd7a::1 of wss://b.example:8443: it connects by its name now.", false},
		{[]string{"machine", "address", "mini", "--dial", "100.64.57.30"}, "A dial IP needs the address that dials it.", true},
		{[]string{"machine", "address", "mini", "--add", "wss://c.example", "--dial", "c.example"}, "A dial IP is one IPv4 address (100.64.0.1) or one IPv6 address without brackets (fd7a::1)", true},
		{[]string{"machine", "address", "nope", "--add", "wss://b.example"}, "No machine has this name or id", true},
		{[]string{"machine", "address"}, "machine", true},
	}
	for i := 2; i <= 8; i++ {
		cases = append(cases, struct {
			args []string
			want string
			fail bool
		}{[]string{"machine", "address", "mini", "--add", "wss://h" + string(rune('0'+i)) + ".example"}, "of 8)", false})
	}
	cases = append(cases, struct {
		args []string
		want string
		fail bool
	}{[]string{"machine", "address", "mini", "--add", "wss://ninth.example"}, "Machine mini has 8 typed addresses, the most. Remove one first. Nothing was changed.", true})
	for _, c := range cases {
		out, stderr, err := run(dir, c.args...)
		if (err != nil) != c.fail || !strings.Contains(strings.Join(strings.Fields(out+stderr+errText(err)), " "), c.want) {
			t.Errorf("%v: %v\n%s%s", c.args, err, out, stderr)
		}
	}
	// An entry that an earlier parser stored and this one refuses.
	st, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.TypeAddress(context.Background(), "pai_00001", task.TypedAddress{}, "wss://h8.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.TypeAddress(context.Background(), "pai_00001", task.TypedAddress{URL: "wss://fd7a::1:8443"}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"machine", "address", "mini"}, "wss://fd7a::1:8443 (not valid) An entry marked (not valid) is not an address and is never tried. Remove it with --remove and its text."},
		{[]string{"machine", "list"}, "wss://h7.example, wss://fd7a::1:8443 (not valid); learned none"},
		{[]string{"machine", "address", "mini", "--remove", "wss://fd7a::1:8443", "--add", "wss://[fd7a::1]:8443"}, "(8 of 8), tried first in this order: wss://b.example:8443"},
	} {
		out, stderr, err := run(dir, c.args...)
		if text := strings.Join(strings.Fields(out+stderr+errText(err)), " "); err != nil || !strings.Contains(text, c.want) {
			t.Errorf("%v: %v\n%s%s", c.args, err, out, stderr)
		}
	}
	if out, _, err := run(dir, "machine", "address", "mini"); err != nil || strings.Contains(out, "not valid") || !strings.Contains(out, "wss://[fd7a::1]:8443") {
		t.Errorf("after the replacement: %v\n%s", err, out)
	}
	if _, err := local.NewClient(dir, service.Agent).MachineAddress(context.Background(), "mini", service.MachineAddressRequest{}); err == nil ||
		!strings.Contains(err.Error(), "owner") {
		t.Fatalf("an agent read the addresses: %v", err)
	}
}
