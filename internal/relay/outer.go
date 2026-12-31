package relay

// The outer routing between the endpoints and a relay service: the relay reads only a frame's
// header, and the Mac's one socket carries the frames of every channel.
const (
	KindClientHello = kindClientHello
	KindMacHello    = kindMacHello
	KindReject      = kindReject
	KindData        = kindData
	// KindEnd is the relay's own frame on the Mac's socket, header only,
	// in both directions: a channel's device socket ended (relay to Mac),
	// or the Mac ended the channel (Mac to relay). It is never sent to a
	// device and authenticates nothing.
	KindEnd = 0x80
)

// Header reads a frame's version 1 header: its kind and channel id. ok
// is false for a frame shorter than the header or of another version.
func Header(frame []byte) (kind byte, channel [ChannelIDSize]byte, ok bool) {
	if len(frame) < headerSize || frame[0] != Version {
		return 0, channel, false
	}
	copy(channel[:], frame[2:headerSize])
	return frame[1], channel, true
}

// EndFrame is the KindEnd frame of channel.
func EndFrame(channel [ChannelIDSize]byte) []byte { return frameHeader(KindEnd, channel) }

// RejectFrame is the Mac's reject of a client hello on channel, for a
// refusal before the handshake runs (RejectBusy).
func RejectFrame(channel [ChannelIDSize]byte, code RejectCode) []byte { return reject(channel, code) }
