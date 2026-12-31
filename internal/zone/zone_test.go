package zone

import (
	"testing"
	"time"
)

// TZ empty, an absolute path, and text that is no zone.
func TestLocalName(t *testing.T) {
	for _, tz := range []string{"Europe/Berlin", ":Europe/Berlin"} {
		t.Setenv("TZ", tz)
		if got := LocalName(); got != "Europe/Berlin" {
			t.Fatalf("TZ=%q: %q", tz, got)
		}
	}
	t.Setenv("TZ", "")
	link := LocalName()
	if link != "" {
		if _, err := time.LoadLocation(link); err != nil || link == "Local" {
			t.Fatalf("the link's name %q: %v", link, err)
		}
	}
	for _, tz := range []string{":", "/usr/share/zoneinfo/Europe/Berlin", ":/usr/share/zoneinfo/Europe/Berlin", "Mars/Olympus", "EST5EDT,M3.2.0,M11.1.0"} {
		t.Setenv("TZ", tz)
		if got := LocalName(); got != link {
			t.Fatalf("TZ=%q: %q, the link gives %q", tz, got, link)
		}
	}
}

func TestTZ(t *testing.T) {
	for in, want := range map[string]string{"Europe/Berlin": "Europe/Berlin", ":Europe/Berlin": "Europe/Berlin", "": "", ":": "", "::x": ":x", "/a/b": "/a/b", ":/a/b": "/a/b"} {
		if got := TZ(in); got != want {
			t.Fatalf("TZ(%q) = %q, want %q", in, got, want)
		}
	}
}
