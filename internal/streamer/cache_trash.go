package streamer

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// trashMark names, beside a folder of expiredDir, the file that proves JackUI
// made it: it holds the folder's inode, which whoever only chooses names (a
// torrent) cannot know. Written before anything is moved in and removed last;
// what has no valid one stays, as a torrent or the user may use these names.
const trashMark = ".jackui-expired"

const maxMark = 20 // digits of an inode

// openTrash opens the real folder expiredDir: what is deleted through it is in
// there even if the name is replaced by a link meanwhile.
func openTrash(dataDir string) (*os.Root, error) {
	data, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = data.Close() }()
	named, err := data.Lstat(expiredDir)
	if err != nil {
		return nil, err
	}
	root, err := data.OpenRoot(expiredDir)
	if err != nil {
		return nil, err
	}
	if opened, err := root.Stat("."); err != nil || !os.SameFile(named, opened) {
		_ = root.Close()
		return nil, fmt.Errorf("%s is not a folder of the cache", expiredDir)
	}
	return root, nil
}

// newTrash makes the folder for the entries of one pass: a leftover of the same
// name would refuse the rename.
func newTrash(dataDir string) (string, error) {
	if err := os.Mkdir(filepath.Join(dataDir, expiredDir), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	root, err := openTrash(dataDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	name := strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := root.Mkdir(name, 0o700); err != nil {
		return "", err
	}
	fi, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if inodeOf(fi) == 0 {
		return "", errors.New("the file system does not identify folders")
	}
	mark, err := root.OpenFile(name+trashMark, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	_, err = mark.WriteString(strconv.FormatUint(inodeOf(fi), 10))
	if err := errors.Join(err, mark.Close()); err != nil {
		return "", err // nothing may be moved in: it would never be deleted
	}
	return filepath.Join(dataDir, expiredDir, name), nil
}

// madeHere reports whether the folder name is the one its mark was written for.
func madeHere(root *os.Root, name string) bool {
	if fi, err := root.Lstat(name + trashMark); err != nil || fi.Size() > maxMark {
		return false
	}
	mark, err := root.ReadFile(name + trashMark)
	if err != nil {
		return false
	}
	fi, err := root.Lstat(name)
	return err == nil && fi.IsDir() && inodeOf(fi) != 0 && string(mark) == strconv.FormatUint(inodeOf(fi), 10)
}

// emptyExpired deletes the marked folders, those a crash left included. The
// folder they are in stays: it may be somebody else's.
func (s *Streamer) emptyExpired() {
	s.ttl.emptying.Lock()
	defer s.ttl.emptying.Unlock()
	root, err := openTrash(s.cfg.DataDir)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		log.Printf("streamer: read expired cache entries: %v", err)
		return
	}
	for _, e := range entries {
		name, marked := strings.CutSuffix(e.Name(), trashMark)
		if _, err := strconv.ParseInt(name, 10, 64); !marked || err != nil || !e.Type().IsRegular() || !madeHere(root, name) {
			continue
		}
		err := root.RemoveAll(name)
		if err == nil {
			err = root.Remove(name + trashMark)
		}
		if err != nil {
			log.Printf("streamer: delete expired cache entries: %v", err)
		}
	}
}
