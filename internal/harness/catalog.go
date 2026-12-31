package harness

// Catalog is what a provider's adapter offers, read by one discovery run:
// its versions, its default and listed models with their descriptions and
// the efforts each model offers, and its modes.
type Catalog struct {
	Adapter      string         `json:"adapter,omitempty"` // name@version from initialize
	Harness      string         `json:"harness,omitempty"` // the harness binary's --version
	DefaultModel string         `json:"defaultModel,omitempty"`
	Models       []CatalogModel `json:"models"`
	DefaultMode  string         `json:"defaultMode,omitempty"`
	Modes        []Choice       `json:"modes"`
	// CuejackDefaultMode is the mode Cuejack sets when no call, profile or
	// owner setting names one. Only a provider plugin's seed sets it.
	CuejackDefaultMode string `json:"cuejackDefaultMode,omitempty"`
	// LimitedDefaultMode is the mode Cuejack sets instead of a
	// high-permission default when the work's origin allows no
	// high-permission mode (a connected agent's Risky steps level): the
	// highest mode that still sends approvals. Only a provider plugin's
	// seed sets it; it is never high-permission.
	LimitedDefaultMode string `json:"limitedDefaultMode,omitempty"`
}

// CatalogModel is one listed model. Efforts is empty when it offers none.
// Speeds are the speed tiers it offers (SpeedOption); nil is not known (a
// seed without the adapter's word, or a provider without a speed setting).
type CatalogModel struct {
	ID            string   `json:"id"`
	Name          string   `json:"name,omitempty"`
	Description   string   `json:"description,omitempty"`
	Efforts       []string `json:"efforts"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
	Speeds        []string `json:"speeds,omitempty"`
}

// Choice is one listed value with its display text. HighPermission marks a mode
// that skips the owner's approvals; only a provider plugin's seed sets it.
// ACPMode, set only by the seed of a plugin that is its own adapter, makes the
// mode a launch mode: the adapter process starts in it (AdapterArgs applies
// Launch.Mode), and its sessions report ACPMode underneath.
type Choice struct {
	ID             string `json:"id"`
	Name           string `json:"name,omitempty"`
	Description    string `json:"description,omitempty"`
	HighPermission bool   `json:"highPermission,omitempty"`
	ACPMode        string `json:"acpMode,omitempty"`
}

// Model returns the listed model with id.
func (c Catalog) Model(id string) (CatalogModel, bool) {
	for _, m := range c.Models {
		if m.ID == id {
			return m, true
		}
	}
	return CatalogModel{}, false
}
