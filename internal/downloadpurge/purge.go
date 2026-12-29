// Package downloadpurge deletes download rows together with the torrent's own
// files. Whoever removes them (the web UI, an *arr over RPC) goes through it, so
// one set of checks decides which files may go.
package downloadpurge

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// DropWait bounds how long a removal waits for a download that was starting when
// its row went: the init gives up its protection of the torrent within moments.
const DropWait = 2 * time.Second

// Remover is the part of the downloads worker a removal needs: tear down a
// deleted row's in-memory state, eviction protection and torrent.
type Remover interface {
	Remove(id int, infoHash string)
}

// MoveLister tells what the running and queued file moves of this process touch,
// whoever asked for them: most kinds leave no trace in the database.
type MoveLister interface {
	MovingPaths() []string
	// Freeze keeps new ones waiting until release is called.
	Freeze() (release func())
}

// Config is what a Purger works on. The folders may be empty.
type Config struct {
	Store       *downloads.Store
	Streamer    *streamer.Streamer // nil: no torrent runs here
	DataDir     string             // piece cache
	DownloadDir string
	SharedDir   string
	PerUser     bool       // the children of DownloadDir are users' folders
	Remover     Remover    // nil: no worker runs here
	Moves       MoveLister // nil: no moves run here
}

// Purger removes rows and their files.
type Purger struct {
	store                           *downloads.Store
	streamer                        *streamer.Streamer
	dataDir, downloadDir, sharedDir string
	perUser                         bool
	remover                         Remover
	moves                           MoveLister
	renamed                         func() // a test looks at the disk halfway through a removal
}

// New returns a Purger.
func New(c Config) *Purger {
	return &Purger{store: c.Store, streamer: c.Streamer, dataDir: c.DataDir, downloadDir: c.DownloadDir, sharedDir: c.SharedDir,
		perUser: c.PerUser, remover: c.Remover, moves: c.Moves, renamed: func() { /* only tests look */ }}
}

// callTimeout bounds one store call (they are single short statements).
const callTimeout = 30 * time.Second

// callCtx is the ctx of one store call. Rows are deleted before their files, so a
// client that hangs up must not stop a removal halfway: no request ctx here.
func callCtx() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	_ = cancel // released by the timeout; there is no request to hand it back to
	return ctx
}

func hashOf(d downloads.Download) (hash metainfo.Hash, err error) {
	return hash, hash.FromHexString(d.InfoHash)
}

// DeleteRows deletes the chosen rows, stopping at the first error, and tells
// which went and which are left. A row goes as it was then, because the worker
// may have placed it since the listing; one somebody else removed first is in
// neither list, and its files stay.
func (p *Purger) DeleteRows(all []downloads.Download, chosen func(downloads.Download) bool) (removed, remaining []downloads.Download, err error) {
	return p.DeleteSelected(all, chosen, nil)
}

// DeleteSelected rechecks hash-selected RPC rows at deletion. An explicit id
// takes precedence when a request names a row both ways.
func (p *Purger) DeleteSelected(all []downloads.Download, chosen func(downloads.Download) bool, numeric map[int]bool) (removed, remaining []downloads.Download, err error) {
	for _, d := range all {
		if err != nil || !chosen(d) {
			remaining = append(remaining, d)
			continue
		}
		var row *downloads.Download
		byHash := numeric != nil && !numeric[d.ID]
		if byHash {
			row, err = p.store.DeleteArrByHash(callCtx(), d)
		} else {
			row, err = p.store.DeleteScoped(callCtx(), d.UserID, d.ID, false)
		}
		switch {
		case err != nil:
			remaining = append(remaining, d)
		case row != nil:
			removed = append(removed, *row)
		case byHash:
			remaining = append(remaining, d)
		}
	}
	return removed, remaining, err
}

// Purge stops the torrents of rows already deleted and removes their files,
// except what remaining (every other row, of any user, read with ListAllStrict),
// a live torrent, a move or a publication uses, and what their content does not
// prove to be the torrent's. It looks once, within the call: whatever is in use
// then, or written later, stays on disk, because nothing would prove afterwards
// that the files are still the removed download's.
//
// It is the RPC's side: files of archived rows, and any outside the download roots,
// stay, and no user's permissions are asked for.
func (p *Purger) Purge(rows, remaining []downloads.Download) []Result {
	return p.purge(rows, p.newDataRefs(remaining))
}

func (p *Purger) purge(rows []downloads.Download, refs *dataRefs) []Result {
	refs.readRecords(rows)
	p.stopTorrents(rows, refs)
	out := make([]Result, len(rows))
	var items, empty []item
	for i, d := range rows {
		out[i].Row = d
		files, own, err := p.filesOf(d, refs)
		if err != nil {
			out[i].keep(0, err)
		}
		listed := map[string]bool{}
		for _, f := range files {
			if listed[f.path] {
				continue // also a stub beside a wanted file
			}
			listed[f.path] = true
			it := item{res: &out[i], f: f, own: own}
			if f.size == 0 {
				empty = append(empty, it) // only its siblings can prove it
			} else {
				items = append(items, it)
			}
		}
	}
	p.process(append(items, empty...), refs)
	return out
}

// stopTorrents drops the torrents no remaining row uses. The worker goes first:
// it holds the init, the move and the protection that make DropSeed refuse. For
// a torrent still in use its next tick releases the removed row instead, because
// Remove would drop a torrent it does not track (another user's seed).
func (p *Purger) stopTorrents(rows []downloads.Download, refs *dataRefs) {
	drop := make(map[metainfo.Hash]bool)
	for _, d := range rows {
		if refs.hashes[strings.ToLower(d.InfoHash)] {
			continue
		}
		if p.remover != nil {
			p.remover.Remove(d.ID, d.InfoHash)
		}
		if hash, err := hashOf(d); err == nil {
			drop[hash] = true
		}
	}
	if p.streamer == nil {
		return
	}
	deadline := time.Now().Add(DropWait)
	for hash := range drop {
		// DropSeed (not Drop): an *arr removal is explicit and the row is gone —
		// the persisted auto-seed must die with it, or resumeSeeding resurrects
		// the torrent on the next boot. A refusal shows as errLive afterwards.
		for errors.Is(p.streamer.DropSeed(hash), streamer.ErrTorrentDownloadProtected) && p.remover != nil && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
	}
}
