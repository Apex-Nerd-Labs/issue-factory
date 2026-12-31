// Package version reports build information for the issue-factory binary.
//
// Version, Commit and Date are set at build time with ldflags, for example by
// GoReleaser:
//
//	-X github.com/apex-nerd-labs/issue-factory/internal/version.Version={{.Version}}
//
// When they are not set (for example with "go install module@vX.Y.Z"), the
// module version and VCS stamps recorded by the Go toolchain are used.
package version

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
)

// Set via -ldflags "-X ...". Empty means "not set by the linker".
var (
	Version = ""
	Commit  = ""
	Date    = ""
)

// Info is the resolved build information.
type Info struct {
	Version   string
	Commit    string
	Date      string
	GoVersion string
	Platform  string
	CGO       bool
}

// Get resolves build information from ldflags, falling back to debug.ReadBuildInfo.
func Get() Info {
	var bi *debug.BuildInfo
	if b, ok := debug.ReadBuildInfo(); ok {
		bi = b
	}
	return resolve(Version, Commit, Date, bi)
}

func resolve(version, commit, date string, bi *debug.BuildInfo) Info {
	cgo := false
	if bi != nil {
		if version == "" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			version = bi.Main.Version
		}
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				if commit == "" {
					commit = s.Value
				}
			case "vcs.time":
				if date == "" {
					date = s.Value
				}
			case "vcs.modified":
				if s.Value == "true" && commit != "" && !strings.HasSuffix(commit, "-dirty") {
					commit += "-dirty"
				}
			case "CGO_ENABLED":
				cgo = s.Value == "1"
			}
		}
	}
	if version == "" {
		version = "dev"
	}
	if commit == "" {
		commit = "unknown"
	}
	if date == "" {
		date = "unknown"
	}
	return Info{
		Version:   version,
		Commit:    commit,
		Date:      date,
		GoVersion: runtime.Version(),
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
		CGO:       cgo,
	}
}

// String formats the information for "issue-factory version" and "--version".
func (i Info) String() string {
	cgo := "CGO_ENABLED=0"
	if i.CGO {
		cgo = "CGO_ENABLED=1"
	}
	return fmt.Sprintf("issue-factory %s\ncommit: %s\nbuilt: %s\ngo: %s\nplatform: %s\n%s\n",
		i.Version, i.Commit, i.Date, i.GoVersion, i.Platform, cgo)
}
