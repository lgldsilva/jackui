package publicationseed

import (
	"context"
	"database/sql"
	"errors"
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
	path, err := packFile(c.SeedPath, c.RemoteDir, c.DisplayName, c.ContentSize, r.fs.Lstat, map[string]error{})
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

// seedPack seeds a multi-file pack (#356): every file of the torrent with
// content (packShape) must be in this verified group with a distinct path on the mount — boundary
// pieces span files, so a partial pack cannot seed as the original torrent.
// Each file gets its own keep_seeding row (the completed-layout resolver
// prefers per-file rows), every intent links to its row, and the torrent
// activates once, after the last link. All mount files are checked before
// any row is created (packRowsUsable); a failure mid-group leaves a partial
// pack linked, which the next tick's markBrokenPacks undoes (requests kept),
// so the pack re-links whole.
func (r *Reconciler) seedPack(ctx context.Context, group []Candidate, mounts map[string]error) error {
	hash, _, err := parseSource(group[0].SourcePath)
	if err != nil {
		return err
	}
	shape, ok := r.shapeOf(hash)
	if !ok {
		r.resolveLater(ctx, hash)
		return errNoMetadata
	}
	if len(shape) == 1 {
		// Two verified intents of one single file (e.g. re-publications):
		// seed each on the single-file path.
		for _, c := range group {
			if err := r.seed(ctx, c, mounts); err != nil {
				return err
			}
		}
		return nil
	}
	group, empty := shape.split(group)
	for _, c := range empty {
		r.setError(ctx, c.IntentID, c.SeedError, errEmptyFile.Error())
	}
	if len(group) == 0 {
		return nil
	}
	if err := validatePack(group, shape); err != nil {
		return err
	}
	paths, err := r.packPaths(group, mounts)
	if err != nil {
		return err
	}
	if err := r.packRowsUsable(ctx, group, hash); err != nil {
		return err
	}
	firstRow, err := r.linkPackFiles(ctx, group, hash, paths)
	if err != nil {
		return err
	}
	if firstRow == nil {
		// A link was withdrawn mid-group: the withdrawn file's row is
		// unreferenced (orphan sweep); the linked ones form a partial pack
		// undone next tick (markBrokenPacks).
		return nil
	}
	r.activate(ctx, group[0].IntentID, group[0].SeedError, hash, firstRow)
	return nil
}

// validatePack requires every file with content of the torrent exactly once
// and distinct mount paths (folder + name) across the group.
func validatePack(group []Candidate, shape packShape) error {
	seenIdx := make([]bool, len(shape))
	seenNames := map[string]bool{}
	for _, c := range group {
		_, idx, err := parseSource(c.SourcePath)
		if err != nil {
			return err
		}
		if !shape.has(idx) || seenIdx[idx] {
			return errPackIncomplete
		}
		seenIdx[idx] = true
		rel := c.RemoteDir + "/" + c.DisplayName
		if seenNames[rel] {
			return errDuplicateSeedName
		}
		seenNames[rel] = true
	}
	if !shape.whole(group) {
		return errPackIncomplete
	}
	return nil
}

// packPaths checks every mount file of the group before any row is
// created, returning the resolved path per candidate in group order.
func (r *Reconciler) packPaths(group []Candidate, mounts map[string]error) ([]string, error) {
	if err := r.mountAlive(group[0].SeedPath, mounts); err != nil {
		return nil, err
	}
	paths := make([]string, len(group))
	dirs := map[string]error{}
	for i, c := range group {
		path, err := packFile(c.SeedPath, c.RemoteDir, c.DisplayName, c.ContentSize, r.fs.Lstat, dirs)
		if err != nil {
			return nil, err
		}
		paths[i] = path
	}
	return paths, nil
}

// packRowsUsable refuses the pack before any row is created when one of its
// files already has a row the seed cannot link to (the owner's own download,
// a stopped seed): finding it mid-group would leave a partial pack linked,
// undone next tick and re-created the tick after, forever.
func (r *Reconciler) packRowsUsable(ctx context.Context, group []Candidate, hash metainfo.Hash) error {
	for _, c := range group {
		_, idx, _ := parseSource(c.SourcePath) // validated above
		row, err := r.Downloads.GetByKey(ctx, int(c.OwnerID), hash.HexString(), idx)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			slog.Error("publicationseed: read the seed row", "intent", c.IntentID, "err", err)
			return errRecordSeed
		}
		if err := usableRow(row); err != nil {
			return err
		}
	}
	return nil
}

// linkPackFiles creates one keep_seeding row per file and links its
// intent, returning the first row for the single activation. A nil row
// with a nil error means a link was withdrawn (or failed to link)
// mid-group: seeding stops there without activating.
func (r *Reconciler) linkPackFiles(ctx context.Context, group []Candidate, hash metainfo.Hash, paths []string) (*downloads.Download, error) {
	var firstRow *downloads.Download
	for i, c := range group {
		_, idx, _ := parseSource(c.SourcePath) // validated above
		row, err := r.Downloads.CreateSeedingFromFile(ctx, downloads.Download{UserID: int(c.OwnerID), InfoHash: hash.HexString(),
			FileIndex: idx, FilePath: paths[i], FileSize: c.ContentSize, Name: c.DisplayName, Magnet: bareMagnet(hash)})
		if err != nil {
			slog.Error("publicationseed: record the seed", "intent", c.IntentID, "err", err)
			return nil, errRecordSeed
		}
		if err := usableRow(row); err != nil {
			return nil, err
		}
		linked, err := r.Intents.Link(ctx, c.IntentID, int64(row.ID))
		if err != nil || !linked {
			return nil, nil
		}
		if firstRow == nil {
			firstRow = row
		}
	}
	return firstRow, nil
}

// usableRow: a seed links only to a live kept row (the same file published
// to another destination). The owner's own download of the file is seeded
// from Downloads, never adopted; any other row is in the way — an archived
// one too (linking to it would re-activate a parked seed).
func usableRow(row *downloads.Download) error {
	switch {
	case row.Archived():
		return errArchived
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
	shape, ok := r.shapeOf(hash)
	switch {
	case !ok:
		r.resolveLater(ctx, hash)
		return errNoMetadata
	case len(shape) != 1:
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
	r.unpark(hash) // a parked torrent that runs again must be parkable again
	r.Seeder.PinSeed(hash)
	if r.claimActivation(hash) {
		r.open(ctx, intentID, current, hash, row)
	}
}

// reactivate opens a linked seed that is not running. It looks again once it
// holds the claim: the activation another file of the pack started may have
// finished since the caller looked, and must not be dropped.
func (r *Reconciler) reactivate(ctx context.Context, st linkState) {
	if !r.claimActivation(st.hash) {
		return
	}
	if r.Seeder.IsRelocated(st.hash) {
		r.releaseActivation(st.hash)
		r.setError(ctx, st.IntentID, st.SeedError, "")
		return
	}
	r.open(ctx, st.IntentID, st.SeedError, st.hash, st.row)
}

// claimActivation: one activation per torrent at a time.
func (r *Reconciler) claimActivation(hash metainfo.Hash) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.activating[hash] {
		return false
	}
	r.activating[hash] = true
	return true
}

func (r *Reconciler) releaseActivation(hash metainfo.Hash) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.activating, hash)
}

// open runs a claimed activation in the background and releases the claim.
func (r *Reconciler) open(ctx context.Context, intentID, current string, hash metainfo.Hash, row *downloads.Download) {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer r.releaseActivation(hash)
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
