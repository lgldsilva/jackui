// Package publicationstream reads one file of a torrent sequentially through a
// bounded on-disk LRU cache and exposes it as a publicationintent.StreamingStager,
// so bytes flow peers → bounded cache → upload provider without ever holding
// the whole file locally. It is the production-shaped successor of the
// /tmp/poc-torrent-stream-upload loopback PoC and keeps its lessons:
//
//   - The cache accounting (filecache Filled) never exceeds Capacity, but the
//     cache DIRECTORY is not hard-capped: pieces in flight and the lazy LRU trim
//     can push it a little over. Capacity is an admission bound, not a quota.
//   - A cache directory that already holds MORE than Capacity (an operator
//     lowered it between runs) is refused by New before any piece is re-hashed,
//     and nothing in it is deleted: the operator raises Capacity or removes
//     the directory. SetCapacity alone would only move the limit and leave the
//     oversized content to be re-hashed whole, then trimmed under the next
//     write.
//   - A CacheDir that is, or is reached through, a symbolic link is refused,
//     and so is one whose pre-existing tree contains a link or any irregular
//     entry (inspectCacheDir, rejectTreeLinks): the filecache scan does not
//     follow links, so a link would hide content from that check while the
//     storage still follows it. The path is validated before anything is
//     created, on one canonical path (a ".." element is refused), and a
//     refusal deletes nothing.
//   - These checks are point-in-time: they are repeated after the cache is
//     opened and a swap observed in between is refused, but they are NOT a
//     guarantee against a concurrent swap of the directory (TOCTOU). Use a
//     dedicated cache directory whose ancestors are not writable by third
//     parties; do not rely on these checks against an adversary who can
//     modify them.
//   - A reader that waits for a piece with no connected peer blocks forever;
//     every read runs under a cancellable context with a stall watchdog, and
//     the stall ends in a bounded decision (re-add peers, rebuild the client
//     over the same storage when the only peers are loopback, or fail fast).
//   - A 404 on the receiver's resumable session means restarting from byte
//     zero; the restart budget lives in publicationintent.StreamUpload.
//   - Disk admission is OPT-IN: Config.Budget (a diskbudget coordinator, nil
//     by default) reserves what the cache may still allocate (Capacity minus
//     what a resumed cache already allocated) before New creates or opens the
//     cache directory or starts a client, and the reservation is released on every
//     New error path and by Close. It is an admission condition over a
//     shared domain, never a physical quota: the filesystem stays the only
//     hard cap.
//
// Disabled by default: nothing in the server constructs a Source. In code it
// is constructed by tests and by internal/publicationbridge (the Executor's
// ObservedStager, torrent_v1_pieces), which nothing in cmd/ constructs;
// StreamStager (manifest mode) is nil by default and no configuration sets it. Admission is explicit: the torrent must
// carry v1 piece hashes, peers are given as IP:port literals, non-loopback
// peers are refused unless allowed, and no tracker, DHT, PEX, LSD, webseed or
// uTP is ever contacted. This package does not validate any real Drive API;
// its tests use a loopback seeder and a simulated HTTP receiver.
package publicationstream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/missinggo/v2/filecache"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/diskbudget"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationsource"
)

var (
	// ErrAdmission: the configuration or file request was refused before any
	// peer was contacted or any byte written.
	ErrAdmission = publicationsource.ErrAdmission
	// ErrClosed: the source or body is closed.
	ErrClosed = publicationsource.ErrClosed
	// ErrBusy: another body is already active for this source. The source
	// serves one sequential reader at a time.
	ErrBusy = publicationsource.ErrBusy
	// ErrStalled: no peer delivered data for longer than StallTimeout and the
	// bounded recovery actions were exhausted. The wrapped reason says which.
	ErrStalled = publicationsource.ErrStalled
	// ErrReadFailed: the bounded cache could not serve bytes that should have
	// been present and re-opening the reader did not help.
	ErrReadFailed = publicationsource.ErrReadFailed
	// ErrRebuildExhausted: a stall needs a client rebuild but the budget is spent.
	ErrRebuildExhausted = publicationsource.ErrRebuildExhausted
	// ErrStorage: the bounded storage refused a chunk write or a piece
	// promotion (ENOSPC, EDQUOT, a short write, ...). Terminal for the Source;
	// the wrapped cause is the storage's own error.
	ErrStorage = publicationsource.ErrStorage

	defaultStallTimeout = 15 * time.Second
	maxReaddsPerStall   = 2
	maxReadRetries      = 3

	// budgetNamespace is the diskbudget namespace every Source charges its
	// reservation in, so in-flight cache bytes are attributed on the domain's
	// coordinator (InFlightByNamespace) alongside any other tenant.
	budgetNamespace = "publicationstream"
)

// Config is the admission input for New. Every field is validated before the
// torrent client starts. Capacity and Readahead are checked before anything
// is created; a config refused for its cache directory has created nothing
// but that directory.
type Config struct {
	// Metainfo is the .torrent content. It must carry v1 info bytes (no magnet).
	Metainfo []byte
	// CacheDir is the filecache root. Created with 0700 when absent, after its
	// existing path has been validated. Must not contain "..", must not be,
	// nor be reached through, a symbolic link, and its pre-existing tree must
	// hold only regular files and directories: New refuses all of that before
	// creating or opening anything, and deletes nothing.
	CacheDir string
	// Capacity is the filecache capacity and the torrent storage capacity in
	// bytes. Must be at least 4 piece lengths and at least 2× Readahead. It
	// bounds cache ACCOUNTING; on-disk usage can exceed it slightly. A cache
	// directory that already holds more than this is refused by New (nothing
	// is deleted).
	Capacity int64
	// Readahead is how far ahead of the read position pieces are requested.
	// Zero means Capacity/4 rounded down to whole pieces. Must be ≥ one piece.
	Readahead int64
	// Peers are the only addresses ever contacted, as IP:port literals.
	Peers []string
	// AllowNonLoopbackPeers permits non-loopback peer addresses. Default
	// false: this slice is loopback-only until a peer/tracker policy exists.
	// With it false, a stall caused by a banned peer may rebuild the torrent
	// client (the ban list is per client); with it true, a banned peer stays
	// banned and the stall fails fast instead.
	AllowNonLoopbackPeers bool
	// StallTimeout bounds how long a read may wait for data without progress.
	// Zero means 15s.
	StallTimeout time.Duration
	// MaxRebuilds bounds client rebuilds over the same storage per Source
	// (loopback only, see AllowNonLoopbackPeers). Zero means 1.
	MaxRebuilds int
	// Budget is the OPTIONAL diskbudget coordinator of the storage domain the
	// cache directory lives on. nil keeps today's behavior exactly: New
	// consults nothing and holds nothing. When it is set, New reserves what
	// the cache may still allocate — Capacity minus the bytes a resumed cache
	// directory already has allocated on disk (measured read-only; a sparse
	// file's holes stay charged; the coordinator adds the domain's margin on
	// top) — in the budgetNamespace BEFORE ANY SIDE EFFECT: the cache
	// directory has only been inspected and measured read-only (Lstat), not
	// yet created or opened, and no torrent client was started. A
	// hard-linked file is charged in full (evicting it frees nothing).
	// A refused reservation ends New with ErrAdmission wrapping the
	// coordinator's own reason (ErrInsufficient, ErrMeasure, ...), having
	// created nothing; a taken reservation is released on every New error
	// path and again, idempotently, by Close. The reservation is taken after
	// the lexical validation of CacheDir ("..", symlink, a non-directory
	// parent — all read-only checks) and before the first filesystem side
	// effect (MkdirAll, the filecache, the client), so an obviously invalid
	// CacheDir never occupies a reservation on the coordinator, not even for
	// an instant.
	//
	// A cache that changes between that measurement and the cache being
	// opened (another writer of the directory) is refused with ErrAdmission:
	// bytes that appeared were never charged, and bytes that disappeared
	// before the probe were discounted and also counted free. Nothing is
	// deleted. On a copy-on-write filesystem with snapshots or reflinks,
	// rewriting an already allocated region allocates new blocks the discount
	// did not charge.
	//
	// This is ADMISSION, not a physical quota: Capacity bounds the cache
	// accounting but on-disk usage can exceed it slightly, the estimate is
	// static, other writers of the domain are unaccounted between the
	// measurement and the writes, and Release gives back bookkeeping bytes,
	// never space. Only the filesystem (a bounded volume or a verified block
	// quota) is a hard cap; the reservation serializes admissions of this
	// process against the domain's configured floor, nothing more.
	//
	// LIMIT — the pointer IS the domain: sharing is per *Coordinator value,
	// not per CacheDir and not per Config. Two callers that construct
	// INDEPENDENT coordinators (two New/Registry.Open calls) for cache
	// directories on the same filesystem hold two unshared budgets: each
	// admits against its own in-flight figure and neither sees the other's
	// charge, so together they can over-admit the domain. To share a domain,
	// hand the SAME *Coordinator (or the same diskbudget.Registry) to every
	// Source; the registry's ErrDomainConflict is what keeps floor/margin
	// interpretations from diverging. What is NOT checked here: that the
	// coordinator's domain actually corresponds to the filesystem the
	// CacheDir lives on — that identity mapping is the caller's
	// responsibility (see the review finding on internal/mountcheck).
	Budget *diskbudget.Coordinator
	// Logger receives warnings; nil discards.
	Logger *slog.Logger

	// wrapStorage is the test seam of the same name on Source, set from New
	// so a test can inject storage faults into the first client too.
	wrapStorage func(storage.ClientImpl) storage.ClientImpl
}

