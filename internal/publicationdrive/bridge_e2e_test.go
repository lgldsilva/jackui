package publicationdrive

// The production ProvenStager (publicationbridge) under the real Executor and
// the real Drive adapter over a fake Drive, every journal in disposable
// PostgreSQL: the tuple binds to the origin journaled at Create (the real
// store's OriginForSource), the .torrent comes from a streamer-layout
// metainfo directory, and the bytes come from a real torrent client seeding
// on loopback — the stand-in for the node's own streamer. The cycle ends at
// remote_verified with the journaled observed digest equal to the file's
// independent SHA-256, and the stager leaves no cache behind.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationbridge"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
)

// bridgeTorrent is a two-file v1 torrent seeded on loopback; file 1 starts
// inside a piece, so its first and last pieces carry a neighbour's bytes.
type bridgeTorrent struct {
	hash     metainfo.Hash
	target   []byte
	origin   publicationintent.OriginIdentity
	seedAddr string
	metaDir  string
}

func newBridgeTorrent(t *testing.T) bridgeTorrent {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const name = "bridge-e2e"
	seedDir := filepath.Join(tmp, "seed")
	if err := os.MkdirAll(filepath.Join(seedDir, name), 0o700); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{Name: name, PieceLength: 256 << 10}
	var stream []byte
	for i, n := range []int{300_000, 500_000} {
		data := make([]byte, n)
		for j := 0; j < n; j += sha256.Size {
			sum := sha256.Sum256([]byte{byte(i), byte(j), byte(j >> 8), byte(j >> 16)})
			copy(data[j:], sum[:])
		}
		file := []string{"part-" + string(rune('a'+i)) + ".bin"}
		if err := os.WriteFile(filepath.Join(seedDir, name, file[0]), data, 0o600); err != nil {
			t.Fatal(err)
		}
		stream = append(stream, data...)
		info.Files = append(info.Files, metainfo.FileInfo{Length: int64(n), Path: file})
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
	var doc bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: infoBytes}).Write(&doc); err != nil {
		t.Fatal(err)
	}
	bt := bridgeTorrent{hash: metainfo.HashBytes(infoBytes), target: stream[300_000:], metaDir: filepath.Join(tmp, "metainfo")}
	bt.origin = publicationintent.OriginIdentity{InfoHash: bt.hash.HexString(), FileIndex: 1, Offset: 300_000, Length: 500_000}
	if err := os.MkdirAll(bt.metaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bt.metaDir, bt.hash.HexString()+".torrent"), doc.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	bt.seedAddr = seedOnLoopback(t, doc.Bytes(), seedDir)
	return bt
}

func seedOnLoopback(t *testing.T, doc []byte, dir string) string {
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
			return ta.String()
		}
	}
	t.Fatal("seeder has no loopback address")
	return ""
}

func TestExecutorPublishesThroughTheProductionStagerFromTheNodesLoopbackClient(t *testing.T) {
	bt := newBridgeTorrent(t)
	db := dbtest.NewIsolatedDB(t)
	intents, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := publicationintent.NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	driveState, err := NewSQLStateStore(db, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	provider, fake, _ := newFakeDriveProvider(t, bt.target, nil)
	provider.State = driveState
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	const nodeID = "node-bridge-e2e"
	origin := bt.origin
	created, err := intents.Create(ctx, publicationintent.Intent{
		ID: "intent-bridge-e2e", IdempotencyKey: "client-key-bridge-e2e", OwnerID: 7,
		SourceNodeID: nodeID, SourcePath: "/staging/bridge-e2e/part-b.bin",
		AssetID: "asset-bridge-e2e", AssetVersion: "v1",
		DestinationID: "folder-id", TargetAccountID: driveAccount,
		ContentSize: origin.Length, DigestAlgorithm: "sha256",
		// An admission artifact, deliberately NOT the file's digest: the
		// close must come from the observed pass, not from this.
		ContentDigest: sha256HexPub([]byte("metainfo admission artifact")),
		EvidenceMode:  publicationintent.EvidenceTorrentV1Pieces,
		Origin:        &origin,
	})
	if err != nil {
		t.Fatal(err)
	}
	cacheRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stager, err := publicationbridge.New(publicationbridge.Config{NodeID: nodeID, Origins: intents,
		Metainfo: publicationbridge.DirMetainfo{Dir: bt.metaDir}, Peers: []string{bt.seedAddr},
		CacheRoot: cacheRoot, Capacity: 4 << 20, StallTimeout: 5 * time.Second,
		Memory: publicationpiecesstream.NewMemoryBudget(64 << 20)})
	if err != nil {
		t.Fatal(err)
	}
	defer stager.Close()
	executor := &publicationintent.Executor{
		Store: intents, Provider: provider, Stager: &neverOpenSnapshotStager{t: t},
		ObservedStager: stager, ObservedDigests: journal,
		Authorizer: allowAuthorizer{}, LeaseTTL: time.Minute, Node: nodeLeaseOf(t, db, nodeID),
	}

	got, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-bridge-e2e")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	want := sha256HexPub(bt.target)
	if got.State != publicationintent.RemoteVerified || got.Verification == nil ||
		got.Verification.Method != publicationintent.EvidenceObservedFullReadV1 || got.Verification.Digest != want {
		t.Fatalf("state=%s verification=%+v, want remote_verified with the file's own digest %s", got.State, got.Verification, want)
	}
	rows, err := journal.ForIntent(ctx, created.ID)
	if err != nil || len(rows) != 1 || rows[0].Pass.SHA256() != want || rows[0].DriveRevisionID != driveRevision {
		t.Fatalf("journal rows=%+v err=%v, want one pass with the file's digest on the adapter's revision", rows, err)
	}
	if fake.dataPUTs != 1 {
		t.Fatalf("dataPUTs=%d, want one upload", fake.dataPUTs)
	}
	if left, err := os.ReadDir(cacheRoot); err != nil || len(left) != 0 {
		t.Fatalf("stager cache root after the cycle: %v err=%v, want empty", left, err)
	}
}
