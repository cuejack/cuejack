package connector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The delay doubles from 1 s to 60 s with a jitter factor of 0.5 to 1.5.
func TestBackoff(t *testing.T) {
	for i, w := range []time.Duration{1, 2, 4, 8, 16, 32, 60, 60} {
		low, high := delay(i+1, 0), delay(i+1, 0.999999)
		if low != w*time.Second/2 || high < w*time.Second*149/100 || high > w*time.Second*3/2 {
			t.Fatalf("failure %d: %s..%s, want %s x [0.5, 1.5]", i+1, low, high, w*time.Second)
		}
	}
}

// A socket that ends at once is one more failure in a row; one that stayed
// open for a minute starts the count again.
func TestBackoffReset(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "busy", http.StatusServiceUnavailable) }))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	h := testHost("ws"+strings.TrimPrefix(srv.URL, "http"), newMacKey(t), &fakeHandler{})
	// Each dial takes a second by this clock; the fourth takes a minute.
	reads, now := 0, time.Unix(0, 0)
	h.Now = func() time.Time {
		if reads++; reads == 8 {
			now = now.Add(healthyAfter)
		}
		now = now.Add(time.Second / 2)
		return now
	}
	var counts []int
	h.wait = func(n int) time.Duration {
		if counts = append(counts, n); len(counts) == 5 {
			cancel()
		}
		return 0
	}
	KeepRoom(ctx, h)
	if got := counts; len(got) != 5 || got[0] != 1 || got[1] != 2 || got[2] != 3 || got[3] != 1 || got[4] != 2 {
		t.Fatalf("failures in a row: %v", got)
	}
}
