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

	got := resolve(" v1.2.3 ", " main ", " 0123456789abcdef0123456789abcdef01234567 ", " 2026-12-08T12:00:00Z ", bi, "go1.25.0")
	if got.Version != "v1.2.3" || !got.IsTag || got.Commit != "0123456" || got.BuildTime != "2026-12-08T12:00:00Z" || got.GoVersion != "go1.26.5" {
		t.Fatalf("Unexpected tag build resolution: %+v", got)
	}

	got = resolve("", "main", "ce31aa2abcdef", "", nil, "go1.26.5")
	if got.Version != "ce31aa2" || got.IsTag || got.Commit != "ce31aa2" || got.GoVersion != "go1.26.5" {
		t.Fatalf("Unexpected main branch resolution: %+v", got)
	}

	got = resolve("", "main", "", "", nil, "go1.26.5")
	if got.Version != "main" || got.IsTag || got.Commit != "" {
		t.Fatalf("Unexpected main branch without commit resolution: %+v", got)
	}

	got = resolve("", " dev/ci ", "ce31aa2", "", nil, "go1.26.5")
	if got.Version != "dev/ci (ce31aa2)" || got.IsTag || got.Commit != "ce31aa2" {
		t.Fatalf("Unexpected non-main branch resolution: %+v", got)
	}

	got = resolve("", "dev/ci", "", "", nil, "go1.26.5")
	if got.Version != "dev/ci" || got.IsTag || got.Commit != "" {
		t.Fatalf("Unexpected non-main branch without commit resolution: %+v", got)
	}

	got = resolve("", "", "", "", bi, "go1.25.0")
	if got.Version != "v0.9.0" || !got.IsTag || got.Commit != "1717ad4-dirty" || got.BuildTime != "2026-12-08T10:00:00Z" || got.GoVersion != "go1.26.5" {
		t.Fatalf("Unexpected debug.BuildInfo fallback: %+v", got)
	}

	devel := &debug.BuildInfo{
		Main: debug.Module{Version: "(devel)"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "abcdef1234567890"},
			{Key: "vcs.modified", Value: "false"},
		},
	}
	got = resolve("", "", "", "", devel, "go1.26.5")
	if got.Version != "abcdef1" || got.IsTag || got.Commit != "abcdef1" || got.BuildTime != "" || got.GoVersion != "go1.26.5" {
		t.Fatalf("Unexpected devel fallback: %+v", got)
	}

	got = resolve("", "", "", "", nil, "go1.26.5")
	if got.Version != "dev" || got.IsTag || got.Commit != "" || got.BuildTime != "" || got.GoVersion != "go1.26.5" {
		t.Fatalf("Unexpected nil BuildInfo fallback with empty commit: %+v", got)
	}
}
