// Package atrestfs maps plaintext paths to on-disk names inside an encrypted
// mount. The mount's tree stays ordinary directories, but every name written by
// JackUI is a keyed digest and every directory carries a sealed marker (its
// stable identity) plus a sealed index (digest → plaintext name for listings).
//
// Properties this package provides:
//
//   - The same name under different parents yields a different digest, and the
//     digest reveals nothing without the mount key.
//   - Moving or renaming a directory rewrites only the moved directory's own
//     name: descendants derive from its identity, which travels with it.
//   - Legacy plaintext entries remain resolvable and listed until migrated; new
//     entries are always digests.
//   - A missing marker/index is refused rather than guessed.
//
// Path safety stays in the caller (Browser.ResolvePath): this package maps an
// already-validated relative path, and ValidateName rejects structural names.
package atrestfs

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// Entry is one directory entry as the UI sees it.
type Entry struct {
	Name      string
	DiskName  string
	IsDir     bool
	Encrypted bool // false for a legacy plaintext entry
}

// Namespace is one encrypted mount root. It is safe for concurrent use within a
// process; the on-disk index update is serialized by mu.
type Namespace struct {
	root     string
	scopeKey []byte
	nameKey  []byte

	mu sync.Mutex
	// retired is set (under mu) by Retire: every later operation fails with
	// ErrRetired, so a holder of a stale namespace never writes the tree.
	retired bool
}

// ErrRetired is returned by every operation of a retired namespace.
var ErrRetired = errors.New("atrestfs: namespace retired (the mount's key is being rotated)")

// Retire makes the namespace refuse every later operation. It takes the same
// lock as the operations, so when it returns no index or name change made
// through this namespace is in flight or can start: a scope-key rotation can
// walk the tree without racing a long upload, sink or migration that opened
// the namespace before the mount was fenced.
func (n *Namespace) Retire() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.retired = true
}

// Open roots a namespace at an existing or new mount directory. The root marker
// is created on first use, named after the directory (the name is sealed, never
// stored on disk).
func Open(root string, scopeKey []byte) (*Namespace, error) {
	if len(scopeKey) != atrest.KeySize {
		return nil, fmt.Errorf("%w: scope key must be %d bytes", atrest.ErrKey, atrest.KeySize)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	nameKey, err := atrest.NameKey(scopeKey)
	if err != nil {
		return nil, err
	}
	ns := &Namespace{root: abs, scopeKey: scopeKey, nameKey: nameKey}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("atrestfs: root: %w", err)
	}
	ns.mu.Lock()
	defer ns.mu.Unlock()
	if _, err := os.Lstat(filepath.Join(abs, atrest.MarkerName)); errors.Is(err, fs.ErrNotExist) {
		if err := ns.createDirLocked(abs, filepath.Base(abs)); err != nil {
			return nil, err
		}
	}
	return ns, nil
}

