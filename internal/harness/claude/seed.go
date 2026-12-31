package claude

import (
	_ "embed"
	"encoding/json"

	"github.com/cuejack/cuejack/internal/harness"
)

//go:embed seed.json
var seedJSON []byte

// Seed is the plugin's own catalog of the provider's options: the models with
// the efforts each offers, and the modes, each with a one-line description.
// High-permission modes (they skip the owner's approvals) are marked, and
// cuejackDefaultMode is the mode Cuejack sets when no call, profile or
// owner setting names one. It
// comes from the adapter's own lists in the phase-c-probes record
// (seedtest/testdata/providers.json); the
// daemon shows it until discovery reads the adapter, and always takes the
// high-permission marks from it.
func Seed() harness.Catalog {
	var c harness.Catalog
	if err := json.Unmarshal(seedJSON, &c); err != nil {
		panic("claude seed.json: " + err.Error()) // a build defect; TestCapabilityConformance catches it
	}
	return c
}
