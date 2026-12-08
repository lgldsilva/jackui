// Package publicationseed keeps seeding, on the PRIMARY node, the torrents of
// direct Drive publications whose owner asked for it: the published copy is
// read back from the destination's Drive folder, mounted on the primary at
// the destination's seed_path, through a completed keep_seeding downloads row
// (the streamer's relocated seed storage verifies and seeds it in place).
package publicationseed

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
)

const (
	// DefaultInterval is the reconcile period.
	DefaultInterval = time.Minute
	// activateTimeout bounds one torrent activation (metadata + storage open).
	activateTimeout = 90 * time.Second
)

// Candidate is a verified direct publication asked to seed, not linked yet,
// whose destination has a seed_path.
type Candidate struct {
	IntentID    string
	OwnerID     int64
	SourcePath  string
	DisplayName string
	ContentSize int64
	SeedPath    string
	SeedError   string
}

// Link is an intent linked to the downloads row it seeds through.
type Link struct {
	IntentID   string
	OwnerID    int64
	SourcePath string
	Requested  bool
	DownloadID int64
}

// Intents is the reconciler's view of publication_intents.
type Intents interface {
	Pending(ctx context.Context) ([]Candidate, error)
	Linked(ctx context.Context) ([]Link, error)
	SetError(ctx context.Context, intentID, reason string) error
	// Link records downloadID unless the request was withdrawn meanwhile
	// (false).
	Link(ctx context.Context, intentID string, downloadID int64) (bool, error)
	// Unlink clears the link to downloadID, and the request too when
	// clearRequest.
	Unlink(ctx context.Context, intentID string, downloadID int64, clearRequest bool) error
}

// Downloads is the subset of downloads.Store the reconciler uses.
type Downloads interface {
	CreateSeedingFromFile(ctx context.Context, d downloads.Download) (*downloads.Download, error)
	Get(ctx context.Context, userID, id int) (*downloads.Download, error)
	DeleteScoped(ctx context.Context, userID, id int, isAdmin bool) (*downloads.Download, error)
}

// Seeder is the subset of streamer.Streamer the reconciler uses.
type Seeder interface {
	PinSeed(metainfo.Hash)
	UnpinSeed(metainfo.Hash)
	Drop(metainfo.Hash)
	DropSeed(metainfo.Hash) error
	EnsureActive(ctx context.Context, magnet string) (metainfo.Hash, error)
}

// Reconciler links seed requests to seeding downloads rows and undoes them.
type Reconciler struct {
	Intents   Intents
	Downloads Downloads
	Seeder    Seeder
	// Interval defaults to DefaultInterval.
	Interval time.Duration

	wg sync.WaitGroup
}

// Run reconciles once at start and then every Interval until ctx ends; it
// waits for the activations it started before returning.
func (r *Reconciler) Run(ctx context.Context) {
	defer r.wg.Wait()
	interval := r.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		r.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick runs one reconcile pass: first the existing links (withdrawn
// requests, removed seeds), then the pending requests.
func (r *Reconciler) Tick(ctx context.Context) {
	if links, err := r.Intents.Linked(ctx); err != nil {
		slog.Error("publicationseed: list linked seeds", "err", err)
	} else {
		r.reconcileLinks(ctx, links)
	}
	pending, err := r.Intents.Pending(ctx)
	if err != nil {
		slog.Error("publicationseed: list pending seeds", "err", err)
		return
	}
	for _, c := range pending {
		if ctx.Err() != nil {
			return
		}
		r.seed(ctx, c)
	}
}

// seed links one candidate: the copy on the mount must be the published
// file, then a keep_seeding row records it and the torrent is activated.
func (r *Reconciler) seed(ctx context.Context, c Candidate) {
	hash, idx, err := parseSource(c.SourcePath)
	path := ""
	if err == nil {
		path, err = seedFile(c.SeedPath, c.DisplayName, c.ContentSize)
	}
	if err != nil {
		r.setError(ctx, c, err.Error())
		return
	}
	row, err := r.Downloads.CreateSeedingFromFile(ctx, downloads.Download{UserID: int(c.OwnerID), InfoHash: hash.HexString(),
		FileIndex: idx, FilePath: path, FileSize: c.ContentSize, Name: c.DisplayName, Magnet: "magnet:?xt=urn:btih:" + hash.HexString()})
	if err != nil {
		slog.Error("publicationseed: record the seed", "intent", c.IntentID, "err", err)
		r.setError(ctx, c, "could not record the seed")
		return
	}
	linked, err := r.Intents.Link(ctx, c.IntentID, int64(row.ID))
	if err != nil {
		slog.Error("publicationseed: link the seed", "intent", c.IntentID, "err", err)
		return
	}
	if !linked {
		r.release(ctx, c.OwnerID, row, hash, false)
		return
	}
	r.activate(ctx, hash, row)
}

// setError records why a candidate is not seeding yet, once per change.
func (r *Reconciler) setError(ctx context.Context, c Candidate, reason string) {
	if c.SeedError == reason {
		return
	}
	if err := r.Intents.SetError(ctx, c.IntentID, reason); err != nil {
		slog.Error("publicationseed: record seed error", "intent", c.IntentID, "err", err)
	}
}

// activate pins the torrent and (re)adds it, so it opens on the relocated
// storage that reads the copy. A row that is not a kept seed (the owner's
// own download of that file) is only pinned: it already has its data.
func (r *Reconciler) activate(ctx context.Context, hash metainfo.Hash, row *downloads.Download) {
	r.Seeder.PinSeed(hash)
	if !row.KeepSeeding {
		return
	}
	// A handle opened earlier (e.g. a stream) uses the cache storage; drop
	// it so the next add picks the relocated storage. Refused silently while
	// someone watches — the boot re-seed then switches it.
	r.Seeder.Drop(hash)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		actx, cancel := context.WithTimeout(ctx, activateTimeout)
		defer cancel()
		if _, err := r.Seeder.EnsureActive(actx, row.SeedSource()); err != nil {
			slog.Warn("publicationseed: activate the seed", "download", row.ID, "err", err)
		}
	}()
}