// OpenExisting opens an existing namespace without creating anything: recovery
// tools must never write marker/index files into the evidence.
func OpenExisting(root string, scopeKey []byte) (*Namespace, error) {
	if len(scopeKey) != atrest.KeySize {
		return nil, fmt.Errorf("%w: scope key must be %d bytes", atrest.ErrKey, atrest.KeySize)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	nameKey, err := atrest.NameKey(scopeKey)
	if err != nil {
		return nil, err
	}
	ns := &Namespace{root: abs, scopeKey: scopeKey, nameKey: nameKey}
	ns.mu.Lock()
	defer ns.mu.Unlock()
	// A recovery open must never accept (or create) unmarked plaintext.
	if _, err := os.Lstat(filepath.Join(abs, atrest.MarkerName)); err != nil {
		return nil, fmt.Errorf("atrestfs: not an encrypted mount: %w", err)
	}
	if _, _, err := ns.readMetaLocked(abs); err != nil {
		return nil, err
	}
	return ns, nil
}

// Root is the absolute mount root.
func (n *Namespace) Root() string { return n.root }

// Resolve maps an existing plaintext relative path to its on-disk absolute
// path. A component that only exists as a legacy plaintext name resolves to
// that name.
func (n *Namespace) Resolve(rel string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retired {
		return "", ErrRetired
	}
	return n.resolveLocked(rel)
}

// EnsureFile maps rel for writing, creating missing directories and index
// entries, and returns the on-disk path. The file itself is not created.
func (n *Namespace) EnsureFile(rel string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retired {
		return "", ErrRetired
	}
	final, parent, digest, name, err := n.planFileLocked(rel)
	if err != nil {
		return "", err
	}
	if err := n.addIndexEntryLocked(parent, digest, name); err != nil {
		return "", err
	}
	return final, nil
}

// StageFile maps rel like EnsureFile but does NOT publish the index entry yet.
// The caller writes ciphertext to tmp, verifies it and calls commit, which
// renames it to final and only then makes the name resolvable. A crash before
// commit leaves the plaintext source authoritative and the tmp file reclaimed
// by the next run, so a half-written container is never listed.
func (n *Namespace) StageFile(rel string) (tmp, final string, commit func() error, abort func(), err error) {
	return n.stage(rel, false)
}

// StageMigration is StageFile for converting the legacy plaintext file at rel
// in place: commit leaves that plaintext source alone, so the migration can
// remove it only if it did not change while it was being sealed (a write
// after the hash would otherwise be deleted with the source).
func (n *Namespace) StageMigration(rel string) (tmp, final string, commit func() error, abort func(), err error) {
	return n.stage(rel, true)
}

func (n *Namespace) stage(rel string, keepLegacy bool) (tmp, final string, commit func() error, abort func(), err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retired {
		return "", "", nil, nil, ErrRetired
	}
	clean, err := cleanRel(rel)
	if err != nil {
		return "", "", nil, nil, err
	}
	if clean == "" {
		return "", "", nil, nil, fmt.Errorf("%w: refusing to stage the mount root", fs.ErrInvalid)
	}
	final, parent, digest, name, err := n.planFileLocked(clean)
	if err != nil {
		return "", "", nil, nil, err
	}
	suffix, err := randomSuffix()
	if err != nil {
		return "", "", nil, nil, err
	}
	tmp = final + ".migrating-" + suffix
	staged := stagedFile{tmp: tmp, final: final, parent: parent, digest: digest, name: name, keepLegacy: keepLegacy}
	commit = func() error { return n.commitStaged(staged) }
	abort = func() { _ = os.Remove(tmp) }
	return tmp, final, commit, abort, nil
}

// stagedFile is one StageFile result awaiting commit.
type stagedFile struct {
	tmp, final, parent, digest, name string
	keepLegacy                       bool
}

// commitStaged publishes a staged container: rename first so playback never
// sees an index entry without its bytes (between the two steps Resolve still
// falls back to the legacy plaintext source; a crash there leaves an unindexed
// container beside the plaintext, which the next migration run overwrites and
// indexes).
func (n *Namespace) commitStaged(f stagedFile) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retired {
		return ErrRetired // the caller's abort drops tmp; nothing was published
	}
	if err := os.Rename(f.tmp, f.final); err != nil {
		return err
	}
	fault("commit.renamed")
	if err := n.addIndexEntryLocked(f.parent, f.digest, f.name); err != nil {
		return err
	}
	// Overwriting a legacy plaintext file (text editor) must not leave a
	// second, unresolved name beside the container.
	if legacy := filepath.Join(f.parent, f.name); legacy != f.final && !f.keepLegacy {
		_ = os.Remove(legacy)
	}
	return nil
}

// EnsureDir maps rel for a directory, creating it (marker + index) when
// missing.
func (n *Namespace) EnsureDir(rel string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retired {
		return "", ErrRetired
	}
	return n.ensureLocked(rel, true)
}

// diskEntries lists dir's on-disk names, without namespace metadata and
// in-flight temporaries.
func diskEntries(dir string) (map[string]Entry, error) {
	disk, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	byDisk := make(map[string]Entry, len(disk))
	for _, d := range disk {
		if d.Name() == atrest.MarkerName || d.Name() == atrest.IndexName ||
			strings.HasPrefix(d.Name(), tempPrefix) || strings.Contains(d.Name(), ".migrating-") {
			continue
		}
		byDisk[d.Name()] = Entry{Name: d.Name(), DiskName: d.Name(), IsDir: d.IsDir()}
	}
	return byDisk, nil
}

