package downloadpurge

import (
	"fmt"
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
	Failed   []int     `json:"failed"`  // still in the list, files untouched
	Skipped  []int     `json:"skipped"` // not the caller's, or already gone
	Torrents []Torrent `json:"torrents"`
	Results  []Result  `json:"-"` // per row, for the log
	RowErr   error     `json:"-"` // why Failed is not empty, for the log
}

// Mounts tells which folders outside the download roots the caller of one removal
// may delete from. An answer holds for one file, when it is about to go.
type Mounts interface {
	// RootOf returns the folder of the mount holding path, below which everything
	// is reached, if the caller may delete path for good.
	RootOf(path string) (root string, ok bool)
}

// Request is one removal asked for by a user.
type Request struct {
	Owner  int
	IDs    []int
	Mounts Mounts // nil: the download roots only
}

// RemoveOwned removes the torrents that Owner has among the rows IDs, whole
// (see downloads.TorrentRowIDs), then their files. The rows go first: a crash in between leaves files without a row, never a row whose
// files are gone, and the report counts only what was unlinked.
func (p *Purger) RemoveOwned(req Request) (Report, error) {
	rep := Report{Failed: []int{}, Skipped: []int{}, Torrents: []Torrent{}}
	// What remains decides which files go: every row must be readable first.
	all, err := p.store.ListAllStrict(callCtx())
	if err != nil {
		return rep, fmt.Errorf("list downloads: %w", err)
	}
	ids, err := p.store.TorrentRowIDs(callCtx(), req.Owner, req.IDs)
	if err != nil {
		return rep, fmt.Errorf("list the torrents: %w", err)
	}
	wanted := make(map[int]bool, len(ids)) // whose fate is not told yet
	for _, id := range slices.Concat(ids, req.IDs) {
		wanted[id] = true
	}
	rep.Total = len(wanted)
	mine := func(d downloads.Download) bool { return wanted[d.ID] && d.UserID == req.Owner }
	removed, remaining, err := p.DeleteRows(all, mine)
	for _, d := range remaining {
		if mine(d) {
			rep.Failed = append(rep.Failed, d.ID)
			delete(wanted, d.ID)
		}
	}
	for _, d := range removed {
		delete(wanted, d.ID)
	}
	rep.Skipped = slices.AppendSeq(rep.Skipped, maps.Keys(wanted))
	slices.Sort(rep.Skipped)
	rep.Deleted, rep.RowErr = len(removed), err
	if len(removed) > 0 {
		refs := p.newDataRefs(remaining)
		refs.mounts, refs.archived = req.Mounts, true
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
