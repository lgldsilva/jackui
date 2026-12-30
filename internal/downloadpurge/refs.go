package downloadpurge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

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
	publishing map[string]map[int]bool         // files, by torrent
	moves      pendingMoves
	drive      driveRoots
	seen       map[string]bool
	lastID     int
	unknown    error // a row's data could not be examined: everything stays
	dirs       map[string]fileID
	metas      map[string]*torrentMeta
	swept      map[string]bool // destinations neighbourParts already listed
	blind      bool            // absent stopped looking
	archived   bool            // archived rows may lose their files
	down       map[string]bool // destinations that do not answer
	cacheUse   cacheUse
	proven     map[string]bool       // torrent folders with a file known to be the torrent's
	records    map[string][]bool     // pieces the engine verified, by torrent
	favorite   map[string]bool       // somebody else's favourites, by row
	claim      *downloads.FilesClaim // held while files are deleted
	within     context.Context       // of every read; nil: each has its own limit
	shared     map[sharedKey]sharedPiece
	readBytes  int64

	ofUser bool            // a user asked, and folder and rule tell what they may delete
	rule   Rule            // nil: no mounts
	barred bool            // the caller may delete nothing any more
	stuck  bool            // the rule did not answer: it is not asked again
	folder string          // their own in the download folder
	stop   <-chan struct{} // closed when the server is going down

	spare func(downloads.Download) bool // rows that do not count as a use; nil: all do
}

// interrupted reports whether the removal must stop where it is.
func (r *dataRefs) interrupted() bool {
	select {
	case <-r.stop:
		return true
	default:
		return false
	}
}

func (p *Purger) newDataRefs(remaining []downloads.Download) *dataRefs {
	r := &dataRefs{
		p: p, roots: p.newDataRoots(), hashes: map[string]bool{}, unfinished: map[string][]downloads.Download{},
		at: map[fileID][]downloads.Download{}, byPath: map[string][]downloads.Download{}, seen: map[string]bool{}, dirs: map[string]fileID{},
		metas: map[string]*torrentMeta{}, swept: map[string]bool{}, down: map[string]bool{}, proven: map[string]bool{},
		records: map[string][]bool{}, shared: map[sharedKey]sharedPiece{},
	}
	for _, d := range remaining {
		r.add(d)
	}
	return r
}

func (r *dataRefs) add(d downloads.Download) {
	key := fmt.Sprintf("%d|%t|%s|%s|%s", d.ID, d.Linked, d.Status, d.FilePath, d.CompletionDest)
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
	r.cacheUse.rows = append(r.cacheUse.rows, d)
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

// absent reports whether f, refused before anything looked for it, is not there at
// all: a file that does not exist was not kept. A Drive path is never looked at, nor a
// mount that is not there, and after one look fails (a mount that hangs) neither is any other.
func (r *dataRefs) absent(f dataFile, refused error) bool {
	if errors.Is(refused, errDrivePath) || errors.Is(refused, errOffline) {
		return f.part // counted under its own name
	}
	if r.blind {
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
	if err := r.published(f); err != nil {
		return err
	}
	if r.moves.at[idOf(info)] || r.moves.touches(f.path) || r.moves.touches(real) {
		return errMoving
	}
	for _, rows := range [][]downloads.Download{r.at[idOf(info)], r.byPath[strings.TrimSuffix(f.path, partSuffix)]} {
		for _, d := range rows {
			if !r.spared(d) {
				return inUseBy(d.ID)
			}
		}
	}
	for _, path := range []string{f.path, real} {
		if id := r.cacheUse.of(r.roots.cacheName(path), r); id != 0 {
			return inUseBy(id)
		}
	}
	return r.folderNeeded(f, real)
}

func (r *dataRefs) spared(d downloads.Download) bool { return r.spare != nil && r.spare(d) }

func (r *dataRefs) published(f dataFile) error {
	if publishing := r.publishing[f.hash]; publishing[f.index] || (f.index < 0 && len(publishing) > 0) {
		return errPublishing
	}
	return nil
}

func inUseBy(id int) error { return fmt.Errorf("%w: download %d", errDataInUse, id) }

// folderNeeded looks for a use of f through any of the folders above it.
func (r *dataRefs) folderNeeded(f dataFile, real string) error {
	for dir := real; dir != filepath.Dir(dir); {
		dir = filepath.Dir(dir)
		id, err := r.dirID(dir)
		if missing(err) {
			continue // a name another mount hides
		}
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
		if (names == nil || rel == "." || names[rel] || names[strings.TrimSuffix(rel, partSuffix)]) && !r.spared(d) {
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

// refresh adds what changed since the snapshot, for the rows of items: a long
// request must not delete the files of a row, publication or move created meanwhile.
func (r *dataRefs) refresh(items []item) error {
	r.dirs, r.publishing, r.favorite = map[string]fileID{}, map[string]map[int]bool{}, map[string]bool{}
	var rows []downloads.Download
	seen := map[int]bool{}
	for _, it := range items {
		if d := it.row(); !seen[d.ID] {
			seen[d.ID] = true
			rows = append(rows, d)
		}
	}
	touching, err := r.p.store.ListTouching(r.reads(), r.lastID, rows...)
	if err != nil {
		return err
	}
	for _, o := range touching {
		r.add(o)
	}
	for _, d := range rows {
		if err := r.refreshRow(d); err != nil {
			return err
		}
	}
	if err := r.readDrive(); err != nil {
		return err
	}
	if r.rule != nil && !r.stuck {
		r.barred = !r.rule.Refresh(r.reads())
	}
	r.moves, err = r.readMoves()
	return err
}

func (r *dataRefs) refreshRow(d downloads.Download) (err error) {
	hash, key := strings.ToLower(d.InfoHash), favoriteKey(d)
	if _, known := r.publishing[hash]; !known {
		if r.publishing[hash], err = r.p.store.PublishingFiles(r.reads(), hash); err != nil {
			return err
		}
	}
	if _, known := r.favorite[key]; !known {
		name := ""
		if meta := r.metainfo(d); meta != nil {
			name = meta.name
		}
		r.favorite[key], err = r.p.store.FavoritedByOthers(r.reads(), d.UserID, hash, name)
	}
	return err
}
