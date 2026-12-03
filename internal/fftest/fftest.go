// Package fftest gates tests that shell out to ffmpeg/ffprobe.
//
// Locally a missing binary skips the test, so contributors without ffmpeg keep a
// green suite. When JACKUI_REQUIRE_FFMPEG=1 the same condition fails the test
// instead: the CI image (Dockerfile.ci) ships ffmpeg and sets the variable, so a
// broken install or fixture cannot turn the ffmpeg suite into silent skips.
//
// The trigger is deliberately not CI=true: the nightly mutation workflow runs
// under CI=true on a bare runner without ffmpeg and relies on the skip.
package fftest

import (
	"os"
	"os/exec"
	"testing"
)

// EnvRequire is the test-only switch that turns skips into failures.
const EnvRequire = "JACKUI_REQUIRE_FFMPEG"

// tb is the subset of testing.TB the helpers need (a seam for unit tests).
type tb interface {
	Helper()
	Skipf(format string, args ...any)
	Fatalf(format string, args ...any)
}

// Required reports whether the environment demands ffmpeg-backed tests to run.
func Required() bool { return os.Getenv(EnvRequire) == "1" }

// Require checks that every named binary is on PATH (ffmpeg when none is
// named) and returns the resolved path of the first one. A missing binary skips
// the test, or fails it when JACKUI_REQUIRE_FFMPEG=1.
func Require(t testing.TB, bins ...string) string {
	t.Helper()
	return require(t, bins...)
}

// Skipf skips the test for an ffmpeg-related reason other than a missing binary
// (e.g. fixture generation failed), or fails it when JACKUI_REQUIRE_FFMPEG=1.
func Skipf(t testing.TB, format string, args ...any) {
	t.Helper()
	skipf(t, format, args...)
}

func require(t tb, bins ...string) string {
	t.Helper()
	if len(bins) == 0 {
		bins = []string{"ffmpeg"}
	}
	first := ""
	for i, b := range bins {
		p, err := exec.LookPath(b)
		if err != nil {
			skipf(t, "%s not on PATH: %v", b, err)
			return ""
		}
		if i == 0 {
			first = p
		}
	}
	return first
}

func skipf(t tb, format string, args ...any) {
	t.Helper()
	if Required() {
		t.Fatalf(EnvRequire+"=1 but: "+format, args...)
		return
	}
	t.Skipf(format, args...)
}
