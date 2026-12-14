package buildinfo

import (
	"runtime"
	"runtime/debug"
	"strings"
)

var (
	Version   = ""
	Branch    = ""
	Commit    = ""
	BuildTime = ""
)

type Info struct {
	Version   string
	Commit    string
	IsTag     bool
	BuildTime string
	GoVersion string
}

func Current() Info {
	bi, _ := debug.ReadBuildInfo()
	return resolve(Version, Branch, Commit, BuildTime, bi, runtime.Version())
}

func resolve(version, branch, commit, buildTime string, bi *debug.BuildInfo, fallbackGoVersion string) Info {
	version = strings.TrimSpace(version)
	branch = strings.TrimSpace(branch)
	commit = strings.TrimSpace(commit)
	buildTime = strings.TrimSpace(buildTime)

	info := Info{
		BuildTime: buildTime,
		GoVersion: fallbackGoVersion,
	}

	var mainVersion, vcsRevision, vcsTime string
	var vcsModified bool
	if bi != nil {
		mainVersion = bi.Main.Version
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

	if commit != "" {
		info.Commit = shortCommit(commit, false)
	} else if vcsRevision != "" {
		info.Commit = shortCommit(vcsRevision, vcsModified)
	}

	switch {
	case version != "":
		info.Version = version
		info.IsTag = true
	case mainVersion != "" && mainVersion != "(devel)":
		info.Version = mainVersion
		info.IsTag = true
	case branch == "main":
		if info.Commit != "" {
			info.Version = info.Commit
		} else {
			info.Version = "main"
		}
		info.IsTag = false
	case branch != "":
		if info.Commit != "" {
			info.Version = branch + " (" + info.Commit + ")"
		} else {
			info.Version = branch
		}
		info.IsTag = false
	default:
		if info.Commit != "" {
			info.Version = info.Commit
		} else {
			info.Version = "dev"
		}
		info.IsTag = false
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
