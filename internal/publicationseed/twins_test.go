package publicationseed

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// Only a whole pack its owner still seeds may run its replacement .torrent.
func TestTickRunsTheTwinsOfLiveSeedsOnly(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*fakeIntents)
		want   bool
	}{
		"seeding":        {func(*fakeIntents) {}, true},
		"file archived":  {func(in *fakeIntents) { in.links[0].Archived = true }, false},
		"file withdrawn": {func(in *fakeIntents) { in.links[0].Requested = false }, false},
		"grant lost":     {func(in *fakeIntents) { in.links[0].NoGrant = true }, false},
	} {
		t.Run(name, func(t *testing.T) {
			r, in, _, sd := linkedPack(t)
			sd.relocated[hashOf(t)] = true
			tc.change(in)
			owner := in.links[0].OwnerID
			r.Tick(context.Background())
			r.wg.Wait()
			want := map[metainfo.Hash][]int64{}
			if tc.want {
				want[hashOf(t)] = []int64{owner}
			}
			if len(sd.twins) != 1 || !reflect.DeepEqual(sd.twins[0], want) {
				t.Errorf("twins = %v, want %v", sd.twins, want)
			}
		})
	}
}

func twinSeeder(t *testing.T) (*streamer.Streamer, string) {
	t.Helper()
	tracker := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(tracker.Close)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	s, err := streamer.New(streamer.Config{DataDir: t.TempDir(), ListenPort: port, TrustedFetchAddrs: []string{strings.TrimPrefix(tracker.URL, "http://")}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	s.SetSeedTrackers([]string{"127.0.0.1"})
	return s, tracker.URL + "/announce"
}

func linkedTwin(t *testing.T, r *Reconciler, in *fakeIntents, dl *fakeDownloads) (*streamer.Streamer, metainfo.Hash, metainfo.Hash) {
	t.Helper()
	s, announce := twinSeeder(t)
	r.Seeder = s
	info := metainfo.Info{PieceLength: 16}
	if err := info.BuildFromFilePath(filepath.Dir(dl.rows[10].FilePath)); err != nil {
		t.Fatal(err)
	}
	issue := func() *metainfo.MetaInfo {
		raw, err := bencode.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		return &metainfo.MetaInfo{InfoBytes: raw, Announce: announce}
	}
	mi := issue()
	old := mi.HashInfoBytes()
	layout := map[int]string{}
	for i := range in.links {
		in.links[i].SourcePath = "swarm/" + old.HexString() + "/" + strconv.Itoa(i)
		dl.rows[10+i].InfoHash = old.HexString()
		layout[i] = dl.rows[10+i].FilePath
	}
	s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string { return layout })
	if err := s.SaveMetainfo(mi); err != nil {
		t.Fatal(err)
	}
	if !s.StartLocalSeed(old, -2, func() bool { return true }) {
		t.Fatal("seed did not start")
	}
	if err := s.ActiveTorrent(old).Piece(0).VerifyDataContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	info.Source = "reissued"
	next := issue()
	if _, err := s.SaveReplacement(old, in.links[0].OwnerID, next); err != nil {
		t.Fatal(err)
	}
	return s, old, next.HashInfoBytes()
}

func openTwin(t *testing.T, r *Reconciler, s *streamer.Streamer, old metainfo.Hash) {
	t.Helper()
	tick(r)
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if s.ReplacementStatus(old, 5) == "seeding" {
			return
		}
	}
	t.Fatal("N did not open")
}

