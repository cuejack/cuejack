package task

import (
	"context"
	"slices"
	"strings"
	"time"
)

// HandOver is the one check of the bytes that uses grant: a grant is only a
// row, and whoever gives a recipient the paths calls this first, before it
// makes its text and with no transaction open. A file that an agent changed
// or removed ends its use, missing, so the recipient's text says so; the work
// goes on. It returns the uses as they are now, also with an error, which
// says that an end was not recorded.
func (s *Store) HandOver(ctx context.Context, uses []FileUse) ([]FileUse, error) {
	if s.files == nil {
		return uses, nil
	}
	uses = slices.Clone(uses)
	type fact struct{ lost, unread bool }
	facts := map[string]fact{} // by path: uses share it
	at := time.Now()
	var ids []string
	for i := range uses {
		u := &uses[i]
		if !u.Live() || u.Path == "" {
			continue
		}
		now, seen := facts[u.Path]
		if !seen {
			lost, err := s.files.Lost(ctx, u.SHA256, u.Name, u.Path)
			now = fact{lost, err != nil}
			facts[u.Path] = now
		}
		u.Unread = now.unread
		if now.lost {
			u.EndedWhy, u.EndedAt, u.Path = EndedMissing, at, ""
			ids = append(ids, u.ID)
		}
	}
	if len(ids) == 0 {
		return uses, nil
	}
	_, err := s.exec(ctx, `UPDATE file_uses SET ended_at=?,ended_why=? WHERE ended_at IS NULL AND id IN (SELECT value FROM json_each(?))`,
		Stamp(at), EndedMissing, jsonList(ids))
	return uses, err
}

// handOverNotices is HandOver of the files each notice gives its reader. The
// notices are handed over already, so an end that cannot be recorded is
// logged and does not hold them: the text says it, and the next hand-over
// finds it again.
func (s *Store) handOverNotices(ctx context.Context, list []Notice) {
	for i := range list {
		n := &list[i]
		if n.Sent || len(n.Files) == 0 {
			continue
		}
		var err error
		if n.Files, err = s.HandOver(ctx, n.Files); err != nil {
			s.files.Logf("files: the end of a missing file of notice %s was not recorded: %v", n.ID, err)
		}
	}
}

// handOverDigest is handOverNotices of a digest whose text comes next.
func (s *Store) handOverDigest(ctx context.Context, d *Digest) *Digest {
	if d != nil {
		s.handOverNotices(ctx, d.Notices)
	}
	return d
}

// HandOverDigests is HandOver of the files each digest gives its reader:
// for whoever makes the digests' text, just before each send of it.
func (s *Store) HandOverDigests(ctx context.Context, list ...Digest) {
	for _, d := range list {
		s.handOverNotices(ctx, d.Notices)
	}
}

// GoneNote names the files of a turn whose use ended after its text was
// made: that text is fixed and still gives their paths. "" for none. An end
// stays, so a later note says the same or more.
func GoneNote(uses []FileUse) string {
	var lines []string
	for _, u := range uses {
		line := "- " + u.Name + " at " + u.Listed + ": removed (" + EndedText(u.EndedWhy) + ")"
		if !u.Live() && !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "Files named above that are gone now (do not use their paths):\n" + strings.Join(lines, "\n")
}
