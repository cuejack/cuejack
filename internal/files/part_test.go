package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"testing"
	"time"
)

// A part grows only at its length, survives a restart (a new Store on the
// same folder), refuses a quota it would pass, and becomes the object only
// complete and with the bytes its name says; bad bytes remove it; an old
// part goes with Collect; an object missing for a take is ErrNoObject.
func TestPartAppendResumes(t *testing.T) {
	dir := stateDir(t)
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	data := bytes.Repeat([]byte("0123456789abcdef"), (Chunk+Chunk/2)/16)
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	size := int64(len(data))
	const peer = "grant_x"
	if r, err := s.Have(peer, sha, size); err != nil || r != (Received{}) {
		t.Fatalf("nothing yet: %+v %v", r, err)
	}
	if r, err := s.Append(ctx, peer, sha, size, 0, data[:Chunk]); err != nil || r != (Received{Offset: Chunk}) {
		t.Fatalf("first chunk: %+v %v", r, err)
	}
	// Cut: a new store on the same folder sees what arrived.
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := s.Have(peer, sha, size); err != nil || r.Offset != Chunk || r.Complete {
		t.Fatalf("after the cut: %+v %v", r, err)
	}
	// Another offset writes nothing and says the length.
	if r, err := s.Append(ctx, peer, sha, size, 0, data[:16]); err != nil || r.Offset != Chunk {
		t.Fatalf("other offset: %+v %v", r, err)
	}
	// A chunk past the file's end, or over the cap, is refused.
	if _, err := s.Append(ctx, peer, sha, size, Chunk, make([]byte, size)); err == nil {
		t.Fatal("a chunk past the end was taken")
	}
	// The quota refuses the next chunk, and the part keeps its length.
	s.SetQuota(Chunk + 10)
	if _, err := s.Append(ctx, peer, sha, size, Chunk, data[Chunk:]); !errors.Is(err, ErrQuota) {
		t.Fatalf("over quota: %v", err)
	}
	s.SetQuota(Quota)
	if r, err := s.Append(ctx, peer, sha, size, Chunk, data[Chunk:]); err != nil || !r.Complete {
		t.Fatalf("last chunk: %+v %v", r, err)
	}
	if b, err := os.ReadFile(s.ObjectPath(sha)); err != nil || !bytes.Equal(b, data) {
		t.Fatalf("object: %d bytes %v", len(b), err)
	}
	if _, err := os.Stat(s.partPath(peer, sha, size)); !os.IsNotExist(err) {
		t.Fatalf("the part stayed: %v", err)
	}
	if o, err := s.Take(ctx, sha, size, "x.txt"); err != nil || o.Size != size || o.Media != "text/plain" || content(t, o.Path) != string(data) {
		t.Fatalf("take: %+v %v", o, err)
	}
	if _, err := s.Take(ctx, sha, size-1, "x.txt"); !errors.Is(err, ErrSizeDiffers) {
		t.Fatalf("take of another size: %v", err)
	}
	if r, err := s.Have(peer, sha, size); err != nil || !r.Complete {
		t.Fatalf("have after: %+v %v", r, err)
	}
	// Bytes that do not hash to the name remove the part.
	other := sha256.Sum256([]byte("other"))
	bad := hex.EncodeToString(other[:])
	if _, err := s.Append(ctx, peer, bad, 4, 0, []byte("nope")); !errors.Is(err, ErrPartBad) {
		t.Fatalf("bad bytes: %v", err)
	}
	if r, _ := s.Have(peer, bad, 4); r != (Received{}) {
		t.Fatalf("bad part kept: %+v", r)
	}
	// A part no chunk extended for PartAge goes with Collect.
	if _, err := s.Append(ctx, peer, bad, 5, 0, []byte("ot")); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-PartAge - time.Minute)
	if err := os.Chtimes(s.partPath(peer, bad, 5), old, old); err != nil {
		t.Fatal(err)
	}
	collect(t, s, sha)
	if r, _ := s.Have(peer, bad, 5); r != (Received{}) {
		t.Fatalf("old part kept: %+v", r)
	}
	if _, err := s.Take(ctx, bad, 5, "x.txt"); !errors.Is(err, ErrNoObject) {
		t.Fatalf("take of a missing object: %v", err)
	}
	if _, err := s.ReadAt(bad, 0); !errors.Is(err, ErrNoObject) {
		t.Fatalf("read of a missing object: %v", err)
	}
	if b, err := s.ReadAt(sha, Chunk); err != nil || !bytes.Equal(b, data[Chunk:]) {
		t.Fatalf("read at: %d %v", len(b), err)
	}
}

