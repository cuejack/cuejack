//go:build darwin

package appkit

import (
	"runtime"
	"structs"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// NSString conversions use byte lengths in both directions. UTF8String and
// stringWithUTF8String: alone would silently truncate embedded NUL bytes.
func str(s string) objc.ID {
	bytes := []byte(s)
	value := cls("NSString").Send(sel("stringWithBytes:length:encoding:"), bytes, uint64(len(bytes)), uint64(4))
	runtime.KeepAlive(bytes)
	return value
}
func goString(id objc.ID) string {
	if id == 0 {
		return ""
	}
	data := id.Send(sel("dataUsingEncoding:"), uint64(4))
	length := uint64(data.Send(sel("length")))
	if length == 0 {
		return ""
	}
	bytes := objc.Send[*byte](data, sel("bytes"))
	value := string(unsafe.Slice(bytes, int(length)))
	runtime.KeepAlive(data)
	return value
}

// Blocks ABI, integer/pointer arguments only:
// https://clang.llvm.org/docs/Block-ABI-Apple.html
// Framework completions are not in purego's NewBlock cache (purego#536).
type blockLiteral struct {
	_                  structs.HostLayout
	isa                uintptr
	flags, reserved    uint32
	invoke, descriptor uintptr
}

func invokeBlock(block objc.Block, args ...uintptr) {
	// Reinterpret the native address without a uintptr arithmetic round-trip.
	pointer := *(*unsafe.Pointer)(unsafe.Pointer(&block))
	literal := (*blockLiteral)(pointer)
	arguments := append([]uintptr{uintptr(block)}, args...)
	purego.SyscallN(literal.invoke, arguments...)
	runtime.KeepAlive(block) // synchronous invocation; no block escapes its callback
}
