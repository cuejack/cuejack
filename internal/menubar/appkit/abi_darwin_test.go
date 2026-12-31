//go:build darwin

package appkit

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

func foundation(t *testing.T) {
	t.Helper()
	if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
		t.Fatal(err)
	}
}
func TestNSStringRoundTripIncludesNUL(t *testing.T) {
	// A pool is drained on the thread that made it; the goroutine
	// could move threads while it waits (subtests, -race at load).
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	foundation(t)
	pool := newObject("NSAutoreleasePool")
	defer pool.Send(sel("drain"))
	for _, s := range []string{"", "Continue safely\x00\nURL: https://example.com", "汉字 🎴\x00 tail"} {
		if got := goString(str(s)); got != s {
			t.Fatalf("got %q want %q", got, s)
		}
	}
}
func TestForeignBlockABI(t *testing.T) {
	foundation(t)
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	if err != nil {
		t.Fatal(err)
	}
	var create func(uintptr, objc.Block) objc.Block
	purego.RegisterLibFunc(&create, lib, "dispatch_block_create")
	ran := false
	ours := objc.NewBlock(func(_ objc.Block) { ran = true })
	defer ours.Release()
	foreign := create(0, ours)
	defer foreign.Release()
	if foreign == ours || foreign == 0 {
		t.Fatal("runtime did not create foreign block")
	}
	invokeBlock(foreign)
	if !ran {
		t.Fatal("foreign completion not invoked")
	}
	// Verify the notification's integer signature and block argument too, with
	// a synthetic foreign header that has no entry in purego's NewBlock cache.
	var gotBlock, gotOptions uintptr
	var allocate func(uint64) *blockLiteral
	var free func(*blockLiteral)
	purego.RegisterLibFunc(&allocate, lib, "malloc")
	purego.RegisterLibFunc(&free, lib, "free")
	literal := allocate(uint64(unsafe.Sizeof(blockLiteral{})))
	if literal == nil {
		t.Fatal("cannot allocate foreign header")
	}
	defer free(literal)
	*literal = blockLiteral{invoke: purego.NewCallback(func(block, options uintptr) { gotBlock, gotOptions = block, options })}
	address := uintptr(unsafe.Pointer(literal))
	invokeBlock(objc.Block(address), 24)
	runtime.KeepAlive(literal)
	if gotBlock != address || gotOptions != 24 {
		t.Fatal(gotBlock, gotOptions)
	}
}
