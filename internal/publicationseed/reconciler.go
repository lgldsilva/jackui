// Package publicationseed keeps seeding, on the PRIMARY node, the torrents of
// direct Drive publications whose owner asked for it: the published copy is
// read back from the destination's Drive folder, mounted on the primary at
// the destination's seed_path, through completed keep_seeding downloads rows
// (the streamer's relocated seed storage verifies and seeds it in place).
// A multi-file pack seeds only once EVERY file with content (packShape) is
// verified and present on the mount (one per-file row, distinct mount paths — a pack published as a
// folder keeps the torrent's layout under <seed_path>/<remote_dir>): a
// boundary piece reads across files, so a partial pack would verify against
// the cache copy instead of the Drive copy. A linked pack must STAY whole: a
// file leaving it (request withdrawn, row removed or stopped) undoes the
// siblings' links too, their requests kept, so the pack re-links as one; an
// archived file parks the whole pack (pack_links.go).
package publicationseed

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
)

const (
	// DefaultInterval is the reconcile period.
	DefaultInterval = time.Minute
	// activateTimeout bounds a metadata resolve or a torrent activation.
	activateTimeout = 90 * time.Second
	// resolveBackoff spaces the metadata resolves of a torrent that failed.
	resolveBackoff = 10 * time.Minute
)

// Candidate is a verified direct publication asked to seed, not linked yet,
// whose destination is enabled and has a seed_path.
type Candidate struct {
	AccountID, LogicalID string
	IntentID             string
	OwnerID              int64
	SourcePath           string
	DisplayName          string
	// RemoteDir is the intent's folder path under the destination ("" for
	// a file published into the destination folder itself).
	RemoteDir   string
	ContentSize int64
	SeedPath    string
	SeedError   string
	// NoGrant: the owner no longer holds the destination grant.
	NoGrant bool
}

// Link is an intent linked to the downloads row it seeds through.
type Link struct {
	IntentID   string
	OwnerID    int64
	SourcePath string
	Requested  bool
	DownloadID int64
	SeedError  string
	// Archived: the owner archived the publication. Its seed is parked
	// (stopped, row and request kept) until unarchived.
	Archived bool
	// Destination identifies the intent's Drive destination: a pack is
	// judged whole per destination.
	Destination string
	// NoGrant: the owner no longer holds the destination grant; the seed is
	// parked until it comes back.
	NoGrant bool
}

// Intents is the reconciler's view of publication_intents.
type Intents interface {
	// Pending lists up to maxBatch candidates: healthy ones first, then the
	// refused ones rotating by intent id after the cursor `after`.
	Pending(ctx context.Context, after string) ([]Candidate, error)
	// PendingTorrent lists one owner's pending candidates of one torrent
	// (a pack the Pending batch cut short).
	PendingTorrent(ctx context.Context, infoHash string, scope Candidate) ([]Candidate, error)
	Linked(ctx context.Context) ([]Link, error)
	// SetError records why a requested intent is not seeding ("" = healthy).
	SetError(ctx context.Context, intentID, reason string) error
	// Link records downloadID unless the request was withdrawn meanwhile
	// (false).
	Link(ctx context.Context, intentID string, downloadID int64) (bool, error)
	// Unlink clears the link of a withdrawn request.
	Unlink(ctx context.Context, intentID string, downloadID int64) error
	// Forget clears the link AND the request (the user removed or stopped
	// the seed's row) and records why.
	Forget(ctx context.Context, intentID string, downloadID int64, reason string) error
	// MarkUnseedable sets reason on unlinked requests whose destination is
	// no longer enabled with a seed_path.
	MarkUnseedable(ctx context.Context, reason string) error
	// OrphanSeeds lists the keep_seeding rows no intent links (past a grace
	// period covering a row being created and linked).
	OrphanSeeds(ctx context.Context) ([]downloads.Download, error)
	// SeedRoots lists every destination seed_path (disabled ones too: their
	// linked seeds still read the mount).
	SeedRoots(ctx context.Context) ([]string, error)
}

// RootSetter receives the seed roots whose stats must be bounded
// (boundedfs.DriveMounts).
type RootSetter interface{ SetRoots(roots []string) }

// Downloads is the subset of downloads.Store the reconciler uses.
type Downloads interface {
	CreateSeedingFromFile(ctx context.Context, d downloads.Download) (*downloads.Download, error)
	Get(ctx context.Context, userID, id int) (*downloads.Download, error)
	GetByKey(ctx context.Context, userID int, infoHash string, fileIndex int) (*downloads.Download, error)
	DeleteScoped(ctx context.Context, userID, id int, isAdmin bool) (*downloads.Download, error)
	OtherCompletedRowExcept(ctx context.Context, infoHash string, exceptIDs []int64) (bool, error)
}

