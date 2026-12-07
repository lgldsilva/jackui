package publicationstream

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// standardSpecs is the fixture every test streams. Its file boundaries are
// deliberately UNALIGNED with the piece length: part-a ends at 12 MiB + 12345
// bytes, so part-b (exactly the cache size) starts and ends inside a piece,
// and credits.bin starts inside a piece too. Every internal boundary shares
// a piece with its neighbour, which is the case a file reader must get right
// (a fixture of whole-piece files never exercises it).
var standardSpecs = []fixtureSpec{
	{Path: "video/part-a.bin", Length: 12*miB + 12345},  // larger than the cache, unaligned tail
	{Path: "video/part-b.bin", Length: 8 * miB},         // exactly the cache size, unaligned head and tail
	{Path: "extras/credits.bin", Length: 4*miB + 12345}, // unaligned head
}

// TestFixtureSharesBoundaryPiecesAcrossFiles guards the fixture itself: if
// someone rounds the lengths back to whole pieces, the boundary coverage the
// package's tests claim is gone. Each internal file boundary must fall
// strictly inside a piece (so that piece carries bytes of both files).
func TestFixtureSharesBoundaryPiecesAcrossFiles(t *testing.T) {
	fx := buildFixture(t, t.TempDir(), "boundary-fixture", pieceLen, standardSpecs)
	mi, err := metainfo.Load(bytes.NewReader(fx.Metainfo))
	if err != nil {
		t.Fatal(err)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		t.Fatal(err)
	}
	var offset int64
	for i, f := range fx.Files {
		if i == len(fx.Files)-1 {
			break
		}
		offset += f.Length
		if offset%pieceLen == 0 {
			t.Fatalf("file %d ends at %d, a piece boundary: the fixture no longer shares boundary pieces", i, offset)
		}
	}
	// The last piece of the torrent is the short one; every other piece is full.
	if total := info.NumPieces(); int64(total-1)*pieceLen >= fx.Total || fx.Total%pieceLen == 0 {
		t.Fatalf("fixture total %d over %d pieces: want a short final piece", fx.Total, total)
	}
}

func openBodyOK(t *testing.T, st *boundStager) *Body {
	t.Helper()
	b, err := st.OpenBody(context.Background(), st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion)
	if err != nil {
		t.Fatalf("OpenBody: %v", err)
	}
	body, ok := b.(*Body)
	if !ok {
		t.Fatalf("OpenBody returned %T", b)
	}
	return body
}

// TestAdmissionRefusesUnsafeOrUnboundedConfiguration is the regression for
// the admission boundary: every refused configuration must fail before any
// client is created and leave an empty cache directory.
func TestAdmissionRefusesUnsafeOrUnboundedConfiguration(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	freeAddr := deadLoopbackAddr(t)
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"no metainfo", func(c *Config) { c.Metainfo = nil }, "metainfo"},
		{"magnet without info bytes", func(c *Config) { c.Metainfo = []byte("d8:announce39:http://tracker.example.invalid/announcee") }, "info bytes"},
		{"capacity below four pieces", func(c *Config) { c.Capacity = 4*pieceLen - 1 }, "≥ 4 pieces"},
		{"capacity below two readaheads", func(c *Config) { c.Capacity = 4 * pieceLen; c.Readahead = 3 * pieceLen }, "2× readahead"},
		{"readahead below one piece", func(c *Config) { c.Readahead = pieceLen - 1 }, "readahead"},
		{"non-loopback peer refused", func(c *Config) { c.Peers = []string{"203.0.113.9:6881"} }, "non-loopback"},
		{"hostname peer refused", func(c *Config) { c.Peers = []string{"seed.example.invalid:6881"} }, "IP:port"},
		{"no peers", func(c *Config) { c.Peers = nil }, "peers"},
		{"negative rebuild budget", func(c *Config) { c.MaxRebuilds = -1 }, "MaxRebuilds"},
		{"unreadable cache dir", func(c *Config) {
			c.CacheDir = filepath.Join(h.tmp, "file")
			_ = os.WriteFile(c.CacheDir, []byte("x"), 0o600)
		}, "cache dir"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cacheDir := filepath.Join(h.tmp, "cache-"+strings.ReplaceAll(tc.name, " ", "-"))
			mut := tc.mutate
			h.sourceRefused(t, cacheDir, func(c *Config) {
				c.Metainfo, c.CacheDir, c.Capacity, c.Peers = h.fx.Metainfo, cacheDir, cacheCap, []string{seed.addr}
				c.StallTimeout = stallIn
				mut(c)
			}, tc.want)
		})
	}
	// With the explicit opt-in a non-loopback literal is admitted (the policy
	// decision is the operator's, the guard is the default).
	s := h.source(t, freeAddr, func(c *Config) { c.Peers = []string{"203.0.113.9:6881"}; c.AllowNonLoopbackPeers = true })
	if s == nil {
		t.Fatal("explicit non-loopback opt-in refused")
	}
}

