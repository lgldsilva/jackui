package main

import (
	"os"
	dockerpath "path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The CI image copies only selected paths (Dockerfile.ci is deliberately
// selective), but Go tests read files outside cmd/ and internal/ by relative
// path (docs/api/openapi.yaml, docker-compose.yml, .env.example,
// .github/workflows). A missing COPY used to surface only as a red CI run
// deep inside an unrelated package (#319 hit this with docker-compose.yml).
// This ratchet scans the test sources for the repo-relative paths they read
// and requires every one of them to be covered by a Dockerfile.ci COPY, so
// the fix lands in the same PR as the test that needs it.
func TestDockerfileCICopiesEveryTestReadFile(t *testing.T) {
	root := filepath.Join("..", "..")
	copied := dockerfileCISources(t, filepath.Join(root, "Dockerfile.ci"))
	candidates := testReadRepoPaths(t, root)

	// Stat filters out traversal fixtures but also paths absent from the
	// built image. Pin every known external input here so a missing COPY
	// or .dockerignore exclusion cannot silently shrink that set. Check
	// new readers from the source checkout and extend this list too.
	for _, known := range []string{"Dockerfile.ci", "docs/api/openapi.yaml", "docker-compose.yml", ".env.example", ".github/workflows"} {
		if _, ok := candidates[known]; !ok {
			t.Fatalf("scanner found no candidate %q — the test-read path scan is broken", known)
		}
	}

	var uncovered []string
	for rel, origin := range candidates {
		if !copyCovered(copied, rel) {
			uncovered = append(uncovered, rel+" (read by "+origin+")")
		}
	}
	sort.Strings(uncovered)
	if len(uncovered) > 0 {
		t.Fatalf("Dockerfile.ci does not COPY %d file(s) the tests read; add a selective COPY for each:\n  %s",
			len(uncovered), strings.Join(uncovered, "\n  "))
	}
	t.Logf("test-read paths outside cmd/internal covered by Dockerfile.ci COPY: %d", len(candidates))
}

// Only the final stage's workspace is visible to tests. This recognizes
// the project's single-line shell form, not arbitrary Dockerfile syntax.
func dockerfileCISources(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var sources []string
	inWorkspace := false
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch strings.ToUpper(fields[0]) {
		case "FROM":
			sources = nil
			inWorkspace = false
		case "WORKDIR":
			inWorkspace = dockerpath.Clean(fields[1]) == "/workspace"
		case "COPY":
			if inWorkspace {
				sources = dropOverwrittenCopies(sources, fields[1:])
				sources = append(sources, workspaceCopies(filepath.Dir(path), fields[1:])...)
			}
		}
	}
	if len(sources) == 0 {
		t.Fatalf("no workspace COPY sources parsed from %s", path)
	}
	return sources
}

func workspaceTarget(dest string) string {
	if dockerpath.IsAbs(dest) {
		return dockerpath.Clean(dest)
	}
	return dockerpath.Join("/workspace", dest)
}

// A later COPY can replace an input even when its source (for example
// another stage) cannot itself establish coverage. Invalidate explicit
// destinations, including files under a previously copied directory.
func dropOverwrittenCopies(sources, args []string) []string {
	dest := args[len(args)-1]
	target := workspaceTarget(dest)
	return slices.DeleteFunc(sources, func(src string) bool {
		prev := dockerpath.Join("/workspace", src)
		if target == prev || strings.HasPrefix(target, prev+"/") {
			return true
		}
		if strings.HasSuffix(dest, "/") {
			for _, arg := range args[:len(args)-1] {
				if !strings.HasPrefix(arg, "--") && dockerpath.Join(target, dockerpath.Base(arg)) == prev {
					return true
				}
			}
		}
		return false
	})
}

// Flags that change provenance (--from) or omit files (--exclude) cannot
// establish that a checkout path was copied in full. Neither can a glob.
func workspaceCopies(root string, args []string) []string {
	for len(args) > 0 && strings.HasPrefix(args[0], "--") {
		if !strings.HasPrefix(args[0], "--chown=") && !strings.HasPrefix(args[0], "--chmod=") {
			return nil
		}
		args = args[1:]
	}
	if len(args) < 2 {
		return nil
	}
	dest := args[len(args)-1]
	if len(args) > 2 && !strings.HasSuffix(dest, "/") {
		return nil
	}
	var copied []string
	for _, src := range args[:len(args)-1] {
		if copiesInPlace(root, src, dest) {
			copied = append(copied, dockerpath.Clean(src))
		}
	}
	return copied
}

