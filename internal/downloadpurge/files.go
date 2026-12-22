package downloadpurge

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// removeData deletes the files of a removed row and tells what stayed.
func (p *Purger) removeData(d downloads.Download, refs *dataRefs) Result {
	res := Result{Row: d}
	if d.KeepSeeding || d.Linked || (d.Archived() && !refs.archived) {
		res.keep(0, errNotOwnCopy)
		return res
	}
	files, own, err := p.dataFiles(d, refs)
	if err == nil {
		err = refs.refresh(d)
	}
	if err != nil {
		res.keep(0, err)
		return res
	}
	for _, f := range files {
		if refs.stale() {
			if err := refs.refresh(d); err != nil {
				res.keep(0, err)
				return res
			}
		}
		switch err := p.removeFile(d, f, own, refs); {
		case err == nil:
			res.Deleted++
		case missing(err):
		case refs.absent(f, err):
			res.note(err)
		default:
			res.keep(1, err)
		}
	}
	return res
}

// dataFiles lists where d's files can be, and the folder that is the torrent's
// own ("" when none is provably so) and goes once empty. A finished row at a file
// names it; everything else is spelled out by the metainfo, so what is not the
// torrent's is never listed.
func (p *Purger) dataFiles(d downloads.Download, refs *dataRefs) (files []dataFile, own string, err error) {
	meta := refs.metainfo(d)
	if d.CompletionDest != "" {
		own = filepath.Clean(d.CompletionDest)
	}
	if d.Status == downloads.StatusCompleted {
		return p.finishedFiles(d, own, meta, refs)
	}
	switch {
	case own == "" && !within(filepath.Clean(d.FilePath), filepath.Clean(p.dataDir)):
		return nil, "", errNotPlaced // still the path its API client sent
	case meta == nil:
		return nil, "", errNoMetainfo
	}
	files = append(meta.filesIn(own, d.FileIndex), meta.cachedFiles(p.dataDir, d.FileIndex)...)
	return append(files, refs.neighbourParts(d, meta)...), own, nil
}

func (p *Purger) finishedFiles(d downloads.Download, own string, meta *torrentMeta, refs *dataRefs) ([]dataFile, string, error) {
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
			cached: within(path, filepath.Clean(p.dataDir))}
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
func (p *Purger) removeFile(d downloads.Download, f dataFile, own string, refs *dataRefs) error {
	root, err := refs.rootFor(d, f.path)
	if err != nil {
		return err
	}
	rel, _ := filepath.Rel(root.path, f.path)
	info, err := p.checkFile(d, f, filepath.Join(root.real, rel), refs)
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
func (p *Purger) checkFile(d downloads.Download, f dataFile, real string, refs *dataRefs) (os.FileInfo, error) {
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
	if p.isLive(d, f) {
		return nil, errLive
	}
	return info, nil
}

func (p *Purger) isLive(d downloads.Download, f dataFile) bool {
	if p.streamer == nil {
		return false
	}
	if p.streamer.ActiveUses(f.path) {
		return true // maybe another torrent of the same name
	}
	hash, err := hashOf(d)
	if err != nil {
		return false
	}
	active, outside := p.streamer.LiveFiles(hash)
	return active && (f.cached || outside == nil || outside[f.path])
}
