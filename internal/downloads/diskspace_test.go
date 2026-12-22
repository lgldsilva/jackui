package downloads

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/anacrolix/torrent"

	"github.com/lgldsilva/jackui/internal/streamer"
)

func captureNtfy(t *testing.T, w *Worker) *atomic.Int64 {
	t.Helper()
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { n.Add(1) }))
	t.Cleanup(srv.Close)
	w.ntfyBaseURL, w.ntfyTopic = srv.URL, "t"
	return &n
}

func TestFits_KeepsASmallMargin(t *testing.T) {
	const gb = 1 << 30
	for _, c := range []struct {
		free, missing int64
		want          bool
	}{
		{0, 0, true},
		{0, 1, false},
		{100, 100, false}, // 2% on top
		{102, 100, true},
		{100 * gb, 100 * gb, false},
		{100*gb + spaceMarginMax, 100 * gb, true}, // the margin is capped
		{100*gb + spaceMarginMax - 1, 100 * gb, false},
	} {
		if got := fits(c.free, c.missing); got != c.want {
			t.Errorf("fits(%d, %d) = %v, want %v", c.free, c.missing, got, c.want)
		}
	}
}

// Only a KNOWN shortage blocks, and nothing is asked when nothing is missing.
func TestSpaceShort(t *testing.T) {
	w := &Worker{}
	target := spaceTarget{missing: 1000, files: func() []*torrent.File { return nil }}
	for name, c := range map[string]struct {
		free  int64
		known bool
		want  bool
	}{
		"room": {2000, true, false}, "full": {0, true, true}, "short": {900, true, true},
		"unknown (hung or unlimited mount)": {0, false, false},
	} {
		w.space.free = func(string) (int64, bool) { return c.free, c.known }
		if _, _, short := w.spaceShort(context.Background(), "/x", target); short != c.want {
			t.Errorf("%s: short = %v, want %v", name, short, c.want)
		}
	}
	w.space.free = func(string) (int64, bool) { t.Fatal("asked with nothing missing"); return 0, true }
	if _, _, short := w.spaceShort(context.Background(), "/x", spaceTarget{}); short {
		t.Error("a complete target never lacks space")
	}
}