// Source is one torrent opened over a bounded cache. It serves one Body at a
// time. Close releases the client; the cache directory is kept so a later
// Source over the same directory resumes from the cached pieces.
type Source struct {
	cfg        Config
	mi         *metainfo.MetaInfo
	info       *metainfo.Info
	readahead  int64
	peers      []torrent.PeerInfo
	stallIn    time.Duration
	maxRebuild int
	logger     *slog.Logger
	fc         *filecache.Cache
	// budget is the admission reservation taken by New when cfg.Budget was
	// set; nil without the opt-in. Released by Close, idempotently.
	budget *diskbudget.Reservation
	capFn  func() (int64, bool)
	ctx    context.Context
	cancel context.CancelFunc

	mu          sync.Mutex
	client      *torrent.Client
	torrent     *torrent.Torrent
	rebuilds    int
	readds      int
	closedBytes int64 // peer bytes read by clients already closed
	active      bool
	closed      bool

	// wrapStorage is a test seam applied to the bounded storage inside every
	// startClient (the rebuild path included), so a test can hold a rebuild at
	// a known point and observe which context ends it. nil in production and
	// read-only once New has returned.
	wrapStorage func(storage.ClientImpl) storage.ClientImpl

	// releaseHook is a test seam, nil in production: called by Close
	// immediately before the admission reservation is released, so a test can
	// observe the teardown state at that exact moment. nil in production and
	// read-only once New has returned, like wrapStorage.
	releaseHook func()

	stalls        atomic.Int64
	storageErrors atomic.Int64

	// faultCtx is cancelled, with the cause, by the first chunk write or
	// piece promotion the storage refuses (storagefault.go). Set by New.
	faultCtx    context.Context
	faultCancel context.CancelCauseFunc
	faultLogged atomic.Bool

	// recoveryHook is a test seam called from Body.Read right before a
	// stalled or failed read decides its recovery. nil in production.
	recoveryHook func(stage string)

	// rebuildInstalledHook is a test seam called by rebuild after the new
	// client has taken the old one's place and before rebuild returns: it is
	// the window in which an attempt ends AFTER the swap. nil in production.
	rebuildInstalledHook func()
}

// Stats is a point-in-time view of the source for tests and operators. None
// of these numbers is a hard cap; see the package doc.
type Stats struct {
	CacheCapacity int64
	CacheFilled   int64 // filecache accounting (excludes in-flight blocks)
	CacheItems    int64
	CacheDirBytes int64 // sum of regular file sizes under CacheDir (non-atomic walk)
	PeerBytesRead int64 // piece bytes read from peers, folded across client rebuilds
	Stalls        int64
	Rebuilds      int64 // rebuilds that installed a client; one ended BEFORE the swap gives the budget back
	PeerConns     int
	BannedIPs     int
}

