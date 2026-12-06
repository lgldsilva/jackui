package publicationstream

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// smallSpecs is a compact multi-file torrent for the piece reader: three
// files whose boundaries all fall strictly inside a piece, so every file
// boundary is shared with a neighbour, and the last piece is short.
var smallSpecs = []fixtureSpec{
	{Path: "a.bin", Length: 300_000}, // 44_464 bytes into piece 1
	{Path: "b.bin", Length: 200_000}, // starts and ends inside pieces
	{Path: "c.bin", Length: 150_000}, // total 650_000: piece 2 is 137_428 bytes
}

// concatenation is the fixture's whole byte stream, what pieces cover.
func concatenation(t *testing.T, h *harness) []byte {
	t.Helper()
	var out []byte
	for _, f := range h.fx.Files {
		out = append(out, fixtureBytes(t, h, f)...)
	}
	return out
}

// TestPieceReaderServesWholePiecesAcrossFileBoundaries: every piece of the
// torrent, including the short last one and the pieces that straddle file
// boundaries, is delivered whole from the loopback seeder, byte for byte.
func TestPieceReaderServesWholePiecesAcrossFileBoundaries(t *testing.T) {
	h := newHarness(t, smallSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	want := concatenation(t, h)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pr, err := s.OpenPieceReader(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	mi, _ := metainfo.Load(bytes.NewReader(h.fx.Metainfo))
	info, _ := mi.UnmarshalInfo()
	if pr.NumPieces() != info.NumPieces() || pr.PieceLength() != info.PieceLength {
		t.Fatalf("geometry: pieces=%d/%d length=%d/%d", pr.NumPieces(), info.NumPieces(), pr.PieceLength(), info.PieceLength)
	}
	for i := 0; i < info.NumPieces(); i++ {
		n := int(pr.PieceLen(i))
		if int64(n) != info.Piece(i).Length() {
			t.Fatalf("piece %d length %d, metainfo says %d", i, n, info.Piece(i).Length())
		}
		buf := make([]byte, n)
		if err := pr.ReadPiece(ctx, i, buf); err != nil {
			t.Fatalf("piece %d: %v", i, err)
		}
		start := int64(i) * info.PieceLength
		if !bytes.Equal(buf, want[start:start+int64(n)]) {
			t.Fatalf("piece %d differs from the fixture", i)
		}
	}
	if st := s.Stats(); st.CacheFilled > st.CacheCapacity {
		t.Fatalf("cache accounting %d above capacity %d", st.CacheFilled, st.CacheCapacity)
	}
}

// TestPieceReaderRefusesWrongIndexAndBufferSize: a wrong index or a buffer
// that is not exactly the piece's effective length is refused before any
// read, so a caller can never be handed a partial piece as success.
func TestPieceReaderRefusesWrongIndexAndBufferSize(t *testing.T) {
	h := newHarness(t, smallSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	n := int(pr.NumPieces())
	for _, tc := range []struct {
		name  string
		index int
		size  int
	}{
		{"negative index", -1, int(pr.PieceLen(0))},
		{"index at end", n, int(pr.PieceLen(0))},
		{"short buffer", 0, int(pr.PieceLen(0)) - 1},
		{"long buffer", 0, int(pr.PieceLen(0)) + 1},
		{"last piece with full length", n - 1, int(pr.PieceLength())},
	} {
		err := pr.ReadPiece(context.Background(), tc.index, make([]byte, tc.size))
		if !errors.Is(err, ErrAdmission) {
			t.Fatalf("%s: err=%v, want ErrAdmission", tc.name, err)
		}
	}
	// Refusals are not terminal: a valid read still works.
	buf := make([]byte, pr.PieceLen(0))
	if err := pr.ReadPiece(context.Background(), 0, buf); err != nil {
		t.Fatalf("valid read after refusals: %v", err)
	}
}

// TestPieceReaderIsExclusiveWithBodiesAndReleasesOnClose: the piece reader
// and a body share the source's single active slot. Whichever comes second
// gets ErrBusy; Close releases the slot and nothing of the closed reader
// is usable again.
func TestPieceReaderIsExclusiveWithBodiesAndReleasesOnClose(t *testing.T) {
	h := newHarness(t, smallSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.File(context.Background(), 0, 300_000); err != nil {
		t.Fatal(err)
	}
	f, _ := s.File(context.Background(), 1, 200_000)
	if b, err := f.Open(); !errors.Is(err, ErrBusy) {
		_ = b.Close()
		t.Fatalf("body while a piece reader is active: err=%v want ErrBusy", err)
	}
	if _, err := s.OpenPieceReader(context.Background()); !errors.Is(err, ErrBusy) {
		t.Fatalf("second piece reader: err=%v want ErrBusy", err)
	}
	if err := pr.Close(); err != nil {
		t.Fatal(err)
	}
	if err := pr.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := pr.ReadPiece(context.Background(), 0, make([]byte, pr.PieceLen(0))); !errors.Is(err, ErrClosed) {
		t.Fatalf("read after Close: err=%v want ErrClosed", err)
	}
	b, err := f.Open()
	if err != nil {
		t.Fatalf("body after the piece reader closed: %v", err)
	}
	defer b.Close()
	pr2, err := s.OpenPieceReader(context.Background())
	if !errors.Is(err, ErrBusy) {
		pr2.Close()
		t.Fatalf("piece reader while a body is active: err=%v want ErrBusy", err)
	}
}

// blockedPieceRead starts a ReadPiece against a peer that never answers and
// returns the result channel plus the moment the read is known to be
// blocked (first progress of the wait loop).
func blockedPieceRead(pr *PieceReader) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- pr.ReadPiece(context.Background(), 0, make([]byte, pr.PieceLen(0)))
	}()
	return done
}

// TestPieceReaderAttemptCancelEndsBlockedReadAndKeepsTheSource: cancelling
// the attempt context ends a read that waits for data at once, with the
// context's error, the Source stays open and the slot is released.
func TestPieceReaderAttemptCancelEndsBlockedReadAndKeepsTheSource(t *testing.T) {
	h := newHarness(t, smallSpecs)
	s := h.source(t, deadLoopbackAddr(t), nil)
	ctx, cancel := context.WithCancel(context.Background())
	pr, err := s.OpenPieceReader(ctx)
	if err != nil {
		t.Fatal(err)
	}
	done := blockedPieceRead(pr)
	select {
	case err := <-done:
		t.Fatalf("read returned before the cancel: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	started := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err=%v want the context's error", err)
		}
		if !errors.Is(err, ErrPieceUnavailable) {
			t.Fatalf("err=%v want ErrPieceUnavailable wrapping it", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not end the blocked read")
	}
	t.Logf("cancel observed after %s", time.Since(started))
	if err := pr.Close(); err != nil {
		t.Fatal(err)
	}
	pr2, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatalf("source not released after a canceled attempt: %v", err)
	}
	pr2.Close()
	if st := s.Stats(); st.CacheFilled != 0 {
		t.Fatalf("cache holds %d bytes without a peer", st.CacheFilled)
	}
}

// TestPieceReaderPerCallCancelIsObserved: a context passed to ReadPiece
// ends that read too, independently of the attempt's.
func TestPieceReaderPerCallCancelIsObserved(t *testing.T) {
	h := newHarness(t, smallSpecs)
	s := h.source(t, deadLoopbackAddr(t), nil)
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- pr.ReadPiece(ctx, 1, make([]byte, pr.PieceLen(1))) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrPieceUnavailable) {
			t.Fatalf("err=%v want ErrPieceUnavailable wrapping context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("per-call cancel did not end the blocked read")
	}
	// The reader is still usable: the attempt itself was not cancelled.
	if err := pr.ReadPiece(context.Background(), -1, nil); !errors.Is(err, ErrAdmission) {
		t.Fatalf("reader unusable after a per-call cancel: %v", err)
	}
}

// TestPieceReaderSourceCloseEndsBlockedRead: closing the Source while a
// piece read is blocked ends it with ErrClosed, and Close on the reader
// afterwards is a no-op.
func TestPieceReaderSourceCloseEndsBlockedRead(t *testing.T) {
	h := newHarness(t, smallSpecs)
	s := h.source(t, deadLoopbackAddr(t), nil)
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	done := blockedPieceRead(pr)
	time.Sleep(150 * time.Millisecond)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("err=%v want ErrClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Source.Close did not end the blocked read")
	}
	if err := pr.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenPieceReader(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("open after Source.Close: err=%v", err)
	}
}

// TestPieceReaderCloseEndsBlockedReadAndWaitsForTheCycle: Close on the
// reader itself ends a blocked read with ErrClosed and returns only after
// the read has returned.
func TestPieceReaderCloseEndsBlockedReadAndWaitsForTheCycle(t *testing.T) {
	h := newHarness(t, smallSpecs)
	s := h.source(t, deadLoopbackAddr(t), nil)
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	done := blockedPieceRead(pr)
	time.Sleep(150 * time.Millisecond)
	if err := pr.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("err=%v want ErrClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not end the blocked read")
	}
	// The slot was released by Close: a body opens.
	f, err := s.File(context.Background(), 0, 300_000)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.Open()
	if err != nil {
		t.Fatalf("body after the piece reader closed: %v", err)
	}
	b.Close()
}