// Blocks already allocated to a partial file are written over: resuming it
// needs only the rest, while a sparse file's declared size counts for nothing.
func TestMissingOnDisk_CountsAllocatedBlocks(t *testing.T) {
	store := dlwNewStore(t)
	dir := t.TempDir()
	w := dlwNewWorker(t, store, dir, "")
	_, files, hashHex := prioPack(t)
	d := prioRow(t, store, 1, hashHex, 0)
	target := fileTarget(parseHash(hashHex), []Download{d}, files[:2])
	size := files[0].Length()
	if target.missing != 2*size {
		t.Fatalf("missing = %d, want %d", target.missing, 2*size)
	}
	part := filepath.Join(dir, files[0].Path()) + partSuffix
	if err := os.MkdirAll(filepath.Dir(part), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(part, size); err != nil { // sparse: nothing allocated
		t.Fatal(err)
	}
	if got, ok := w.missingOnDisk(context.Background(), target); !ok || got != 2*size {
		t.Fatalf("sparse part file: missing = %d %v, want %d", got, ok, 2*size)
	}
	fh, err := os.OpenFile(part, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fh.Write(make([]byte, size)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(fh.Sync(), fh.Close()); err != nil {
		t.Fatal(err)
	}
	if got, ok := w.missingOnDisk(context.Background(), target); !ok || got != size {
		t.Fatalf("written part file: missing = %d %v, want %d", got, ok, size)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := w.missingOnDisk(ctx, target); ok {
		t.Fatal("a cancelled init has no answer")
	}
}

func TestMemberFiles_ResolvesAutoAndDedupes(t *testing.T) {
	_, files, _ := prioPack(t)
	best := pickBestFile(files)
	got := memberFiles([]Download{{FileIndex: 2}, {FileIndex: FileIndexAuto}, {FileIndex: 2}}, files)
	if want := []*torrent.File{files[2], files[best]}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %d files, want the picked one and the best one", len(got))
	}
	if memberFiles([]Download{{}}, nil) != nil {
		t.Fatal("no files, no members")
	}
}

func TestDiskPauseReason(t *testing.T) {
	w := &Worker{}
	known := true
	w.space.free = func(string) (int64, bool) { return 3 << 29, known }
	reason := func(dir string, need int64, err error) string {
		return w.faultPause(streamer.WriteFault{Dir: "/dl", Err: err}).reason(dir, need)
	}
	pathErr := &os.PathError{Op: "write", Path: "/secret/a.part", Err: syscall.EIO}
	cases := []struct{ got, want string }{
		{reason("/dl", 3<<30, syscall.ENOSPC), "disk full: 1.5 GB free on /dl, 3.0 GB needed"},
		{reason("", 0, syscall.ENOSPC), "disk full: 1.5 GB free"},
		{reason("/dl", 9, pathErr), "write error on /dl: input/output error"},
		{reason("", 9, pathErr), "write error: input/output error"},
		{reason("", 0, errors.New("x")), "write error: storage refused the data"},
	}
	known = false
	cases = append(cases, struct{ got, want string }{reason("/dl", 12, syscall.ENOSPC), "disk full: no space left on /dl, 12 B needed"})
	shared := w.faultPause(streamer.WriteFault{Err: errors.New("x"), ReadOnly: true}).reason("", 0)
	cases = append(cases, struct{ got, want string }{shared, "write error: the missing data overlaps a completed file, which is read-only"})
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("reason = %q, want %q", c.got, c.want)
		}
		if !(Download{Status: StatusPaused, Error: c.got}).PausedByDisk() {
			t.Errorf("%q is not recognised as a disk pause", c.got)
		}
	}
	for _, d := range []Download{
		{Status: StatusPaused}, {Status: StatusPaused, Error: "timeout waiting for metadata"},
		{Status: StatusFailed, Error: "write error: x"},
	} {
		if d.PausedByDisk() {
			t.Errorf("%+v is not a disk pause", d)
		}
	}
}

// Every account shares one notification topic: a full filesystem says so once,
// whatever the folder.
func TestShouldNotify_OncePerFilesystem(t *testing.T) {
	var g spaceGuard
	now, dir := time.Now(), t.TempDir()
	for i, c := range []struct {
		dir  string
		at   time.Duration
		want bool
	}{
		{filepath.Join(dir, "alice"), 0, true}, {filepath.Join(dir, "bob", "Movies"), time.Minute, false},
		{"/proc", time.Minute, true}, {"", time.Minute, true}, {"", time.Minute, false},
		{dir, spaceNotifyEvery, true},
	} {
		if got := g.shouldNotify(c.dir, now.Add(c.at)); got != c.want {
			t.Errorf("case %d = %v, want %v", i, got, c.want)
		}
	}
}

// Only a downloading row can be paused by the disk; a concurrent user pause,
// completion or removal wins.
func TestPauseDownloading_OnlyDownloadingRows(t *testing.T) {
	store := dlwNewStore(t)
	ctx := context.Background()
	_, _, hashHex := prioPack(t)
	live, queued, paused := prioRow(t, store, 1, hashHex, 0), prioRow(t, store, 2, hashHex, 1), prioRow(t, store, 1, hashHex, 2)
	for id, st := range map[int]string{live.ID: StatusDownloading, paused.ID: StatusPaused} {
		if err := store.SetStatus(ctx, 1, id, st); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.PauseDownloading(ctx, []int{live.ID, queued.ID, paused.ID, 9999}, "disk full: /x")
	if err != nil || !reflect.DeepEqual(got, []int{live.ID}) {
		t.Fatalf("paused %v, %v; want only %d", got, err, live.ID)
	}
	if d, _ := store.Get(ctx, 1, paused.ID); d.Error != "" {
		t.Fatalf("a user-paused row got the reason %q", d.Error)
	}
	if d, _ := store.Get(ctx, 2, queued.ID); d.Status != StatusQueued {
		t.Fatalf("queued row is now %q", d.Status)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.PauseDownloading(canceled, []int{live.ID}, "x"); err == nil {
		t.Fatal("want the store error")
	}
}

// A fault pauses the rows of every owner of that torrent, notifies once, drops
// the torrent, and leaves other torrents alone.
func TestOnWriteFault_PausesAllOwnersOfTheTorrent(t *testing.T) {
	store := dlwNewStore(t)
	ctx := context.Background()
	w := dlwNewWorker(t, store, t.TempDir(), "")
	posts := captureNtfy(t, w)
	rec := &dropRecorder{}
	w.drop = rec.drop
	tor, files, hashHex := prioPack(t)
	mine, theirs := prioRow(t, store, 1, hashHex, 0), prioRow(t, store, 2, hashHex, 1)
	second, other := prioRow(t, store, 1, hashHex, 2), prioRow(t, store, 1, "aa"+hashHex[2:], 0)
	for _, d := range []Download{mine, theirs, second, other} {
		if err := store.SetStatus(ctx, d.UserID, d.ID, StatusDownloading); err != nil {
			t.Fatal(err)
		}
	}
	prioTrack(w, mine, tor, files[0])
	prioTrack(w, second, tor, files[2])
	cancelled := false
	w.registerGroupPending(Group{Members: []Download{theirs}}, func() { cancelled = true })
	w.pendingWant[theirs.ID] = files[1]

	fault := streamer.WriteFault{Torrent: tor, Hash: tor.InfoHash(), Name: "Pack", Dir: "/dl", Err: syscall.EIO}
	w.onWriteFault(fault)

	for _, d := range []Download{mine, theirs, second} {
		if got, _ := store.Get(ctx, d.UserID, d.ID); got.Status != StatusPaused || got.Error == "" {
			t.Errorf("row %d = %q %q, want paused with a reason", d.ID, got.Status, got.Error)
		}
	}
	if got, _ := store.Get(ctx, 1, other.ID); got.Status != StatusDownloading {
		t.Errorf("another torrent's row is now %q", got.Status)
	}
	if len(w.tracked) != 0 || len(w.pending) != 0 || !cancelled {
		t.Errorf("tracked %d, pending %d, init cancelled %v", len(w.tracked), len(w.pending), cancelled)
	}
	for i := range 3 {
		wantPrio(t, files, i, torrent.PiecePriorityNone, "its row is paused")
	}
	if calls := rec.calls(); len(calls) != 1 || calls[0] != tor.InfoHash() {
		t.Errorf("dropped %v, want the torrent nobody downloads any more", calls)
	}
	waitFor(t, "the notification", func() bool { return posts.Load() == 1 })

	w.onWriteFault(fault) // no row left: no-op
	w.registerGroupPending(Group{Members: []Download{other}}, func() {})
	close(w.stop)
	w.onWriteFault(streamer.WriteFault{Hash: parseHash(other.InfoHash), Err: syscall.EIO})
	if got, _ := store.Get(ctx, 1, other.ID); got.Status != StatusDownloading {
		t.Error("a stopped worker must not touch rows")
	}
}

// Every way of starting a target is refused without space, and none of them
// marks a file wanted.
func TestAdmitTarget_BlocksEveryStartPath(t *testing.T) {
	ctx := context.Background()
	start := map[string]func(*Worker, Group, *torrent.Torrent){
		"single": func(w *Worker, g Group, tor *torrent.Torrent) {
			if _, _, ok := w.initTarget(ctx, &g.Members[0], tor.InfoHash(), tor); ok {
				t.Error("single: admitted")
			}
		},
		"group": func(w *Worker, g Group, tor *torrent.Torrent) {
			w.applyFilePriorities(ctx, g, tor.InfoHash(), tor)
		},
		"adopted sibling": func(w *Worker, g Group, tor *torrent.Torrent) { w.adoptSiblings(ctx, g, tor) },
	}
	for name, run := range start {
		store := dlwNewStore(t)
		w := dlwNewWorker(t, store, t.TempDir(), "")
		w.space.free = func(string) (int64, bool) { return 0, true }
		tor, files, hashHex := prioPack(t)
		d := prioRow(t, store, 1, hashHex, 1)
		if err := store.SetStatus(ctx, 1, d.ID, StatusDownloading); err != nil {
			t.Fatal(err)
		}
		run(w, Group{UserID: 1, Members: []Download{d}}, tor)
		if got, _ := store.Get(ctx, 1, d.ID); got.Status != StatusPaused || got.Error == "" {
			t.Errorf("%s: row = %q %q, want paused with the reason", name, got.Status, got.Error)
		}
		wantPrio(t, files, 1, torrent.PiecePriorityNone, name+" has no space")
	}
}