// New validates cfg, opens the cache and starts the loopback torrent client.
// Every check that depends only on cfg (the metainfo's geometry, the peers,
// Capacity and Readahead) runs first and creates nothing; the checks on the
// cache directory run next, before it is created or opened; only then is the
// cache re-hashed. Cached pieces found in CacheDir are re-hashed against the
// torrent's piece hashes before New returns; nothing is downloaded here.
func New(ctx context.Context, cfg Config) (*Source, error) {
	if ctx == nil {
		return nil, ErrAdmission
	}
	if len(cfg.Metainfo) == 0 || strings.TrimSpace(cfg.CacheDir) == "" || cfg.Capacity <= 0 || len(cfg.Peers) == 0 {
		return nil, fmt.Errorf("%w: metainfo, cache dir, capacity and peers are required", ErrAdmission)
	}
	mi, info, err := AdmitMetainfo(cfg.Metainfo)
	if err != nil {
		return nil, err
	}
	peers, err := parsePeers(cfg.Peers, cfg.AllowNonLoopbackPeers)
	if err != nil {
		return nil, err
	}
	if cfg.StallTimeout <= 0 {
		cfg.StallTimeout = defaultStallTimeout
	}
	if cfg.MaxRebuilds < 0 {
		return nil, fmt.Errorf("%w: negative MaxRebuilds", ErrAdmission)
	}
	// Capacity and Readahead are checked against the torrent's piece length,
	// known since the metainfo was parsed: strictly static, so they run
	// BEFORE anything is created, opened or re-hashed (see effectiveReadahead).
	readahead, err := effectiveReadahead(cfg.Capacity, cfg.Readahead, info.PieceLength)
	if err != nil {
		return nil, err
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
		return nil, fmt.Errorf("%w: cache dir %q contains a .. element; give the path without ..", ErrAdmission, cfg.CacheDir)
	}
	cacheDir, err := filepath.Abs(cfg.CacheDir)
	if err != nil {
		return nil, fmt.Errorf("%w: cache dir: %v", ErrAdmission, err)
	}
	// The part of the path that already exists is inspected first: a cache
	// dir reached through a symbolic link is refused before anything is
	// created in the link's target. (The filecache scan does not follow
	// links — it would account the link, not the directory — while the
	// storage writes through it, so a link is a way around the pre-existing
	// cache check below.) This inspection is READ-ONLY (Lstat only), so it
	// may run before the reservation: an obviously invalid CacheDir never
	// occupies a reservation on the coordinator, not even for an instant.
	if _, err := inspectCacheDir(cacheDir, false); err != nil {
		return nil, err
	}
	// Opt-in disk admission, taken AFTER the lexical validation above and
	// BEFORE the first filesystem side effect (MkdirAll, the filecache, the
	// client): everything before this point ran only on the metainfo, the
	// peers, the numbers and read-only Lstats. The estimate is what the cache
	// may still allocate up to its bound (see Config.Budget: it is an
	// admission estimate, not a physical quota). A refusal here ends New
	// having created nothing; a taken reservation is released by every error
	// path below and by the Source's Close.
	//
	// A resumed cache already occupies its allocated bytes — statfs no longer
	// reports them free — so only what the cache may still allocate is
	// charged: Capacity minus the bytes already allocated, measured here,
	// read-only, before the reservation. Bytes that appear after this
	// measurement were not charged: the cache is refused below if it grew.
	var reservation *diskbudget.Reservation
	var usage cacheUsage
	if cfg.Budget != nil {
		if usage, err = measureCache(cacheDir); err != nil {
			return nil, err
		}
		r, rerr := cfg.Budget.Reserve(ctx, budgetNamespace, max(cfg.Capacity-usage.allocated, 0))
		if rerr != nil {
			return nil, fmt.Errorf("%w: disk budget: %w", ErrAdmission, rerr)
		}
		reservation = r
	}
	admitted := false
	defer func() {
		if !admitted && reservation != nil {
			reservation.Release()
		}
	}()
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
	fc.SetCapacity(cfg.Capacity)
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
	if filled := fc.Info().Filled; filled > cfg.Capacity {
		return nil, fmt.Errorf("%w: cache dir %s already holds %d bytes, above the configured capacity of %d; raise Capacity or remove the directory (nothing was deleted)", ErrAdmission, cacheDir, filled, cfg.Capacity)
	}
	if reservation != nil {
		// The reservation was sized on the measurement above: bytes that
		// appeared since were never charged, and bytes that disappeared before
		// the coordinator's probe were both discounted and counted free. Any
		// change is refused (fail closed; a retry measures again). On any
		// filesystem a cache written shortly before can still change on its
		// own (delayed allocation, writeback metadata, XFS trimming its
		// speculative preallocation, ZFS/btrfs commits).
		if now, err := measureCache(cacheDir); err != nil {
			return nil, err
		} else if now != usage {
			return nil, fmt.Errorf("%w: cache dir %s changed from %d to %d bytes (%d to %d allocated) while it was being opened; its disk reservation no longer matches it (nothing was deleted)", ErrAdmission, cacheDir, usage.logical, now.logical, usage.allocated, now.allocated)
		}
	}
	lctx, cancel := context.WithCancel(ctx)
	fctx, fcancel := newFaultState()
	s := &Source{
		cfg: Config{Metainfo: bytes.Clone(cfg.Metainfo), CacheDir: cacheDir, Capacity: cfg.Capacity, Readahead: cfg.Readahead,
			Peers: append([]string(nil), cfg.Peers...), AllowNonLoopbackPeers: cfg.AllowNonLoopbackPeers, StallTimeout: cfg.StallTimeout, MaxRebuilds: cfg.MaxRebuilds},
		mi:          mi,
		info:        info,
		peers:       peers,
		stallIn:     cfg.StallTimeout,
		maxRebuild:  max(cfg.MaxRebuilds, 1),
		readahead:   readahead,
		logger:      logger,
		fc:          fc,
		budget:      reservation,
		capFn:       func() (int64, bool) { return cfg.Capacity, true },
		ctx:         lctx,
		cancel:      cancel,
		wrapStorage: cfg.wrapStorage,
		faultCtx:    fctx,
		faultCancel: fcancel,
	}
	cl, t, err := s.startClient(lctx)
	if err != nil {
		cancel()
		return nil, err
	}
	s.client, s.torrent = cl, t
	t.AddPeers(peers)
	admitted = true // success: the reservation now belongs to Close
	return s, nil
}

// AdmitMetainfo is the ENVELOPE policy of this package: it loads the WHOLE
// document with the library's metainfo.Load (every top-level field is typed
// decoded, so a document the library refuses is refused here, whatever its
// info dict says), requires v1 info bytes (no magnet) and runs the structural
// validation before anything walks the info: NumPieces and UpvertedFiles
// walk the v2 file tree of a hybrid, and both panic on malformed input (a
// pieces root that is not 32 bytes, a zero piece length). It creates
// nothing, opens no cache and contacts no peer, so a caller can admit a
// document BEFORE any of that. New runs it first; the publicationpieces
// adapter (internal/publicationpiecesstream) runs it next to its own, stricter
// raw-walk policy over the info dict, so a document must pass BOTH to reach
// a piece reader: the two policies are intersected there, never reconciled.
// The returned Info is the library's typed view; the approved identity is
// mi.HashInfoBytes(), the hash of the info bytes as the document carries them.
func AdmitMetainfo(doc []byte) (*metainfo.MetaInfo, *metainfo.Info, error) {
	if len(doc) == 0 {
		return nil, nil, fmt.Errorf("%w: metainfo is required", ErrAdmission)
	}
	mi, err := metainfo.Load(bytes.NewReader(doc))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: metainfo: %v", ErrAdmission, err)
	}
	infoValue, err := mi.UnmarshalInfo()
	if err != nil {
		return nil, nil, fmt.Errorf("%w: metainfo carries no info bytes (magnet links are not accepted): %v", ErrAdmission, err)
	}
	info := &infoValue
	if err := validatePieceGeometry(info); err != nil {
		return nil, nil, err
	}
	if !info.HasV1() || info.NumPieces() == 0 || len(info.UpvertedFiles()) == 0 {
		return nil, nil, fmt.Errorf("%w: torrent must carry v1 piece hashes and at least one file", ErrAdmission)
	}
	return mi, info, nil
}

// Metainfo is a copy of the admitted .torrent bytes the Source was opened
// with, for a caller that admits the same document under another policy
// (AdmitMetainfo, publicationpieces.BindV1File) and cross-checks the result.
func (s *Source) Metainfo() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Clone(s.cfg.Metainfo)
}

// PieceLength is the admitted torrent's configured piece length.
func (s *Source) PieceLength() int64 { return s.info.PieceLength }

// effectiveReadahead is the strictly static Capacity/Readahead admission:
// it returns the readahead New will use (the configured value, or
// Capacity/4 rounded down to whole pieces when zero) for a Capacity that is
// at least 4 pieces and at least 2× that readahead, and an ErrAdmission
// naming the rule otherwise. It depends on nothing but its three arguments,
// so New runs it before the cache directory is inspected, created, opened
// or re-hashed: it used to run only after startClient, which re-hashed the
// cache (dropping a corrupted cached piece) before refusing the config.
//
// The arithmetic never overflows, so no input skips a rule by wrapping: the
// four-piece bound is a division (4× a piece length near MaxInt64 would wrap
// negative), and the 2× bound is the subtraction Capacity-Readahead <
// Readahead, which is exact for positive operands where 2× Readahead would
// wrap. Equality is admitted on both bounds.
func effectiveReadahead(capacity, readahead, piece int64) (int64, error) {
	if capacity <= 0 {
		return 0, fmt.Errorf("%w: capacity %d must be positive", ErrAdmission, capacity)
	}
	if piece <= 0 {
		return 0, fmt.Errorf("%w: piece length %d must be positive", ErrAdmission, piece)
	}
	if readahead == 0 {
		readahead = capacity / 4 / piece * piece
	}
	if readahead < piece || capacity/piece < 4 || capacity-readahead < readahead {
		return 0, fmt.Errorf("%w: capacity %d must be ≥ 4 pieces (%d each) and ≥ 2× readahead (%d), readahead must be ≥ one piece", ErrAdmission, capacity, piece, readahead)
	}
	return readahead, nil
}

