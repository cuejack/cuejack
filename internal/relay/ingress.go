package relay

import (
	"encoding/json"
	"errors"
)

// The ingress: a relay forwards public HTTPS requests under /o/{id}/ to the
// Mac's ingress socket as KindHTTP frames, and the Mac's answers back.
// These frames are plaintext between the relay and the Mac: the relay reads
// and writes them, unlike a device channel's data.

// KindHTTP is an ingress frame: the header's channel id is the request
// id, which the relay picks at random per request; one op byte and its
// payload follow.
const KindHTTP = 0x81

// The ops of an ingress frame. A request is head, body*, end from the
// relay; its answer is head, body*, end from the Mac. reset, from
// either side at any time, abandons the request: the client left or
// timed out (relay to Mac), or the Mac failed it (Mac to relay).
const (
	HTTPHead  = 1
	HTTPBody  = 2
	HTTPEnd   = 3
	HTTPReset = 4
)

// MaxHTTPChunk is the most body bytes one ingress frame carries.
const MaxHTTPChunk = MaxFrame - headerSize - 1

// Field is one header field as a name and a value; a head keeps the
// order and the repeats of its fields.
type Field [2]string

// RequestHead is a request's head: the method, the client's Host, the
// path under the ingress prefix with its query, and the forwarded
// header fields.
type RequestHead struct {
	Method string  `json:"method"`
	Host   string  `json:"host"`
	Path   string  `json:"path"`
	Header []Field `json:"headers"`
}

// ResponseHead is the Mac's answer's head.
type ResponseHead struct {
	Status int     `json:"status"`
	Header []Field `json:"headers"`
}

// HTTPFrame is the ingress frame of request id with op and payload.
func HTTPFrame(id [ChannelIDSize]byte, op byte, payload []byte) []byte {
	b := frameHeader(KindHTTP, id)
	b = append(b, op)
	return append(b, payload...)
}

// HeadFrame encodes a head (a RequestHead or a ResponseHead) in one
// frame; a head over one frame is an error.
func HeadFrame(id [ChannelIDSize]byte, head any) ([]byte, error) {
	b, err := json.Marshal(head)
	if err != nil {
		return nil, err
	}
	if len(b) > MaxHTTPChunk {
		return nil, errors.New("relay: the head does not fit in one frame")
	}
	return HTTPFrame(id, HTTPHead, b), nil
}

// ParseHTTP reads an ingress frame: its request id, op and payload. ok
// is false for another kind, an unknown op, a body without bytes, or an
// end or reset with a payload.
func ParseHTTP(frame []byte) (id [ChannelIDSize]byte, op byte, payload []byte, ok bool) {
	kind, id, ok := Header(frame)
	if !ok || kind != KindHTTP || len(frame) < headerSize+1 {
		return id, 0, nil, false
	}
	op, payload = frame[headerSize], frame[headerSize+1:]
	switch op {
	case HTTPHead, HTTPBody:
		ok = len(payload) > 0
	case HTTPEnd, HTTPReset:
		ok = len(payload) == 0
	default:
		ok = false
	}
	return id, op, payload, ok
}
