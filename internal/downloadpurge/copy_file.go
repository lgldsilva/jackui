package downloadpurge

import (
	"os"
	"strings"
	"syscall"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/mountcheck"
)

// copyFile is one of the two files, by every name it is known to have.
type copyFile struct {
	Copy
	real   string // Path without symlinks
	names  []string
	owners map[int]downloads.Download // finished rows it belongs to
}

// namesOf lists the paths a file has in this process: a bind mount shows the same
// one under another folder, which may be a download's or the cache. A variable only
// because a test cannot mount.
var namesOf = func(resolved string) ([]string, error) {
	f, err := os.Open(resolved) //nolint:gosec // the caller read this file
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	id, err := mountcheck.MountID(f)
	if err != nil {
		return nil, err
	}
	table, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer func() { _ = table.Close() }()
	mounts, err := mountcheck.Parse(table)
	if err != nil {
		return nil, err
	}
	return mountcheck.Aliases(mounts, id, resolved)
}

// free returns why something else may need the file. spare tells the rows that do
// not count; the torrents of those must not be running either.
func (f *copyFile) free(p *Purger, refs *dataRefs, spare func(downloads.Download) bool) error {
	info, err := refs.roots.lstat(f.real)
	switch {
	case err != nil:
		return err
	case !unchanged(info, f.Info):
		return errReplaced
	case links(info) != 1:
		return errHardLink // whose other name it is, nothing tells
	}
	f.owners = map[int]downloads.Download{}
	refs.spare = func(d downloads.Download) bool {
		if spare(d) {
			f.owners[d.ID] = d
		}
		return spare(d)
	}
	defer func() { refs.spare = nil }()
	for _, name := range f.names {
		if err := f.unusedAs(name, info, p, refs); err != nil {
			return err
		}
	}
	return f.idle(p, refs)
}

func links(info os.FileInfo) uint64 {
	st, _ := info.Sys().(*syscall.Stat_t)
	if st == nil {
		return 0
	}
	return uint64(st.Nlink) //nolint:unconvert // Nlink is not uint64 everywhere
}

func (f *copyFile) unusedAs(name string, info os.FileInfo, p *Purger, refs *dataRefs) error {
	resolved, err := refs.roots.resolveAny(name)
	if err != nil {
		return err
	}
	if err := refs.drive.holds(name, resolved); err != nil {
		return err
	}
	file := dataFile{path: name, index: downloads.FileIndexWholeTorrent}
	if err := refs.usedBy(file, resolved, info); err != nil {
		return err
	}
	if p.streamer != nil && p.streamer.MayOpen(name) {
		return errLive
	}
	if p.isLive(downloads.Download{}, file, refs.roots.cacheName(resolved)) {
		return errLive
	}
	return nil
}

// idle returns why one of the file's own torrents still needs it.
func (f *copyFile) idle(p *Purger, refs *dataRefs) (err error) {
	for _, d := range f.owners {
		hash := strings.ToLower(d.InfoHash)
		if refs.publishing[hash], err = p.store.PublishingFiles(refs.reads(), hash); err != nil {
			return err
		}
		for _, name := range f.names {
			file := dataFile{path: name, hash: hash, index: refs.metainfo(d).resolve(d.FileIndex)}
			if err := refs.published(file); err != nil {
				return err
			}
			if id := refs.claimed(d, file); id != 0 {
				return inUseBy(id)
			}
		}
		// The torrent may read the file by a name with a symlink, not in names: as good
		// as in the cache, any file of a running one is in use.
		if p.isLive(d, dataFile{path: d.FilePath, cached: true}, "") {
			return errLive
		}
	}
	return nil
}

// outlives returns an error unless the file is proven to be outside the piece cache,
// where it would be evicted later.
func (f *copyFile) outlives(refs *dataRefs) error {
	cache := refs.roots.cache.path
	if cache == "" {
		return nil
	}
	if _, err := refs.roots.stat(cache); err != nil && !missing(err) {
		return errCacheOnly
	}
	for _, name := range f.names {
		if refs.roots.cacheName(name) != "" {
			return errCacheOnly
		}
	}
	return nil
}