// hasDotDot reports whether raw contains a ".." path element.
func hasDotDot(raw string) bool {
	for _, c := range strings.Split(filepath.ToSlash(raw), "/") {
		if c == ".." {
			return true
		}
	}
	return false
}

// inspectCacheDir walks dir's components from the root with Lstat and fails
// closed on a symbolic link anywhere on the way (the final component
// included) and on a non-directory component. With all set, every component
// must exist and the last must be a directory; without it, the walk stops at
// the first component that does not exist yet, so New can validate what
// exists BEFORE creating the rest. It returns the identity of the last
// component seen (for the before/after comparison New makes around opening
// the cache; nil when the path does not exist yet).
//
// It is a point-in-time check. It does NOT promise resistance to a directory
// swapped concurrently by someone with write access to an ancestor (TOCTOU):
// the path is re-inspected after the cache is opened and a swap observed in
// between is refused, which is all a path-based API can do. On hosts whose
// system temporary paths are themselves links (macOS /var), the operator
// must configure a CacheDir with no link on the way.
func inspectCacheDir(dir string, all bool) (os.FileInfo, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: cache dir: %v", ErrAdmission, err)
	}
	volidx := len(filepath.VolumeName(abs))
	components := strings.Split(strings.Trim(abs[volidx:], string(filepath.Separator)), string(filepath.Separator))
	cur := abs[:volidx] + string(filepath.Separator)
	var last os.FileInfo
	for i, c := range components {
		if c == "" {
			continue
		}
		cur = filepath.Join(cur, c)
		fi, err := os.Lstat(cur)
		if os.IsNotExist(err) && !all {
			// The first missing component: what exists was inspected.
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: cache dir %s: %v", ErrAdmission, abs, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: cache dir %s is reached through the symbolic link %s; configure a cache dir whose path has no links", ErrAdmission, abs, cur)
		}
		if !fi.IsDir() && (i != len(components)-1 || all) {
			return nil, fmt.Errorf("%w: cache dir %s: %s is not a directory", ErrAdmission, abs, cur)
		}
		last = fi
	}
	if all && (last == nil || !last.IsDir()) {
		return nil, fmt.Errorf("%w: cache dir %s is not a directory", ErrAdmission, abs)
	}
	return last, nil
}

// rejectTreeLinks fails closed when the tree under dir contains a symbolic
// link, or any entry that is neither a regular file nor a directory. The
// filecache scan does not follow links, so their content escapes its
// accounting, while the torrent storage opens pieces through them: a piece
// the re-hash rejects could then be deleted outside the cache. Walked with
// WalkDir (which never follows links) and point-in-time like the path check:
// it is repeated after the cache is opened but is not a TOCTOU guarantee.
// Nothing is deleted: the operator removes the entry.
func rejectTreeLinks(dir string) error {
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("%w: cache dir %s: %v", ErrAdmission, dir, err)
		}
		switch {
		case d.Type()&os.ModeSymlink != 0:
			return fmt.Errorf("%w: cache dir %s contains the symbolic link %s; remove it before starting (nothing was deleted)", ErrAdmission, dir, p)
		case d.IsDir(), d.Type().IsRegular():
			return nil
		default:
			return fmt.Errorf("%w: cache dir %s contains the irregular entry %s (%s); the cache must hold only files and directories", ErrAdmission, dir, p, d.Type())
		}
	})
	return err
}

// parsePeers accepts only IP:port literals. Hostnames are refused so the
// admission decision (loopback or not) is made on the address actually dialed.
func parsePeers(addrs []string, allowNonLoopback bool) ([]torrent.PeerInfo, error) {
	seen := map[string]bool{}
	var out []torrent.PeerInfo
	for _, a := range addrs {
		host, portStr, err := net.SplitHostPort(a)
		ip := net.ParseIP(host)
		if err != nil || ip == nil {
			return nil, fmt.Errorf("%w: peer %q is not an IP:port literal", ErrAdmission, a)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("%w: peer %q has an invalid port", ErrAdmission, a)
		}
		if !ip.IsLoopback() && !allowNonLoopback {
			return nil, fmt.Errorf("%w: non-loopback peer %q refused (AllowNonLoopbackPeers is false)", ErrAdmission, a)
		}
		key := net.JoinHostPort(ip.String(), portStr)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, torrent.PeerInfo{Addr: &net.TCPAddr{IP: ip, Port: port}, Source: "I"})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no usable peers", ErrAdmission)
	}
	return out, nil
}

// startClient builds a torrent client over the bounded storage. Every
// discovery mechanism is disabled: the only peers are the ones added
// explicitly. Used by New and by a rebuild over the same storage. ctx bounds
// the whole start: the cache re-hash, the client creation and the info wait.
// For a rebuild it is the body's attempt context, so cancelling the attempt
// ends a rebuild in progress instead of leaving it to the two-minute
// verification budget. The caller revalidates ctx before installing the
// returned client.
func (s *Source) startClient(ctx context.Context) (*torrent.Client, *torrent.Torrent, error) {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DisableTrackers = true
	cfg.NoDHT = true
	cfg.DisableWebseeds = true
	cfg.DisableWebtorrent = true
	cfg.DisablePEX = true
	cfg.DisableIPv6 = true
	cfg.DisableUTP = true
	cfg.NoDefaultPortForwarding = true
	cfg.LocalServiceDiscovery = nil
	cfg.SetListenAddr("127.0.0.1:0")
	cfg.Seed = false
	cfg.NoUpload = true // publishing and seeding are separate; this node only downloads
	impl := storage.NewResourcePiecesOpts(s.fc.AsResourceProvider(), storage.ResourcePiecesOpts{Capacity: &s.capFn})
	if s.wrapStorage != nil {
		impl = s.wrapStorage(impl)
	}
	// Outermost, so a fault injected by the test seam is recorded like a real one.
	impl = faultStorage{ClientImpl: impl, src: s}
	// Re-hash whatever the cache still holds against the torrent's piece
	// hashes (bounded by Capacity): a resumed cache never trusts its index.
	// This is NOT Torrent.VerifyDataContext: that check ends with the storage's
	// MarkComplete for every piece that passes, and this provider (no
	// MovePrefixer) rebuilds the completed piece from its incomplete chunks —
	// of which a complete piece has none — truncating the cached piece to zero
	// bytes on every start or rebuild.
	vctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	err := verifyCachedPieces(vctx, impl, s.info, s.InfoHash())
	cancel()
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, nil, cerr
		}
		return nil, nil, fmt.Errorf("verifying cached pieces: %w", err)
	}
	cfg.DefaultStorage = impl
	cfg.Slogger = s.logger.With("component", "torrent")
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("torrent client: %w", err)
	}
	for _, a := range cl.ListenAddrs() {
		if !isLoopbackAddr(a) {
			cl.Close()
			return nil, nil, fmt.Errorf("%w: torrent client listening on non-loopback %s", ErrAdmission, a)
		}
	}
	t, err := cl.AddTorrent(s.mi)
	if err != nil {
		cl.Close()
		return nil, nil, fmt.Errorf("adding torrent: %w", err)
	}
	select {
	case <-t.GotInfo():
	case <-ctx.Done():
		cl.Close()
		return nil, nil, ctx.Err()
	}
	t.AddPeers(s.peers)
	return cl, t, nil
}

