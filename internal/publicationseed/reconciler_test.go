package publicationseed

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
)

func hashOf(t *testing.T) metainfo.Hash {
	t.Helper()
	var h metainfo.Hash
	if err := h.FromHexString(testHash); err != nil {
		t.Fatal(err)
	}
	return h
}

func driveCopy(t *testing.T, size int) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "movie.mkv"), make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func candidate(root string) Candidate {
	return Candidate{IntentID: "pub-1", OwnerID: 5, SourcePath: "swarm/" + testHash + "/0", DisplayName: "movie.mkv", ContentSize: 5, SeedPath: root}
}

func TestTickSeedsAVerifiedCopy(t *testing.T) {
	root := driveCopy(t, 5)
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
	if got.UserID != 5 || got.InfoHash != testHash || got.FileIndex != 0 || got.FilePath != filepath.Join(root, "movie.mkv") ||
		got.FileSize != 5 || got.Name != "movie.mkv" || got.Magnet != "magnet:?xt=urn:btih:"+testHash {
		t.Fatalf("row = %+v", got)
	}
	if in.linked["pub-1"] != 1 || in.unseedable != 1 {
		t.Fatalf("linked = %v unseedable=%d", in.linked, in.unseedable)
	}
	if !sd.pinned[hashOf(t)] || sd.drops != 1 || len(sd.ensured) != 1 || sd.ensured[0] != "magnet:?xt=urn:btih:"+testHash {
		t.Fatalf("seeder = %+v", sd)
	}
	if _, wrote := in.errsSnapshot()["pub-1"]; wrote {
		t.Fatal("a healthy activation must not write an error (Link cleared it)")
	}
}

func TestTickRecordsWhyACopyCannotSeed(t *testing.T) {
	root := driveCopy(t, 4)
	r, in, dl, _ := newFakes()
	mk := func(id string, mut func(*Candidate)) Candidate {
		c := candidate(root)
		c.IntentID = id
		mut(&c)
		return c
	}
	in.pending = []Candidate{
		mk("mount", func(c *Candidate) { c.SeedPath = filepath.Join(root, "not-mounted") }),
		mk("missing", func(c *Candidate) { c.DisplayName = "nope.mkv" }),
		mk("size", func(*Candidate) {}),
		mk("traversal", func(c *Candidate) { c.DisplayName = "../movie.mkv" }),
		mk("source", func(c *Candidate) { c.SourcePath = "swarm/nothex/1" }),
		mk("unchanged", func(c *Candidate) { c.DisplayName, c.SeedError = "nope.mkv", errMissing.Error() }),
	}
	r.Tick(context.Background())

	want := map[string]error{"mount": errMountUnavailable, "missing": errMissing, "size": errSize, "traversal": errUnsafeName, "source": errInvalidSource}
	got := in.errsSnapshot()
	if len(got) != len(want) {
		t.Fatalf("errors = %v (an unchanged error is not rewritten)", got)
	}
	for id, err := range want {
		if got[id] != err.Error() {
			t.Fatalf("%s: %q, want %q", id, got[id], err)
		}
	}
	if len(dl.created) != 0 || len(in.linked) != 0 {
		t.Fatalf("seeded a refused copy: %+v %v", dl.created, in.linked)
	}
}

// A lone verified file of a multi-file torrent is an incomplete pack: it
// waits (no resolve, no row) until every file is verified (#356).
func TestTickRefusesMultiFileTorrents(t *testing.T) {
	r, in, dl, sd := newFakes()
	sd.files = 3
	in.pending = []Candidate{candidate(driveCopy(t, 5))}
	r.Tick(context.Background())
	r.wg.Wait()
	if in.errsSnapshot()["pub-1"] != errPackIncomplete.Error() || len(dl.created) != 0 || sd.resolves != 0 {
		t.Fatalf("errs=%v created=%d resolves=%d", in.errs, len(dl.created), sd.resolves)
	}
}

