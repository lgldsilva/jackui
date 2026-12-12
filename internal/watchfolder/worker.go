package watchfolder

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

const (
	defaultScanBudget = 5 * time.Minute
	driveItemTimeout  = 30 * time.Minute
	// maxDriveAttempts bounds the batch runs of one claim that end in a
	// transient error before it fails drive_gave_up.
	maxDriveAttempts = 10
	maxClaimsPerScan = 50
	stopWait         = 10 * time.Second
	purgeEvery       = time.Hour
)

// Alias is a resolved first-level folder.
type Alias struct {
	Name string
	Kind string // config.WatchKindLocal or config.WatchKindDrive
	// Local: the owner's destination base and sub-folder, already checked
	// against the owner's destinations at wiring (BadDest when not).
	Base, Subdir string
	BadDest      bool
	// Drive: the destination and the node that runs the publication.
	Account, Logical, Node string
}

func (a Alias) drive() bool { return a.Kind == config.WatchKindDrive }

// destination is the ledger's dedup key: the resolved target, not the
// alias name (two aliases to one destination dedup together).
func (a Alias) destination() string {
	if a.drive() {
		return "drive:" + a.Account + "/" + a.Logical
	}
	return "local:" + a.Base
}

// Downloads enqueues whole-torrent rows (downloads.Store).
type Downloads interface {
	EnqueueWatched(ctx context.Context, d downloads.Download, opt downloads.WatchOptions, after downloads.AfterEnqueue) (*downloads.Download, bool, error)
}

// DriveFunc prepares and runs a direct Drive batch (publicationrequest);
// seed asks to keep seeding every published file from Drive.
type DriveFunc func(ctx context.Context, userID int64, r publicationrequest.DirectBatchRequest, seed bool) (publicationrequest.BatchProgress, error)

// MetainfoSaver persists a .torrent in the node's metainfo cache.
type MetainfoSaver interface {
	SaveMetainfo(mi *metainfo.MetaInfo) error
}

// Notifier tells the owner (push.Sender).
type Notifier interface {
	NotifyUserAt(ctx context.Context, userID int, title, body, url string) error
}

// Config wires a Worker.
type Config struct {
	// Root is the absolute torrents/ folder.
	Root      string
	Interval  time.Duration
	Aliases   map[string]Alias
	Owner     func(ctx context.Context) (int, error)
	Ledger    *Ledger
	Lock      Locker
	Downloads Downloads
	Drive     DriveFunc // nil: Drive aliases fail with drive_disabled
	Metainfo  MetainfoSaver
	Notify    Notifier // optional
	// Resolve checks a local alias' base/subdir against the owner's
	// destinations for every item (DestinationService.Resolve), so an
	// owner created or fixed after boot needs no restart; nil keeps the
	// alias as configured.
	Resolve func(owner int, base, subdir string) (string, string, error)
	// TrackerAllowed filters stored trackers (nil: public hosts only).
	TrackerAllowed func(ctx context.Context, tracker string) bool
	Now            func() time.Time
	ScanBudget     time.Duration
	StatTimeout    time.Duration
}

// Worker polls the watch folder.
type Worker struct {
	cfg       Config
	stat      *boundedfs.FS
	stable    map[string]fileSig
	rotation  int
	lastPurge time.Time
	logged    map[string]bool

	running atomic.Bool
	scans   sync.WaitGroup
	cancel  context.CancelFunc
	done    chan struct{}
}

// New validates cfg.
func New(cfg Config) (*Worker, error) {
	if cfg.Root == "" || cfg.Owner == nil || cfg.Ledger == nil || cfg.Lock == nil || cfg.Downloads == nil || cfg.Metainfo == nil || len(cfg.Aliases) == 0 {
		return nil, errors.New("watchfolder: incomplete config")
	}
	if cfg.Interval <= 0 {
		cfg.Interval = 30 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.ScanBudget <= 0 {
		cfg.ScanBudget = defaultScanBudget
	}
	return &Worker{cfg: cfg, stat: boundedfs.New(cfg.StatTimeout), stable: map[string]fileSig{}, logged: map[string]bool{}}, nil
}

// Start runs a scan now and then every Interval, in the background.
func (w *Worker) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel, w.done = cancel, make(chan struct{})
	go w.loop(ctx)
}

// Stop ends the loop and waits (bounded: a scan stuck on a dead mount is
// abandoned, not waited for) for the running scan.
func (w *Worker) Stop() {
	if w.cancel == nil {
		return
	}
	w.cancel()
	<-w.done
	waited := make(chan struct{})
	go func() { w.scans.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(stopWait):
		log.Printf("watchfolder: a scan is still blocked after %s (unresponsive mount?); not waiting for it", stopWait)
	}
}