// verifyCachedPieces re-hashes every piece the storage reports complete
// against the torrent's v1 piece hashes and drops the ones that disagree or
// cannot be read. Only completed pieces are hashed, so the work is bounded by
// the cache capacity. A piece that fails is marked not complete (its cached
// bytes are deleted) and is downloaded again; nothing complete is rewritten.
//
// ctx is checked between pieces AND between the blocks of one piece (see
// pieceMatches): a context that ends while a piece is being hashed stops the
// hash there, returns the context's error and leaves that piece exactly as
// it was. A piece is only ever dropped by a hash that ran to its end, never
// by one that was cancelled.
func verifyCachedPieces(ctx context.Context, impl storage.ClientImpl, info *metainfo.Info, infoHash metainfo.Hash) error {
	if err := validatePieceGeometry(info); err != nil {
		return err
	}
	ti, err := impl.OpenTorrent(ctx, info, infoHash)
	if err != nil {
		return err
	}
	if ti.Close != nil {
		defer func() { _ = ti.Close() }()
	}
	for i, n := 0, info.NumPieces(); i < n; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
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
			continue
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
	}
	return nil
}

// validatePieceGeometry refuses a metainfo whose structure could panic the
// library, or whose v1 piece hashes do not cover exactly the pieces the
// client addresses. It must run before anything walks the info: for a hybrid
// torrent (meta version 2) NumPieces and UpvertedFiles derive from the v2
// file tree (and panic on a pieces root that is not 32 bytes or on a zero
// piece length), while the v1 hashes are a flat slice that Piece.V1Hash
// indexes without a bounds check: a hybrid with fewer v1 hashes than pieces
// would panic on the first hash lookup. The check is exact on purpose: more
// hashes than pieces is just as malformed as fewer.
func validatePieceGeometry(info *metainfo.Info) error {
	if info.PieceLength <= 0 {
		return fmt.Errorf("%w: piece length %d must be positive", ErrAdmission, info.PieceLength)
	}
	if info.HasV2() {
		if err := info.FileTree.Validate(); err != nil {
			return fmt.Errorf("%w: v2 file tree: %v", ErrAdmission, err)
		}
	}
	n := info.NumPieces()
	if n <= 0 || len(info.Pieces) != n*metainfo.HashSize {
		return fmt.Errorf("%w: v1 piece hashes cover %d of %d bytes of %d pieces", ErrAdmission, len(info.Pieces), n*metainfo.HashSize, n)
	}
	return nil
}

// verifyChunk is how much of a piece the cache re-hash reads between two
// context checks. A storage ReadAt is synchronous and cannot be interrupted,
// so a cancel is observed after the block in progress, not during it: one
// ReadAt of at most verifyChunk from the local cache is the whole of what
// "at once" means for cancelling the verification.
const verifyChunk = 64 << 10

// pieceMatches reports whether the stored piece bytes hash to want. The v1
// piece hash is defined by the BitTorrent protocol; metainfo.GeneratePieces is
// the library's own v1 hasher, fed exactly one piece, here through
// contextChunkReader: the piece is read in verifyChunk blocks and the hash
// gives up as soon as ctx is done. End-to-end content integrity is proven
// separately by Body.Verify (SHA-256 against the manifest), never by this
// check.
//
// A non-nil err is always ctx's error: it means the hash did NOT finish and
// says nothing about the piece, which must be left alone. The context is
// consulted on BOTH exits of the hasher: on an error, and on a clean return
// too, because GeneratePieces absorbs an io.EOF (a storage read cut short
// right after the cancel returns EOF, not the context's error) and reports
// success with a hash of partial bytes. Only a hash that returned cleanly
// under a live context reports (match, nil): bytes that disagree or cannot
// be read are a mismatch, exactly as before.
func pieceMatches(ctx context.Context, p storage.PieceImpl, length int64, want metainfo.Hash) (match bool, err error) {
	sr := io.NewSectionReader(p, 0, length)
	got, err := metainfo.GeneratePieces(&contextChunkReader{ctx: ctx, r: sr}, length, nil)
	if cerr := ctx.Err(); cerr != nil {
		return false, cerr
	}
	if err != nil {
		return false, nil
	}
	return bytes.Equal(got, want[:]), nil
}

// contextChunkReader hands a hasher at most verifyChunk bytes per Read and
// refuses to read once ctx is done, so a hasher looping over it stops between
// two blocks instead of after the whole piece.
type contextChunkReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *contextChunkReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) > verifyChunk {
		p = p[:verifyChunk]
	}
	return c.r.Read(p)
}

// countValue reads a torrent.Count (its Int64 method has a pointer receiver).
func countValue(c torrent.Count) int64 { return c.Int64() }

func isLoopbackAddr(a net.Addr) bool {
	host, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// InfoHash is the v1 info hash of the bound torrent.
func (s *Source) InfoHash() metainfo.Hash { return s.mi.HashInfoBytes() }

// Readahead is the effective readahead in bytes.
func (s *Source) Readahead() int64 { return s.readahead }

// File binds one torrent file and checks its length against the manifest size
// before any byte is read.
func (s *Source) File(_ context.Context, index int, wantSize int64) (*File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.torrent == nil {
		return nil, ErrClosed
	}
	files := s.torrent.Files()
	if index < 0 || index >= len(files) {
		return nil, fmt.Errorf("%w: file index %d out of range (%d files)", ErrAdmission, index, len(files))
	}
	if length := files[index].Length(); length != wantSize {
		return nil, fmt.Errorf("%w: torrent file %d is %d bytes, manifest says %d", ErrAdmission, index, length, wantSize)
	}
	return &File{source: s, index: index, length: files[index].Length()}, nil
}

// Stats snapshots the source. CacheDirBytes walks the cache directory and is
// not atomic with the other numbers.
func (s *Source) Stats() Stats {
	s.mu.Lock()
	var filled, items int64
	if s.fc != nil {
		info := s.fc.Info()
		filled, items = info.Filled, int64(info.NumItems)
	}
	peers, banned := 0, 0
	if s.torrent != nil {
		peers = len(s.torrent.PeerConns())
	}
	if s.client != nil {
		banned = len(s.client.BadPeerIPs())
	}
	read := s.closedBytes
	if s.torrent != nil {
		read += countValue(s.torrent.Stats().BytesReadData)
	}
	s.mu.Unlock()
	return Stats{
		CacheCapacity: s.cfg.Capacity, CacheFilled: filled, CacheItems: items, CacheDirBytes: dirBytes(s.cfg.CacheDir),
		PeerBytesRead: read, Stalls: s.stalls.Load(), Rebuilds: int64(s.rebuildsLocked()), PeerConns: peers, BannedIPs: banned,
	}
}

func (s *Source) rebuildsLocked() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rebuilds
}

// dirBytes sums the apparent sizes of regular files under root.
func dirBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				total += fi.Size()
			}
		}
		return nil
	})
	return total
}

// CacheDirBytes is the on-disk size of the cache directory right now.
func (s *Source) CacheDirBytes() int64 { return dirBytes(s.cfg.CacheDir) }

