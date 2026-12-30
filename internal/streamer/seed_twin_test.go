package streamer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/boundedfs"
)

const twinOwner = 7

// twinFixture is a pack seeding from its Drive folder in a real client, whose
// tracker refuses it and accepts the same files under a new info hash.
type twinFixture struct {
	packFixture
	s        *Streamer
	layout   map[int]string
	old      metainfo.Hash
	again    *metainfo.MetaInfo
	announce string

	mu       sync.Mutex
	seen     map[metainfo.Hash]int
	requests []twinRequest
}

func (f *twinFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var h metainfo.Hash
	copy(h[:], r.URL.Query().Get("info_hash"))
	f.mu.Lock()
	f.seen[h]++
	q := r.URL.Query()
	f.requests = append(f.requests, twinRequest{h, r.URL.Path, q.Get("left"), q.Get("event")})
	old := f.old
	f.mu.Unlock()
	answer := map[string]any{"interval": 1800, "peers": ""}
	if h == old {
		answer = map[string]any{"failure reason": "Torrent não registrado neste tracker. " + refusalTestKey}
	}
	_ = bencode.NewEncoder(w).Encode(answer)
}

func (f *twinFixture) announces(h metainfo.Hash) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen[h]
}

// reissue is the pack's .torrent as the tracker issued it again, changed by edit.
func (f *twinFixture) reissue(t *testing.T, edit func(*metainfo.Info)) *metainfo.MetaInfo {
	t.Helper()
	info := *f.info
	info.Files = append([]metainfo.FileInfo(nil), f.info.Files...)
	private := true
	info.Private, info.Source = &private, "tracker"
	if edit != nil {
		edit(&info)
	}
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	return &metainfo.MetaInfo{InfoBytes: raw, AnnounceList: [][]string{{f.announce}, {"http://other.test/announce"}}}
}

