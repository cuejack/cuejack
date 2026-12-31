package main

import (
	"runtime/debug"
	"testing"
)

func TestBuildVersion(t *testing.T) {
	vcs := func(revision, modified string) *debug.BuildInfo {
		return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs", Value: "git"},
			{Key: "vcs.revision", Value: revision}, {Key: "vcs.modified", Value: modified}}}
	}
	for _, c := range []struct {
		stamped string
		info    *debug.BuildInfo
		want    string
	}{
		{"26.1227.1-beta", vcs("783c0f8aaaaaaaaaaaaa", "false"), "26.1227.1-beta"},
		{"26.1227.1-beta-3-g1234567-dirty", nil, "26.1227.1-beta-3-g1234567-dirty"},
		{"dev", vcs("783c0f8aaaaaaaaaaaaa", "false"), "dev+783c0f8aaaaa"},
		{"dev", vcs("783c0f8aaaaaaaaaaaaa", "true"), "dev+783c0f8aaaaa-dirty"},
		{"", vcs("abc", ""), "dev+abc"},
		{"dev", &debug.BuildInfo{}, "dev"},
		{"dev", nil, "dev"},
	} {
		if got := buildVersion(c.stamped, c.info); got != c.want {
			t.Errorf("buildVersion(%q) = %q, want %q", c.stamped, got, c.want)
		}
	}
}
