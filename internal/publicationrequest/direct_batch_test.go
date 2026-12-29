package publicationrequest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
)

// syntheticPack is a v1 multi-file torrent of n files spread over folders;
// file i is i%7+1 bytes, and every index in empty is a zero-length file.
// Piece hashes are zeros: admission checks geometry, never content.
func syntheticPack(t testing.TB, n int, empty ...int) ([]byte, metainfo.Hash, []int64) {
	t.Helper()
	const pieceLength = 16 << 10
	zero := map[int]bool{}
	for _, i := range empty {
		zero[i] = true
	}
	sizes := make([]int64, n)
	files := make([]metainfo.FileInfo, n)
	var total int64
	for i := range files {
		if !zero[i] {
			sizes[i] = int64(i%7 + 1)
		}
		total += sizes[i]
		files[i] = metainfo.FileInfo{Length: sizes[i], Path: []string{fmt.Sprintf("d%03d", i/100), fmt.Sprintf("f%05d.bin", i)}}
	}
	pieces := (total + pieceLength - 1) / pieceLength
	info := metainfo.Info{Name: "Big Pack", PieceLength: pieceLength, Files: files, Pieces: make([]byte, 20*pieces)}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: infoBytes}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), mi.HashInfoBytes(), sizes
}

func newBatchEnv(t *testing.T, doc []byte, hash metainfo.Hash, refusePrivate bool) directEnv {
	t.Helper()
	store, err := publicationintent.NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	cache := fakeMetainfo{}
	res := &fakeResolver{cache: cache, docs: map[metainfo.Hash][]byte{hash: doc}}
	svc, err := New(Config{NodeID: "node-pub", Downloads: fakeDownloads{}, Metainfo: cache, Authorizer: authz{}, Intents: store,
		Resolver: res, RefusePrivate: refusePrivate})
	if err != nil {
		t.Fatal(err)
	}
	return directEnv{env: env{svc: svc, store: store, hash: hash}, resolver: res, cache: cache}
}

func runBatch(t *testing.T, svc *Service, user int64, r DirectBatchRequest) (BatchProgress, []BatchProgress, []publicationintent.Intent) {
	t.Helper()
	b, err := svc.PrepareDirectBatch(context.Background(), user, r)
	if err != nil {
		t.Fatal(err)
	}
	var reports []BatchProgress
	var got []publicationintent.Intent
	p, err := b.Run(context.Background(), func(p BatchProgress) { reports = append(reports, p) },
		func(in publicationintent.Intent) { got = append(got, in) })
	if err != nil {
		t.Fatal(err)
	}
	return p, reports, got
}

