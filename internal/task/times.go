package task

import (
	"time"
)

// TimeLayout is the one layout of every time the ledger writes: UTC with nine
// fraction digits, so two of its values sort as text in time order. It is RFC
// 3339; RFC3339Nano parsers read it.
const TimeLayout = "2006-01-02T15:04:05.000000000Z"

// Stamp formats a time as the ledger writes it (TimeLayout).
func Stamp(t time.Time) string { return t.UTC().Format(TimeLayout) }

// ledgerText is RFC 3339 time t, such as a host journal's, in TimeLayout;
// t itself when it does not parse.
func ledgerText(t string) string {
	at, err := time.Parse(time.RFC3339Nano, t)
	if err != nil {
		return t
	}
	return Stamp(at)
}