// A finalize that stopped after the part was made read-only and before
// its rename leaves a full 0400 part: the next Append verifies and
// promotes it under the budget's lock, never opening it for writing; a
// full part of other bytes is removed; a part longer than the file starts
// again.
func TestPartFinalizeResumes(t *testing.T) {
	dir := stateDir(t)
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	data := []byte("a whole file")
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	size := int64(len(data))
	const peer = "grant_x"
	path := s.partPath(peer, sha, size)
	// The state a stop before the rename leaves.
	if err := os.WriteFile(path, data, 0o400); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := s.Have(peer, sha, size); err != nil || r != (Received{Offset: size}) {
		t.Fatalf("have: %+v %v", r, err)
	}
	if r, err := s.Append(ctx, peer, sha, size, size, nil); err != nil || !r.Complete {
		t.Fatalf("resume: %+v %v", r, err)
	}
	if b, err := os.ReadFile(s.ObjectPath(sha)); err != nil || !bytes.Equal(b, data) {
		t.Fatalf("object: %q %v", b, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("part stayed: %v", err)
	}
	// A full read-only part of other bytes goes.
	other := sha256.Sum256([]byte("other bytes!"))
	osha := hex.EncodeToString(other[:])
	if err := os.WriteFile(s.partPath(peer, osha, size), data, 0o400); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(ctx, peer, osha, size, size, nil); !errors.Is(err, ErrPartBad) {
		t.Fatalf("bad full part: %v", err)
	}
	if r, _ := s.Have(peer, osha, size); r != (Received{}) {
		t.Fatalf("bad part kept: %+v", r)
	}
	// A part longer than the file starts again.
	if err := os.WriteFile(s.partPath(peer, osha, size), append(data, 'x'), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Append(ctx, peer, osha, size, 0, data[:4]); err != nil || r != (Received{}) {
		t.Fatalf("long part: %+v %v", r, err)
	}
	if r, _ := s.Have(peer, osha, size); r != (Received{}) {
		t.Fatalf("long part kept: %+v", r)
	}
}

// A finalize that stopped before the rename of an empty file leaves an
// empty 0400 part: it is a full part too, and the next Append promotes it
// with no writable open.
func TestPartFinalizeResumesEmpty(t *testing.T) {
	dir := stateDir(t)
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(nil)
	sha := hex.EncodeToString(sum[:])
	const peer = "grant_x"
	path := s.partPath(peer, sha, 0)
	if err := os.WriteFile(path, nil, 0o400); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Have(peer, sha, 0); err != nil || r != (Received{}) {
		t.Fatalf("have: %+v %v", r, err)
	}
	if r, err := s.Append(context.Background(), peer, sha, 0, 0, nil); err != nil || !r.Complete {
		t.Fatalf("resume: %+v %v", r, err)
	}
	if info, err := os.Stat(s.ObjectPath(sha)); err != nil || info.Size() != 0 {
		t.Fatalf("object: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("part stayed: %v", err)
	}
}

// Held is the one size check: an object held under a hash counts only for
// its own length. Have, Append's fast path and a part past the size say
// ErrSizeDiffers for any other size, and nothing is accepted.
func TestPartSizeEvidence(t *testing.T) {
	s, err := Open(stateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	data := []byte("abc")
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	const peer = "grant_x"
	if _, err := s.Append(ctx, peer, sha, 3, 0, data); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Held(sha, 3); !ok || err != nil {
		t.Fatalf("held: %v %v", ok, err)
	}
	for _, size := range []int64{0, 1, 4} {
		if ok, err := s.Held(sha, size); ok || !errors.Is(err, ErrSizeDiffers) {
			t.Fatalf("held size %d: %v %v", size, ok, err)
		}
		if r, err := s.Have(peer, sha, size); r.Complete || !errors.Is(err, ErrSizeDiffers) {
			t.Fatalf("have size %d: %+v %v", size, r, err)
		}
		if r, err := s.Append(ctx, peer, sha, size, 0, nil); r.Complete || !errors.Is(err, ErrSizeDiffers) {
			t.Fatalf("append size %d: %+v %v", size, r, err)
		}
	}
	// A part longer than the size given is no evidence of the file.
	other := sha256.Sum256([]byte("xyz"))
	osha := hex.EncodeToString(other[:])
	if err := os.WriteFile(s.partPath(peer, osha, 3), []byte("xyzw"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Have(peer, osha, 3); r != (Received{}) || !errors.Is(err, ErrSizeDiffers) {
		t.Fatalf("long part: %+v %v", r, err)
	}
}
