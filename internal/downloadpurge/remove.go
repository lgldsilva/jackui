package downloadpurge

import (
	"fmt"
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

// RemoveOwned removes the rows of owner among ids, then their files. All rows of a
// torrent belong in one call, or the ones left out keep the files they share. The
// rows go first: a crash in between leaves files without a row, never a row whose
// files are gone, and the report counts only what was unlinked.
func (p *Purger) RemoveOwned(owner int, ids []int) (Report, error) {
	rep := Report{Failed: []int{}, Skipped: []int{}, Torrents: []Torrent{}}
	wanted := make(map[int]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	rep.Total = len(wanted)
	// What remains decides which files go: every row must be readable first.
	all, err := p.store.ListAllStrict(callCtx())
	if err != nil {
		return rep, fmt.Errorf("list downloads: %w", err)
	}
	mine := func(d downloads.Download) bool { return wanted[d.ID] && d.UserID == owner }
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
	for _, id := range ids {
		if wanted[id] {
			rep.Skipped = append(rep.Skipped, id)
			delete(wanted, id)
		}
	}
	rep.Deleted, rep.RowErr = len(removed), err
	if len(removed) > 0 {
		rep.Results = p.Purge(removed, remaining)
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
