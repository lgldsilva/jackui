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
// made it. It is written first and removed last, so a crash at any point leaves
// either a marked folder or none. Anything else in there is not ours: a torrent
// or the user may have a folder of that name.
const trashMark = ".jackui-expired"

// expiredRoot is the real folder expiredDir; fs.ErrNotExist when there is none.
func expiredRoot(dataDir string) (string, error) {
	root := filepath.Join(dataDir, expiredDir)
	fi, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%s is not a folder", expiredDir)
	}
	return root, nil
}

// newTrash makes the folder for the entries of one pass: a leftover of the same
// name would refuse the rename.
func newTrash(dataDir string) (string, error) {
	if err := os.Mkdir(filepath.Join(dataDir, expiredDir), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	root, err := expiredRoot(dataDir)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, strconv.FormatInt(time.Now().UnixNano(), 10))
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%s: %w", dir, fs.ErrExist) // never mark what is there
	}
	mark, err := os.OpenFile(dir+trashMark, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- a fixed folder and a number
	if err != nil {
		return "", err
	}
	if err := mark.Close(); err != nil {
		return "", err
	}
	return dir, os.Mkdir(dir, 0o700)
}

// emptyExpired deletes the marked folders, those a crash left included.
func (s *Streamer) emptyExpired() {
	s.ttl.emptying.Lock()
	defer s.ttl.emptying.Unlock()
	root, err := expiredRoot(s.cfg.DataDir)
	if err != nil {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		log.Printf("streamer: read expired cache entries: %v", err)
		return
	}
	emptied := false
	for _, e := range entries {
		name, marked := strings.CutSuffix(e.Name(), trashMark)
		if _, err := strconv.ParseInt(name, 10, 64); !marked || err != nil || !e.Type().IsRegular() {
			continue
		}
		dir := filepath.Join(root, name)
		err := os.RemoveAll(dir)
		if err == nil {
			err = os.Remove(dir + trashMark)
		}
		if err != nil {
			log.Printf("streamer: delete expired cache entries: %v", err)
			continue
		}
		emptied = true
	}
	if emptied {
		_ = os.Remove(root) // only when nothing else is in it
	}
}
