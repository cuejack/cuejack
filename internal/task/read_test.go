package task

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The store has one connection. Every callback exit must release the read
// transaction so a later read or write can use that connection.
func TestTaskReadSnapshotReleasesConnection(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"success", "error", "cancel"} {
		t.Run(outcome, func(t *testing.T) {
			f := newFixture(t)
			tk := f.delegate("one", "one")
			ctx, cancel := context.WithCancel(f.ctx)
			defer cancel()
			stop := errors.New("stop reading")
			err := f.s.ReadTaskSnapshot(ctx, func(r TaskReader) error {
				got, err := r.Get(ctx, tk.ID)
				if err != nil || got.ID != tk.ID {
					t.Fatalf("snapshot read: %+v %v", got, err)
				}
				switch outcome {
				case "error":
					return stop
				case "cancel":
					cancel()
					// Wait for database/sql's cancellation rollback through a
					// fresh connection use. Commit must still return cancellation.
					next, finish := context.WithTimeout(f.ctx, 5*time.Second)
					defer finish()
					if _, err := f.s.Get(next, tk.ID); err != nil {
						t.Fatal(err)
					}
				}
				return nil
			})
			switch outcome {
			case "success":
				if err != nil {
					t.Fatal(err)
				}
			case "error":
				if !errors.Is(err, stop) {
					t.Fatal(err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			}
			next, finish := context.WithTimeout(f.ctx, 5*time.Second)
			defer finish()
			if _, _, err := f.s.Message(next, MessageIn{Originator: "orig", TaskID: tk.ID, Key: "later", Text: "later", WhenBusy: FollowUp}); err != nil {
				t.Fatal("connection not released:", err)
			}
			if msgs, err := f.s.Messages(next, tk.ID); err != nil || len(msgs) != 1 {
				t.Fatalf("later read: %+v %v", msgs, err)
			}
		})
	}
}
