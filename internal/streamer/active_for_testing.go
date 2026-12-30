package streamer

import (
	"bytes"
	"os"
	"path/filepath"
	"time"

	"github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// SeedActiveForTesting registers a minimal info-complete torrent as an ACTIVE
// entry with the given lastAccess, so tests in other packages (handlers,
// transmissionrpc) can exercise the pause/drop guards without a real swarm.
// Mirrors the entry shape the streamer itself creates in registerTorrent.
//
// The returned cleanup func releases the throwaway torrent client; callers MUST
// defer it. Test scaffolding only — same family as NewForTesting.
func (s *Streamer) SeedActiveForTesting(name string, lastAccess time.Time) (metainfo.Hash, func()) {
	const piece = 1 << 14
	data := bytes.Repeat([]byte("z"), piece)
	pieceHash := metainfo.HashBytes(data)
	info := metainfo.Info{
		Name:        name,
		PieceLength: piece,
		Files:       []metainfo.FileInfo{{Path: []string{"file.bin"}, Length: 4}},
		Pieces:      pieceHash[:],
	}
	infoBytes, err := bencode.Marshal(info)
	mustFixture("bencode.Marshal", err)
	spec, err := torrent.TorrentSpecFromMetaInfoErr(&metainfo.MetaInfo{InfoBytes: infoBytes})
	mustFixture("TorrentSpecFromMetaInfoErr", err)
	dataDir, err := os.MkdirTemp("", "jackui-seedactive-*")
	mustFixture("MkdirTemp", err)
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = dataDir
	cfg.NoDHT = true
	cfg.DisableTrackers = true
	cfg.DisableTCP = true
	cfg.DisableUTP = true
	cfg.ListenPort, cfg.NoDefaultPortForwarding = 0, true
	cl, err := torrent.NewClient(cfg)
	mustFixture("torrent.NewClient", err)
	tor, _, err := cl.AddTorrentSpec(spec)
	mustFixture("AddTorrentSpec", err)

	h := tor.InfoHash()
	s.mu.Lock()
	s.active[h] = &entry{t: tor, lastAccess: lastAccess}
	s.mu.Unlock()

	return h, func() {
		_ = cl.Close()
		_ = os.RemoveAll(dataDir)
	}
}

// NewOfflineForTesting is NewForTesting with a real torrent client that talks
// to nobody (no DHT, trackers, TCP or uTP), so tests in other packages can add
// torrents whose metainfo they provide. Test scaffolding only.
func NewOfflineForTesting(dir string) (*Streamer, error) {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = dir
	cfg.NoDHT, cfg.DisableTrackers, cfg.DisableTCP, cfg.DisableUTP = true, true, true, true
	cfg.NoDefaultPortForwarding = true
	cfg.ListenPort = 0
	return newWithClientForTesting(dir, cfg)
}

// OpenForTesting stops an Add after the client got the torrent and before it is
// registered; cancel gives it up as an Add does whose metadata never came. Test
// scaffolding only.
func (s *Streamer) OpenForTesting(magnet string, ds DownloadStorageSpec) (cancel func(), err error) {
	t, err := s.resolveMagnet(magnet, &ds)
	if err != nil {
		return nil, err
	}
	return func() { s.cancelOpen(t) }, nil
}

// NewLoopbackForTesting is NewOfflineForTesting with TCP on the loopback
// interface, so a test can feed it from its own seeder. The default storage is
// st. Test scaffolding only.
func NewLoopbackForTesting(dir string, st storage.ClientImpl) (*Streamer, error) {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir, cfg.DefaultStorage = dir, st
	cfg.NoDHT, cfg.DisableTrackers, cfg.DisableUTP, cfg.NoDefaultPortForwarding = true, true, true, true
	cfg.ListenHost, cfg.ListenPort = torrent.LoopbackListenHost, 0
	return newWithClientForTesting(dir, cfg)
}

func newWithClientForTesting(dir string, cfg *torrent.ClientConfig) (*Streamer, error) {
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		return nil, err
	}
	s := NewForTesting()
	s.client, s.cfg.DataDir, s.cfg.MetadataWait = cl, dir, 5*time.Second
	s.metainfoDir = filepath.Join(dir, ".metainfo")
	if err := os.MkdirAll(s.metainfoDir, 0o700); err != nil {
		return nil, err
	}
	return s, nil
}

// mustFixture aborts the test binary when a SeedActiveForTesting step fails.
// The fixture has no *testing.T to report to (it is called from other
// packages), and a half-built fixture would only produce confusing downstream
// assertions — failing loudly at the broken step is the honest outcome.
func mustFixture(step string, err error) {
	if err != nil {
		panic("SeedActiveForTesting: " + step + ": " + err.Error())
	}
}

// FileListBuildsForTesting reports how many full per-file torrent snapshots
// (Get/GetUntouched) were built, so tests in other packages can pin that a hot
// path does not trigger the O(files) walk.
func (s *Streamer) FileListBuildsForTesting() int64 {
	return s.fileListBuilds.Load()
}

// LastAccessForTesting reports an active entry's lastAccess, so tests in
// other packages can pin that a read path (e.g. a status poll) does NOT stamp
// it — the stamp itself is not observable through the public API. Test
// scaffolding only, same family as the other *ForTesting helpers.
func (s *Streamer) LastAccessForTesting(hash metainfo.Hash) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.active[hash]
	if !ok {
		return time.Time{}, false
	}
	return e.lastAccess, true
}

// TorrentLimitsForTesting returns the rate limits in force on a running
// torrent: anacrolix does not tell them.
func (s *Streamer) TorrentLimitsForTesting(hash metainfo.Hash) (down, up int64) {
	e := s.activeEntry(hash)
	if e == nil {
		return 0, 0
	}
	return e.limits.downNow, e.limits.up
}

// MarkCompleteForTesting records pieces as verified, as a download written to its
// destination does. Test scaffolding only.
func (s *Streamer) MarkCompleteForTesting(hash metainfo.Hash, pieces ...int) error {
	if s.dlPieceCompletion == nil {
		s.dlPieceCompletion = storage.NewMapPieceCompletion()
	}
	for _, i := range pieces {
		if err := s.dlPieceCompletion.Set(metainfo.PieceKey{InfoHash: hash, Index: i}, generics.Some(true)); err != nil {
			return err
		}
	}
	return nil
}
