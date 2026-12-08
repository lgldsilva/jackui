// Package publicationseed keeps seeding, on the PRIMARY node, the torrents of
// direct Drive publications whose owner asked for it: the published copy is
// read back from the destination's Drive folder, mounted on the primary at
// the destination's seed_path, through a completed keep_seeding downloads row
// (the streamer's relocated seed storage verifies and seeds it in place).
// v1 seeds single-file torrents only (the relocated storage needs file 0).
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
	// DefaultStatTimeout bounds one filesystem stat on the Drive mount.
	DefaultStatTimeout = 5 * time.Second
	// activateTimeout bounds a metadata resolve or a torrent activation.
	activateTimeout = 90 * time.Second
)

// Candidate is a verified direct publication asked to seed, not linked yet,
// whose destination is enabled and has a seed_path.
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
	SeedError  string
}

// Intents is the reconciler's view of publication_intents.
type Intents interface {
	Pending(ctx context.Context) ([]Candidate, error)
	Linked(ctx context.Context) ([]Link, error)
	// SetError records why a requested intent is not seeding ("" = healthy).
	SetError(ctx context.Context, intentID, reason string) error
	// Link records downloadID unless the request was withdrawn meanwhile
	// (false).
	Link(ctx context.Context, intentID string, downloadID int64) (bool, error)
	// Unlink clears the link to downloadID, and the request too when
	// clearRequest.
	Unlink(ctx context.Context, intentID string, downloadID int64, clearRequest bool) error
	// MarkUnseedable sets reason on unlinked requests whose destination is
	// no longer enabled with a seed_path.
	MarkUnseedable(ctx context.Context, reason string) error
}

// Downloads is the subset of downloads.Store the reconciler uses.
type Downloads interface {
	CreateSeedingFromFile(ctx context.Context, d downloads.Download) (*downloads.Download, error)
	Get(ctx context.Context, userID, id int) (*downloads.Download, error)
	DeleteScoped(ctx context.Context, userID, id int, isAdmin bool) (*downloads.Download, error)
	KeptSeeds(ctx context.Context) ([]downloads.Download, error)
}

// Seeder is the subset of streamer.Streamer the reconciler uses.
type Seeder interface {
	PinSeed(metainfo.Hash)
	UnpinSeed(metainfo.Hash)
	Drop(metainfo.Hash)
	DropSeed(metainfo.Hash) error
	EnsureActive(ctx context.Context, magnet string) (metainfo.Hash, error)
	ResolveMetainfo(ctx context.Context, magnet string) (metainfo.Hash, error)
	CachedFileCount(metainfo.Hash) (int, bool)
	IsRelocated(metainfo.Hash) bool
}

// Reconciler links seed requests to seeding downloads rows, keeps them
// active and undoes them.
type Reconciler struct {
	Intents   Intents
	Downloads Downloads
	Seeder    Seeder
	// Interval defaults to DefaultInterval; StatTimeout to DefaultStatTimeout.
	Interval    time.Duration
	StatTimeout time.Duration

	once     sync.Once
	fs       *boundedStat
	wg       sync.WaitGroup
	mu       sync.Mutex
	inflight map[metainfo.Hash]bool
}

