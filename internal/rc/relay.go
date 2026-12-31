package rc

import (
	"context"
	"encoding/hex"

	"github.com/cuejack/cuejack/internal/service"
)

// AuthorizeRelay adapts the common key policy to the connector's Handler.
// RC needs no handshake reservation.
func (s *Server) AuthorizeRelay(ctx context.Context, key []byte) (func(), error) {
	return nil, s.authorizeRelay(ctx, key)
}

// authorizeRelay admits an active device key on either route, or any key
// while a pairing code is live (for a pairing only).
func (s *Server) authorizeRelay(ctx context.Context, key []byte) error {
	_, err := s.owner.RelayPeer(ctx, hex.EncodeToString(key))
	return err
}

// relayAnswer is relay.room's answer.
type relayAnswer struct {
	Relay *service.PhoneRelay `json:"relay"`
}