// List returns the entries of an existing directory, merging sealed index
// entries with legacy plaintext names.
func (n *Namespace) List(rel string) ([]Entry, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retired {
		return nil, ErrRetired
	}
	dir, err := n.resolveLocked(rel)
	if err != nil {
		return nil, err
	}
	_, idx, err := n.readMetaLocked(dir)
	if err != nil {
		return nil, err
	}
	byDisk, err := diskEntries(dir)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for digest, name := range idx {
		e, ok := byDisk[digest]
		if !ok {
			continue // index entry for a vanished disk name
		}
		e.Name, e.Encrypted = name, true
		out = append(out, e)
		delete(byDisk, digest)
	}
	for _, e := range byDisk { // legacy plaintext entries
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Remove deletes rel (file or directory subtree) and its index entry. The
// namespace root cannot be removed.
func (n *Namespace) Remove(rel string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retired {
		return ErrRetired
	}
	clean, err := cleanRel(rel)
	if err != nil {
		return err
	}
	if clean == "" {
		return fmt.Errorf("%w: refusing to remove the mount root", fs.ErrInvalid)
	}
	disk, err := n.resolveLocked(clean)
	if err != nil {
		return err
	}
	parent := filepath.Dir(disk)
	base := filepath.Base(disk)
	_, idx, err := n.readMetaLocked(parent)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(disk); err != nil {
		return err
	}
	if _, encrypted := idx[base]; encrypted {
		delete(idx, base)
		if err := n.writeIndexLocked(parent, idx); err != nil {
			return err
		}
	}
	return nil
}

// Rename moves rel to dst inside the same namespace. Directory children keep
// their names: only the moved entry's own digest changes.
func (n *Namespace) Rename(rel, dst string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.retired {
		return ErrRetired
	}
	cleanFrom, err := cleanRel(rel)
	if err != nil {
		return err
	}
	if cleanFrom == "" {
		return fmt.Errorf("%w: refusing to rename the mount root", fs.ErrInvalid)
	}
	from, err := n.resolveLocked(cleanFrom)
	if err != nil {
		return err
	}
	if err := n.requireProtectedLocked(from); err != nil {
		return err
	}
	to, toParent, toDigest, toName, err := n.planFileLocked(dst)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%w: %s", fs.ErrExist, dst)
	}
	// A legacy plaintext entry of the same name would be shadowed by the new
	// digest (and deleted by the next StageFile commit there).
	if _, err := n.childDiskNameLocked(toParent, toName, true); err == nil {
		return fmt.Errorf("%w: %s", fs.ErrExist, dst)
	}
	if err := os.Rename(from, to); err != nil {
		return err
	}
	fromParent := filepath.Dir(from)
	if err := n.dropIndexEntryLocked(fromParent, filepath.Base(from)); err != nil {
		return err
	}
	return n.addIndexEntryLocked(toParent, toDigest, toName)
}

// ErrLegacyEntry refuses a rename of an entry that still has its plaintext
// name on disk (not migrated yet, or an adopted legacy directory). Giving it a
// digest name would hide it from the migration, which walks disk names; the
// caller must copy it through the sealing path instead.
var ErrLegacyEntry = errors.New("atrestfs: legacy plaintext entry cannot be renamed in place")

// requireProtectedLocked accepts only an entry whose on-disk name is a sealed
// digest recorded in its parent's index.
func (n *Namespace) requireProtectedLocked(disk string) error {
	base := filepath.Base(disk)
	_, idx, err := n.readMetaLocked(filepath.Dir(disk))
	if err != nil {
		return err
	}
	if name, ok := idx[base]; !ok || name == base {
		return fmt.Errorf("%w: %s", ErrLegacyEntry, base)
	}
	return nil
}

// resolveLocked walks rel component by component under the lock.
func (n *Namespace) resolveLocked(rel string) (string, error) {
	clean, err := cleanRel(rel)
	if err != nil {
		return "", err
	}
	if clean == "" {
		// Resolving the root still authenticates its marker: a tampered or
		// missing root metadata must never pass as a valid namespace.
		if _, _, err := n.readMetaLocked(n.root); err != nil {
			return "", err
		}
		if _, err := os.Lstat(filepath.Join(n.root, atrest.MarkerName)); err != nil {
			return "", fmt.Errorf("atrestfs: root marker missing: %w", err)
		}
		return n.root, nil
	}
	cur := n.root
	for _, part := range splitRel(clean) {
		next, err := n.childDiskNameLocked(cur, part, true)
		if err != nil {
			return "", err
		}
		cur = filepath.Join(cur, next)
	}
	if _, err := os.Lstat(cur); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: %s", fs.ErrNotExist, rel)
		}
		return "", err
	}
	return ensureUnder(n.root, cur)
}