func newTwinFixture(t *testing.T) *twinFixture {
	t.Helper()
	f := &twinFixture{packFixture: newPackFixture(t), seen: map[metainfo.Hash]int{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.announce = srv.URL + "/announce/" + refusalTestKey
	f.old = f.mi.HashInfoBytes()
	f.mi.AnnounceList = [][]string{{f.announce}}
	f.layout = f.driveLayout(t, nil, nil)
	f.start(t, Config{DataDir: t.TempDir(), TrustedFetchAddrs: []string{strings.TrimPrefix(srv.URL, "http://")}})
	tor, _ := f.s.client.Torrent(f.old)
	if err := tor.VerifyData(); err != nil {
		t.Fatal(err)
	}
	waitComplete(tor)
	f.again = f.reissue(t, nil)
	return f
}

func (f *twinFixture) start(t *testing.T, cfg Config) {
	t.Helper()
	s, err := newTestStreamer(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	s.SetSeedTrackers([]string{"127.0.0.1"})
	s.SetFileLayoutResolver(func(h metainfo.Hash, _ []string) map[int]string {
		out := map[int]string{}
		if h == f.old { // no row is about the new hash
			for i, p := range f.layout {
				out[i] = p
			}
		}
		return out
	})
	if f.s == nil {
		if err := s.writeCachedMetainfo(f.old, f.mi); err != nil {
			t.Fatal(err)
		}
	}
	f.s = s
	if !s.StartLocalSeed(f.old, -2, func() bool { return true }) {
		t.Fatal("the pack does not seed")
	}
}

func (f *twinFixture) save(t *testing.T) {
	t.Helper()
	if undone, err := f.s.SaveReplacement(f.old, twinOwner, f.again); err != nil || undone {
		t.Fatalf("save: %v %v", undone, err)
	}
}

func (f *twinFixture) sync(owners ...int64) {
	f.s.SyncTwins(map[metainfo.Hash][]int64{f.old: owners})
	f.s.twinMu.Lock()
	job := f.s.twinJobs[f.old]
	f.s.twinMu.Unlock()
	if job != nil {
		<-job.done
	}
}

// running is the new torrent's handle, nil when it is not open.
func (f *twinFixture) running() *torrent.Torrent {
	t, _ := f.s.client.Torrent(f.again.HashInfoBytes())
	return t
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never happened: " + what)
}

// The whole point: a peer that only knows the new torrent gets the files from
// where the old one has them, and the tracker that refused the old one is told.
func TestATwinSeedsTheReissuedTorrentFromTheSameFiles(t *testing.T) {
	f := newTwinFixture(t)
	for range refusalsToReport {
		f.s.refusals.record(f.old, endpointOf(f.announce), errRefused)
	}
	if !f.s.TrackerRefused(f.old, twinOwner) {
		t.Fatal("the tracker refuses the old torrent")
	}
	f.save(t)
	f.sync(twinOwner)
	if f.running() == nil {
		t.Fatal("the new torrent does not run")
	}
	if f.s.TrackerRefused(f.old, twinOwner) {
		t.Error("the refusal of the old .torrent is still reported")
	}
	if !f.s.TrackerRefused(f.old, twinOwner+1) {
		t.Error("another owner, still on the old .torrent, is told it is fine")
	}
	eventually(t, "the new hash is announced", func() bool { return f.announces(f.again.HashInfoBytes()) > 0 })
	if got := announcesOf(f.running()); len(got) != 1 || got[0] != f.announce {
		t.Errorf("announces to %d trackers, want the seed tracker only", len(got))
	}

	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = t.TempDir()
	cfg.NoDHT, cfg.DisableTrackers, cfg.ListenPort = true, true, 0
	peer, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	got, err := peer.AddTorrent(&metainfo.MetaInfo{InfoBytes: f.again.InfoBytes})
	if err != nil {
		t.Fatal(err)
	}
	got.AddClientPeer(f.s.client)
	got.DownloadAll()
	waitComplete(got)
	if missing := got.BytesMissing(); missing != 0 {
		t.Fatalf("%d bytes never arrived", missing)
	}
	for i, file := range got.Files() {
		// Not from disk: the file loses its .part name some time later.
		r := file.NewReader()
		data, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil || !bytes.Equal(data, f.content[i]) {
			t.Errorf("file %d arrived as %q (%v)", i, data, err)
		}
	}
	want := map[int][]byte{0: f.content[0], 1: f.content[1], 2: f.content[2]}
	assertUnchanged(t, f.layout, want)
	if !f.s.IsRelocated(f.old) {
		t.Error("the old torrent stopped")
	}
	if len(f.s.ActiveList()) != 1 {
		t.Error("the twin shows up as a torrent of its own")
	}
	if f.s.loadCachedMetainfo(f.again.HashInfoBytes()) != nil {
		t.Error("the new .torrent reached the shared cache")
	}
}

// Terabytes on Drive are not read again: what the old hash proved counts. The
// files are spoiled first, so a new check would fail.
func TestATwinReadsNoFileToStart(t *testing.T) {
	f := newTwinFixture(t)
	for i, p := range f.layout {
		if err := os.WriteFile(p, make([]byte, len(f.content[i])), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.save(t)
	f.sync(twinOwner)
	tw := f.running()
	if tw == nil {
		t.Fatal("not running")
	}
	<-tw.GotInfo()
	if got := f.s.twinOf(f.old).storage.read.Load(); got != 0 {
		t.Fatalf("opening N read %d bytes", got)
	}
	if missing := tw.BytesMissing(); missing != 0 {
		t.Errorf("%d bytes would be read again", missing)
	}
}

func TestATwinRunsOnlyWhileItsSeedDoes(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner + 1)
	if f.running() != nil {
		t.Fatal("runs for a user who did not upload it")
	}
	f.sync(twinOwner)
	first := f.running()
	f.sync(twinOwner)
	if first == nil || f.running() != first {
		t.Fatal("a second pass opened it again")
	}
	f.s.watchOrphans()
	if f.s.orphanStrikes != 0 {
		t.Error("taken for a leaked handle")
	}
	f.sync() // archived, revoked or withdrawn
	if f.running() != nil {
		t.Fatal("runs after the seed was withdrawn")
	}
	f.sync(twinOwner)
	if err := f.s.DropSeed(f.old); err != nil {
		t.Fatal(err)
	}
	if f.running() != nil {
		t.Fatal("outlives its seed")
	}
	f.sync(twinOwner)
	if f.running() != nil {
		t.Fatal("runs with its seed stopped")
	}
}

// A tracker removed from the settings is announced to no more.
func TestATwinStopsWithItsTracker(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	f.s.SetSeedTrackers([]string{"elsewhere.test"})
	f.sync(twinOwner)
	if f.running() != nil {
		t.Fatal("still running")
	}
}

// Somebody who downloads the new torrent gets a torrent of their own: it must
// not read, or later move, the files on Drive.
func TestATwinGivesWayToADownloadOfTheSameTorrent(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	twin := f.running()
	own, isNew, err := f.s.addSpec(torrent.TorrentSpecFromMetaInfo(f.again))
	if err != nil || !isNew || own == twin {
		t.Fatalf("got the twin: new %v, %v", isNew, err)
	}
	f.sync(twinOwner)
	if f.running() != own || f.s.twinOf(f.old) != nil {
		t.Fatal("the twin took the download's place")
	}
	if own.BytesCompleted() != 0 {
		t.Error("the download reads the Drive files")
	}
}

func TestOnlyTheSameFilesReplaceATorrent(t *testing.T) {
	f := newTwinFixture(t)
	other := f.reissue(t, nil)
	other.AnnounceList = [][]string{{"http://other.test/announce/" + refusalTestKey}}
	for name, tc := range map[string]struct {
		mi   *metainfo.MetaInfo
		want error
	}{
		"other data":         {f.reissue(t, func(i *metainfo.Info) { i.Pieces = append([]byte{i.Pieces[0] + 1}, i.Pieces[1:]...) }), ErrReplacementMismatch},
		"other piece length": {f.reissue(t, func(i *metainfo.Info) { i.PieceLength = 32 }), ErrReplacementMismatch},
		"other file sizes":   {f.reissue(t, func(i *metainfo.Info) { i.Files[0].Length--; i.Files[1].Length++ }), ErrReplacementMismatch},
		"a file less":        {f.reissue(t, func(i *metainfo.Info) { i.Files = i.Files[:2] }), ErrReplacementMismatch},
		"no torrent":         {&metainfo.MetaInfo{InfoBytes: []byte("x")}, ErrReplacementMismatch},
		"another tracker":    {other, ErrReplacementTracker},
		"other names":        {f.reissue(t, func(i *metainfo.Info) { i.Name = "Renamed" }), nil},
	} {
		if _, err := f.s.SaveReplacement(f.old, twinOwner, tc.mi); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		} else if err != nil && strings.Contains(err.Error(), refusalTestKey) {
			t.Errorf("%s: the error carries the passkey", name)
		}
	}
	if _, err := f.s.SaveReplacement(metainfo.Hash{1}, twinOwner, f.again); !errors.Is(err, ErrReplacementNoOriginal) {
		t.Errorf("unknown original: %v", err)
	}
}

func TestAReplacementIsPrivateReplaceableAndUndone(t *testing.T) {
	logs := captureSlog(t)
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	f.save(t) // the running twin is not "already open"
	dir := filepath.Join(f.s.cfg.DataDir, replacementDir)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("saved %d files (%v)", len(entries), err)
	}
	if st, _ := entries[0].Info(); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v: the file holds a passkey", st.Mode())
	}
	if err := os.WriteFile(filepath.Join(dir, "x.y.torrent"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	first := f.again
	f.again = f.reissue(t, func(i *metainfo.Info) { i.Source = "third" })
	f.save(t)
	f.sync(twinOwner)
	if _, ok := f.s.client.Torrent(first.HashInfoBytes()); ok || f.running() == nil {
		t.Fatal("the newer .torrent did not take over")
	}

	if undone, err := f.s.SaveReplacement(f.old, twinOwner, f.mi); err != nil || !undone {
		t.Fatalf("undo: %v %v", undone, err)
	}
	f.sync(twinOwner)
	if f.running() != nil {
		t.Fatal("still running after the original came back")
	}
	if strings.Contains(logs.String(), refusalTestKey) {
		t.Error("the passkey was logged")
	}
}

func TestAnUploadIsRefusedWhileTheNewTorrentIsOpen(t *testing.T) {
	f := newTwinFixture(t)
	if _, _, err := f.s.addSpec(torrent.TorrentSpecFromMetaInfo(f.again)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveReplacement(f.old, twinOwner, f.again); !errors.Is(err, ErrReplacementActive) {
		t.Fatalf("err = %v", err)
	}
}

// A replacement spoiled on disk stops nothing else.
func TestAnUnreadableReplacementIsSkipped(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	if err := os.WriteFile(f.s.replacementPath(f.old, twinOwner), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner)
	if f.s.twinCount() != 0 || !f.s.IsRelocated(f.old) {
		t.Fatal("a spoiled file was used, or stopped the seed")
	}
	new(Streamer).SyncTwins(nil)
}

// Each owner has a replacement of their own: one who no longer seeds the pack
// does not stand in the way of the other.
func TestEveryOwnerMayReplaceTheTorrent(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	if _, err := f.s.SaveReplacement(f.old, twinOwner+1, f.again); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		owners []int64
		runs   int64
	}{{[]int64{twinOwner + 1}, twinOwner + 1}, {[]int64{twinOwner, twinOwner + 1}, twinOwner + 1}, {[]int64{twinOwner}, twinOwner}} {
		f.sync(step.owners...)
		if tw := f.s.twinOf(f.old); tw == nil || tw.from.owner != step.runs {
			t.Fatalf("owners %v: twin %v, want of %d", step.owners, tw, step.runs)
		}
	}
}

// The seed may stop, or miss files, between being looked at and the twin opening.
func TestATwinDoesNotOpenOverAStoppedOrPartialSeed(t *testing.T) {
	f := newTwinFixture(t)
	seed, layout := f.s.relocatedSeed(f.old)
	open := func(layout map[int]string) bool {
		tw := &seedTwin{ctx: context.Background(), seed: seed, tiers: f.again.UpvertedAnnounceList(), from: replacement{owner: twinOwner}}
		return f.s.openTwin(f.old, tw, f.again, layout) == "seeding"
	}
	if open(map[int]string{0: layout[0]}) {
		t.Error("opened with files missing")
	}
	if err := f.s.DropSeed(f.old); err != nil {
		t.Fatal(err)
	}
	if open(layout) || f.running() != nil {
		t.Error("opened after its seed stopped")
	}
}

// The mount or database may answer nothing for a while: the running seed already
// knows where its files are.
func TestATwinReadsWhereItsSeedDoes(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string { return nil })
	f.sync(twinOwner)
	if tw := f.running(); tw == nil || tw.BytesMissing() != 0 {
		t.Fatal("the twin lost the files of its seed")
	}
}

// Of two allowed trackers, the one that leaves the settings hears no more.
func TestATwinFollowsTheAllowedTrackers(t *testing.T) {
	f := newTwinFixture(t)
	f.s.SetSeedTrackers([]string{"127.0.0.1", "other.test"})
	f.save(t)
	f.sync(twinOwner)
	if n := len(announcesOf(f.running())); n != 2 {
		t.Fatalf("%d trackers, want 2", n)
	}
	f.s.SetSeedTrackers([]string{"127.0.0.1"})
	f.sync(twinOwner)
	if got := announcesOf(f.running()); len(got) != 1 || got[0] != f.announce {
		t.Fatalf("%d trackers, want the one still allowed", len(got))
	}
}

// A replacement that cannot run does not hold back another owner's.
func TestAnotherOwnersReplacementRunsWhenTheFirstCannot(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	if _, err := f.s.SaveReplacement(f.old, twinOwner+1, f.again); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.s.replacementPath(f.old, twinOwner), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.sync(twinOwner, twinOwner+1)
	if tw := f.s.twinOf(f.old); tw == nil || tw.from.owner != twinOwner+1 {
		t.Fatal("no twin runs")
	}
}

// While the seed is still being checked, a twin would read the same files too.
func TestATwinWaitsForItsSeedToBeChecked(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	tor, _ := f.s.client.Torrent(f.old)
	key := metainfo.PieceKey{InfoHash: f.old, Index: 0}
	if err := f.s.dlPieceCompletion.Set(key, g.None[bool]()); err != nil {
		t.Fatal(err)
	}
	tor.Piece(0).UpdateCompletion()
	f.sync(twinOwner)
	if f.running() != nil {
		t.Fatal("opened before the seed was checked")
	}
	tor.VerifyData()
	f.sync(twinOwner)
	if f.running() == nil {
		t.Fatal("does not open once it was")
	}
	db := f.s.dlPieceCompletion
	f.s.dlPieceCompletion = nil
	if f.s.verdictsKnown(tor) {
		t.Error("nothing shares the verdicts without the database")
	}
	f.s.dlPieceCompletion = db
}

// The idle reaper stops a seed nobody pins any more: its twin goes with it.
func TestTheIdleReaperTakesTheTwinToo(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	f.sync(twinOwner)
	f.s.SetSeedTrackers(nil) // unpins it and nothing else protects it
	if dropped := f.s.dropIdleTorrents(time.Now().Add(1000 * time.Hour)); len(dropped) != 1 {
		t.Fatalf("dropped %d", len(dropped))
	}
	if f.running() != nil {
		t.Fatal("the twin outlives its seed")
	}
}

// The settings may change between choosing the trackers and opening the torrent.
func TestATrackerRemovedWhileATwinOpensIsNotAnnounced(t *testing.T) {
	f := newTwinFixture(t)
	f.save(t)
	open := func(left ...string) {
		f.s.SetSeedTrackers([]string{"127.0.0.1", "other.test"})
		change := sync.OnceFunc(func() { f.s.SetSeedTrackers(left) })
		f.s.mountFS = boundedfs.NewWith(time.Second, func(path string) (os.FileInfo, error) {
			change() // after checkReplacement, before announceTwin
			return os.Stat(path)
		}, os.Lstat)
		f.sync(twinOwner)
	}
	open()
	if f.running() != nil || f.s.ReplacementStatus(f.old, twinOwner) != "invalid" {
		t.Fatal("opened with no tracker left")
	}
	open("127.0.0.1")
	tor := f.running()
	if tor == nil {
		t.Fatal("allowed tracker did not start")
	}
	if got := announcesOf(tor); len(got) != 1 || got[0] != f.announce {
		t.Fatalf("%d trackers, want the one still allowed", len(got))
	}
}
