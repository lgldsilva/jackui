package downloads

import (
	"errors"
	"fmt"
	"strings"
	"syscall"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// Prefixes of every reason the disk pause writes: they tell it apart from an
// error an older failure left on a paused row. Mirrored by the web banner
// (DownloadErrorBanner.tsx).
const (
	diskFullPrefix   = "disk full: "
	writeErrorPrefix = "write error"
)

// diskPause is why the disk stopped a torrent.
type diskPause struct {
	dir   string // where the engine writes; may be another account's folder
	full  bool
	free  int64
	known bool   // free is a real figure
	cause string // of a write error
}

// PausedByDisk reports whether d was paused automatically by the disk.
func (d Download) PausedByDisk() bool {
	return d.Status == StatusPaused &&
		(strings.HasPrefix(d.Error, diskFullPrefix) || strings.HasPrefix(d.Error, writeErrorPrefix))
}

// reason is the text for a row that still needs need bytes. dir is named only
// when it is that row's own destination, empty otherwise: the handle is shared,
// and its directory may carry another account's name.
func (p diskPause) reason(dir string, need int64) string {
	on := ""
	if dir != "" {
		on = " on " + dir
	}
	if !p.full {
		return writeErrorPrefix + on + ": " + p.cause
	}
	out := "no space left" + on
	if p.known {
		out = humanBytes(p.free) + " free" + on
	}
	if need > 0 {
		out += ", " + humanBytes(need) + " needed"
	}
	return diskFullPrefix + out
}

func (w *Worker) faultPause(f streamer.WriteFault) diskPause {
	p := diskPause{dir: f.Dir}
	if errors.Is(f.Err, syscall.ENOSPC) {
		p.full = true
		p.free, p.known = w.space.freeAt(f.Dir)
		return p
	}
	// The errno alone: the full error names internal paths of the piece store.
	var errno syscall.Errno
	switch {
	case f.ReadOnly:
		p.cause = "the missing data overlaps a completed file, which is read-only"
	case errors.As(f.Err, &errno):
		p.cause = errno.Error()
	default:
		p.cause = "storage refused the data"
	}
	return p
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