// planFileLocked ensures the parent directories and returns the protected file
// path WITHOUT publishing its index entry. EnsureFile publishes; StageFile waits
// for commit, so a staged (or aborted) write never steals the plaintext name.
func (n *Namespace) planFileLocked(rel string) (final, parent, digest, name string, err error) {
	clean, err := cleanRel(rel)
	if err != nil {
		return "", "", "", "", err
	}
	if clean == "" {
		return "", "", "", "", fmt.Errorf("%w: not a file", fs.ErrInvalid)
	}
	parts := splitRel(clean)
	parent = n.root
	for _, part := range parts[:len(parts)-1] {
		parent, err = n.ensureChildDirLocked(parent, part)
		if err != nil {
			return "", "", "", "", err
		}
	}
	if err := ensureNoSymlink(n.root, parent); err != nil {
		return "", "", "", "", err
	}
	dirID, _, err := n.readMetaLocked(parent)
	if err != nil {
		return "", "", "", "", err
	}
	name = parts[len(parts)-1]
	digest = atrest.DiskName(n.nameKey, dirID, name)
	return filepath.Join(parent, digest), parent, digest, name, nil
}

// ensureLocked creates missing components for a directory target.
func (n *Namespace) ensureLocked(rel string, _ bool) (string, error) {
	clean, err := cleanRel(rel)
	if err != nil {
		return "", err
	}
	cur := n.root
	for _, part := range splitRel(clean) {
		cur, err = n.ensureChildDirLocked(cur, part)
		if err != nil {
			return "", err
		}
	}
	return cur, nil
}

// ensureChildDirLocked returns the directory for one component, creating a
// protected one or adopting a legacy plaintext directory in place (marker and
// index written inside it), so no digest twin shadows the legacy name.
func (n *Namespace) ensureChildDirLocked(parent, name string) (string, error) {
	dirID, idx, err := n.readMetaLocked(parent)
	if err != nil {
		return "", err
	}
	digest := atrest.DiskName(n.nameKey, dirID, name)
	if recorded, ok := idx[digest]; ok {
		path := filepath.Join(parent, digest)
		if st, serr := os.Lstat(path); serr == nil && st.IsDir() {
			// The digest is keyed by name, so name is the only true entry. An
			// older adapter bug recorded digest→digest; heal it on the way.
			if recorded != name {
				if err := n.addIndexEntryLocked(parent, digest, name); err != nil {
					return "", err
				}
			}
			return ensureUnder(n.root, path)
		}
	}
	if st, serr := os.Lstat(filepath.Join(parent, name)); serr == nil {
		if !st.IsDir() {
			return "", fmt.Errorf("%w: %q is a file", fs.ErrExist, name)
		}
		return n.adoptLegacyDirLocked(parent, name)
	}
	return n.createProtectedDirLocked(parent, digest, name)
}

// adoptLegacyDirLocked protects an existing plaintext directory in place: the
// marker is written inside it when missing and the parent index records the
// plaintext name. Caller holds n.mu.
func (n *Namespace) adoptLegacyDirLocked(parent, name string) (string, error) {
	legacy := filepath.Join(parent, name)
	if err := ensureNoSymlink(n.root, legacy); err != nil {
		return "", err
	}
	if _, merr := os.Lstat(filepath.Join(legacy, atrest.MarkerName)); errors.Is(merr, fs.ErrNotExist) {
		if err := n.createDirLocked(legacy, name); err != nil {
			return "", err
		}
	}
	if err := n.addIndexEntryLocked(parent, name, name); err != nil {
		return "", err
	}
	return legacy, nil
}

// createProtectedDirLocked creates a new digest-named directory with its marker
// and index, then records it in the parent index. Caller holds n.mu.
func (n *Namespace) createProtectedDirLocked(parent, digest, name string) (string, error) {
	path := filepath.Join(parent, digest)
	if err := os.MkdirAll(path, 0o755); err != nil {
		return "", err
	}
	fault("dir.created")
	if err := ensureNoSymlink(n.root, path); err != nil {
		return "", err
	}
	if err := n.createDirLocked(path, name); err != nil {
		return "", err
	}
	if err := n.addIndexEntryLocked(parent, digest, name); err != nil {
		return "", err
	}
	return path, nil
}

// childDiskNameLocked returns the on-disk name for one component, preferring
// the sealed index and falling back to a legacy plaintext entry when mustExist.
func (n *Namespace) childDiskNameLocked(dir, name string, mustExist bool) (string, error) {
	dirID, idx, err := n.readMetaLocked(dir)
	if err != nil {
		return "", err
	}
	digest := atrest.DiskName(n.nameKey, dirID, name)
	if _, ok := idx[digest]; ok {
		return digest, nil
	}
	if _, ok := idx[name]; ok {
		return name, nil // adopted legacy directory/file name
	}
	if !mustExist {
		return digest, nil
	}
	// Legacy plaintext name: readable until the migration encrypts it.
	if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
		return name, nil
	}
	return "", fmt.Errorf("%w: %s", fs.ErrNotExist, name)
}

