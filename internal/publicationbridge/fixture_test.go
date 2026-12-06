package publicationbridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
)

const (
	pieceLen = 256 << 10
	cacheCap = 4 << 20
	stallIn  = 2 * time.Second
	node     = "node-bridge"
)

// fixture is a two-file v1 torrent on disk, seeded on loopback by its own
// client (standing in for the node's streamer), with its .torrent in a
// metainfo directory laid out like the streamer's cache.
type fixture struct {
	doc       []byte
	hash      metainfo.Hash
	files     [][]byte
	offsets   []int64
	seedAddr  string
	accepted  *atomic.Int64
	metaDir   string
	cacheRoot string
}

func realTempDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func content(seed byte, n int) []byte {
	out := make([]byte, 0, n+32)
	for i := 0; len(out) < n; i++ {
		h := sha256.Sum256([]byte{seed, byte(i), byte(i >> 8), byte(i >> 16)})
		out = append(out, h[:]...)
	}
	return out[:n]
}

func buildFixture(t *testing.T, seed byte) *fixture {
	t.Helper()
	tmp := realTempDir(t)
	const name = "bridge-fixture"
	fx := &fixture{metaDir: filepath.Join(tmp, "metainfo"), cacheRoot: filepath.Join(tmp, "cache")}
	for _, d := range []string{fx.metaDir, fx.cacheRoot, filepath.Join(tmp, "seed", name)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	info := metainfo.Info{Name: name, PieceLength: pieceLen}
	var stream []byte
	for i, n := range []int{300_000, 500_000} {
		data := content(seed+byte(i), n)
		path := []string{"part-" + string(rune('a'+i)) + ".bin"}
		if err := os.WriteFile(filepath.Join(tmp, "seed", name, path[0]), data, 0o600); err != nil {
			t.Fatal(err)
		}
		fx.files = append(fx.files, data)
		fx.offsets = append(fx.offsets, int64(len(stream)))
		stream = append(stream, data...)
		info.Files = append(info.Files, metainfo.FileInfo{Length: int64(n), Path: path})
	}
	if err := info.GeneratePieces(func(fi metainfo.FileInfo) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(stream[fi.TorrentOffset : fi.TorrentOffset+fi.Length])), nil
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
	fx.doc, fx.hash = out.Bytes(), metainfo.HashBytes(infoBytes)
	if err := os.WriteFile(filepath.Join(fx.metaDir, fx.hash.HexString()+".torrent"), fx.doc, 0o600); err != nil {
		t.Fatal(err)
	}
	seedAt, _ := startSeeder(t, fx.doc, filepath.Join(tmp, "seed"))
	fx.seedAddr, fx.accepted = countingProxy(t, seedAt)
	return fx
}

// startSeeder seeds doc from dir on loopback only: no tracker, DHT, PEX, LSD,
// webseed or uTP.
func startSeeder(t *testing.T, doc []byte, dir string) (string, *torrent.Client) {
	t.Helper()
	mi, err := metainfo.Load(bytes.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	cfg := torrent.NewDefaultClientConfig()
	cfg.DisableTrackers, cfg.NoDHT, cfg.DisableWebseeds, cfg.DisableWebtorrent = true, true, true, true
	cfg.DisablePEX, cfg.DisableIPv6, cfg.DisableUTP, cfg.NoDefaultPortForwarding = true, true, true, true
	cfg.LocalServiceDiscovery = nil
	cfg.SetListenAddr("127.0.0.1:0")
	cfg.Seed = true
	cfg.DefaultStorage = storage.NewFileWithCompletion(dir, storage.NewMapPieceCompletion())
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = errors.Join(cl.Close()...) })
	tr, err := cl.AddTorrent(mi)
	if err != nil {
		t.Fatal(err)
	}
	<-tr.GotInfo()
	if err := tr.VerifyData(); err != nil || tr.BytesCompleted() != tr.Length() {
		t.Fatalf("seeder verified %d of %d bytes: %v", tr.BytesCompleted(), tr.Length(), err)
	}
	for _, a := range cl.ListenAddrs() {
		if ta, ok := a.(*net.TCPAddr); ok && ta.IP.IsLoopback() {
			return ta.String(), cl
		}
	}
	t.Fatal("seeder has no loopback address")
	return "", nil
}