func packRoot(t *testing.T, files map[string]int) string {
	t.Helper()
	root := t.TempDir()
	for name, size := range files {
		if err := os.WriteFile(filepath.Join(root, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func packCandidate(root, id, name string, idx int, size int64) Candidate {
	return Candidate{IntentID: id, OwnerID: 5, SourcePath: "swarm/" + testHash + "/" + strconv.Itoa(idx),
		DisplayName: name, ContentSize: size, SeedPath: root}
}

// #356: a complete multi-file pack seeds as the original torrent — one
// keep_seeding row per file, every intent linked, one activation.
func TestTickSeedsCompleteMultiFilePack(t *testing.T) {
	root := packRoot(t, map[string]int{"a.mkv": 3, "b.mkv": 4, "c.srt": 2})
	r, in, dl, sd := newFakes()
	sd.files = 3
	in.pending = []Candidate{
		packCandidate(root, "pub-c", "c.srt", 2, 2),
		packCandidate(root, "pub-a", "a.mkv", 0, 3),
		packCandidate(root, "pub-b", "b.mkv", 1, 4),
	}
	r.Tick(context.Background())
	r.wg.Wait()

	if len(dl.created) != 3 {
		t.Fatalf("created = %+v, want one row per file", dl.created)
	}
	for _, wantIdx := range []int{0, 1, 2} {
		row := dl.created[wantIdx] // created in file-index order
		if row.FileIndex != wantIdx || row.InfoHash != testHash || row.UserID != 5 {
			t.Fatalf("row %d = %+v", wantIdx, row)
		}
	}
	if dl.created[1].FilePath != filepath.Join(root, "b.mkv") || dl.created[1].FileSize != 4 {
		t.Fatalf("file-1 row = %+v", dl.created[1])
	}
	if in.linkedTo("pub-a") == 0 || in.linkedTo("pub-b") == 0 || in.linkedTo("pub-c") == 0 {
		t.Fatalf("linked = %v, want every intent linked", in.linked)
	}
	if !sd.pinned[hashOf(t)] || len(sd.ensured) != 1 {
		t.Fatalf("seeder ensured=%v pinned=%v, want exactly one activation", sd.ensured, sd.pinned)
	}
	if errs := in.errsSnapshot(); len(errs) != 0 {
		t.Fatalf("healthy pack wrote errors: %v", errs)
	}
}

// A pack with a file still unverified waits: no rows, one shared reason.
func TestTickPackWaitsForEveryFile(t *testing.T) {
	root := packRoot(t, map[string]int{"a.mkv": 3, "c.srt": 2})
	r, in, dl, sd := newFakes()
	sd.files = 3
	in.pending = []Candidate{
		packCandidate(root, "pub-a", "a.mkv", 0, 3),
		packCandidate(root, "pub-c", "c.srt", 2, 2),
	}
	r.Tick(context.Background())
	r.wg.Wait()
	if len(dl.created) != 0 {
		t.Fatalf("partial pack created rows: %+v", dl.created)
	}
	for _, id := range []string{"pub-a", "pub-c"} {
		if in.errsSnapshot()[id] != errPackIncomplete.Error() {
			t.Fatalf("errs=%v, want pack-incomplete for %s", in.errsSnapshot(), id)
		}
	}
}

// Two pack files with the same mount path (flat publications from before
// folder publishing, or a torrent naming a file twice) cannot both seed:
// they would be the same Drive object path.
func TestTickPackRefusesDuplicateMountNames(t *testing.T) {
	root := packRoot(t, map[string]int{"same.mkv": 3})
	r, in, dl, sd := newFakes()
	sd.files = 2
	in.pending = []Candidate{
		packCandidate(root, "pub-a", "same.mkv", 0, 3),
		packCandidate(root, "pub-b", "same.mkv", 1, 4),
	}
	r.Tick(context.Background())
	r.wg.Wait()
	if len(dl.created) != 0 || in.errsSnapshot()["pub-a"] != errDuplicateSeedName.Error() {
		t.Fatalf("created=%+v errs=%v, want duplicate-name refusal", dl.created, in.errsSnapshot())
	}
}

// Missing metainfo is resolved in the background: the tick does not wait for
// it, reports errNoMetadata, and seeds on a later tick once it is cached.
func TestTickResolvesMetadataInTheBackground(t *testing.T) {
	r, in, dl, sd := newFakes()
	sd.files, sd.block, sd.entered = 0, make(chan struct{}), make(chan struct{}, 4)
	in.pending = []Candidate{candidate(driveCopy(t, 5))}
	done := make(chan struct{})
	go func() { r.Tick(context.Background()); r.Tick(context.Background()); close(done) }()
	for _, ch := range []chan struct{}{done, sd.entered} {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("Tick blocked on the metadata resolve, or the resolve never started")
		}
	}
	if resolves, _, _ := sd.counts(); resolves != 1 || in.errsSnapshot()["pub-1"] != errNoMetadata.Error() || len(dl.created) != 0 {
		t.Fatalf("resolves=%d errs=%v created=%d (one resolve in flight per torrent)", resolves, in.errsSnapshot(), len(dl.created))
	}
	close(sd.block)
	r.wg.Wait()
	in.pending[0].SeedError = errNoMetadata.Error()
	r.Tick(context.Background())
	r.wg.Wait()
	if got := in.linkedTo("pub-1"); got != 1 {
		t.Fatalf("not seeded once the metainfo is cached: %d", got)
	}
}

// A failed resolve is not retried before the backoff.
func TestTickBacksOffAFailedResolve(t *testing.T) {
	r, in, _, sd := newFakes()
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	r.now = clock.now
	sd.files, sd.noMeta = 0, true
	in.pending = []Candidate{candidate(driveCopy(t, 5))}
	r.Tick(context.Background())
	r.wg.Wait()
	clock.add(resolveBackoff - time.Second)
	r.Tick(context.Background())
	r.wg.Wait()
	if resolves, _, _ := sd.counts(); resolves != 1 {
		t.Fatalf("resolves = %d, want 1 within the backoff", resolves)
	}
	clock.add(2 * time.Second)
	r.Tick(context.Background())
	r.wg.Wait()
	if resolves, _, _ := sd.counts(); resolves != 2 || in.errsSnapshot()["pub-1"] != errNoMetadata.Error() {
		t.Fatalf("resolves = %d errs=%v, want a retry after the backoff", resolves, in.errsSnapshot())
	}
}

// A seed links to a kept row (another destination of the same file) but
// never to a download of the owner: that one is seeded from Downloads.
func TestTickRefusesAnUnusableExistingRow(t *testing.T) {
	stopped := time.Now()
	for name, tc := range map[string]struct {
		row  *downloads.Download
		want error
	}{
		"downloading": {&downloads.Download{ID: 9, Status: downloads.StatusDownloading}, errExisting},
		"stopped":     {&downloads.Download{ID: 9, Status: downloads.StatusCompleted, KeepSeeding: true, SeedStoppedAt: &stopped}, errExisting},
		"own":         {&downloads.Download{ID: 9, Status: downloads.StatusCompleted}, errOwnDownload},
	} {
		r, in, dl, sd := newFakes()
		dl.existing = tc.row
		in.pending = []Candidate{candidate(driveCopy(t, 5))}
		r.Tick(context.Background())
		r.wg.Wait()
		if in.errsSnapshot()["pub-1"] != tc.want.Error() || len(in.linked) != 0 || len(sd.pinned) != 0 {
			t.Fatalf("%s: errs=%v linked=%v pinned=%v", name, in.errs, in.linked, sd.pinned)
		}
	}
	r, in, dl, sd := newFakes()
	dl.existing = &downloads.Download{ID: 9, Status: downloads.StatusCompleted, KeepSeeding: true, InfoHash: testHash, Magnet: bareMagnet(hashOf(t))}
	in.pending = []Candidate{candidate(driveCopy(t, 5))}
	r.Tick(context.Background())
	r.wg.Wait()
	if in.linked["pub-1"] != 9 || !sd.pinned[hashOf(t)] || len(sd.ensured) != 1 {
		t.Fatalf("kept row of another destination: linked=%v ensured=%v", in.linked, sd.ensured)
	}
}

// A DB error recording the row is not blamed on the mount.
func TestTickReportsARecordFailure(t *testing.T) {
	r, in, dl, _ := newFakes()
	dl.createErr = errors.New("db down")
	in.pending = []Candidate{candidate(driveCopy(t, 5))}
	r.Tick(context.Background())
	if in.errsSnapshot()["pub-1"] != errRecordSeed.Error() {
		t.Fatalf("errs = %v", in.errs)
	}
}

// An add that finds the torrent already active (a stream on the cache
// storage) is reported as "in use", and later ticks retry the activation.
func TestActivationOnAHandleInUseIsRetried(t *testing.T) {
	r, in, dl, sd := newFakes()
	sd.relocate = false
	in.pending = []Candidate{candidate(driveCopy(t, 5))}
	r.Tick(context.Background())
	r.wg.Wait()
	if in.errsSnapshot()["pub-1"] != errInUse.Error() {
		t.Fatalf("errs = %v", in.errs)
	}
	in.pending = nil
	in.links = []Link{{IntentID: "pub-1", OwnerID: 5, SourcePath: "swarm/" + testHash + "/0", Requested: true, DownloadID: 1, SeedError: errInUse.Error()}}
	r.Tick(context.Background())
	r.wg.Wait()
	if _, drops, ensured := sd.counts(); drops != 2 || ensured != 2 {
		t.Fatalf("drops=%d ensured=%d, want a second Drop+EnsureActive", drops, ensured)
	}
	sd.relocate = true
	r.Tick(context.Background())
	r.wg.Wait()
	if in.errsSnapshot()["pub-1"] != "" || dl.rows[1] == nil {
		t.Fatalf("released handle: errs=%v", in.errsSnapshot())
	}
}

// Only the node holding the lock reconciles (two primaries overlap during a
// start-first rollout).
func TestTickNeedsTheLock(t *testing.T) {
	for name, l := range map[string]*fakeLock{"held elsewhere": {}, "lock error": {err: errors.New("db down")}} {
		r, in, _, _ := newFakes()
		r.Lock = l
		in.pending = []Candidate{candidate(driveCopy(t, 5))}
		r.Tick(context.Background())
		if in.unseedable != 0 || len(in.errsSnapshot()) != 0 || len(in.linked) != 0 {
			t.Fatalf("%s: reconciled without the lock", name)
		}
	}
	r, in, _, _ := newFakes()
	l := &fakeLock{ok: true}
	r.Lock = l
	r.Tick(context.Background())
	if in.unseedable != 1 || l.released != 1 {
		t.Fatalf("unseedable=%d released=%d", in.unseedable, l.released)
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

// Every tick (even one that does not hold the lock: this node's streamer
// still reads the mounts) publishes the seed roots whose stats are bounded.
func TestTickPublishesTheSeedRoots(t *testing.T) {
	r, in, _, _ := newFakes()
	roots := &fakeRoots{}
	r.Roots, r.Lock = roots, &fakeLock{}
	in.roots = []string{"/mnt/gdrive/jackui"}
	r.Tick(context.Background())
	if len(roots.got) != 1 || len(roots.got[0]) != 1 || roots.got[0][0] != "/mnt/gdrive/jackui" {
		t.Fatalf("roots = %v", roots.got)
	}
}

// #356: a pack published as a folder seeds from <seed_path>/<remote_dir>/
// <name>, so files sharing a name in different folders seed together.
func TestTickSeedsAPackFromItsFolderLayout(t *testing.T) {
	root := t.TempDir()
	for rel, size := range map[string]int{"Show/S1/e01.mkv": 3, "Show/S2/e01.mkv": 4, "Show/info.nfo": 2} {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r, in, dl, sd := newFakes()
	sd.files = 3
	a := packCandidate(root, "pub-a", "e01.mkv", 0, 3)
	a.RemoteDir = "Show/S1"
	b := packCandidate(root, "pub-b", "e01.mkv", 1, 4)
	b.RemoteDir = "Show/S2"
	c := packCandidate(root, "pub-c", "info.nfo", 2, 2)
	c.RemoteDir = "Show"
	in.pending = []Candidate{a, b, c}
	r.Tick(context.Background())
	r.wg.Wait()
	if len(dl.created) != 3 || dl.created[1].FilePath != filepath.Join(root, "Show/S2/e01.mkv") || dl.created[2].FilePath != filepath.Join(root, "Show/info.nfo") {
		t.Fatalf("created = %+v", dl.created)
	}
	if len(sd.ensured) != 1 || len(in.errsSnapshot()) != 0 {
		t.Fatalf("ensured=%v errs=%v", sd.ensured, in.errsSnapshot())
	}
}

// A pack folder that is a symlink (it could leave the mount) or missing
// keeps the pack from seeding.
func TestTickPackFolderMustBeARealDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "e01.mkv"), make([]byte, 3), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "Show")); err != nil {
		t.Fatal(err)
	}
	r, in, dl, sd := newFakes()
	sd.files = 2
	a := packCandidate(root, "pub-a", "e01.mkv", 0, 3)
	a.RemoteDir = "Show"
	b := packCandidate(root, "pub-b", "e02.mkv", 1, 3)
	b.RemoteDir = "Missing"
	in.pending = []Candidate{a, b}
	r.Tick(context.Background())
	r.wg.Wait()
	if len(dl.created) != 0 || in.errsSnapshot()["pub-a"] != errMissing.Error() {
		t.Fatalf("created=%+v errs=%v, want the symlinked folder refused", dl.created, in.errsSnapshot())
	}
}

func TestBlockedTrackerDoesNotSeed(t *testing.T) {
	r, in, dl, sd := newFakes()
	sd.tracker = false
	in.pending = []Candidate{candidate(driveCopy(t, 5))}
	r.Tick(context.Background())
	r.wg.Wait()
	if len(dl.created) != 0 || len(sd.ensured) != 0 || in.errsSnapshot()["pub-1"] != trackerBlocked {
		t.Fatal("tracker policy bypass")
	}
}
