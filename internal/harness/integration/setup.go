package integration

// SetupIntegration is one harness integration: what `integrate status`
// shows, with its state for a client to judge.
type SetupIntegration struct {
	Harness string `json:"harness"`
	Name    string `json:"name"`
	// State is current, outdated, absent, foreign, disabled, unsupported or
	// unreadable.
	State string `json:"state"`
	Skill string `json:"skill,omitempty"`
	// Delivery is push or pull, with why in DeliveryDetail.
	Delivery       string `json:"delivery"`
	DeliveryDetail string `json:"deliveryDetail,omitempty"`
	// Home is the Codex home it read, Binary the claude command it ran,
	// and Command the cuejack binary a current entry runs. Claude Code's
	// children ran under UserHome (HOME) and ConfigDir (CLAUDE_CONFIG_DIR,
	// empty when unset). Target is the configuration they read: config.toml,
	// or Claude Code's configuration directory. A fix names them all so
	// that it changes what this read checked.
	Home      string `json:"home,omitempty"`
	Binary    string `json:"binary,omitempty"`
	UserHome  string `json:"userHome,omitempty"`
	ConfigDir string `json:"configDir,omitempty"`
	Target    string `json:"target,omitempty"`
	Command   string `json:"command"`
	// PreapprovalOff: installed with pre-approval off; an update keeps it.
	PreapprovalOff bool `json:"preapprovalOff,omitempty"`
	// NoProgram: State is absent only because the harness's program, which alone
	// can say what is installed, was not found.
	NoProgram bool `json:"-"`
	// Facts are integrate status's lines, in order.
	Facts []Fact `json:"facts"`
}

// Fact is one labeled line of a status.
type Fact struct {
	Label string `json:"label"`
	Value string `json:"value"`
}
