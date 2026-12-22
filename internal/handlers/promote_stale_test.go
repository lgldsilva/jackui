package handlers

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// row is the download the entry of m belongs to.
func (m pendingMove) row(t *testing.T) downloads.Download {
	t.Helper()
	rows, err := m.store.List(t.Context(), 0)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %v (%v), want one", rows, err)
	}
	return rows[0]
}

func (m pendingMove) moveRow(t *testing.T, path string) {
	t.Helper()
	d := m.row(t)
	if err := m.store.SetFilePath(t.Context(), d.UserID, d.ID, path); err != nil {
		t.Fatal(err)
	}
}

func (m pendingMove) deleteRow(t *testing.T) {
	t.Helper()
	d := m.row(t)
	if _, err := m.store.DeleteScoped(t.Context(), d.UserID, d.ID, true); err != nil {
		t.Fatal(err)
	}
}

// staleBy are the ways a download leaves the source of its entry behind.
func staleBy() map[string]func(*testing.T, pendingMove) {
	return map[string]func(*testing.T, pendingMove){
		"removed":            func(t *testing.T, m pendingMove) { m.deleteRow(t) },
		"moved elsewhere":    func(t *testing.T, m pendingMove) { m.moveRow(t, "/elsewhere/movie.mkv") },
		"at the destination": func(t *testing.T, m pendingMove) { m.moveRow(t, m.dst) },
	}
}

func wantContent(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("%s = %q (%v), want %q", path, got, err, want)
	}
}

// The source path of an entry may hold another download by the time it is
// resumed: only the download the entry was made for may be moved.
func Test_Resume_NeverMovesAnotherDownload(t *testing.T) {
	for name, stale := range staleBy() {
		t.Run(name, func(t *testing.T) {
			m := newPendingMove(t)
			writeFile(t, m.src, []byte("another download"))
			stale(t, m)
			m.resume(t, true)
			wantContent(t, m.src, "another download")
			if _, err := os.Stat(m.dst); !os.IsNotExist(err) {
				t.Errorf("something reached the destination (%v)", err)
			}
			if m.kept(t) != 0 {
				t.Error("an entry that no longer means anything must go")
			}
		})
	}
}

// The same for the refused entry of a pack, once its conflict is gone.
func Test_RefusedResume_NeverMovesAnotherDownload(t *testing.T) {
	m := halfCopied(t)
	writeFile(t, filepath.Join(m.dst, "pending.txt"), []byte("foreign"))
	m.resume(t, true)
	if m.kept(t) != 1 {
		t.Fatal("the entry of a split pack was dropped")
	}
	m.deleteRow(t)
	for _, dir := range []string{m.src, m.dst} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(m.src, "other.txt"), []byte("another download"))
	m.resume(t, true)
	wantContent(t, filepath.Join(m.src, "other.txt"), "another download")
	if m.kept(t) != 0 {
		t.Error("an entry that no longer means anything must go")
	}
}

// The queue can be long: it is judged again when its turn comes.
func Test_Resume_NeverMovesAnotherDownload_AfterWaiting(t *testing.T) {
	for name, stale := range staleBy() {
		t.Run(name, func(t *testing.T) {
			m := newPendingMove(t)
			writeFile(t, m.src, []byte("ours"))
			tr := transfer.New(1)
			release := blockQueue(t, tr)
			ReconcilePendingTransfers(TransferResume{Pending: m.pending, Tracker: tr, Downloads: m.store, Streamer: streamer.NewForTesting()})
			stale(t, m)
			writeFile(t, m.src, []byte("another download"))
			release()
			wantContent(t, m.src, "another download")
			if m.kept(t) != 0 {
				t.Error("an entry that no longer means anything must go")
			}
		})
	}
}

func Test_Resume_WaitsWhenItsDownloadCannotBeRead(t *testing.T) {
	m := newPendingMove(t)
	writeFile(t, m.src, []byte("ours"))
	db := dbtest.NewDB(t)
	away, err := downloads.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	m.store = away
	m.resume(t, true)
	wantContent(t, m.src, "ours")
	if m.kept(t) != 1 {
		t.Error("the entry was dropped without an answer")
	}
}

// A single file is never split between both sides: refused, it needs no entry.
func Test_RefusedResume_OfASingleFileDropsItsEntry(t *testing.T) {
	m := newPendingMove(t)
	writeFile(t, m.src, []byte(ourContent))
	writeFile(t, m.dst, []byte(theirContent))
	m.resume(t, true)
	m.untouched(t)
	if m.kept(t) != 0 {
		t.Error("the entry was kept")
	}
}

// A refused entry does not own its destination, so a promotion made over it is
// refused in the request, not later in the queue.
func Test_Promote_OverARefusedEntryIsRefusedAtOnce(t *testing.T) {
	m := halfCopied(t)
	writeFile(t, filepath.Join(m.dst, "pending.txt"), []byte("foreign"))
	m.resume(t, true)
	d := m.row(t)
	if err := m.store.SetStatus(t.Context(), d.UserID, d.ID, downloads.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	plan, err := promotePreparePlan(&promoteOpts{store: m.store, sharedDir: filepath.Dir(m.dst), id: d.ID, pending: m.pending, tracker: transfer.New()})
	if plan != nil || err == nil {
		t.Errorf("plan = %v (%v), want a refusal", plan, err)
	}
	if m.kept(t) != 1 {
		t.Error("the refused entry must stay")
	}
}

// A panic (gin recovers it) while a batch is planned lets go of everything,
// the items planned before it included.
func Test_PromoteBatch_PanicHoldsNothing(t *testing.T) {
	store, srcDir, shared := hgAStore(t), t.TempDir(), t.TempDir()
	first := hgACompletedDownload(t, store, srcDir, "a.mkv")
	if err := store.SetStatus(t.Context(), first.UserID, first.ID, downloads.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	second, err := store.Create(t.Context(), downloads.Download{InfoHash: hgAValidHash, FileIndex: 7, Magnet: MagnetPrefix + hgAValidHash, Name: "b.mkv", FilePath: filepath.Join(srcDir, "b.mkv")})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus(t.Context(), second.UserID, second.ID, downloads.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(shared, "b.mkv"), []byte(theirContent)) // looks for an entry
	pending, err := transfer.OpenStore(nil)                            // panics when asked
	if err != nil {
		t.Fatal(err)
	}
	tr := transfer.New()
	o := &promoteOpts{store: store, sharedDir: shared, tracker: tr, pending: pending}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("no panic: the test proves nothing")
			}
		}()
		promoteBatchItems(o, &promoteReq{IDs: []int{first.ID, second.ID}}, tr)
	}()
	if got := tr.MovingPaths(); len(got) != 0 {
		t.Errorf("paths left = %v", got)
	}
}
