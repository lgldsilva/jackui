package publicationstream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/missinggo/v2/filecache"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// This file holds the regressions for the independent review of the package:
//
//   - a hybrid (meta version 2) metainfo with v1 piece hashes that do not
//     cover exactly the pieces the client addresses must be refused at
//     admission, never panicked on later (NumPieces walks the v2 tree, while
//     Piece.V1Hash slices the flat v1 block without a bounds check);
//   - cancelling the ATTEMPT context must end a read blocked on a missing
//     peer at once, so StreamUpload returns without the Source being closed;
//   - Close must wait for the whole read cycle (blocked read plus whatever
//     recovery it performs) before releasing the Source, and a reader that a
//     retry replaces must be closed, not leaked;
//   - the stall watchdog must measure only the time of the outstanding read:
//     a consumer that pauses longer than StallTimeout and resumes is not a
//     peer stall.
//
// Every test runs against loopback only and uses channel barriers (never a
// sleep as an oracle) to decide when a read is known to be blocked.

// waitFor polls cond until it holds or the timeout elapses.
func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// cycleActive reports whether a Read call owns the source right now: blocked
// on the torrent or performing its recovery. It is the barrier the tests use
// to know a read is outstanding without guessing from timing.
func (b *Body) cycleActive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.active > 0
}

// closeWaiting reports whether a Close has committed to waiting for the
// outstanding read cycle. Body.Close sets cycleDone under the same lock it
// read active under, before it waits on it, so once this holds the Close is
// in its wait for certain and a timed negative check on its return is a real
// one (a Close that has not even entered its wait would trivially pass it).
func (b *Body) closeWaiting() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cycleDone != nil
}

// watchdogStopped reports whether the body's watchdog goroutine has exited
// (or was never started). Close must never return while it is false.
func (b *Body) watchdogStopped() bool {
	b.mu.Lock()
	done := b.watchdogDone
	b.mu.Unlock()
	if done == nil {
		return true
	}
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// gate is a one-shot barrier a test holds a hook on. release is idempotent
// and registered as a cleanup, so an assertion failing before the test's own
// release never leaves the hook (and the goroutine parked in it) stuck for the
// rest of the run.
type gate struct {
	ch   chan struct{}
	once sync.Once
}

func newGate(t *testing.T) *gate {
	t.Helper()
	g := &gate{ch: make(chan struct{})}
	t.Cleanup(g.release)
	return g
}

func (g *gate) release() { g.once.Do(func() { close(g.ch) }) }

func (g *gate) wait() { <-g.ch }

// readStrict reads r until a clean io.EOF and fails the test on any other
// error, so a stall or a context cancellation can never pass unnoticed.
func readStrict(t *testing.T, r io.Reader) []byte {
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
			t.Fatalf("read returned 0 bytes and no error")
		}
	}
}

// ---- hybrid metainfo ----

// hybridMetainfo encodes a hybrid (meta version 2) metainfo: files files of
// exactly one piece each in the v2 file tree (so the tree yields `files`
// pieces) and a flat v1 piece block with `hashes` entries. badRoot, when ≥ 0,
// gives that file a pieces root of 31 bytes. pieceLen overrides the piece
// length (0 included). The info dict is written by hand because the library's
// FileTree encoder has a pointer receiver and is not applied to the value
// field of Info.
func hybridMetainfo(t *testing.T, files, hashes, badRoot int, pieceLen int64) []byte {
	t.Helper()
	var tree strings.Builder
	tree.WriteString("d")
	for i := 0; i < files; i++ {
		name := fmt.Sprintf("part-%d.bin", i)
		root := bytes.Repeat([]byte{byte(i + 1)}, 32)
		if i == badRoot {
			root = root[:31]
		}
		// File properties sit under the empty key, the shape this library
		// version decodes (see its testdata/bittorrent-v2-test.torrent).
		fmt.Fprintf(&tree, "%d:%sd0:d6:lengthi%de11:pieces root%d:%see", len(name), name, pieceLen, len(root), root)
	}
	tree.WriteString("e")
	// The v1 file list a hybrid also carries (BEP 52): one entry per file,
	// each exactly one piece, so the v1 layout spans the same pieces.
	var v1Files strings.Builder
	v1Files.WriteString("5:filesl")
	for i := 0; i < files; i++ {
		name := fmt.Sprintf("part-%d.bin", i)
		fmt.Fprintf(&v1Files, "d6:lengthi%de4:pathl%d:%see", pieceLen, len(name), name)
	}
	v1Files.WriteString("e")
	pieces := bytes.Repeat([]byte{0xab}, hashes*metainfo.HashSize)
	// A dict value carries no length prefix (only strings do): the tree is
	// embedded as the dict it is.
	info := fmt.Sprintf("d9:file tree%s%s12:meta versioni2e4:name14:hybrid-fixture12:piece lengthi%de6:pieces%d:%s7:privatei1ee",
		tree.String(), v1Files.String(), pieceLen, len(pieces), pieces)
	var out bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: []byte(info)}).Write(&out); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// TestAdmissionRefusesHybridMetainfoWithBrokenPieceGeometry is the regression
