// Package publicationbridge is the production ProvenStager of the
// torrent_v1_pieces publication mode: it binds the tuple an intent names
// (node, staged path, asset, version) to the origin journaled at the
// intent's Create, admits the node's cached .torrent for that origin under
// both envelope policies, and serves the file as a proven body read into a
// per-body bounded cache (publicationstream). In loopback mode (Config.Swarm
// nil) the bytes come from the node's OWN torrent client over loopback
// (Config.Peers); in swarm mode (Config.Swarm set) they come from the
// torrent's swarm, announcing to Swarm.Trackers plus the metainfo's own
// trackers, with Peers optional. A caller that needs both modes builds two
// Stagers over distinct CacheRoots.
//
// EXPERIMENTAL and not wired: nothing in the server constructs a Stager, and
// no configuration turns one on. The Executor that would call it has a
// production Drive provider, destination guard and Authorizer
// (publicationdrive); none of them is wired either.
//
// What it proves (tests, real loopback seeder — in swarm mode too, as an
// exempt static peer — real PostgreSQL for the journal): a body is opened only for this node, only for a tuple the
// journal binds to exactly one origin (since migration 0021 the database
// refuses binding a tuple to a second origin at Create), only over a
// .torrent whose infohash is the origin's and that both policies admit with
// the origin's exact geometry. A refusal of the binding, the metainfo or the
// policies happens before the torrent's slot is taken: no cache directory,
// Source, client or peer connection exists. One Source per body: a second
// body for the same torrent while one is open is ErrBusy (a Source serves
// one reader at a time anyway). Opening ends with the attempt's context,
// including a wait on the disk coordinator or a cache re-hash. Closing the
// body closes its Source, gives its disk reservation back and removes its
// cache directory; Close ends every open body.
//
// Error classes, as publicationintent's sanitizer keeps them: a binding the
// journal refuses or a metainfo that cannot match its origin is
// ErrSourceMismatch (terminal for the intent); another node is ErrBinding;
// a cached .torrent that is missing, unreadable, of another torrent, or
// refused only for its envelope is ErrNoMetainfo (an ErrAdmission: the
// streamer never rewrites an existing file, so the intent retries until an
// operator restores it); a closed stager is an ErrClosed.
//
// The binding is first-come (migration 0021): whoever creates intents must
// authorize the source tuple for the owner before Create.
//
// What it does NOT prove or bound: that the node's client seeds the torrent,
// or that the swarm has a seeder (without one the pass stalls and fails,
// ErrStalled — in swarm mode after Swarm.StallTimeout); disk across
// bodies (each open body may use about Capacity on top of the node's own
// copy, and the number of open bodies is bounded only by the distinct
// torrents being published — set DiskBudget to admit them against the
// domain); memory (Memory bounds piece buffers only when its limit is
// finite); cache directories left by a crash for torrents never opened again
// (not swept, not charged to the budget); two stagers or processes sharing a
// CacheRoot (the busy check and the cleanup are per Stager); nor anything
// about the receiver.
package publicationbridge

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/diskbudget"
	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
	"github.com/lgldsilva/jackui/internal/publicationsource"
	"github.com/lgldsilva/jackui/internal/publicationstream"
)

var (
	// ErrInvalid: an invalid configuration or argument.
	ErrInvalid = fmt.Errorf("publicationbridge: invalid configuration or argument: %w", publicationsource.ErrInvalid)
	// ErrClosed: the stager was closed.
	ErrClosed = fmt.Errorf("publicationbridge: stager closed: %w", publicationsource.ErrClosed)
	// ErrNoMetainfo: the node holds no usable .torrent for the origin.
	ErrNoMetainfo = fmt.Errorf("publicationbridge: no usable cached metainfo for the origin: %w", publicationsource.ErrAdmission)
)

// OriginResolver binds a stager tuple to its journaled origin
// (publicationintent.Store.OriginForSource in production).
type OriginResolver interface {
	OriginForSource(ctx context.Context, ref publicationintent.SourceRef) (publicationintent.OriginIdentity, error)
}

// MetainfoStore returns the node's cached .torrent document for a v1
// infohash (DirMetainfo in production).
type MetainfoStore interface {
	Metainfo(ctx context.Context, infoHash metainfo.Hash) ([]byte, error)
}