func TestTickWithdrawsTwinOnMissingFileWithoutPeerRead(t *testing.T) {
	r, in, dl, _ := linkedPack(t)
	s, old, next := linkedTwin(t, r, in, dl)
	seed := s.ActiveTorrent(old)
	openTwin(t, r, s, old)
	twin, _ := s.Client().Torrent(next)
	dl.vanished[11] = 1
	tick(r)
	if got, _ := s.Client().Torrent(next); got != twin {
		t.Fatal("transient row miss withdrew N")
	}
	path := dl.rows[11].FilePath
	if err := os.Rename(path, path+".gone"); err != nil {
		t.Fatal(err)
	}
	tick(r)
	if _, ok := s.Client().Torrent(next); ok || in.errsSnapshot()["pub-1"] != errMountUnavailable.Error() {
		t.Fatal("missing file did not withdraw N on this tick")
	}
	if err := os.Rename(path+".gone", path); err != nil {
		t.Fatal(err)
	}
	openTwin(t, r, s, old)
	if s.ActiveTorrent(old) != seed || seed.BytesMissing() != 0 || !s.IsSeedPinned(old) {
		t.Fatal("changed S")
	}
}

// Owner 5 saved N, but the older rows of owner 4 supplied S's layout.
func addSecondCopy(t *testing.T, in *fakeIntents, dl *fakeDownloads) {
	t.Helper()
	root := packRoot(t, map[string]int{"a.mkv": 3, "b.mkv": 4, "c.srt": 2})
	for i, link := range in.links {
		row := *dl.rows[10+i]
		in.links[i].OwnerID, dl.rows[10+i].UserID = 4, 4
		row.ID, row.FilePath = 20+i, filepath.Join(root, packFiles[i].name)
		dl.rows[row.ID] = &row
		link.IntentID, link.DownloadID = "second-"+link.IntentID, int64(row.ID)
		in.links = append(in.links, link)
	}
}

func TestTickWithdrawsTwinAfterLayoutOwnerLeaves(t *testing.T) {
	r, in, dl, _ := linkedPack(t)
	s, old, next := linkedTwin(t, r, in, dl)
	addSecondCopy(t, in, dl)
	seed, path := s.ActiveTorrent(old), dl.rows[10].FilePath
	openTwin(t, r, s, old)
	for i := range packFiles {
		in.links[i].Requested = false
		delete(in.cands, in.links[i].IntentID)
	}
	tick(r)
	if _, ok := s.Client().Torrent(next); !ok || len(in.links) != len(packFiles) || dl.rows[10] != nil {
		t.Fatal("withdrawing the layout owner should leave N running for the other owner")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		tick(r)
		if _, ok := s.Client().Torrent(next); ok || s.ActiveTorrent(old) != seed || !s.IsSeedPinned(old) {
			t.Fatalf("tick %d: missing unlinked layout file must close only N", i+1)
		}
	}
}

func TestTickKeepsTwinOnMissingSecondaryCopy(t *testing.T) {
	r, in, dl, _ := linkedPack(t)
	s, old, next := linkedTwin(t, r, in, dl)
	addSecondCopy(t, in, dl)
	openTwin(t, r, s, old)
	twin, _ := s.Client().Torrent(next)
	if err := os.Remove(dl.rows[21].FilePath); err != nil {
		t.Fatal(err)
	}
	tick(r)
	if got, _ := s.Client().Torrent(next); got != twin || in.errsSnapshot()["second-pub-1"] != errMountUnavailable.Error() {
		t.Fatal("only the secondary link should report the missing copy")
	}
}

func TestTickWithdrawsTwinBeforeLaterStatReturns(t *testing.T) {
	r, in, dl, _ := linkedPack(t)
	s, old, next := linkedTwin(t, r, in, dl)
	openTwin(t, r, s, old)
	if err := os.Remove(dl.rows[10].FilePath); err != nil {
		t.Fatal(err)
	}
	blocked, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	r.fs = boundedfs.NewWith(5*time.Second, os.Stat, func(path string) (os.FileInfo, error) {
		if path == dl.rows[11].FilePath {
			close(blocked)
			<-release
		}
		return os.Lstat(path)
	})
	go func() { tick(r); close(done) }()
	defer func() { close(release); <-done }()
	select {
	case <-blocked:
		if _, ok := s.Client().Torrent(next); ok {
			t.Fatal("N still running while the next link is blocked")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not check the next link")
	}
}
