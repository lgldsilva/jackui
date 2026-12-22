package downloads

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/diskutil"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// A download the disk cannot hold is PAUSED with the reason on its row: before
// it starts, when the destination clearly lacks the missing bytes, or when a
// chunk write fails. It is neither a stall nor an init retry: nothing changes
// until someone frees space, so the owner resumes it.

const (
	// spaceMarginMax caps the free space kept on top of the missing bytes,
	// which is otherwise 2% of them.
	spaceMarginMax = 256 << 20
	// spaceNotifyEvery spaces the notifications of one owner and destination:
	// a full disk pauses the whole queue, one torrent after the other.
	spaceNotifyEvery = 15 * time.Minute
)

// spaceGuard is the worker's free-space state. The zero value is ready.
type spaceGuard struct {
	free     func(string) (int64, bool) // test seam; nil = diskutil.BoundedUsage
	mu       sync.Mutex
	notified map[string]time.Time // "<user>:<dir>" → last notification
}

func (g *spaceGuard) freeAt(dir string) (int64, bool) {
	if g.free != nil {
		return g.free(dir)
	}
	return diskutil.BoundedUsage(dir)
}

func (g *spaceGuard) shouldNotify(userID int, dir string, now time.Time) bool {
	key := fmt.Sprintf("%d:%s", userID, dir)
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

// admitTarget runs right before a target is marked wanted. It pauses the rows
// and returns false when the destination cannot hold them; otherwise it makes
// sure the engine may write (a handle that outlived a write fault is stopped).
func (w *Worker) admitTarget(ctx context.Context, t spaceTarget) bool {
	if dir := w.writeDir(t.rows[0]); dir != "" {
		if free, short := w.spaceShort(ctx, dir, t); short {
			w.pauseForDisk(t.hash, t.rows, diskPause{dir: dir, reason: diskFullReason(dir, free, true)})
			return false
		}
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
func (w *Worker) spaceShort(ctx context.Context, dir string, t spaceTarget) (free int64, short bool) {
	if t.missing <= 0 {
		return 0, false
	}
	free, known := w.space.freeAt(dir)
	if !known || fits(free, t.missing) {
		return free, false
	}
	missing, known := w.missingOnDisk(ctx, t)
	return free, known && !fits(free, missing)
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

// onWriteFault pauses every download the failed torrent serves, whoever owns
// it: they share one handle, which can no longer write.
func (w *Worker) onWriteFault(f streamer.WriteFault) {
	select {
	case <-w.stop:
		return
	default:
	}
	active, err := w.store.ListActive(w.readCtx())
	if err != nil {
		log.Printf("downloads: write fault on %q: list active: %v", f.Name, err)
		return // the streamer retries later, and a new failure reports again
	}
	var rows []Download
	for _, d := range active {
		if parseHash(d.InfoHash) == f.Hash {
			rows = append(rows, d)
		}
	}
	w.pauseForDisk(f.Hash, rows, diskPause{dir: f.Dir, reason: w.writeFaultReason(f)})
}

func (w *Worker) writeFaultReason(f streamer.WriteFault) string {
	if errors.Is(f.Err, syscall.ENOSPC) {
		free, known := w.space.freeAt(f.Dir)
		return diskFullReason(f.Dir, free, known)
	}
	// The errno alone: the full error names internal paths of the piece store.
	msg := "storage refused the data"
	var errno syscall.Errno
	if errors.As(f.Err, &errno) {
		msg = errno.Error()
	}
	if f.Dir == "" {
		return "write error: " + msg
	}
	return fmt.Sprintf("write error on %s: %s", f.Dir, msg)
}

func diskFullReason(dir string, free int64, known bool) string {
	if !known {
		return "disk full: " + dir
	}
	return fmt.Sprintf("disk full: %s free on %s", humanBytes(free), dir)
}

func humanBytes(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v, i := float64(n), 0
	for v >= 1024 && i < len(units)-1 {
		v, i = v/1024, i+1
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}