func (w *Worker) loop(ctx context.Context) {
	defer close(w.done)
	t := time.NewTicker(w.cfg.Interval)
	defer t.Stop()
	for {
		w.kick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// kick starts a scan unless the previous one is still running.
func (w *Worker) kick(ctx context.Context) {
	if !w.running.CompareAndSwap(false, true) {
		log.Printf("watchfolder: previous scan still running; skipping this tick")
		return
	}
	w.scans.Add(1)
	go func() {
		defer w.scans.Done()
		defer w.running.Store(false)
		w.Scan(ctx)
	}()
}

// Scan runs one full pass: recover what _processing holds, claim the
// stable files, process them (local first, within the scan budget) and
// purge old _done folders.
func (w *Worker) Scan(ctx context.Context) {
	owner, err := w.cfg.Owner(ctx)
	if err != nil {
		w.logOnce("owner", "watchfolder: owner unavailable, scan skipped: %v", err)
		return
	}
	delete(w.logged, "owner")
	release, ok, err := w.cfg.Lock.TryLock(ctx)
	if err != nil || !ok {
		return
	}
	defer release()
	deadline := w.cfg.Now().Add(w.cfg.ScanBudget)
	w.scanFolder(ctx, owner, deadline)
	// Started items need no folder: they run even while the share is away.
	w.runStarted(ctx, deadline)
}

// scanFolder processes what the folder holds (claimed and new files).
func (w *Worker) scanFolder(ctx context.Context, owner int, deadline time.Time) {
	root, err := w.openRoot()
	if err != nil {
		w.logOnce("root", "watchfolder: watch folder unavailable, nothing scanned: %v", err)
		return
	}
	defer root.Close()
	delete(w.logged, "root")
	if err := w.ensureReserved(root); err != nil {
		w.logOnce("reserved", "watchfolder: cannot prepare the reserved folders: %v", err)
		return
	}
	jobs := append(w.recover(root), w.discover(ctx, root, owner)...)
	for _, j := range orderJobs(jobs, w.cfg.Aliases) {
		if ctx.Err() != nil || w.cfg.Now().After(deadline) {
			break
		}
		w.run(ctx, root, owner, j)
	}
	if now := w.cfg.Now(); now.Sub(w.lastPurge) >= purgeEvery {
		w.lastPurge = now
		if n := purgeDone(root, now); n > 0 {
			log.Printf("watchfolder: purged %d _done folder(s) older than %d days", n, doneKeepDays)
		}
	}
}

// openRoot checks torrents/ under a deadline (a dead network mount must not
// hang the scan) and opens it as the confinement root. It is never created:
// a missing folder means the share is not there.
func (w *Worker) openRoot() (*os.Root, error) {
	fi, err := w.stat.Lstat(w.cfg.Root)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() || fi.Mode()&fs.ModeSymlink != 0 {
		return nil, errors.New("not a real directory")
	}
	root, err := os.OpenRoot(w.cfg.Root)
	if err != nil {
		return nil, err
	}
	// The folder checked must be the one opened (not swapped for a link
	// in between).
	if got, err := root.Stat("."); err != nil || !os.SameFile(fi, got) {
		_ = root.Close()
		return nil, errors.New("torrents/ changed while it was opened")
	}
	return root, nil
}

// ensureReserved creates _processing and _done owner-only and _failed with
// torrents/' own mode (the share user moves files back from there).
// Permission fixes are best-effort.
func (w *Worker) ensureReserved(root *os.Root) error {
	mode := fs.FileMode(0o755)
	if fi, err := root.Lstat("."); err == nil {
		mode = fi.Mode().Perm()
	}
	for dir, perm := range map[string]fs.FileMode{dirProcessing: 0o700, dirDone: 0o700, dirFailed: mode} {
		if err := ensureDir(root, dir, perm); err != nil {
			return err
		}
		if err := root.Chmod(dir, perm); err != nil {
			w.logOnce("chmod:"+dir, "watchfolder: cannot set the mode of %s (continuing): %v", dir, err)
		}
	}
	return nil
}

// logOnce logs a message once per key until the key is cleared.
func (w *Worker) logOnce(key, format string, args ...any) {
	if w.logged[key] {
		return
	}
	if len(w.logged) > 1000 {
		clear(w.logged)
	}
	w.logged[key] = true
	log.Printf(format, args...)
}
