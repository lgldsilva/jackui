package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// envLiteralRe matches a complete JACKUI_* string literal in Go source. The
// closing quote is required so error messages such as
// "JACKUI_SHARED_DIR not configured" are not mistaken for an env var name.
// Names declared as constants (const envX = "JACKUI_X") are string literals
// too, so they are caught the same way.
var envLiteralRe = regexp.MustCompile(`"(JACKUI_[A-Z0-9_]+)"`)

// envExampleEntryRe matches a documented assignment in .env.example, active or
// commented out: "JACKUI_X=..." or "# JACKUI_X=...". A name that only appears
// in prose does not count as documented.
var envExampleEntryRe = regexp.MustCompile(`(?m)^[ \t]*(?:#[ \t]*)?(JACKUI_[A-Z0-9_]+)=`)

// envInventoryAllowPrefixes lists names that are intentionally absent from
// .env.example (test-only knobs). JACKUI_REQUIRE_FFMPEG lives in non-test code
// (internal/fftest is a test-helper package) and is set only by Dockerfile.ci
// to turn missing-ffmpeg skips into failures; operators never set it.
var envInventoryAllowPrefixes = []string{"JACKUI_TEST_", "JACKUI_REQUIRE_FFMPEG"}

// TestEnvExampleDocumentsEveryJackuiVar is a ratchet (ARQ-5): every JACKUI_*
// env var referenced by non-test Go code under cmd/ and internal/ must have an
// entry (commented or not) in .env.example, so operators can discover it.
func TestEnvExampleDocumentsEveryJackuiVar(t *testing.T) {
	root := filepath.Join("..", "..")
	used := collectJackuiEnvLiterals(t, root)
	if len(used) == 0 {
		t.Fatal("no JACKUI_* literals found under cmd/ and internal/ — scanner broken?")
	}

	example, err := os.ReadFile(filepath.Join(root, ".env.example"))
	if err != nil {
		t.Fatalf("read .env.example at the repo root (%v) — if this runs in a CI image, "+
			"make sure the image copies .env.example (see Dockerfile.ci)", err)
	}
	documented := map[string]bool{}
	for _, m := range envExampleEntryRe.FindAllStringSubmatch(string(example), -1) {
		documented[m[1]] = true
	}

	var missing []string
	for name, where := range used {
		if documented[name] || envInventoryAllowed(name) {
			continue
		}
		missing = append(missing, name+" (e.g. "+where+")")
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("%d JACKUI_* env var(s) used in code but not documented in .env.example "+
			"(add a commented `# NAME=default` line with a one-line description):\n  %s",
			len(missing), strings.Join(missing, "\n  "))
	}
}

func envInventoryAllowed(name string) bool {
	for _, p := range envInventoryAllowPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// collectJackuiEnvLiterals maps each JACKUI_* literal found in non-test .go
// files under root/cmd and root/internal to the first file (slash path,
// relative to root) that uses it. Walk order is lexical, so the result is
// deterministic.
func collectJackuiEnvLiterals(t *testing.T, root string) map[string]string {
	t.Helper()
	used := map[string]string{}
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			for _, m := range envLiteralRe.FindAllStringSubmatch(string(src), -1) {
				if _, seen := used[m[1]]; !seen {
					used[m[1]] = filepath.ToSlash(rel)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	return used
}
