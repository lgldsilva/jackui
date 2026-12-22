// Package torrenttest holds torrent fixtures shared by the tests of several
// packages: a storage whose writes fail on demand and a loopback seeder.
// Nothing here may be imported by production code.
package torrenttest

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// FailingStorage is a file storage whose chunk writes return the error set
// with Fail (nil = they work): a full disk without filling one.
type FailingStorage struct {
	storage.ClientImpl
	mu     sync.Mutex
	err    error
	hold   *heldWrites // nil = writes do not block
	held   atomic.Int64
	failed atomic.Int64
}

// heldWrites is one Hold: its writes end together, with err.
type heldWrites struct {
	done chan struct{}
	err  error
}

// Hold makes the writes started from now on block, until Unhold or the next
// Hold. release ends the ones this Hold blocked, all with err (nil = written).
func (f *FailingStorage) Hold() (release func(err error)) {
	h := &heldWrites{done: make(chan struct{})}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hold = h
	return func(err error) {
		h.err = err
		close(h.done)
	}
}

// Unhold lets writes started from now on through; the blocked ones stay so.
func (f *FailingStorage) Unhold() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hold = nil
}

// Held counts the writes that blocked.
func (f *FailingStorage) Held() int64 { return f.held.Load() }

// NewFailingStorage returns a healthy storage rooted at dir.
func NewFailingStorage(dir string) *FailingStorage {
	return &FailingStorage{ClientImpl: storage.NewFileOpts(storage.NewFileClientOpts{
		ClientBaseDir:   dir,
		PieceCompletion: storage.NewMapPieceCompletion(),
	})}
}

// Fail makes every later write return err; nil heals the storage.
func (f *FailingStorage) Fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// Failed counts the writes refused so far.
func (f *FailingStorage) Failed() int64 { return f.failed.Load() }

func (f *FailingStorage) current() error {
	f.mu.Lock()
	hold, err := f.hold, f.err
	f.mu.Unlock()
	if hold == nil {
		return err
	}
	f.held.Add(1)
	<-hold.done
	return hold.err
}

// OpenTorrent wraps the pieces of the underlying storage.
func (f *FailingStorage) OpenTorrent(ctx context.Context, info *metainfo.Info, h metainfo.Hash) (storage.TorrentImpl, error) {
	ti, err := f.ClientImpl.OpenTorrent(ctx, info, h)
	if err != nil {
		return ti, err
	}
	open := ti.Piece
	ti.Piece = func(p metainfo.Piece) storage.PieceImpl { return failingPiece{open(p), f} }
	return ti, nil
}

type failingPiece struct {
	storage.PieceImpl
	f *FailingStorage
}

func (p failingPiece) WriteAt(b []byte, off int64) (int, error) {
	if err := p.f.current(); err != nil {
		p.f.failed.Add(1)
		return 0, err
	}
	return p.PieceImpl.WriteAt(b, off)
}

// Seeder serves a torrent over loopback, without DHT or trackers.
type Seeder struct {
	Client *torrent.Client
	Hash   metainfo.Hash
	Magnet string
}

// NewSeeder seeds the file or directory at root.
func NewSeeder(t testing.TB, dataDir, root string) *Seeder {
	t.Helper()
	info := metainfo.Info{PieceLength: 16 << 10}
	must(t, info.BuildFromFilePath(root))
	ib, err := bencode.Marshal(info)
	must(t, err)
	mi := &metainfo.MetaInfo{InfoBytes: ib}
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir, cfg.Seed = dataDir, true
	cfg.NoDHT, cfg.DisableTrackers, cfg.DisableUTP, cfg.NoDefaultPortForwarding = true, true, true, true
	cfg.ListenHost, cfg.ListenPort = torrent.LoopbackListenHost, 0
	cl, err := torrent.NewClient(cfg)
	must(t, err)
	t.Cleanup(func() { cl.Close() })
	tor, err := cl.AddTorrent(mi)
	must(t, err)
	must(t, tor.VerifyDataContext(t.Context()))
	h := mi.HashInfoBytes()
	return &Seeder{Client: cl, Hash: h, Magnet: "magnet:?xt=urn:btih:" + h.HexString()}
}

// Feed keeps offering the seeder as a peer to every torrent of cl until the
// test ends, so a handle dropped and re-added finds it again.
func (s *Seeder) Feed(t testing.TB, cl *torrent.Client) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				for _, tor := range cl.Torrents() {
					tor.AddClientPeer(s.Client)
				}
			}
		}
	}()
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
