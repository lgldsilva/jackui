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
	Now         func() time.Time
}

// Purger removes rows and their files.
type Purger struct {
	store                           *downloads.Store
	streamer                        *streamer.Streamer
	dataDir, downloadDir, sharedDir string
	perUser                         bool
	remover                         Remover
	moves                           MoveLister
	now                             func() time.Time
}

// New returns a Purger; a nil Now means the wall clock.
func New(c Config) *Purger {
	if c.Now == nil {
		c.Now = time.Now
	}
	return &Purger{store: c.Store, streamer: c.Streamer, dataDir: c.DataDir, downloadDir: c.DownloadDir, sharedDir: c.SharedDir,
		perUser: c.PerUser, remover: c.Remover, moves: c.Moves, now: c.Now}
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
	for _, d := range all {
		if err != nil || !chosen(d) {
			remaining = append(remaining, d)
			continue
		}
		var row *downloads.Download
		row, err = p.store.DeleteScoped(callCtx(), d.UserID, d.ID, false)
		switch {
		case err != nil:
			remaining = append(remaining, d)
		case row != nil:
			removed = append(removed, *row)
		}
	}
	return removed, remaining, err
}

// Purge stops the torrents of rows already deleted and removes their files,
// except what remaining (every other row, of any user, read with ListAllStrict),
// a live torrent or a publication uses. It looks once, within the call: whatever
// is in use then, or written later, stays on disk, because nothing would prove
// afterwards that the files are still the removed download's.
//
// Files of archived rows, and any outside the download roots, stay.
func (p *Purger) Purge(rows, remaining []downloads.Download) []Result {
	return p.purge(rows, p.newDataRefs(remaining))
}

func (p *Purger) purge(rows []downloads.Download, refs *dataRefs) []Result {
	p.stopTorrents(rows, refs)
	out := make([]Result, 0, len(rows))
	for _, d := range rows {
		out = append(out, p.removeData(d, refs))
	}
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