// for the hybrid panic: the piece count of a hybrid comes from the v2 file
// tree while the v1 hashes are a flat block, so a hybrid whose v1 block does
// not cover exactly those pieces used to pass admission and panic on the
// first V1Hash lookup. Every malformed shape is refused with ErrAdmission
// before the cache directory is even created, and a well-formed hybrid (the
// geometry check is exact, not a ban on hybrids) is admitted.
func TestAdmissionRefusesHybridMetainfoWithBrokenPieceGeometry(t *testing.T) {
	const files = 4
	cases := []struct {
		name, want string
		mi         []byte
	}{
		{"no v1 hashes", "v1 piece hashes cover 0 of", hybridMetainfo(t, files, 0, -1, pieceLen)},
		{"truncated v1 hashes", "v1 piece hashes cover 60 of", hybridMetainfo(t, files, files-1, -1, pieceLen)},
		{"one hash too many", "v1 piece hashes cover 100 of", hybridMetainfo(t, files, files+1, -1, pieceLen)},
		{"pieces root not 32 bytes", "pieces root length 31", hybridMetainfo(t, files, files, 1, pieceLen)},
		{"zero piece length", "piece length 0", hybridMetainfo(t, files, files, -1, 0)},
	}
	dead := deadLoopbackAddr(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The fixture really is a hybrid whose piece count comes from the
			// tree; otherwise the test would not reach the tree-driven count.
			// ("no v1 hashes" is HasV1=false: exactly the shape whose count came
			// from the tree while the v1 block was empty.)
			mi, err := metainfo.Load(bytes.NewReader(tc.mi))
			if err != nil {
				t.Fatal(err)
			}
			info, err := mi.UnmarshalInfo()
			if err != nil {
				t.Fatal(err)
			}
			if !info.HasV2() {
				t.Fatalf("fixture is not meta version 2: HasV2=%v", info.HasV2())
			}
			// NumPieces itself divides by the piece length, so it is not called
			// on the zero-length case: the barrier refuses that one first, which
			// is exactly the order validatePieceGeometry uses.
			if tc.name != "zero piece length" {
				if n := info.NumPieces(); n != files {
					t.Fatalf("fixture NumPieces=%d want %d (the tree must drive the count)", n, files)
				}
			}
			if err := validatePieceGeometry(&info); !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validatePieceGeometry err=%v want ErrAdmission mentioning %q", err, tc.want)
			}
			// Defense in depth: even if the admission call were skipped, the
			// cache verification must refuse the same metainfo instead of
			// panicking on the first V1Hash lookup (it runs with an empty
			// cache, exactly like the first start).
			cacheDir := realTempDir(t)
			fc, err := filecache.NewCache(cacheDir)
			if err != nil {
				t.Fatal(err)
			}
			capacity := int64(cacheCap)
			capFn := func() (int64, bool) { return capacity, true }
			impl := storage.NewResourcePiecesOpts(fc.AsResourceProvider(), storage.ResourcePiecesOpts{Capacity: &capFn})
			vctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err = verifyCachedPieces(vctx, impl, &info, mi.HashInfoBytes())
			cancel()
			if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("verifyCachedPieces err=%v want ErrAdmission mentioning %q (no panic)", err, tc.want)
			}

			// Admission: refused before anything is opened.
			cfg := Config{Metainfo: tc.mi, CacheDir: filepath.Join(realTempDir(t), "cache"), Capacity: cacheCap, Peers: []string{dead}, StallTimeout: stallIn}
			s, err := New(context.Background(), cfg)
			if s != nil {
				s.Close()
				t.Fatal("New accepted a hybrid whose v1 hashes do not cover its pieces")
			}
			if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("New err=%v want ErrAdmission mentioning %q", err, tc.want)
			}
			if _, statErr := os.Stat(cfg.CacheDir); !os.IsNotExist(statErr) {
				t.Fatalf("refused metainfo left the cache directory behind (stat err=%v)", statErr)
			}
		})
	}
	// The check is exact, not a ban: a hybrid whose v1 block covers exactly
	// its pieces is admitted like any v1 torrent (the peer is dead, so the
	// client only opens; nothing is downloaded).
	goodBytes := hybridMetainfo(t, files, files, -1, pieceLen)
	good, err := metainfo.Load(bytes.NewReader(goodBytes))
	if err != nil {
		t.Fatal(err)
	}
	goodInfo, err := good.UnmarshalInfo()
	if err != nil {
		t.Fatal(err)
	}
	if err := validatePieceGeometry(&goodInfo); err != nil {
		t.Fatalf("well-formed hybrid refused: %v", err)
	}
	s, err := New(context.Background(), Config{Metainfo: goodBytes, CacheDir: filepath.Join(realTempDir(t), "cache"), Capacity: cacheCap, Peers: []string{dead}, StallTimeout: stallIn})
	if err != nil {
		t.Fatalf("well-formed hybrid refused: %v", err)
	}
	defer s.Close()
	if got := len(s.torrent.Files()); got != files {
		t.Fatalf("hybrid torrent exposes %d files, want %d", got, files)
	}
}

// TestCloseReturnsOnlyAfterTheWatchdogStopped is the regression for the
// Close/watchdog registration race: the watchdog used to be registered
// (wg.Add) after the lock that counted the read cycle was released, so a
// Close that found the cycle active could pass wg.Wait with the counter still
// zero and return while the watchdog was about to start. Registration now
// happens under the same lock as the cycle count, and Close waits for the
// cycle before the watchdog: when it returns the watchdog has exited, both
// for a cycle that was blocked when Close arrived and for a body whose last
// read had already completed.
func TestCloseReturnsOnlyAfterTheWatchdogStopped(t *testing.T) {
	t.Run("close during a blocked read", func(t *testing.T) {
		h := newHarness(t, standardSpecs)
		s := h.source(t, deadLoopbackAddr(t), func(c *Config) { c.StallTimeout = time.Hour })
		b := openBodyOK(t, h.stager(s, 0))
		readErr := make(chan error, 1)
		go func() {
			_, err := b.Read(make([]byte, 64<<10))
			readErr <- err
		}()
		waitFor(t, "the blocked read to own the cycle", 10*time.Second, b.cycleActive)
		if b.watchdogStopped() {
			t.Fatal("a read cycle is active but its watchdog is not registered")
		}
		if err := b.Close(); err != nil {
			t.Fatal(err)
		}
		// Sampled at Close's return, BEFORE the read's result is consumed:
		// waiting for the read first would hide a Close that returned early.
		if !b.watchdogStopped() {
			t.Fatal("Close returned while the watchdog was still running")
		}
		if err := <-readErr; !errors.Is(err, ErrClosed) {
			t.Fatalf("read after Close err=%v want ErrClosed", err)
		}
		if !b.watchdogStopped() {
			t.Fatal("the watchdog was still running after the read ended")
		}
	})
	t.Run("close after the last read completed", func(t *testing.T) {
		h := newHarness(t, standardSpecs)
		seed := startSeeder(t, h.fx)
		s := h.source(t, seed.addr, nil)
		st := h.stager(s, 0)
		b := openBodyOK(t, st)
		if _, err := io.ReadFull(b, make([]byte, 64<<10)); err != nil {
			t.Fatalf("first burst: %v", err)
		}
		waitFor(t, "the read cycle to end", 10*time.Second, func() bool { return !b.cycleActive() })
		if b.watchdogStopped() {
			t.Fatal("the watchdog exited while the body was still open")
		}
		if err := b.Close(); err != nil {
			t.Fatal(err)
		}
		if !b.watchdogStopped() {
			t.Fatal("Close returned while the watchdog was still running")
		}
		fx := h.fx.Files[0]
		if err := b.Verify(fx.Length, fx.SHA256); err == nil {
			t.Fatal("a partial pass verified as complete")
		}
	})
}

// ---- attempt cancellation ----

// capturingStager records the last body StreamUpload opened, so the test can
// use Body.cycleActive as its "read is outstanding" barrier.
type capturingStager struct {
	*boundStager
	mu   sync.Mutex
	body *Body
}

func (c *capturingStager) OpenBody(ctx context.Context, node, path, asset, version string) (publicationintent.StreamingBody, error) {
	b, err := c.boundStager.OpenBody(ctx, node, path, asset, version)
	if err != nil {
		return nil, err
	}
	body := b.(*Body)
	c.mu.Lock()
	c.body = body
	c.mu.Unlock()
	return b, nil
}

