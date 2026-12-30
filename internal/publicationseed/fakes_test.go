package publicationseed

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
)

var testHash = strings.Repeat("ab", 20)

type fakeIntents struct {
	mu         sync.Mutex
	pending    []Candidate
	links      []Link
	orphans    []downloads.Download
	errs       map[string]string
	linked     map[string]int64
	unlinks    []string
	forgets    map[string]string
	refuse     bool
	unseedable int
	roots      []string
	unlinkErr  error
	// stateful: Link moves a pending candidate to links, Unlink moves a
	// link back to pending (its candidate kept in cands), Forget drops it —
	// the PG store's transitions, for multi-tick convergence tests.
	stateful bool
	cands    map[string]Candidate
	afters   []string // Pending's cursor per call
	// beyond holds pending candidates past the Pending batch: only
	// PendingTorrent sees them.
	beyond       []Candidate
	torrentCalls int
	torrentErr   error
}

func (f *fakeIntents) SeedRoots(context.Context) ([]string, error) { return f.roots, nil }

type fakeRoots struct{ got [][]string }

func (f *fakeRoots) SetRoots(r []string) { f.got = append(f.got, r) }

func (f *fakeIntents) Pending(_ context.Context, after string) ([]Candidate, error) {
	f.afters = append(f.afters, after)
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.pending), nil
}
func (f *fakeIntents) Linked(context.Context) ([]Link, error) { return f.links, nil }
func (f *fakeIntents) OrphanSeeds(context.Context) ([]downloads.Download, error) {
	return f.orphans, nil
}
func (f *fakeIntents) MarkUnseedable(context.Context, string) error {
	f.unseedable++
	return nil
}
func (f *fakeIntents) SetError(_ context.Context, id, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs[id] = reason
	return nil
}

func (f *fakeIntents) errsSnapshot() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]string, len(f.errs))
	for k, v := range f.errs {
		out[k] = v
	}
	return out
}

func (f *fakeIntents) Link(_ context.Context, id string, dl int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse {
		return false, nil
	}
	f.linked[id] = dl
	if f.stateful {
		i := slices.IndexFunc(f.pending, func(c Candidate) bool { return c.IntentID == id })
		if i < 0 {
			return false, nil
		}
		c := f.pending[i]
		f.cands[id] = c
		f.pending = slices.Delete(f.pending, i, i+1)
		f.links = append(f.links, Link{IntentID: id, OwnerID: c.OwnerID, SourcePath: c.SourcePath, Requested: true, DownloadID: dl})
	}
	return true, nil
}

// dropLink removes id's link; the caller holds mu.
func (f *fakeIntents) dropLink(id string) {
	f.links = slices.DeleteFunc(f.links, func(l Link) bool { return l.IntentID == id })
}

func (f *fakeIntents) linkedTo(id string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.linked[id]
}
func (f *fakeIntents) Unlink(_ context.Context, id string, _ int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unlinkErr != nil {
		return f.unlinkErr
	}
	f.unlinks = append(f.unlinks, id)
	if f.stateful {
		f.dropLink(id)
		if c, ok := f.cands[id]; ok {
			f.pending = append(f.pending, c)
		}
	}
	return nil
}
func (f *fakeIntents) Forget(_ context.Context, id string, _ int64, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgets[id] = reason
	if f.stateful {
		f.dropLink(id)
	}
	return nil
}

type fakeDownloads struct {
	rows      map[int]*downloads.Download
	created   []downloads.Download
	deleted   []int
	nextID    int
	existing  *downloads.Download // returned by CreateSeedingFromFile instead of a new row
	createErr error
	other     bool        // OtherCompletedRow
	vanished  map[int]int // Get answers ErrNoRows this many times, then the row
	deleteErr error       // DeleteScoped fails (the row survives)
	byKeyErr  error       // GetByKey fails for a key with no row
}

func (f *fakeDownloads) CreateSeedingFromFile(_ context.Context, d downloads.Download) (*downloads.Download, error) {
	f.created = append(f.created, d)
	if f.createErr != nil {
		return nil, f.createErr
	}
	if f.existing != nil {
		return f.existing, nil
	}
	for _, r := range f.rows {
		if r.UserID == d.UserID && r.InfoHash == d.InfoHash && r.FileIndex == d.FileIndex {
			return r, nil // ON CONFLICT DO NOTHING: the existing row
		}
	}
	f.nextID++
	d.ID, d.KeepSeeding, d.Status = f.nextID, true, downloads.StatusCompleted
	f.rows[d.ID] = &d
	return &d, nil
}
func (f *fakeDownloads) Get(_ context.Context, _, id int) (*downloads.Download, error) {
	if f.vanished[id] > 0 {
		f.vanished[id]--
		return nil, sql.ErrNoRows
	}
	if r, ok := f.rows[id]; ok {
		return r, nil
	}
	return nil, sql.ErrNoRows
}
func (f *fakeDownloads) GetByKey(_ context.Context, userID int, hash string, idx int) (*downloads.Download, error) {
	for _, r := range f.rows {
		if r.UserID == userID && r.InfoHash == hash && r.FileIndex == idx {
			return r, nil
		}
	}
	if f.byKeyErr != nil {
		return nil, f.byKeyErr
	}
	return nil, sql.ErrNoRows
}
func (f *fakeDownloads) DeleteScoped(_ context.Context, _, id int, _ bool) (*downloads.Download, error) {
	if f.deleteErr != nil {
		return nil, f.deleteErr
	}
	f.deleted = append(f.deleted, id)
	delete(f.rows, id)
	return nil, nil
}

