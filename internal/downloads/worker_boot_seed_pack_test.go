package downloads

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

const (
	bootPackHash  = "aabbccddeeff00112233445566778899aabbccdd"
	bootOtherHash = "1111111111111111111111111111111111111111"
	bootPlainHash = "2222222222222222222222222222222222222222"
)

// bootSeedRecorder counts what a boot pass asks of the streamer.
type bootSeedRecorder struct {
	mu        sync.Mutex
	activated []string
	matched   map[string]int
	err       error
}

func (r *bootSeedRecorder) wire(w *Worker) {
	r.matched = map[string]int{}
	w.activateSeed = func(_ context.Context, magnet string) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.activated = append(r.activated, strings.TrimPrefix(magnet, magnetBTIH))
		return r.err
	}
	w.matchesSeed = func(h metainfo.Hash) bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.matched[h.HexString()]++
		return h.HexString() != bootPlainHash
	}
}

const magnetBTIH = "magnet:?xt=urn:btih:"

// addCompleted stores one completed row per file of a torrent.
func addCompleted(t *testing.T, store *Store, user int, hash string, files int) []Download {
	t.Helper()
	ctx := context.Background()
	rows := make([]Download, 0, files)
	for i := range files {
		d, err := store.Create(ctx, Download{UserID: user, InfoHash: hash, FileIndex: i, FilePath: "x.mkv",
			FileSize: 1, Name: "x", Magnet: magnetBTIH + hash})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetStatus(ctx, user, d.ID, StatusCompleted); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, *d)
	}
	return rows
}

// A pack has one completed row per file. Booting must open its torrent once,
// not once per file: 4670 rows kept a core busy for 23 minutes in production.
func TestAutoSeedCompletedActivatesEachTorrentOnce(t *testing.T) {
	w, store, _ := newRemoveWorker(t)
	addCompleted(t, store, 1, bootPackHash, 5)
	addCompleted(t, store, 2, bootPackHash, 2) // another user's copy
	addCompleted(t, store, 1, bootOtherHash, 1)
	addCompleted(t, store, 1, bootPlainHash, 4)
	rec := &bootSeedRecorder{}
	rec.wire(w)

	w.autoSeedCompleted()

	slices.Sort(rec.activated)
	if want := []string{bootOtherHash, bootPackHash}; !slices.Equal(rec.activated, want) {
		t.Fatalf("activated %v, want each seed-tracker torrent once: %v", rec.activated, want)
	}
	for h, n := range rec.matched {
		if n != 1 {
			t.Errorf("tracker of %s looked up %d times, want 1 (it parses the .torrent)", h, n)
		}
	}
}

// A stopped file must not hide a sibling that still wants the torrent seeded,
// and a torrent with every row stopped stays down.
func TestAutoSeedCompletedLooksPastStoppedRows(t *testing.T) {
	w, store, _ := newRemoveWorker(t)
	pack := addCompleted(t, store, 1, bootPackHash, 3)
	stopped := addCompleted(t, store, 1, bootOtherHash, 2)
	// ListAll's order is not part of this contract: leave only one row, at
	// either end, able to seed.
	for _, d := range append(stopped, pack[0], pack[1]) {
		stopSeedRow(t, store, d.ID)
	}
	rec := &bootSeedRecorder{}
	rec.wire(w)

	w.autoSeedCompleted()

	if want := []string{bootPackHash}; !slices.Equal(rec.activated, want) {
		t.Fatalf("activated %v, want %v", rec.activated, want)
	}
}

func stopSeedRow(t *testing.T, store *Store, id int) {
	t.Helper()
	if _, err := store.db.ExecContext(context.Background(),
		`UPDATE downloads SET seed_stopped_at=? WHERE id=?`, time.Now().UTC(), id); err != nil {
		t.Fatal(err)
	}
}

// A failed activation is reported and does not stop the other torrents.
func TestAutoSeedCompletedSurvivesFailure(t *testing.T) {
	w, store, _ := newRemoveWorker(t)
	addCompleted(t, store, 1, bootPackHash, 2)
	addCompleted(t, store, 1, bootOtherHash, 2)
	rec := &bootSeedRecorder{err: errors.New("no metadata")}
	rec.wire(w)

	w.autoSeedCompleted()

	if len(rec.activated) != 2 {
		t.Fatalf("activated %v, want both torrents tried once", rec.activated)
	}
}

// The boot drop pass is per torrent too.
func TestDropCompletedNonSeedHandlesOncePerTorrent(t *testing.T) {
	w, store, drops := newRemoveWorker(t)
	addCompleted(t, store, 1, bootPackHash, 4)
	addCompleted(t, store, 1, bootPlainHash, 4)
	// Kept rows take the pinning pass, which checks the tracker as well.
	for i := range 3 {
		if _, err := store.CreateSeedingFromFile(context.Background(), Download{UserID: 2, InfoHash: bootPlainHash, FileIndex: i,
			FilePath: "/mnt/drive/x.mkv", FileSize: 1, Name: "x", Magnet: magnetBTIH + bootPlainHash}); err != nil {
			t.Fatal(err)
		}
	}
	rec := &bootSeedRecorder{}
	rec.wire(w)

	w.dropCompletedNonSeedHandles()

	if calls := drops.calls(); len(calls) != 1 || calls[0].HexString() != bootPlainHash {
		t.Fatalf("drops = %v, want %s once", calls, bootPlainHash)
	}
	for h, n := range rec.matched {
		if n != 1 {
			t.Errorf("tracker of %s looked up %d times, want 1", h, n)
		}
	}
}
