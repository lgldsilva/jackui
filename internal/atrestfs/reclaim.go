package atrestfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// Leftover names this package (and its StageFile callers) can leave behind
// after a crash. Both shapes are exact, so no user file and no committed
// container ever matches:
//
//   - stagingName: StageFile's "<22-char digest>.migrating-<16 hex>", the
//     container of a seal, migration or encrypted write that never committed.
//   - tempName: writeAtomic's "<tempPrefix><digits>" (os.CreateTemp), a
//     marker/index write that never renamed.
var (
	stagingName = regexp.MustCompile(`^[A-Za-z0-9_-]{22}\.migrating-[0-9a-f]{16}$`)
	tempName    = regexp.MustCompile(`^` + regexp.QuoteMeta(tempPrefix) + `[0-9]+$`)
)

// IsStaging reports whether name is a StageFile container that has not been
// committed (yet): an interrupted write, or one still in progress.
func IsStaging(name string) bool { return stagingName.MatchString(name) }

// IsLeftover reports whether name is one of this package's crash leftovers.
func IsLeftover(name string) bool {
	return stagingName.MatchString(name) || tempName.MatchString(name)
}

// ReclaimLeftovers deletes the crash leftovers under an encrypted mount root
// and returns how many it removed. It needs no key: only exact leftover names
// (IsLeftover) that are regular files are removed, directories are never
// removed, and symlinks are neither followed (WalkDir does not descend them)
// nor removed. A root without the namespace marker is not an encrypted mount
// yet and is left alone.
//
// Callers must run it only while no writer of this mount exists (at boot,
// before the downloads worker, the migration runner and the HTTP routes): a
// leftover is indistinguishable from an in-flight write by name, and an age
// threshold would leave a crash-then-restart's fresh leftovers behind for a
// whole uptime. Even an overlapping process losing its staging file only fails
// its commit (the rename) and retries; its plaintext source is still intact.
func ReclaimLeftovers(root string) (int, error) {
	root, ok, err := markedRoot(root)
	if !ok || err != nil {
		return 0, err
	}
	var r reclaimer
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		return r.visit(root, path, d, err)
	})
	return r.removed, errors.Join(append(r.errs, walkErr)...)
}

// markedRoot resolves the configured root (it may itself be a link: a bind or
// a moved volume; nothing below it is followed) and reports whether it holds
// the namespace marker. A missing root or marker is not an error.
func markedRoot(root string) (string, bool, error) {
	resolved, err := filepath.EvalSymlinks(root)
	if err == nil {
		_, err = os.Lstat(filepath.Join(resolved, atrest.MarkerName))
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return resolved, err == nil, err
}

// reclaimer accumulates one walk's removals and errors.
type reclaimer struct {
	removed int
	errs    []error
}

// visit removes path when it is a leftover regular file. An unreadable
// subtree is reported and skipped, so one bad directory never stops the rest.
func (r *reclaimer) visit(root, path string, d fs.DirEntry, err error) error {
	if err != nil {
		r.errs = append(r.errs, err)
		if d != nil && d.IsDir() && path != root {
			return fs.SkipDir
		}
		return nil
	}
	if !d.Type().IsRegular() || !IsLeftover(d.Name()) {
		return nil
	}
	if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
		r.errs = append(r.errs, rerr)
		return nil
	}
	r.removed++
	return nil
}
