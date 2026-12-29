package downloads

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/diskutil"
)

// A download the disk cannot hold is PAUSED with the reason on its row: before
// it starts, when the destination clearly lacks the missing bytes, or when a
// chunk write fails. It is neither a stall nor an init retry: nothing changes
// until someone frees space, so the owner resumes it.

const (
	// spaceMarginMax caps the free space kept on top of the missing bytes,
	// which is otherwise 2% of them.
	spaceMarginMax = 256 << 20
	// spaceNotifyEvery spaces the notifications of one filesystem: a full disk
	// pauses the whole queue, one torrent after the other, and every
	// notification goes to the same topic.
	spaceNotifyEvery = 15 * time.Minute
)

// spaceGuard is the worker's free-space state. The zero value is ready.
type spaceGuard struct {
	free     func(string) (int64, bool) // test seam; nil = diskutil.BoundedUsage
	mu       sync.Mutex
	notified map[string]time.Time // filesystem → last notification
}

func (g *spaceGuard) freeAt(dir string) (int64, bool) {
	if g.free != nil {
		return g.free(dir)
	}
	return diskutil.BoundedUsage(dir)
}

func (g *spaceGuard) shouldNotify(dir string, now time.Time) bool {
	key := "unknown"
	if dev, ok := diskutil.BoundedDevice(dir); ok && dir != "" {
		key = fmt.Sprintf("dev:%d", dev)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if last, ok := g.notified[key]; ok && now.Sub(last) < spaceNotifyEvery {
		return false
	}
	if g.notified == nil {
		g.notified = map[string]time.Time{}
	}
	g.notified[key] = now
	return true
}

// spaceTarget is what one init is about to download: the rows it serves, the
// bytes the engine still lacks and, for the exact count, the files behind them.
type spaceTarget struct {
	hash    metainfo.Hash
	rows    []Download
	missing int64
	files   func() []*torrent.File
}

func fileTarget(hash metainfo.Hash, rows []Download, files []*torrent.File) spaceTarget {
	t := spaceTarget{hash: hash, rows: rows, files: func() []*torrent.File { return files }}
	for _, f := range files {
		t.missing += f.Length() - f.BytesCompleted()
	}
	return t
}

// memberFiles are the files the rows selected (auto-picked rows included).
func memberFiles(rows []Download, files []*torrent.File) []*torrent.File {
	seen := map[int]bool{}
	var out []*torrent.File
	for _, d := range rows {
		i := d.FileIndex
		if i < 0 || i >= len(files) {
			i = pickBestFile(files)
		}
		if i >= 0 && !seen[i] {
			seen[i] = true
			out = append(out, files[i])
		}
	}
	return out
}

// admitFiles is admitTarget for the files rows selected.
func (w *Worker) admitFiles(ctx context.Context, hash metainfo.Hash, rows []Download, files []*torrent.File) bool {
	rows = w.liveRows(ctx, rows)
	return w.admitTarget(ctx, fileTarget(hash, rows, memberFiles(rows, files)))
}

// startWhole admits a whole-torrent row and marks every PIECE wanted: anacrolix
// then schedules all files. ONE row, ONE slot. Like claimAndWant, the last look
// at the row and the marking are one step under prioMu, so a disk pause cannot
// lower the pieces in between.
func (w *Worker) startWhole(ctx context.Context, d Download, hash metainfo.Hash, t wholeTarget) bool {
	rows := []Download{d}
	if !w.admitTarget(ctx, spaceTarget{hash, rows, t.Length() - t.BytesCompleted(), t.Files}) {
		return false
	}
	w.prioMu.Lock()
	defer w.prioMu.Unlock()
	w.mu.Lock()
	live := w.initLiveLocked(ctx, d.ID)
	if live && w.ownsPendingLocked(d.ID, initGen(ctx)) {
		if w.pendingWant == nil {
			w.pendingWant = make(map[int]*torrent.File)
		}
		w.pendingWant[d.ID], w.pendingHash[d.ID] = nil, hash
	}
	w.mu.Unlock()
	if !live {
		return false
	}
	w.streamer.SetWholeWanted(hash, true)
	t.DownloadAll()
	return true
}

// admitTarget runs right before a target is marked wanted. It returns false when
// no row's init is alive any more, or when the destination cannot hold them (the
// rows are then paused). Otherwise it makes sure the engine may write: a handle
// that outlived a write fault is stopped.
func (w *Worker) admitTarget(ctx context.Context, t spaceTarget) bool {
	if len(w.liveRows(ctx, t.rows)) == 0 {
		return false
	}
	dir := w.writeDir(t.rows[0])
	if free, need, short := w.spaceShort(ctx, dir, t); short {
		// Nothing was requested for these rows yet, so only their own state
		// goes: the handle may be streaming, or seeding for someone else. One
		// this init loaded is left to the idle reaper, like any unused torrent.
		p := diskPause{dir: dir, full: true, free: free, known: true}
		w.forgetRows(w.pauseForDisk(w.liveRows(ctx, t.rows), p, func([]Download) int64 { return need }))
		// The boot protects the name of paused rows too, and nothing else would
		// release it: the reaper could never take the handle.
		if tor := w.loadedTorrent(t.hash); tor != nil {
			w.releaseProtection(tor.Name(), t.hash, -1)
		}
		return false
	}
	w.streamer.RetryWrites(t.hash)
	return true
}

// writeDir is where d's data is written: its destination, or the piece cache.
func (w *Worker) writeDir(d Download) string {
	if base := w.completionBaseDir(d); base != "" {
		return base
	}
	return w.dataDir
}

// spaceShort reports whether dir clearly cannot hold what t still lacks. An
// unknown free space never blocks. The files are only looked at when the cheap
// count says no: blocks already allocated to them (an unverified or partial
// file) are written over, so they need no new space.
func (w *Worker) spaceShort(ctx context.Context, dir string, t spaceTarget) (free, need int64, short bool) {
	if t.missing <= 0 || dir == "" {
		return 0, 0, false
	}
	free, known := w.space.freeAt(dir)
	if !known || fits(free, t.missing) {
		return free, t.missing, false
	}
	need, known = w.missingOnDisk(ctx, t)
	return free, need, known && !fits(free, need)
}

func fits(free, missing int64) bool {
	return missing <= 0 || free-min(missing/50, spaceMarginMax) >= missing
}

// missingOnDisk recounts t's missing bytes against the disk. known is false when
// the destination stopped answering or ctx ended.
func (w *Worker) missingOnDisk(ctx context.Context, t spaceTarget) (missing int64, known bool) {
	files := t.files()
	if len(files) == 0 {
		return t.missing, true
	}
	name := files[0].Torrent().Name()
	for _, f := range files {
		if ctx.Err() != nil {
			return 0, false
		}
		if strings.Contains(f.FileInfo().Attr, "p") {
			continue // padding is never stored
		}
		path, size := w.initFilePath(t.rows[0], nil, f, name)
		have := f.BytesCompleted()
		for _, p := range []string{path, path + partSuffix} {
			n, ok := diskutil.BoundedAllocated(p)
			if !ok {
				return 0, false
			}
			have = max(have, n)
		}
		missing += max(size-have, 0)
	}
	return missing, true
}