// OtherCompletedRow mirrors the store: another live (not archived) completed
// row of the torrent, or the forced answer.
func (f *fakeDownloads) OtherCompletedRowExcept(_ context.Context, hash string, except []int64) (bool, error) {
	for id, r := range f.rows {
		if !slices.Contains(except, int64(id)) && r.InfoHash == hash && r.Status == downloads.StatusCompleted && !r.Archived() {
			return true, nil
		}
	}
	return f.other, nil
}

type fakeSeeder struct {
	mu        sync.Mutex
	pinned    map[metainfo.Hash]bool
	drops     int
	dropSeed  int
	ensured   []string
	files     int           // cached file count; 0 = no metadata
	empty     map[int]bool  // files of zero bytes
	noMeta    bool          // ResolveMetainfo fails
	resolves  int           // ResolveMetainfo calls
	block     chan struct{} // ResolveMetainfo waits on it when set
	entered   chan struct{} // ResolveMetainfo signals its entry when set (buffered)
	relocated map[metainfo.Hash]bool
	relocate  bool                        // EnsureActive opens on the relocated storage
	tracker   bool                        // MatchesSeedTrackerCached
	refused   bool                        // TrackerRefused
	twins     []map[metainfo.Hash][]int64 // SyncTwins calls
	// ensureErr fails EnsureActive; ensureBlock/ensureEntered gate it so a
	// test can hold one activation in flight.
	ensureErr     error
	ensureBlock   chan struct{}
	ensureEntered chan struct{}
	// afterRelocated runs once, right after IsRelocated answered.
	afterRelocated func()
}

func newFakeSeeder() *fakeSeeder {
	return &fakeSeeder{tracker: true, pinned: map[metainfo.Hash]bool{}, relocated: map[metainfo.Hash]bool{}, files: 1, relocate: true}
}

func (f *fakeSeeder) PinSeed(h metainfo.Hash)   { f.mu.Lock(); f.pinned[h] = true; f.mu.Unlock() }
func (f *fakeSeeder) UnpinSeed(h metainfo.Hash) { f.mu.Lock(); delete(f.pinned, h); f.mu.Unlock() }
func (f *fakeSeeder) Drop(metainfo.Hash)        { f.mu.Lock(); f.drops++; f.mu.Unlock() }
func (f *fakeSeeder) DropSeed(h metainfo.Hash) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropSeed++
	delete(f.pinned, h)
	return errors.New("viewer active")
}
func (f *fakeSeeder) EnsureActive(_ context.Context, magnet string) (metainfo.Hash, error) {
	f.mu.Lock()
	f.ensured = append(f.ensured, magnet)
	var h metainfo.Hash
	_ = h.FromHexString(strings.TrimPrefix(magnet, "magnet:?xt=urn:btih:"))
	f.relocated[h] = f.relocate
	block, entered, err := f.ensureBlock, f.ensureEntered, f.ensureErr
	f.mu.Unlock()
	if entered != nil {
		entered <- struct{}{}
	}
	if block != nil {
		<-block
	}
	return h, err
}
func (f *fakeSeeder) ResolveMetainfo(_ context.Context, _ string) (metainfo.Hash, error) {
	f.mu.Lock()
	f.resolves++
	block, entered := f.block, f.entered
	f.mu.Unlock()
	if entered != nil {
		entered <- struct{}{}
	}
	if block != nil {
		<-block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noMeta {
		return metainfo.Hash{}, errors.New("no peers")
	}
	f.files = 1
	return metainfo.Hash{}, nil
}
func (f *fakeSeeder) CachedFileLengths(metainfo.Hash) ([]int64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	lengths := make([]int64, f.files)
	for i := range lengths {
		if !f.empty[i] {
			lengths[i] = 1
		}
	}
	return lengths, f.files > 0
}
func (f *fakeSeeder) IsRelocated(h metainfo.Hash) bool {
	f.mu.Lock()
	relocated, after := f.relocated[h], f.afterRelocated
	f.afterRelocated = nil
	f.mu.Unlock()
	if after != nil {
		after()
	}
	return relocated
}
func (f *fakeSeeder) TwinPaths(map[metainfo.Hash][]int64) map[metainfo.Hash]map[string]int64 {
	return nil
}
func (f *fakeSeeder) WithdrawTwin(metainfo.Hash) {}
func (f *fakeSeeder) SyncTwins(wanted map[metainfo.Hash][]int64) {
	f.twins = append(f.twins, wanted)
}
func (f *fakeSeeder) TrackerRefused(metainfo.Hash, int64) bool    { return f.refused }
func (f *fakeSeeder) MatchesSeedTrackerCached(metainfo.Hash) bool { return f.tracker }

func (f *fakeSeeder) counts() (resolves, drops, ensured int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resolves, f.drops, len(f.ensured)
}

func newFakes() (*Reconciler, *fakeIntents, *fakeDownloads, *fakeSeeder) {
	in := &fakeIntents{errs: map[string]string{}, linked: map[string]int64{}, forgets: map[string]string{}, cands: map[string]Candidate{}}
	dl := &fakeDownloads{rows: map[int]*downloads.Download{}, vanished: map[int]int{}}
	sd := newFakeSeeder()
	return &Reconciler{Intents: in, Downloads: dl, Seeder: sd}, in, dl, sd
}

func (f *fakeSeeder) IsSeedPinned(h metainfo.Hash) bool { return f.pinned[h] }
