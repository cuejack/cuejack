package harness

// An integration is a plugin and one surface of its harness, such as its
// CLI or its desktop app. The surfaces of one harness can differ in what
// Cuejack reaches, so each is its own column of the capability map,
// declared here and never derived from a session at run time. The
// capability table and the map are in internal/harness/capability.

// CapabilityID names one capability of the capability table: A<n> on the
// attached side, H<n> on the hosted side.
type CapabilityID string

// Levels of a surface's claim.
const (
	// Supported: the surface's sessions implement the capability at the
	// session level (a push Session's Inputter, Stopper or Turns, or
	// what a pull session's driver reports), which no plugin-level
	// interface shows.
	Supported = "supported"
	// Partial: the surface reaches only part of the capability; Note says
	// which part.
	Partial = "partial"
	// Absent: the surface does not reach a capability its plugin
	// implements; Note says why.
	Absent = "absent"
	// Unknown: the plugin declares the capability, but no dated record
	// lists it for this integration; it is not counted as supported.
	Unknown = "unknown"
)

// Claim is what one surface states of one capability, beyond what its
// plugin's interfaces show.
type Claim struct {
	ID    CapabilityID
	Level string
	Note  string
}

// Surface is one attached integration of a plugin.
type Surface struct {
	// Name is the surface's part of the integration id: "cli", "desktop".
	Name string
	// Title is the integration's display name.
	Title string
	// Desktop marks a desktop app.
	Desktop bool
	// Command is the CLI whose --version line gives the surface's
	// version; "" when Cuejack cannot read it.
	Command string
	// CheckedWith is the harness version a dated record of the surface
	// ran; "" when the surface has no version to read.
	CheckedWith string
	// Simple marks an integration of the simple level: messages, the wake and a
	// view of the session. It does not have the owner's controls, so the core
	// of its kind is not asked of it; the map shows what it lacks.
	Simple bool
	// Claims are the surface's statements beyond its plugin's interfaces.
	Claims []Claim
}

// A Titled plugin gives its harness's display name for the map; without
// it the map shows the plugin's name.
type Titled interface {
	Title() string
}

// A Surfaced plugin declares its attached surfaces. Every attached plugin
// and every channel is one; it declares at least one surface.
type Surfaced interface {
	Plugin
	Titled
	// Surfaces are its attached integrations, CLI first.
	Surfaces() []Surface
}
