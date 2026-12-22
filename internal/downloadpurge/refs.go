package downloadpurge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// fileID identifies a file or folder whatever name it is reached by: a symlink,
// a bind mount and a hard link all lead to the same one.
type fileID struct{ dev, ino uint64 }

func idOf(info os.FileInfo) fileID {
	st, _ := info.Sys().(*syscall.Stat_t)
	if st == nil {
		return fileID{}
	}
	return fileID{uint64(st.Dev), st.Ino} //nolint:unconvert // Dev is not uint64 everywhere
}

// dataRefs indexes where the remaining rows have their data.
type dataRefs struct {
	p      *Purger
	roots  dataRoots
	hashes map[string]bool // lower-case info hashes
	// unfinished rows by hash: the cache, and a destination not frozen yet, are
	// used without any path in the row.
	unfinished map[string][]downloads.Download
	at         map[fileID][]downloads.Download
	byPath     map[string][]downloads.Download // placed paths, as written in the row
	publishing map[int]bool                    // files of the torrent refreshed last
	moves      pendingMoves
	checked    time.Time
	seen       map[string]bool
	lastID     int
	unknown    error // a row's data could not be examined: everything stays
	dirs       map[string]fileID
	metas      map[string]*torrentMeta
	swept      map[string]bool // destinations neighbourParts already listed
	blind      bool            // absent stopped looking
	mounts     Mounts          // nil: the download roots only
	archived   bool            // archived rows may lose their files
	down       map[string]bool // destinations that do not answer
}

func (p *Purger) newDataRefs(remaining []downloads.Download) *dataRefs {
	r := &dataRefs{
		p: p, roots: p.newDataRoots(), hashes: map[string]bool{}, unfinished: map[string][]downloads.Download{},
		at: map[fileID][]downloads.Download{}, byPath: map[string][]downloads.Download{}, seen: map[string]bool{}, dirs: map[string]fileID{},
		metas: map[string]*torrentMeta{}, swept: map[string]bool{}, down: map[string]bool{},
	}
	for _, d := range remaining {
		r.add(d)
	}
	return r
}

func (r *dataRefs) add(d downloads.Download) {
	key := fmt.Sprintf("%d|%s|%s|%s", d.ID, d.Status, d.FilePath, d.CompletionDest)
	if r.seen[key] {
		return
	}
	r.seen[key] = true
	r.lastID = max(r.lastID, d.ID)
	hash := strings.ToLower(d.InfoHash)
	r.hashes[hash] = true
	if d.Status == downloads.StatusCompleted {
		r.addPath(d, d.FilePath, true)
		return
	}
	r.unfinished[hash] = append(r.unfinished[hash], d)
	r.addPath(d, d.CompletionDest, true)
	r.addPath(d, d.FilePath, false)
}

// addPath indexes one path of d. An unplaced one is what an API client sent: it
// may pin a file, never a folder full of other people's data.
func (r *dataRefs) addPath(d downloads.Download, path string, placed bool) {
	path = filepath.Clean(path)
	if r.unknown != nil || !filepath.IsAbs(path) || boundedfs.DriveMounts.Holds(path) {
		return // Drive copies are never deleted here, so nothing to protect
	}
	if placed {
		r.byPath[path] = append(r.byPath[path], d)
	}
	info, err := r.roots.stat(path)
	if missing(err) {
		info, err = r.roots.stat(path + partSuffix)
	}
	switch {
	case missing(err):
	case err != nil:
		if placed {
			r.unknown = fmt.Errorf("%w: download %d: %w", errUnknownUse, d.ID, err)
		}
	case !info.IsDir() || placed:
		r.at[idOf(info)] = append(r.at[idOf(info)], d)
	}
}

