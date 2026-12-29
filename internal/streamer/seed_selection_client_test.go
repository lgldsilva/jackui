package streamer

import (
	"bytes"
	"context"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"github.com/anacrolix/torrent/types"
)

const (
	selPiece = 16 << 10
	selFile  = 40 << 10
)

// selFixture is a streamer over a real client that only talks to the loopback,
// and a pack of four 40 KiB files in ten 16 KiB pieces:
//
//	a: 0 1 2 | b: 2 3 4 | c: 5 6 7 | d: 7 8 9
//
// so pieces 2 (a+b) and 7 (c+d) straddle two files. layout is the user's
// selection: the completed files and where they are on the bulk disk.
type selFixture struct {
	s       *Streamer
	mi      *metainfo.MetaInfo
	hash    metainfo.Hash
	content [][]byte
	layout  map[int]string
	stopped map[int]bool // selected files the user no longer seeds
	cache   string
	bulk    string
}

var selNames = []string{"a.mkv", "b.mkv", "c.mkv", "d.mkv"}

func newSelFixture(t *testing.T, selected ...int) *selFixture {
	t.Helper()
	return selectionFixture(t, newLoopbackClient, selected...)
}

func newLoopbackClient(dir string) (*Streamer, error) {
	return newWithClientForTesting(dir, loopbackConfig(dir))
}

func selectionFixture(t *testing.T, client func(string) (*Streamer, error), selected ...int) *selFixture {
	t.Helper()
	f := &selFixture{cache: t.TempDir(), bulk: t.TempDir(), layout: map[int]string{}, stopped: map[int]bool{}}
	src := filepath.Join(t.TempDir(), "Pack")
	rng := rand.NewChaCha8([32]byte{7})
	for _, name := range selNames {
		b := make([]byte, selFile)
		_, _ = rng.Read(b)
		f.content = append(f.content, b)
		selWrite(t, filepath.Join(src, name), b)
	}
	info := metainfo.Info{PieceLength: selPiece}
	if err := info.BuildFromFilePath(src); err != nil {
		t.Fatal(err)
	}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	f.mi = &metainfo.MetaInfo{InfoBytes: ib}
	f.hash = f.mi.HashInfoBytes()
	for _, i := range selected {
		f.layout[i] = filepath.Join(f.bulk, "renamed-"+selNames[i])
		selWrite(t, f.layout[i], f.content[i])
	}
	if f.s, err = client(f.cache); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.s.Client().Close() })
	f.s.dlPieceCompletion = storage.NewMapPieceCompletion() // outlives an activation, as in production
	f.s.SetSeedSelection(func(metainfo.Hash) (func(int) bool, error) {
		return func(i int) bool { return !f.stopped[i] }, nil
	})
	var raw bytes.Buffer
	if err := f.mi.Write(&raw); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.ImportTorrentBytes(raw.Bytes()); err != nil {
		t.Fatal(err)
	}
	f.s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string {
		out := map[int]string{}
		for i, p := range f.layout {
			out[i] = p
		}
		return out
	})
	return f
}

func selWrite(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *selFixture) cached(i int) string { return filepath.Join(f.cache, "Pack", selNames[i]) }

func (f *selFixture) activate(t *testing.T) *torrent.Torrent {
	t.Helper()
	if _, err := f.s.EnsureActive(t.Context(), "magnet:?xt=urn:btih:"+f.hash.HexString()); err != nil {
		t.Fatal(err)
	}
	f.s.PinSeed(f.hash) // as the worker does: an idle seed is not dropped
	tor, ok := f.s.Client().Torrent(f.hash)
	if !ok {
		t.Fatal("torrent not loaded")
	}
	return tor
}

// peer is another offline client with the torrent; full gives it all the data.
func (f *selFixture) peer(t *testing.T, full bool) (*torrent.Torrent, *torrent.Client) {
	t.Helper()
	dir := t.TempDir()
	if full {
		for i, name := range selNames {
			selWrite(t, filepath.Join(dir, "Pack", name), f.content[i])
		}
	}
	s, err := newWithClientForTesting(dir, loopbackConfig(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Client().Close() })
	tor, err := s.Client().AddTorrent(f.mi)
	if err != nil {
		t.Fatal(err)
	}
	if full {
		tor.VerifyData()
		waitComplete(tor)
	}
	return tor, s.Client()
}

func selPieces(tor *torrent.Torrent) []int {
	out := []int{}
	for i, done := range pieceComplete(tor) {
		if done {
			out = append(out, i)
		}
	}
	return out
}

func wantPieces(t *testing.T, who string, tor *torrent.Torrent, want ...int) {
	t.Helper()
	var got []int
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if got = selPieces(tor); slices.Equal(got, want) {
			break
		}
	}
	// It must also stay there: a late hash check would add pieces.
	time.Sleep(150 * time.Millisecond)
	if got = selPieces(tor); !slices.Equal(got, want) {
		t.Fatalf("%s has pieces %v, want %v", who, got, want)
	}
}

