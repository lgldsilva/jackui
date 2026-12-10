package streamer

import (
	"bytes"
	"io"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/atrestfs"
)

// End to end for US1 (T015/T017/T018/T020) over a real swarm: a plaintext
// seeder serves a multi-file torrent, the streamer's download storage for an
// encrypted destination (the adapter, selected by downloadStorage) fetches it,
// and the volume is then inspected byte by byte. A restart with the same
// completion store resumes without a single peer (nothing re-downloaded), and a
// container removed from the mount turns its pieces back to missing.

const e2eCanary = "JACKUI-PLAINTEXT-CANARY-7f3a"

// e2eFiles is the torrent's content: names that must never show up on the
// volume, bodies that carry the canary, and an empty file.
var e2eFiles = map[string]int{
	"Season 01/Canary Episode 01.mkv": 300 << 10,
	"Season 01/Canary Episode 02.mkv": 70<<10 + 123,
	"Canary Subtitle.srt":             5 << 10,
	"empty.nfo":                       0,
}

const e2eTorrentName = "Secret Canary Movie (2026)"

func e2eBody(rel string, n int) []byte {
	rng := rand.New(rand.NewSource(int64(len(rel)) * 7919)) // #nosec G404 -- test fixture
	b := make([]byte, n)
	_, _ = rng.Read(b)
	for off := 0; off+len(e2eCanary) <= n; off += 4096 {
		copy(b[off:], e2eCanary)
	}
	return b
}