// missing also covers a path below a plain file.
func missing(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// absent reports whether f, refused by its place alone, is not there at all: a
// file that does not exist was not kept. A Drive path is never looked at, nor a
// mount that is not there, and after one look fails (a mount that hangs) neither is any other.
func (r *dataRefs) absent(f dataFile, refused error) bool {
	if errors.Is(refused, errDrivePath) || errors.Is(refused, errOffline) {
		return f.part // counted under its own name
	}
	if r.blind || (!errors.Is(refused, errOutsideRoots) && !errors.Is(refused, errPromoted)) {
		return false
	}
	_, err := r.roots.lstat(f.path)
	r.blind = err != nil && !missing(err)
	return missing(err)
}

// usedBy tells why f, at the real path real, must stay; nil when nothing uses it.
func (r *dataRefs) usedBy(f dataFile, real string, info os.FileInfo) error {
	if r.unknown != nil {
		return r.unknown
	}
	if r.publishing[f.index] || (f.index < 0 && len(r.publishing) > 0) {
		return errPublishing
	}
	if r.moves.at[idOf(info)] || r.moves.touches(f.path) || r.moves.touches(real) {
		return errMoving
	}
	for _, rows := range [][]downloads.Download{r.at[idOf(info)], r.byPath[strings.TrimSuffix(f.path, partSuffix)]} {
		if len(rows) > 0 {
			return inUseBy(rows[0].ID)
		}
	}
	return r.folderNeeded(f, real)
}

func inUseBy(id int) error { return fmt.Errorf("%w: download %d", errDataInUse, id) }

// folderNeeded looks for a use of f through any of the folders above it.
func (r *dataRefs) folderNeeded(f dataFile, real string) error {
	for dir := real; dir != filepath.Dir(dir); {
		dir = filepath.Dir(dir)
		id, err := r.dirID(dir)
		if err != nil {
			return err
		}
		if r.moves.at[id] {
			return errMoving
		}
		if row := r.anyNeeds(r.at[id], dir, real); row != 0 {
			return inUseBy(row)
		}
	}
	for dir := f.path; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if row := r.anyNeeds(r.byPath[dir], dir, f.path); row != 0 {
			return inUseBy(row)
		}
	}
	return nil
}

func (r *dataRefs) dirID(dir string) (fileID, error) {
	if id, ok := r.dirs[dir]; ok {
		return id, nil
	}
	info, err := r.roots.stat(dir)
	if err != nil {
		return fileID{}, err
	}
	r.dirs[dir] = idOf(info)
	return r.dirs[dir], nil
}

// anyNeeds returns the row, of those with data in folder, that has a file at path
// (0 for none). A name ending in .part can be the unfinished form of a file or a
// file's own name.
// Without a row's metainfo everything in the folder counts as its data.
func (r *dataRefs) anyNeeds(rows []downloads.Download, folder, path string) int {
	rel, _ := filepath.Rel(folder, path)
	for _, d := range rows {
		names := r.metainfo(d).namesOf(d.FileIndex)
		if names == nil || rel == "." || names[rel] || names[strings.TrimSuffix(rel, partSuffix)] {
			return d.ID
		}
	}
	return 0
}

// claimed returns the unfinished row of the torrent that uses f without a path
// saying so (0 for none): it runs from the cache every row of the torrent shares, or it is
// headed for the same user's folder (an *arr that grabbed the release again).
func (r *dataRefs) claimed(d downloads.Download, f dataFile) int {
	base := strings.TrimSuffix(filepath.Base(f.path), partSuffix)
	for _, o := range r.unfinished[f.hash] {
		if !f.cached && (o.CompletionDest != "" || o.UserID != d.UserID) {
			continue
		}
		// A lone file lands flat in its folder, so equal base names collide.
		names := r.metainfo(o).namesOf(o.FileIndex)
		if o.FileIndex < 0 || f.index < 0 || o.FileIndex == f.index || names == nil || names[base] {
			return o.ID
		}
	}
	return 0
}

// RecheckEvery is how stale the picture of who uses what may get while files are
// deleted; a use that starts within it can still lose its file.
const RecheckEvery = 100 * time.Millisecond

// refresh adds what changed in the tables since the snapshot: a long request must
// not delete the files of a row, publication or move created meanwhile.
func (r *dataRefs) refresh(d downloads.Download) error {
	rows, err := r.p.store.ListTouching(callCtx(), r.lastID, d)
	if err != nil {
		return err
	}
	for _, o := range rows {
		r.add(o)
	}
	if r.publishing, err = r.p.store.PublishingFiles(callCtx(), d.InfoHash); err != nil {
		return err
	}
	r.moves, err = r.readMoves()
	r.checked = r.p.now()
	return err
}

func (r *dataRefs) stale() bool { return r.p.now().Sub(r.checked) >= RecheckEvery }