// wantHidden ticks, long after the last use, until only want is offered. One tick
// may find a background check still holding the file.
func (f *selFixture) wantHidden(t *testing.T, who string, tor *torrent.Torrent, want ...int) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && !slices.Equal(selPieces(tor), want); {
		f.s.gcTick(time.Now().Add(time.Hour))
		time.Sleep(20 * time.Millisecond)
	}
	f.s.mu.Lock()
	g := f.s.seedGates[f.hash]
	f.s.mu.Unlock()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		g.mu.Lock()
		n := len(g.open)
		g.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("%d uses of the torrent never ended", n)
		}
	}
	f.s.gcTick(time.Now().Add(time.Hour))
	wantPieces(t, who, tor, want...)
}

func (f *selFixture) wantSelectedUntouched(t *testing.T) {
	t.Helper()
	for i, p := range f.layout {
		if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, f.content[i]) {
			t.Fatalf("selected file %d changed on disk (%v)", i, err)
		}
	}
	ents, err := os.ReadDir(f.bulk)
	if err != nil || len(ents) != len(f.layout) {
		t.Fatalf("bulk disk holds %v (%v), want only the selected files", ents, err)
	}
}

// play reads file i the way the player does.
func (f *selFixture) play(t *testing.T, i int) io.Closer {
	t.Helper()
	r, _, err := f.s.FileReader(f.hash, i)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		b   []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		b, err := io.ReadAll(r)
		done <- result{b, err}
	}()
	select {
	case got := <-done:
		if got.err != nil || !bytes.Equal(got.b, f.content[i]) {
			t.Fatalf("playing file %d: %d bytes, err %v", i, len(got.b), got.err)
		}
	case <-time.After(10 * time.Second):
		_ = r.Close()
		t.Fatalf("playing file %d never finished", i)
	}
	return r
}

// A selection seeds whichever files it holds, first or not, and a peer never
// gets a file nobody selected although the cache has it whole. A piece shared
// with a selected file is served when its other half is on disk.
func TestSeedSelection_PeerGetsOnlySelectedFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		selected, cached, want []int
	}{
		"first file":                      {[]int{0}, []int{2, 3}, []int{0, 1}},
		"not the first file":              {[]int{2, 3}, []int{0, 1}, []int{5, 6, 7, 8, 9}},
		"border piece with a cached half": {[]int{1}, []int{0, 2, 3}, []int{2, 3, 4}},
		"border piece missing a half":     {[]int{1}, nil, []int{3, 4}},
		"whole torrent":                   {[]int{0, 1, 2, 3}, nil, []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSelFixture(t, tc.selected...)
			for _, i := range tc.cached {
				selWrite(t, f.cached(i), f.content[i])
			}
			tor := f.activate(t)
			wantPieces(t, "seed", tor, tc.want...)

			leech, _ := f.peer(t, false)
			leech.DownloadAll()
			leech.AddClientPeer(f.s.Client())
			wantPieces(t, "peer", leech, tc.want...)
			f.wantSelectedUntouched(t)
		})
	}
}

// Data left in the cache as an unfinished .part is not seeded either, and
// playing the file uses it instead of downloading it again.
func TestSeedSelection_PlaysFromTheCacheAndHidesAgain(t *testing.T) {
	for name, suffix := range map[string]string{"finished": "", "part file": ".part"} {
		t.Run(name, func(t *testing.T) {
			f := newSelFixture(t, 1)
			selWrite(t, f.cached(2)+suffix, f.content[2])
			selWrite(t, f.cached(3)+suffix, f.content[3])
			tor := f.activate(t)
			wantPieces(t, "seed", tor, 3, 4)

			for round := range 2 { // nobody else has the data: only the cache can serve it
				r := f.play(t, 2)
				f.s.gcTick(time.Now().Add(time.Hour))
				// 7 is shared with d, whose data is in the cache as well.
				wantPieces(t, "seed while playing", tor, 3, 4, 5, 6, 7)
				_ = r.Close()
				f.wantHidden(t, "seed after playing", tor, 3, 4)
				for i := range tor.NumPieces() {
					if p := tor.PieceState(i).Priority; p != types.PiecePriorityNone {
						t.Fatalf("round %d: piece %d still wanted (%v) after playing", round, i, p)
					}
				}
			}
			leech, _ := f.peer(t, false)
			leech.DownloadAll()
			leech.AddClientPeer(f.s.Client())
			wantPieces(t, "peer", leech, 3, 4)
			f.wantSelectedUntouched(t)
		})
	}
}

// A file that is not on disk plays from the swarm to its last byte, border
// piece included, without writing into the selected neighbour.
func TestSeedSelection_PlaysAnUnselectedFileFromTheSwarm(t *testing.T) {
	f := newSelFixture(t, 1)
	tor := f.activate(t)
	wantPieces(t, "seed", tor, 3, 4)
	_, full := f.peer(t, true)
	tor.AddClientPeer(full)

	r := f.play(t, 0)
	wantPieces(t, "seed while playing", tor, 0, 1, 2, 3, 4)
	_ = r.Close()

	// 2 is shared with the selected file: complete now, so it is seeded.
	f.wantHidden(t, "seed after playing", tor, 2, 3, 4)
	f.wantSelectedUntouched(t)
}