// Every file of the pack becomes the same intent PublishDirect would create
// for it (id, geometry, name, folder, evidence), empty files are skipped,
// the metainfo is fetched once and progress is reported per file.
func TestDirectBatchCreatesWhatPublishDirectWould(t *testing.T) {
	doc, hash, sizes := syntheticPack(t, 40, 3, 17)
	e := newBatchEnv(t, doc, hash, false)
	p, reports, got := runBatch(t, e.svc, 5, DirectBatchRequest{InfoHash: hash.HexString(), All: true, Account: "acct@example.com", Logical: "library"})
	if p.Total != 40 || p.Done != 40 || p.Created != 38 || p.Skipped != 2 || p.Failed != 0 || p.Existing != 0 {
		t.Fatalf("progress %+v, want 38 created + 2 skipped", p)
	}
	if len(reports) != 41 || reports[0].Total != 40 || reports[0].Done != 0 || !reflect.DeepEqual(reports[40], p) {
		t.Fatalf("reports: %d (first %+v), want the total first then one per file", len(reports), reports[0])
	}
	for i := 1; i < len(reports); i++ {
		if reports[i].Done != reports[i-1].Done+1 {
			t.Fatalf("report %d: %+v after %+v", i, reports[i], reports[i-1])
		}
	}
	if len(got) != 38 || e.resolver.calls != 1 {
		t.Fatalf("each got %d intents, resolver calls %d", len(got), e.resolver.calls)
	}
	info, err := parseInfo(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range got {
		i := in.Origin.FileIndex
		_, name, _ := fileOf(info, i)
		want, err := buildIntent("node-pub", 5, "acct@example.com", "library",
			target{hash: hash, doc: doc, index: i, size: sizes[i], name: name, dir: packDir(info, hash, i), prefix: swarmSourcePrefix})
		if err != nil {
			t.Fatal(err)
		}
		stored, err := e.store.Get(context.Background(), in.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.ID != want.ID || stored.SourcePath != want.SourcePath || stored.AssetID != want.AssetID ||
			stored.ContentSize != want.ContentSize || stored.ContentDigest != want.ContentDigest || stored.DisplayName != want.DisplayName ||
			stored.RemoteDir != want.RemoteDir || stored.Origin == nil || *stored.Origin != *want.Origin || stored.State != publicationintent.Staged {
			t.Fatalf("file %d: stored %+v origin %+v, want %+v origin %+v", i, stored, stored.Origin, want, want.Origin)
		}
	}
}

// Running the same batch again creates nothing new; a cancelled file is
// staged again (resume), and an intent created one by one is found too.
func TestDirectBatchIsIdempotentAndResumesCancelled(t *testing.T) {
	doc, hash, _ := syntheticPack(t, 12)
	e := newBatchEnv(t, doc, hash, false)
	ctx := context.Background()
	single, err := e.svc.PublishDirect(ctx, 5, DirectRequest{InfoHash: hash.HexString(), FileIndex: 4, Account: "a", Logical: "l"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Cancel(ctx, 5, single.ID); err != nil {
		t.Fatal(err)
	}
	p, _, _ := runBatch(t, e.svc, 5, DirectBatchRequest{InfoHash: hash.HexString(), FileIndices: []int{4, 1, 4, 2}, Account: "a", Logical: "l"})
	if p.Total != 3 || p.Created != 2 || p.Existing != 1 {
		t.Fatalf("first batch %+v, want 2 created + the cancelled one resumed", p)
	}
	if again, err := e.store.Get(ctx, single.ID); err != nil || again.State != publicationintent.Staged {
		t.Fatalf("cancelled intent after the batch: %+v err=%v, want staged", again, err)
	}
	p, _, _ = runBatch(t, e.svc, 5, DirectBatchRequest{InfoHash: hash.HexString(), All: true, Account: "a", Logical: "l"})
	if p.Total != 12 || p.Created != 9 || p.Existing != 3 {
		t.Fatalf("whole pack %+v, want 9 created + 3 existing", p)
	}
}

// Only the cancelled files named are staged again: the caller was not told about
// the others, hidden ones among them. With and without the bulk reads.
func TestDirectBatchKeepsCancelledOnesNotNamed(t *testing.T) {
	doc, hash, _ := syntheticPack(t, 4)
	e := newBatchEnv(t, doc, hash, false)
	ctx := context.Background()
	req := DirectBatchRequest{InfoHash: hash.HexString(), All: true, Account: "a", Logical: "l"}
	_, _, made := runBatch(t, e.svc, 5, req)
	for _, in := range made[:2] {
		if _, err := e.store.Cancel(ctx, 5, in.ID); err != nil {
			t.Fatal(err)
		}
	}
	states := func() (out []publicationintent.State) {
		for _, in := range made {
			got, err := e.store.Get(ctx, in.ID)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, got.State)
		}
		return out
	}
	const failed, staged = publicationintent.Failed, publicationintent.Staged
	req.Restage = &[]int{}
	p, _, each := runBatch(t, e.svc, 5, req)
	if p.Existing != 2 || p.Skipped != 2 || p.Failed != 0 || len(each) != 2 || !reflect.DeepEqual(states(), []publicationintent.State{failed, failed, staged, staged}) {
		t.Fatalf("none named: %+v, states %v", p, states())
	}
	for _, f := range p.Files {
		if f.Skipped && f.Folder != "" {
			t.Errorf("file %d tells the folder of its cancelled copy: %q", f.Index, f.Folder)
		}
	}
	req.Restage = &[]int{made[1].Origin.FileIndex}
	if p, _, _ = runBatch(t, e.svc, 5, req); p.Existing != 3 || p.Skipped != 1 || !reflect.DeepEqual(states(), []publicationintent.State{failed, staged, staged, staged}) {
		t.Fatalf("one named: %+v, states %v", p, states())
	}
	named, err := e.svc.PrepareDirectBatch(ctx, 5, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Restage = nil
	all, err := e.svc.PrepareDirectBatch(ctx, 5, req)
	if err != nil || all.Key() == named.Key() {
		t.Fatalf("the same job for two different requests (%v)", err)
	}
}

// cancelsOnRead cancels a publication right after its first read.
type cancelsOnRead struct {
	*publicationintent.Store
	done bool
}

func (c *cancelsOnRead) Get(ctx context.Context, id string) (publicationintent.Intent, error) {
	in, err := c.Store.Get(ctx, id)
	if !c.done && err == nil {
		c.done = true
		_, err = c.Cancel(ctx, in.OwnerID, id)
	}
	return in, err
}

// Cancelled between two reads of the same request, a local publication (read
// twice) must stay cancelled as well.
func TestExistingDirectKeepsOneCancelledMeanwhile(t *testing.T) {
	doc, hash, _ := syntheticPack(t, 2)
	e := newBatchEnv(t, doc, hash, false)
	ctx := context.Background()
	in, err := e.svc.PublishDirect(ctx, 5, DirectRequest{InfoHash: hash.HexString(), Account: "a", Logical: "l"})
	if err != nil {
		t.Fatal(err)
	}
	// The same file at another destination, from a completed download.
	in.ID, in.DestinationID, in.SourcePath = "local-one", "l2", "torrent/"+hash.HexString()+"/0"
	if in, err = e.store.Create(ctx, in); err != nil {
		t.Fatal(err)
	}
	racing := &cancelsOnRead{Store: e.store}
	e.svc.cfg.Intents = racing
	at := placement{node: "node-pub", keepCancelled: true}
	if _, err := e.svc.existingDirect(ctx, 5, in.ID, at); !racing.done || !errors.Is(err, errKeptCancelled) {
		t.Errorf("cancelled between the reads: %v, want it kept", err)
	}
	// Asked for on another node, it is kept as well: that is not a failure.
	at = placement{node: "other", picked: true, remote: true, keepCancelled: true}
	if _, err := e.svc.existingDirect(ctx, 5, in.ID, at); !errors.Is(err, errKeptCancelled) {
		t.Errorf("on another node: %v, want it kept", err)
	}
	if got, err := e.store.Get(ctx, in.ID); err != nil || got.State != publicationintent.Failed {
		t.Errorf("state = %s, %v; want it still cancelled", got.State, err)
	}
	if err := (placement{keepCancelled: true}).mayRestage(publicationintent.Intent{Failure: "other"}); !errors.Is(err, ErrFinal) {
		t.Errorf("another failure: %v, want final", err)
	}
}

// A file the torrent does not have is counted as failed (the first reason
// kept); the others still go through.
func TestDirectBatchCountsRefusedFiles(t *testing.T) {
	doc, hash, _ := syntheticPack(t, 3)
	e := newBatchEnv(t, doc, hash, false)
	p, _, _ := runBatch(t, e.svc, 5, DirectBatchRequest{InfoHash: hash.HexString(), FileIndices: []int{0, 9, 2}, Account: "a", Logical: "l"})
	if p.Created != 2 || p.Failed != 1 || !errors.Is(p.FirstError, ErrNotReady) {
		t.Fatalf("progress %+v, want 2 created, 1 failed with ErrNotReady", p)
	}
}

func TestPrepareDirectBatchRefusesBadRequests(t *testing.T) {
	doc, hash, _ := syntheticPack(t, 3)
	e := newBatchEnv(t, doc, hash, false)
	ctx := context.Background()
	h := hash.HexString()
	ok := DirectBatchRequest{InfoHash: h, All: true, Account: "a", Logical: "l"}
	tooMany := make([]int, MaxBatchFiles+1)
	for name, c := range map[string]struct {
		user int64
		r    DirectBatchRequest
		want error
	}{
		"anonymous":            {0, ok, ErrInvalid},
		"no account":           {5, DirectBatchRequest{InfoHash: h, All: true, Logical: "l"}, ErrInvalid},
		"no logical":           {5, DirectBatchRequest{InfoHash: h, All: true, Account: "a"}, ErrInvalid},
		"neither all nor list": {5, DirectBatchRequest{InfoHash: h, Account: "a", Logical: "l"}, ErrInvalid},
		"both all and list":    {5, DirectBatchRequest{InfoHash: h, All: true, FileIndices: []int{1}, Account: "a", Logical: "l"}, ErrInvalid},
		"negative index":       {5, DirectBatchRequest{InfoHash: h, FileIndices: []int{3, -1}, Account: "a", Logical: "l"}, ErrInvalid},
		"too many indices":     {5, DirectBatchRequest{InfoHash: h, FileIndices: tooMany, Account: "a", Logical: "l"}, ErrInvalid},
		"bad infohash":         {5, DirectBatchRequest{InfoHash: "zz", All: true, Account: "a", Logical: "l"}, ErrInvalid},
		"no torrent":           {5, DirectBatchRequest{All: true, Account: "a", Logical: "l"}, ErrInvalid},
		"unknown node":         {5, DirectBatchRequest{InfoHash: h, All: true, Account: "a", Logical: "l", TargetNode: "other-node"}, ErrUnknownNode},
	} {
		if _, err := e.svc.PrepareDirectBatch(ctx, c.user, c.r); !errors.Is(err, c.want) {
			t.Fatalf("%s: err=%v, want %v", name, err, c.want)
		}
	}
	e.svc.cfg.Authorizer = authz{refuse: errors.New("no grant")}
	if _, err := e.svc.PrepareDirectBatch(ctx, 5, ok); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("no grant: err=%v", err)
	}
	e.svc.cfg.Resolver = nil
	if _, err := e.svc.PrepareDirectBatch(ctx, 5, ok); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("no resolver: err=%v", err)
	}
}

func TestDirectBatchRunRefusals(t *testing.T) {
	doc, hash, _ := syntheticPack(t, 3)
	priv := privateTorrent(t)
	pm, err := metainfo.Load(bytes.NewReader(priv))
	if err != nil {
		t.Fatal(err)
	}
	e := newBatchEnv(t, doc, hash, true)
	e.resolver.docs[pm.HashInfoBytes()] = priv
	ctx := context.Background()
	b, err := e.svc.PrepareDirectBatch(ctx, 5, DirectBatchRequest{InfoHash: pm.HashInfoBytes().HexString(), All: true, Account: "a", Logical: "l"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Run(ctx, nil, nil); !errors.Is(err, ErrPrivate) {
		t.Fatalf("private torrent: err=%v, want ErrPrivate", err)
	}
	unknown, err := e.svc.PrepareDirectBatch(ctx, 5, DirectBatchRequest{InfoHash: "0123456789abcdef0123456789abcdef01234567", All: true, Account: "a", Logical: "l"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unknown.Run(ctx, nil, nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unresolvable torrent: err=%v, want ErrUnavailable", err)
	}
	if b.Key() == "" || b.InfoHash() != pm.HashInfoBytes() {
		t.Fatalf("key %q hash %s", b.Key(), b.InfoHash())
	}
	// The key names the files: another selection of the same torrent is
	// another batch; the same selection (in any order) is the same one.
	sel := func(r DirectBatchRequest) string {
		r.InfoHash, r.Account, r.Logical = hash.HexString(), "a", "l"
		x, err := e.svc.PrepareDirectBatch(ctx, 5, r)
		if err != nil {
			t.Fatal(err)
		}
		return x.Key()
	}
	all, first, firstAgain, other := sel(DirectBatchRequest{All: true}), sel(DirectBatchRequest{FileIndices: []int{0, 2}}),
		sel(DirectBatchRequest{FileIndices: []int{2, 0}}), sel(DirectBatchRequest{FileIndices: []int{1}})
	if first != firstAgain || first == other || first == all || other == all {
		t.Fatalf("keys all=%q first=%q again=%q other=%q", all, first, firstAgain, other)
	}
}

// A run whose context ends stops between chunks of files and says why.
func TestDirectBatchStopsWhenItsContextEnds(t *testing.T) {
	doc, hash, _ := syntheticPack(t, publicationintent.MaxCreateMany+40)
	e := newBatchEnv(t, doc, hash, false)
	cctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, err := e.svc.PrepareDirectBatch(cctx, 5, DirectBatchRequest{InfoHash: hash.HexString(), All: true, Account: "a", Logical: "l"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := b.Run(cctx, func(p BatchProgress) {
		if p.Done == 1 {
			cancel()
		}
	}, nil)
	if !errors.Is(err, context.Canceled) || p.Done != publicationintent.MaxCreateMany || p.Created != p.Done {
		t.Fatalf("cancelled run: %+v err=%v, want it stopped after the first chunk", p, err)
	}
}

// onlyIntents hides the store's bulk methods: the batch then writes one
// intent at a time, with the same outcome.
type onlyIntents struct{ Intents }

func TestDirectBatchWithoutBulkSupport(t *testing.T) {
	doc, hash, _ := syntheticPack(t, 6, 2)
	e := newBatchEnv(t, doc, hash, false)
	e.svc.cfg.Intents = onlyIntents{e.store}
	p, _, _ := runBatch(t, e.svc, 5, DirectBatchRequest{InfoHash: hash.HexString(), FileIndices: []int{0, 1, 2}, Account: "a", Logical: "l"})
	if p.Created != 2 || p.Skipped != 1 {
		t.Fatalf("first run %+v", p)
	}
	p, _, _ = runBatch(t, e.svc, 5, DirectBatchRequest{InfoHash: hash.HexString(), All: true, Account: "a", Logical: "l"})
	if p.Created != 3 || p.Existing != 2 || p.Skipped != 1 {
		t.Fatalf("second run %+v", p)
	}
}

// When the bulk write refuses (a file's source is bound to another origin),
// the chunk is written file by file: only that file fails.
func TestDirectBatchFallsBackPerFileWhenTheBulkWriteRefuses(t *testing.T) {
	doc, hash, sizes := syntheticPack(t, 5)
	e := newBatchEnv(t, doc, hash, false)
	ctx := context.Background()
	info, err := parseInfo(doc)
	if err != nil {
		t.Fatal(err)
	}
	squatter, err := buildIntent("node-pub", 6, "x", "y", target{hash: hash, doc: doc, index: 3, size: sizes[3], dir: packDir(info, hash, 3), prefix: swarmSourcePrefix})
	if err != nil {
		t.Fatal(err)
	}
	squatter.Origin.Offset++
	if _, err := e.store.Create(ctx, squatter); err != nil {
		t.Fatal(err)
	}
	p, _, _ := runBatch(t, e.svc, 5, DirectBatchRequest{InfoHash: hash.HexString(), All: true, Account: "a", Logical: "l"})
	if p.Created != 4 || p.Failed != 1 || !errors.Is(p.FirstError, publicationintent.ErrSourceMismatch) {
		t.Fatalf("progress %+v, want 4 created and file 3 refused", p)
	}
}

// A pack file already asked for on another node is refused when the batch
// picks this node (ErrOtherNode), without stopping the others.
func TestDirectBatchKnownIntentOnAnotherNode(t *testing.T) {
	doc, hash, _ := syntheticPack(t, 3)
	e := newBatchEnv(t, doc, hash, false)
	runBatch(t, e.svc, 5, DirectBatchRequest{InfoHash: hash.HexString(), FileIndices: []int{1}, Account: "a", Logical: "l"})
	e.svc.cfg.NodeID = "node-two"
	p, _, _ := runBatch(t, e.svc, 5, DirectBatchRequest{InfoHash: hash.HexString(), All: true, Account: "a", Logical: "l", TargetNode: "node-two"})
	if p.Created != 2 || p.Failed != 1 || !errors.Is(p.FirstError, ErrOtherNode) {
		t.Fatalf("progress %+v", p)
	}
	e.svc.cfg.NodeID = "node-pub"
	p, _, _ = runBatch(t, e.svc, 5, DirectBatchRequest{InfoHash: hash.HexString(), FileIndices: []int{1}, Account: "a", Logical: "l"})
	if p.Existing != 1 {
		t.Fatalf("automatic re-run %+v", p)
	}
}

// A real-sized pack (the 14,140-file case) is admitted in one pass: the
// per-file admission (what used to cost a whole-document parse per file)
// stays far below a second for every file together.
func TestPackAdmissionScalesToFourteenThousandFiles(t *testing.T) {
	doc, hash, sizes := syntheticPack(t, 14140, 10)
	start := time.Now()
	info, err := parseInfo(doc)
	if err != nil {
		t.Fatal(err)
	}
	run := batchRun{b: &DirectBatch{hash: hash, req: DirectBatchRequest{Account: "a", Logical: "l"}, at: placement{node: "n"}, userID: 1}, doc: doc, info: info}
	if run.pack, err = admitPackForTest(doc, hash); err != nil {
		t.Fatal(err)
	}
	for i := range sizes {
		if sizes[i] == 0 {
			continue
		}
		f, err := run.pack.File(i, sizes[i])
		if err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
		_ = intentOf("n", 1, "a", "l", target{hash: hash, index: i, size: sizes[i], dir: packDir(info, hash, i), prefix: swarmSourcePrefix}, f, run.docSum)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("admitting 14,140 files took %v", d)
	}
}

// The whole batch against PostgreSQL at a scale that would have taken the
// old per-file admission minutes.
func TestDirectBatchThousandsOfFiles(t *testing.T) {
	if testing.Short() {
		t.Skip("scale test")
	}
	doc, hash, _ := syntheticPack(t, 3000)
	e := newBatchEnv(t, doc, hash, false)
	start := time.Now()
	p, _, _ := runBatch(t, e.svc, 5, DirectBatchRequest{InfoHash: hash.HexString(), All: true, Account: "a", Logical: "l"})
	if p.Created != 3000 {
		t.Fatalf("progress %+v", p)
	}
	t.Logf("3000 intents in %v", time.Since(start))
}

func admitPackForTest(doc []byte, hash metainfo.Hash) (*publicationpiecesstream.PackAdmission, error) {
	return publicationpiecesstream.AdmitPack(doc, hash)
}