// TestPieceReaderStallFailsFast: a read that gets no piece within the stall
// timeout fails with ErrStalled, bounded, instead of blocking forever. There
// is no stall recovery for the piece reader in this slice (no re-add, no
// rebuild): it fails fast, and the slot is released by Close.
func TestPieceReaderStallFailsFast(t *testing.T) {
	h := newHarness(t, smallSpecs)
	s := h.source(t, deadLoopbackAddr(t), func(c *Config) { c.StallTimeout = 300 * time.Millisecond })
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	started := time.Now()
	err = pr.ReadPiece(context.Background(), 0, make([]byte, pr.PieceLen(0)))
	if !errors.Is(err, ErrStalled) || !errors.Is(err, ErrPieceUnavailable) {
		t.Fatalf("err=%v want ErrPieceUnavailable wrapping ErrStalled", err)
	}
	if d := time.Since(started); d < 250*time.Millisecond || d > 5*time.Second {
		t.Fatalf("stall decided after %s, want about the configured timeout", d)
	}
	// Not terminal for the reader: the error is per call.
	if err := pr.ReadPiece(context.Background(), -1, nil); !errors.Is(err, ErrAdmission) {
		t.Fatalf("reader unusable after a stall: %v", err)
	}
}

// TestPieceReaderOutOfOrderAndRepeatedPieces: pieces can be requested in any
// order and more than once; each read returns the piece whole. The piece
// reader keeps no cache of its own: what it serves is the bounded cache.
func TestPieceReaderOutOfOrderAndRepeatedPieces(t *testing.T) {
	h := newHarness(t, smallSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	want := concatenation(t, h)
	read := func(i int) []byte {
		buf := make([]byte, pr.PieceLen(i))
		if err := pr.ReadPiece(context.Background(), i, buf); err != nil {
			t.Fatalf("piece %d: %v", i, err)
		}
		return buf
	}
	for _, i := range []int{2, 0, 1, 1, 2, 0} {
		got := read(i)
		start := int64(i) * pr.PieceLength()
		if !bytes.Equal(got, want[start:start+int64(len(got))]) {
			t.Fatalf("piece %d differs", i)
		}
	}
	// The cancelled context of a finished read is not consulted after it.
	buf := make([]byte, pr.PieceLen(0))
	ctx, cancel := context.WithCancel(context.Background())
	if err := pr.ReadPiece(ctx, 0, buf); err != nil {
		t.Fatal(err)
	}
	cancel()
	if !bytes.Equal(buf, want[:pr.PieceLength()]) {
		t.Fatal("piece 0 differs after its context was cancelled post-return")
	}
}

// TestPieceReaderDoesNotWriteAfterReturn: the buffer handed to ReadPiece is
// written only inside the call (the PieceSource contract of
// publicationpieces). After a successful return and a settle window, the
// buffer is unchanged; run under -race this is the adapter's check.
func TestPieceReaderDoesNotWriteAfterReturn(t *testing.T) {
	h := newHarness(t, smallSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	buf := make([]byte, pr.PieceLen(0))
	if err := pr.ReadPiece(context.Background(), 0, buf); err != nil {
		t.Fatal(err)
	}
	snap := bytes.Clone(buf)
	time.Sleep(50 * time.Millisecond)
	if !bytes.Equal(buf, snap) {
		t.Fatal("buffer changed after ReadPiece returned")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = bytes.Compare(buf, snap) }()
	}
	wg.Wait()
}

// TestAdmitMetainfoIsTheEnvelopePolicyNewRuns: AdmitMetainfo is the whole-
// document policy New applies first. A document the library's typed decode
// refuses (announce as an integer) is refused by it, before any cache is
// created, with the same error New gives; a document New admits is admitted
// with the same infohash, piece length and file geometry.
func TestAdmitMetainfoIsTheEnvelopePolicyNewRuns(t *testing.T) {
	h := newHarness(t, smallSpecs)
	mi, info, err := AdmitMetainfo(h.fx.Metainfo)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := metainfo.Load(bytes.NewReader(h.fx.Metainfo))
	if mi.HashInfoBytes() != want.HashInfoBytes() || info.PieceLength != pieceLen || len(info.UpvertedFiles()) != len(smallSpecs) {
		t.Fatalf("admitted geometry differs: hash=%s pl=%d files=%d", mi.HashInfoBytes(), info.PieceLength, len(info.UpvertedFiles()))
	}
	var off int64
	for i, f := range info.UpvertedFiles() {
		if f.TorrentOffset != off || f.Length != smallSpecs[i].Length {
			t.Fatalf("file %d: offset %d length %d, want %d/%d", i, f.TorrentOffset, f.Length, off, smallSpecs[i].Length)
		}
		off += f.Length
	}
	// "announce" as an integer: the info dict is untouched (same infohash),
	// but the library's typed decode of the whole document refuses it.
	bad := append([]byte("d8:announcei0e"), h.fx.Metainfo[1:]...)
	if _, _, err := AdmitMetainfo(bad); !errors.Is(err, ErrAdmission) {
		t.Fatalf("integer announce: err=%v want ErrAdmission", err)
	}
	if got, _, _ := AdmitMetainfo(h.fx.Metainfo); got.HashInfoBytes() != metainfo.HashBytes(mustInfoBytes(t, bad)) {
		t.Fatal("fixture: the bad document must keep the info dict")
	}
	for _, tc := range []struct {
		name string
		doc  []byte
		want string
	}{
		{"empty", nil, "metainfo"},
		{"magnet without info", []byte("d8:announce39:http://tracker.example.invalid/announcee"), "info bytes"},
	} {
		if _, _, err := AdmitMetainfo(tc.doc); !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err=%v want ErrAdmission mentioning %q", tc.name, err, tc.want)
		}
	}
	// The same document is refused by New too, and leaves no cache behind.
	cacheDir := filepath.Join(h.tmp, "cache-envelope")
	if s, err := New(context.Background(), Config{Metainfo: bad, CacheDir: cacheDir, Capacity: cacheCap, Peers: []string{deadLoopbackAddr(t)}}); err == nil || !errors.Is(err, ErrAdmission) || s != nil {
		t.Fatalf("New accepted a document AdmitMetainfo refuses: %v", err)
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("refused envelope created the cache dir: %v", err)
	}
	// Metainfo() is a copy of the admitted bytes.
	s := h.source(t, deadLoopbackAddr(t), nil)
	if !bytes.Equal(s.Metainfo(), h.fx.Metainfo) || s.PieceLength() != pieceLen {
		t.Fatal("Metainfo()/PieceLength() disagree with the admitted document")
	}
	m := s.Metainfo()
	m[0] ^= 0xff
	if !bytes.Equal(s.Metainfo(), h.fx.Metainfo) {
		t.Fatal("Metainfo() handed out the Source's own slice")
	}
	f, err := s.File(context.Background(), 1, smallSpecs[1].Length)
	if err != nil || f.Offset() != smallSpecs[0].Length {
		t.Fatalf("file offset: %d err=%v", f.Offset(), err)
	}
}

