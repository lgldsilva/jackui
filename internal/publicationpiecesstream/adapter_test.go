package publicationpiecesstream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/publicationpieces"
	"github.com/lgldsilva/jackui/internal/publicationstream"
)

// ---- fixture: three files, every boundary strictly inside a piece ----

const (
	pieceLen  = 256 << 10
	cacheCap  = 4 << 20
	stallIn   = 400 * time.Millisecond
	admitWait = 40 * time.Second
)

// fixtureSpec is one file of the loopback fixture.
type fixtureSpec struct {
	Path   string
	Length int64
}

// fixture is a multi-file v1 torrent on disk plus its whole byte stream and
// the independent SHA-256 of each file. Every internal file boundary falls
// strictly inside a piece; the last piece is short.
type fixture struct {
	Metainfo []byte
	InfoHash metainfo.Hash
	Root     string // <tmp>/<name>
	Stream   []byte // concatenation of every file
	SHA256   []string
	Offset   []int64
	Lengths  []int64
}

// specs: the target file (index 1) starts inside piece 1 and ends inside
// piece 2, so BOTH its boundary pieces carry a neighbour's bytes.
var specs = []fixtureSpec{
	{Path: "video/part-a.bin", Length: 300_000},
	{Path: "video/part-b.bin", Length: 400_000},
	{Path: "extras/credits.bin", Length: 150_000},
}

const target = 1

// content derives deterministic, incompressible content from a seed.
func content(seed byte, n int64) []byte {
	out := make([]byte, n)
	var h [32]byte
	for i := int64(0); i < n; i += int64(len(h)) {
		h = sha256.Sum256(append([]byte{seed}, []byte{byte(i), byte(i >> 8), byte(i >> 16), byte(i >> 24), byte(i >> 32)}...))
		copy(out[i:], h[:])
	}
	return out
}

func buildFixture(t *testing.T, seed byte) *fixture {
	t.Helper()
	tmp := realTempDir(t)
	const name = "pieces-adapter-fixture"
	info := metainfo.Info{Name: name, PieceLength: pieceLen}
	fx := &fixture{Root: filepath.Join(tmp, name)}
	for i, spec := range specs {
		abs := filepath.Join(fx.Root, filepath.FromSlash(spec.Path))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		data := content(seed+byte(i), spec.Length)
		if err := os.WriteFile(abs, data, 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		fx.Stream = append(fx.Stream, data...)
		fx.SHA256 = append(fx.SHA256, hex.EncodeToString(sum[:]))
		fx.Offset = append(fx.Offset, int64(len(fx.Stream))-spec.Length)
		fx.Lengths = append(fx.Lengths, spec.Length)
		info.Files = append(info.Files, metainfo.FileInfo{Length: spec.Length, Path: strings.Split(spec.Path, "/")})
	}
	if err := info.GeneratePieces(func(fi metainfo.FileInfo) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(fx.Stream[fi.TorrentOffset : fi.TorrentOffset+fi.Length])), nil
	}); err != nil {
		t.Fatal(err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: infoBytes}).Write(&out); err != nil {
		t.Fatal(err)
	}
	fx.Metainfo = out.Bytes()
	fx.InfoHash = metainfo.HashBytes(infoBytes)
	return fx
}

func realTempDir(t *testing.T) string {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return tmp
}

// ---- loopback seeder: no tracker, DHT, PEX, LSD, webseed or uTP ----

type seeder struct {
	cl   *torrent.Client
	addr string
}

func loopbackClientConfig() *torrent.ClientConfig {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DisableTrackers = true
	cfg.NoDHT = true
	cfg.DisableWebseeds = true
	cfg.DisableWebtorrent = true
	cfg.DisablePEX = true
	cfg.DisableIPv6 = true
	cfg.DisableUTP = true
	cfg.NoDefaultPortForwarding = true
	cfg.LocalServiceDiscovery = nil
	cfg.SetListenAddr("127.0.0.1:0")
	return cfg
}

func startSeeder(t *testing.T, fx *fixture) *seeder {
	t.Helper()
	mi, err := metainfo.Load(bytes.NewReader(fx.Metainfo))
	if err != nil {
		t.Fatal(err)
	}
	cfg := loopbackClientConfig()
	cfg.Seed = true
	cfg.DefaultStorage = storage.NewFileWithCompletion(filepath.Dir(fx.Root), storage.NewMapPieceCompletion())
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := cl.AddTorrent(mi)
	if err != nil {
		cl.Close()
		t.Fatal(err)
	}
	<-tr.GotInfo()
	if err := tr.VerifyData(); err != nil || tr.BytesCompleted() != tr.Length() {
		cl.Close()
		t.Fatalf("seeder verified %d of %d bytes: %v", tr.BytesCompleted(), tr.Length(), err)
	}
	s := &seeder{cl: cl}
	for _, a := range cl.ListenAddrs() {
		if ta, ok := a.(*net.TCPAddr); ok && ta.IP.IsLoopback() {
			s.addr = ta.String()
		}
	}
	if s.addr == "" {
		cl.Close()
		t.Fatal("seeder has no loopback address")
	}
	t.Cleanup(func() { _ = errors.Join(cl.Close()...) })
	return s
}

