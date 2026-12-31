package harness

import "encoding/json"

// Registration is an originator's delivery record. Agents see their own;
// the owner lists everyone's with their open digests.
type Registration struct {
	Originator string `json:"originator"`
	// Native is the native session that serves the originator's role now,
	// in the owner's list only.
	Native  string          `json:"native,omitempty"`
	Plugin  string          `json:"plugin"`
	Kind    string          `json:"kind"`
	Address json.RawMessage `json:"address,omitempty"`
	// Status is the latest reason push delivery waits; empty when it works.
	Status string `json:"status,omitempty"`
	// Waiter fields describe a pull plugin's session: whether a waiter is
	// live, when it last polled, and when the session released it.
	Live       bool   `json:"live,omitempty"`
	SeenAt     string `json:"seenAt,omitempty"`
	ReleasedAt string `json:"releasedAt,omitempty"`
	// HookAt is when the session's own turn hook last called Cuejack;
	// empty when it never did.
	HookAt    string   `json:"hookAt,omitempty"`
	UpdatedAt string   `json:"updatedAt,omitempty"`
	Digests   []Digest `json:"digests,omitempty"`
}

// Digest is a push delivery whose receipt is not yet confirmed.
type Digest struct {
	ID        string `json:"id"`
	Phase     string `json:"phase"`
	Detail    string `json:"detail,omitempty"`
	Notices   int    `json:"notices"`
	CreatedAt string `json:"createdAt"`
}