// Config is a Stager's configuration. Every field but StallTimeout and
// DiskBudget is required.
type Config struct {
	// NodeID is this process's node: a tuple naming another node is refused.
	NodeID   string
	Origins  OriginResolver
	Metainfo MetainfoStore
	// Peers are the node's own torrent client, as loopback IP:port literals.
	// Required in loopback mode; optional in swarm mode (Swarm set).
	Peers []string
	// CacheRoot is an existing directory owned by this Stager alone, reached
	// through no symbolic link: each open body gets <CacheRoot>/<infohash>,
	// removed when the body closes.
	CacheRoot string
	// Capacity is each body's cache capacity (publicationstream.Config).
	Capacity     int64
	StallTimeout time.Duration
	// DiskBudget, when set, is the coordinator of CacheRoot's storage domain:
	// each body's Source reserves what its cache may still allocate, up to
	// Capacity.
	DiskBudget *diskbudget.Coordinator
	// Memory admits the piece buffers of the open bodies.
	Memory *publicationpiecesstream.MemoryBudget
	// Swarm, when set, opens every body's Source in swarm mode: its pieces
	// come from the torrent's swarm, announcing to Swarm.Trackers plus the
	// admitted metainfo's own trackers. nil is loopback mode (Peers only).
	Swarm *publicationstream.SwarmConfig
	// TrackerAllowed vets each metainfo tracker before a swarm Source may
	// announce to it (nil: netguard.PublicURLHost — never a private address).
	TrackerAllowed func(ctx context.Context, tracker string) bool
	// Checkpoints, when set, persists resume checkpoints of every body's pass
	// (one at least every CheckpointEvery bytes delivered) and lets a body
	// resume from one at a provider's acknowledged offset (#350). nil: every
	// pass starts at byte zero and a resumed upload re-reads its prefix.
	Checkpoints CheckpointStore
	// CheckpointEvery is the spacing of checkpoints; zero means
	// DefaultCheckpointEvery.
	CheckpointEvery int64
	// CheckpointAlign, when > 0, aligns every saved checkpoint to a multiple of
	// CheckpointAlign bytes (e.g. drivecrypt.BlockSize = 64 KiB so encrypted
	// Drive uploads resume straight at a sealed block boundary, #405). Zero
	// keeps the existing unaligned cadence.
	CheckpointAlign int64
	// IdleTTL, when positive, keeps a torrent's Source open across consecutive
	// bodies from the same torrent so swarm peer discovery is paid once per
	// torrent instead of once per file (#396). Opening a different torrent
	// evicts any other idle Source so cache usage stays bounded by Capacity.
	// Zero closes each Source immediately when its body closes.
	IdleTTL time.Duration
}

// Stager is a publicationintent.ProvenStager. Safe for concurrent use.
type Stager struct {
	cfg Config
	// ctx is the lifetime of every Source the stager opens: an attempt's
	// context ends a read (and an open in progress), never an open Source.
	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	closed bool
	// open holds one entry per torrent with a body open or opening; an entry
	// without a Source is an open in progress (the torrent is already busy).
	open map[metainfo.Hash]*entry

	// portsMu guards portsInUse, the swarm listen ports allocated to live
	// Sources from the configured base range (see allocateSwarmPort).
	portsMu    sync.Mutex
	portsInUse map[int]bool

	// beforeOpen is a test seam, nil in production: called once the
	// torrent's slot is taken, before the Source is opened.
	beforeOpen func()
}

var _ publicationintent.ProvenStager = (*Stager)(nil)

// New validates cfg and returns a Stager. It opens nothing.
func New(cfg Config) (*Stager, error) {
	if !nodelease.ValidNodeID(cfg.NodeID) || cfg.Origins == nil || cfg.Metainfo == nil || (len(cfg.Peers) == 0 && cfg.Swarm == nil) ||
		cfg.Memory == nil || cfg.Capacity <= 0 {
		return nil, fmt.Errorf("%w: node, origins, metainfo, peers (or swarm mode), memory budget and capacity are required", ErrInvalid)
	}
	if err := validCacheRoot(cfg.CacheRoot); err != nil {
		return nil, err
	}
	cfg.Peers = append([]string(nil), cfg.Peers...)
	cfg.Swarm = cloneSwarm(cfg.Swarm)
	ctx, cancel := context.WithCancel(context.Background())
	return &Stager{cfg: cfg, ctx: ctx, cancel: cancel, open: map[metainfo.Hash]*entry{}}, nil
}

// validCacheRoot requires an absolute, clean path to an existing directory
// reached through no symbolic link (publicationstream refuses a cache
// directory below one; refusing here keeps that a configuration error).
func validCacheRoot(root string) error {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return fmt.Errorf("%w: cache root %q must be an absolute clean path", ErrInvalid, root)
	}
	fi, err := os.Lstat(root)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("%w: cache root %q must be an existing directory, not a link", ErrInvalid, root)
	}
	if real, err := filepath.EvalSymlinks(root); err != nil || real != root {
		return fmt.Errorf("%w: cache root %q is reached through a symbolic link", ErrInvalid, root)
	}
	return nil
}

// Close ends every open body (their reads fail with ErrClosed) and refuses
// new ones; it returns once the Sources of the open bodies are closed. An
// open still in progress is cancelled, not waited for: it ends with
// ErrClosed and releases what it opened. Each body still removes its cache
// directory and frees its slot when it is closed.
func (s *Stager) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.closed = true
	// An entry still opening is left to acquire: s.cancel ends its open,
	// and acquire destroys it on seeing the stager closed. Idle entries have
	// no body left to release them, so Close destroys them directly.
	var closeOnly, destroyAll []*entry
	for _, e := range s.open {
		if e.idleTimer != nil {
			e.idleTimer.Stop()
			e.idleTimer = nil
		}
		if e.src == nil {
			continue
		}
		if e.inUse {
			closeOnly = append(closeOnly, e)
		} else {
			e.inUse = true
			destroyAll = append(destroyAll, e)
		}
	}
	s.mu.Unlock()
	s.cancel()
	for _, e := range closeOnly {
		e.close()
	}
	for _, e := range destroyAll {
		e.destroy()
	}
	return nil
}
