package publicationseed

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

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
}

func (f *fakeIntents) SeedRoots(context.Context) ([]string, error) { return f.roots, nil }

type fakeRoots struct{ got [][]string }

func (f *fakeRoots) SetRoots(r []string) { f.got = append(f.got, r) }

func (f *fakeIntents) Pending(context.Context) ([]Candidate, error) { return f.pending, nil }
func (f *fakeIntents) Linked(context.Context) ([]Link, error)       { return f.links, nil }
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
	return true, nil
}

func (f *fakeIntents) linkedTo(id string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.linked[id]
}
func (f *fakeIntents) Unlink(_ context.Context, id string, _ int64) error {
	f.unlinks = append(f.unlinks, id)
	return nil
}
func (f *fakeIntents) Forget(_ context.Context, id string, _ int64, reason string) error {
	f.forgets[id] = reason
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
}

func (f *fakeDownloads) CreateSeedingFromFile(_ context.Context, d downloads.Download) (*downloads.Download, error) {
	f.created = append(f.created, d)
	if f.createErr != nil {
		return nil, f.createErr
	}
	if f.existing != nil {
		return f.existing, nil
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
func (f *fakeDownloads) DeleteScoped(_ context.Context, _, id int, _ bool) (*downloads.Download, error) {
	f.deleted = append(f.deleted, id)
	delete(f.rows, id)
	return nil, nil
}
func (f *fakeDownloads) OtherCompletedRow(context.Context, string, int) (bool, error) {
	return f.other, nil
}

type fakeSeeder struct {
	mu        sync.Mutex
	pinned    map[metainfo.Hash]bool
	drops     int
	dropSeed  int
	ensured   []string
	files     int           // cached file count; 0 = no metadata
	noMeta    bool          // ResolveMetainfo fails
	resolves  int           // ResolveMetainfo calls
	block     chan struct{} // ResolveMetainfo waits on it when set
	entered   chan struct{} // ResolveMetainfo signals its entry when set (buffered)
	relocated map[metainfo.Hash]bool
	relocate  bool // EnsureActive opens on the relocated storage
	tracker   bool // MatchesSeedTrackerCached
	// ensureErr fails EnsureActive; ensureBlock/ensureEntered gate it so a
	// test can hold one activation in flight.
	ensureErr     error
	ensureBlock   chan struct{}
	ensureEntered chan struct{}
}

func newFakeSeeder() *fakeSeeder {
	return &fakeSeeder{pinned: map[metainfo.Hash]bool{}, relocated: map[metainfo.Hash]bool{}, files: 1, relocate: true}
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
func (f *fakeSeeder) CachedFileCount(metainfo.Hash) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files, f.files > 0
}
func (f *fakeSeeder) IsRelocated(h metainfo.Hash) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.relocated[h]
}
func (f *fakeSeeder) MatchesSeedTrackerCached(metainfo.Hash) bool { return f.tracker }

func (f *fakeSeeder) counts() (resolves, drops, ensured int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resolves, f.drops, len(f.ensured)
}

type fakeLock struct {
	ok       bool
	err      error
	released int
}

func (l *fakeLock) TryLock(context.Context) (func(), bool, error) {
	if l.err != nil || !l.ok {
		return nil, false, l.err
	}
	return func() { l.released++ }, true, nil
}

// fakeClock is a settable now().
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newFakes() (*Reconciler, *fakeIntents, *fakeDownloads, *fakeSeeder) {
	in := &fakeIntents{errs: map[string]string{}, linked: map[string]int64{}, forgets: map[string]string{}}
	dl := &fakeDownloads{rows: map[int]*downloads.Download{}, vanished: map[int]int{}}
	sd := newFakeSeeder()
	return &Reconciler{Intents: in, Downloads: dl, Seeder: sd}, in, dl, sd
}
