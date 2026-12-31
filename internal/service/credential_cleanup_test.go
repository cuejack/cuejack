package service

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// A worker can retain an active snapshot while the owner removes or
// revokes that relationship. Explicit ordering fixes the interleaving; no
// sleeps or real network run.
func TestEndedPairingKeyReadKeepsDirectoryGone(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"remove", "revoke"} {
		t.Run(end, func(t *testing.T) {
			ctx := t.Context()
			var svc *Service
			var store *task.Store
			var snapshot task.Machine
			var grant string
			if end == "remove" {
				svc, store, snapshot, _ = viewWorkerFixture(t, false)
			} else {
				// B's reverse pairing is coupled to the grant made by the initial
				// ceremony, as in TestRevokeEndsBothDirections/revoke_on_B.
				f := newLinkFixture(t)
				svc, store, grant = f.svc, f.s, f.g.ID
				svc.fed.StateDir = t.TempDir()
				pairing := "pai_stale_read"
				fingerprint, err := writeCredential(svc.fed.StateDir, pairing, "synthetic code")
				if err != nil {
					t.Fatal(err)
				}
				m, _, err := store.PairBack(ctx, task.ReceiptIn{Grant: grant, Key: task.TokenHash("back"), Digest: strings.Repeat("d", 64), Epoch: f.epoch},
					task.Machine{PairingID: pairing, Name: "mini", MachineID: f.g.MachineID, Address: "127.0.0.1:1", Pin: strings.Repeat("c", 64), Fingerprint: fingerprint}, task.TokenHash("synthetic code"))
				if err != nil {
					t.Fatal(err)
				}
				snapshot, err = store.MachinePaired(ctx, m.PairingID, "remote_grant", "hep_"+strings.Repeat("e", 32), task.Scopes{View: true})
				if err != nil || snapshot.Direction != task.DirectionBack {
					t.Fatalf("reverse pairing: %+v %v", snapshot, err)
				}
			}
			// A previous worker pass can already have cached the transport. Each
			// call still reads its recorded key, so the cache cannot hide removal.
			if _, err := svc.linkTransport(snapshot); err != nil {
				t.Fatal(err)
			}
			if end == "remove" {
				if _, err := svc.RemoveMachine(ctx, Owner, snapshot.PairingID); err != nil {
					t.Fatal(err)
				}
			} else {
				ended, err := svc.RevokeMachine(ctx, Owner, grant)
				if err != nil || ended.RevokedAt == "" {
					t.Fatalf("revoke: %+v %v", ended, err)
				}
			}
			removed, err := store.MachineByRef(ctx, snapshot.PairingID)
			if err != nil || removed.State != "removed" {
				t.Fatalf("state after end: %s %v", removed.State, err)
			}
			dir := filepath.Join(svc.fed.StateDir, "machines", snapshot.PairingID)
			if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("owner did not delete credential directory: %v", err)
			}
			// The snapshot was acquired before end; resume the worker only now.
			done := make(chan error, 1)
			go func() { _, err := svc.linkTransport(snapshot); done <- err }()
			select {
			case err := <-done:
				if !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("stale read did not report a missing key: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("stale key read did not end")
			}
			if entries, err := os.ReadDir(dir); !errors.Is(err, fs.ErrNotExist) {
				names := make([]string, 0, len(entries))
				for _, entry := range entries {
					names = append(names, entry.Name())
				}
				t.Fatalf("key read recreated removed directory: remaining files=%q, err=%v", names, err)
			}
			// The read cannot restore ledger authority either.
			removed, err = store.MachineByRef(ctx, snapshot.PairingID)
			if err != nil || removed.State != "removed" {
				t.Fatalf("stale read changed removal: %s %v", removed.State, err)
			}
		})
	}
}
