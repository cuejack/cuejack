package connector_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
)

// The room host sends its secret in the upgrade's Authorization, which
// the relay sees in plaintext.
func TestHostRefusalLogKeepsNoCredential(t *testing.T) {
	for _, reflect := range []bool{false, true} {
		t.Run(fmt.Sprintf("reflect=%v", reflect), func(t *testing.T) {
			key, err := relay.LoadOrCreateMacKey(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			const label = "a room label"
			secret := connector.RoomSecret(key, label)
			var sawAuth atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got := r.Header.Get("Authorization")
				sawAuth.Store(got == "Bearer "+secret)
				w.WriteHeader(http.StatusInternalServerError)
				if reflect {
					fmt.Fprint(w, got)
				} else {
					fmt.Fprint(w, "room full")
				}
			}))
			defer srv.Close()
			// A failure stop: the refusal's State call ends the keeper.
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var mu sync.Mutex
			var log bytes.Buffer
			var cause error
			connector.KeepRoom(ctx, connector.Host{
				Name:  "room",
				URL:   func(context.Context) (string, error) { return "ws" + strings.TrimPrefix(srv.URL, "http"), nil },
				Key:   func() (*relay.MacKey, error) { return key, nil },
				Label: label,
				Logf: func(f string, a ...any) {
					mu.Lock()
					defer mu.Unlock()
					fmt.Fprintf(&log, f+"\n", a...)
				},
				State: func(up bool, err error) {
					if !up {
						cause = err
						cancel()
					}
				},
			})
			if !sawAuth.Load() {
				t.Fatal("the relay did not get the host's Authorization")
			}
			var re *connector.RoomError
			if !errors.As(cause, &re) || re.Status != 500 || (reflect && !strings.Contains(re.Reason, secret)) {
				t.Fatal("the returned RoomError changed")
			}
			mu.Lock()
			got := log.String()
			mu.Unlock()
			if strings.Contains(got, secret) {
				t.Fatal("the log holds the room secret")
			}
			want := "room: the relay refused its room (HTTP 500, room full)"
			if reflect {
				want = "room: the relay refused its room (HTTP 500, other)"
			}
			if !strings.Contains(got, want) {
				t.Fatalf("log: %q", strings.ReplaceAll(got, secret, "<secret>"))
			}
		})
	}
}
