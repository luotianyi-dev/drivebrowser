package buildinfo

import (
	"runtime/debug"
	"testing"
)

func TestResolveBuildInfo(t *testing.T) {
	bi := &debug.BuildInfo{
		GoVersion: "go1.26.5",
		Main:      debug.Module{Version: "v0.9.0"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "1717ad4abcdef0123456789abcdef0123456789abcdef0123456789abcdef012"},
			{Key: "vcs.time", Value: "2026-12-08T10:00:00Z"},
			{Key: "vcs.modified", Value: "true"},
		},
	}

	got := resolve(" v1.2.3 ", " 0123456789abcdef0123456789abcdef01234567 ", " 2026-12-08T12:00:00Z ", bi, "go1.25.0")
	if got.Version != "v1.2.3" || got.Commit != "0123456" || got.BuildTime != "2026-12-08T12:00:00Z" || got.GoVersion != "go1.26.5" {
		t.Fatalf("Unexpected ldflags resolution: %+v", got)
	}

	got = resolve("", "", "", bi, "go1.25.0")
	if got.Version != "v0.9.0" || got.Commit != "1717ad4-dirty" || got.BuildTime != "2026-12-08T10:00:00Z" || got.GoVersion != "go1.26.5" {
		t.Fatalf("Unexpected debug.BuildInfo fallback: %+v", got)
	}

	devel := &debug.BuildInfo{
		Main: debug.Module{Version: "(devel)"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "abcdef1234567890"},
			{Key: "vcs.modified", Value: "false"},
		},
	}
	got = resolve("", "", "", devel, "go1.26.5")
	if got.Version != "dev" || got.Commit != "abcdef1" || got.BuildTime != "" || got.GoVersion != "go1.26.5" {
		t.Fatalf("Unexpected devel fallback: %+v", got)
	}

	got = resolve("", "v1.0.0-dirty", "", nil, "go1.26.5")
	if got.Version != "dev" || got.Commit != "v1.0.0-dirty" || got.BuildTime != "" || got.GoVersion != "go1.26.5" {
		t.Fatalf("Unexpected nil BuildInfo fallback: %+v", got)
	}
}
