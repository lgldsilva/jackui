package publicationseed

import (
	"context"
	"log/slog"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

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
		return errRecordSeed
	}
	if err := usableRow(row); err != nil {
		return err
	}
	linked, err := r.Intents.Link(ctx, c.IntentID, int64(row.ID))
	if err != nil || !linked {
		// Withdrawn meanwhile (or a DB error): an unreferenced kept row is
		// removed by a later tick's orphan sweep.
		return nil
	}
	r.activate(ctx, c.IntentID, "", hash, row)
	return nil
}

// usableRow: a seed links only to a live kept row (the same file published
// to another destination). The owner's own download of the file is seeded
// from Downloads, never adopted; any other row is in the way.
func usableRow(row *downloads.Download) error {
	switch {
	case row.SeedStoppedAt != nil:
		return errExisting
	case row.KeepSeeding:
		return nil
	case row.Status == downloads.StatusCompleted:
		return errOwnDownload
	default:
		return errExisting
	}
}

// singleFileMetainfo requires this node to cache the torrent's metainfo (so
// the activation opens it on the relocated storage) with one file. Missing
// metainfo is resolved in the background (errNoMetadata until then).
func (r *Reconciler) singleFileMetainfo(ctx context.Context, hash metainfo.Hash) error {
	n, ok := r.Seeder.CachedFileCount(hash)
	switch {
	case !ok:
		r.resolveLater(ctx, hash)
		return errNoMetadata
	case n != 1:
		return errMultiFile
	}
	return nil
}

// resolveLater fetches the metainfo of hash in the background: one resolve
// per torrent at a time, and none before resolveBackoff after a failure.
func (r *Reconciler) resolveLater(ctx context.Context, hash metainfo.Hash) {
	r.mu.Lock()
	if r.resolving[hash] || r.now().Before(r.retryAt[hash]) {
		r.mu.Unlock()
		return
	}
	r.resolving[hash] = true
	r.mu.Unlock()
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		rctx, cancel := context.WithTimeout(ctx, activateTimeout)
		defer cancel()
		_, err := r.Seeder.ResolveMetainfo(rctx, bareMagnet(hash))
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.resolving, hash)
		if err != nil {
			r.retryAt[hash] = r.now().Add(resolveBackoff)
			return
		}
		delete(r.retryAt, hash)
	}()
}

// activate pins a kept seed's torrent and re-adds it in the background so
// it opens on the relocated storage reading the Drive copy; one activation
// per torrent at a time. The outcome lands in seed_error: a torrent already
// active elsewhere (a stream) keeps its handle, reported as in use and
// retried by the next ticks.
func (r *Reconciler) activate(ctx context.Context, intentID, current string, hash metainfo.Hash, row *downloads.Download) {
	r.Seeder.PinSeed(hash)
	r.mu.Lock()
	if r.activating[hash] {
		r.mu.Unlock()
		return
	}
	r.activating[hash] = true
	r.mu.Unlock()
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() { r.mu.Lock(); delete(r.activating, hash); r.mu.Unlock() }()
		// A handle opened earlier (a stream, the metainfo resolve) uses the
		// cache storage: drop it so the add picks the relocated one. A
		// handle someone is watching survives (the drop refuses).
		r.Seeder.Drop(hash)
		actx, cancel := context.WithTimeout(ctx, activateTimeout)
		defer cancel()
		reason := ""
		if _, err := r.Seeder.EnsureActive(actx, row.SeedSource()); err != nil {
			slog.Warn("publicationseed: activate the seed", "download", row.ID, "err", httpshared.SanitizeForLog(err.Error()))
			reason = errMountUnavailable.Error()
		} else if !r.Seeder.IsRelocated(hash) {
			reason = errInUse.Error()
		}
		r.setError(ctx, intentID, current, reason)
	}()
}