// seederConns counts the connections ever made to the seeder.
func (fx *fixture) seederConns() int64 { return fx.accepted.Load() }

// countingProxy forwards loopback connections to target and counts them:
// the stager's only way to the seeder goes through it.
func countingProxy(t *testing.T, target string) (string, *atomic.Int64) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	n := &atomic.Int64{}
	go func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			n.Add(1)
			go pipe(in, target)
		}
	}()
	return l.Addr().String(), n
}

func pipe(in net.Conn, target string) {
	defer in.Close()
	out, err := net.Dial("tcp", target)
	if err != nil {
		return
	}
	defer out.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(out, in); done <- struct{}{} }()
	go func() { _, _ = io.Copy(in, out); done <- struct{}{} }()
	<-done
}

// countOpens counts how often s took a torrent's slot.
func countOpens(s *Stager) func() int {
	var mu sync.Mutex
	n := 0
	s.beforeOpen = func() { mu.Lock(); n++; mu.Unlock() }
	return func() int { mu.Lock(); defer mu.Unlock(); return n }
}

func (fx *fixture) origin(file int) publicationintent.OriginIdentity {
	return publicationintent.OriginIdentity{InfoHash: fx.hash.HexString(), FileIndex: file,
		Offset: fx.offsets[file], Length: int64(len(fx.files[file]))}
}

func (fx *fixture) sha(file int) string {
	sum := sha256.Sum256(fx.files[file])
	return hex.EncodeToString(sum[:])
}

// ref is the tuple of the fixture's intent for file 1.
var ref = publicationintent.SourceRef{NodeID: node, Path: "/staging/part-b.bin", AssetID: "asset-b", AssetVersion: "v1"}

// mapOrigins is the journal stand-in: a fixed tuple → origin table.
type mapOrigins struct {
	mu    sync.Mutex
	table map[publicationintent.SourceRef]publicationintent.OriginIdentity
	fail  map[publicationintent.SourceRef]error
	calls int
}

func (m *mapOrigins) OriginForSource(_ context.Context, r publicationintent.SourceRef) (publicationintent.OriginIdentity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if err := m.fail[r]; err != nil {
		return publicationintent.OriginIdentity{}, err
	}
	o, ok := m.table[r]
	if !ok {
		return publicationintent.OriginIdentity{}, publicationintent.ErrNotFound
	}
	return o, nil
}

func (fx *fixture) config(origins *mapOrigins) Config {
	return Config{NodeID: node, Origins: origins, Metainfo: DirMetainfo{Dir: fx.metaDir},
		Peers: []string{fx.seedAddr}, CacheRoot: fx.cacheRoot, Capacity: cacheCap, StallTimeout: stallIn,
		Memory: publicationpiecesstream.NewMemoryBudget(0)}
}

func (fx *fixture) stager(t *testing.T, mutate func(*Config)) *Stager {
	t.Helper()
	cfg := fx.config(&mapOrigins{table: map[publicationintent.SourceRef]publicationintent.OriginIdentity{ref: fx.origin(1)}})
	if mutate != nil {
		mutate(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func (fx *fixture) request(file int) publicationintent.ObservedRequest {
	return publicationintent.ObservedRequest{OwnerID: 7, IntentID: "intent-bridge",
		NodeID: ref.NodeID, SourcePath: ref.Path, AssetID: ref.AssetID, AssetVersion: ref.AssetVersion,
		AccountID: "acct", DestinationID: "dest", Key: "publication-intent:intent-bridge", Origin: fx.origin(file)}
}

func open(ctx context.Context, s *Stager, r publicationintent.SourceRef) (publicationintent.ProvenBody, error) {
	return s.OpenProvenBody(ctx, r.NodeID, r.Path, r.AssetID, r.AssetVersion)
}

// entries lists what the stager left under its cache root.
func entries(t *testing.T, dir string) []string {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range des {
		names = append(names, d.Name())
	}
	return names
}

func withTimeout(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	t.Cleanup(cancel)
	return ctx
}