// mustInfoBytes returns the info dict of a document as the library sees it.
func mustInfoBytes(t *testing.T, doc []byte) []byte {
	t.Helper()
	var only struct {
		InfoBytes bencode.Bytes `bencode:"info"`
	}
	if err := bencode.Unmarshal(doc, &only); err != nil {
		t.Fatal(err)
	}
	return only.InfoBytes
}

// TestPieceReaderPerCallDeadlineKeepsItsCause: the per-call context's own
// deadline surfaces as context.DeadlineExceeded whatever the I/O path; an
// explicit per-call cancel as context.Canceled; the stall as ErrStalled.
// Before, a per-call deadline on a blocked read was reported as Canceled
// because the async callback cancelled the read context without a cause.
func TestPieceReaderPerCallDeadlineKeepsItsCause(t *testing.T) {
	h := newHarness(t, smallSpecs)
	s := h.source(t, deadLoopbackAddr(t), func(c *Config) { c.StallTimeout = 10 * time.Second })
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	buf := make([]byte, pr.PieceLen(0))
	dctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	err = pr.ReadPiece(dctx, 0, buf)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, ErrStalled) || !errors.Is(err, ErrPieceUnavailable) {
		t.Fatalf("per-call deadline: err=%v want DeadlineExceeded under ErrPieceUnavailable, and neither Canceled nor ErrStalled", err)
	}
	cctx, ccancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, ccancel)
	err = pr.ReadPiece(cctx, 0, buf)
	if !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrStalled) {
		t.Fatalf("per-call cancel after a deadline: err=%v want Canceled only", err)
	}
	ccancel()
	// The reader is intact: the attempt was never cancelled.
	if err := pr.ReadPiece(context.Background(), -1, nil); !errors.Is(err, ErrAdmission) {
		t.Fatalf("reader unusable: %v", err)
	}
}