func (c *capturingStager) lastBody() *Body {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.body
}

// TestStreamUploadAttemptCancelEndsBlockedReadWithoutClosingSource is the
// regression for the attempt context: with the peer dead and the stall
// watchdog disabled (a one-hour timeout), the ONLY thing that can end the
// blocked read is the attempt's context. Cancelling it must make StreamUpload
// return promptly with the cancellation, must not restart, and must leave the
// Source open for the next attempt.
func TestStreamUploadAttemptCancelEndsBlockedReadWithoutClosingSource(t *testing.T) {
	h := newHarness(t, standardSpecs)
	dead := deadLoopbackAddr(t)
	s := h.source(t, dead, func(c *Config) { c.StallTimeout = time.Hour })
	st := &capturingStager{boundStager: h.stager(s, 0)}
	p := h.drive.provider(h.state, idleStream)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The provider reading the body is the first barrier: the body reached
	// the HTTP transport of the real Drive adapter, not a synthetic caller.
	readStarted := make(chan struct{})
	var started sync.Once
	wrap := func(r io.Reader) io.Reader {
		return readerFunc(func(p []byte) (int, error) {
			started.Do(func() { close(readStarted) })
			return r.Read(p)
		})
	}
	errCh := make(chan error, 1)
	go func() {
		_, err := publicationintent.StreamUpload(ctx, p, st, streamRequest(st.boundStager, "publication-intent:attempt-cancel"), wrap, publicationintent.DefaultStreamRestarts)
		errCh <- err
	}()
	select {
	case <-readStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("the provider never read the body")
	}
	// Second barrier: that Read is the body's outstanding read, blocked on a
	// piece no peer will deliver.
	waitFor(t, "the body's read to be outstanding", 10*time.Second, func() bool {
		b := st.lastBody()
		return b != nil && b.cycleActive()
	})
	if b := st.lastBody(); b.Offset() != 0 {
		t.Fatalf("read delivered %d bytes from a dead peer", b.Offset())
	}
	select {
	case err := <-errCh:
		t.Fatalf("StreamUpload returned %v before the attempt was cancelled", err)
	case <-time.After(200 * time.Millisecond):
	}

	cancelledAt := time.Now()
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("StreamUpload err=%v want one wrapping context.Canceled", err)
		}
		if d := time.Since(cancelledAt); d > 5*time.Second {
			t.Fatalf("cancelling the attempt took %s to end the upload", d)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelling the attempt did not end the blocked read")
	}
	if st.opened != 1 {
		t.Fatalf("a cancelled attempt opened %d bodies (want 1: cancellation is not a restart)", st.opened)
	}
	if st.lastBody().SourceError() != nil {
		t.Fatalf("cancellation recorded as a source failure: %v", st.lastBody().SourceError())
	}
	if stats := s.Stats(); stats.Stalls != 0 {
		t.Fatalf("watchdog fired %d times with a one-hour timeout", stats.Stalls)
	}
	if _, _, dataPuts, _, _, _ := h.drive.counters(); dataPuts != 1 {
		t.Fatalf("receiver saw %d data PUTs, want 1", dataPuts)
	}
	if h.drive.object("publication-intent:attempt-cancel") != nil {
		t.Fatal("receiver completed an object from a cancelled upload")
	}
	// The Source is not closed: the same stager opens the next attempt.
	b, err := st.boundStager.OpenBody(context.Background(), st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion)
	if err != nil {
		t.Fatalf("Source unusable after the cancelled attempt: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("attempt cancelled: StreamUpload returned in %s; source still open (stats %+v)", time.Since(cancelledAt), s.Stats())
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// ---- Close against a pending recovery ----

// TestCloseWaitsForStallRecoveryAndKeepsTheSourceUntilTheCycleEnds covers
// the Close/recovery race on the stall path: a read stalls on a dead peer and
// reaches its recovery decision; Close is requested while that decision is
// pending. Close must not return (and the source must stay busy) until the
// whole cycle ends, and the read must end with ErrClosed.
func TestCloseWaitsForStallRecoveryAndKeepsTheSourceUntilTheCycleEnds(t *testing.T) {
	h := newHarness(t, standardSpecs)
	dead := deadLoopbackAddr(t)
	s := h.source(t, dead, func(c *Config) { c.StallTimeout = 200 * time.Millisecond })
	entered := make(chan string, 1)
	var once sync.Once
	release := newGate(t)
	s.recoveryHook = func(stage string) { once.Do(func() { entered <- stage; release.wait() }) }
	st := h.stager(s, 0)
	b := openBodyOK(t, st)
	readErr := make(chan error, 1)
	go func() {
		_, err := b.Read(make([]byte, 64<<10))
		readErr <- err
	}()
	select {
	case stage := <-entered:
		if stage != "stall" {
			t.Fatalf("recovery stage %q want stall", stage)
		}
	case err := <-readErr:
		t.Fatalf("read ended with %v before any stall recovery", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the read never stalled on the dead peer")
	}
	closeDone := make(chan struct{})
	go func() {
		_ = b.Close()
		close(closeDone)
	}()
	// Barrier: the Close is in its wait for the read cycle, not merely
	// scheduled; only then does "it has not returned" mean anything.
	waitFor(t, "Close to commit to waiting for the read cycle", 10*time.Second, b.closeWaiting)
	select {
	case <-closeDone:
		t.Fatal("Close returned while the read cycle was still deciding its recovery")
	case <-time.After(150 * time.Millisecond):
	}
	if _, err := st.OpenBody(context.Background(), st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion); !errors.Is(err, ErrBusy) {
		t.Fatalf("source released while a body was still recovering: err=%v want ErrBusy", err)
	}
	release.release()
	select {
	case err := <-readErr:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("read after Close err=%v want ErrClosed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not end the read")
	}
	select {
	case <-closeDone:
	case <-time.After(10 * time.Second):
		t.Fatal("Close never returned after the read cycle ended")
	}
	if stats := s.Stats(); stats.Stalls != 1 || stats.Rebuilds != 0 {
		t.Fatalf("stats=%+v want exactly one stall decision, no rebuild", stats)
	}
	// Only now is the source free again.
	b2 := openBodyOK(t, st)
	if err := b2.Close(); err != nil {
		t.Fatal(err)
	}
}

// flakyReader wraps the body's torrent.Reader and fails the next `fail` reads
// with a storage error, which is what an evicted piece looks like to the
// body. It records Close so the test can prove a replaced reader is closed.
type flakyReader struct {
	torrent.Reader
	fail   int
	closed atomic.Int32
}

func (f *flakyReader) Read(p []byte) (int, error) {
	if f.fail > 0 {
		f.fail--
		return 0, errors.New("piece evicted from the bounded cache")
	}
	return f.Reader.Read(p)
}

func (f *flakyReader) Close() error {
	f.closed.Add(1)
	return f.Reader.Close()
}

// TestReadRetryClosesTheReplacedReaderAndCloseWaitsForTheRetry covers the
// storage-error path: a read that fails with a non-stall error re-opens the
// reader at the same offset. The replaced reader must be closed at once, and
// a Close requested while the retry is pending must wait for it exactly like
// the stall path.
func TestReadRetryClosesTheReplacedReaderAndCloseWaitsForTheRetry(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	st := h.stager(s, 2)
	fx := h.fx.Files[2]

	// Part 1: one storage error, then the retry serves the whole file.
	b := openBodyOK(t, st)
	fr := &flakyReader{Reader: b.r, fail: 1}
	b.mu.Lock()
	b.r = fr
	b.mu.Unlock()
	got := readStrict(t, b)
	if int64(len(got)) != fx.Length || !bytes.Equal(got, fixtureBytes(t, h, fx)) {
		t.Fatalf("retry delivered %d bytes, want the %d fixture bytes", len(got), fx.Length)
	}
	if n := fr.closed.Load(); n != 1 {
		t.Fatalf("the replaced reader was closed %d times, want exactly once right after the retry opened its successor", n)
	}
	if err := b.Verify(fx.Length, fx.SHA256); err != nil {
		t.Fatalf("Verify after retry: %v", err)
	}
	if b.Stalls() != 0 || s.Stats().Stalls != 0 || s.storageErrors.Load() != 1 {
		t.Fatalf("a storage error was handled as a stall: body stalls=%d source stalls=%d storage errors=%d", b.Stalls(), s.Stats().Stalls, s.storageErrors.Load())
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if n := fr.closed.Load(); n != 1 {
		t.Fatalf("the replaced reader was closed again by Close (%d times)", n)
	}

	// Part 2: Close while the retry is pending.
	entered := make(chan string, 1)
	var once sync.Once
	release := newGate(t)
	s.recoveryHook = func(stage string) { once.Do(func() { entered <- stage; release.wait() }) }
	b2 := openBodyOK(t, st)
	fr2 := &flakyReader{Reader: b2.r, fail: 1 << 30}
	b2.mu.Lock()
	b2.r = fr2
	b2.mu.Unlock()
	readErr := make(chan error, 1)
	go func() {
		_, err := b2.Read(make([]byte, 64<<10))
		readErr <- err
	}()
	select {
	case stage := <-entered:
		if stage != "storage" {
			t.Fatalf("recovery stage %q want storage", stage)
		}
	case err := <-readErr:
		t.Fatalf("read ended with %v before the retry", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the storage error never reached the retry")
	}
	closeDone := make(chan struct{})
	go func() {
		_ = b2.Close()
		close(closeDone)
	}()
	// Barrier: the Close is in its wait for the read cycle (see the stall
	// test above) before its return is timed.
	waitFor(t, "Close to commit to waiting for the retrying read cycle", 10*time.Second, b2.closeWaiting)
	select {
	case <-closeDone:
		t.Fatal("Close returned while the read cycle was still retrying")
	case <-time.After(150 * time.Millisecond):
	}
	if _, err := st.OpenBody(context.Background(), st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion); !errors.Is(err, ErrBusy) {
		t.Fatalf("source released while a body was still retrying: err=%v want ErrBusy", err)
	}
	release.release()
	select {
	case err := <-readErr:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("read after Close err=%v want ErrClosed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not end the retrying read")
	}
	select {
	case <-closeDone:
	case <-time.After(10 * time.Second):
		t.Fatal("Close never returned after the retry ended")
	}
	if n := fr2.closed.Load(); n != 1 {
		t.Fatalf("the replaced reader was closed %d times, want once", n)
	}
	if _, err := b2.Read(make([]byte, 1)); !errors.Is(err, ErrClosed) {
		t.Fatalf("read after Close err=%v", err)
	}
	b3 := openBodyOK(t, st)
	if err := b3.Close(); err != nil {
		t.Fatal(err)
	}
}

func fixtureBytes(t *testing.T, h *harness, f fixtureFile) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(h.fx.Root, filepath.FromSlash(f.Path)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// ---- attempt ended during a real rebuild ----

// poisonSeeder is a loopback client that seeds corrupt data: its storage
// reports every piece complete while its files hold other bytes. The first
// piece the Source receives fails its hash, so the torrent client smart-bans
// the peer's IP and drops the connection. That is the one production state
// whose stall recovery is a client REBUILD (no peer connection and a banned
// loopback IP), reached without faking the stall decision.
type poisonSeeder struct {
	cl   *torrent.Client
	addr string
	once sync.Once
}

func startPoisonSeeder(t *testing.T, h *harness) *poisonSeeder {
	t.Helper()
	mi, err := metainfo.Load(bytes.NewReader(h.fx.Metainfo))
	if err != nil {
		t.Fatal(err)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(h.tmp, "poison")
	for i, f := range info.UpvertedFiles() {
		abs := filepath.Join(root, info.Name, filepath.Join(f.Path...))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		data := make([]byte, f.Length)
		for j := range data {
			data[j] = byte(i + j + 1)
		}
		if err := os.WriteFile(abs, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	compl := storage.NewMapPieceCompletion()
	for i := 0; i < info.NumPieces(); i++ {
		var complete g.Option[bool]
		complete.Set(true)
		if err := compl.Set(metainfo.PieceKey{InfoHash: mi.HashInfoBytes(), Index: i}, complete); err != nil {
			t.Fatal(err)
		}
	}
	cfg := loopbackClientConfig()
	cfg.Seed = true
	cfg.DefaultStorage = storage.NewFileWithCompletion(root, compl)
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = errors.Join(cl.Close()...) })
	if _, err := cl.AddTorrent(mi); err != nil {
		t.Fatal(err)
	}
	p := &poisonSeeder{cl: cl}
	for _, a := range cl.ListenAddrs() {
		p.addr = a.String()
	}
	if p.addr == "" {
		t.Fatal("poison seeder has no listen address")
	}
	return p
}

// rebuildGate wraps the bounded storage inside startClient and holds the
// rebuild at its first step (the cache re-hash opening the torrent) until the
// context the rebuild runs under is done. It is the barrier that proves a
// real rebuild is in progress, and the oracle of WHICH context ends it: the
// attempt's ends it at once; the Source's would only after the verification
// budget.
type rebuildGate struct {
	storage.ClientImpl
	entered chan struct{}
	once    sync.Once
}

func (g *rebuildGate) OpenTorrent(ctx context.Context, info *metainfo.Info, infoHash metainfo.Hash) (storage.TorrentImpl, error) {
	g.once.Do(func() { close(g.entered) })
	<-ctx.Done()
	return storage.TorrentImpl{}, ctx.Err()
}

// TestAttemptEndedDuringARealRebuildEndsTheRebuild is the regression for the
// rebuild's context: a stall recovery that rebuilds the torrent client used
// to run startClient on the Source's context, so cancelling the attempt or
// closing the body while the cache was being re-hashed left the upload
// waiting on the two-minute verification budget. The rebuild now runs under
// the body's attempt context, installs nothing once that context is done,
// and gives its reserved budget back; the read ends as a cancellation (or
// ErrClosed) never as a stall, and the Source stays open on its old client.
func TestAttemptEndedDuringARealRebuildEndsTheRebuild(t *testing.T) {
	cases := []struct {
		name    string
		end     func(b *Body, cancel context.CancelFunc) <-chan struct{}
		wantErr error
	}{
		{"attempt cancelled", func(_ *Body, cancel context.CancelFunc) <-chan struct{} {
			cancel()
			return nil
		}, context.Canceled},
		{"body closed", func(b *Body, _ context.CancelFunc) <-chan struct{} {
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = b.Close()
			}()
			return done
		}, ErrClosed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, standardSpecs)
			poison := startPoisonSeeder(t, h)
			s := h.source(t, poison.addr, func(c *Config) { c.StallTimeout = 300 * time.Millisecond })
			gate := &rebuildGate{entered: make(chan struct{})}
			s.wrapStorage = func(impl storage.ClientImpl) storage.ClientImpl { // set after New: only the rebuild's storage is gated
				gate.ClientImpl = impl
				return gate
			}
			s.mu.Lock()
			oldClient := s.client
			s.mu.Unlock()
			st := h.stager(s, 0)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			opened, err := st.OpenBody(ctx, st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion)
			if err != nil {
				t.Fatalf("OpenBody: %v", err)
			}
			b := opened.(*Body)
			readErr := make(chan error, 1)
			go func() {
				_, err := b.Read(make([]byte, 64<<10))
				readErr <- err
			}()
			// Barrier: the stall recovery reached a REAL rebuild (the gate is
			// the bounded storage its cache re-hash opens) and is held there.
			select {
			case <-gate.entered:
			case err := <-readErr:
				t.Fatalf("read ended with %v before any rebuild", err)
			case <-time.After(20 * time.Second):
				t.Fatal("the poisoned peer was never banned into a rebuild")
			}
			if stats := s.Stats(); stats.Stalls != 1 || stats.Rebuilds != 1 || stats.BannedIPs != 1 {
				t.Fatalf("stats=%+v want one stall, one reserved rebuild and the poisoned peer banned", stats)
			}

			endedAt := time.Now()
			closeDone := tc.end(b, cancel)
			select {
			case err := <-readErr:
				if !errors.Is(err, tc.wantErr) || errors.Is(err, ErrStalled) {
					t.Fatalf("read during the rebuild ended with %v, want one wrapping %v and never ErrStalled", err, tc.wantErr)
				}
				if d := time.Since(endedAt); d > 2*time.Second {
					t.Fatalf("ending the attempt took %s to end the rebuild (it ran on the Source's context, not the attempt's)", d)
				}
				t.Logf("rebuild ended %s after the attempt ended", time.Since(endedAt))
			case <-time.After(10 * time.Second):
				t.Fatal("ending the attempt did not end the rebuild in progress")
			}
			if closeDone != nil {
				select {
				case <-closeDone:
				case <-time.After(10 * time.Second):
					t.Fatal("Close never returned after the rebuild ended")
				}
			}
			if err := b.SourceError(); err != nil {
				t.Fatalf("the ended attempt recorded as a source failure: %v", err)
			}
			s.mu.Lock()
			installed := s.client
			s.mu.Unlock()
			if installed != oldClient {
				t.Fatal("a rebuild ended by its context installed a client")
			}
			if stats := s.Stats(); stats.Rebuilds != 0 {
				t.Fatalf("an aborted rebuild kept its budget: %+v", stats)
			}
			// The rebuild path closed the reader (b.r is nil here): a Read
			// after the ended attempt must answer the same way, not panic.
			if _, err := b.Read(make([]byte, 1)); !errors.Is(err, tc.wantErr) {
				t.Fatalf("second Read after the attempt ended err=%v want one wrapping %v", err, tc.wantErr)
			}
			// The Source is untouched and open: the uploader closes the body of a
			// ended attempt and the next attempt opens its own.
			if err := b.Close(); err != nil {
				t.Fatal(err)
			}
			next := openBodyOK(t, st)
			if err := next.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// ---- watchdog under backpressure ----

// gatedProxy is a loopback TCP relay between the Source and the seeder. Once
// holdAt bytes have flowed from the seeder it stops reading from the seeder
// until release, keeping the connection open: the peer stays connected and
// simply stops delivering, which is what a slow or choked peer looks like. It
// is how the test makes the read that follows a consumer pause block for a
// controlled time (longer than a watchdog tick, shorter than the timeout).
type gatedProxy struct {
	addr   string
	holdAt int64
	gate   chan struct{}
	held   atomic.Bool // set once the relay is waiting on the gate
}

func startGatedProxy(t *testing.T, target string, holdAt int64) *gatedProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &gatedProxy{addr: ln.Addr().String(), holdAt: holdAt, gate: make(chan struct{})}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c, target)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return p
}

// release lets the held bytes flow.
func (p *gatedProxy) release() { close(p.gate) }

func (p *gatedProxy) relay(c, target net.Conn) error {
	defer c.Close()
	buf := make([]byte, 32<<10)
	var n int64
	for {
		if n >= p.holdAt {
			p.held.Store(true)
			<-p.gate // returns at once once released
		}
		rn, err := target.Read(buf)
		if rn > 0 {
			if _, werr := c.Write(buf[:rn]); werr != nil {
				return werr
			}
			n += int64(rn)
		}
		if err != nil {
			return err
		}
	}
}

func (p *gatedProxy) serve(c net.Conn, target string) {
	defer c.Close()
	up, err := net.Dial("tcp", target)
	if err != nil {
		return
	}
	defer up.Close()
	go func() {
		_, _ = io.Copy(up, c) // client → seeder: never held
		_ = up.Close()
	}()
	_ = p.relay(c, up)
}

// TestConsumerBackpressureLongerThanStallTimeoutIsNotAStall is the regression
// for the watchdog clock: the stall clock used to keep the timestamp of the
// previous read, so a consumer that paused longer than StallTimeout made the
// watchdog cancel the very next read the moment it blocked and report
// ErrStalled with the peer connected. Now only the outstanding read is timed,
// so the pause is invisible and a read blocked by the peer for less than the
// timeout resumes when the peer delivers again.
func TestConsumerBackpressureLongerThanStallTimeoutIsNotAStall(t *testing.T) {
	h := newHarness(t, standardSpecs)
	seed := startSeeder(t, h.fx)
	const stall = 500 * time.Millisecond
	const hold = 200 * time.Millisecond // > one watchdog tick (stall/4), < stall
	// The relay delivers about the first MiB (the seeder→client stream carries
	// a little protocol overhead besides piece data) and then holds, so the
	// readahead cannot fill the cache past that and the file (4 MiB+) can
	// only be finished once the relay is released.
	proxy := startGatedProxy(t, seed.addr, 1*miB)
	s := h.source(t, proxy.addr, func(c *Config) { c.StallTimeout = stall })
	st := h.stager(s, 2)
	fx := h.fx.Files[2]
	b := openBodyOK(t, st)

	// First burst: a small read, well inside what the relay delivers.
	head := make([]byte, 100<<10)
	if _, err := io.ReadFull(b, head); err != nil {
		t.Fatalf("first burst: %v", err)
	}
	// The consumer pauses for three stall timeouts with no read in progress.
	time.Sleep(3 * stall)

	// The resumed reads consume what the relay already delivered and then
	// block on the hold, outstanding, with the peer still connected.
	type result struct {
		data []byte
		err  error
	}
	res := make(chan result, 1)
	go func() {
		rest, err := readStrictErr(b)
		res <- result{rest, err}
	}()
	waitFor(t, "the resumed read to block on the held peer", 10*time.Second, func() bool {
		return proxy.held.Load() && b.cycleActive()
	})
	// Held longer than a watchdog tick: the stale clock would fire here.
	time.Sleep(hold)
	if b.Stalls() != 0 {
		t.Fatalf("watchdog fired %d stall(s) on a read blocked for less than the timeout after a consumer pause", b.Stalls())
	}
	proxy.release()
	select {
	case r := <-res:
		if r.err != nil {
			t.Fatalf("resumed read ended with %v (%d bytes); a consumer pause was counted as a peer stall", r.err, len(r.data))
		}
		got := append(append([]byte(nil), head...), r.data...)
		if int64(len(got)) != fx.Length || !bytes.Equal(got, fixtureBytes(t, h, fx)) {
			t.Fatalf("read %d bytes after the pause, want the %d fixture bytes", len(got), fx.Length)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the resumed read never completed after the peer delivered again")
	}
	if b.Stalls() != 0 || s.Stats().Stalls != 0 {
		t.Fatalf("consumer pause counted as a stall: body=%d source=%d", b.Stalls(), s.Stats().Stalls)
	}
	if b.SourceError() != nil {
		t.Fatalf("unexpected source error %v", b.SourceError())
	}
	if err := b.Verify(fx.Length, fx.SHA256); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if stats := s.Stats(); stats.Rebuilds != 0 {
		t.Fatalf("consumer pause triggered %d rebuilds", stats.Rebuilds)
	}
}

// readStrictErr is readStrict without the t.Fatal, for a reader goroutine.
func readStrictErr(r io.Reader) ([]byte, error) {
	var out []byte
	buf := make([]byte, 100<<10)
	for {
		n, err := r.Read(buf)
		out = append(out, buf[:n]...)
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		if n == 0 {
			return out, errors.New("read returned 0 bytes and no error")
		}
	}
}

// ---- attempt ended after the rebuild swap ----

// TestAttemptEndedAfterTheRebuildSwapKeepsTheBudget covers the other end of
// the rebuild window from TestAttemptEndedDuringARealRebuildEndsTheRebuild:
// the attempt ends AFTER the rebuilt client took the old one's place and
// BEFORE rebuild returned. Read used to give the reserved budget back
// whenever the attempt context was done, so a client that was installed
// stayed active without counting against MaxRebuilds. The swap being done,
// the budget stays spent; the read ends the way the attempt ended it (the
// cancellation, or ErrClosed when the body was closed), the Source keeps the
// new client and stays open, and a second Read answers the same instead of
// touching the reader the rebuild path closed (it is nil here).
func TestAttemptEndedAfterTheRebuildSwapKeepsTheBudget(t *testing.T) {
	cases := []struct {
		name    string
		end     func(b *Body, cancel context.CancelFunc) <-chan struct{}
		wantErr error
	}{
		{"attempt cancelled", func(_ *Body, cancel context.CancelFunc) <-chan struct{} {
			cancel()
			return nil
		}, context.Canceled},
		{"body closed", func(b *Body, _ context.CancelFunc) <-chan struct{} {
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = b.Close()
			}()
			return done
		}, ErrClosed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, standardSpecs)
			poison := startPoisonSeeder(t, h)
			s := h.source(t, poison.addr, func(c *Config) { c.StallTimeout = 300 * time.Millisecond })
			s.mu.Lock()
			oldClient := s.client
			s.mu.Unlock()
			// The barrier is the window itself: rebuild has installed its
			// client and closed the old one, but has not returned yet. Nothing
			// is gated in startClient, so this is a complete, real rebuild.
			swapped := make(chan struct{})
			release := newGate(t)
			var once sync.Once
			s.rebuildInstalledHook = func() { once.Do(func() { close(swapped); release.wait() }) }
			st := h.stager(s, 0)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			opened, err := st.OpenBody(ctx, st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion)
			if err != nil {
				t.Fatalf("OpenBody: %v", err)
			}
			b := opened.(*Body)
			readErr := make(chan error, 1)
			go func() {
				_, err := b.Read(make([]byte, 64<<10))
				readErr <- err
			}()
			select {
			case <-swapped:
			case err := <-readErr:
				t.Fatalf("read ended with %v before the rebuild swapped the client", err)
			case <-time.After(20 * time.Second):
				t.Fatal("the poisoned peer was never banned into a rebuild")
			}
			s.mu.Lock()
			newClient := s.client
			s.mu.Unlock()
			if newClient == nil || newClient == oldClient {
				t.Fatal("the installed-rebuild hook ran before the client was swapped")
			}
			if stats := s.Stats(); stats.Stalls != 1 || stats.Rebuilds != 1 {
				t.Fatalf("stats=%+v want one stall and the rebuild counted", stats)
			}

			endedAt := time.Now()
			closeDone := tc.end(b, cancel)
			// The attempt is over (the body's context is done for certain: Close
			// may still be waiting to be scheduled) but the read cannot end
			// before the rebuild it is in returns: a read ending here would mean
			// it abandoned a recovery still running on its own goroutine.
			select {
			case <-b.ctx.Done():
			case <-time.After(10 * time.Second):
				t.Fatal("ending the attempt did not end the body's context")
			}
			select {
			case err := <-readErr:
				t.Fatalf("read ended with %v while its rebuild was still returning", err)
			case <-time.After(150 * time.Millisecond):
			}
			release.release()
			select {
			case err := <-readErr:
				if !errors.Is(err, tc.wantErr) || errors.Is(err, ErrStalled) {
					t.Fatalf("read after the swap ended with %v, want one wrapping %v and never ErrStalled", err, tc.wantErr)
				}
				if d := time.Since(endedAt); d > 2*time.Second {
					t.Fatalf("ending the attempt took %s to end the read after the swap", d)
				}
				t.Logf("read ended %s after the attempt ended (rebuild kept)", time.Since(endedAt))
			case <-time.After(10 * time.Second):
				t.Fatal("ending the attempt did not end the read after the swap")
			}
			if closeDone != nil {
				select {
				case <-closeDone:
				case <-time.After(10 * time.Second):
					t.Fatal("Close never returned after the rebuild ended")
				}
			}
			if err := b.SourceError(); err != nil {
				t.Fatalf("the ended attempt recorded as a source failure: %v", err)
			}
			// A rebuild that swapped the client keeps its budget, unlike one
			// that installed nothing.
			s.mu.Lock()
			installed := s.client
			s.mu.Unlock()
			if installed != newClient {
				t.Fatal("the client installed by the rebuild was replaced")
			}
			if stats := s.Stats(); stats.Rebuilds != 1 {
				t.Fatalf("a rebuild that installed its client gave its budget back: %+v", stats)
			}
			// The reader was closed for the rebuild and never reopened: the
			// next Read must answer the attempt's end, not panic on nil.
			if _, err := b.Read(make([]byte, 1)); !errors.Is(err, tc.wantErr) {
				t.Fatalf("second Read after the attempt ended err=%v want one wrapping %v", err, tc.wantErr)
			}
			if err := b.Close(); err != nil {
				t.Fatal(err)
			}
			if stats := s.Stats(); stats.Rebuilds != 1 {
				t.Fatalf("closing the body gave back an installed rebuild's budget: %+v", stats)
			}
			// The Source is open on its new client for the next attempt.
			next := openBodyOK(t, st)
			if err := next.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// ---- cache re-hash cancelled inside one piece ----

// hashingStorage is a storage.ClientImpl whose every piece is reported
// complete and holds `data` from offset 0. Its first block read announces the
// hash is in progress and then, when hold is set, waits on it: that is how a
// cancel is landed in the middle of ONE piece's hash, between two blocks.
// dropped counts MarkNotComplete calls, reads counts block reads.
type hashingStorage struct {
	data         []byte
	entered      chan struct{}
	hold         chan struct{} // nil = never held
	eofOnRelease bool          // the held block returns io.EOF instead of bytes
	reads        atomic.Int32
	dropped      atomic.Int32
}

func (s *hashingStorage) OpenTorrent(context.Context, *metainfo.Info, metainfo.Hash) (storage.TorrentImpl, error) {
	return storage.TorrentImpl{PieceWithHash: func(mp metainfo.Piece, _ g.Option[[]byte]) storage.PieceImpl {
		// Only piece 0 holds s.data; every other piece is simply absent.
		return &hashingPiece{s: s, complete: mp.Index() == 0}
	}}, nil
}

type hashingPiece struct {
	s        *hashingStorage
	complete bool
}

func (p *hashingPiece) ReadAt(b []byte, off int64) (int, error) {
	if n := p.s.reads.Add(1); n == 1 {
		close(p.s.entered)
		if p.s.hold != nil {
			<-p.s.hold
			if p.s.eofOnRelease {
				return 0, io.EOF
			}
		}
	}
	if off >= int64(len(p.s.data)) {
		return 0, io.EOF
	}
	return copy(b, p.s.data[off:]), nil
}

func (p *hashingPiece) WriteAt([]byte, int64) (int, error) { return 0, errors.New("read-only") }
func (p *hashingPiece) MarkComplete() error                { return nil }
func (p *hashingPiece) MarkNotComplete() error             { p.s.dropped.Add(1); return nil }
func (p *hashingPiece) Completion() storage.Completion {
	return storage.Completion{Ok: true, Complete: p.complete}
}

// TestVerifyCachedPiecesCancelDuringTheHashKeepsThePiece is the regression
// for the context of the cache re-hash: verifyCachedPieces used to check ctx
// between pieces only, so a piece's whole hash ran to its end after the
// cancel (Body.Close or StreamUpload waited on it) and a piece whose check
// never finished could be marked invalid. Now the hash reads the piece in
// blocks and stops at the first block after the cancel, returning the
// context's error and leaving the piece untouched. The controls prove the
// chunked reader still hashes a whole piece: matching bytes are kept,
// mismatching bytes are dropped (once).
func TestVerifyCachedPiecesCancelDuringTheHashKeepsThePiece(t *testing.T) {
	h := newHarness(t, standardSpecs)
	mi, err := metainfo.Load(bytes.NewReader(h.fx.Metainfo))
	if err != nil {
		t.Fatal(err)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(h.fx.Files)) == 0 || h.fx.Files[0].Length < pieceLen {
		t.Fatal("fixture file 0 is shorter than one piece")
	}
	// Piece 0 is the first pieceLen bytes of the single-file-stacked v1 layout.
	good := fixtureBytes(t, h, h.fx.Files[0])[:pieceLen]
	hash0 := info.Piece(0).V1Hash()
	if v1 := hash0.UnwrapPtr(); v1 == nil {
		t.Fatal("piece 0 has no v1 hash")
	}
	poison := bytes.Repeat([]byte{0xa5}, int(pieceLen))

	// Control 1: a hash that runs to its end keeps a piece whose bytes match
	// and reads the piece in more than one block.
	kept := &hashingStorage{data: good, entered: make(chan struct{})}
	if err := verifyCachedPieces(context.Background(), kept, &info, mi.HashInfoBytes()); err != nil {
		t.Fatalf("verifying a matching piece: %v", err)
	}
	if n := kept.dropped.Load(); n != 0 {
		t.Fatalf("a matching piece was dropped %d times", n)
	}
	if n := kept.reads.Load(); n < int32(pieceLen/verifyChunk) {
		t.Fatalf("the hash read piece 0 in %d block(s), want at least %d (it is no longer chunked)", n, pieceLen/verifyChunk)
	}

	// Control 2: a hash that runs to its end drops a piece whose bytes do not
	// match, exactly once.
	bad := &hashingStorage{data: poison, entered: make(chan struct{})}
	if err := verifyCachedPieces(context.Background(), bad, &info, mi.HashInfoBytes()); err != nil {
		t.Fatalf("verifying a mismatching piece: %v", err)
	}
	if n := bad.dropped.Load(); n != 1 {
		t.Fatalf("a mismatching piece was dropped %d times, want exactly once", n)
	}

	// The regression: the cancel lands while the FIRST block of piece 0 is
	// being read. The held block ends one of two ways: it completes (what a
	// disk read does) and the NEXT block's context check stops the hash; or it
	// returns a premature io.EOF (a read cut short right after the cancel),
	// which GeneratePieces absorbs as a clean end of input. Neither may drop
	// the piece: both must report the context's error after that one block.
	for _, tc := range []struct {
		name         string
		eofOnRelease bool
	}{
		{"cancel between blocks", false},
		{"held block returns EOF after the cancel", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			st := &hashingStorage{data: poison, entered: make(chan struct{}), hold: make(chan struct{}), eofOnRelease: tc.eofOnRelease}
			go func() {
				<-st.entered
				cancel()
				close(st.hold)
			}()
			cancelledAt := time.Now()
			err := verifyCachedPieces(ctx, st, &info, mi.HashInfoBytes())
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("verifyCachedPieces err=%v want the context's error", err)
			}
			if d := time.Since(cancelledAt); d > 5*time.Second {
				t.Fatalf("the cancelled verification took %s to return", d)
			}
			if n := st.reads.Load(); n != 1 {
				t.Fatalf("the hash read %d block(s) of piece 0, want only the one in progress when the cancel landed", n)
			}
			if n := st.dropped.Load(); n != 0 {
				t.Fatalf("a piece whose hash was cancelled was dropped %d times: it must keep its state", n)
			}
		})
	}
}

// ---- concurrent Close calls ----

// closeResult is what a Close caller observes the instant Close returns.
type closeResult struct {
	stopped bool // the body's watchdog has exited
	free    bool // the source accepts a new body
}

// sourceBusy reads the source's busy flag under its own lock, so concurrent
// Close callers can each sample it at their return without racing on the
// harness's unsynchronised OpenBody counter.
func (b *Body) sourceBusy() bool {
	b.src.mu.Lock()
	defer b.src.mu.Unlock()
	return b.src.active
}

// closeCommitted reports whether a Close has taken ownership of the cleanup
// (unlike closeWaiting, it stays true once the cycle has ended).
func (b *Body) closeCommitted() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// closeAndSample calls Close and, right at its return, records the two
// post-conditions Close promises every caller.
func closeAndSample(b *Body) closeResult {
	_ = b.Close()
	return closeResult{stopped: b.watchdogStopped(), free: !b.sourceBusy()}
}

// TestConcurrentCloseCallsReturnOnlyAfterTheCleanup is the regression for
// the second Close: Body.Close used to answer at once any caller that found
// the body already closed, while the first Close was still waiting for the
// read cycle, the watchdog and the release. Every caller now waits for the
// cleanup, so "Close returned" means the same for all of them: the read
// cycle is over, the watchdog has exited and the source is free. The
// post-conditions are sampled at each return, never after the read's result
// (which would hide a Close that returned early).
func TestConcurrentCloseCallsReturnOnlyAfterTheCleanup(t *testing.T) {
	const callers = 3
	t.Run("during a pending recovery", func(t *testing.T) {
		h := newHarness(t, standardSpecs)
		dead := deadLoopbackAddr(t)
		s := h.source(t, dead, func(c *Config) { c.StallTimeout = 200 * time.Millisecond })
		entered := make(chan string, 1)
		var once sync.Once
		release := newGate(t)
		s.recoveryHook = func(stage string) { once.Do(func() { entered <- stage; release.wait() }) }
		st := h.stager(s, 0)
		b := openBodyOK(t, st)
		readErr := make(chan error, 1)
		go func() {
			_, err := b.Read(make([]byte, 64<<10))
			readErr <- err
		}()
		select {
		case stage := <-entered:
			if stage != "stall" {
				t.Fatalf("recovery stage %q want stall", stage)
			}
		case err := <-readErr:
			t.Fatalf("read ended with %v before any stall recovery", err)
		case <-time.After(10 * time.Second):
			t.Fatal("the read never stalled on the dead peer")
		}
		results := make(chan closeResult, callers)
		for i := 0; i < callers; i++ {
			go func() { results <- closeAndSample(b) }()
		}
		// Barrier: the owning Close is in its wait for the read cycle, so
		// the others have found the body closed and are past the flag.
		waitFor(t, "Close to commit to waiting for the read cycle", 10*time.Second, b.closeWaiting)
		select {
		case r := <-results:
			t.Fatalf("a Close returned while the read cycle was still held: %+v", r)
		case <-time.After(150 * time.Millisecond):
		}
		release.release()
		for i := 0; i < callers; i++ {
			select {
			case r := <-results:
				if !r.stopped || !r.free {
					t.Fatalf("Close %d returned with watchdog stopped=%v source free=%v; want both true", i, r.stopped, r.free)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("Close %d never returned after the read cycle ended", i)
			}
		}
		select {
		case err := <-readErr:
			if !errors.Is(err, ErrClosed) {
				t.Fatalf("read after Close err=%v want ErrClosed", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Close did not end the read")
		}
		if stats := s.Stats(); stats.Stalls != 1 {
			t.Fatalf("stats=%+v want exactly one stall decision", stats)
		}
		// Only now is the source free for a new body.
		b2 := openBodyOK(t, st)
		if err := b2.Close(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("during a blocked read", func(t *testing.T) {
		h := newHarness(t, standardSpecs)
		s := h.source(t, deadLoopbackAddr(t), func(c *Config) { c.StallTimeout = time.Hour })
		st := h.stager(s, 0)
		b := openBodyOK(t, st)
		readErr := make(chan error, 1)
		go func() {
			_, err := b.Read(make([]byte, 64<<10))
			readErr <- err
		}()
		waitFor(t, "the blocked read to own the cycle", 10*time.Second, b.cycleActive)
		results := make(chan closeResult, callers)
		for i := 0; i < callers; i++ {
			go func() { results <- closeAndSample(b) }()
		}
		// The cycle ends as soon as the owning Close cancels it, so the
		// post-conditions are sampled at each return, not after the read.
		waitFor(t, "a Close to take ownership of the cleanup", 10*time.Second, b.closeCommitted)
		for i := 0; i < callers; i++ {
			select {
			case r := <-results:
				if !r.stopped || !r.free {
					t.Fatalf("Close %d returned with watchdog stopped=%v source free=%v; want both true", i, r.stopped, r.free)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("Close %d never returned", i)
			}
		}
		select {
		case err := <-readErr:
			if !errors.Is(err, ErrClosed) {
				t.Fatalf("read after Close err=%v want ErrClosed", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Close did not end the blocked read")
		}
		// Only now is the source free for a new body.
		b2 := openBodyOK(t, st)
		if err := b2.Close(); err != nil {
			t.Fatal(err)
		}
	})
}
