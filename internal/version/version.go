// Package version reports which build of dtnd is running, so every log line
// and experiment result can be traced back to a commit.
package version

import (
	"fmt"
	"runtime"
	"runtime/debug"
)

// Version is set at build time:
//
//	go build -ldflags "-X github.com/rumetla/dtnd/internal/version.Version=v0.1.0"
//
// When it is not set, String falls back to the VCS revision the Go toolchain
// embeds in every binary built inside a git checkout.
var Version = "dev"

// String returns a one-line description such as
// "dtnd dev (rev 1a2b3c4d5e6f, modified) go1.26.8 linux/amd64".
func String(program string) string {
	rev, dirty := revision()
	s := fmt.Sprintf("%s %s", program, Version)
	if rev != "" {
		if len(rev) > 12 {
			rev = rev[:12]
		}
		s += " (rev " + rev
		if dirty {
			s += ", modified"
		}
		s += ")"
	}
	return fmt.Sprintf("%s %s %s/%s", s, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

func revision() (rev string, dirty bool) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", false
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	return rev, dirty
}