func deadLoopbackAddr(t *testing.T) string {
	t.Helper()
	l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

// openSource opens a publicationstream Source over the fixture in a private
// cache directory.
func openSource(t *testing.T, fx *fixture, addr string, mutate func(*publicationstream.Config)) *publicationstream.Source {
	t.Helper()
	cfg := publicationstream.Config{Metainfo: fx.Metainfo, CacheDir: filepath.Join(filepath.Dir(fx.Root), "cache"), Capacity: cacheCap, Peers: []string{addr}, StallTimeout: stallIn}
	if mutate != nil {
		mutate(&cfg)
	}
	s, err := publicationstream.New(context.Background(), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// ---- envelope policy ----

// TestAdmitIntersectsBothEnvelopePolicies: a document reaches the adapter
// only if BOTH policies accept it. Each refusal is attributed to the policy
// that refused it, and nothing is created by a refusal.
func TestAdmitIntersectsBothEnvelopePolicies(t *testing.T) {
	fx := buildFixture(t, 1)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatalf("valid document refused: %v", err)
	}
	if a.InfoHash() != fx.InfoHash || a.File().Length() != specs[target].Length || a.File().PieceLength() != pieceLen {
		t.Fatalf("admitted geometry: %+v", a)
	}
	first, last := a.File().PieceRange()
	if first != 1 || last != 2 {
		t.Fatalf("target piece range [%d,%d], want [1,2]: both boundary pieces shared", first, last)
	}
	if a.Footprint() != a.File().ReaderFootprint() || a.Footprint() != 2*pieceLen+4*metainfo.HashSize {
		t.Fatalf("footprint %d, want 2 pieces + 4 hashes = %d", a.Footprint(), 2*pieceLen+4*metainfo.HashSize)
	}
	cases := []struct {
		name    string
		doc     []byte
		hash    metainfo.Hash
		index   int
		size    int64
		want    error // ErrStreamPolicy or ErrPiecesPolicy: which policy refused
		mention string
	}{
		{"integer announce: stream refuses what pieces binds", append([]byte("d8:announcei0e"), fx.Metainfo[1:]...), fx.InfoHash, target, specs[target].Length, ErrStreamPolicy, "metainfo"},
		{"magnet: stream refuses first", []byte("d8:announce39:http://tracker.example.invalid/announcee"), fx.InfoHash, target, specs[target].Length, ErrStreamPolicy, "info bytes"},
		{"approved hash differs from the document", fx.Metainfo, metainfo.Hash{}, target, specs[target].Length, ErrPiecesPolicy, "approved"},
		{"size disagrees with the torrent", fx.Metainfo, fx.InfoHash, target, specs[target].Length + 1, ErrPiecesPolicy, "intent says"},
		{"index out of range", fx.Metainfo, fx.InfoHash, len(specs), specs[0].Length, ErrPiecesPolicy, "out of range"},
	}
	for _, tc := range cases {
		_, err := Admit(tc.doc, tc.hash, tc.index, tc.size)
		if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.mention) {
			t.Fatalf("%s: err=%v want %v mentioning %q", tc.name, err, tc.want, tc.mention)
		}
	}
	// The other direction: a v1 `attr` extension is a document the library
	// LOADS (the stream policy admits it) and the raw walk refuses (the
	// pieces policy): the intersection refuses it, attributed to pieces.
	attr := withAttr(t, fx)
	if _, _, err := publicationstream.AdmitMetainfo(attr); err != nil {
		t.Fatalf("fixture: the library must LOAD the attr document: %v", err)
	}
	if _, err := publicationpieces.BindV1File(attr, metainfo.HashBytes(infoBytes(t, attr)), 0, specs[0].Length); err == nil {
		t.Fatal("fixture: the raw walk must refuse the attr document")
	}
	if _, err := Admit(attr, metainfo.HashBytes(infoBytes(t, attr)), 0, specs[0].Length); !errors.Is(err, ErrPiecesPolicy) {
		t.Fatalf("attr extension: err=%v want ErrPiecesPolicy", err)
	}
}

// withAttr adds the v1 `attr` extension to every file of the fixture's info
// dict, keeping it a document the library loads.
func withAttr(t *testing.T, fx *fixture) []byte {
	t.Helper()
	mi, err := metainfo.Load(bytes.NewReader(fx.Metainfo))
	if err != nil {
		t.Fatal(err)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		t.Fatal(err)
	}
	var files strings.Builder
	for _, f := range info.Files {
		p := "l"
		for _, e := range f.Path {
			p += fmt.Sprintf("%d:%s", len(e), e)
		}
		p += "e"
		// Keys in dictionary order, as the library's decoder requires.
		files.WriteString("d4:attrl1:xe6:lengthi" + fmt.Sprintf("%d", f.Length) + "e4:path" + p + "e")
	}
	doc := "d4:infod5:filesl" + files.String() + "e4:name" + fmt.Sprintf("%d:%s", len(info.Name), info.Name) +
		"12:piece lengthi" + fmt.Sprintf("%d", info.PieceLength) + "e6:pieces" + fmt.Sprintf("%d:", len(info.Pieces)) + string(info.Pieces) + "ee"
	return []byte(doc)
}

func infoBytes(t *testing.T, doc []byte) []byte {
	t.Helper()
	var only struct {
		InfoBytes bencode.Bytes `bencode:"info"`
	}
	if err := bencode.Unmarshal(doc, &only); err != nil {
		t.Fatal(err)
	}
	return only.InfoBytes
}

// TestAdmitIsPure: Admit touches no cache, no peer and no Source.
func TestAdmitIsPure(t *testing.T) {
	fx := buildFixture(t, 2)
	if _, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Dir(fx.Root))
	for _, e := range entries {
		if strings.Contains(e.Name(), "cache") {
			t.Fatalf("Admit created %s", e.Name())
		}
	}
}

