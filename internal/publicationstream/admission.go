package publicationstream

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/missinggo/v2/filecache"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/diskbudget"
)

// admittedConfig is what New derives from a Config before it touches the
// filesystem: the parsed metainfo, the dialable peers, the effective
// readahead, the logger and the canonical cache directory.
type admittedConfig struct {
	mi        *metainfo.MetaInfo
	info      *metainfo.Info
	peers     []torrent.PeerInfo
	readahead int64
	logger    *slog.Logger
	cacheDir  string
	swarm     *SwarmConfig  // normalized copy; nil in loopback mode
	stallIn   time.Duration // the watchdog's stall timeout
}

// admitConfig runs every check of New that depends only on cfg, in New's
// order, and creates nothing. It defaults cfg.StallTimeout in place.
func admitConfig(ctx context.Context, cfg *Config) (admittedConfig, error) {
	if ctx == nil {
		return admittedConfig{}, ErrAdmission
	}
	if len(cfg.Metainfo) == 0 || strings.TrimSpace(cfg.CacheDir) == "" || cfg.Capacity <= 0 || (len(cfg.Peers) == 0 && cfg.Swarm == nil) {
		return admittedConfig{}, fmt.Errorf("%w: metainfo, cache dir, capacity and peers (or swarm mode) are required", ErrAdmission)
	}
	swarm, err := normalizeSwarm(cfg.Swarm)
	if err != nil {
		return admittedConfig{}, err
	}
	mi, info, err := AdmitMetainfo(cfg.Metainfo)
	if err != nil {
		return admittedConfig{}, err
	}
	peers, err := parsePeers(cfg.Peers, cfg.AllowNonLoopbackPeers, swarm != nil)
	if err != nil {
		return admittedConfig{}, err
	}
	if cfg.StallTimeout <= 0 {
		cfg.StallTimeout = defaultStallTimeout
	}
	stallIn := cfg.StallTimeout
	if swarm != nil {
		// A stall is only a checkpoint in swarm mode: never let the first
		// one come after the whole swarm budget.
		stallIn = min(stallIn, swarm.StallTimeout)
	}
	if cfg.MaxRebuilds < 0 {
		return admittedConfig{}, fmt.Errorf("%w: negative MaxRebuilds", ErrAdmission)
	}
	// Capacity and Readahead are checked against the torrent's piece length,
	// known since the metainfo was parsed: strictly static, so they run
	// BEFORE anything is created, opened or re-hashed (see effectiveReadahead).
	readahead, err := effectiveReadahead(cfg.Capacity, cfg.Readahead, info.PieceLength)
	if err != nil {
		return admittedConfig{}, err
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	// CacheDir is validated BEFORE anything is created, and every later
	// operation (creation, link checks, the cache, Stats) uses this one
	// canonical path. A ".." element is refused outright: filepath.Clean
	// would rewrite it lexically while the OS resolves it through the
	// directories (and links) actually traversed, so the two could name
	// different directories.
	if hasDotDot(cfg.CacheDir) {
		return admittedConfig{}, fmt.Errorf("%w: cache dir %q contains a .. element; give the path without any .. element", ErrAdmission, cfg.CacheDir)
	}
	cacheDir, err := filepath.Abs(cfg.CacheDir)
	if err != nil {
		return admittedConfig{}, fmt.Errorf("%w: cache dir: %v", ErrAdmission, err)
	}
	return admittedConfig{mi: mi, info: info, peers: peers, readahead: readahead, logger: logger, cacheDir: cacheDir, swarm: swarm, stallIn: stallIn}, nil
}

// reserveCacheBudget takes the opt-in disk admission (nil reservation when
// cfg.Budget is nil), AFTER the lexical validation and BEFORE the first
// filesystem side effect (MkdirAll, the filecache, the client): everything
// before it ran only on the metainfo, the peers, the numbers and read-only
// Lstats. The estimate is what the cache may still allocate up to its bound
// (see Config.Budget: it is an admission estimate, not a physical quota). A
// refusal here ends New having created nothing; a taken reservation is
// released by every later error path of New and by the Source's Close.
//
// A resumed cache already occupies its allocated bytes — statfs no longer
// reports them free — so only what the cache may still allocate is charged:
// Capacity minus the bytes already allocated, measured here, read-only,
// before the reservation. Bytes that appear after this measurement were not
// charged: the cache is refused by checkCacheUnchanged if it grew.
func reserveCacheBudget(ctx context.Context, cfg Config, cacheDir string) (*diskbudget.Reservation, cacheUsage, error) {
	var usage cacheUsage
	if cfg.Budget == nil {
		return nil, usage, nil
	}
	usage, err := measureCache(cacheDir)
	if err != nil {
		return nil, usage, err
	}
	r, rerr := cfg.Budget.Reserve(ctx, budgetNamespace, max(cfg.Capacity-usage.allocated, 0))
	if rerr != nil {
		return nil, usage, fmt.Errorf("%w: disk budget: %w", ErrAdmission, rerr)
	}
	return r, usage, nil
}

// openCacheDir creates the cache directory, checks it (path and tree) before
// and after opening the filecache over it, and refuses a pre-existing cache
// above capacity.
func openCacheDir(cacheDir string, capacity int64) (*filecache.Cache, error) {
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("%w: cache dir: %v", ErrAdmission, err)
	}
	before, err := inspectCacheDir(cacheDir, true)
	if err != nil {
		return nil, err
	}
	// Links INSIDE the pre-existing tree are refused before the cache is
	// handed to the dependency: their content escapes the filecache's
	// accounting, and the storage opens pieces through them, so a piece the
	// re-hash rejects could be deleted OUTSIDE the cache. Nothing is
	// deleted here either: the tree is left exactly as found.
	if err := rejectTreeLinks(cacheDir); err != nil {
		return nil, err
	}
	fc, err := filecache.NewCache(cacheDir)
	if err != nil {
		return nil, fmt.Errorf("%w: filecache: %v", ErrAdmission, err)
	}
	fc.SetCapacity(capacity)
	// Both checks repeated once the cache is open, the directory's identity
	// compared with what was inspected: a swap observed in between is
	// refused. This does not make the checks resistant to a concurrent swap
	// (TOCTOU) — see the package doc.
	after, err := inspectCacheDir(cacheDir, true)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, after) {
		return nil, fmt.Errorf("%w: cache dir %s changed while it was being opened; refusing to use it", ErrAdmission, cacheDir)
	}
	if err := rejectTreeLinks(cacheDir); err != nil {
		return nil, err
	}
	// A pre-existing cache above the configured capacity fails closed HERE,
	// before the client starts and before any piece is re-hashed. NewCache
	// indexed the directory with no limit (Info() waits for that scan) and
	// SetCapacity only moves the limit: left alone, the oversized content would
	// be re-hashed whole and then trimmed by the next write, under the
	// verification's feet. Nothing is deleted: the directory is left exactly
	// as found for the operator to raise Capacity or remove it.
	if filled := fc.Info().Filled; filled > capacity {
		return nil, fmt.Errorf("%w: cache dir %s already holds %d bytes, above the configured capacity of %d; raise Capacity or remove the directory (nothing was deleted)", ErrAdmission, cacheDir, filled, capacity)
	}
	return fc, nil
}

