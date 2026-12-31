// Package zone reads what the system says about the local time zone
// (zone.md): its IANA name, and the zone part of a TZ value. Go gives its
// local zone no name, so each caller that stores or sends a zone by name
// asks here. It is stdlib only and has no policy of its own.
package zone

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// TZ is the zone part of a TZ value: the value without its optional
// leading colon. It is the one place that reads that form.
func TZ(value string) string { return strings.TrimPrefix(value, ":") }

// LocalName is the IANA name of the local zone: $TZ when it
// names one, else the zoneinfo path /etc/localtime links to; "" when
// neither does. A name is given only when it loads.
func LocalName() string {
	if tz := TZ(os.Getenv("TZ")); tz != "" {
		if _, err := time.LoadLocation(tz); err == nil && !filepath.IsAbs(tz) {
			return tz
		}
	}
	target, err := filepath.EvalSymlinks("/etc/localtime")
	if err != nil {
		return ""
	}
	if _, name, ok := strings.Cut(target, "zoneinfo/"); ok {
		if _, err := time.LoadLocation(name); err == nil {
			return name
		}
	}
	return ""
}
