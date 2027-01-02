package local

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/privateroots"
)

// ResolvePath joins mount.Path with relPath safely, rejecting any attempt
// to escape the mount root via "..", absolute paths, or symlink-like trickery.
// Returns the absolute path on disk.
func (b *Browser) ResolvePath(mountName, relPath string) (string, error) {
	return b.ResolvePathFor(mountName, relPath, "")
}

// ResolvePathFor is like ResolvePath but respects UserSubpath mounts for the given user.
func (b *Browser) ResolvePathFor(mountName, relPath, username string) (string, error) {
	abs, mountAbs, err := b.joinPathFor(mountName, relPath, username)
	if err != nil {
		return "", err
	}
	if err := checkSymlinkContainment(abs, mountAbs); err != nil {
		return "", err
	}
	// A path on a mount split by user may come with the user's folder in it
	// (UserScopedPath): no link leads from there to someone else's.
	if b.IsUserSubpath(mountName) {
		own := mountAbs
		if username == "" {
			own = userFolderOf(abs, mountAbs)
		}
		if err := checkOwnFolder(abs, own); err != nil {
			return "", err
		}
	}
	if err := checkPrivate(abs, relPath, b.IsPrivate(mountName)); err != nil {
		return "", err
	}
	return abs, nil
}

// checkOwnFolder keeps abs inside own, a user's folder, which may itself be a link,
// but not to another folder of the same mount.
func checkOwnFolder(abs, own string) error {
	if own == "" {
		return nil // the mount itself
	}
	root := symlinkOrSelf(filepath.Dir(own))
	if real := symlinkOrSelf(own); real != own && real != filepath.Join(root, filepath.Base(own)) && isUnderDir(real, root) {
		return fmt.Errorf("path traversal rejected (symlink escape)")
	}
	return checkSymlinkContainment(abs, own)
}

// userFolderOf is the folder right below mountAbs that abs is in; "" for the mount itself.
func userFolderOf(abs, mountAbs string) string {
	rel, err := filepath.Rel(mountAbs, abs)
	if err != nil || rel == "." {
		return ""
	}
	first, _, _ := strings.Cut(rel, string(os.PathSeparator))
	return filepath.Join(mountAbs, first)
}

// checkPrivate follows the links: into a private folder from another mount, or
// from one user's folder to another's, there is nothing.
func checkPrivate(abs, relPath string, private bool) error {
	var ok bool
	var err error
	if private {
		ok, err = privateroots.Default.Stays(abs)
	} else {
		ok, err = privateroots.Default.Reaches(abs)
		ok = !ok
	}
	if err == nil && !ok {
		err = errHiddenPath(relPath)
	}
	return err
}

// errHiddenPath reads as a missing file (os.IsNotExist): a private folder is
// not there for whoever comes from another mount.
func errHiddenPath(relPath string) error {
	return &fs.PathError{Op: "open", Path: relPath, Err: fs.ErrNotExist}
}

// JoinPathFor is the lexical half of ResolvePathFor: it rejects absolute paths
// and ".." but never touches the disk. Use it only to MATCH paths (e.g. the
// hidden-curtain prefixes), where a resolve error must not drop the entry —
// never to open or write a file.
func (b *Browser) JoinPathFor(mountName, relPath, username string) (string, error) {
	abs, _, err := b.joinPathFor(mountName, relPath, username)
	return abs, err
}

// MatchPathFor is JoinPathFor without the private Drive rule. It answers where
// a stored entry points, to compare paths; its result is never opened nor told.
func (b *Browser) MatchPathFor(mountName, relPath, username string) (string, error) {
	mount, ok := b.findMount(mountName)
	if !ok {
		return "", fmt.Errorf("mount %q not found", mountName)
	}
	abs, _, err := joinMount(mount, relPath, username)
	return abs, err
}

func (b *Browser) joinPathFor(mountName, relPath, username string) (abs, mountAbs string, err error) {
	mount, ok := b.findMount(mountName)
	if !ok {
		return "", "", fmt.Errorf("mount %q not found", mountName)
	}
	abs, mountAbs, err = joinMount(mount, relPath, username)
	if err != nil {
		return "", "", err
	}
	// A private root opens only through a mount placed exactly on it and split
	// by user: not from a mount above, below, or one that shows it whole.
	own := mount.UserSubpath && privateroots.Default.Is(mount.Path)
	if !own && privateroots.Default.Holds(abs) {
		return "", "", errHiddenPath(relPath)
	}
	return abs, mountAbs, nil
}

func joinMount(mount config.ExternalMount, relPath, username string) (abs, mountAbs string, err error) {
	if mount.UserSubpath && username != "" && !plainFolder(username) {
		return "", "", fmt.Errorf("path traversal rejected")
	}
	if filepath.IsAbs(relPath) {
		return "", "", fmt.Errorf("path must be relative to mount root")
	}
	if hasPathTraversal(relPath) {
		return "", "", fmt.Errorf("path traversal rejected")
	}
	mountAbs, err = filepath.Abs(effectivePath(mount, username))
	if err != nil {
		return "", "", fmt.Errorf("invalid mount path: %w", err)
	}
	clean := strings.TrimPrefix(filepath.Clean("/"+relPath), "/")
	abs = filepath.Join(mountAbs, clean)
	if !isUnderDir(abs, mountAbs) {
		return "", "", fmt.Errorf("path traversal rejected")
	}
	return abs, mountAbs, nil
}

// checkSymlinkContainment resolves the nearest existing ancestor of abs (abs
// itself when it exists) and requires it to stay inside the mount. A target
// that does not exist yet (mkdir/upload/promote destination) could otherwise
// escape through a directory symlink higher up the path.
func checkSymlinkContainment(abs, mountAbs string) error {
	mountReal := symlinkOrSelf(mountAbs)
	for p := abs; isUnderDir(p, mountAbs); p = filepath.Dir(p) {
		_, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			// Drop the *fs.PathError wrapper: its host path ends up in 400 bodies.
			var pe *fs.PathError
			if errors.As(err, &pe) {
				err = pe.Err
			}
			return fmt.Errorf("path rejected: %w", err)
		}
		// Lstat succeeded, so a resolve failure here is a dangling symlink.
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil || !isUnderDir(resolved, mountReal) {
			return fmt.Errorf("path traversal rejected (symlink escape)")
		}
		return nil
	}
	// Not even the mount root exists yet (e.g. a fresh UserSubpath dir), so
	// there is no symlink below it to follow.
	return nil
}

// StaysInside returns path, cleaned, once it is known to be root or below it, also
// after its links are followed, as ResolvePathFor does for the mounts; "" with the
// error otherwise. Write only to what it returns: it is a CodeQL barrier
// (.github/codeql/extensions/barriers.yml).
func StaysInside(path, root string) (string, error) {
	root = filepath.Clean(root)
	if path = filepath.Clean(path); !isUnderDir(path, root) {
		return "", fmt.Errorf("path traversal rejected")
	}
	if err := checkSymlinkContainment(path, root); err != nil {
		return "", err
	}
	return path, nil
}

func hasPathTraversal(relPath string) bool {
	if relPath == "" {
		return false
	}
	normalized := strings.ReplaceAll(relPath, "\\", "/")
	for _, segment := range strings.Split(normalized, "/") {
		if segment == ".." {
			return true
		}
	}
	return false
}

func isUnderDir(abs, dir string) bool {
	return abs == dir || strings.HasPrefix(abs, dir+string(os.PathSeparator))
}

func symlinkOrSelf(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return resolved
}