// createDirLocked writes the marker and an empty index for a directory.
func (n *Namespace) createDirLocked(dir, name string) error {
	dirID, err := atrest.NewDirID()
	if err != nil {
		return err
	}
	marker, err := atrest.SealMarker(n.scopeKey, dirID, name)
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(dir, atrest.MarkerName), marker); err != nil {
		return err
	}
	return n.writeIndexLocked(dir, map[string]string{})
}

// readMetaLocked reads and authenticates a directory's marker and index.
func (n *Namespace) readMetaLocked(dir string) ([16]byte, map[string]string, error) {
	rawMarker, err := os.ReadFile(filepath.Join(dir, atrest.MarkerName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// Legacy plaintext directory: readable and listable, with no keyed
			// identity yet. Writes adopt it in place (ensureChildDirLocked).
			if st, serr := os.Lstat(dir); serr == nil && st.IsDir() {
				return [16]byte{}, map[string]string{}, nil
			}
		}
		return [16]byte{}, nil, fmt.Errorf("atrestfs: marker for %q: %w", dir, err)
	}
	dirID, _, err := atrest.OpenMarker(n.scopeKey, rawMarker)
	if err != nil {
		return [16]byte{}, nil, err
	}
	rawIndex, err := os.ReadFile(filepath.Join(dir, atrest.IndexName))
	if errors.Is(err, fs.ErrNotExist) {
		return dirID, map[string]string{}, nil
	}
	if err != nil {
		return [16]byte{}, nil, err
	}
	idx, err := atrest.OpenIndex(n.scopeKey, rawIndex)
	return dirID, idx, err
}

// addIndexEntryLocked records digest → name in a directory index.
func (n *Namespace) addIndexEntryLocked(dir, digest, name string) error {
	_, idx, err := n.readMetaLocked(dir)
	if err != nil {
		return err
	}
	if idx[digest] == name {
		return nil
	}
	idx[digest] = name
	return n.writeIndexLocked(dir, idx)
}

// dropIndexEntryLocked removes digest from a directory index.
func (n *Namespace) dropIndexEntryLocked(dir, digest string) error {
	_, idx, err := n.readMetaLocked(dir)
	if err != nil {
		return err
	}
	if _, ok := idx[digest]; !ok {
		return nil
	}
	delete(idx, digest)
	return n.writeIndexLocked(dir, idx)
}

// writeIndexLocked seals and atomically replaces the directory index.
func (n *Namespace) writeIndexLocked(dir string, idx map[string]string) error {
	raw, err := atrest.SealIndex(n.scopeKey, idx)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, atrest.IndexName), raw)
}

// tempPrefix marks in-flight marker/index writes, filtered from listings.
const tempPrefix = ".jackui-atrest-"

// ensureNoSymlink rejects a target whose existing components under root include
// a symlink. The name layer is a declared path barrier, so this runs on every
// read/write entry point rather than trusting the caller's lexical check.
func ensureNoSymlink(root, target string) error {
	_, err := ensureUnder(root, target)
	return err
}

// ensureUnder walks root..target with Lstat, rejecting symlinks.
func ensureUnder(root, target string) (string, error) {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", err
	}
	cur := root
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		st, serr := os.Lstat(cur)
		if errors.Is(serr, fs.ErrNotExist) {
			return target, nil
		}
		if serr != nil {
			return "", serr
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: %q", fs.ErrInvalid, cur)
		}
	}
	return target, nil
}

// randomSuffix returns a short random hex suffix for staging names.
func randomSuffix() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// writeAtomic writes data to path via a temporary file and a rename, so a crash
// never leaves a half-written marker or index.
func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), tempPrefix+"*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	fault("atomic.written")
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	fault("atomic.renamed")
	return nil
}

// cleanRel validates and normalizes a relative path.
func cleanRel(rel string) (string, error) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	rel = strings.Trim(rel, "/")
	if rel == "" || rel == "." {
		return "", nil
	}
	for _, part := range strings.Split(rel, "/") {
		if err := atrest.ValidateName(part); err != nil {
			return "", err
		}
	}
	return rel, nil
}

// splitRel splits a cleaned relative path.
func splitRel(clean string) []string {
	if clean == "" {
		return nil
	}
	return strings.Split(clean, "/")
}