// TestBindRefusesASourceOverAnotherDocument: the adapter binds a Source only
// when its admitted document IS the admitted bytes: same infohash, same
// document, same file geometry.
func TestBindRefusesASourceOverAnotherDocument(t *testing.T) {
	fx := buildFixture(t, 3)
	other := buildFixture(t, 4)
	seed := startSeeder(t, fx)
	s := openSource(t, fx, seed.addr, nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Bind(s); err != nil {
		t.Fatalf("the admitted document must bind its own Source: %v", err)
	}
	wrong, err := Admit(other.Metainfo, other.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	if err := wrong.Bind(s); !errors.Is(err, ErrBinding) || !strings.Contains(err.Error(), "infohash") {
		t.Fatalf("other torrent: err=%v want ErrBinding mentioning the infohash", err)
	}
	// Same info dict, different envelope (a `comment` the library accepts):
	// the infohash alone would admit it; the bytes must not.
	sameInfo := append([]byte("d7:comment3:abc"), fx.Metainfo[1:]...)
	same, err := Admit(sameInfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatalf("same info under another envelope must be admitted: %v", err)
	}
	if err := same.Bind(s); !errors.Is(err, ErrBinding) || !strings.Contains(err.Error(), "another document") {
		t.Fatalf("other envelope: err=%v want ErrBinding mentioning another document", err)
	}
	if err := a.Bind(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil source: err=%v want ErrInvalid", err)
	}
	closed := openSource(t, fx, deadLoopbackAddr(t), nil)
	closed.Close()
	if err := a.Bind(closed); !errors.Is(err, publicationstream.ErrClosed) {
		t.Fatalf("closed source: err=%v want ErrClosed", err)
	}
}

// ---- the proven pass over loopback ----

// installWrapper sets the package's opt-in PieceSource wrapper for one test
// and removes it afterwards. Nil in production: no call is recorded unless a
// test asks for it.
func installWrapper(t *testing.T, wrap func(publicationpieces.PieceSource) publicationpieces.PieceSource) {
	t.Helper()
	wrapPieceSource = wrap
	t.Cleanup(func() { wrapPieceSource = nil })
}

// src exposes the Source a reader holds (tests only, same package).
func (r *Reader) src() *publicationstream.Source { return r.source }

// recordingSource is the PieceSource the reader reads through, recording
// every call's index and buffer length: the evidence that whole pieces, the
// boundary pieces included, were requested and served whole.
type recordingSource struct {
	inner publicationpieces.PieceSource
	mu    sync.Mutex
	calls []int
	lens  []int
}

func (r *recordingSource) ReadPiece(ctx context.Context, index int, buf []byte) error {
	r.mu.Lock()
	r.calls, r.lens = append(r.calls, index), append(r.lens, len(buf))
	r.mu.Unlock()
	return r.inner.ReadPiece(ctx, index, buf)
}

// TestReaderProvesWholePiecesAcrossFileBoundariesLoopback is the end-to-end
// slice: the adapter's PieceSource passes the publicationpieces contract
// checker (under -race in this run), then a pass over the MIDDLE file — whose
// both boundary pieces carry a neighbour's bytes — delivers exactly the
// file's bytes: the observed StreamDigest equals the independent SHA-256
// computed by the fixture, and nothing else was delivered.
func TestReaderProvesWholePiecesAcrossFileBoundariesLoopback(t *testing.T) {
	fx := buildFixture(t, 5)
	seed := startSeeder(t, fx)
	s := openSource(t, fx, seed.addr, nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	budget := NewMemoryBudget(0) // unlimited
	// The opt-in wrapper (nil in production) records every piece the pass
	// and the contract check request. It must be installed BEFORE the reader
	// is opened: OpenReader captures it at construction.
	src := &recordingSource{}
	installWrapper(t, func(inner publicationpieces.PieceSource) publicationpieces.PieceSource {
		src.inner = inner
		return src
	})
	r, err := a.OpenReader(context.Background(), s, budget)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// 1. The contract: whole, correct, stable, no late write — the check the
	//    adapter owes publicationpieces, over the real torrent reader.
	cctx, cancel := context.WithTimeout(context.Background(), admitWait)
	defer cancel()
	if err := publicationpieces.VerifyPieceSourceContract(cctx, src, a.File()); err != nil {
		t.Fatalf("contract: %v", err)
	}
	// The checker calls every piece of the range twice, each into a buffer
	// of exactly the piece's effective length: whole pieces, none of the
	// neighbours' pieces outside the range.
	if len(src.calls) != 4 {
		t.Fatalf("the contract check made %d calls, want 2 pieces × 2 calls", len(src.calls))
	}
	for i, n := range src.lens {
		if n != int(pieceLen) || src.calls[i] != 1+i/2 {
			t.Fatalf("call %d: piece %d in a %d-byte buffer, want piece %d in a whole %d-byte piece", i, src.calls[i], n, 1+i/2, pieceLen)
		}
	}
	// 2. The pass: a fresh reader over the same slot-bound PieceSource.
	data, err := io.ReadAll(r)
	src.mu.Lock()
	gotCalls := append([]int(nil), src.calls[4:]...)
	src.mu.Unlock()
	if len(gotCalls) != 2 || gotCalls[0] != 1 || gotCalls[1] != 2 {
		t.Fatalf("the pass requested pieces %v, want exactly the file's range [1,2] in order", gotCalls)
	}
	if err != nil {
		t.Fatalf("read all: %v", err)
	}
	if !bytes.Equal(data, fx.Stream[fx.Offset[target]:fx.Offset[target]+fx.Lengths[target]]) {
		t.Fatalf("delivered %d bytes that differ from the file", len(data))
	}
	d, ok := r.Observed()
	if !ok || d.String() != fx.SHA256[target] {
		t.Fatalf("observed digest %q ok=%v, want the independent fixture digest %q", d, ok, fx.SHA256[target])
	}
	// 3. The slot is held until Close: no body, no second reader meanwhile.
	f, err := s.File(context.Background(), 0, specs[0].Length)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := f.Open(); !errors.Is(err, publicationstream.ErrBusy) {
		_ = b.Close()
		t.Fatalf("body while the reader holds the slot: err=%v", err)
	}
	if _, err := a.OpenReader(context.Background(), s, budget); !errors.Is(err, publicationstream.ErrBusy) {
		t.Fatalf("second reader: err=%v want ErrBusy", err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := f.Open()
	if err != nil {
		t.Fatalf("body after Close: %v", err)
	}
	b.Close()
	if budget.InUse() != 0 {
		t.Fatalf("budget still holds %d bytes after Close", budget.InUse())
	}
}

// TestReaderFailsClosedOnStall: no peer within the stall timeout ends the
// pass with ErrStalled through ErrPieceUnavailable, no digest, and the
// Source stays usable once the reader is closed.
func TestReaderFailsClosedOnStall(t *testing.T) {
	fx := buildFixture(t, 6)
	s := openSource(t, fx, deadLoopbackAddr(t), nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	budget := NewMemoryBudget(2*pieceLen + 4*metainfo.HashSize)
	r, err := a.OpenReader(context.Background(), s, budget)
	if err != nil {
		t.Fatal(err)
	}
	if budget.InUse() != a.Footprint() {
		t.Fatalf("budget holds %d, want the footprint %d", budget.InUse(), a.Footprint())
	}
	started := time.Now()
	_, err = io.ReadAll(r)
	if !errors.Is(err, publicationstream.ErrStalled) || !errors.Is(err, publicationpieces.ErrPieceUnavailable) || !errors.Is(err, publicationstream.ErrPieceUnavailable) {
		t.Fatalf("err=%v want ErrStalled under ErrPieceUnavailable", err)
	}
	if d := time.Since(started); d < stallIn-100*time.Millisecond || d > 10*time.Second {
		t.Fatalf("stall decided after %s, want about %s", d, stallIn)
	}
	if d, ok := r.Observed(); ok {
		t.Fatalf("a stalled pass observed digest %q", d)
	}
	// Terminal: every later read returns the same error.
	if _, err := r.Read(make([]byte, 1)); !errors.Is(err, publicationstream.ErrStalled) {
		t.Fatalf("read after the stall: %v", err)
	}
	r.Close()
	if budget.InUse() != 0 {
		t.Fatalf("budget holds %d after Close", budget.InUse())
	}
	f, err := s.File(context.Background(), 0, specs[0].Length)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := f.Open(); err != nil {
		t.Fatalf("slot not released: %v", err)
	} else {
		b.Close()
	}
}

// TestReaderAttemptCancelAndSourceCloseEndThePass: cancelling the attempt
// ends the pass with the context's error, closing the Source with ErrClosed;
// neither leaves a digest, the Source survives a cancelled attempt, and the
// budget is released by Close in both cases.
func TestReaderAttemptCancelAndSourceCloseEndThePass(t *testing.T) {
	fx := buildFixture(t, 7)
	for _, tc := range []struct {
		name string
		want error
		end  func(cancel context.CancelFunc, s *publicationstream.Source)
	}{
		{"attempt cancelled", context.Canceled, func(cancel context.CancelFunc, _ *publicationstream.Source) { cancel() }},
		{"source closed", publicationstream.ErrClosed, func(_ context.CancelFunc, s *publicationstream.Source) { _ = s.Close() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openSource(t, fx, deadLoopbackAddr(t), func(c *publicationstream.Config) {
				c.CacheDir = filepath.Join(filepath.Dir(fx.Root), "cache-"+strings.ReplaceAll(tc.name, " ", "-"))
			})
			a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
			if err != nil {
				t.Fatal(err)
			}
			budget := NewMemoryBudget(0)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r, err := a.OpenReader(ctx, s, budget)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { _, err := io.ReadAll(r); done <- err }()
			select {
			case err := <-done:
				t.Fatalf("read returned before the end: %v", err)
			case <-time.After(150 * time.Millisecond):
			}
			tc.end(cancel, s)
			select {
			case err := <-done:
				// A cancelled attempt surfaces as the context's error from the
				// proving pass; a closed Source as ErrClosed through
				// ErrPieceUnavailable. Neither is a stall.
				if !errors.Is(err, tc.want) || errors.Is(err, publicationstream.ErrStalled) {
					t.Fatalf("err=%v want %v and never a stall", err, tc.want)
				}
				// A closed Source is reported by the READER as ErrClosed,
				// whatever the pass saw underneath (its context was cancelled
				// by the same event).
				if tc.want == publicationstream.ErrClosed && !errors.Is(err, publicationstream.ErrClosed) {
					t.Fatalf("err=%v want ErrClosed", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the end did not stop the blocked read")
			}
			if _, ok := r.Observed(); ok {
				t.Fatal("an ended pass observed a digest")
			}
			r.Close()
			if budget.InUse() != 0 {
				t.Fatalf("budget holds %d after Close", budget.InUse())
			}
			if tc.want == context.Canceled {
				if _, err := a.OpenReader(context.Background(), s, budget); err != nil {
					t.Fatalf("a cancelled attempt must not close the Source: %v", err)
				}
			}
		})
	}
}

// TestMemoryBudgetFailsClosed: the budget is an admission bound on the piece
// memory of the readers it admits. A reader whose footprint does not fit is
// refused BEFORE it takes the Source's slot or allocates anything; the
// reservation is held for the reader's life and returned exactly once.
func TestMemoryBudgetFailsClosed(t *testing.T) {
	fx := buildFixture(t, 8)
	s := openSource(t, fx, deadLoopbackAddr(t), nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	footprint := a.Footprint()
	budget := NewMemoryBudget(footprint - 1)
	r, err := a.OpenReader(context.Background(), s, budget)
	if r != nil || !errors.Is(err, ErrBudget) {
		t.Fatalf("err=%v want ErrBudget for a footprint of %d over a limit of %d", err, footprint, footprint-1)
	}
	if budget.InUse() != 0 {
		t.Fatalf("a refused reader charged %d", budget.InUse())
	}
	// The slot was not taken by the refusal.
	pr, err := s.OpenPieceReader(context.Background())
	if err != nil {
		t.Fatalf("a refused reader took the slot: %v", err)
	}
	if err := pr.Close(); err != nil {
		t.Fatal(err)
	}
	// A negative limit refuses everything; a zero limit is unlimited.
	if _, err := NewMemoryBudget(-1).reserve(1); !errors.Is(err, ErrBudget) {
		t.Fatalf("negative limit: err=%v", err)
	}
	budget = NewMemoryBudget(footprint)
	r, err = a.OpenReader(context.Background(), s, budget)
	if err != nil {
		t.Fatal(err)
	}
	if budget.InUse() != footprint {
		t.Fatalf("budget holds %d, want %d", budget.InUse(), footprint)
	}
	// A second reader cannot be admitted: the slot first (ErrBusy), and even
	// with a fresh budget of the same size there is no double charge here.
	r.Close()
	r.Close()
	if budget.InUse() != 0 {
		t.Fatalf("budget holds %d after two Closes, want 0 (returned exactly once)", budget.InUse())
	}
	// Two readers on two Sources under ONE budget: the second fits only if
	// the limit allows two footprints.
	s2 := openSource(t, fx, deadLoopbackAddr(t), func(c *publicationstream.Config) { c.CacheDir = filepath.Join(filepath.Dir(fx.Root), "cache-2") })
	budget = NewMemoryBudget(2*footprint - 1)
	r1, err := a.OpenReader(context.Background(), s, budget)
	if err != nil {
		t.Fatal(err)
	}
	defer r1.Close()
	if r2, err := a.OpenReader(context.Background(), s2, budget); r2 != nil || !errors.Is(err, ErrBudget) {
		t.Fatalf("second reader under a budget short by one byte: err=%v want ErrBudget", err)
	}
	budget.SetLimit(2 * footprint)
	r2, err := a.OpenReader(context.Background(), s2, budget)
	if err != nil {
		t.Fatalf("second reader with room: %v", err)
	}
	if budget.InUse() != 2*footprint {
		t.Fatalf("budget holds %d, want %d", budget.InUse(), 2*footprint)
	}
	r2.Close()
	// Lowering the limit below what is in use admits nothing more and
	// revokes nothing: the held reservation is returned by Close.
	budget.SetLimit(footprint)
	if r3, err := a.OpenReader(context.Background(), s2, budget); r3 != nil || !errors.Is(err, ErrBudget) {
		t.Fatalf("reader over a lowered limit: err=%v want ErrBudget", err)
	}
}

// TestOpenReaderRefusesInvalidArguments: no admitted document, no Source, no
// context, a closed reader — each refused without touching the budget.
func TestOpenReaderRefusesInvalidArguments(t *testing.T) {
	fx := buildFixture(t, 9)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	budget := NewMemoryBudget(0)
	if _, err := a.OpenReader(nil, nil, budget); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil ctx/source: err=%v", err)
	}
	if _, err := a.OpenReader(context.Background(), nil, budget); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil source: err=%v", err)
	}
	if _, err := a.OpenReader(context.Background(), nil, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil budget: err=%v", err)
	}
	if _, err := (*Admitted)(nil).OpenReader(context.Background(), nil, budget); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil admitted: err=%v", err)
	}
	if budget.InUse() != 0 {
		t.Fatal("a refusal charged the budget")
	}
}

// ---- review round 2 ----

// TestAdmittedFileIsADefensiveCopy: File() hands out a COPY. Replacing the
// copy's whole value with another valid binding of the same torrent (another
// file, same infohash) changes neither the admitted target nor what a
// reader over the Admitted delivers.
func TestAdmittedFileIsADefensiveCopy(t *testing.T) {
	fx := buildFixture(t, 21)
	seed := startSeeder(t, fx)
	s := openSource(t, fx, seed.addr, nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	other, err := publicationpieces.BindV1File(fx.Metainfo, fx.InfoHash, 0, specs[0].Length)
	if err != nil {
		t.Fatal(err)
	}
	got := a.File()
	if got == a.File() {
		t.Fatal("File() returned the same pointer twice: not a copy")
	}
	*got = *other // the caller scribbles over its copy with another file of the torrent
	if a.File().FileIndex() != target || a.Footprint() != 2*pieceLen+4*metainfo.HashSize {
		t.Fatalf("the admitted target changed: index %d", a.File().FileIndex())
	}
	r, err := a.OpenReader(context.Background(), s, NewMemoryBudget(0))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, fx.Stream[fx.Offset[target]:fx.Offset[target]+fx.Lengths[target]]) {
		t.Fatal("the pass delivered the file the caller wrote over its copy, not the admitted one")
	}
}

// TestReaderCloseBetweenReadsOfTheSamePieceDropsTheRestAndTheDigest: Close
// ends the PASS, not only the piece reader. The rest of a piece already
// verified and partly delivered is never delivered after Close; a pass one
// byte short of completion never observes a digest after Close; the
// reservation is returned only after the pass dropped its buffers; the
// slot is released.
func TestReaderCloseBetweenReadsOfTheSamePieceDropsTheRestAndTheDigest(t *testing.T) {
	fx := buildFixture(t, 22)
	seed := startSeeder(t, fx)
	s := openSource(t, fx, seed.addr, nil)
	a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
	if err != nil {
		t.Fatal(err)
	}
	budget := NewMemoryBudget(0)
	r, err := a.OpenReader(context.Background(), s, budget)
	if err != nil {
		t.Fatal(err)
	}
	// One byte: the whole first piece was loaded; the rest of it is buffered
	// in the pass and MUST NOT survive Close.
	if n, err := r.Read(make([]byte, 1)); n != 1 || err != nil {
		t.Fatalf("first read: n=%d err=%v", n, err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := r.Read(make([]byte, 16)); n != 0 || !errors.Is(err, publicationstream.ErrClosed) {
		t.Fatalf("read after Close: n=%d err=%v want 0 and ErrClosed", n, err)
	}
	if d, ok := r.Observed(); ok {
		t.Fatalf("digest %q observed after Close", d)
	}
	if budget.InUse() != 0 {
		t.Fatal("reservation held after Close")
	}
	f, err := s.File(context.Background(), 0, specs[0].Length)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := f.Open(); err != nil {
		t.Fatalf("slot not released: %v", err)
	} else {
		b.Close()
	}
	// One byte short of the file: Close, then no digest — even though every
	// remaining byte was already proven and buffered.
	r2, err := a.OpenReader(context.Background(), s, budget)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(r2, make([]byte, specs[target].Length-1)); err != nil {
		t.Fatal(err)
	}
	if err := r2.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := r2.Read(make([]byte, 1)); n != 0 || !errors.Is(err, publicationstream.ErrClosed) {
		t.Fatalf("last byte after Close: n=%d err=%v", n, err)
	}
	if d, ok := r2.Observed(); ok {
		t.Fatalf("digest %q observed after Close one byte short of completion", d)
	}
}

// TestReaderCloseDuringReadEndsTheReadAndWaitsForIt: a Read blocked in a
// piece read is ended by Close (ErrClosed) and Close returns only after that
// Read has returned; the Source stays open and the slot is released. The
// same holds for Source.Close ending the pass.
func TestReaderCloseDuringReadEndsTheReadAndWaitsForIt(t *testing.T) {
	fx := buildFixture(t, 23)
	for _, tc := range []struct {
		name string
		want error
		end  func(r *Reader)
	}{
		{"Reader.Close", publicationstream.ErrClosed, func(r *Reader) { r.Close() }},
		{"Source.Close", publicationstream.ErrClosed, func(r *Reader) { r.src().Close() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openSource(t, fx, deadLoopbackAddr(t), func(c *publicationstream.Config) {
				c.CacheDir = filepath.Join(filepath.Dir(fx.Root), "cache-"+strings.ReplaceAll(tc.name, " ", "-"))
			})
			a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
			if err != nil {
				t.Fatal(err)
			}
			budget := NewMemoryBudget(0)
			r, err := a.OpenReader(context.Background(), s, budget)
			if err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			wg.Add(1)
			done := make(chan error, 1)
			go func() {
				defer wg.Done()
				_, err := io.ReadAll(r)
				done <- err
			}()
			select {
			case err := <-done:
				t.Fatalf("read returned before the end: %v", err)
			case <-time.After(150 * time.Millisecond):
			}
			closed := make(chan struct{})
			go func() { tc.end(r); close(closed) }()
			select {
			case <-closed:
				wg.Wait()
			case <-time.After(5 * time.Second):
				t.Fatal("Close did not return")
			}
			err = <-done
			if !errors.Is(err, tc.want) || errors.Is(err, publicationstream.ErrStalled) {
				t.Fatalf("err=%v want %v and never a stall", err, tc.want)
			}
			// The reader reports its own close, and a Source closed under it,
			// as ErrClosed directly — the pass's own wrapping is not its cause.
			if !errors.Is(err, publicationstream.ErrClosed) {
				t.Fatalf("err=%v want ErrClosed", err)
			}
			r.Close()
			if budget.InUse() != 0 {
				t.Fatal("reservation held after Close")
			}
			if _, ok := r.Observed(); ok {
				t.Fatal("digest observed after an ended pass")
			}
		})
	}
}

// TestAdmitAppliesRawBoundsBeforeTheStreamDecode: a document outside the
// raw structural budgets is refused by the pieces bounds FIRST — attributed
// to ErrPiecesPolicy, naming the budget — even though the stream policy
// would also refuse it: the typed decode of the whole document never runs
// on a document the bounds refuse.
func TestAdmitAppliesRawBoundsBeforeTheStreamDecode(t *testing.T) {
	fx := buildFixture(t, 24)
	// A shallow list of empty dicts under `comment`: over the node budget,
	// within the byte and depth limits. The library refuses it too (a list
	// where a string belongs), so only the attribution tells the order.
	wide := append([]byte("d7:commentl"), bytes.Repeat([]byte("de"), publicationpieces.MaxBencodeNodes)...)
	wide = append(wide, 'e')
	wide = append(wide, fx.Metainfo[1:]...)
	if _, _, err := publicationstream.AdmitMetainfo(wide); !errors.Is(err, publicationstream.ErrAdmission) {
		t.Fatalf("fixture: the library must refuse the wide document: %v", err)
	}
	_, err := Admit(wide, fx.InfoHash, target, specs[target].Length)
	if !errors.Is(err, ErrPiecesPolicy) || errors.Is(err, ErrStreamPolicy) || !strings.Contains(err.Error(), "node budget") {
		t.Fatalf("wide: err=%v want ErrPiecesPolicy naming the node budget", err)
	}
	// Oversized by bytes.
	oversized := make([]byte, publicationpieces.MaxMetainfoBytes+1)
	copy(oversized, fx.Metainfo)
	if _, err := Admit(oversized, fx.InfoHash, target, specs[target].Length); !errors.Is(err, ErrPiecesPolicy) || !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("oversized: err=%v want ErrPiecesPolicy naming bytes", err)
	}
	// A document within the bounds but outside the library's types keeps
	// its stream attribution: the bounds did not preempt it.
	if _, err := Admit(append([]byte("d8:announcei0e"), fx.Metainfo[1:]...), fx.InfoHash, target, specs[target].Length); !errors.Is(err, ErrStreamPolicy) {
		t.Fatalf("integer announce: err=%v want ErrStreamPolicy", err)
	}
}

// TestNoRuntimeInstrumentation: the adapter keeps no per-call history; the
// opt-in test seams (the PieceSource wrapper and the afterPassRead hook) are
// the only places a test can observe a call, and both are nil unless a test
// installs them.
func TestNoRuntimeInstrumentation(t *testing.T) {
	if wrapPieceSource != nil {
		t.Fatal("wrapPieceSource must be nil outside a test that installed it")
	}
	if afterPassRead != nil {
		t.Fatal("afterPassRead must be nil outside a test that installed it")
	}
}

// ---- review round 3 ----

// TestReaderSourceCloseInvalidatesSynchronously: Source.Close ends the pass
// on its own, without waiting for the asynchronous context callback. Right
// after Source.Close, a Read delivers no bytes — not the rest of a piece
// already verified and buffered — and Observed yields no digest, whether
// the pass was one byte short of completion or had completed. The budget is
// returned only by Reader.Close.
func TestReaderSourceCloseInvalidatesSynchronously(t *testing.T) {
	for _, tc := range []struct {
		name string
		read int64 // bytes to deliver before the Source closes
	}{
		{"one byte short of completion", specs[target].Length - 1},
		{"after the last byte of a buffered piece", 1},
		{"completed", specs[target].Length},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := buildFixture(t, 31)
			seed := startSeeder(t, fx)
			s := openSource(t, fx, seed.addr, func(c *publicationstream.Config) {
				c.CacheDir = filepath.Join(filepath.Dir(fx.Root), "cache-"+strings.ReplaceAll(tc.name, " ", "-"))
			})
			a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
			if err != nil {
				t.Fatal(err)
			}
			budget := NewMemoryBudget(0)
			r, err := a.OpenReader(context.Background(), s, budget)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if _, err := io.ReadFull(r, make([]byte, tc.read)); err != nil {
				t.Fatal(err)
			}
			if tc.read == specs[target].Length {
				if _, ok := r.Observed(); !ok {
					t.Fatal("fixture: the pass must have completed before the Source closes")
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			// No sleep, no wait for any callback: the state is consulted.
			if n, err := r.Read(make([]byte, 16)); n != 0 || !errors.Is(err, publicationstream.ErrClosed) {
				t.Fatalf("read right after Source.Close: n=%d err=%v want 0 and ErrClosed", n, err)
			}
			if d, ok := r.Observed(); ok {
				t.Fatalf("digest %q observed right after Source.Close", d)
			}
			if budget.InUse() == 0 {
				t.Fatal("the reservation must be held until Reader.Close")
			}
			r.Close()
			if budget.InUse() != 0 {
				t.Fatal("reservation held after Reader.Close")
			}
		})
	}
}

// TestReaderObserversRaceWithClose: Observed, Err and Offset run under the
// same lock as the pass's cleanup, so they may be called concurrently with
// Close — with and without a Read blocked — without a race, and Close
// neither deadlocks nor holds the lock while the read is blocked. The
// overlap is CONFIRMED, not assumed from a sleep: a channel reports that the
// Read entered ReadPiece (the pass's piece read, blocked on a dead peer)
// before the observers start, and one receipt per observer confirms each ran
// a full round before Close is called. Every wait is bounded, the stop
// signal goes out on every exit path, and no goroutine exists only to wait:
// observers report their own exit on a channel; a Close that deadlocked
// holding r.mu would leave them stuck in it — that is reported by the
// bounded wait, never waited out.
func TestReaderObserversRaceWithClose(t *testing.T) {
	const observers = 8
	for _, tc := range []struct {
		name    string
		blocked bool // a Read blocked in a piece read (dead peer) while observers run
	}{
		{"no read in progress", false},
		{"a read blocked in a piece read", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := buildFixture(t, 32)
			addr := deadLoopbackAddr(t)
			if !tc.blocked {
				addr = startSeeder(t, fx).addr
			}
			s := openSource(t, fx, addr, func(c *publicationstream.Config) {
				c.CacheDir = filepath.Join(filepath.Dir(fx.Root), "cache-"+strings.ReplaceAll(tc.name, " ", "-"))
				c.StallTimeout = 30 * time.Second
			})
			a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
			if err != nil {
				t.Fatal(err)
			}
			// Confirmation one: the pass called ReadPiece (and is blocked
			// in it, the peer being dead) before anything else runs.
			inPiece := make(chan struct{})
			installWrapper(t, func(inner publicationpieces.PieceSource) publicationpieces.PieceSource {
				return &announcingSource{inner: inner, entered: inPiece}
			})
			budget := NewMemoryBudget(0)
			r, err := a.OpenReader(context.Background(), s, budget)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { closeInCleanup(t, r) })
			readDone := make(chan struct{})
			if tc.blocked {
				go func() {
					defer close(readDone)
					_, _ = io.ReadAll(r)
				}()
				select {
				case <-inPiece:
				case <-time.After(5 * time.Second):
					t.Fatal("the read never entered ReadPiece")
				}
			}
			// Confirmation two: every observer completes a round of the
			// three calls (one receipt each) before Close is called.
			ran := make(chan struct{}, observers)
			exited := make(chan struct{}, observers)
			stop := make(chan struct{})
			var stopOnce sync.Once
			stopObservers := func() { stopOnce.Do(func() { close(stop) }) }
			defer stopObservers()
			round := func() {
				_, _ = r.Observed()
				_ = r.Err()
				_ = r.Offset()
			}
			for i := 0; i < observers; i++ {
				go func() {
					defer func() { exited <- struct{}{} }()
					round()
					ran <- struct{}{}
					for {
						select {
						case <-stop:
							return
						default:
						}
						round()
					}
				}()
			}
			for i := 0; i < observers; i++ {
				select {
				case <-ran:
				case <-time.After(5 * time.Second):
					t.Fatalf("only %d of %d observers ran before Close", i, observers)
				}
			}
			// Close must return although a Read may be blocked and observers
			// are spinning: it never holds the lock across the wait.
			closed := make(chan struct{})
			go func() {
				_ = r.Close()
				close(closed)
			}()
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Fatal("Close deadlocked")
			}
			stopObservers()
			for i := 0; i < observers; i++ {
				select {
				case <-exited:
				case <-time.After(5 * time.Second):
					t.Fatalf("%d of %d observers did not stop: stuck on the reader's lock", observers-i, observers)
				}
			}
			if tc.blocked {
				select {
				case <-readDone:
				case <-time.After(5 * time.Second):
					t.Fatal("the read did not return after Close")
				}
			}
			if d, ok := r.Observed(); ok {
				t.Fatalf("digest %q observed after Close", d)
			}
			if budget.InUse() != 0 {
				t.Fatal("reservation held after Close")
			}
		})
	}
}

// announcingSource is a PieceSource that closes entered on its first
// ReadPiece call, before reading through: the confirmation that the pass
// is inside a piece read.
type announcingSource struct {
	inner   publicationpieces.PieceSource
	entered chan struct{}
	once    sync.Once
}

func (a *announcingSource) ReadPiece(ctx context.Context, index int, buf []byte) error {
	a.once.Do(func() { close(a.entered) })
	return a.inner.ReadPiece(ctx, index, buf)
}

// ---- review round 4 ----

// seamGate holds a Read at the afterPassRead seam — after the pass
// returned its bytes, before the final closed check takes the lock — on its
// `hold`-th call (1-based): it closes arrived and blocks until release is
// closed or ctx ends. The release is registered as a cleanup at creation and
// idempotent, so a Fatal before the test opens it never leaves the read in
// the seam; the context is the pass's, which a committed closure cancels.
type seamGate struct {
	hold    int32
	calls   atomic.Int32
	arrived chan struct{}
	release chan struct{}
	once    sync.Once
}

func newSeamGate(t *testing.T, hold int32) *seamGate {
	t.Helper()
	g := &seamGate{hold: hold, arrived: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(g.open)
	return g
}

// open releases the held call; safe more than once.
func (g *seamGate) open() { g.once.Do(func() { close(g.release) }) }

func (g *seamGate) hook(ctx context.Context, _ int, _ error) {
	if g.calls.Add(1) != g.hold {
		return
	}
	close(g.arrived)
	select {
	case <-g.release:
	case <-ctx.Done():
	}
}

// closeWithin closes r (idempotent: Close may already have run or be
// running) and waits, with a bound, for Close to finish — on Close's own
// completion channel, no goroutine only to wait. It reports whether Close
// finished: a Close that deadlocked is reported by the caller instead of
// hanging it, and the pass must not be inspected when it did not.
func closeWithin(t *testing.T, r *Reader) bool {
	t.Helper()
	select {
	case <-r.closeDone:
		return true
	default:
		go func() { _ = r.Close() }()
	}
	select {
	case <-r.closeDone:
		return true
	case <-time.After(5 * time.Second):
		return false
	}
}

// closeInCleanup is closeWithin for a cleanup path: the outcome is reported,
// the cleanup never hangs.
func closeInCleanup(t *testing.T, r *Reader) {
	t.Helper()
	if !closeWithin(t, r) {
		t.Error("Close did not return within 5s in cleanup: it is deadlocked")
	}
}

// installSeam sets the package's opt-in afterPassRead seam BEFORE a reader
// is opened — OpenReader captures it into the Reader, which keeps its own
// immutable copy — and resets the package variable afterwards. The reset
// reaches no reader: a Read still finishing in a previous subtest keeps
// calling the hook it was built with, never nil nor the next test's. Nil in
// production.
func installSeam(t *testing.T, hook func(ctx context.Context, n int, err error)) {
	t.Helper()
	afterPassRead = hook
	t.Cleanup(func() { afterPassRead = nil })
}

// TestReaderClosedBetweenTheChecksCountsOnlyDeliveredBytes: the closure is
// committed in the window Read's first check cannot see — the pass has
// already produced the call's bytes — and the final check refuses them. The
// public Offset must then count only what a Read RETURNED: nothing for that
// call, although the pass advanced; and Close, which re-reads the pass, must
// keep that offset instead of copying the pass's.
//
// The barrier is the afterPassRead seam: the second Read is held exactly
// between pass.Read and the final check (arrived confirms it; the first Read
// delivered the file's bytes inside its first piece and passed straight
// through). The closure is then started, and what releases the seam is the
// pass's context: Reader.Close and Source.Close both commit their closed
// state BEFORE cancelling that context, so the final check runs only once
// the closure is committed — no scheduler assumption, no sleep. The pass's
// advance is asserted after Close (the pass is then idle), so a run where
// the pass did NOT advance fails as a fixture error instead of passing
// without having exercised the window.
func TestReaderClosedBetweenTheChecksCountsOnlyDeliveredBytes(t *testing.T) {
	fx := buildFixture(t, 33)
	seed := startSeeder(t, fx)
	for _, tc := range []struct {
		name string
		// end starts the closure and returns the channel closed once it has
		// returned (Reader.Close may still be waiting for the read it is
		// about to release).
		end func(r *Reader, s *publicationstream.Source) <-chan struct{}
	}{
		{"Reader.Close", func(r *Reader, _ *publicationstream.Source) <-chan struct{} {
			go func() { _ = r.Close() }()
			return r.closeDone
		}},
		{"Source.Close", func(_ *Reader, s *publicationstream.Source) <-chan struct{} {
			closed := make(chan struct{})
			go func() {
				_ = s.Close()
				close(closed)
			}()
			return closed
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openSource(t, fx, seed.addr, func(c *publicationstream.Config) {
				c.CacheDir = filepath.Join(filepath.Dir(fx.Root), "cache-"+strings.ReplaceAll(tc.name, " ", "-"))
				c.StallTimeout = 30 * time.Second
			})
			a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
			if err != nil {
				t.Fatal(err)
			}
			// The file's bytes inside its first piece: the first Read
			// delivers exactly those; the second needs the file's last piece.
			inFirst := pieceLen - a.File().Offset()%pieceLen
			gate := newSeamGate(t, 2)
			installSeam(t, gate.hook)
			budget := NewMemoryBudget(0)
			r, err := a.OpenReader(context.Background(), s, budget)
			if err != nil {
				t.Fatal(err)
			}
			// The gate is opened before Close: Close waits for the read the
			// gate may still be holding.
			t.Cleanup(func() {
				gate.open()
				closeInCleanup(t, r)
			})
			type result struct {
				n   int
				err error
			}
			read := make(chan result, 2)
			go func() {
				n, err := r.Read(make([]byte, inFirst))
				read <- result{n, err}
				n, err = r.Read(make([]byte, 64))
				read <- result{n, err}
			}()
			select {
			case got := <-read:
				if got.n != int(inFirst) || got.err != nil {
					t.Fatalf("first read: n=%d err=%v want %d and nil", got.n, got.err, inFirst)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the first read did not return")
			}
			if off := r.Offset(); off != inFirst {
				t.Fatalf("offset %d after the first read, want %d", off, inFirst)
			}
			// The pass produced the second call's 64 bytes; the seam holds
			// the call before the final check.
			select {
			case <-gate.arrived:
			case <-time.After(5 * time.Second):
				t.Fatal("the second read never reached the seam")
			}
			closed := tc.end(r, s)
			select {
			case got := <-read:
				if got.n != 0 || !errors.Is(got.err, publicationstream.ErrClosed) {
					t.Fatalf("read closed between the checks: n=%d err=%v want 0 and ErrClosed", got.n, got.err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the second read did not return after the closure")
			}
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Fatal("Close did not return")
			}
			if off := r.Offset(); off != inFirst {
				t.Fatalf("offset %d before the reader's Close, want the %d bytes delivered: a refused call's advance leaked into the public offset", off, inFirst)
			}
			// The reader's own Close, bounded too (the Source subtest has not
			// closed it yet): the pass is inspected only once it finished.
			if !closeWithin(t, r) {
				t.Fatal("Reader.Close did not return within 5s")
			}
			// Fixture: the pass DID advance past the refused call — the
			// refusal, not a pass that never emitted, is what is tested.
			if got, want := r.pass.Offset(), inFirst+64; got != want {
				t.Fatalf("fixture: the pass advanced to %d, want %d: the window was not exercised", got, want)
			}
			if off := r.Offset(); off != inFirst {
				t.Fatalf("offset %d, want the %d bytes delivered: a refused call's advance leaked into the public offset", off, inFirst)
			}
			if d, ok := r.Observed(); ok {
				t.Fatalf("digest %q observed after the closure", d)
			}
			if budget.InUse() != 0 {
				t.Fatal("reservation held after Close")
			}
		})
	}
}

// seamCounters is a pair of afterPassRead hooks, A and B, each counting
// its calls. The counts are read only between the test's own synchronous
// Read calls, never while a Read is in flight.
type seamCounters struct {
	a, b atomic.Int32
}

// hookA is the hook the reader under test is built with.
func (c *seamCounters) hookA(context.Context, int, error) { c.a.Add(1) }

// hookB is what replaces A in the package variable AFTER that reader was
// opened: it belongs to a reader opened from then on, never to that one.
func (c *seamCounters) hookB(context.Context, int, error) { c.b.Add(1) }

// TestReaderKeepsTheHookItWasBuiltWith: the seam is captured at OpenReader
// and never consulted again by Read. A reader opened under hook A keeps
// calling A — and only A — on every Read after the package variable is
// replaced by hook B or reset to nil, the way a previous subtest's last
// Read meets the next subtest's installation. A Read that re-read the
// package variable would call B (contamination) or nothing (a lost seam:
// the closure window the gate tests hold would no longer exist).
//
// The replacement is proven by a reader opened AFTER it: the slot is held
// until Close, so the open reader is closed and a fresh one is built under
// the current global. That reader must call the replacement, not A —
// otherwise the test fails as a fixture error instead of passing over a
// swap that never took effect.
func TestReaderKeepsTheHookItWasBuiltWith(t *testing.T) {
	fx := buildFixture(t, 17)
	seed := startSeeder(t, fx)
	for _, tc := range []struct {
		name string
		// replace swaps the package variable while the reader under test
		// is open, and reports the hook a reader opened from then on is
		// built with (nil when the variable was reset).
		replace func(c *seamCounters) (installed func(ctx context.Context, n int, err error))
	}{
		{"global replaced by hook B", func(c *seamCounters) func(ctx context.Context, n int, err error) {
			afterPassRead = c.hookB
			return c.hookB
		}},
		{"global reset to nil", func(*seamCounters) func(ctx context.Context, n int, err error) {
			afterPassRead = nil
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openSource(t, fx, seed.addr, func(c *publicationstream.Config) {
				c.CacheDir = filepath.Join(filepath.Dir(fx.Root), "cache-"+strings.ReplaceAll(tc.name, " ", "-"))
			})
			a, err := Admit(fx.Metainfo, fx.InfoHash, target, specs[target].Length)
			if err != nil {
				t.Fatal(err)
			}
			budget := NewMemoryBudget(0)
			c := &seamCounters{}
			installSeam(t, c.hookA) // also resets the package variable afterwards
			r, err := a.OpenReader(context.Background(), s, budget)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { closeInCleanup(t, r) })
			file := fx.Stream[fx.Offset[target] : fx.Offset[target]+fx.Lengths[target]]
			off := 0
			// readFrom advances the cursor to byte `to` of the file through
			// r, one Reader.Read per 64 KiB buffer (a Read never spans what
			// the pass holds of the current piece, so a Read may return
			// fewer bytes than requested), and checks the delivered bytes
			// against the fixture. Every non-empty Read is one pass read, hence
			// exactly `perRead` calls of the hook r was built with and none of
			// `other` — asserted per call, from the counts around each Read,
			// never while a Read is in flight, so a Read that skipped the hook
			// cannot be compensated by one that called it twice.
			readFrom := func(r *Reader, to int, built, other *atomic.Int32, perRead int32) {
				t.Helper()
				for calls := int32(1); off < to; calls++ {
					b0, o0 := built.Load(), other.Load()
					buf := make([]byte, 64<<10)
					n, err := r.Read(buf)
					if err != nil {
						t.Fatalf("read %d at %d: n=%d err=%v", calls, off, n, err)
					}
					if n == 0 {
						t.Fatalf("read %d at %d returned no bytes and no error", calls, off)
					}
					if !bytes.Equal(buf[:n], file[off:off+n]) {
						t.Fatalf("read %d at %d delivered bytes that differ from the file", calls, off)
					}
					off += n
					if got := built.Load() - b0; got != perRead {
						t.Fatalf("read %d at %d called the hook the reader was built with %d times, want %d: Read consulted the global instead of its own copy", calls, off-n, got, perRead)
					}
					if got := other.Load() - o0; got != 0 {
						t.Fatalf("read %d at %d called the hook that replaced it in the global %d times: Read consulted the global", calls, off-n, got)
					}
				}
			}
			// 1. Built under A: every Read calls A once, and B never.
			readFrom(r, 1000, &c.a, &c.b, 1)
			// 2. The global changes under the open reader: the rest of the
			//    file, across the piece boundary, is still A's — one call
			//    per Read — and B's or nobody's never.
			installed := tc.replace(c)
			readFrom(r, len(file), &c.a, &c.b, 1)
			// 3. Fixture: the replacement is what the global holds. The
			//    slot frees only on Close; a reader opened afterwards is
			//    built with the current global and calls it — not A.
			if !closeWithin(t, r) {
				t.Fatal("Reader.Close did not return within 5s")
			}
			r2, err := a.OpenReader(context.Background(), s, budget)
			if err != nil {
				t.Fatalf("OpenReader after Close: %v", err)
			}
			t.Cleanup(func() { closeInCleanup(t, r2) })
			off = 0
			if installed == nil {
				// Reset to nil: built with no hook, the new reader calls
				// neither A (per Read, below) nor B (never installed here).
				var none atomic.Int32
				readFrom(r2, 1000, &none, &c.a, 0)
				if got := c.b.Load(); got != 0 {
					t.Fatalf("hook B called %d times with nil in the global", got)
				}
			} else {
				readFrom(r2, 1000, &c.b, &c.a, 1)
			}
		})
	}
}