// TestPieceReaderRefusesHybridGeometryBeforeTakingTheSlot: publicationstream
// admits well-formed hybrids, but a whole-piece reader over one would
// compute v1 piece lengths from the v1 file list while the library addresses
// pieces by the v2 tree. OpenPieceReader refuses non-pure-v1 torrents with
// ErrAdmission BEFORE taking the Source's slot or creating a reader.
func TestPieceReaderRefusesHybridGeometryBeforeTakingTheSlot(t *testing.T) {
	tmp := realTempDir(t)
	mi := hybridMetainfo(t, 2, 2, -1, pieceLen)
	s, err := New(context.Background(), Config{Metainfo: mi, CacheDir: filepath.Join(tmp, "cache"), Capacity: 4 * pieceLen, Peers: []string{deadLoopbackAddr(t)}, StallTimeout: stallIn})
	if err != nil {
		t.Fatalf("fixture: a well-formed hybrid is admitted by New: %v", err)
	}
	defer s.Close()
	pr, err := s.OpenPieceReader(context.Background())
	if pr != nil || !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "v1") {
		t.Fatalf("hybrid: pr=%v err=%v want nil and ErrAdmission naming pure v1", pr, err)
	}
	// The slot is free: a body opens.
	f, err := s.File(context.Background(), 0, pieceLen)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.Open()
	if err != nil {
		t.Fatalf("slot taken by a refused piece reader: %v", err)
	}
	b.Close()
}

// TestPieceReaderGeometryIsComputedOnceAndConsistent: the piece lengths come
// from a geometry validated at open (piece count implied by the files'
// total), not from a per-call walk; an inconsistency is refused at open.
func TestPieceReaderGeometryIsComputedOnceAndConsistent(t *testing.T) {
	h := newHarness(t, smallSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	mi, _ := metainfo.Load(bytes.NewReader(h.fx.Metainfo))
	info, _ := mi.UnmarshalInfo()
	if int64(pr.NumPieces()) != (h.fx.Total+pieceLen-1)/pieceLen || int64(pr.NumPieces()) != int64(info.NumPieces()) {
		t.Fatalf("piece count %d disagrees with the files' total %d", pr.NumPieces(), h.fx.Total)
	}
	var sum int64
	for i := 0; i < pr.NumPieces(); i++ {
		if pr.PieceLen(i) <= 0 || pr.PieceLen(i) > pieceLen {
			t.Fatalf("piece %d length %d", i, pr.PieceLen(i))
		}
		sum += pr.PieceLen(i)
	}
	if sum != h.fx.Total {
		t.Fatalf("pieces sum to %d, files total %d", sum, h.fx.Total)
	}
}
