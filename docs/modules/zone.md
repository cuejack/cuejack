# Zone

## Purpose

What the system says about the local time zone: its IANA name, and the
zone part of a TZ value. Go gives its local zone no name, so a caller
that stores or sends a zone by name asks here: schedules (schedule.R3)
and the usage read (usage.R35). A small stdlib-only package with no
policy; what a caller does with no name is the caller's rule. The host
uses only the TZ form, for the zone of an adapter's environment
(limits.R1), which is another question: a zone as a location, of another
process, mirrored only in the forms Codex reads the same way.

## Rules

- zone.R1: `LocalName` is the IANA name of the local zone: `TZ` when its
  zone part names a zone that loads and is no absolute path, else the
  zoneinfo path that `/etc/localtime` links to (links followed) when
  that loads, else "". It is never `Local`. It does not check the name
  against the process's offset: the usage read does (usage.R35), and a
  schedule stores the name as it is (schedule.R3).
  Tests: `TestLocalName`, `TestUsageProcessZone`.
- zone.R2: `TZ` is the zone part of a TZ value: the value without its
  one optional leading colon. It is the one place that reads that form
  (harness.R39 lists the files that may split on a colon).
  Tests: `TestTZ`, `TestNoOriginatorSplit`.

## Code map

`internal/zone/zone.go`. Callers: `internal/schedule/schedule.go`
(`ZoneName`), `internal/service/usage_zone.go` (`processZone`),
`internal/host/limit.go` (`zoneOf`).
