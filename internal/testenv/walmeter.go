package testenv

import (
	"encoding/binary"
	"os"
	"testing"
)

// WALMeter counts what the ledger's one connection writes, from SQLite's
// own files: the frames appended to the write-ahead log (one page of the
// database each), the commits among them, and the distinct pages a
// checkpoint copies back into the database file. It reads the WAL's frame
// headers and the wal-index header (the -shm file); it must be read after
// every operation of a single writer, so no log restart passes unseen.
type WALMeter struct {
	t        *testing.T
	Path     string
	salt     [8]byte
	frames   uint32   // valid frames of this log generation (mxFrame)
	backfill uint32   // frames of it already copied to the database
	Pages    []uint32 // page number of each frame of this generation
}

// WALPage is the ledger's page size.
const WALPage = 4096

// WALCost is the ledger's writes during one measured span.
type WALCost struct {
	Frames, Commits, Checkpoints, CheckpointPages int
}

// Add adds o to c.
func (c *WALCost) Add(o WALCost) {
	c.Frames += o.Frames
	c.Commits += o.Commits
	c.Checkpoints += o.Checkpoints
	c.CheckpointPages += o.CheckpointPages
}

// Bytes is what the span wrote: a frame is a page and a 24-byte header;
// a checkpoint writes each distinct page once.
func (c WALCost) Bytes() int64 {
	return int64(c.Frames)*(WALPage+24) + int64(c.CheckpointPages)*WALPage
}

// Syncs is the span's fsync count under synchronous=FULL, as SQLite's
// documentation gives it (the meter cannot see a sync): one of the log per
// commit, and one of the log and one of the database per checkpoint.
func (c WALCost) Syncs() int { return c.Commits + 2*c.Checkpoints }

// NewWALMeter starts a meter of the ledger at path.
func NewWALMeter(t *testing.T, path string) *WALMeter {
	m := &WALMeter{t: t, Path: path}
	m.Take()
	return m
}

// Take returns the writes since the last take.
func (m *WALMeter) Take() WALCost {
	m.t.Helper()
	var cost WALCost
	shm, err := os.ReadFile(m.Path + "-shm")
	if err != nil || len(shm) < 136 {
		m.t.Fatalf("wal-index: %v (%d bytes)", err, len(shm))
	}
	wal, err := os.Open(m.Path + "-wal")
	if err != nil {
		m.t.Fatal(err)
	}
	defer wal.Close()
	// The wal-index is in the machine's byte order; the log is big-endian.
	frames, backfill := binary.NativeEndian.Uint32(shm[16:]), binary.NativeEndian.Uint32(shm[96:])
	var head [32]byte
	if _, err := wal.ReadAt(head[:], 0); err != nil {
		if frames == 0 {
			return cost // an empty log
		}
		m.t.Fatal(err)
	}
	var salt [8]byte
	copy(salt[:], head[16:24])
	if salt != m.salt {
		// The log restarted: the old generation was copied back in full.
		if rest := distinct(m.Pages[m.backfill:]); rest > 0 {
			cost.Checkpoints++
			cost.CheckpointPages += rest
		}
		m.salt, m.frames, m.backfill, m.Pages = salt, 0, 0, nil
	}
	for i := m.frames; i < frames; i++ {
		var fh [8]byte
		if _, err := wal.ReadAt(fh[:], 32+int64(i)*(WALPage+24)); err != nil {
			m.t.Fatal(err)
		}
		m.Pages = append(m.Pages, binary.BigEndian.Uint32(fh[:4]))
		cost.Frames++
		if binary.BigEndian.Uint32(fh[4:]) != 0 {
			cost.Commits++
		}
	}
	m.frames = frames
	if backfill > m.backfill {
		cost.Checkpoints++
		cost.CheckpointPages += distinct(m.Pages[m.backfill:backfill])
		m.backfill = backfill
	}
	return cost
}

func distinct(pages []uint32) int {
	seen := map[uint32]bool{}
	for _, p := range pages {
		seen[p] = true
	}
	return len(seen)
}
