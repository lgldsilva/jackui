package fftest

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

type fakeTB struct {
	skipped, fataled bool
}

func (f *fakeTB) Helper()               {}
func (f *fakeTB) Skipf(string, ...any)  { f.skipped = true }
func (f *fakeTB) Fatalf(string, ...any) { f.fataled = true }

// emptyPath points PATH at an empty directory so no ffmpeg/ffprobe resolves.
func emptyPath(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

// fakeBinPath puts executable stand-ins for the named binaries on PATH.
func fakeBinPath(t *testing.T, names ...string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake executables use a POSIX shebang")
	}
	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("write fake %s: %v", n, err)
		}
	}
	t.Setenv("PATH", dir)
	return dir
}

func TestRequire_MissingBinary(t *testing.T) {
	cases := []struct {
		name        string
		env         string
		skip, fatal bool
	}{
		{"local skips", "", true, false},
		{"other value skips", "0", true, false},
		{"required fails", "1", false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			emptyPath(t)
			t.Setenv(EnvRequire, c.env)
			f := &fakeTB{}
			if got := require(f, "ffmpeg"); got != "" {
				t.Errorf("path = %q, want empty", got)
			}
			if f.skipped != c.skip || f.fataled != c.fatal {
				t.Errorf("skipped=%v fataled=%v, want skip=%v fatal=%v", f.skipped, f.fataled, c.skip, c.fatal)
			}
		})
	}
}

func TestRequire_DefaultsToFFmpeg(t *testing.T) {
	dir := fakeBinPath(t, "ffprobe") // ffprobe present, ffmpeg missing
	t.Setenv(EnvRequire, "1")
	f := &fakeTB{}
	require(f)
	if !f.fataled {
		t.Fatalf("no-arg require must check ffmpeg (PATH=%s)", dir)
	}
}

func TestRequire_ChecksEveryBinary(t *testing.T) {
	fakeBinPath(t, "ffmpeg") // ffprobe missing
	t.Setenv(EnvRequire, "1")
	f := &fakeTB{}
	require(f, "ffmpeg", "ffprobe")
	if !f.fataled {
		t.Fatal("missing ffprobe must fail when required")
	}
}

func TestRequire_PresentReturnsFirstPath(t *testing.T) {
	dir := fakeBinPath(t, "ffmpeg", "ffprobe")
	t.Setenv(EnvRequire, "1")
	f := &fakeTB{}
	got := require(f, "ffmpeg", "ffprobe")
	if f.skipped || f.fataled {
		t.Fatalf("skipped=%v fataled=%v, want neither", f.skipped, f.fataled)
	}
	if want := filepath.Join(dir, "ffmpeg"); got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
}

func TestSkipf(t *testing.T) {
	for _, c := range []struct {
		env         string
		skip, fatal bool
	}{{"", true, false}, {"1", false, true}} {
		t.Setenv(EnvRequire, c.env)
		f := &fakeTB{}
		skipf(f, "fixture %s failed", "x")
		if f.skipped != c.skip || f.fataled != c.fatal {
			t.Errorf("env=%q: skipped=%v fataled=%v", c.env, f.skipped, f.fataled)
		}
	}
}

func TestRequired(t *testing.T) {
	t.Setenv(EnvRequire, "1")
	if !Required() {
		t.Error("Required() = false with env=1")
	}
	t.Setenv(EnvRequire, "")
	if Required() {
		t.Error("Required() = true with env unset")
	}
}

// The exported wrappers delegate to the seams above; exercise them with a real
// *testing.T on the non-failing paths (present binary, local skip).
func TestRequire_ExportedPresent(t *testing.T) {
	dir := fakeBinPath(t, "ffmpeg")
	t.Setenv(EnvRequire, "1")
	if got, want := Require(t), filepath.Join(dir, "ffmpeg"); got != want {
		t.Errorf("Require = %q, want %q", got, want)
	}
}

func TestSkipf_ExportedSkipsLocally(t *testing.T) {
	t.Setenv(EnvRequire, "")
	ran := false
	t.Run("inner", func(t *testing.T) {
		Skipf(t, "fixture %s unavailable", "x")
		ran = true
	})
	if ran {
		t.Error("Skipf did not stop the subtest")
	}
}
