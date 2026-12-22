package transmissionrpc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// Why delete-local-data left files of a removed row in place.
var (
	errNotOwnCopy     = errors.New("archived, linked or seeded from a published copy")
	errNotPlaced      = errors.New("the download worker did not put data there")
	errNoMetainfo     = errors.New("no metainfo tells which files are the torrent's")
	errOutsideRoots   = errors.New("outside the download roots")
	errDrivePath      = errors.New("part of a published Drive copy")
	errThroughSymlink = errors.New("reached through a symlink")
	errOtherFile      = errors.New("not the torrent's file: the size differs")
	errPromoted       = errors.New("part of the shared library")
	errLive           = errors.New("the torrent is still active")
	errDataInUse      = errors.New("another download uses these files")
	errReplaced       = errors.New("the file was replaced meanwhile")
	errPublishing     = errors.New("a publication still reads this file")
	errMoving         = errors.New("a promotion not finished yet needs this file")
	errUnknownUse     = errors.New("cannot tell whether another download uses these files")
)

// removeData deletes the files of a removed row and returns how many went, with
// the first reason any of them stayed.
func (h *Handler) removeData(d downloads.Download, refs *dataRefs) (n int, first error) {
	if d.KeepSeeding || d.Linked || d.Archived() {
		return 0, errNotOwnCopy
	}
	files, own, err := h.dataFiles(d, refs)
	if err == nil {
		err = refs.refresh(d)
	}
	if err != nil {
		return 0, err
	}
	for _, f := range files {
		if refs.stale() {
			if err := refs.refresh(d); err != nil {
				return n, err
			}
		}
		switch err := h.removeFile(d, f, own, refs); {
		case err == nil:
			n++
		case first == nil && !missing(err):
			first = err
		}
	}
	return n, first
}

// dataFiles lists where d's files can be, and the folder that is the torrent's
// own ("" when none is provably so) and goes once empty. A finished row at a file
// names it; everything else is spelled out by the metainfo, so what is not the
// torrent's is never listed.
func (h *Handler) dataFiles(d downloads.Download, refs *dataRefs) (files []dataFile, own string, err error) {
	meta := refs.metainfo(d)
	if d.CompletionDest != "" {
		own = filepath.Clean(d.CompletionDest)
	}
	if d.Status == downloads.StatusCompleted {
		return h.finishedFiles(d, own, meta, refs)
	}
	switch {
	case own == "" && !within(filepath.Clean(d.FilePath), filepath.Clean(h.dataDir)):
		return nil, "", errNotPlaced // still the path its API client sent
	case meta == nil:
		return nil, "", errNoMetainfo
	}
	files = append(meta.filesIn(own, d.FileIndex), meta.cachedFiles(h.dataDir, d.FileIndex)...)
	return append(files, refs.neighbourParts(d, meta)...), own, nil
}

func (h *Handler) finishedFiles(d downloads.Download, own string, meta *torrentMeta, refs *dataRefs) ([]dataFile, string, error) {
	path := filepath.Clean(d.FilePath)
	if !filepath.IsAbs(path) {
		return nil, "", errNotPlaced
	}
	if !within(path, own) {
		own = "" // moved since: renamed or promoted
	}
	info, err := refs.roots.lstat(path)
	switch {
	case err != nil && !missing(err):
		return nil, "", err
	case err != nil || !info.IsDir():
		if own == "" {
			own = renamedFolder(path)
		}
		f := dataFile{path: path, hash: strings.ToLower(d.InfoHash), index: d.FileIndex, size: meta.sizeOf(d),
			cached: within(path, filepath.Clean(h.dataDir))}
		return append(withPart(nil, f), refs.neighbourParts(d, meta)...), own, nil
	case !d.IsWholeTorrent():
		return nil, "", errNotPlaced
	case meta == nil:
		return nil, "", errNoMetainfo
	}
	if own == "" && filepath.Base(path) == downloads.TorrentFolder(meta.name) {
		own = path
	}
	return meta.filesIn(path, d.FileIndex), own, nil
}

// renamedFolder is the folder the AI renamer made for path alone, "Title
// (Year)/Title (Year).mkv", or "".
func renamedFolder(path string) string {
	dir := filepath.Dir(path)
	if filepath.Base(dir) == strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)) {
		return dir
	}
	return ""
}

// removeFile deletes f, then the folders it leaves empty, up to own. It goes
// through os.Root, so nothing outside the root is ever reached.
func (h *Handler) removeFile(d downloads.Download, f dataFile, own string, refs *dataRefs) error {
	root, err := refs.roots.rootFor(d, f.path)
	if err != nil {
		return err
	}
	rel, _ := filepath.Rel(root.path, f.path)
	info, err := h.checkFile(d, f, filepath.Join(root.real, rel), refs)
	if err != nil {
		return err
	}
	dir, err := os.OpenRoot(root.real)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if err := unlink(dir, rel, info); err != nil {
		return err
	}
	for up := filepath.Dir(f.path); own != "" && within(up, own) && !refs.roots.container(up); up = filepath.Dir(up) {
		if rel, _ := filepath.Rel(root.path, up); dir.Remove(rel) != nil {
			break // not empty
		}
	}
	return nil
}

// unlink removes the file at rel if it is still the one checked. The folder is
// opened first: os.Root follows symlinks inside the root, so one swapped in after
// the check would otherwise lead to another folder's file.
func unlink(root *os.Root, rel string, checked os.FileInfo) error {
	folder, err := root.OpenRoot(filepath.Dir(rel))
	if err != nil {
		return err
	}
	defer func() { _ = folder.Close() }()
	info, err := folder.Lstat(filepath.Base(rel))
	if err != nil {
		return err
	}
	if !os.SameFile(info, checked) {
		return errReplaced
	}
	return folder.Remove(filepath.Base(rel))
}

// checkFile returns f's file, whose real path is real, or why it must stay.
func (h *Handler) checkFile(d downloads.Download, f dataFile, real string, refs *dataRefs) (os.FileInfo, error) {
	if boundedfs.DriveMounts.Holds(f.path) || boundedfs.DriveMounts.Holds(real) {
		return nil, errDrivePath
	}
	info, err := refs.roots.lstat(real)
	switch {
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, errThroughSymlink
	case f.size >= 0 && info.Size() != f.size:
		return nil, errOtherFile
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(real)); err != nil || parent != filepath.Dir(real) {
		return nil, errThroughSymlink
	}
	if id := refs.claimed(d, f); id != 0 {
		return nil, inUseBy(id)
	}
	if err := refs.usedBy(f, real, info); err != nil {
		return nil, err
	}
	if h.isLive(d, f) {
		return nil, errLive
	}
	return info, nil
}

func (h *Handler) isLive(d downloads.Download, f dataFile) bool {
	if h.streamer == nil {
		return false
	}
	if h.streamer.ActiveUses(f.path) {
		return true // maybe another torrent of the same name
	}
	hash, err := hashFromDownload(d)
	if err != nil {
		return false
	}
	active, outside := h.streamer.LiveFiles(hash)
	return active && (f.cached || outside == nil || outside[f.path])
}