func (r *Reconciler) init() {
	r.once.Do(func() {
		timeout := r.StatTimeout
		if timeout <= 0 {
			timeout = DefaultStatTimeout
		}
		r.fs = newBoundedStat(timeout)
		r.inflight = map[metainfo.Hash]bool{}
	})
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

// Tick runs one pass: the existing links (withdrawn requests, removed seeds,
// health), the orphan rows, then the pending requests.
func (r *Reconciler) Tick(ctx context.Context) {
	r.init()
	if err := r.Intents.MarkUnseedable(ctx, errNotSeedable.Error()); err != nil {
		slog.Error("publicationseed: mark unseedable requests", "err", err)
	}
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
	mounts := map[string]error{}
	for _, c := range pending {
		if ctx.Err() != nil {
			return
		}
		if err := r.seed(ctx, c, mounts); err != nil {
			r.setError(ctx, c.IntentID, c.SeedError, err.Error())
		}
	}
}

// mountAlive stats a destination's seed_path once per tick, bounded.
func (r *Reconciler) mountAlive(seedPath string, mounts map[string]error) error {
	if err, seen := mounts[seedPath]; seen {
		return err
	}
	st, err := r.fs.Stat(seedPath)
	if err != nil || !st.IsDir() {
		err = errMountUnavailable
	}
	mounts[seedPath] = err
	return err
}

// seed links one candidate: the copy on the mount must be the published
// file of a single-file torrent whose metainfo this node holds, then a
// keep_seeding row records it and the torrent is activated on it.
func (r *Reconciler) seed(ctx context.Context, c Candidate, mounts map[string]error) error {
	hash, idx, err := parseSource(c.SourcePath)
	if err != nil {
		return err
	}
	if err := r.mountAlive(c.SeedPath, mounts); err != nil {
		return err
	}
	path, err := seedFile(c.SeedPath, c.DisplayName, c.ContentSize, r.fs.Lstat)
	if err != nil {
		return err
	}
	if err := r.singleFileMetainfo(ctx, hash); err != nil {
		return err
	}
	row, err := r.Downloads.CreateSeedingFromFile(ctx, downloads.Download{UserID: int(c.OwnerID), InfoHash: hash.HexString(),
		FileIndex: idx, FilePath: path, FileSize: c.ContentSize, Name: c.DisplayName, Magnet: bareMagnet(hash)})
	if err != nil {
		slog.Error("publicationseed: record the seed", "intent", c.IntentID, "err", err)
		return errMountUnavailable
	}
	if row.SeedStoppedAt != nil || (!row.KeepSeeding && row.Status != downloads.StatusCompleted) {
		return errExisting
	}
	linked, err := r.Intents.Link(ctx, c.IntentID, int64(row.ID))
	if err != nil || !linked {
		// Withdrawn meanwhile (or a DB error): an unreferenced kept row is
		// removed by the next tick's orphan sweep.
		return nil
	}
	r.activate(ctx, c.IntentID, "", hash, row)
	return nil
}

// singleFileMetainfo makes sure this node caches the torrent's metainfo (so
// the activation opens it on the relocated storage) and that it has one file.
func (r *Reconciler) singleFileMetainfo(ctx context.Context, hash metainfo.Hash) error {
	rctx, cancel := context.WithTimeout(ctx, activateTimeout)
	defer cancel()
	if _, err := r.Seeder.ResolveMetainfo(rctx, bareMagnet(hash)); err != nil {
		return errNoMetadata
	}
	n, ok := r.Seeder.CachedFileCount(hash)
	if !ok {
		return errNoMetadata
	}
	if n != 1 {
		return errMultiFile
	}
	return nil
}

func bareMagnet(h metainfo.Hash) string { return "magnet:?xt=urn:btih:" + h.HexString() }

// setError records reason for an intent when it changed.
func (r *Reconciler) setError(ctx context.Context, intentID, current, reason string) {
	if current == reason {
		return
	}
	if err := r.Intents.SetError(ctx, intentID, reason); err != nil {
		slog.Error("publicationseed: record seed error", "intent", intentID, "err", err)
	}
}

// activate pins the torrent and, for a kept seed, re-adds it in the
// background so it opens on the relocated storage reading the Drive copy;
// one activation per torrent at a time. The outcome lands in seed_error.
// A row the owner downloaded himself is only pinned: it has its own data.
func (r *Reconciler) activate(ctx context.Context, intentID, current string, hash metainfo.Hash, row *downloads.Download) {
	r.Seeder.PinSeed(hash)
	if !row.KeepSeeding {
		return
	}
	r.mu.Lock()
	if r.inflight[hash] {
		r.mu.Unlock()
		return
	}
	r.inflight[hash] = true
	r.mu.Unlock()
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() { r.mu.Lock(); delete(r.inflight, hash); r.mu.Unlock() }()
		// A handle opened earlier (a stream, the metainfo resolve) uses the
		// cache storage: drop it so the add picks the relocated one.
		r.Seeder.Drop(hash)
		actx, cancel := context.WithTimeout(ctx, activateTimeout)
		defer cancel()
		reason := ""
		if _, err := r.Seeder.EnsureActive(actx, row.SeedSource()); err != nil || !r.Seeder.IsRelocated(hash) {
			slog.Warn("publicationseed: the seed is not reading the Drive copy", "download", row.ID, "err", err)
			reason = errMountUnavailable.Error()
		}
		r.setError(ctx, intentID, current, reason)
	}()
}