// Close stops the client. An active body fails with ErrClosed.
func (s *Source) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	cl, t := s.client, s.torrent
	s.client, s.torrent = nil, nil
	if t != nil {
		s.closedBytes += countValue(t.Stats().BytesReadData)
	}
	s.mu.Unlock()
	s.cancel()
	// The client teardown runs BEFORE the admission reservation is handed
	// back: while the client is still up, in-flight pieces may still be
	// written to the cache, and releasing the charge earlier would let a
	// concurrent New on the same coordinator be admitted into that window.
	// The teardown error is still the one Close reports (Reservation.Release
	// is idempotent and returns nothing).
	var terr error
	if cl != nil {
		terr = errors.Join(cl.Close()...)
	}
	if s.budget != nil {
		if s.releaseHook != nil {
			s.releaseHook()
		}
		s.budget.Release()
	}
	return terr
}

// stallDecision picks the bounded recovery for a stalled read. Called by the
// reading goroutine only, after the watchdog cancelled the read.
func (s *Source) stallDecision() (action stallAction, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.torrent == nil {
		return stallFail, "source closed"
	}
	peers := len(s.torrent.PeerConns())
	banned := len(s.client.BadPeerIPs())
	s.stalls.Add(1)
	switch {
	case peers == 0 && banned > 0 && !s.cfg.AllowNonLoopbackPeers && s.rebuilds < s.maxRebuild:
		s.rebuilds++
		return stallRebuild, fmt.Sprintf("no peer connection and %d banned peer IP(s); rebuilding torrent client #%d over the same storage", banned, s.rebuilds)
	case peers == 0 && s.readds < maxReaddsPerStall:
		s.readds++
		return stallReadd, "no peer connection; re-adding the configured peers"
	case peers == 0 && banned > 0:
		return stallFail, fmt.Sprintf("no peer connection, %d banned peer IP(s) and no rebuild budget left (non-loopback peers stay banned)", banned)
	default:
		return stallFail, fmt.Sprintf("%d peer connection(s) but no data arrived; nothing left to re-add or rebuild", peers)
	}
}

// progress resets the per-stall re-add budget once data flows again.
func (s *Source) progress() {
	s.mu.Lock()
	s.readds = 0
	s.mu.Unlock()
}

// rebuild replaces the torrent client over the same storage. The caller must
// have closed its reader on the old torrent first. ctx is the caller's
// attempt context: a rebuild is a long step (the cache re-hash alone may run
// for its two-minute budget), so it is started under ctx and the context is
// checked again under the lock that installs the new client. A rebuild ended
// by ctx installs nothing and reports ctx's error unwrapped by
// ErrRebuildExhausted: the budget was not spent, the attempt just ended.
//
// installed says whether the new client took the old one's place. Once it
// did the swap is done and the rebuild stays counted whatever the caller's
// context does afterwards: a caller that ends its attempt AFTER the swap
// must not give the reserved budget back (unreserveRebuild is for a rebuild
// that installed nothing only).
func (s *Source) rebuild(ctx context.Context) (installed bool, err error) {
	// A storage that refuses writes is not recovered by a new client over it.
	if ferr := s.storageFault(); ferr != nil {
		return false, ferr
	}
	s.mu.Lock()
	oldCl, oldT := s.client, s.torrent
	s.mu.Unlock()
	cl, t, err := s.startClient(ctx)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return false, cerr
		}
		return false, fmt.Errorf("%w: %v", ErrRebuildExhausted, err)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cl.Close()
		return false, ErrClosed
	}
	// The attempt may have ended while the client was being started (after
	// the last check inside startClient): its client is never installed.
	if cerr := ctx.Err(); cerr != nil {
		s.mu.Unlock()
		cl.Close()
		return false, cerr
	}
	if oldT != nil {
		s.closedBytes += countValue(oldT.Stats().BytesReadData)
	}
	s.client, s.torrent = cl, t
	s.mu.Unlock()
	if oldCl != nil {
		_ = errors.Join(oldCl.Close()...)
	}
	s.logger.Warn("rebuilt torrent client over the same bounded storage", "rebuilds", s.rebuildsLocked())
	if s.rebuildInstalledHook != nil {
		s.rebuildInstalledHook()
	}
	return true, nil
}

// unreserveRebuild gives back the budget a stall decision reserved for a
// rebuild that installed nothing (its attempt ended before the swap), so the
// next attempt over this Source still has its rebuild.
func (s *Source) unreserveRebuild() {
	s.mu.Lock()
	if s.rebuilds > 0 {
		s.rebuilds--
	}
	s.mu.Unlock()
}

// addPeers re-adds the configured peers to the current torrent (a peer that
// was connected once is not retried by the client after it disconnects).
func (s *Source) addPeers() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.torrent != nil {
		s.torrent.AddPeers(s.peers)
	}
}

// torrent returns the current torrent handle.
func (s *Source) torrentHandle() (*torrent.Torrent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.torrent, s.torrent != nil && !s.closed
}

// File is one torrent file admitted against a manifest size.
type File struct {
	source *Source
	index  int
	length int64
}

// Length is the file size in bytes.
func (f *File) Length() int64 { return f.length }

// Offset is the file's first byte in the concatenation of every file of the
// torrent (the v1 piece stream).
func (f *File) Offset() int64 {
	t, ok := f.source.torrentHandle()
	if !ok {
		return -1
	}
	return t.Files()[f.index].Offset()
}

// Path is the torrent-internal path of the file.
func (f *File) Path() string {
	t, ok := f.source.torrentHandle()
	if !ok {
		return ""
	}
	return t.Files()[f.index].Path()
}

// Open starts a sequential body at byte zero. One body per source at a time.
// The body lives as long as the Source.
func (f *File) Open() (*Body, error) {
	return f.OpenContext(f.source.ctx)
}

