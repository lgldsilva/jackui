package downloadpurge

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// Torrent is what became of one torrent's files.
type Torrent struct {
	InfoHash     string `json:"infoHash"`
	DeletedFiles int    `json:"deletedFiles"`
	Kept         []Kept `json:"kept"`
}

// Report is the outcome of RemoveOwned. It names no path.
type Report struct {
	Deleted  int       `json:"deleted"` // rows
	Total    int       `json:"total"`
	Skipped  []int     `json:"skipped"` // not the caller's, or already gone
	Torrents []Torrent `json:"torrents"`
	Results  []Result  `json:"-"` // per row, for the log
}

// Request is one removal asked for by a user.
type Request struct {
	Owner  int
	Folder string // the owner's folder in the download folder, with accounts on
	IDs    []int
	Rule   Rule // nil: there are no mounts
	// Selection is what the user confirmed (downloads.SelectionOf); empty: not asked.
	Selection string
	Stop      <-chan struct{} // closed to stop between two files; nil: never
}

// ErrSelectionChanged: the torrents are not what the user confirmed any more.
var ErrSelectionChanged = errors.New("the downloads changed since they were confirmed")

// Confirmed refuses rows that are not the selection; empty: any.
func Confirmed(selection string) func([]downloads.Download) error {
	return func(rows []downloads.Download) error {
		if selection != "" && selection != downloads.SelectionOf(rows) {
			return ErrSelectionChanged
		}
		return nil
	}
}

// RemoveOwned removes the torrents that Owner has among the rows IDs, whole (see
// downloads.TorrentRows), then their files. The rows go first, all or none: an
// error leaves every row and file, a crash later leaves files without a row, never
// a row whose files are gone, and the report counts only what was unlinked.
func (p *Purger) RemoveOwned(req Request) (Report, error) {
	defer HoldCopies()()
	rep := Report{Skipped: []int{}, Torrents: []Torrent{}}
	removed, remaining, err := p.store.RemoveTorrents(callCtx(), req.Owner, req.IDs, Confirmed(req.Selection))
	if err != nil {
		return rep, err
	}
	left := make(map[int]bool, len(req.IDs))
	for _, id := range req.IDs {
		left[id] = true
	}
	for _, d := range removed {
		delete(left, d.ID)
	}
	rep.Skipped = slices.AppendSeq(rep.Skipped, maps.Keys(left))
	slices.Sort(rep.Skipped)
	rep.Deleted, rep.Total = len(removed), len(removed)+len(left)
	if len(removed) > 0 {
		refs := p.newDataRefs(remaining)
		refs.ofUser, refs.archived, refs.rule, refs.folder, refs.stop = true, true, req.Rule, req.Folder, req.Stop
		rep.Results = p.purge(removed, refs)
		rep.Torrents = byTorrent(rep.Results)
	}
	return rep, nil
}

func byTorrent(results []Result) []Torrent {
	out, at := []Torrent{}, map[string]int{}
	for _, r := range results {
		hash := strings.ToLower(r.Row.InfoHash)
		i, ok := at[hash]
		if !ok {
			i, at[hash] = len(out), len(out)
			out = append(out, Torrent{InfoHash: hash, Kept: []Kept{}})
		}
		out[i].DeletedFiles += r.Deleted
		for _, k := range r.Kept {
			out[i].Kept = addKept(out[i].Kept, k)
		}
	}
	return out
}
