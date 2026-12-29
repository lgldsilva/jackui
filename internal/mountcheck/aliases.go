package mountcheck

import (
	"errors"
	"path/filepath"
	"strings"
)

// ErrUnknownMount: the mount table does not tell where a path is.
var ErrUnknownMount = errors.New("cannot tell which mount holds the path")

// Aliases returns the names the mounts give to what is at path, an absolute path
// without symlinks on the mount mountID: one for each mount that shows that part of
// the same filesystem, as a bind mount of a folder does. path comes first. A mount
// on top of another may hide some of them.
func Aliases(mounts []Mount, mountID int, path string) ([]string, error) {
	var own *Mount
	for i := range mounts {
		if mounts[i].ID == mountID {
			own = &mounts[i]
		}
	}
	if own == nil {
		return nil, ErrUnknownMount
	}
	rel, ok := below(own.Point, path)
	if !ok {
		return nil, ErrUnknownMount
	}
	inside := filepath.Join(own.Root, rel) // from the root of the filesystem
	out := []string{path}
	for _, m := range mounts {
		if rel, ok := below(m.Root, inside); ok && m.Device == own.Device {
			if name := filepath.Join(m.Point, rel); name != path {
				out = append(out, name)
			}
		}
	}
	return out, nil
}

func below(dir, path string) (string, bool) {
	rel, err := filepath.Rel(dir, path)
	return rel, err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
