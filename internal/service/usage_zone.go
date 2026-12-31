package service

import (
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/zone"
)

// The zone of a usage read: days are cut in a time zone, at the read; the
// stored rows hold instants and do not change. A zone is an IANA name or a
// fixed offset. The zone travels with the query to the paired machines, so
// every machine cuts the same days.

// usageZone is a resolved zone: its canonical text, as the answer gives
// it, and the location that cuts days.
type usageZone struct {
	name string
	loc  *time.Location
}

// utcZone cuts UTC days and names no zone: the cut of a machine's answer to a
// request without a zone.
var utcZone = usageZone{loc: time.UTC}

var (
	zoneOffset = regexp.MustCompile(`^[+-](\d\d):(\d\d)$`)
	zoneName   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+\-/]{0,63}$`)
)

// zoneOffsetMax is the largest offset a zone can have, in hours.
const zoneOffsetMax = 14

// errZone is a zone that this machine cannot use: text that is no zone,
// or a name its zone data does not hold.
var errZone = fail(InvalidArgument, "zone must be an IANA time zone name such as Europe/Berlin, or an offset such as +08:00, that this machine knows.")

// parseZone reads a zone as a query gives it: a fixed offset (+HH:MM or
// -HH:MM, at most 14 hours), or an IANA name that this machine's zone data
// holds. "Local" is no name: it would be another zone on each machine.
func parseZone(text string) (usageZone, error) {
	if m := zoneOffset.FindStringSubmatch(text); m != nil {
		h, _ := strconv.Atoi(m[1])
		min, _ := strconv.Atoi(m[2])
		if min > 59 || h > zoneOffsetMax || h == zoneOffsetMax && min > 0 {
			return usageZone{}, errZone
		}
		secs := h*3600 + min*60
		if text[0] == '-' {
			secs = -secs
		}
		return usageZone{name: text, loc: time.FixedZone(text, secs)}, nil
	}
	if !zoneName.MatchString(text) || text == "Local" {
		return usageZone{}, errZone
	}
	loc, err := time.LoadLocation(text)
	if err != nil {
		return usageZone{}, errZone
	}
	return usageZone{name: text, loc: loc}, nil
}

// SetLocalZone makes zone this service's local zone in place of the
// process's: tests give the daemons of one process different local zones with
// it.
func (s *Service) SetLocalZone(zone string) error {
	z, err := parseZone(zone)
	if err != nil {
		return err
	}
	s.localZone.Store(&z)
	return nil
}

// zone resolves the zone of a read: the one the query names, else this
// machine's local zone.
func (s *Service) zone(text string, now time.Time) (usageZone, error) {
	if text != "" {
		return parseZone(text)
	}
	if z := s.localZone.Load(); z != nil {
		return *z, nil
	}
	return processZone(now), nil
}

// UsageZone resolves a zone as a usage read does: its canonical name and its
// location. The shaped view uses it for its dates and then names that zone in
// its one query, so both use one zone.
func (s *Service) UsageZone(zone string) (string, *time.Location, error) {
	z, err := s.zone(zone, time.Now())
	return z.name, z.loc, err
}

// processZone is the local zone of this process as a zone that another
// machine can use. Go's local zone has no name, so the name is the system's
// (zone.LocalName). It is used only when it gives the local zone's offset at
// now, so it never disagrees with the process. With no such name the zone is
// the local offset at now: a fixed offset, which does not follow daylight
// saving, and the answer says it.
func processZone(now time.Time) usageZone {
	return namedOrOffset(zone.LocalName(), now)
}

// namedOrOffset is the zone of name when it is a zone that gives the
// process's own offset at now, else that offset as a zone.
func namedOrOffset(name string, now time.Time) usageZone {
	_, offset := now.In(time.Local).Zone()
	if z, err := parseZone(name); err == nil {
		if _, o := now.In(z.loc).Zone(); o == offset {
			return z
		}
	}
	sign := '+'
	if offset < 0 {
		sign, offset = '-', -offset
	}
	z, err := parseZone(fmt.Sprintf("%c%02d:%02d", sign, offset/3600, offset%3600/60))
	if err != nil {
		// No real zone is outside the offsets parseZone reads.
		return usageZone{name: "UTC", loc: time.UTC}
	}
	return z
}

// day is the key of the day that holds a ledger stamp: the civil date in the
// zone; "" for a stamp that is no time.
func (z usageZone) day(stamp string) string {
	at, err := time.Parse(task.TimeLayout, stamp)
	if err != nil {
		return ""
	}
	return at.In(z.loc).Format(time.DateOnly)
}

// dayStart is the first instant of the civil day that a date (YYYY-MM-DD)
// names in the zone: the earliest instant whose local date is that date or a
// later one. It is searched, not built from a wall clock: where a zone's
// clock jumps at midnight, a wall clock of 00:00 names no instant or two. A
// local date is within a day of the same UTC date.
func (z usageZone) dayStart(date string) (time.Time, bool) {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return time.Time{}, false
	}
	lo, hi := d.Add(-24*time.Hour), d.Add(24*time.Hour)
	for hi.Sub(lo) > time.Second {
		mid := lo.Add(hi.Sub(lo) / 2).Truncate(time.Second)
		if mid.In(z.loc).Format(time.DateOnly) >= date {
			hi = mid
		} else {
			lo = mid
		}
	}
	return hi, true
}