// OpenContext starts a sequential body at byte zero whose reads and recovery
// are bound to ctx, the caller's attempt: cancelling ctx ends a blocked read
// at once and aborts any pending recovery, without closing the Source. The
// Source being closed ends the body as well.
func (f *File) OpenContext(ctx context.Context) (*Body, error) {
	s := f.source
	if ctx == nil {
		return nil, ErrAdmission
	}
	s.mu.Lock()
	if s.closed || s.torrent == nil {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	if ferr := s.storageFault(); ferr != nil {
		s.mu.Unlock()
		return nil, ferr
	}
	if s.active {
		s.mu.Unlock()
		return nil, ErrBusy
	}
	s.active = true
	s.mu.Unlock()
	t, ok := s.torrentHandle()
	if !ok {
		s.release()
		return nil, ErrClosed
	}
	r := t.Files()[f.index].NewReader()
	r.SetReadahead(s.readahead)
	bctx, cancel := context.WithCancel(ctx)
	b := &Body{src: s, file: f, r: r, hash: sha256.New(), done: make(chan struct{}), closeDone: make(chan struct{}), ctx: bctx, cancel: cancel}
	// Source.Close must end this body's reads and recovery too, whatever ctx
	// the attempt passed.
	b.stopSrcWatch = context.AfterFunc(s.ctx, cancel)
	return b, nil
}

func (s *Source) release() {
	s.mu.Lock()
	s.active = false
	s.mu.Unlock()
}

type stallAction int

const (
	stallNone stallAction = iota
	stallReadd
	stallRebuild
	stallFail
)

// Body is one sequential pass over a File. It implements
// publicationintent.StreamingBody: Read blocks until bytes are available (or
// the stall watchdog acts), Verify compares the delivered bytes with the
// manifest, and SourceError exposes the body's own failure reason.
//
// Every read runs under a cancellable context derived from the attempt's
// context (and from the Source's). The watchdog goroutine only cancels that
// context; the decision of what to do next is made by the reading goroutine,
// so no action is ever consumed without being executed. A Read call owns the
// source from its first byte to the end of whatever recovery it performs;
// Close waits for that whole cycle before releasing the source, so a closed
// body never reopens a reader or rebuilds the client under its successor.
type Body struct {
	src       *Source
	file      *File
	done      chan struct{}
	closeOnce sync.Once // closes done
	// closeDone is created by OpenContext and closed when Close has finished
	// its whole cleanup (watchdog waited for, reader closed, source
	// released). Every Close that arrives while a first one is still in
	// progress waits on it, so all callers return with the same post-condition.
	closeDone chan struct{}
	// watchdogDone is created together with its watchdog goroutine, under mu,
	// by the first read cycle, and closed when that goroutine exits. Close
	// reads it under the same lock it reads the cycle count under: a cycle it
	// finds active has its watchdog registered, so waiting on it (after the
	// cycle) is a real wait, and Close never returns with a watchdog running.
	watchdogDone chan struct{}
	last         atomic.Int64 // unix ns of the last progress of the OUTSTANDING read; 0 = the watchdog marked a stall
	stall        atomic.Int64 // stall events observed by this body

	ctx          context.Context // the attempt's context; also ended by Source.Close and by Close
	cancel       context.CancelFunc
	stopSrcWatch func() bool // stops forwarding Source.Close to ctx (set by OpenContext)

	mu         sync.Mutex
	active     int           // Read calls in progress, recovery included; Close waits for zero
	cycleDone  chan struct{} // closed when active drops to zero while Close is waiting
	r          torrent.Reader
	next       int64 // bytes delivered so far
	hash       hash.Hash
	readCancel context.CancelFunc // cancels the outstanding read only
	retries    int
	closed     bool
	srcErr     error
}

// Read implements io.Reader. It delivers bytes in torrent order and never
// rewinds.
func (b *Body) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return 0, ErrClosed
	}
	// The cycle is entered and its watchdog registered under one lock: a
	// Close that sees active > 0 knows the watchdog is registered too, so its
	// wait for it (after the cycle) really waits. Registered outside the lock,
	// Close could find nothing to wait for and return while the watchdog was
	// about to start.
	b.active++
	if b.watchdogDone == nil {
		b.watchdogDone = make(chan struct{})
		go b.watchdog(b.watchdogDone)
	}
	b.mu.Unlock()
	defer b.leaveCycle()
	for {
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			return 0, ErrClosed
		}
		offset := b.next
		// The attempt (or the Source) is done: end before touching the
		// reader. The reader may already be gone (the rebuild path closes it
		// before rebuilding), and a Read after that used to call SetContext
		// on a nil reader.
		if b.ctx.Err() != nil {
			b.mu.Unlock()
			return 0, b.attemptEnded(offset)
		}
		// Checked synchronously before every read: bytes already in the
		// cache are served without consulting the read's context, so the
		// asynchronous wake below alone would let a faulted Source keep
		// delivering them.
		if ferr := b.src.storageFault(); ferr != nil {
			b.mu.Unlock()
			return 0, b.fail(offset, ferr)
		}
		r := b.r
		if r == nil {
			// Terminal: the reader was closed for a recovery that then
			// failed. Nothing but a successful recovery reopens one, so the
			// body reports that failure again instead of reading on.
			err := b.srcErr
			b.mu.Unlock()
			if err == nil {
				err = fmt.Errorf("%w: the torrent reader is gone", ErrReadFailed)
			}
			return 0, err
		}
		rctx, cancel := context.WithCancel(b.ctx)
		// A storage fault wakes a read blocked on data that is not coming. The
		// callback runs asynchronously (in its own goroutine), so it only
		// shortens the wait; the checks before and after the read decide.
		stopFault := context.AfterFunc(b.src.faultCtx, cancel)
		b.readCancel = cancel
		// The stall clock of THIS read starts now: time the consumer spent
		// not reading is not a stall of the peer.
		b.last.Store(time.Now().UnixNano())
		b.mu.Unlock()
		r.SetContext(rctx)
		n, err := r.Read(p)
		stopFault()
		cancel()
		b.mu.Lock()
		b.readCancel = nil
		closed := b.closed
		b.mu.Unlock()
		if closed {
			// Close is waiting for this cycle to end: no recovery after it.
			return 0, ErrClosed
		}
		if n > 0 {
			b.mu.Lock()
			b.next += int64(n)
			b.hash.Write(p[:n])
			b.retries = 0
			b.mu.Unlock()
			b.progress()
			return n, err
		}
		if err == io.EOF {
			return 0, io.EOF
		}
		// The attempt was cancelled or the Source closed: end now, whatever
		// the reader reported, and never as a stall.
		if b.ctx.Err() != nil {
			return 0, b.attemptEnded(offset)
		}
		// A storage fault is terminal: no stall, retry or rebuild over a
		// storage that refuses writes.
		if ferr := b.src.storageFault(); ferr != nil {
			return 0, b.fail(offset, ferr)
		}
		action, reason := stallNone, ""
		if b.last.Load() == 0 {
			// The watchdog cancelled this read: decide here, in the reading
			// goroutine, what the stall recovery is.
			b.callRecoveryHook("stall")
			action, reason = b.src.stallDecision()
			b.stall.Add(1)
		} else if action, reason = stallNone, ""; err == nil {
			continue
		} else {
			b.callRecoveryHook("storage")
		}
		switch action {
		case stallReadd:
			b.src.addPeers()
			b.rearm()
			b.src.logger.Warn("reader stalled; re-added peers", "offset", offset, "reason", reason)
			continue
		case stallRebuild:
			b.closeReader()
			// The rebuild runs under the ATTEMPT's context: cancelling the
			// attempt or closing the body ends it where it is (cache re-hash
			// included) instead of after the verification budget.
			installed, rerr := b.src.rebuild(b.ctx)
			if b.ctx.Err() != nil {
				// A rebuild that installed nothing gives its reserved budget
				// back; one that already swapped the client keeps it spent. The
				// read ends as a cancellation (or as ErrClosed when the body
				// was closed), never as a stall, either way.
				if !installed {
					b.src.unreserveRebuild()
				}
				return 0, b.attemptEnded(offset)
			}
			if ferr := b.src.storageFault(); ferr != nil {
				if !installed {
					b.src.unreserveRebuild()
				}
				return 0, b.fail(offset, ferr)
			}
			if rerr != nil {
				return 0, b.fail(offset, fmt.Errorf("%w: %w", ErrStalled, rerr))
			}
			if oerr := b.openReaderAt(offset); oerr != nil {
				return 0, b.fail(offset, fmt.Errorf("re-opening reader after client rebuild: %w", oerr))
			}
			b.rearm()
			b.src.logger.Warn("reader stalled; rebuilt client", "offset", offset, "reason", reason)
			continue
		case stallFail:
			return 0, b.fail(offset, fmt.Errorf("%w at offset %d: %s", ErrStalled, offset, reason))
		}
		// Not a stall: a storage read error (evicted piece) or a torrent
		// error. Re-open the reader at the same offset a bounded number of
		// times before giving up.
		b.src.storageErrors.Add(1)
		b.mu.Lock()
		b.retries++
		retries := b.retries
		b.mu.Unlock()
		if retries > maxReadRetries {
			return 0, b.fail(offset, fmt.Errorf("%w at offset %d after %d retries: %v", ErrReadFailed, offset, maxReadRetries, err))
		}
		if oerr := b.openReaderAt(offset); oerr != nil {
			return 0, b.fail(offset, fmt.Errorf("%w: re-opening reader: %v", ErrReadFailed, oerr))
		}
	}
}

