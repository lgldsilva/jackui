package publicationseed

import (
	"context"
	"os"
	"path/filepath"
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

// The primary must hold the metainfo (so the add opens the relocated
// storage) and v1 seeds single-file torrents only.
func TestTickNeedsSingleFileMetadata(t *testing.T) {
	for name, tc := range map[string]struct {
		noMeta bool
		files  int
		want   error
	}{
		"no metadata":    {noMeta: true, files: 1, want: errNoMetadata},
		"nothing cached": {files: 0, want: errNoMetadata},
		"multi-file":     {files: 3, want: errMultiFile},
	} {
		r, in, dl, sd := newFakes()
		sd.noMeta, sd.files = tc.noMeta, tc.files
		in.pending = []Candidate{candidate(driveCopy(t, 5))}
		r.Tick(context.Background())
		if in.errsSnapshot()["pub-1"] != tc.want.Error() || len(dl.created) != 0 || len(sd.ensured) != 0 {
			t.Fatalf("%s: errs=%v created=%d ensured=%d", name, in.errs, len(dl.created), len(sd.ensured))
		}
	}
}

// An existing row is linked only when it is a completed, unstopped download.
func TestTickRefusesAnUnusableExistingRow(t *testing.T) {
	stopped := time.Now()
	for name, row := range map[string]*downloads.Download{
		"downloading": {ID: 9, Status: downloads.StatusDownloading},
		"stopped":     {ID: 9, Status: downloads.StatusCompleted, SeedStoppedAt: &stopped},
	} {
		r, in, dl, _ := newFakes()
		dl.existing = row
		in.pending = []Candidate{candidate(driveCopy(t, 5))}
		r.Tick(context.Background())
		if in.errsSnapshot()["pub-1"] != errExisting.Error() || len(in.linked) != 0 {
			t.Fatalf("%s: errs=%v linked=%v", name, in.errs, in.linked)
		}
	}
	r, in, dl, sd := newFakes()
	dl.existing = &downloads.Download{ID: 9, Status: downloads.StatusCompleted}
	in.pending = []Candidate{candidate(driveCopy(t, 5))}
	r.Tick(context.Background())
	r.wg.Wait()
	if in.linked["pub-1"] != 9 || !sd.pinned[hashOf(t)] || len(sd.ensured) != 0 {
		t.Fatalf("owner's completed download: linked=%v ensured=%v", in.linked, sd.ensured)
	}
}

// An activation that does not end on the relocated storage is reported.
func TestActivationNotOnTheDriveCopyIsReported(t *testing.T) {
	r, in, _, sd := newFakes()
	sd.relocate = false
	in.pending = []Candidate{candidate(driveCopy(t, 5))}
	r.Tick(context.Background())
	r.wg.Wait()
	if in.errsSnapshot()["pub-1"] != errMountUnavailable.Error() {
		t.Fatalf("errs = %v", in.errs)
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
