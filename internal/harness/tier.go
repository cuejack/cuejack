package harness

import "encoding/json"

// A TierReader is a hosted plugin whose adapter tells the client its
// account's subscription tier unasked, in an extension notification of
// its own.
type TierReader interface {
	// Tier reads one notification: ok when it is the adapter's account
	// notice; tier is then the account's subscription tier, "" when the
	// notice names none (signed out, a key that is no subscription).
	Tier(method string, params json.RawMessage) (tier string, ok bool)
}
