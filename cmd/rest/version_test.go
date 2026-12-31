package main

import (
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"testing"
)

func TestVersionString(t *testing.T) {
	commit := debug.BuildSetting{Key: "vcs.revision", Value: "89a0918aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	date := debug.BuildSetting{Key: "vcs.time", Value: "2026-12-28T20:21:00Z"}
	for want, settings := range map[string][]debug.BuildSetting{
		"rest v1.2.3":                                 {{Key: "GOOS", Value: "linux"}},
		"rest v1.2.3 (89a0918, 2026-12-28)":           {commit, date, {Key: "vcs.modified", Value: "false"}},
		"rest v1.2.3 (89a0918, 2026-12-28, modified)": {commit, date, {Key: "vcs.modified", Value: "true"}},
	} {
		if got := versionString("v1.2.3", settings); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// It doesn't need a file, or wait for one on stdin.
func TestVersionFlag(t *testing.T) {
	cmd := exec.Command(os.Args[0], "--version")
	cmd.Env = append(os.Environ(), asRest+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), "rest "+string(a.Version)) || strings.Count(string(out), "\n") != 1 {
		t.Errorf("got %q, %v", out, err)
	}
}