func copiesInPlace(root, src, dest string) bool {
	if !filepath.IsLocal(src) || strings.ContainsAny(src, "*?[") {
		return false
	}
	info, err := os.Lstat(filepath.Join(root, src))
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	target := workspaceTarget(dest)
	// COPY of a directory transfers its contents. Only a file copied
	// to a trailing slash gets its basename appended.
	if !info.IsDir() && strings.HasSuffix(dest, "/") {
		target = dockerpath.Join(target, dockerpath.Base(src))
	}
	return target == dockerpath.Join("/workspace", src)
}

var (
	// dotDotLiteralRe matches a quoted relative path starting with ../
	dotDotLiteralRe = regexp.MustCompile(`"((?:\.\./)+[^"]*)"`)
	// joinCallRe matches a filepath.Join(...) call with no nested parens.
	joinCallRe = regexp.MustCompile(`filepath\.Join\(([^()]*)\)`)
	quotedRe   = regexp.MustCompile(`"([^"]*)"`)
)

// testReadRepoPaths scans *_test.go under cmd/ and internal/ for the
// repo-root-relative paths they read outside those trees: "../x" literals
// and filepath.Join("..", ..., "x") calls (including through a root variable
// bound to such a Join). A candidate must exist on disk, which filters out
// the many traversal-shaped test strings ("../escape") that are inputs to
// the code under test, not file reads.
func testReadRepoPaths(t *testing.T, root string) map[string]string {
	t.Helper()
	candidates := map[string]string{}
	add := func(abs, origin string) {
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			return
		}
		rel = filepath.ToSlash(rel)
		if rel == "." || strings.HasPrefix(rel, "../") || rel == ".." {
			return
		}
		if strings.HasPrefix(rel, "cmd/") || strings.HasPrefix(rel, "internal/") {
			return // COPY cmd ./cmd and COPY internal ./internal cover these wholesale
		}
		// Dockerfile.ci is a candidate on purpose: this test reads it and must
		// run inside the CI image too, so its own COPY is part of the ratchet.
		if _, err := os.Stat(abs); err != nil {
			return
		}
		if _, seen := candidates[rel]; !seen {
			candidates[rel] = filepath.ToSlash(origin)
		}
	}

	for _, tree := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, tree), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, "_test.go") {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			src := string(raw)
			dir := filepath.Dir(path)
			origin, _ := filepath.Rel(root, path)

			for _, m := range dotDotLiteralRe.FindAllStringSubmatch(src, -1) {
				add(filepath.Join(dir, filepath.FromSlash(m[1])), origin)
			}
			ups := rootVarUps(src)
			for _, m := range joinCallRe.FindAllStringSubmatch(src, -1) {
				// Walk the arguments in order: skip the leading ".." literals
				// (or a root variable bound to them), then collect the
				// consecutive quoted suffix the Join resolves to. A trailing
				// variable argument (a Glob pattern) ends the suffix.
				upsN := 0
				var suffix []string
				for _, arg := range strings.Split(m[1], ",") {
					arg = strings.TrimSpace(arg)
					q := quotedRe.FindStringSubmatch(arg)
					if upsN == 0 {
						switch {
						case q != nil && q[1] == "..":
							upsN++
						case arg == "root" && ups > 0:
							upsN = ups
						default:
							break // not a ".."-rooted Join: nothing to collect
						}
						continue
					}
					if q == nil {
						break // trailing variable argument: keep the suffix so far
					}
					if len(suffix) == 0 && q[1] == ".." {
						upsN++
						continue
					}
					suffix = append(suffix, q[1])
				}
				if upsN == 0 || len(suffix) == 0 {
					continue
				}
				parts := []string{dir}
				for i := 0; i < upsN; i++ {
					parts = append(parts, "..")
				}
				parts = append(parts, suffix...)
				add(filepath.Join(parts...), origin)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", tree, err)
		}
	}
	return candidates
}

// rootVarUps counts the ".." elements of a `root := filepath.Join("..", ...)`
// binding in one test file (0 when the file has none).
func rootVarUps(src string) int {
	m := regexp.MustCompile(`root\s*:?=\s*filepath\.Join\(([^()]*)\)`).FindStringSubmatch(src)
	if m == nil {
		return 0
	}
	return strings.Count(m[1], `".."`)
}

func copyCovered(sources []string, rel string) bool {
	for _, src := range sources {
		if rel == src || strings.HasPrefix(rel, src+"/") {
			return true
		}
	}
	return false
}
