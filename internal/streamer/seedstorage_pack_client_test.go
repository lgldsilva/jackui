package streamer

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// packFixture is a 3-file torrent whose 16-byte pieces straddle file
// boundaries: a.mkv [0,40), sub/b.srt [40,47), sub/c.mkv [47,100). Piece 2
// ([32,48)) spans ALL three files; piece 0/1 only a.mkv, piece 3+ only c.mkv.
type packFixture struct {
	info    *metainfo.Info
	mi      *metainfo.MetaInfo
	content [][]byte // per file index, what the torrent describes
	whole   []byte   // the torrent's byte stream (files concatenated)
}

func newPackFixture(t *testing.T) packFixture {
	t.Helper()
	content := [][]byte{
		bytes.Repeat([]byte("A0123456789"), 4)[:40],
		[]byte("bbbbbbb"),
		bytes.Repeat([]byte("cdefghij"), 7)[:53],
	}
	src := filepath.Join(t.TempDir(), "Pack")
	rel := []string{"a.mkv", filepath.Join("sub", "b.srt"), filepath.Join("sub", "c.mkv")}
	for i, r := range rel {
		p := filepath.Join(src, r)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, content[i], 0o644); err != nil {
			t.Fatal(err)
		}
	}
	info := &metainfo.Info{PieceLength: 16}
	if err := info.BuildFromFilePath(src); err != nil {
		t.Fatal(err)
	}
	// BuildFromFilePath sorts files by path: pin the order the offsets assume.
	for i, f := range info.UpvertedFiles() {
		if filepath.Join(f.BestPath()...) != rel[i] {
			t.Fatalf("file %d = %v, want %s", i, f.BestPath(), rel[i])
		}
	}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	return packFixture{info: info, mi: &metainfo.MetaInfo{InfoBytes: ib}, content: content, whole: bytes.Join(content, nil)}
}

// driveLayout writes the Drive copy the way a pack publication lays it out:
// <seedPath>/<torrent name> [<hash8>]/<dirs>/<file>, returning the path per
// file index. onDisk overrides a file's bytes; skip leaves it out entirely.
func (f packFixture) driveLayout(t *testing.T, onDisk map[int][]byte, skip map[int]bool) map[int]string {
	t.Helper()
	folder := filepath.Join(t.TempDir(), "drive", "Pack [deadbeef]")
	out := map[int]string{}
	for i, fi := range f.info.UpvertedFiles() {
		if skip[i] {
			continue
		}
		p := filepath.Join(append([]string{folder}, fi.BestPath()...)...)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		b := f.content[i]
		if over, ok := onDisk[i]; ok {
			b = over
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		out[i] = p
	}
	return out
}

// addRelocated opens the pack through a real anacrolix client on the
// relocated storage built from layout, verifies it and waits for the hash
// check to settle.
func (f packFixture) addRelocated(t *testing.T, layout map[int]string) *torrent.Torrent {
	t.Helper()
	s := &Streamer{cfg: Config{DataDir: t.TempDir()}}
	s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string {
		out := make(map[int]string, len(layout))
		for i, p := range layout {
			out[i] = p
		}
		return out
	})
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = s.cfg.DataDir
	cfg.NoDHT, cfg.DisableTrackers, cfg.ListenPort = true, true, 0
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	spec := torrent.TorrentSpecFromMetaInfo(f.mi)
	spec.Storage = s.relocatedStorage(f.info, f.mi.HashInfoBytes())
	if spec.Storage == nil {
		t.Fatal("expected the relocated storage")
	}
	tor, _, err := cl.AddTorrentSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	<-tor.GotInfo()
	tor.VerifyData()
	return tor
}

func waitComplete(tor *torrent.Torrent) {
	deadline := time.Now().Add(10 * time.Second)
	for tor.BytesMissing() != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
}

func pieceComplete(tor *torrent.Torrent) []bool {
	out := make([]bool, tor.NumPieces())
	for i := range out {
		out[i] = tor.PieceState(i).Complete
	}
	return out
}

func assertUnchanged(t *testing.T, layout map[int]string, want map[int][]byte) {
	t.Helper()
	for i, p := range layout {
		got, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(got, want[i]) {
			t.Fatalf("drive copy of file %d changed: %q (%v)", i, got, err)
		}
	}
}

// #356: a pack published as a Drive folder seeds as the ORIGINAL torrent —
// every file is mapped to its own path under the pack folder, so a piece that
// spans file boundaries hash-checks and reads across the adjacent files.
func TestRelocatedPack_BoundaryPiecesVerifyAndReadAcrossFiles(t *testing.T) {
	f := newPackFixture(t)
	layout := f.driveLayout(t, nil, nil)
	tor := f.addRelocated(t, layout)
	waitComplete(tor)
	if tor.BytesMissing() != 0 {
		t.Fatalf("pack not complete from its Drive folder: missing %d, pieces %v", tor.BytesMissing(), pieceComplete(tor))
	}
	// Read the boundary piece (and a window around it) back through the
	// client: bytes come from three different files on the mount.
	r := tor.NewReader()
	defer func() { _ = r.Close() }()
	if _, err := r.Seek(30, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 20) // [30,50): a.mkv tail, all of b.srt, c.mkv head
	if _, err := io.ReadFull(r, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, f.whole[30:50]) {
		t.Fatalf("boundary read = %q, want %q", got, f.whole[30:50])
	}
	tor.DownloadAll()
	assertUnchanged(t, layout, map[int][]byte{0: f.content[0], 1: f.content[1], 2: f.content[2]})
}

// A wrong byte in the middle file fails ONLY the pieces it touches — the
// boundary piece — and the client never writes into the Drive copy (no peers
// here: this pins the local read-only lock, not a swarm exchange).
func TestRelocatedPack_CorruptMiddleFileFailsOnlyItsBoundaryPiece(t *testing.T) {
	f := newPackFixture(t)
	bad := []byte("bbbXbbb")
	layout := f.driveLayout(t, map[int][]byte{1: bad}, nil)
	tor := f.addRelocated(t, layout)
	deadline := time.Now().Add(10 * time.Second)
	// Every piece but the boundary one (2) completes.
	for tor.BytesMissing() != 16 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	done := pieceComplete(tor)
	for i, ok := range done {
		if ok == (i == 2) {
			t.Fatalf("pieces complete = %v, want all but the boundary piece 2", done)
		}
	}
	tor.DownloadAll()
	assertUnchanged(t, layout, map[int][]byte{0: f.content[0], 1: bad, 2: f.content[2]})
}

// Why the reconciler waits for EVERY file of a pack: with one file missing
// from the layout (it falls back to an empty DataDir), the boundary piece can
// never complete (it is read-only: it touches relocated files) and the
// relocated files are never written.
func TestRelocatedPack_MissingFileLeavesBoundaryPieceIncomplete(t *testing.T) {
	f := newPackFixture(t)
	layout := f.driveLayout(t, nil, map[int]bool{1: true})
	tor := f.addRelocated(t, layout)
	deadline := time.Now().Add(10 * time.Second)
	for tor.BytesMissing() != 16 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if done := pieceComplete(tor); done[2] || !done[0] || !done[1] || !done[3] {
		t.Fatalf("pieces complete = %v, want the boundary piece 2 incomplete, the others complete", done)
	}
	tor.DownloadAll()
	assertUnchanged(t, layout, map[int][]byte{0: f.content[0], 2: f.content[2]})
}
