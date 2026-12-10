package atrestfs

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// RemovePartial removes the file at rel, and its index entry, only when it is
// an UNFINISHED container of this scope: its header opens under the scope key
// and at least one unit was never sealed (an abandoned download). Everything
// else stays and reports removed=false: a fully sealed container (a finished
// file — library, upload, migration — at the same name), a legacy plaintext
// file, a file that does not open under this scope, a directory or a link.
func (n *Namespace) RemovePartial(rel string) (bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retired {
		return false, ErrRetired
	}
	disk, err := n.resolveTargetLocked(rel)
	if err != nil {
		return false, err
	}
	partial, err := unfinishedContainer(disk, n.scopeKey)
	if err != nil || !partial {
		return false, err
	}
	if err := os.Remove(disk); err != nil {
		return false, err
	}
	return true, n.dropIndexEntryLocked(filepath.Dir(disk), filepath.Base(disk))
}

// RemoveEmptyDir removes the directory at rel, and its index entry, only when
// it holds nothing but its own marker and index.
func (n *Namespace) RemoveEmptyDir(rel string) (bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retired {
		return false, ErrRetired
	}
	disk, err := n.resolveTargetLocked(rel)
	if err != nil {
		return false, err
	}
	entries, err := os.ReadDir(disk)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.Name() != atrest.MarkerName && e.Name() != atrest.IndexName {
			return false, nil
		}
	}
	if err := os.RemoveAll(disk); err != nil {
		return false, err
	}
	return true, n.dropIndexEntryLocked(filepath.Dir(disk), filepath.Base(disk))
}

// resolveTargetLocked resolves a non-root rel for a removal.
func (n *Namespace) resolveTargetLocked(rel string) (string, error) {
	clean, err := cleanRel(rel)
	if err != nil {
		return "", err
	}
	if clean == "" {
		return "", fmt.Errorf("%w: refusing to remove the mount root", fs.ErrInvalid)
	}
	return n.resolveLocked(clean)
}

// unfinishedContainer reports whether path is a regular file holding a
// container of this scope with at least one unsealed unit. Anything it cannot
// prove (short or foreign header) reads as "not ours to remove".
func unfinishedContainer(path string, scopeKey []byte) (bool, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return false, err
	}
	f, err := os.Open(path) // #nosec G304 -- resolved by the namespace, symlinks refused
	if err != nil {
		return false, err
	}
	defer f.Close()
	raw := make([]byte, atrest.HeaderSize)
	if _, err := f.ReadAt(raw, 0); err != nil {
		return false, nil
	}
	hdr, err := atrest.ParseHeader(raw)
	if err != nil {
		return false, nil
	}
	if _, err := atrest.UnwrapFileKey(raw, scopeKey); err != nil {
		return false, nil
	}
	sealed, err := atrest.UnitsWritten(f, hdr)
	return err == nil && !sealed, err
}
