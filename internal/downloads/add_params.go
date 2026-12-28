package downloads

import (
	"context"
	"fmt"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// MaxTorrentLimit is the highest per-torrent rate accepted, in bytes per second
// (2,000,000 KiB/s, as qBittorrent).
const MaxTorrentLimit = 2_000_000 * 1024

// AddParams is one request to add ONE torrent, whoever makes it: the web UI,
// the Transmission RPC, a watchlist or a watched folder. An option left at its
// zero value (nil for a pointer) was not asked for: a new torrent gets the
// default and one its owner already has keeps what it had.
type AddParams struct {
	UserID           int
	InfoHash, Magnet string
	// Name labels the torrent until its metadata gives the real one.
	Name              string
	Tracker, Category string
	Source            string // SourceArr, SourceWatchlist or "" for the user
	// The destination, already checked against the ones the user may write to.
	DestBase, DestSubdir string
	// Files are the rows to create, one per file or one of the FileIndex
	// sentinels. All of them land or none does.
	Files []AddFile

	Paused bool
	// QueueTop puts the torrent before the user's other waiting torrents of the
	// same priority, never before another user's.
	QueueTop bool
	Priority string
	// SeedAfter: see Download.SeedAfter. A finished row is left as it is.
	SeedAfter *bool
	// DownLimit and UpLimit are bytes per second, 0 = no limit.
	DownLimit, UpLimit *int64

	// OnlyNew leaves an owner who already has any row of the torrent (any
	// selection or status, archived included) exactly as they were: automation
	// must not resume what they paused nor overlap what they chose.
	OnlyNew bool
	// OnlyNewFiles fills gaps in a file selection without re-adding existing
	// rows, including archived ones. A sentinel overlaps the entire selection.
	//
	// The torrent options (Priority, QueueTop) then apply only to a torrent
	// the owner has no row of: AddResult.OptionsIgnored says they did not. Its
	// new files go where the rows it has go (see keepDestination).
	OnlyNewFiles bool
	// DestChosen says an empty destination was picked among the folders the
	// torrent has, not merely left out.
	DestChosen bool
	// TopAfter are torrents QueueTop must not overtake: the ones the same
	// request already put there. Adding a series episode by episode then keeps
	// their order, whatever starts in between.
	TopAfter []string
	// AllowDest judges a destination taken from the existing rows, which the
	// caller could not check beforehand. Nil allows any.
	AllowDest func(base, subdir string) error
	// Then runs in the same transaction right after the rows are written, unless
	// OnlyNew found the torrent. An error undoes everything.
	Then AfterEnqueue
}

// AddFile is one file of the torrent to download.
type AddFile struct {
	Index int // or a FileIndex sentinel
	Path  string
	Size  int64
}

// AfterEnqueue records a caller's own bookkeeping (the watch-folder ledger)
// atomically with the first row added.
type AfterEnqueue func(ctx context.Context, tx *dbutil.Tx, row *Download) error

// WholeTorrent selects the entire torrent as one row.
func WholeTorrent() []AddFile { return []AddFile{{Index: FileIndexWholeTorrent}} }

// AddResult has every resulting row in the order of AddParams.Files.
// OnlyNewFiles omits skipped files.
type AddResult struct {
	Rows     []*Download
	Created  int // new rows
	Requeued int // rows that already existed
	// OptionsIgnored: see AddParams.OnlyNewFiles.
	OptionsIgnored bool
}

// InvalidAddError is a request Add refuses whatever the state of the queue.
type InvalidAddError string

func (e InvalidAddError) Error() string { return string(e) }

// Validate is the only place that judges the options of an add. Add calls it;
// a caller with work to do first (resolving the destination) may do so earlier.
func (p AddParams) Validate() error {
	switch {
	case p.InfoHash == "" || p.Magnet == "":
		return InvalidAddError("infoHash and magnet are required")
	case len(p.Files) == 0:
		return InvalidAddError("files must not be empty")
	case p.Priority != "" && !validPriority(p.Priority):
		return InvalidAddError(fmt.Sprintf(errInvalidPriority, p.Priority))
	case p.Paused && p.QueueTop:
		// Resuming sends a row to the end of the queue: the place would be lost.
		return InvalidAddError("a paused torrent has no place in the queue")
	}
	if len(p.TopAfter) > maxTopAfter || (len(p.TopAfter) > 0 && !p.QueueTop) {
		return InvalidAddError("invalid torrents to queue after")
	}
	if p.OnlyNewFiles {
		if err := p.validateOnlyNewFiles(); err != nil {
			return err
		}
	}
	for _, f := range p.Files {
		if f.Index < FileIndexWholeTorrent {
			return InvalidAddError(fmt.Sprintf("invalid fileIndex %d (min %d)", f.Index, FileIndexWholeTorrent))
		}
	}
	for _, limit := range []*int64{p.DownLimit, p.UpLimit} {
		if limit != nil && (*limit < 0 || *limit > MaxTorrentLimit) {
			return InvalidAddError(fmt.Sprintf("invalid rate limit %d (0 to %d bytes per second)", *limit, MaxTorrentLimit))
		}
	}
	return nil
}

// row is the new row for f, in its final state.
func (p AddParams) row(f AddFile) Download {
	d := Download{
		UserID: p.UserID, InfoHash: p.InfoHash, Magnet: p.Magnet, Name: p.Name,
		FileIndex: f.Index, FilePath: f.Path, FileSize: f.Size,
		Tracker: p.Tracker, Category: p.Category, Source: p.Source,
		DestBase: p.DestBase, DestSubdir: p.DestSubdir,
		Status: StatusQueued, Priority: PriorityNormal,
		SeedAfter: p.SeedAfter != nil && *p.SeedAfter,
	}
	if p.Paused {
		d.Status = StatusPaused
	}
	if p.Priority != "" {
		d.Priority = p.Priority
	}
	return d
}
