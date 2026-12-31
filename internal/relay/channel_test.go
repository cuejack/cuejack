package relay

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestProtocolVersions(t *testing.T) {
	k := newKeys(t)
	var hello []byte
	client, mac, _, _ := connect(t, k.clientConfig(), k.macConfig(), func(toMac bool, f []byte) [][]byte {
		if toMac && hello == nil {
			hello = bytes.Clone(f)
		}
		return [][]byte{f}
	})
	if client.err != nil || mac.err != nil {
		t.Fatalf("default label: %v %v", client.err, mac.err)
	}
	if hello[0] != Version {
		t.Fatalf("frame version %d", hello[0])
	}
	explicit := k.clientConfig()
	explicit.Protocol = ProtocolV2
	if client, mac, _, _ := connect(t, explicit, k.macConfig(), nil); client.err != nil || mac.err != nil {
		t.Fatalf("explicit v2: %v %v", client.err, mac.err)
	}
	for _, label := range []string{"cuejack-owner-relay/v1", "cuejack-table/v1"} {
		cc := k.clientConfig()
		cc.Protocol = label
		client, _, _, _ := connect(t, cc, k.macConfig(), nil)
		var rej *RejectError
		if !errors.As(client.err, &rej) || rej.Code != RejectMalformed {
			t.Fatalf("%s hello to an owner relay Mac: %v", label, client.err)
		}
	}
}

func TestChannelMessages(t *testing.T) {
	type encoder interface{ Encode() ([]byte, error) }
	fromDevice := []encoder{
		Call{ID: 1, Op: "task.read", Args: []byte(`{"id":"t"}`)},
		Call{ID: 2, Op: "status.read"},
		Sub{Stream: StreamStatus, Epoch: "e", Cursor: "r"},
		Sub{Stream: StreamConversation, Handle: "@a", Cursor: "q1.2"},
		Unsub{Stream: StreamConversation},
		Ack{Stream: StreamStatus, Seq: 3},
		Ping{N: 9},
	}
	for _, m := range fromDevice {
		b, err := m.Encode()
		if err != nil {
			t.Fatalf("%T: %v", m, err)
		}
		got, err := DecodeChannelFromDevice(b)
		if err != nil || !reflect.DeepEqual(got, m) {
			t.Fatalf("%T: %+v %v", m, got, err)
		}
		if _, err := DecodeChannelFromDevice(append(b, 0)); err == nil && b[0] != msgCall {
			t.Fatalf("%T with a trailing byte decoded", m)
		}
		if _, err := DecodeChannelFromMac(b); err == nil {
			t.Fatalf("%T decoded as the Mac's", m)
		}
	}
	fromMac := []encoder{
		Reply{ID: 1, Status: 200, Body: []byte(`{"a":1}` + "\n")},
		Event{Stream: StreamStatus, Seq: 1, Sub: 1, Status: 200, Epoch: "e", Cursor: "r", Reset: true, Answer: true, Body: []byte(`{}`)},
		Event{Stream: StreamConversation, Seq: 2, Sub: 3, Status: 200, Epoch: "e", Cursor: "q"},
		Pong{N: 9},
	}
	for _, m := range fromMac {
		b, err := m.Encode()
		if err != nil {
			t.Fatalf("%T: %v", m, err)
		}
		got, err := DecodeChannelFromMac(b)
		if err != nil || !reflect.DeepEqual(got, m) {
			t.Fatalf("%T: %+v %v", m, got, err)
		}
		if _, err := DecodeChannelFromDevice(b); err == nil && b[0] != msgReply {
			t.Fatalf("%T decoded as the device's", m)
		}
	}
	bad := []encoder{
		Call{Op: "x"},
		Call{ID: 1},
		Call{ID: 1, Op: "has space"},
		Call{ID: 1, Op: "x", Args: []byte("{")},
		Call{ID: 1, Op: "x", Args: bytes.Repeat([]byte(" "), MaxRequestBody+1)},
		Sub{Stream: StreamStatus, Handle: "@a"},
		Sub{Stream: StreamConversation},
		Sub{Stream: 3},
		Sub{Stream: StreamStatus, Cursor: strings.Repeat("c", maxCursor+1)},
		Unsub{Stream: 0},
		Ack{Stream: StreamStatus},
		Reply{Status: 200},
		Reply{ID: 1, Status: 99},
		Event{Stream: StreamStatus, Sub: 1, Status: 200},
		Event{Stream: StreamStatus, Seq: 1, Status: 200},
		Event{Stream: StreamStatus, Seq: 1, Sub: 1, Status: 200, Epoch: "\n"},
	}
	for _, m := range bad {
		if _, err := m.Encode(); !errors.Is(err, ErrEnvelope) {
			t.Fatalf("%T %+v encoded: %v", m, m, err)
		}
	}
	if _, err := (Reply{ID: 1, Status: 200, Body: append([]byte(`"`), append(bytes.Repeat([]byte("a"), MaxMessage), '"')...)}).Encode(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a reply over one message: %v", err)
	}
	for _, b := range [][]byte{nil, {msgPing}, {msgClose, 0}, {msgEvent + 10}, {msgUnsub, 1, 0}} {
		if _, err := DecodeChannelFromDevice(b); !errors.Is(err, ErrEnvelope) {
			t.Fatalf("% x decoded", b)
		}
	}
	ev, _ := Event{Stream: StreamStatus, Seq: 1, Sub: 1, Status: 200}.Encode()
	ev[20] |= 0x80 // an unknown flag
	if _, err := DecodeChannelFromMac(ev); !errors.Is(err, ErrEnvelope) {
		t.Fatal("an unknown event flag decoded")
	}
}
