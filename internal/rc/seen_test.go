package rc

import (
	"fmt"
	"testing"
	"time"
)

func TestDeviceChannelRecordBound(t *testing.T) {
	t.Parallel()
	var m seenChannels
	t0 := time.Now()
	m.opened("live", "relay", t0)
	for i := range seenMax - 1 {
		k := fmt.Sprint("k", i)
		m.opened(k, "relay", t0)
		m.ended(k, t0.Add(time.Duration(i+1)*time.Second))
	}
	m.opened("new", "direct", t0)
	if len(m) != seenMax {
		t.Fatalf("%d keys kept", len(m))
	}
	if _, ok := m["k0"]; ok {
		t.Fatal("the key that ended first is still kept")
	}
	if _, ok := m["live"]; !ok {
		t.Fatal("a live channel was dropped")
	}
}
