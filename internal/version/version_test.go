package version

import (
	"runtime/debug"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	bi := &debug.BuildInfo{
		Main: debug.Module{Version: "v1.2.3"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "abc123"},
			{Key: "vcs.time", Value: "2026-12-31T00:00:00Z"},
			{Key: "CGO_ENABLED", Value: "1"},
		},
	}
	cases := []struct {
		name                  string
		version, commit, date string
		bi                    *debug.BuildInfo
		want                  Info
	}{
		{"ldflags win", "0.4.0", "deadbee", "2026-01-01T00:00:00Z", bi, Info{Version: "0.4.0", Commit: "deadbee", Date: "2026-01-01T00:00:00Z", CGO: true}},
		{"go install falls back to module version", "", "", "", bi, Info{Version: "v1.2.3", Commit: "abc123", Date: "2026-12-31T00:00:00Z", CGO: true}},
		{"no build info", "", "", "", nil, Info{Version: "dev", Commit: "unknown", Date: "unknown"}},
		{"devel build", "", "", "", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, Info{Version: "dev", Commit: "unknown", Date: "unknown"}},
		{"dirty tree", "", "", "", &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abc123"}, {Key: "vcs.modified", Value: "true"}}}, Info{Version: "dev", Commit: "abc123-dirty", Date: "unknown"}},
	}
	for _, c := range cases {
		got := resolve(c.version, c.commit, c.date, c.bi)
		if got.Version != c.want.Version || got.Commit != c.want.Commit || got.Date != c.want.Date || got.CGO != c.want.CGO {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
		if got.GoVersion == "" || !strings.Contains(got.Platform, "/") {
			t.Errorf("%s: missing go version or platform: %+v", c.name, got)
		}
	}
}

func TestString(t *testing.T) {
	s := Info{Version: "dev", Commit: "unknown", Date: "unknown", GoVersion: "go1.27.3", Platform: "linux/amd64"}.String()
	for _, want := range []string{"issue-factory dev\n", "commit: unknown\n", "built: unknown\n", "go: go1.27.3\n", "platform: linux/amd64\n", "CGO_ENABLED=0"} {
		if !strings.Contains(s, want) {
			t.Errorf("output %q missing %q", s, want)
		}
	}
}
