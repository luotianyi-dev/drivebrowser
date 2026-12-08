package buildinfo

import (
	"runtime"
	"runtime/debug"
	"strings"
)

var (
	Version   = ""
	Commit    = ""
	BuildTime = ""
)

type Info struct {
	Version   string
	Commit    string
	BuildTime string
	GoVersion string
}

func Current() Info {
	bi, _ := debug.ReadBuildInfo()
	return resolve(Version, Commit, BuildTime, bi, runtime.Version())
}

func resolve(version, commit, buildTime string, bi *debug.BuildInfo, fallbackGoVersion string) Info {
	version = strings.TrimSpace(version)
	commit = strings.TrimSpace(commit)
	buildTime = strings.TrimSpace(buildTime)

	info := Info{
		Version:   version,
		BuildTime: buildTime,
		GoVersion: fallbackGoVersion,
	}

	var vcsRevision, vcsTime string
	var vcsModified bool
	if bi != nil {
		if info.Version == "" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			info.Version = bi.Main.Version
		}
		if bi.GoVersion != "" {
			info.GoVersion = bi.GoVersion
		}
		for _, setting := range bi.Settings {
			switch setting.Key {
			case "vcs.revision":
				vcsRevision = setting.Value
			case "vcs.time":
				vcsTime = setting.Value
			case "vcs.modified":
				vcsModified = setting.Value == "true"
			}
		}
	}

	if info.Version == "" {
		info.Version = "dev"
	}
	if commit != "" {
		info.Commit = shortCommit(commit, false)
	} else if vcsRevision != "" {
		info.Commit = shortCommit(vcsRevision, vcsModified)
	}
	if info.BuildTime == "" {
		info.BuildTime = vcsTime
	}

	return info
}

func shortCommit(raw string, dirty bool) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if len(raw) > 7 && isHex(raw) {
		raw = raw[:7]
	}
	if dirty && !strings.HasSuffix(raw, "-dirty") {
		raw += "-dirty"
	}
	return raw
}

func isHex(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		isDigit := c >= '0' && c <= '9'
		isLower := c >= 'a' && c <= 'f'
		isUpper := c >= 'A' && c <= 'F'
		if !isDigit && !isLower && !isUpper {
			return false
		}
	}
	return true
}
