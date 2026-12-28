package downloads

import (
	"fmt"
	"slices"
	"strings"
)

// maxTopAfter bounds AddParams.TopAfter: more torrents than any series has.
const maxTopAfter = 5000

// Dest is where a download lands: a base folder and a folder under it.
type Dest struct {
	Base   string `json:"destBase"`
	Subdir string `json:"destSubdir"`
}

// DestConflictError refuses new files of a torrent whose rows go to several
// folders, none of them the one asked for: only the owner can tell which.
type DestConflictError struct{ Dests []Dest }

func (e *DestConflictError) Error() string {
	return fmt.Sprintf("this torrent already downloads to %d folders; choose one of them", len(e.Dests))
}

// onlyNewOptions fits an OnlyNewFiles request to the rows the owner has: the
// torrent keeps its priority, its place in the queue and its folder.
func (l *lockedRows) onlyNewOptions(p *AddParams) (ignored bool, err error) {
	if len(l.torrent) == 0 {
		return false, nil
	}
	ignored = p.asksForPlace()
	p.Priority, p.QueueTop = "", false
	return ignored, l.keepDestination(p)
}

// keepDestination sends the new files where the torrent's rows go; only among
// finished ones may the owner choose.
func (l *lockedRows) keepDestination(p *AddParams) error {
	have := l.folders()
	asked := Dest{p.DestBase, p.DestSubdir}
	leftOut := len(have) > 1 && asked == Dest{} && !p.DestChosen
	if slices.Contains(have, asked) && !leftOut {
		return nil
	}
	if len(have) > 1 {
		return &DestConflictError{Dests: have}
	}
	p.DestBase, p.DestSubdir = have[0].Base, have[0].Subdir
	if p.AllowDest == nil {
		return nil
	}
	return p.AllowDest(p.DestBase, p.DestSubdir)
}

// openStatuses are those of a torrent the worker writes, or will write, to one
// folder: the one of its first row that is running, else of the next to run.
var openStatuses = []string{StatusDownloading, StatusMoving, StatusQueued, StatusPaused}

// folders lists where new files of the torrent may go.
func (l *lockedRows) folders() []Dest {
	for _, status := range openStatuses {
		for _, row := range l.torrent {
			if row.Status == status && !row.Archived() {
				return []Dest{{row.DestBase, row.DestSubdir}}
			}
		}
	}
	var all []Dest
	for _, row := range l.torrent {
		if d := (Dest{row.DestBase, row.DestSubdir}); !slices.Contains(all, d) {
			all = append(all, d)
		}
	}
	return all
}

// overtakes leaves out of the waiting rows those of the given torrents.
func (l *lockedRows) overtakes(after []string) {
	l.waiting = slices.DeleteFunc(l.waiting, func(d *Download) bool {
		return slices.ContainsFunc(after, func(h string) bool { return strings.EqualFold(h, d.InfoHash) })
	})
}

func (p AddParams) asksForPlace() bool { return p.Priority != "" || p.QueueTop }

func (p AddParams) validTopAfter() bool {
	return len(p.TopAfter) == 0 || (p.QueueTop && len(p.TopAfter) <= maxTopAfter)
}

func (p AddParams) validateOnlyNewFiles() error {
	if p.UpLimit != nil || p.DownLimit != nil {
		return InvalidAddError("onlyNew cannot change torrent rate limits")
	}
	for _, f := range p.Files {
		if f.Index < 0 && len(p.Files) != 1 {
			return InvalidAddError("onlyNew requires an auto or whole-torrent selection to be the sole file")
		}
	}
	return nil
}

// missingFiles runs after lockForAdd has serialized additions and taken
// every row for this owner and hash. Never mutate the caller's slice.
func (l *lockedRows) missingFiles(files []AddFile) []AddFile {
	if len(l.torrent) > 0 && files[0].Index < 0 {
		return nil
	}
	seen := make(map[int]bool, len(l.torrent)+len(files))
	for _, row := range l.torrent {
		if row.FileIndex < 0 {
			return nil
		}
		seen[row.FileIndex] = true
	}
	out := make([]AddFile, 0, len(files))
	for _, f := range files {
		if !seen[f.Index] {
			seen[f.Index] = true
			out = append(out, f)
		}
	}
	return out
}