// e2eSeeder writes the plaintext tree and serves it from a seeding client.
func e2eSeeder(t *testing.T) (*torrent.Client, *metainfo.MetaInfo, map[string][]byte) {
	t.Helper()
	dir := t.TempDir()
	bodies := map[string][]byte{}
	for rel, n := range e2eFiles {
		p := filepath.Join(dir, e2eTorrentName, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		bodies[rel] = e2eBody(rel, n)
		if err := os.WriteFile(p, bodies[rel], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	info := metainfo.Info{PieceLength: 32 << 10}
	if err := info.BuildFromFilePath(filepath.Join(dir, e2eTorrentName)); err != nil {
		t.Fatal(err)
	}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: ib}
	cl := e2eClient(t, dir, true)
	tor, _, err := cl.AddTorrentSpec(torrent.TorrentSpecFromMetaInfo(mi))
	if err != nil {
		t.Fatal(err)
	}
	<-tor.GotInfo()
	tor.VerifyData()
	waitMissing(t, tor, 0, "seeder verify")
	return cl, mi, bodies
}

func e2eClient(t *testing.T, dataDir string, seed bool) *torrent.Client {
	t.Helper()
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = dataDir
	cfg.Seed = seed
	cfg.NoDHT, cfg.DisableTrackers, cfg.ListenPort = true, true, 0
	cfg.DisableIPv6 = true
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	return cl
}

func waitMissing(t *testing.T, tor *torrent.Torrent, want int64, what string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for tor.BytesMissing() != want && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := tor.BytesMissing(); got != want {
		t.Fatalf("%s: %d bytes missing, want %d", what, got, want)
	}
}

// e2eLayout is the boot wiring's layout (cmd/server encryptedStorage): a
// plaintext path under the mount maps to its protected name.
func e2eLayout(t *testing.T, ns *atrestfs.Namespace) func(string, bool) (string, error) {
	return func(abs string, dir bool) (string, error) {
		rel, err := filepath.Rel(ns.Root(), abs)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			t.Errorf("layout asked for %q outside the mount", abs)
			return "", fs.ErrInvalid
		}
		if dir {
			return ns.EnsureDir(rel)
		}
		return ns.EnsureFile(rel)
	}
}

// e2eAdd opens the torrent on the encrypted download storage of s.
func e2eAdd(t *testing.T, s *Streamer, cl *torrent.Client, mi *metainfo.MetaInfo, ds DownloadStorageSpec) *torrent.Torrent {
	t.Helper()
	st, err := s.downloadStorage(ds)
	if err != nil {
		t.Fatal(err)
	}
	spec := torrent.TorrentSpecFromMetaInfo(mi)
	spec.Storage = st
	tor, _, err := cl.AddTorrentSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	<-tor.GotInfo()
	return tor
}

func TestEncryptedDownloadEndToEnd(t *testing.T) {
	seeder, mi, bodies := e2eSeeder(t)
	mount := t.TempDir()
	key := bytes.Repeat([]byte{0x5c}, atrest.KeySize)
	ns, err := atrestfs.Open(mount, key)
	if err != nil {
		t.Fatal(err)
	}
	completion := storage.NewMapPieceCompletion() // stands in for the shared Bolt DB
	s := NewForTesting()
	s.dlPieceCompletion = completion
	ds := DownloadStorageSpec{
		BaseDir:   filepath.Join(mount, "alice", "Movies"),
		Sanitize:  func(n string) string { return n },
		Encrypted: &EncryptedDownloadStorage{ScopeKey: key, Layout: e2eLayout(t, ns), Root: mount},
	}

	// 1. Download from the swarm through the adapter.
	leech := e2eClient(t, t.TempDir(), false)
	tor := e2eAdd(t, s, leech, mi, ds)
	tor.AddClientPeer(seeder)
	tor.DownloadAll()
	waitMissing(t, tor, 0, "download")
	e2eReadBack(t, tor, bodies)
	tor.Drop()

	// 2. Volume inspection: 0 readable names, 0 plaintext bytes.
	assertVolumeOpaque(t, mount, bodies)
	// The logical tree still resolves through the namespace.
	for rel, body := range bodies {
		logical := filepath.Join("alice", "Movies", e2eTorrentName, filepath.FromSlash(rel))
		disk, err := ns.Resolve(logical)
		if err != nil {
			t.Fatalf("resolve %s: %v", rel, err)
		}
		raw, err := os.ReadFile(disk)
		if err != nil || !atrest.IsEncrypted(raw) {
			t.Fatalf("%s is not a container: %v", rel, err)
		}
		if got := int64(len(raw)); got != atrest.CiphertextSize(int64(len(body)), atrest.UnitSize) {
			t.Fatalf("%s container size = %d", rel, got)
		}
	}

	// 3. Restart: a new client, NO peers, same completion store. Everything is
	// complete straight from the containers, and a full verify agrees.
	restart := e2eClient(t, t.TempDir(), false)
	tor2 := e2eAdd(t, s, restart, mi, ds)
	waitMissing(t, tor2, 0, "resume without peers")
	tor2.VerifyData()
	waitMissing(t, tor2, 0, "verify after resume")
	e2eReadBack(t, tor2, bodies)
	tor2.Drop()

	// 4. A container deleted from the mount: its pieces are missing again
	// even though the completion store still says complete (T020).
	gone := filepath.Join("alice", "Movies", e2eTorrentName, "Season 01", "Canary Episode 02.mkv")
	if err := ns.Remove(gone); err != nil {
		t.Fatal(err)
	}
	third := e2eClient(t, t.TempDir(), false)
	tor3 := e2eAdd(t, s, third, mi, ds)
	deadline := time.Now().Add(10 * time.Second)
	for tor3.BytesMissing() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if tor3.BytesMissing() < int64(e2eFiles["Season 01/Canary Episode 02.mkv"]) {
		t.Fatalf("removed container still counted complete: %d bytes missing", tor3.BytesMissing())
	}
	// And the swarm heals it, still without plaintext on the volume.
	tor3.AddClientPeer(seeder)
	tor3.DownloadAll()
	waitMissing(t, tor3, 0, "re-download of the removed file")
	tor3.Drop()
	assertVolumeOpaque(t, mount, bodies)
}

// e2eReadBack reads every file through the engine (decrypted view).
func e2eReadBack(t *testing.T, tor *torrent.Torrent, bodies map[string][]byte) {
	t.Helper()
	for _, f := range tor.Files() {
		rel := strings.TrimPrefix(f.Path(), e2eTorrentName+"/")
		r := f.NewReader()
		got, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !bytes.Equal(got, bodies[rel]) {
			t.Fatalf("%s differs after decryption (%d vs %d bytes)", rel, len(got), len(bodies[rel]))
		}
	}
}

// assertVolumeOpaque walks the mount as an attacker with disk access would:
// no entry name carries a plaintext segment and no file carries plaintext.
func assertVolumeOpaque(t *testing.T, mount string, bodies map[string][]byte) {
	t.Helper()
	// Whole plaintext segments, case-sensitive: protected names are random
	// base64url digests, so short or case-folded probes would match by chance.
	forbidden := []string{"alice", "Movies", e2eTorrentName, "Season 01", "empty.nfo"}
	for rel := range bodies {
		forbidden = append(forbidden, filepath.Base(rel))
	}
	var files int
	err := filepath.WalkDir(mount, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		for _, word := range forbidden {
			if strings.Contains(d.Name(), word) {
				t.Errorf("readable name on the volume: %s", p)
			}
		}
		if !d.Type().IsRegular() {
			return nil
		}
		files++
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.Contains(raw, []byte(e2eCanary)) {
			t.Errorf("plaintext canary found in %s", p)
		}
		for rel, body := range bodies {
			for off := 0; off+64 <= len(body); off += 997 {
				if bytes.Contains(raw, body[off:off+64]) {
					t.Errorf("plaintext of %s (offset %d) found in %s", rel, off, p)
					return nil
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < len(bodies) {
		t.Fatalf("only %d files on the volume, want at least %d containers", files, len(bodies))
	}
}
