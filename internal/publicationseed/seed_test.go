package publicationseed

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// seedReconciler returns fake-backed reconcilers initialized the way a Tick
// leaves them before seeding starts.
func seedReconciler() (*Reconciler, *fakeIntents, *fakeDownloads, *fakeSeeder) {
	r, in, dl, sd := newFakes()
	r.init()
	return r, in, dl, sd
}

// twoFilePack returns a complete two-file pack rooted at a fresh directory.
func twoFilePack(t *testing.T) []Candidate {
	t.Helper()
	root := packRoot(t, map[string]int{"a.mkv": 3, "b.mkv": 4})
	return []Candidate{
		packCandidate(root, "pub-a", "a.mkv", 0, 3),
		packCandidate(root, "pub-b", "b.mkv", 1, 4),
	}
}

// Two verified intents of one single-file torrent (a re-publication) seed
// each on the single-file path instead of being refused as an incomplete pack.
func TestSeedPackSeedsSingleFileGroupPerIntent(t *testing.T) {
	root := driveCopy(t, 5)
	r, in, dl, sd := seedReconciler()
	sd.files = 1
	group := []Candidate{candidate(root), candidate(root)}
	group[1].IntentID = "pub-2"
	defer r.wg.Wait()

	if err := r.seedPack(context.Background(), group, map[string]error{}); err != nil {
		t.Fatalf("seedPack = %v", err)
	}
	if len(dl.created) != 2 {
		t.Fatalf("created = %d, want one row per intent", len(dl.created))
	}
	if in.linkedTo("pub-1") == 0 || in.linkedTo("pub-2") == 0 {
		t.Fatalf("linked = %v, want both intents linked", in.linked)
	}
}

// A seed failure inside a single-file group stops the group and reports the
// reason; the router records it on every intent of the group.
func TestSeedPackSingleFileGroupReportsASeedFailure(t *testing.T) {
	root := driveCopy(t, 5)
	r, _, _, sd := seedReconciler()
	sd.files = 1
	dead := candidate(filepath.Join(root, "not-mounted"))
	dead.IntentID = "pub-2"
	if err := r.seedPack(context.Background(), []Candidate{candidate(root), dead}, map[string]error{}); !errors.Is(err, errMountUnavailable) {
		t.Fatalf("seedPack = %v, want %v", err, errMountUnavailable)
	}
	defer r.wg.Wait()
}

// Unknown metainfo on the pack path resolves in the background and reports
// errNoMetadata instead of refusing the pack permanently.
func TestSeedPackResolvesUnknownMetadata(t *testing.T) {
	root := driveCopy(t, 5)
	r, _, dl, sd := seedReconciler()
	sd.files = 0

	err := r.seedPack(context.Background(), []Candidate{candidate(root)}, map[string]error{})
	r.wg.Wait()
	if !errors.Is(err, errNoMetadata) || len(dl.created) != 0 {
		t.Fatalf("seedPack = %v created = %d, want errNoMetadata and no row", err, len(dl.created))
	}
	if resolves, _, _ := sd.counts(); resolves != 1 {
		t.Fatalf("resolves = %d, want the metainfo resolve", resolves)
	}
}

func TestSeedPackRejectsUnparseableSource(t *testing.T) {
	r, _, _, _ := seedReconciler()
	c := candidate(t.TempDir())
	c.SourcePath = "swarm/nothex/1"
	if err := r.seedPack(context.Background(), []Candidate{c}, map[string]error{}); !errors.Is(err, errInvalidSource) {
		t.Fatalf("seedPack = %v, want %v", err, errInvalidSource)
	}
}

func TestValidatePackRejectsMalformedGroups(t *testing.T) {
	group := twoFilePack(t)
	for name, tc := range map[string]struct {
		group []Candidate
		n     int
		want  error
	}{
		"unparseable source": {
			group: []Candidate{{SourcePath: "swarm/nothex/1"}},
			n:     1,
			want:  errInvalidSource,
		},
		"file index out of range": {
			group: []Candidate{group[0], packCandidate("", "pub-c", "c.mkv", 2, 1)},
			n:     2,
			want:  errPackIncomplete,
		},
		"duplicate file index": {
			group: []Candidate{group[0], group[0]},
			n:     2,
			want:  errPackIncomplete,
		},
	} {
		if err := validatePack(tc.group, slices.Repeat(packShape{1}, tc.n)); !errors.Is(err, tc.want) {
			t.Fatalf("%s: validatePack = %v, want %v", name, err, tc.want)
		}
	}
}

