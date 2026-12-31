package main

import (
	"fmt"
	"runtime/debug"
	"strings"
)

// versionString is what --version prints: the release, and the commit it was
// built from if go knows it (builds from a git checkout), ex.
//
//	rest v0.14.0 (89a0918, 2026-12-28, modified)
func versionString(release string, settings []debug.BuildSetting) string {
	var commit, date, modified string
	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			commit = s.Value[:min(7, len(s.Value))]
		case "vcs.time": // (the commit's)
			date, _, _ = strings.Cut(s.Value, "T")
		case "vcs.modified":
			if s.Value == "true" {
				modified = "modified"
			}
		}
	}
	if commit == "" {
		return "rest " + release
	}
	details := []string{commit}
	for _, d := range []string{date, modified} {
		if d != "" {
			details = append(details, d)
		}
	}
	return fmt.Sprintf("rest %s (%s)", release, strings.Join(details, ", "))
}

func printVersion() {
	var settings []debug.BuildSetting
	if info, ok := debug.ReadBuildInfo(); ok {
		settings = info.Settings
	}
	fmt.Println(versionString(string(a.Version), settings))
}
