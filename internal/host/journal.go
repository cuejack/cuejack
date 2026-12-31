package host

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/atomicfile"
)

// Record is one journal line. Data holds the type-specific payload.
type Record struct {
	Seq  int64           `json:"seq"`
	At   string          `json:"at"`
	Type string          `json:"type"`
	Turn int             `json:"turn,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// TimelineKinds is the closed list of record kinds that wait for the host's
// sync tick: what a session shows, with no state that a reliability boundary
// names. Every other kind is a state record and is synced at its write.
var TimelineKinds = map[string]bool{RecActivity: true, RecAdapterOutput: true}

// TimelineSync is the host's sync tick: the longest a timeline record waits
// to be durable and readable.
const TimelineSync = time.Second

// Journal is the host's append-only JSONL file. Appends are written at once
// and made durable by Sync (group commit); readers only ever see synced
// records, so nothing unsynced is acknowledged.
type Journal struct {
	f      *os.File
	lines  []json.RawMessage
	seq    int64
	synced int64
	dirty  bool
	// size is the file's length and syncedSize its length at the last
	// Sync: what a power cut cannot take.
	size, syncedSize int64
	// states counts the state records appended (States).
	states int64
	// grown is closed by the next Sync that adds records (Grown).
	grown chan struct{}
}

// Record and page bounds. A journal page travels as one link frame (at most
// acp.MaxFrame), so pages stop at JournalPageBytes, and a page always holds
// one record, which is at most MaxRecord: every page fits in a frame with
// room for the envelope, and a cursor can always advance.
const (
	MaxRecord        = acp.MaxFrame / 2
	JournalPageBytes = acp.MaxFrame / 4
)

// ErrRecordTooLarge refuses a record that no journal page could carry.
var ErrRecordTooLarge = errors.New("journal record exceeds the record limit")

// writeDelay is a test hook that slows journal appends. powerCutHook is one
// called after a record is written and before any sync of it: when it
// returns true the journal loses what a power cut can take (cutPower).
// timelineSync is the sync tick, which a test changes.
var (
	writeDelay   time.Duration
	powerCutHook func(recordType string) bool
	timelineSync = TimelineSync
)

// cutPower is the worst a power cut does to the journal, for tests: the
// bytes after the last sync go (they are kept beside it in journal.lost,
// for the test to read) and the process exits with status 77 at once.
func (j *Journal) cutPower() {
	lost := make([]byte, j.size-j.syncedSize)
	_, _ = j.f.ReadAt(lost, j.syncedSize)
	_ = os.WriteFile(j.f.Name()+".lost", lost, 0o600)
	_ = j.f.Truncate(j.syncedSize)
	os.Exit(77)
}

// OpenJournal reads the journal, dropping a torn final line (never acknowledged
// because it was never synced). Corruption before the tail is an error.
func OpenJournal(path string) (*Journal, []Record, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, nil, err
	}
	if err := atomicfile.SyncDir(filepath.Dir(path)); err != nil {
		f.Close()
		return nil, nil, err
	}
	j := &Journal{f: f}
	var records []Record
	br := bufio.NewReader(f)
	var good int64
	for {
		line, err := br.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			// A partial last line was never synced and never acknowledged.
			break
		}
		if err != nil {
			f.Close()
			return nil, nil, err
		}
		var r Record
		if err := json.Unmarshal(line, &r); err != nil || r.Seq != j.seq+1 {
			if _, rest := br.Peek(1); rest == io.EOF {
				break // torn final record
			}
			f.Close()
			return nil, nil, fmt.Errorf("journal %s: corrupt record after seq %d", path, j.seq)
		}
		good += int64(len(line))
		j.seq = r.Seq
		j.lines = append(j.lines, json.RawMessage(bytes.TrimRight(line, "\n")))
		records = append(records, r)
	}
	if err := f.Truncate(good); err != nil {
		f.Close()
		return nil, nil, err
	}
	if _, err := f.Seek(good, io.SeekStart); err != nil {
		f.Close()
		return nil, nil, err
	}
	j.synced, j.size, j.syncedSize = j.seq, good, good
	return j, records, nil
}

// JournalState is what a read found of a journal no host holds: how the file
// ends as it reads now. It is a property of the file, not of the history: a
// shorter file can end cleanly. Whether the file continues what the ledger
// imported is the caller's check.
type JournalState string

const (
	// JournalComplete: the file ends at the end of a whole record.
	JournalComplete JournalState = "complete"
	// JournalMissing: there is no journal file.
	JournalMissing JournalState = "missing"
	// JournalEmpty: the file holds no record.
	JournalEmpty JournalState = "empty"
	// JournalCut: a torn or corrupt line ends the records read; what came
	// after it is unknown.
	JournalCut JournalState = "cut"
)

// ScanJournal reads the journal in dir without changing it: the records in
// order, up to a torn or corrupt line, which ends the read, and what the
// read found of the file's end. A missing journal has no records. It reads
// what is written, synced or not: for a look, never for an import
// (ReadStoppedJournal). An error is an unreadable journal.
func ScanJournal(dir string) ([]Record, JournalState, error) {
	f, err := os.Open(filepath.Join(dir, JournalFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, JournalMissing, nil
	}
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	return parseRecords(f)
}

// parseRecords reads journal records in order, up to a torn or corrupt line,
// and says how the read ended.
func parseRecords(r io.Reader) ([]Record, JournalState, error) {
	var out []Record
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		switch {
		case errors.Is(err, io.EOF) && len(line) > 0:
			return out, JournalCut, nil // a partial last line was never synced
		case errors.Is(err, io.EOF) && len(out) == 0:
			return out, JournalEmpty, nil
		case errors.Is(err, io.EOF):
			return out, JournalComplete, nil
		case err != nil:
			return out, "", err
		}
		var r Record
		if json.Unmarshal(line, &r) != nil || r.Seq != int64(len(out))+1 {
			return out, JournalCut, nil
		}
		out = append(out, r)
	}
}

// ErrJournalNotDurable reports that a stopped host's journal could not be
// made durable, so nothing may be imported from it or retired with it.
var ErrJournalNotDurable = errors.New("the journal of the stopped host cannot be made durable")

// ReadStoppedJournal reads the journal of a host that no longer runs, for an
// import from the file. A dead host's complete lines are not all synced: its
// timeline records wait for a tick. So the read first makes the file durable
// and then reads that length only: what it returns, a power cut cannot take.
// It holds the session's ownership lock for the sync and the read. Only a
// host process writes the journal, and a host holds that lock from its start
// to its exit, so no process writes the file meanwhile and none starts. A
// host that owns the directory gives ErrHostRunning; a failed sync
// ErrJournalNotDurable. A missing journal has no records.
func ReadStoppedJournal(dir string) ([]Record, error) {
	records, _, err := ReadStoppedJournalState(dir)
	return records, err
}

// ReadStoppedJournalState is ReadStoppedJournal with how the durable read
// ended, for the cleanup evidence.
func ReadStoppedJournalState(dir string) ([]Record, JournalState, error) {
	// No fork while the lock's descriptor is open (Running).
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	held, err := lock(dir)
	if err != nil {
		return nil, "", err
	}
	defer held.Close()
	f, err := os.OpenFile(filepath.Join(dir, JournalFile), os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, JournalMissing, nil
	}
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	if err := stoppedSync(f); err != nil {
		return nil, "", fmt.Errorf("%w: %s: %v", ErrJournalNotDurable, dir, err)
	}
	info, err := f.Stat()
	if err != nil {
		return nil, "", err
	}
	return parseRecords(io.LimitReader(f, info.Size()))
}

// stoppedSync syncs a stopped host's journal; a test replaces it.
var stoppedSync = func(f *os.File) error { return f.Sync() }

// Append writes a record without syncing it. Records are encoded without
// HTML escaping, as the link sends them (acp), so a line's size is its size
// in a page. A record over MaxRecord is refused.
func (j *Journal) Append(typ string, turn int, data any) (Record, error) {
	var raw json.RawMessage
	if data != nil {
		b, err := encode(data)
		if err != nil {
			return Record{}, err
		}
		raw = b
	}
	r := Record{Seq: j.seq + 1, At: time.Now().UTC().Format(time.RFC3339Nano), Type: typ, Turn: turn, Data: raw}
	line, err := encode(r)
	if err != nil {
		return Record{}, err
	}
	if len(line) > MaxRecord {
		return Record{}, fmt.Errorf("%w: %s record of %d bytes", ErrRecordTooLarge, typ, len(line))
	}
	if writeDelay > 0 {
		time.Sleep(writeDelay)
	}
	if _, err := j.f.Write(append(line, '\n')); err != nil {
		return Record{}, err
	}
	j.seq = r.Seq
	j.size += int64(len(line)) + 1
	j.lines = append(j.lines, line)
	j.dirty = true
	if !TimelineKinds[typ] {
		j.states++
	}
	if powerCutHook != nil && powerCutHook(typ) {
		j.cutPower()
	}
	return r, nil
}

// States counts the state records (every kind outside TimelineKinds)
// appended since the journal was opened.
func (j *Journal) States() int64 { return j.states }

// Sync makes every appended record durable and readable.
func (j *Journal) Sync() error {
	if !j.dirty {
		return nil
	}
	if err := j.f.Sync(); err != nil {
		return err
	}
	j.synced, j.dirty, j.syncedSize = j.seq, false, j.size
	if j.grown != nil {
		close(j.grown)
		j.grown = nil
	}
	return nil
}

// closedChan is a channel that is closed.
var closedChan = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

// Grown returns a channel that is closed once synced records follow cursor:
// at once when some do.
func (j *Journal) Grown(cursor int64) <-chan struct{} {
	if cursor < j.synced {
		return closedChan
	}
	if j.grown == nil {
		j.grown = make(chan struct{})
	}
	return j.grown
}

// Read returns synced records after cursor, at most limit and, past the
// first, at most maxBytes of encoded lines with their separators, and the
// next cursor.
func (j *Journal) Read(cursor int64, limit, maxBytes int) ([]json.RawMessage, int64) {
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= j.synced {
		return []json.RawMessage{}, cursor
	}
	end, size := cursor, 0
	for end < j.synced && end-cursor < int64(limit) {
		n := len(j.lines[end]) + 1
		if end > cursor && size+n > maxBytes {
			break
		}
		size += n
		end++
	}
	return append([]json.RawMessage(nil), j.lines[cursor:end]...), end
}

// encode is JSON without HTML escaping and without the trailing newline.
func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

func (j *Journal) Head() int64 { return j.synced }

func (j *Journal) Close() error { return j.f.Close() }