// Every file of the group is checked before any row is created: one missing
// file (or a dead mount) must not leave half a pack recorded.
func TestSeedPackChecksMountAndEveryFileBeforeCreatingRows(t *testing.T) {
	r, _, dl, sd := seedReconciler()
	sd.files = 2

	root := packRoot(t, map[string]int{"a.mkv": 3})
	group := []Candidate{
		packCandidate(root, "pub-a", "a.mkv", 0, 3),
		packCandidate(root, "pub-b", "missing.mkv", 1, 4),
	}
	if err := r.seedPack(context.Background(), group, map[string]error{}); !errors.Is(err, errMissing) {
		t.Fatalf("missing file: seedPack = %v, want %v", err, errMissing)
	}

	gone := filepath.Join(root, "not-mounted")
	dead := make([]Candidate, len(group))
	for i, c := range group {
		c.SeedPath = gone
		dead[i] = c
	}
	if err := r.seedPack(context.Background(), dead, map[string]error{}); !errors.Is(err, errMountUnavailable) {
		t.Fatalf("dead mount: seedPack = %v, want %v", err, errMountUnavailable)
	}
	if len(dl.created) != 0 {
		t.Fatalf("created rows before the group was verified: %+v", dl.created)
	}
}

func TestSeedPackReportsRowFailures(t *testing.T) {
	r, _, dl, sd := seedReconciler()
	sd.files = 2
	dl.createErr = errors.New("db down")
	if err := r.seedPack(context.Background(), twoFilePack(t), map[string]error{}); !errors.Is(err, errRecordSeed) {
		t.Fatalf("record failure: seedPack = %v, want %v", err, errRecordSeed)
	}

	r, _, dl, sd = seedReconciler()
	sd.files = 2
	dl.existing = &downloads.Download{ID: 9, Status: downloads.StatusDownloading}
	if err := r.seedPack(context.Background(), twoFilePack(t), map[string]error{}); !errors.Is(err, errExisting) {
		t.Fatalf("unusable row: seedPack = %v, want %v", err, errExisting)
	}
}

// withdrawingIntents links the first N intents, then reports the request as
// withdrawn, as a deletion mid-group does.
type withdrawingIntents struct {
	*fakeIntents
	remaining int
}

func (w *withdrawingIntents) Link(ctx context.Context, id string, dl int64) (bool, error) {
	if w.remaining <= 0 {
		return false, nil
	}
	w.remaining--
	return w.fakeIntents.Link(ctx, id, dl)
}

func TestSeedPackStopsWhenALinkIsWithdrawnMidGroup(t *testing.T) {
	r, in, dl, sd := seedReconciler()
	r.Intents = &withdrawingIntents{fakeIntents: in, remaining: 1}
	sd.files = 2
	if err := r.seedPack(context.Background(), twoFilePack(t), map[string]error{}); err != nil {
		t.Fatalf("seedPack = %v, want nil for a withdrawn request", err)
	}
	if len(dl.created) != 2 || in.linkedTo("pub-b") != 0 {
		t.Fatalf("created = %d linked = %v, want the group to stop at the withdrawal", len(dl.created), in.linked)
	}
	if _, drops, ensured := sd.counts(); drops != 0 || ensured != 0 {
		t.Fatalf("drops = %d ensured = %d, want no activation", drops, ensured)
	}
}

// A withdrawal after the row exists leaves the row unreferenced for the
// orphan sweep instead of failing the intent.
func TestSeedLeavesWithdrawnRowsToTheOrphanSweep(t *testing.T) {
	root := driveCopy(t, 5)
	r, in, dl, sd := seedReconciler()
	in.refuse = true
	if err := r.seed(context.Background(), candidate(root), map[string]error{}); err != nil {
		t.Fatalf("seed = %v, want nil for a withdrawn request", err)
	}
	if len(dl.created) != 1 || len(in.linked) != 0 || len(sd.pinned) != 0 {
		t.Fatalf("created = %d linked = %v pinned = %v, want no link and no activation", len(dl.created), in.linked, sd.pinned)
	}
}

func TestSingleFileMetainfoRejectsMultiFileTorrents(t *testing.T) {
	r, _, _, sd := seedReconciler()
	sd.files = 2
	if err := r.singleFileMetainfo(context.Background(), hashOf(t)); !errors.Is(err, errMultiFile) {
		t.Fatalf("singleFileMetainfo = %v, want %v", err, errMultiFile)
	}
}

func TestActivationFailureIsReportedOnTheIntent(t *testing.T) {
	r, in, _, sd := seedReconciler()
	sd.ensureErr = errors.New("mount gone")
	r.activate(context.Background(), "pub-1", "", hashOf(t), &downloads.Download{ID: 1, InfoHash: testHash})
	r.wg.Wait()
	if got := in.errsSnapshot()["pub-1"]; got != errMountUnavailable.Error() {
		t.Fatalf("seed_error = %q, want %q", got, errMountUnavailable.Error())
	}
}

func TestActivationIsSingleFlightPerTorrent(t *testing.T) {
	r, _, _, sd := seedReconciler()
	sd.ensureBlock, sd.ensureEntered = make(chan struct{}), make(chan struct{}, 2)
	row := &downloads.Download{ID: 1, InfoHash: testHash}
	r.activate(context.Background(), "pub-1", "", hashOf(t), row)
	<-sd.ensureEntered
	r.activate(context.Background(), "pub-2", "", hashOf(t), row)
	if _, drops, ensured := sd.counts(); drops != 1 || ensured != 1 {
		t.Fatalf("drops = %d ensured = %d, want the second call to skip", drops, ensured)
	}
	close(sd.ensureBlock)
	r.wg.Wait()
}
