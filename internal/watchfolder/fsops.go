package watchfolder

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Reserved folders directly under torrents/.
const (
	dirProcessing = "_processing"
	dirDone       = "_done"
	dirFailed     = "_failed"
	tokenSep      = "__"
	errorSuffix   = ".error.txt"
	dupMarker     = ".duplicate"
	doneKeepDays  = 30
)

var (
	tokenName = regexp.MustCompile(`^([0-9a-f]{16})__(.+)$`)
	dateDir   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

func newToken() string {
	var b [8]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go ≥ 1.24)
	return hex.EncodeToString(b[:])
}

// ensureDir creates dir (and parents) inside root with perm, refusing a
// symlink where a folder should be.
func ensureDir(root *os.Root, dir string, perm fs.FileMode) error {
	if err := root.MkdirAll(dir, perm); err != nil {
		return err
	}
	fi, err := root.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return errors.New("watchfolder: " + dir + " is not a directory")
	}
	return nil
}

// claim renames rel into _processing/<its dir>/<token>__<name>: atomic, and
// the target cannot exist (fresh token). It returns the claimed path.
func claim(root *os.Root, r Route, token string) (string, error) {
	dir := path.Join(dirProcessing, r.Dir())
	if err := ensureDir(root, dir, 0o700); err != nil {
		return "", err
	}
	dst := path.Join(dir, token+tokenSep+r.Name)
	return dst, root.Rename(path.Join(r.Dir(), r.Name), dst)
}

// moveNoReplace moves from into dir under name, never replacing a file:
// a taken name gets ".<tag>" before the extension (then a random tag). It
// links then unlinks; where hard links are unsupported (some network
// shares) it checks the target is free and renames (the scan lock rules
// out a concurrent scanner). A target that is already the same file (a
// crash between link and unlink) just finishes the move. Returns the
// final path.
func moveNoReplace(root *os.Root, from, dir, name, tag string) (string, error) {
	for _, candidate := range []string{name, tagged(name, tag), tagged(name, tag+"-"+newToken()[:6])} {
		dst := path.Join(dir, candidate)
		done, err := tryMove(root, from, dst)
		if done || err != nil {
			return dst, err
		}
	}
	return "", errors.New("watchfolder: no free name to move to")
}

// tryMove moves from to dst; done=false with no error means dst is taken.
func tryMove(root *os.Root, from, dst string) (done bool, err error) {
	err = linkFile(root, from, dst)
	switch {
	case err == nil:
		return true, removeSource(root, from)
	case errors.Is(err, fs.ErrExist):
		if same(root, from, dst) {
			return true, removeSource(root, from)
		}
		return false, nil
	case linkUnsupported(err):
		if _, lerr := root.Lstat(dst); lerr == nil {
			return false, nil
		} else if !errors.Is(lerr, fs.ErrNotExist) {
			return false, lerr
		}
		return true, root.Rename(from, dst)
	}
	return false, err
}

// linkFile is root.Link (a seam: tests simulate shares without hard links).
var linkFile = func(root *os.Root, from, to string) error { return root.Link(from, to) }

func removeSource(root *os.Root, from string) error {
	if err := root.Remove(from); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func same(root *os.Root, a, b string) bool {
	fa, err1 := root.Lstat(a)
	fb, err2 := root.Lstat(b)
	return err1 == nil && err2 == nil && os.SameFile(fa, fb)
}

func linkUnsupported(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) ||
		errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.EMLINK) || errors.Is(err, syscall.ENOSYS)
}

// tagged puts ".<tag>" before name's extension.
func tagged(name, tag string) string {
	ext := extOf(name)
	return strings.TrimSuffix(name, ext) + "." + tag + ext
}

// writeSidecar writes <file>.error.txt next to file (never over an existing
// one), holding the reason code and its fixed message.
func writeSidecar(root *os.Root, file string, r Reason, tag string) error {
	body := []byte("reason: " + string(r) + "\n" + r.Message() + "\nMove the file back into its folder to try again.\n")
	for _, p := range []string{file + errorSuffix, tagged(file, tag) + errorSuffix} {
		f, err := root.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, werr := f.Write(body)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		return werr
	}
	return errors.New("watchfolder: no free sidecar name")
}

// pruneEmpty removes the now-empty mirror folders of dir up to (not
// including) _processing. Best-effort.
func pruneEmpty(root *os.Root, dir string) {
	for dir != dirProcessing && strings.HasPrefix(dir, dirProcessing+"/") {
		if root.Remove(dir) != nil { // fails while not empty
			return
		}
		dir = path.Dir(dir)
	}
}

// purgeDone removes _done/<YYYY-MM-DD> folders older than doneKeepDays.
// Only real folders with a date name are touched (RemoveAll never follows a
// symlink). Returns how many were removed.
func purgeDone(root *os.Root, now time.Time) int {
	f, err := root.Open(dirDone)
	if err != nil {
		return 0
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return 0
	}
	y, m, d := now.Date()
	limit := time.Date(y, m, d-doneKeepDays, 0, 0, 0, 0, now.Location())
	n := 0
	for _, e := range entries {
		day, perr := time.ParseInLocation(time.DateOnly, e.Name(), now.Location())
		if !dateDir.MatchString(e.Name()) || perr != nil || !day.Before(limit) {
			continue
		}
		p := path.Join(dirDone, e.Name())
		if fi, lerr := root.Lstat(p); lerr != nil || !fi.IsDir() || fi.Mode()&fs.ModeSymlink != 0 {
			continue
		}
		if root.RemoveAll(p) == nil {
			n++
		}
	}
	return n
}