// leaveCycle ends one Read call's ownership of the source; a Close waiting
// for that ownership is released here, never earlier.
func (b *Body) leaveCycle() {
	b.mu.Lock()
	b.active--
	if b.active == 0 && b.cycleDone != nil {
		close(b.cycleDone)
		b.cycleDone = nil
	}
	b.mu.Unlock()
}

// attemptEnded is how a read ends once its attempt context is done (the
// attempt cancelled, the Source closed or the body closed): ErrClosed when
// the body itself was closed, else the cancellation at the read's offset.
// It is never reported as a stall and never recorded as a source failure.
func (b *Body) attemptEnded(offset int64) error {
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return ErrClosed
	}
	return fmt.Errorf("reading torrent at offset %d: %w", offset, b.ctx.Err())
}

func (b *Body) callRecoveryHook(stage string) {
	if b.src.recoveryHook != nil {
		b.src.recoveryHook(stage)
	}
}

// progress records forward movement.
func (b *Body) progress() {
	b.last.Store(time.Now().UnixNano())
	b.src.progress()
}

// rearm restarts the stall clock after a recovery action that is itself
// expected to take time (re-dial, rebuild).
func (b *Body) rearm() { b.last.Store(time.Now().UnixNano()) }

// fail records the terminal source error so the uploader can report it instead
// of the provider's transport error.
func (b *Body) fail(offset int64, err error) error {
	b.mu.Lock()
	b.srcErr = err
	b.mu.Unlock()
	b.src.logger.Warn("stream body failed", "offset", offset, "err", err.Error())
	return err
}

// watchdog cancels the outstanding read when no progress happened for the
// stall timeout. It makes no recovery decision itself. The clock is the
// outstanding read's own: it is read, compared and the stall marked under the
// same lock the reading goroutine uses to start and end a read, so a mark can
// never land on a later read, and time spent without a read in progress is
// not counted. exited is closed when this goroutine returns; Close waits on
// it.
func (b *Body) watchdog(exited chan struct{}) {
	defer close(exited)
	interval := b.src.stallIn / 4
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-b.done:
			return
		case <-b.ctx.Done():
			return
		case <-ticker.C:
			b.mu.Lock()
			cancel, last := b.readCancel, b.last.Load()
			if cancel != nil && last != 0 && time.Since(time.Unix(0, last)) >= b.src.stallIn {
				// Mark the stall on the read being cancelled; the reading
				// goroutine sees last==0 and decides.
				b.last.Store(0)
				cancel()
			}
			b.mu.Unlock()
		}
	}
}

func (b *Body) closeReader() {
	b.mu.Lock()
	r := b.r
	b.r = nil
	b.mu.Unlock()
	if r != nil {
		r.Close()
	}
}

func (b *Body) openReaderAt(offset int64) error {
	t, ok := b.src.torrentHandle()
	if !ok {
		return ErrClosed
	}
	r := t.Files()[b.file.index].NewReader()
	r.SetReadahead(b.src.readahead)
	if _, err := r.Seek(offset, io.SeekStart); err != nil {
		r.Close()
		return err
	}
	b.mu.Lock()
	old := b.r
	b.r = r
	b.mu.Unlock()
	if old != nil && old != r {
		// The replaced reader is never read again by this goroutine: close it
		// now instead of leaking it until the body is closed.
		old.Close()
	}
	return nil
}

// Verify compares the bytes delivered by this pass with the manifest.
func (b *Body) Verify(size int64, digest string) error {
	b.mu.Lock()
	n, sum := b.next, hex.EncodeToString(b.hash.Sum(nil))
	b.mu.Unlock()
	if n != size {
		return fmt.Errorf("%w: delivered %d of %d bytes", publicationintent.ErrIncompleteStream, n, size)
	}
	if sum != strings.ToLower(strings.TrimSpace(digest)) {
		return publicationintent.ErrSourceMismatch
	}
	return nil
}

// SourceError is the body's own terminal failure, if any.
func (b *Body) SourceError() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.srcErr
}

// Offset is the number of bytes delivered by this pass so far.
func (b *Body) Offset() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.next
}

// Stalls is the number of stall events this body recovered from or failed on.
func (b *Body) Stalls() int64 { return b.stall.Load() }

// Close stops the watchdog and the torrent reader, waits for the whole read
// cycle of every Read call in progress (a blocked read and any recovery it was
// performing) and only then releases the source for the next body. Safe to
// call more than once and from any goroutine: every caller, the first and
// any concurrent one, returns only once that cleanup is complete, with the
// same post-condition. The watchdog is waited for after the cycle: a cycle
// in progress registered it under the same lock Close read active under, so
// by the time the cycle ends it is counted, and Close never returns with a
// watchdog of this body still running.
func (b *Body) Close() error {
	b.mu.Lock()
	if b.closed {
		// A previous Close owns the cleanup; wait for it instead of
		// returning while the cycle, the watchdog or the release is pending.
		done := b.closeDone
		b.mu.Unlock()
		<-done
		return nil
	}
	b.closed = true // no further Read starts a cycle
	cancel := b.readCancel
	var cycle, watchdog chan struct{}
	if b.active > 0 {
		cycle = make(chan struct{})
		b.cycleDone = cycle
	}
	watchdog = b.watchdogDone
	b.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	b.cancel() // ends the attempt too: a pending read returns at once
	b.closeOnce.Do(func() { close(b.done) })
	if cycle != nil {
		<-cycle
	}
	if watchdog != nil {
		<-watchdog
	}
	b.closeReader()
	if b.stopSrcWatch != nil {
		b.stopSrcWatch()
	}
	b.src.release()
	close(b.closeDone)
	return nil
}

// Stager adapts a Source file to publicationintent.StreamingStager. The
// binding tuple must match exactly on every OpenBody: the intent's node, path,
// asset id and version identify one immutable source version, and the
// manifest size is re-checked by Source.File.
type Stager struct {
	Source     *Source
	FileIndex  int
	Size       int64
	NodeID     string
	SourcePath string
	AssetID    string
	// AssetVersion is the immutable version label of the source. Deriving it
	// from Source.InfoHash() keeps the manifest bound to the torrent content.
	AssetVersion string
}

// OpenBody implements publicationintent.StreamingStager.
func (s *Stager) OpenBody(ctx context.Context, nodeID, sourcePath, assetID, assetVersion string) (publicationintent.StreamingBody, error) {
	if s == nil || s.Source == nil || ctx == nil {
		return nil, publicationintent.ErrSourceMismatch
	}
	if nodeID != s.NodeID || sourcePath != s.SourcePath || assetID != s.AssetID || assetVersion != s.AssetVersion {
		return nil, fmt.Errorf("%w: streaming source binding mismatch", publicationintent.ErrSourceMismatch)
	}
	f, err := s.Source.File(ctx, s.FileIndex, s.Size)
	if err != nil {
		return nil, err
	}
	return f.OpenContext(ctx)
}
