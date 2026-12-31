// Package jsonl reads a session record that a harness keeps as a file of JSON
// lines and that grows to tens of MiB: from its end, never whole. Each read has
// one budget for every byte it reads, and buffers at most one line of LineCap
// bytes.
package jsonl

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
)

const (
	readBlock  = 64 << 10
	ReadBudget = 4 << 20
	LineCap    = 1 << 20
)

// Open opens the regular file at path without following a link in its last
// part, and without blocking: a FIFO or a device there never holds the read.
func Open(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFREG || syscall.SetNonblock(fd, false) != nil {
		syscall.Close(fd)
		return nil, errors.New("not a regular file")
	}
	return os.NewFile(uintptr(fd), path), nil
}

// New is a reader of f with a whole budget.
func New(f *os.File) *Reader { return &Reader{f: f, Budget: ReadBudget} }

// Inode is the file's identity: another inode is another file.
func Inode(f *os.File) (uint64, int64, error) {
	st, err := f.Stat()
	if err != nil {
		return 0, 0, err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, fmt.Errorf("no inode for %s", f.Name())
	}
	return uint64(sys.Ino), st.Size(), nil
}

// Position is where a backward read starts: rows end at off. While seen is
// above zero the read is inside a row over LineCap whose last seen bytes
// end at off+seen; it discards back to that row's start.
type Position struct {
	Off  int64
	Seen int64
}

// rowVisit is called for each complete row of at most LineCap bytes, its
// bytes without the newline, or for a longer row as shrink gives it with
// its cuts; it returns false to end the page before that row.
type rowVisit func(start, end int64, line []byte, cuts []Cut) bool

// bigVisit is called for a row over LineCap: its end and its size, exact
// when its start was found, else a lower bound.
type bigVisit func(end, size int64, exact bool)

// Reader reads one file within one budget.
type Reader struct {
	f      *os.File
	Budget int64
}

