package appkit

import "structs"

// point, size and rect are Cocoa's NSPoint, NSSize and NSRect: passed by
// value to the runtime on darwin, plain geometry elsewhere.
type point struct {
	_    structs.HostLayout
	X, Y float64
}
type size struct {
	_    structs.HostLayout
	W, H float64
}
type rect struct {
	_      structs.HostLayout
	Origin point
	Size   size
}
