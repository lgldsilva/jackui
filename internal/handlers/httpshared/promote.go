package httpshared

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/lgldsilva/jackui/internal/privateroots"
)

// PromoteDest represents a named promote destination (shared dir or extra).
type PromoteDest struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// ResolveTargetBase resolves a targetBase string against the list of
// destinations. If targetBase is empty, returns sharedDir (default). Returns
// error if targetBase doesn't match any destination path.
func ResolveTargetBase(targetBase, sharedDir string, dests []PromoteDest) (string, error) {
	if targetBase == "" {
		return sharedDir, nil
	}
	for _, d := range dests {
		if d.Path == targetBase {
			return d.Path, nil
		}
	}
	return "", errors.New("invalid destination: " + targetBase)
}

// ErrPrivateFolder refuses a destination inside a private Drive folder: only a
// publication writes there, into its owner's folder.
var ErrPrivateFolder = errors.New("this folder does not accept files")

// CheckTarget refuses a path a file must not be written to or listed from.
func CheckTarget(path string) error {
	private, err := privateroots.Default.Reaches(path)
	if private {
		return ErrPrivateFolder
	}
	return err
}

// TargetStatus is the HTTP status of a CheckTarget error: a disk that did not
// answer is worth another try, whatever the refusal would be.
func TargetStatus(err error, refused int) int {
	if errors.Is(err, privateroots.ErrTimeout) {
		return http.StatusServiceUnavailable
	}
	return refused
}

// WithoutPrivate drops the private Drive folders from a listing of dir.
func WithoutPrivate(dir string, entries []os.DirEntry) []os.DirEntry {
	return slices.DeleteFunc(slices.Clone(entries), func(e os.DirEntry) bool {
		return privateroots.Default.Is(filepath.Join(dir, e.Name()))
	})
}

// SanitizeSubdir validates the user-typed subdir so it cannot escape the
// sharedDir via ".." or absolute paths. Returns the cleaned path (Clean) or
// a descriptive error.
func SanitizeSubdir(subdir string) (string, error) {
	if subdir == "" {
		return "", nil
	}
	if filepath.IsAbs(subdir) {
		return "", errors.New("subdir cannot be absolute")
	}
	clean := filepath.Clean(subdir)
	for _, seg := range strings.Split(clean, string(filepath.Separator)) {
		if seg == ".." {
			return "", errors.New("subdir cannot contain '..'")
		}
	}
	if clean == "." {
		return "", nil
	}
	return clean, nil
}

// ListDirs returns the sorted names of the non-hidden subdirectories in
// entries. Always non-nil so a folder with no subdirs serializes as JSON []
// (not null): the UI does `dirs.length` on the result.
func ListDirs(entries []os.DirEntry) []string {
	dirs := []string{}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			dirs = append(dirs, e.Name())
		}
	}
	sort.Strings(dirs)
	return dirs
}
