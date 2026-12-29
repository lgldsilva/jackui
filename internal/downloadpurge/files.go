package downloadpurge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// filesOf is dataFiles for the rows whose files are their own.
func (p *Purger) filesOf(d downloads.Download, refs *dataRefs) (files []dataFile, own string, err error) {
	if d.KeepSeeding || d.Linked || (d.Archived() && !refs.archived) {
		return nil, "", errNotOwnCopy
	}
	return p.dataFiles(d, refs)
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
	index := meta.resolve(d.FileIndex)
	if index == downloads.FileIndexAuto {
		return nil, "", errUnresolved
	}
	files = append(meta.filesIn(folder{own, true}, index), meta.cachedFiles(p.dataDir, index)...)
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
	index, recorded := meta.resolve(d.FileIndex), own != ""
	if meta != nil && index >= 0 && meta.files[index].Pad {
		return nil, "", errNotOurs
	}
	info, err := refs.roots.lstat(path)
	switch {
	case err != nil && !missing(err):
		return nil, "", err
	case err != nil || !info.IsDir():
		if refs.roots.inCache(path) {
			return p.finishedInCache(meta, index, path)
		}
		if !recorded {
			own = renamedFolder(path)
		}
		f := dataFile{path: path, hash: strings.ToLower(d.InfoHash), index: index, size: meta.sizeOf(d), recorded: recorded, home: own}
		return append(withPart(nil, f), refs.neighbourParts(d, meta)...), own, nil
	case !d.IsWholeTorrent():
		return nil, "", errNotPlaced
	case meta == nil:
		return nil, "", errNoMetainfo
	}
	if refs.roots.inCache(path) {
		return p.finishedInCache(meta, index, path)
	}
	if own == "" && filepath.Base(path) == downloads.TorrentFolder(meta.name) {
		own = path
	}
	return meta.filesIn(folder{path, recorded}, d.FileIndex), own, nil
}

// finishedInCache lists what a finished row has at path, a file or a folder of the
// piece cache, which must be where the torrent's layout has it.
func (p *Purger) finishedInCache(meta *torrentMeta, index int, path string) (files []dataFile, own string, err error) {
	if meta == nil {
		return nil, "", errNoMetainfo
	}
	for _, f := range meta.cachedFiles(p.dataDir, index) {
		if whole := strings.TrimSuffix(f.path, partSuffix); whole == path || within(whole, path) {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return nil, "", errNotPlaced
	}
	if path == filepath.Join(filepath.Clean(p.dataDir), meta.name) {
		own = path
	}
	return files, own, nil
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

// checkFile returns f's file, whose real path is real, or why it must stay.
func (p *Purger) checkFile(d downloads.Download, f dataFile, real string, refs *dataRefs) (os.FileInfo, error) {
	if err := refs.drive.holds(f.path, real); err != nil {
		return nil, err
	}
	info, err := refs.roots.lstat(real)
	switch {
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, errThroughSymlink
	case !f.part && f.size >= 0 && info.Size() != f.size:
		return nil, errOtherFile
	}
	if parent, err := refs.roots.resolve(filepath.Dir(real)); errors.Is(err, boundedfs.ErrTimeout) {
		return nil, err
	} else if err != nil || parent != filepath.Dir(real) {
		return nil, errThroughSymlink
	}
	if err := refs.protected(f, real); err != nil {
		return nil, err
	}
	if id := refs.claimed(d, f); id != 0 {
		return nil, inUseBy(id)
	}
	if err := refs.usedBy(f, real, info); err != nil {
		return nil, err
	}
	if refs.favorite[favoriteKey(d)] && (f.cached || refs.roots.inCache(real)) {
		return nil, errFavorite
	}
	if p.isLive(d, f, refs.roots.cacheName(real)) {
		return nil, errLive
	}
	return info, nil
}

// isLive also asks about inCache, the name f has in the cache, if any.
func (p *Purger) isLive(d downloads.Download, f dataFile, inCache string) bool {
	if p.streamer == nil {
		return false
	}
	if p.streamer.ActiveUses(f.path) || (inCache != "" && p.streamer.ActiveUses(inCache)) {
		return true // maybe another torrent of the same name
	}
	hash, err := hashOf(d)
	if err != nil {
		return false
	}
	active, outside := p.streamer.LiveFiles(hash)
	return active && (f.cached || outside == nil || outside[f.path])
}