// readAt reads n bytes at off, counted against the budget.
func (r *Reader) readAt(off int64, n int) ([]byte, error) {
	b := make([]byte, n)
	got, err := r.f.ReadAt(b, off)
	r.Budget -= int64(got)
	if got < n {
		if err == nil || errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return b, nil
}

// Back reads rows from p toward the file's start, newest first, and returns
// where the page ends. It reads 64 KiB blocks while the budget lasts. When
// the budget ends inside a row of at most LineCap, the page ends at that
// row's end and the next read reads it again whole; with extend (the
// page's own read, once per page) a page with no complete row yet reads on
// past the budget up to LineCap of it. Any other read (a call's search)
// stops at the budget. Only a row over
// LineCap carries over, as the position's seen bytes. The returned position
// is below p unless the file's start was reached or visit ended the page
// at once.
func (r *Reader) Back(p Position, extend bool, visit rowVisit, big bigVisit) (Position, error) {
	pos := p.Off
	rowEnd := p.Off + p.Seen // the end of the row being read
	discarding := p.Seen > 0
	var chunks [][]byte // the row's bytes read so far, newest first
	size := int64(0)    // their length, or every byte seen while discarding
	if discarding {
		size = p.Seen
	}
	complete := false // a whole row was read in this page
	// carried: the row being read is the one the position's seen bytes
	// carry over from an earlier read; it stays a note.
	carried := p.Seen > 0
	take := func(b []byte) {
		if len(b) == 0 {
			return
		}
		size += int64(len(b))
		if discarding {
			return
		}
		if size > LineCap {
			discarding, chunks = true, nil
			return
		}
		chunks = append(chunks, b)
	}
	// finish ends the row at start; it reports false when visit ended the
	// page before it.
	finish := func(start int64) bool {
		if rowEnd <= start {
			return true
		}
		var line []byte
		var cuts []Cut
		ok := !discarding
		if ok {
			line = make([]byte, 0, size)
			for i := len(chunks) - 1; i >= 0; i-- {
				line = append(line, chunks[i]...)
			}
			// The row's own newline is its last byte.
			line = bytes.TrimSuffix(line, []byte{'\n'})
		} else if !carried {
			line, cuts, ok = r.shrink(start, rowEnd)
		}
		if !ok {
			big(rowEnd, rowEnd-start, true)
		} else if !visit(start, rowEnd, line, cuts) {
			return false
		}
		complete = true
		rowEnd, chunks, size, discarding, carried = start, nil, 0, false, false
		return true
	}
	for pos > 0 {
		n := int64(readBlock)
		if r.Budget <= 0 {
			switch {
			case discarding:
				big(rowEnd, rowEnd-pos, false)
				return Position{Off: pos, Seen: rowEnd - pos}, nil
			case rowEnd == pos:
				return Position{Off: pos}, nil
			case complete || !extend:
				return Position{Off: rowEnd}, nil
			}
			// No complete row yet: read on past the budget, up to LineCap.
		} else {
			n = min(n, r.Budget)
		}
		n = min(n, pos)
		start := pos - n
		data, err := r.readAt(start, int(n))
		if err != nil {
			return p, err
		}
		pos = start
		// Newlines before the current row's own (at rowEnd-1) end older rows.
		lim := int(min(n, rowEnd-1-start))
		for {
			j := -1
			if lim > 0 {
				j = bytes.LastIndexByte(data[:lim], '\n')
			}
			if j < 0 {
				take(data[:min(n, rowEnd-start)])
				break
			}
			take(data[j+1 : min(n, rowEnd-start)])
			if !finish(start + int64(j) + 1) {
				return Position{Off: rowEnd}, nil
			}
			lim = j
			data = data[:j+1]
			n = int64(j + 1)
		}
	}
	if !finish(0) {
		return Position{Off: rowEnd}, nil
	}
	return Position{}, nil
}

// LastRowEnd finds the end of the file's last complete row: the position
// after its last newline. A last line without one is being written and is
// left for a later read. ok is false when no newline was found within the
// budget.
func (r *Reader) LastRowEnd(size int64) (int64, bool, error) {
	pos := size
	for pos > 0 && r.Budget > 0 {
		n := min(int64(readBlock), pos, r.Budget)
		data, err := r.readAt(pos-n, int(n))
		if err != nil {
			return 0, false, err
		}
		if j := bytes.LastIndexByte(data, '\n'); j >= 0 {
			return pos - n + int64(j) + 1, true, nil
		}
		pos -= n
	}
	return 0, pos == 0, nil
}

// Forward reads the complete rows from off to size, oldest first, and
// returns the end of the last one. skip discards up to the first newline
// (a cursor inside a row). A row over LineCap is shrunk, else given to
// big, exact.
func (r *Reader) Forward(off, size int64, skip bool, visit func(start, end int64, line []byte, cuts []Cut), big bigVisit) (int64, error) {
	var line []byte
	rowStart, over := off, skip
	pos := off
	for pos < size {
		n := min(int64(readBlock), size-pos)
		data, err := r.readAt(pos, int(n))
		if err != nil {
			return off, err
		}
		for len(data) > 0 {
			j := bytes.IndexByte(data, '\n')
			if j < 0 {
				if !over {
					if len(line)+len(data) > LineCap {
						over, line = true, nil
					} else {
						line = append(line, data...)
					}
				}
				pos += int64(len(data))
				break
			}
			end := pos + int64(j) + 1
			switch {
			case skip:
				skip = false
			case over || len(line)+j > LineCap:
				if shrunk, cuts, ok := r.shrink(rowStart, end); ok {
					visit(rowStart, end, shrunk, cuts)
				} else {
					big(end, end-rowStart, true)
				}
			default:
				visit(rowStart, end, append(line, data[:j]...), nil)
			}
			line, over, rowStart, pos = nil, false, end, end
			data = data[j+1:]
		}
	}
	return rowStart, nil
}

// RowAt reads the row that starts at start: start must follow a newline
// (or be the file's start), and the row must end within the budget; a row
// over LineCap is shrunk.
func (r *Reader) RowAt(start int64) ([]byte, []Cut, int64, bool) {
	if start < 0 {
		return nil, nil, 0, false
	}
	if start > 0 {
		b, err := r.readAt(start-1, 1)
		if err != nil || b[0] != '\n' {
			return nil, nil, 0, false
		}
	}
	var line []byte
	pos := start
	for r.Budget > 0 {
		b := make([]byte, min(int64(readBlock), r.Budget))
		got, err := r.f.ReadAt(b, pos)
		r.Budget -= int64(got)
		j := bytes.IndexByte(b[:got], '\n')
		if len(line) <= LineCap {
			if j >= 0 {
				line = append(line, b[:j]...)
			} else {
				line = append(line, b[:got]...)
			}
		}
		if j >= 0 {
			end := pos + int64(j) + 1
			if len(line) > LineCap {
				shrunk, cuts, ok := r.shrink(start, end)
				return shrunk, cuts, end, ok
			}
			return line, nil, end, true
		}
		pos += int64(got)
		if err != nil {
			return nil, nil, 0, false
		}
	}
	return nil, nil, 0, false
}

// Shrinking. A row over LineCap is read again forward, once its start is known,
// and each JSON string in it longer than shrinkString is replaced by a marker
// that names its cut: where its bytes are in the file. The rest of the row is
// kept as it is; the shrunk row must fit in LineCap. Only the JSON string
// syntax is read (quotes and escapes), so a marker always stands for one whole
// string.
const shrinkString = 16 << 10

// Cut is one string shrink left out: its bytes between the quotes, at off
// in the file, n long, and its first shrinkString bytes.
type Cut struct {
	off  int64
	N    int64
	Head []byte
}

// cutMarker is the string a cut stands as in a shrunk row: a NUL, "cj" and
// the cut's index. A row that was not shrunk has no cuts, so no marker.
const cutMarker = "\x00cj"

// CutOf is the cut that a string of a shrunk row stands for.
func CutOf(s string, cuts []Cut) (Cut, bool) {
	k, err := strconv.Atoi(strings.TrimPrefix(s, cutMarker))
	if len(cuts) == 0 || !strings.HasPrefix(s, cutMarker) || err != nil || k < 0 || k >= len(cuts) {
		return Cut{}, false
	}
	return cuts[k], true
}

// shrink reads the row [start, end) again, its newline last, and gives it
// shrunk with its cuts; ok is false when it does not fit in LineCap. The
// bytes it reads are not counted against the budget: the row was read
// within it once, so shrinking at most doubles a read.
func (r *Reader) shrink(start, end int64) ([]byte, []Cut, bool) {
	var out, str []byte
	var cuts []Cut
	in, esc, long := false, false, false
	var strOff int64
	buf := make([]byte, readBlock)
	for pos := start; pos < end; {
		n := min(int64(readBlock), end-pos)
		if got, _ := r.f.ReadAt(buf[:n], pos); int64(got) < n {
			return nil, nil, false
		}
		for i, c := range buf[:n] {
			switch {
			case !in:
				if c == '"' {
					in, long, str, strOff = true, false, str[:0], pos+int64(i)+1
				} else {
					out = append(out, c)
				}
				continue
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				in = false
				if long {
					out = append(out, `"\u0000cj`+strconv.Itoa(len(cuts))+`"`...)
					cuts = append(cuts, Cut{off: strOff, N: pos + int64(i) - strOff, Head: str})
					str = nil
				} else {
					out = append(append(append(out, '"'), str...), '"')
				}
				continue
			}
			if !long {
				if str = append(str, c); len(str) > shrinkString {
					long, str = true, str[:shrinkString:shrinkString]
				}
			}
		}
		if len(out) > LineCap {
			return nil, nil, false
		}
		pos += n
	}
	return bytes.TrimSuffix(out, []byte{'\n'}), cuts, !in
}

// CutBytes reads a cut's bytes, at most limit of them, as the JSON string
// gives them (escapes undone).
func (r *Reader) CutBytes(c Cut, limit int64) (string, bool) {
	if c.N > limit {
		return "", false
	}
	b := make([]byte, c.N)
	if got, _ := r.f.ReadAt(b, c.off); int64(got) < c.N {
		return "", false
	}
	if bytes.IndexByte(b, '\\') < 0 {
		return string(b), true
	}
	var s string
	if json.Unmarshal(append(append([]byte{'"'}, b...), '"'), &s) != nil {
		return "", false
	}
	return s, true
}
