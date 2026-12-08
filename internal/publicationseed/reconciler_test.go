package publicationseed

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
)

var testHash = strings.Repeat("ab", 20)

type fakeIntents struct {
	mu      sync.Mutex
	pending []Candidate
	links   []Link
	errs    map[string]string
	linked  map[string]int64
	unlinks []string
	refuse  bool
}

func (f *fakeIntents) Pending(context.Context) ([]Candidate, error) { return f.pending, nil }
func (f *fakeIntents) Linked(context.Context) ([]Link, error)       { return f.links, nil }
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
func (f *fakeIntents) Unlink(_ context.Context, id string, dl int64, clear bool) error {
	f.unlinks = append(f.unlinks, id+map[bool]string{true: "+clear", false: ""}[clear])
	return nil
}

type fakeDownloads struct {
	rows    map[int]*downloads.Download
	created []downloads.Download
	deleted []int
	nextID  int
}

func (f *fakeDownloads) CreateSeedingFromFile(_ context.Context, d downloads.Download) (*downloads.Download, error) {
	f.created = append(f.created, d)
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

type fakeSeeder struct {
	mu       sync.Mutex
	pinned   map[metainfo.Hash]bool
	drops    int
	dropSeed int
	ensured  []string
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
	f.mu.Unlock()
	return metainfo.Hash{}, errors.New("no peers")
}

func newFakes() (*Reconciler, *fakeIntents, *fakeDownloads, *fakeSeeder) {
	in := &fakeIntents{errs: map[string]string{}, linked: map[string]int64{}}
	dl := &fakeDownloads{rows: map[int]*downloads.Download{}}
	sd := &fakeSeeder{pinned: map[metainfo.Hash]bool{}}
	return &Reconciler{Intents: in, Downloads: dl, Seeder: sd}, in, dl, sd
}

func hashOf(t *testing.T) metainfo.Hash {
	t.Helper()
	var h metainfo.Hash
	if err := h.FromHexString(testHash); err != nil {
		t.Fatal(err)
	}
	return h
}

func candidate(root string) Candidate {
	return Candidate{IntentID: "pub-1", OwnerID: 5, SourcePath: "swarm/" + testHash + "/2", DisplayName: "movie.mkv", ContentSize: 5, SeedPath: root}
}

func TestTickSeedsAVerifiedCopy(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "movie.mkv"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, in, dl, sd := newFakes()
	c := candidate(root)
	c.SeedError = "old"
	in.pending = []Candidate{c}
	r.Tick(context.Background())
	r.wg.Wait()

	if len(dl.created) != 1 {
		t.Fatalf("created = %+v", dl.created)
	}
	got := dl.created[0]
	if got.UserID != 5 || got.InfoHash != testHash || got.FileIndex != 2 || got.FilePath != filepath.Join(root, "movie.mkv") ||
		got.FileSize != 5 || got.Name != "movie.mkv" || got.Magnet != "magnet:?xt=urn:btih:"+testHash {
		t.Fatalf("row = %+v", got)
	}
	if in.linked["pub-1"] != 1 {
		t.Fatalf("linked = %v", in.linked)
	}
	if !sd.pinned[hashOf(t)] || sd.drops != 1 || len(sd.ensured) != 1 || sd.ensured[0] != "magnet:?xt=urn:btih:"+testHash {
		t.Fatalf("seeder = %+v", sd)
	}
}

func TestTickRecordsWhyACopyCannotSeed(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "movie.mkv"), []byte("1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, in, dl, _ := newFakes()
	missing := candidate(t.TempDir())
	missing.IntentID = "missing"
	wrongSize := candidate(root)
	wrongSize.IntentID = "size"
	traversal := candidate(root)
	traversal.IntentID, traversal.DisplayName = "traversal", "../movie.mkv"
	badSource := candidate(root)
	badSource.IntentID, badSource.SourcePath = "source", "swarm/nothex/1"
	unchanged := candidate(t.TempDir())
	unchanged.IntentID, unchanged.SeedError = "unchanged", errMissing.Error()
	in.pending = []Candidate{missing, wrongSize, traversal, badSource, unchanged}
	r.Tick(context.Background())

	want := map[string]string{"missing": errMissing.Error(), "size": errSize.Error(), "traversal": errUnsafeName.Error(), "source": errInvalidSource.Error()}
	if len(in.errs) != len(want) {
		t.Fatalf("errors = %v, want %v (an unchanged error is not rewritten)", in.errs, want)
	}
	for id, reason := range want {
		if in.errs[id] != reason {
			t.Fatalf("%s: %q, want %q", id, in.errs[id], reason)
		}
	}
	if len(dl.created) != 0 || len(in.linked) != 0 {
		t.Fatalf("seeded a refused copy: %+v %v", dl.created, in.linked)
	}
}

// A request withdrawn between the row and the link: the fresh row is undone.
func TestTickUndoesARowWhoseRequestWasWithdrawn(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "movie.mkv"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, in, dl, sd := newFakes()
	in.pending, in.refuse = []Candidate{candidate(root)}, true
	r.Tick(context.Background())
	if len(dl.deleted) != 1 || sd.dropSeed != 1 || len(sd.ensured) != 0 {
		t.Fatalf("deleted=%v dropSeed=%d ensured=%v", dl.deleted, sd.dropSeed, sd.ensured)
	}
}

func TestTickReconcilesLinks(t *testing.T) {
	r, in, dl, sd := newFakes()
	src := "swarm/" + testHash + "/2"
	other := "swarm/" + strings.Repeat("cd", 20) + "/0"
	dl.rows[10] = &downloads.Download{ID: 10, KeepSeeding: true}
	dl.rows[11] = &downloads.Download{ID: 11, KeepSeeding: true}
	dl.rows[12] = &downloads.Download{ID: 12} // the owner's own download
	in.links = []Link{
		{IntentID: "stopped", OwnerID: 5, SourcePath: other, DownloadID: 10},
		{IntentID: "kept", OwnerID: 5, SourcePath: src, Requested: true, DownloadID: 11},
		{IntentID: "removed", OwnerID: 5, SourcePath: src, Requested: true, DownloadID: 99},
		{IntentID: "own", OwnerID: 5, SourcePath: other, DownloadID: 12},
		{IntentID: "garbage", OwnerID: 5, SourcePath: "swarm/x/1", DownloadID: 13},
	}
	r.Tick(context.Background())

	if strings.Join(in.unlinks, ",") != "stopped,removed+clear,own" {
		t.Fatalf("unlinks = %v", in.unlinks)
	}
	if len(dl.deleted) != 1 || dl.deleted[0] != 10 || dl.rows[12] == nil {
		t.Fatalf("deleted = %v, want only the kept seed row of the withdrawn request", dl.deleted)
	}
	if sd.dropSeed != 1 || !sd.pinned[hashOf(t)] {
		t.Fatalf("seeder = %+v", sd)
	}
}

// Withdrawing one of two links to one torrent keeps it seeding for the other.
func TestTickKeepsATorrentAnotherLinkSeeds(t *testing.T) {
	r, in, dl, sd := newFakes()
	src := "swarm/" + testHash + "/2"
	dl.rows[10] = &downloads.Download{ID: 10, KeepSeeding: true}
	dl.rows[11] = &downloads.Download{ID: 11, KeepSeeding: true}
	in.links = []Link{
		{IntentID: "stopped", OwnerID: 5, SourcePath: src, DownloadID: 10},
		{IntentID: "kept", OwnerID: 5, SourcePath: "swarm/" + testHash + "/3", Requested: true, DownloadID: 11},
	}
	r.Tick(context.Background())
	if sd.dropSeed != 0 || !sd.pinned[hashOf(t)] || len(dl.deleted) != 1 {
		t.Fatalf("dropSeed=%d pinned=%v deleted=%v", sd.dropSeed, sd.pinned, dl.deleted)
	}
}

func TestRunTicksUntilCancelled(t *testing.T) {
	r, in, _, _ := newFakes()
	r.Interval = time.Millisecond
	in.pending = []Candidate{{IntentID: "x", SourcePath: "bad"}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	deadline := time.After(5 * time.Second)
	for {
		if _, ok := in.errsSnapshot()["x"]; ok {
			break
		}
		select {
		case <-deadline:
			t.Fatal("Run never ticked")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	<-done
}
