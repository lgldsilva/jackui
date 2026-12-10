package downloads

import (
	"errors"
	"io/fs"
	"log"
	"path/filepath"
	"sort"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
)

// EncryptedPurger is the optional capability of an EncryptedSink that removes
// an abandoned download's leftovers from the encrypted mount through its name
// namespace (the plaintext paths never exist on disk, so os.Remove on them
// would silently do nothing). Both refuse anything that may be someone's data.
type EncryptedPurger interface {
	// PurgePartial removes the container at the logical FILE path dst only
	// when it is unfinished (some unit never sealed). A fully sealed container
	// (it may be a library file at the same name), a legacy plaintext file, a
	// directory or a missing name stay: removed=false.
	PurgePartial(dst string) (removed bool, err error)
	// PruneEmptyDir removes the logical directory dir only when it holds
	// nothing but its own namespace metadata.
	PruneEmptyDir(dir string) (removed bool, err error)
}

// PurgeEncryptedPartial removes the unfinished containers a deleted download
// left on an encrypted mount (direct-to-destination writes). The DELETE
// handlers call it right after Remove, so the torrent is already dropped and
// no adapter handle can recreate a container under a purged name.
//
// Only THIS torrent's own files are candidates (its cached file list mapped
// under the row's frozen destination) and only unfinished containers go: the
// per-torrent directory is name-based, so it may also hold another torrent's
// library files, uploads or promotes. Directories are never removed with
// their content; only those left empty, bottom-up, inside the torrent dir.
// Completed or sealing rows, plaintext destinations, and any path another row
// still holds keep today's behaviour: a row delete touches no file.
func (w *Worker) PurgeEncryptedPartial(d Download) {
	purger, files := w.purgePlan(d)
	if purger == nil {
		return
	}
	removed := 0
	var dirs []string
	for _, f := range files {
		if w.purgeOne(purger, d, f) {
			removed++
			dirs = append(dirs, filepath.Dir(f))
		}
	}
	pruneEmptyDirs(purger, dirs, d.CompletionDest)
	if removed > 0 {
		log.Printf("downloads: #%d removed %d unfinished encrypted container(s) from the mount", d.ID, removed)
	}
}

// purgePlan returns the purger and the candidate logical files, or nil when
// the row's data must stay.
func (w *Worker) purgePlan(d Download) (EncryptedPurger, []string) {
	if !purgeableStatus(d) || w.torrentStillLoaded(d.InfoHash) {
		return nil, nil
	}
	sink, err := w.encryptedSink(d.FilePath)
	if err != nil || sink == nil {
		return nil, nil
	}
	purger, ok := sink.(EncryptedPurger)
	if !ok || w.store == nil {
		return nil, nil
	}
	if d.InfoHash != "" {
		if shared, err := w.store.OtherRowForHash(w.readCtx(), d.InfoHash, d.ID); err != nil || shared {
			return nil, nil
		}
	}
	return purger, w.torrentFiles(d)
}

// purgeOne removes one candidate unless another row holds it.
func (w *Worker) purgeOne(purger EncryptedPurger, d Download, file string) bool {
	if held, err := w.store.OtherRowCovers(w.readCtx(), file, d.ID); err != nil || held {
		return false
	}
	gone, err := purger.PurgePartial(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("downloads: #%d purge of an unfinished encrypted container failed: %v", d.ID, err)
	}
	return gone
}

// torrentFiles maps the torrent's cached file list under the row's frozen
// destination dir (the adapter's own layout: the in-torrent path without the
// torrent-name root). Without that list (or a destination), only a single-file
// row's own file is known.
func (w *Worker) torrentFiles(d Download) []string {
	var h metainfo.Hash
	var paths []string
	if w.cachedFilePaths != nil && d.CompletionDest != "" && h.FromHexString(d.InfoHash) == nil {
		paths = w.cachedFilePaths(h)
	}
	var out []string
	for _, p := range paths {
		rel := filepath.FromSlash(strings.TrimPrefix(p, d.Name+"/"))
		if filepath.IsLocal(rel) {
			out = append(out, filepath.Join(d.CompletionDest, rel))
		}
	}
	if len(out) == 0 && d.FileIndex >= 0 {
		out = []string{filepath.Clean(d.FilePath)}
	}
	return out
}

// pruneEmptyDirs removes, deepest first, the directories left empty by the
// purge, from each one up to the torrent dir itself (never above it).
func pruneEmptyDirs(purger EncryptedPurger, dirs []string, torrentDir string) {
	if torrentDir == "" || len(dirs) == 0 {
		return
	}
	top := filepath.Clean(torrentDir)
	seen := map[string]bool{}
	for _, dir := range dirs {
		for cur := filepath.Clean(dir); within(top, cur); cur = filepath.Dir(cur) {
			seen[cur] = true
		}
	}
	ordered := make([]string, 0, len(seen))
	for dir := range seen {
		ordered = append(ordered, dir)
	}
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	for _, dir := range ordered {
		_, _ = purger.PruneEmptyDir(dir) // non-empty or gone: kept, nothing to report
	}
}

// within reports whether p is top or inside it.
func within(top, p string) bool {
	rel, err := filepath.Rel(top, p)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// purgeableStatus is true for a row whose bytes are partial and its own.
func purgeableStatus(d Download) bool {
	if d.FilePath == "" || d.KeepSeeding {
		return false
	}
	return d.Status != StatusCompleted && d.Status != StatusMoving
}

// torrentStillLoaded reports whether the torrent survived Remove (a viewer
// lease or a sibling keeps it): its storage may still write the containers.
func (w *Worker) torrentStillLoaded(infoHash string) bool {
	var h metainfo.Hash
	if infoHash == "" || h.FromHexString(infoHash) != nil || w.hashLoaded == nil {
		return false
	}
	return w.hashLoaded(h)
}