// checkCacheUnchanged measures the cache again once it is open. The
// reservation was sized on the first measurement: bytes that appeared since
// were never charged, and bytes that disappeared before the coordinator's
// probe were both discounted and counted free. Any change is refused (fail
// closed; a retry measures again). On any filesystem a cache written shortly
// before can still change on its own (delayed allocation, writeback
// metadata, XFS trimming its speculative preallocation, ZFS/btrfs commits).
func checkCacheUnchanged(cacheDir string, usage cacheUsage) error {
	now, err := measureCache(cacheDir)
	if err != nil {
		return err
	}
	if now != usage {
		return fmt.Errorf("%w: cache dir %s changed from %d to %d bytes (%d to %d allocated) while it was being opened; its disk reservation no longer matches it (nothing was deleted)", ErrAdmission, cacheDir, usage.logical, now.logical, usage.allocated, now.allocated)
	}
	return nil
}

// inspectCacheComponent is one step of inspectCacheDir: it Lstats cur (a
// prefix of abs) and reports its identity, or stop=true when cur does not
// exist and all is false (what exists was inspected).
func inspectCacheComponent(abs, cur string, isLast, all bool) (fi os.FileInfo, stop bool, err error) {
	fi, err = os.Lstat(cur)
	if os.IsNotExist(err) && !all {
		// The first missing component: what exists was inspected.
		return nil, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("%w: cache dir %s: %v", ErrAdmission, abs, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, false, fmt.Errorf("%w: cache dir %s is reached through the symbolic link %s; configure a cache dir whose path has no links", ErrAdmission, abs, cur)
	}
	if !fi.IsDir() && (!isLast || all) {
		return nil, false, fmt.Errorf("%w: cache dir %s: %s is not a directory", ErrAdmission, abs, cur)
	}
	return fi, false, nil
}

// verifyCachedPiece is one piece of verifyCachedPieces: it re-hashes piece i
// when the storage reports it complete and drops it on a mismatch.
func verifyCachedPiece(ctx context.Context, ti storage.TorrentImpl, info *metainfo.Info, i int) error {
	mp := info.Piece(i)
	v1Opt := mp.V1Hash()
	v1 := v1Opt.UnwrapPtr()
	if v1 == nil {
		return fmt.Errorf("piece %d carries no v1 hash", i)
	}
	var pieceHash g.Option[[]byte]
	pieceHash.Set(v1[:])
	p := ti.PieceWithHash(mp, pieceHash)
	if c := p.Completion(); !c.Ok || !c.Complete {
		return nil
	}
	match, err := pieceMatches(ctx, p, mp.Length(), *v1)
	if err != nil {
		// Only the context ends a hash before its end (pieceMatches folds
		// every other failure into a mismatch). The piece keeps its state.
		return err
	}
	if !match {
		if err := p.MarkNotComplete(); err != nil {
			return fmt.Errorf("piece %d failed verification and could not be dropped: %w", i, err)
		}
	}
	return nil
}
