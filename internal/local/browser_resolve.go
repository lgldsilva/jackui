package local

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
	return abs, nil
}

// JoinPathFor is the lexical half of ResolvePathFor: it rejects absolute paths
// and ".." but never touches the disk. Use it only to MATCH paths (e.g. the
// hidden-curtain prefixes), where a resolve error must not drop the entry —
// never to open or write a file.
func (b *Browser) JoinPathFor(mountName, relPath, username string) (string, error) {
	abs, _, err := b.joinPathFor(mountName, relPath, username)
	return abs, err
}

func (b *Browser) joinPathFor(mountName, relPath, username string) (abs, mountAbs string, err error) {
	mount, ok := b.findMount(mountName)
	if !ok {
		return "", "", fmt.Errorf("mount %q not found", mountName)
	}
	if mount.UserSubpath && username != "" && !validSubpathUser(username) {
		return "", "", fmt.Errorf("invalid user folder")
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
