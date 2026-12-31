// Package wire holds the one wire version of Cuejack: the version of every
// document shape that crosses between two parts of Cuejack that one deploy
// replaces together. It has no dependencies.
package wire

import "strconv"

// Version is raised whenever a shape that crosses one of these
// boundaries changes so that a reader of the other build would misread
// it: a member removed, renamed or required; a member added where the
// reader is strict (federation answers). Every boundary checks it before
// it decodes a document, and a difference ends in one typed refusal that
// names the older side. The boundaries: Mac to Mac (federation), the
// owner channel to the iPhone, the CLI and the menu bar to their daemon.
// The Swift mirror is CuejackKit's Wire.version (TestMirrors). The MCP
// relay and the Claude Code Mod outlive a deploy, so they keep their own
// narrower contracts (local.RelayProtocol; the Mod has none).
const Version = 14

// Text is Version as the headers carry it.
var Text = strconv.Itoa(Version)

// Header is the HTTP header of the version on the local sockets.
const Header = "Cuejack-Wire"

// Older says whether the version text v is older than this build's; a
// text that is no number (absent) is older.
func Older(v string) bool {
	n, err := strconv.Atoi(v)
	return err != nil || n < Version
}