// sourceRefused asserts that New rejects cfg with ErrAdmission mentioning
// want, and that the cache directory holds no data.
func (h *harness) sourceRefused(t *testing.T, cacheDir string, cfg func(*Config), want string) {
	t.Helper()
	var c Config
	cfg(&c)
	s, err := New(context.Background(), c)
	if s != nil {
		s.Close()
		t.Fatal("New accepted a configuration that must be refused")
	}
	if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), want) {
		t.Fatalf("err=%v want ErrAdmission mentioning %q", err, want)
	}
	_ = filepath.WalkDir(cacheDir, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			t.Errorf("refused configuration left %s on disk", p)
		}
		return nil
	})
}

func TestFileAdmissionChecksIndexAndManifestSize(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	if s.Readahead() != 2*miB {
		t.Fatalf("default readahead=%d want %d", s.Readahead(), 2*miB)
	}
	if _, err := s.File(context.Background(), len(standardSpecs), 1); !errors.Is(err, ErrAdmission) {
		t.Fatalf("out-of-range index err=%v", err)
	}
	if _, err := s.File(context.Background(), -1, 1); !errors.Is(err, ErrAdmission) {
		t.Fatalf("negative index err=%v", err)
	}
	if _, err := s.File(context.Background(), 0, standardSpecs[0].Length+1); !errors.Is(err, ErrAdmission) {
		t.Fatalf("size mismatch err=%v", err)
	}
	st := h.stager(s, 0)
	for _, tc := range []struct{ node, path, asset, version string }{
		{"other-node", st.SourcePath, st.AssetID, st.AssetVersion},
		{st.NodeID, "/staging/other", st.AssetID, st.AssetVersion},
		{st.NodeID, st.SourcePath, "other-asset", st.AssetVersion},
		{st.NodeID, st.SourcePath, st.AssetID, "other-version"},
	} {
		if _, err := st.OpenBody(context.Background(), tc.node, tc.path, tc.asset, tc.version); !errors.Is(err, publicationintent.ErrSourceMismatch) {
			t.Fatalf("binding mismatch accepted: %+v err=%v", tc, err)
		}
	}
	b := openBodyOK(t, st)
	if _, err := st.OpenBody(context.Background(), st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion); !errors.Is(err, ErrBusy) {
		t.Fatalf("second concurrent body err=%v want ErrBusy", err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Read(make([]byte, 1)); !errors.Is(err, ErrClosed) {
		t.Fatalf("read after close err=%v", err)
	}
	// After Close the source is free again.
	if b2 := openBodyOK(t, st); b2 == nil {
		t.Fatal("source not released after Close")
	} else {
		_ = b2.Close()
	}
}

// TestStreamUploadBoundedCacheIsTheRegressionForLimitedStorage streams files
// larger than the cache through the real Drive adapter to the simulated
// receiver. It shows (1) the content is correct on the receiver (SHA-256 read
// back independently), (2) filecache accounting never exceeds Capacity, (3)
// the cache DIRECTORY's size stays within a SOFT bound in this fixture — the
// maximum observed while sampling every 20 ms, which can miss peaks: it is
// not a quota guarantee for the directory, only an observed result, and (4)
// nothing else on disk holds a full copy of the file.
func TestStreamUploadBoundedCacheIsTheRegressionForLimitedStorage(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	stop := make(chan struct{})
	peaks := sampleCache(s, stop)
	var stopOnce sync.Once
	stopSampling := func() { stopOnce.Do(func() { close(stop) }) }
	defer stopSampling()

	p := h.drive.provider(h.state, idleStream)
	for i := range standardSpecs {
		st := h.stager(s, i)
		key := "publication-intent:" + st.AssetID
		remote, err := publicationintent.StreamUpload(context.Background(), p, st, streamRequest(st, key), nil, publicationintent.DefaultStreamRestarts)
		if err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
		if remote.ObjectID == "" || remote.Version == "" {
			t.Fatalf("file %d: remote=%+v", i, remote)
		}
		verifyRemote(t, p, remote, st.Size, st.digest)
		if st.opened != 1 {
			t.Fatalf("file %d opened %d bodies, want 1", i, st.opened)
		}
	}
	stopSampling()
	pk := <-peaks
	if pk.filled > cacheCap {
		t.Fatalf("filecache accounting exceeded capacity: %d > %d", pk.filled, cacheCap)
	}
	soft := cacheCap + s.Readahead() + pieceLen
	if pk.dir > soft {
		t.Fatalf("cache directory %d exceeded the soft bound %d (capacity %d)", pk.dir, soft, cacheCap)
	}
	t.Logf("bounded storage: capacity=%d peak accounting=%d peak dir=%d (%.2f%% over capacity) read from peers=%d",
		cacheCap, pk.filled, pk.dir, 100*float64(pk.dir-cacheCap)/float64(cacheCap), s.Stats().PeerBytesRead)
	initiated, probes, dataPuts, notFound, expired, _ := h.drive.counters()
	if initiated != 3 || probes != 3 || dataPuts != 3 || notFound != 0 || expired != 0 {
		t.Fatalf("receiver counts initiated=%d probes=%d dataPuts=%d notFound=%d expired=%d", initiated, probes, dataPuts, notFound, expired)
	}
	// The staging area (everything under the test dir except the fixture the
	// seeder serves and the receiver's objects) is only the cache directory.
	cacheDir := filepath.Join(h.tmp, "cache")
	var outside int64
	_ = filepath.WalkDir(h.tmp, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || p == cacheDir || strings.HasPrefix(p, cacheDir+string(os.PathSeparator)) || strings.HasPrefix(p, h.fx.Root) {
			return nil
		}
		fi, _ := d.Info()
		outside += fi.Size()
		t.Logf("staging file outside the cache: %s (%d bytes)", p, fi.Size())
		return nil
	})
	if outside > 1<<20 {
		t.Fatalf("%d bytes staged outside the bounded cache: a snapshot was taken", outside)
	}
}

// TestStreamUploadRestartsFromZeroAfterSessionExpiryIsTheRegressionFor404 is
// the PoC S4 scenario: the receiver drops the resumable session twice. Each
// restart opens a new body at byte zero, the receiver only ends up with one
// complete object, and the uploaded digest is proven afterwards.
func TestStreamUploadRestartsFromZeroAfterSessionExpiryIsTheRegressionFor404(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	h.drive.mu.Lock()
	h.drive.expireAt = []int64{2 * miB, 4 * miB}
	h.drive.mu.Unlock()
	p := h.drive.provider(h.state, idleStream)
	st := h.stager(s, 0)
	before := s.Stats().PeerBytesRead
	remote, err := publicationintent.StreamUpload(context.Background(), p, st, streamRequest(st, "publication-intent:expiry"), nil, publicationintent.DefaultStreamRestarts)
	if err != nil {
		t.Fatalf("StreamUpload: %v", err)
	}
	verifyRemote(t, p, remote, st.Size, st.digest)
	initiated, probes, dataPuts, notFound, expired, bodyBytes := h.drive.counters()
	// Each pass after an expiry resumes from the journaled session: its status
	// probe is what reveals the session died (404, one of the four), and only
	// then does Upload re-initiate and probe the fresh session. That is 3 live
	// probes (one per session) plus 2 probes on the expired sessions.
	if st.opened != 3 || initiated != 3 || expired != 2 || dataPuts != 3 || probes != 5 || notFound != 4 {
		t.Fatalf("bodies=%d initiated=%d expired=%d dataPuts=%d probes=%d notFound=%d (want 3 sessions, 2 expiries, 4×404: 2 data PUTs + 2 probes, 5 probes in all)", st.opened, initiated, expired, dataPuts, probes, notFound)
	}
	if bodyBytes != 3*st.Size {
		t.Fatalf("receiver consumed %d body bytes, want %d (each pass sends the whole file before the 404)", bodyBytes, 3*st.Size)
	}
	read := s.Stats().PeerBytesRead - before
	if read < st.Size {
		t.Fatalf("only %d bytes read from peers for a %d byte file", read, st.Size)
	}
	t.Logf("expiry restarts: bodies=%d read from peers=%d (%.2f× file size) stalls=%d", st.opened, read, float64(read)/float64(st.Size), s.Stats().Stalls)
}

// TestStreamUploadFailsFastOnPermanent404 is the PoC S4b scenario: a receiver
// that 404s every session must produce a bounded failure, not a loop.
func TestStreamUploadFailsFastOnPermanent404(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	h.drive.mu.Lock()
	h.drive.permanent404 = true
	h.drive.mu.Unlock()
	p := h.drive.provider(h.state, idleStream)
	st := h.stager(s, 2)
	start := time.Now()
	_, err := publicationintent.StreamUpload(context.Background(), p, st, streamRequest(st, "publication-intent:permanent"), nil, publicationintent.DefaultStreamRestarts)
	if err == nil {
		t.Fatal("permanent 404 completed")
	}
	var restart publicationintent.RestartRequired
	if !errors.As(err, &restart) || !restart.RestartFromSource() {
		t.Fatalf("err=%v want the restart-from-source error after the budget is spent", err)
	}
	passes := publicationintent.DefaultStreamRestarts + 1
	initiated, probes, dataPuts, notFound, _, _ := h.drive.counters()
	// A status probe that 404s fails before any body byte is read, so no pass
	// ever reaches a data PUT. Each pass is allowed exactly one internal
	// re-initiation after its probe 404s: the first pass initiates its own
	// session and re-initiates (2 sessions), every later pass probes the
	// journaled session first and re-initiates (1 session). More sessions or
	// 404s than that would be an unbounded retry.
	if st.opened != passes || initiated != passes+1 || probes != 2*passes || notFound != 2*passes || dataPuts != 0 {
		t.Fatalf("bodies=%d sessions=%d probes=%d dataPuts=%d notFound=%d want %d passes, %d sessions, %d probe 404s and no data PUT", st.opened, initiated, probes, dataPuts, notFound, passes, passes+1, 2*passes)
	}
	if h.drive.object("publication-intent:permanent") != nil {
		t.Fatal("receiver reports a completed object after a permanent 404")
	}
	t.Logf("permanent 404: failed in %s after %d passes, %d sessions, %d×404 on the receiver", time.Since(start), st.opened, initiated, notFound)
	if time.Since(start) > 60*time.Second {
		t.Fatalf("permanent 404 took %s: not a bounded failure", time.Since(start))
	}
}

// TestSourceFailsFastWithoutPeersAndResumesLaterIsTheRegressionForAbsentPeers
// is the PoC S4c scenario in two parts. Part 1: the seeder disappears mid-upload;
// the reader stalls, the bounded re-add attempts fail, and StreamUpload returns
// the source's own reason (not a sanitized transport error) while the receiver
// keeps the partial session. Part 2: a new Source over the same cache directory
// (a new process) with the seeder back on another port resumes the session,
// serving the cached prefix without re-downloading it, and completes with the
// right digest.
func TestSourceFailsFastWithoutPeersAndResumesLaterIsTheRegressionForAbsentPeers(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	p := h.drive.provider(h.state, idleStream)
	st := h.stager(s, 0)
	const withdrawAt = 4 * miB
	// The seeder is withdrawn only once the receiver holds withdrawAt bytes:
	// the hook sees every chunk and returns true at the threshold.
	h.drive.mu.Lock()
	h.drive.afterBytes = func(n int64) bool {
		if n < withdrawAt {
			return false
		}
		seed.stop()
		return true
	}
	h.drive.mu.Unlock()
	start := time.Now()
	_, err := publicationintent.StreamUpload(context.Background(), p, st, streamRequest(st, "publication-intent:absent"), nil, publicationintent.DefaultStreamRestarts)
	if err == nil {
		t.Fatal("upload completed without a peer")
	}
	if !errors.Is(err, publicationintent.ErrStreamSource) || !errors.Is(err, ErrStalled) {
		t.Fatalf("err=%v want ErrStreamSource wrapping ErrStalled", err)
	}
	if d := time.Since(start); d < stallIn || d > 30*stallIn {
		t.Fatalf("absent peers resolved in %s; want bounded by the stall watchdog (~%s), neither instant nor unbounded", d, stallIn)
	}
	if st.opened != 1 {
		t.Fatalf("a source failure opened %d bodies (restarts are only for RestartRequired)", st.opened)
	}
	if stats := s.Stats(); stats.Stalls < 1 || stats.Rebuilds != 0 {
		t.Fatalf("stats=%+v want stall events and no rebuild (no banned peer)", stats)
	}
	_, _, _, notFound, _, received := h.drive.counters()
	if notFound != 0 || received < withdrawAt {
		t.Fatalf("receiver notFound=%d received=%d want a live partial session with ≥%d bytes", notFound, received, withdrawAt)
	}
	t.Logf("absent peers: failed in %s with %d stalls; receiver holds %d bytes of the session", time.Since(start), s.Stats().Stalls, received)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Part 2: new seeder, new Source over the same cache, same provider journal.
	// A seeder on the same port would make the resume indistinguishable from
	// talking to the old one: retry a few times, then fail loudly.
	var seed2 *seeder
	for i := 0; ; i++ {
		seed2 = startSeeder(t, h.fx)
		if seed2.addr != seed.addr {
			break
		}
		if i == 4 {
			t.Fatalf("new seeder kept reusing port %s", seed.addr)
		}
	}
	s2 := h.source(t, seed2.addr, nil)
	st2 := h.stager(s2, 0)
	before := s2.Stats().PeerBytesRead
	resumed, err := publicationintent.StreamUpload(context.Background(), p, st2, streamRequest(st2, "publication-intent:absent"), nil, publicationintent.DefaultStreamRestarts)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	verifyRemote(t, p, resumed, st2.Size, st2.digest)
	read := s2.Stats().PeerBytesRead - before
	if st2.opened != 1 {
		t.Fatalf("resume opened %d bodies", st2.opened)
	}
	_, _, _, _, _, receivedAfter := h.drive.counters()
	t.Logf("resume: session held %d bytes; new process read %d of %d bytes from peers (%.1f%% saved by cache), receiver total %d", received, read, st2.Size, 100*float64(st2.Size-read)/float64(st2.Size), receivedAfter)
	if read >= st2.Size {
		t.Fatalf("resume re-downloaded the whole file (%d bytes): the cached prefix was not reused", read)
	}
	if receivedAfter-received < st2.Size-received {
		t.Fatalf("receiver got %d new bytes for the remaining %d", receivedAfter-received, st2.Size-received)
	}
	if got := h.drive.object("publication-intent:absent"); got == nil || int64(len(got.bytes())) != st2.Size {
		t.Fatalf("receiver object=%+v", got)
	}
}

func deadLoopbackAddr(t *testing.T) string {
	t.Helper()
	l, err := newLoopbackListener()
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// TestStallWithDeadPeerFromTheStartFailsFastAndSourceCloseCancelsReads covers
// the two bounded-exit paths of a read that never gets data: the stall
// watchdog fails after re-adding the dead peers a bounded number of times, and
// closing the Source cancels an outstanding read immediately (no shutdown hang).
func TestStallWithDeadPeerFromTheStartFailsFastAndSourceCloseCancelsReads(t *testing.T) {
	h := newHarness(t, standardSpecs)
	dead := deadLoopbackAddr(t)
	s := h.source(t, dead, nil)
	st := h.stager(s, 0)
	b := openBodyOK(t, st)
	start := time.Now()
	_, err := b.Read(make([]byte, 64<<10))
	if !errors.Is(err, ErrStalled) || b.SourceError() == nil {
		t.Fatalf("err=%v sourceErr=%v want ErrStalled", err, b.SourceError())
	}
	if d := time.Since(start); d < stallIn || d > 20*stallIn {
		t.Fatalf("dead peer resolved in %s; want ≈ (1+re-adds)×%s", d, stallIn)
	}
	if !strings.Contains(err.Error(), "re-add") && !strings.Contains(err.Error(), "nothing left") {
		t.Fatalf("stall reason missing from %v", err)
	}
	_ = b.Close()

	s2 := h.source(t, dead, func(c *Config) { c.StallTimeout = time.Hour })
	st2 := h.stager(s2, 0)
	b2 := openBodyOK(t, st2)
	var wg sync.WaitGroup
	errCh := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf := make([]byte, 32<<10)
		for {
			if _, err := b2.Read(buf); err != nil {
				errCh <- err
				return
			}
		}
	}()
	time.Sleep(200 * time.Millisecond)
	closed := make(chan struct{})
	go func() { wg.Wait(); close(closed) }()
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errCh:
		if err == nil || errors.Is(err, ErrStalled) {
			t.Fatalf("read after source close err=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Source.Close did not cancel the outstanding read")
	}
	<-closed
	_ = b2.Close()
	if _, err := st2.OpenBody(context.Background(), st2.NodeID, st2.SourcePath, st2.AssetID, st2.AssetVersion); !errors.Is(err, ErrClosed) {
		t.Fatalf("OpenBody after Close err=%v", err)
	}
}

// TestBodyDeliversExactFileBytesAndVerifiesDigest is the unit-level check of
// the streaming contract without the receiver: Read yields exactly the file's
// bytes (credits.bin starts inside a piece it shares with part-b.bin), Verify
// agrees, and a tampered digest is reported as ErrSourceMismatch.
func TestBodyDeliversExactFileBytesAndVerifiesDigest(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	st := h.stager(s, 2)
	b := openBodyOK(t, st)
	got := readAll(t, b)
	if int64(len(got)) != st.Size {
		t.Fatalf("read %d bytes want %d", len(got), st.Size)
	}
	f, err := os.Open(filepath.Join(h.fx.Root, "extras", "credits.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want := readAll(t, f)
	if string(got) != string(want) {
		t.Fatal("streamed bytes differ from the fixture file")
	}
	if err := b.Verify(st.Size, st.digest); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if err := b.Verify(st.Size, strings.ToUpper(st.digest)); err != nil {
		t.Fatalf("Verify is case sensitive: %v", err)
	}
	if err := b.Verify(st.Size-1, st.digest); !errors.Is(err, publicationintent.ErrIncompleteStream) {
		t.Fatalf("size disagreement err=%v", err)
	}
	if err := b.Verify(st.Size, strings.Repeat("0", 64)); !errors.Is(err, publicationintent.ErrSourceMismatch) {
		t.Fatalf("digest disagreement err=%v", err)
	}
	if b.SourceError() != nil {
		t.Fatalf("unexpected source error %v", b.SourceError())
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if b.Offset() != st.Size {
		t.Fatalf("offset=%d", b.Offset())
	}
}

// readAll reads r to a clean io.EOF and fails the test on anything else: a
// stall, a cancellation, a storage error, or a Read that returns no bytes and
// no error. An error can therefore never pass for "the file's bytes".
func readAll(t *testing.T, r interface{ Read([]byte) (int, error) }) []byte {
	t.Helper()
	var out []byte
	buf := make([]byte, 100<<10)
	for {
		n, err := r.Read(buf)
		out = append(out, buf[:n]...)
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("read ended with %v before EOF (%d bytes read)", err, len(out))
		}
		if n == 0 {
			t.Fatalf("read returned 0 bytes and no error after %d bytes", len(out))
		}
	}
}

func newLoopbackListener() (*net.TCPListener, error) {
	return net.ListenTCP("tcp", &net.TCPAddr{IP: net.ParseIP("127.0.0.1")})
}
