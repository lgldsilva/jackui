package downloads

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// slowCheck keeps pieces in memory and holds their hash check until released.
type slowCheck struct {
	release chan struct{}
	mu      sync.Mutex
	data    []byte
	done    map[int]bool
}

func (s *slowCheck) OpenTorrent(context.Context, *metainfo.Info, metainfo.Hash) (storage.TorrentImpl, error) {
	return storage.TorrentImpl{
		PieceWithHash: func(p metainfo.Piece, _ g.Option[[]byte]) storage.PieceImpl { return slowPiece{s, p} },
		Close:         func() error { return nil },
	}, nil
}

type slowPiece struct {
	s *slowCheck
	p metainfo.Piece
}

func (p slowPiece) ReadAt(b []byte, off int64) (int, error) {
	<-p.s.release
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if n := copy(b, p.s.data[p.p.Offset()+off:p.p.Offset()+p.p.Length()]); n < len(b) {
		return n, io.EOF
	}
	return len(b), nil
}

func (p slowPiece) WriteAt(b []byte, off int64) (int, error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return copy(p.s.data[p.p.Offset()+off:], b), nil
}

func (p slowPiece) MarkComplete() error    { return p.mark(true) }
func (p slowPiece) MarkNotComplete() error { return p.mark(false) }
func (p slowPiece) mark(ok bool) error {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	p.s.done[p.p.Index()] = ok
	return nil
}

func (p slowPiece) Completion() storage.Completion {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return storage.Completion{Ok: true, Complete: p.s.done[p.p.Index()]}
}

// receivedUnchecked returns a two-file torrent whose bytes have all arrived from
// a peer while the hash checks wait for release.
func receivedUnchecked(t *testing.T) (*torrent.Torrent, func()) {
	t.Helper()
	const piece, size = 1 << 14, 3 << 14
	dir, content := t.TempDir(), bytes.Repeat([]byte("jackui"), 2*size/6+1)[:2*size]
	if err := os.MkdirAll(filepath.Join(dir, "Pack"), 0o750); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"a.bin", "b.bin"} {
		if err := os.WriteFile(filepath.Join(dir, "Pack", name), content[i*size:(i+1)*size], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	info := metainfo.Info{PieceLength: piece}
	if err := info.BuildFromFilePath(filepath.Join(dir, "Pack")); err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}
	client := func(st storage.ClientImpl) (*torrent.Client, *torrent.Torrent) {
		cfg := torrent.NewDefaultClientConfig()
		cfg.DefaultStorage, cfg.Seed = st, true
		cfg.NoDHT, cfg.DisableTrackers, cfg.DisableUTP, cfg.DisableIPv6, cfg.NoDefaultPortForwarding = true, true, true, true, true
		cfg.ListenHost, cfg.ListenPort = func(string) string { return "127.0.0.1" }, 0
		cl, err := torrent.NewClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cl.Close() })
		tor, err := cl.AddTorrent(mi)
		if err != nil {
			t.Fatal(err)
		}
		return cl, tor
	}
	files := storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: dir, PieceCompletion: storage.NewMapPieceCompletion()})
	t.Cleanup(func() { _ = files.Close() })
	seeder, full := client(files)
	if err := full.VerifyDataContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	slow := &slowCheck{release: make(chan struct{}), data: make([]byte, 2*size), done: map[int]bool{}}
	release := sync.OnceFunc(func() { close(slow.release) })
	_, tor := client(slow)
	t.Cleanup(release) // before the client closes, or it waits for the checks
	tor.DownloadAll()
	tor.AddClientPeer(seeder)
	eventually(t, "all bytes to arrive", func() bool { return tor.BytesCompleted() == tor.Length() })
	return tor, release
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// Bytes that arrived but were not checked yet are not a finished download: the
// move would carry away a file whose last piece may be missing or wrong.
func TestCompletionWaitsForTheHashCheck(t *testing.T) {
	tor, release := receivedUnchecked(t)
	w := dlwNewWorker(t, dlwNewStore(t), t.TempDir(), t.TempDir())
	hash := tor.InfoHash().HexString()
	row := func(user, index int, td trackedDL) (Download, *trackedDL) {
		t.Helper()
		d, err := w.store.Create(t.Context(), Download{UserID: user, InfoHash: hash, FileIndex: index, Magnet: "m", Name: "Pack", FileSize: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.store.SetStatus(t.Context(), user, d.ID, StatusDownloading); err != nil {
			t.Fatal(err)
		}
		td.id, td.userID, td.name, td.torrent = d.ID, user, "Pack", tor
		return *d, &td
	}
	whole, wholeTD := row(1, FileIndexWholeTorrent, trackedDL{whole: tor})
	single, singleTD := row(2, 0, trackedDL{file: tor.Files()[0]})
	a, aTD := row(3, 0, trackedDL{file: tor.Files()[0]})
	b, bTD := row(3, 1, trackedDL{file: tor.Files()[1]})
	pack := Group{Key: grpKeyOf(a), UserID: 3, Members: []Download{a, b}}
	check := func() (left int) {
		w.checkCompletion(whole, wholeTD)
		w.checkCompletion(single, singleTD)
		w.checkGroupCompletion(pack, groupState{tracked: map[int]*trackedDL{a.ID: aTD, b.ID: bTD}, hasTracked: true, torrent: tor})
		for _, d := range []Download{whole, single, a, b} {
			got, err := w.store.Get(t.Context(), d.UserID, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status == StatusDownloading {
				left++
			}
		}
		return left
	}
	if left := check(); left != 4 {
		t.Fatalf("%d of 4 downloads finished before the check", 4-left)
	}
	release()
	eventually(t, "the check", func() bool { return wholeTD.verified() })
	if left := check(); left != 0 {
		t.Fatalf("%d downloads never finished", left)
	}
}