// Playing the start of a file during a seed leaves partial data in the cache.
// Once the selection is gone the default storage takes over, and it trusts a
// file with the final name and size: it must not offer the holes as data.
func TestSeedSelection_PartialCacheIsNotMistakenForAWholeFile(t *testing.T) {
	f := newSelFixture(t, 1)
	tor := f.activate(t)
	_, full := f.peer(t, true)
	tor.AddClientPeer(full)
	// Piece 8 only, as if the player stopped early.
	tor.Piece(8).SetPriority(types.PiecePriorityNow)
	for deadline := time.Now().Add(10 * time.Second); !tor.PieceState(8).Complete; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("piece 8 never arrived")
		}
	}
	if err := f.s.drop(f.hash, true); err != nil {
		t.Fatal(err)
	}
	f.layout = nil
	if err := os.RemoveAll(f.bulk); err != nil {
		t.Fatal(err)
	}

	tor = f.activate(t)
	if err := tor.VerifyDataContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantPieces(t, "default storage", tor, 8)
}

// A file the user starts downloading next to a seed is wanted: it stays shown,
// and what the cache has of it is not downloaded again.
func TestSeedSelection_ADownloadedFileIsNotHidden(t *testing.T) {
	later := func() time.Time { return time.Now().Add(time.Hour) }
	for name, want := range map[string]func(*testing.T, *selFixture, *torrent.Torrent){
		"download worker": func(t *testing.T, f *selFixture, tor *torrent.Torrent) {
			if err := f.s.VerifyFile(t.Context(), f.hash, 2); err != nil {
				t.Fatal(err)
			}
			tor.Files()[2].Download()
		},
		"file priority": func(t *testing.T, f *selFixture, tor *torrent.Torrent) {
			if err := f.s.SetFilePriority(f.hash, 2, "high"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSelFixture(t, 1)
			selWrite(t, f.cached(2), f.content[2])
			selWrite(t, f.cached(3), f.content[3])
			tor := f.activate(t)
			r := f.play(t, 2)
			wantPieces(t, "seed while playing", tor, 3, 4, 5, 6, 7)
			_ = r.Close()
			f.wantHidden(t, "seed", tor, 3, 4)

			want(t, f, tor)
			f.s.gcTick(later())
			// No peer has the data: it can only come from the cache.
			wantPieces(t, "download", tor, 3, 4, 5, 6, 7)

			if err := f.s.SetFilePriority(f.hash, 2, "none"); err != nil {
				t.Fatal(err)
			}
			f.wantHidden(t, "download removed", tor, 3, 4)
		})
	}
	t.Run("whole torrent", func(t *testing.T) {
		f := newSelFixture(t, 1)
		selWrite(t, f.cached(2), f.content[2])
		tor := f.activate(t)
		if err := f.s.VerifyTorrent(t.Context(), f.hash); err != nil {
			t.Fatal(err)
		}
		f.s.SetWholeWanted(f.hash, true)
		f.wantHidden(t, "download", tor, 3, 4, 5, 6)
	})
}

// Readers come and go while the tick hides pieces: whoever holds a reader can
// always read, and nothing stays shown at the end.
func TestSeedSelection_PlayersRaceTheTick(t *testing.T) {
	f := newSelFixture(t, 1)
	selWrite(t, f.cached(2), f.content[2])
	selWrite(t, f.cached(3), f.content[3])
	tor := f.activate(t)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			for range 5 {
				r, _, err := f.s.FileReader(f.hash, 2+i%2)
				if err != nil {
					t.Error(err)
					return
				}
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				r.(*trackingReader).SetContext(ctx)
				b, err := io.ReadAll(r)
				cancel()
				if err != nil || !bytes.Equal(b, f.content[2+i%2]) {
					t.Errorf("player %d read %d bytes: %v", i, len(b), err)
				}
				_ = r.Close()
			}
		})
	}
	players := make(chan struct{})
	go func() { wg.Wait(); close(players) }()
	for running := true; running; {
		select {
		case <-players:
			running = false
		case <-time.After(time.Millisecond):
			f.s.hideUnselected(time.Now().Add(time.Hour))
		}
	}
	// Each player's own check of the file may still be finishing: tick until
	// nothing turns up any more.
	for quiet, deadline := 0, time.Now().Add(10*time.Second); quiet < 20 && time.Now().Before(deadline); quiet++ {
		time.Sleep(20 * time.Millisecond)
		if len(selPieces(tor)) != 2 {
			quiet = 0
		}
		f.s.hideUnselected(time.Now().Add(time.Hour))
	}
	wantPieces(t, "seed", tor, 3, 4)
}