// Seeder is the subset of streamer.Streamer the reconciler uses.
type Seeder interface {
	PinSeed(metainfo.Hash)
	UnpinSeed(metainfo.Hash)
	Drop(metainfo.Hash)
	DropSeed(metainfo.Hash) error
	EnsureActive(ctx context.Context, magnet string) (metainfo.Hash, error)
	ResolveMetainfo(ctx context.Context, magnet string) (metainfo.Hash, error)
	CachedFileLengths(metainfo.Hash) ([]int64, bool)
	IsRelocated(metainfo.Hash) bool
	IsSeedPinned(metainfo.Hash) bool
	MatchesSeedTrackerCached(metainfo.Hash) bool
	// TrackerRefused: the torrent runs, but the seed-trackers turn down the
	// .torrent owner seeds it with.
	TrackerRefused(hash metainfo.Hash, owner int64) bool
	TwinPaths(wanted map[metainfo.Hash][]int64) map[metainfo.Hash]map[string]int64
	WithdrawTwin(metainfo.Hash)
	// SyncTwins runs the replacement .torrent files of the seeds wanted now,
	// by torrent, with their owners, and stops the others.
	SyncTwins(map[metainfo.Hash][]int64)
}

// Locker makes one reconciler act at a time across nodes (two primaries
// overlap during a start-first rollout).
type Locker interface {
	// TryLock takes the lock without waiting; release is set when ok.
	TryLock(ctx context.Context) (release func(), ok bool, err error)
}

// Reconciler links seed requests to seeding downloads rows, keeps them
// active and undoes them.
type Reconciler struct {
	Announce  func(context.Context) error
	Intents   Intents
	Downloads Downloads
	Seeder    Seeder
	// Lock, when set, must be held for a tick to run.
	Lock Locker
	// Roots, when set, gets the seed roots every tick.
	Roots RootSetter
	// Allowed, when set, asks the access policy whether the owner may still
	// publish to Drive, every tick: before a request is linked (it may have
	// waited long after the owner asked) and while its seed runs.
	Allowed func(ctx context.Context, owner int64) (bool, error)
	// Stall, when set, warns the owners of seeds stopped for hours.
	Stall *StallWatch
	// Interval defaults to DefaultInterval; StatTimeout to
	// boundedfs.DefaultTimeout.
	Interval    time.Duration
	StatTimeout time.Duration

	once       sync.Once
	fs         *boundedfs.FS
	now        func() time.Time
	wg         sync.WaitGroup
	mu         sync.Mutex
	activating map[metainfo.Hash]bool
	resolving  map[metainfo.Hash]bool
	retryAt    map[metainfo.Hash]time.Time
	// parked holds the torrents this process stopped for an archived link,
	// so the stop runs once and not every tick.
	parked  map[metainfo.Hash]bool
	refused map[string]bool // intents whose owner was last told no
	// errCursor: where the next tick resumes the refused candidates (only
	// the ticking goroutine touches it, under the reconcile lock).
	errCursor string
}

func (r *Reconciler) init() {
	r.once.Do(func() {
		r.fs = boundedfs.New(r.StatTimeout)
		if r.now == nil {
			r.now = time.Now
		}
		r.activating = map[metainfo.Hash]bool{}
		r.resolving = map[metainfo.Hash]bool{}
		r.retryAt = map[metainfo.Hash]time.Time{}
		r.parked = map[metainfo.Hash]bool{}
	})
}

// Run reconciles once at start and then every Interval until ctx ends; it
// waits for the background work it started before returning.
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

// Tick runs one pass under the lock: the existing links (withdrawn
// requests, removed seeds, health), the orphan rows, then the pending
// requests. Metadata resolves and activations it starts run in the
// background (local to this node's streamer) and outlive the lock.
func (r *Reconciler) Tick(ctx context.Context) {
	r.init()
	r.publishRoots(ctx)
	if r.Lock != nil {
		release, ok, err := r.Lock.TryLock(ctx)
		if err != nil {
			slog.Error("publicationseed: take the reconcile lock", "err", err)
			return
		}
		if !ok {
			slog.Debug("publicationseed: another node is reconciling")
			return
		}
		defer release()
	}
	if r.Announce != nil {
		if err := r.Announce(ctx); err != nil {
			slog.Warn("publicationseed: report seed worker", "err", err)
		}
	}
	r.tick(ctx)
}

// publishRoots refreshes the paths whose stats are bounded on this node
// (the streamer reads the mounts whether or not this node holds the lock).
func (r *Reconciler) publishRoots(ctx context.Context) {
	if r.Roots == nil {
		return
	}
	roots, err := r.Intents.SeedRoots(ctx)
	if err != nil {
		slog.Error("publicationseed: list seed roots", "err", err)
		return
	}
	r.Roots.SetRoots(roots)
}

func (r *Reconciler) tick(ctx context.Context) {
	if err := r.Intents.MarkUnseedable(ctx, errNotSeedable.Error()); err != nil {
		slog.Error("publicationseed: mark unseedable requests", "err", err)
	}
	owners := map[int64]error{}
	if links, err := r.Intents.Linked(ctx); err != nil {
		slog.Error("publicationseed: list linked seeds", "err", err)
	} else {
		r.reconcileLinks(ctx, links, owners)
	}
	r.seedPending(ctx, owners)
	if r.Stall != nil && ctx.Err() == nil {
		r.Stall.check(ctx, r.now(), r.Seeder.MatchesSeedTrackerCached)
	}
}

