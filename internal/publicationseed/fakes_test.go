package publicationseed

import (
	"context"
	"database/sql"
	"errors"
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
	errs       map[string]string
	linked     map[string]int64
	unlinks    []string
	refuse     bool
	unseedable int
}

func (f *fakeIntents) Pending(context.Context) ([]Candidate, error) { return f.pending, nil }
func (f *fakeIntents) Linked(context.Context) ([]Link, error)       { return f.links, nil }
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
	if f.refuse {
		return false, nil
	}
	f.linked[id] = dl
	return true, nil
}
func (f *fakeIntents) Unlink(_ context.Context, id string, _ int64, clear bool) error {
	f.unlinks = append(f.unlinks, id+map[bool]string{true: "+clear", false: ""}[clear])
	return nil
}

type fakeDownloads struct {
	rows     map[int]*downloads.Download
	created  []downloads.Download
	deleted  []int
	nextID   int
	existing *downloads.Download // returned by CreateSeedingFromFile instead of a new row
}

func (f *fakeDownloads) CreateSeedingFromFile(_ context.Context, d downloads.Download) (*downloads.Download, error) {
	f.created = append(f.created, d)
	if f.existing != nil {
		return f.existing, nil
	}
	f.nextID++
	d.ID, d.KeepSeeding, d.Status = f.nextID, true, downloads.StatusCompleted
	f.rows[d.ID] = &d
	return &d, nil
}
func (f *fakeDownloads) Get(_ context.Context, _, id int) (*downloads.Download, error) {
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
func (f *fakeDownloads) KeptSeeds(context.Context) ([]downloads.Download, error) {
	var out []downloads.Download
	for _, r := range f.rows {
		if r.KeepSeeding {
			out = append(out, *r)
		}
	}
	return out, nil
}

type fakeSeeder struct {
	mu        sync.Mutex
	pinned    map[metainfo.Hash]bool
	drops     int
	dropSeed  int
	ensured   []string
	files     int  // cached file count; 0 = no metadata
	noMeta    bool // ResolveMetainfo fails
	relocated map[metainfo.Hash]bool
	relocate  bool // EnsureActive opens on the relocated storage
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
	defer f.mu.Unlock()
	f.ensured = append(f.ensured, magnet)
	var h metainfo.Hash
	_ = h.FromHexString(strings.TrimPrefix(magnet, "magnet:?xt=urn:btih:"))
	f.relocated[h] = f.relocate
	return h, nil
}
func (f *fakeSeeder) ResolveMetainfo(_ context.Context, magnet string) (metainfo.Hash, error) {
	if f.noMeta {
		return metainfo.Hash{}, errors.New("no peers")
	}
	return metainfo.Hash{}, nil
}
func (f *fakeSeeder) CachedFileCount(metainfo.Hash) (int, bool) { return f.files, f.files > 0 }
func (f *fakeSeeder) IsRelocated(h metainfo.Hash) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.relocated[h]
}

func newFakes() (*Reconciler, *fakeIntents, *fakeDownloads, *fakeSeeder) {
	in := &fakeIntents{errs: map[string]string{}, linked: map[string]int64{}}
	dl := &fakeDownloads{rows: map[int]*downloads.Download{}}
	sd := newFakeSeeder()
	return &Reconciler{Intents: in, Downloads: dl, Seeder: sd}, in, dl, sd
}
