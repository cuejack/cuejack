package relay

import (
	"bytes"
	"testing"
)

func TestIngressFrames(t *testing.T) {
	id := [ChannelIDSize]byte{1, 2, 3}
	for _, c := range []struct {
		frame []byte
		ok    bool
	}{
		{HTTPFrame(id, HTTPHead, []byte("{}")), true},
		{HTTPFrame(id, HTTPBody, []byte{0}), true},
		{HTTPFrame(id, HTTPEnd, nil), true},
		{HTTPFrame(id, HTTPReset, nil), true},
		{HTTPFrame(id, HTTPHead, nil), false},
		{HTTPFrame(id, HTTPBody, nil), false},
		{HTTPFrame(id, HTTPEnd, []byte{0}), false},
		{HTTPFrame(id, HTTPReset, []byte{0}), false},
		{HTTPFrame(id, 5, nil), false},
		{frameHeader(KindHTTP, id), false},
		{append(frameHeader(KindData, id), HTTPEnd), false},
	} {
		got, op, payload, ok := ParseHTTP(c.frame)
		if ok != c.ok || ok && (got != id || op != c.frame[headerSize] || !bytes.Equal(payload, c.frame[headerSize+1:])) {
			t.Errorf("ParseHTTP(% x) = %v", c.frame, ok)
		}
	}
	if _, err := HeadFrame(id, ResponseHead{Status: 200, Header: []Field{{"x", string(make([]byte, MaxHTTPChunk))}}}); err == nil {
		t.Error("a head over one frame was encoded")
	}
}