// seedPending links the requests waiting to seed, a group at a time.
func (r *Reconciler) seedPending(ctx context.Context, owners map[int64]error) {
	pending, err := r.Intents.Pending(ctx, r.errCursor)
	if err != nil {
		slog.Error("publicationseed: list pending seeds", "err", err)
		return
	}
	r.errCursor = nextCursor(pending, r.errCursor)
	mounts := map[string]error{}
	truncated := len(pending) >= maxBatch
	for _, group := range groupCandidates(pending) {
		if ctx.Err() != nil {
			return
		}
		if err := r.ownerAllowed(ctx, group[0].OwnerID, owners); err != nil {
			for _, c := range group {
				r.setError(ctx, c.IntentID, c.SeedError, err.Error())
			}
			continue
		}
		if truncated {
			group = r.completeGroup(ctx, group)
		}
		if group = r.granted(ctx, group); len(group) > 0 {
			r.seedGroup(ctx, group, mounts)
		}
	}
}

const trackerBlocked = "seeding is turned off for this tracker in the settings"

func (r *Reconciler) trackerDenied(source string) bool {
	h, _, err := parseSource(source)
	if err != nil {
		return false
	}
	_, known := r.shapeOf(h)
	return known && !r.Seeder.MatchesSeedTrackerCached(h)
}

// seedGroup routes one (hash, owner, seed_path) group and records each
// candidate's refusal on its own intent: a lone candidate of a known
// multi-file torrent is an incomplete pack (seedPack reports it as such),
// a multi-candidate group of a single-file torrent seeds each intent on
// the single-file path with its own error, everything else is a pack.
func (r *Reconciler) seedGroup(ctx context.Context, group []Candidate, mounts map[string]error) {
	if r.trackerDenied(group[0].SourcePath) {
		for _, c := range group {
			r.setError(ctx, c.IntentID, c.SeedError, trackerBlocked)
		}
		return
	}
	if len(group) > 1 {
		if n, ok := r.cachedFileCount(group[0].SourcePath); ok && n == 1 {
			for _, c := range group {
				r.seedSingle(ctx, c, mounts)
			}
			return
		}
		r.seedPackOrReport(ctx, group, mounts)
		return
	}
	c := group[0]
	if n, ok := r.cachedFileCount(c.SourcePath); ok && n > 1 {
		r.seedPackOrReport(ctx, group, mounts)
		return
	}
	r.seedSingle(ctx, c, mounts)
}

// cachedFileCount reports the cached metainfo's file count for a source
// path: unparseable sources and unknown metainfo both report not-ok, so
// routing falls through to the path that reports the precise refusal.
func (r *Reconciler) cachedFileCount(sourcePath string) (int, bool) {
	hash, _, err := parseSource(sourcePath)
	if err != nil {
		return 0, false
	}
	shape, ok := r.shapeOf(hash)
	return len(shape), ok
}

// seedSingle seeds one candidate on the single-file path, recording its
// refusal on its own intent.
func (r *Reconciler) seedSingle(ctx context.Context, c Candidate, mounts map[string]error) {
	if err := r.seed(ctx, c, mounts); err != nil {
		r.setError(ctx, c.IntentID, c.SeedError, err.Error())
	}
}

// seedPackOrReport seeds a pack, recording its refusal on every intent of
// the group. The empty files' intents take no part in it.
func (r *Reconciler) seedPackOrReport(ctx context.Context, group []Candidate, mounts map[string]error) {
	if group = r.withoutEmpty(ctx, group); len(group) == 0 {
		return
	}
	if err := r.seedPack(ctx, group, mounts); err != nil {
		for _, c := range group {
			r.setError(ctx, c.IntentID, c.SeedError, err.Error())
		}
	}
}

// ownerAllowed is nil when the access policy still lets owner publish; it asks
// once per owner and tick.
func (r *Reconciler) ownerAllowed(ctx context.Context, owner int64, seen map[int64]error) error {
	if r.Allowed == nil {
		return nil
	}
	if answer, ok := seen[owner]; ok {
		return answer
	}
	allowed, err := r.Allowed(ctx, owner)
	switch {
	case err != nil:
		slog.Warn("publicationseed: ask the access policy", "owner", owner, "err", err)
		err = errPermissionUnknown
	case !allowed:
		err = errNotAllowed
	}
	seen[owner] = err
	return err
}

// granted keeps the candidates whose owner still holds the destination grant,
// recording the refusal on the others.
func (r *Reconciler) granted(ctx context.Context, group []Candidate) []Candidate {
	kept := group[:0:0]
	for _, c := range group {
		if c.NoGrant {
			r.setError(ctx, c.IntentID, c.SeedError, errNotAllowed.Error())
			continue
		}
		kept = append(kept, c)
	}
	return kept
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
