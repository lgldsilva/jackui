package transmissionrpc

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/types"

	"github.com/lgldsilva/jackui/internal/downloads"
)

const (
	packPiece = 1 << 14
	announce  = "https://tracker.example/announce"
)

// livePack loads a private torrent of two one-piece files, without data, and
// returns it once its initial hash check is over.
func livePack(t *testing.T, f *removeFixture) *torrent.Torrent {
	t.Helper()
	private := true
	hash := metainfo.HashBytes(bytes.Repeat([]byte("z"), packPiece))
	raw, err := bencode.Marshal(metainfo.Info{
		Name: "Pack", PieceLength: packPiece, Private: &private,
		Pieces: bytes.Repeat(hash[:], 2),
		Files:  []metainfo.FileInfo{{Path: []string{"a.mkv"}, Length: packPiece}, {Path: []string{"b.mkv"}, Length: packPiece}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AddMetainfo(context.Background(), &metainfo.MetaInfo{InfoBytes: raw}); err != nil {
		t.Fatal(err)
	}
	tor, ok := f.s.Client().Torrent(metainfo.HashBytes(raw))
	if !ok {
		t.Fatal("torrent not loaded")
	}
	for i := range tor.NumPieces() {
		waitFor(t, "the initial hash check", func() bool { st := tor.PieceState(i); return st.Ok && !st.Checking })
	}
	return tor
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func packRow(t *testing.T, f *removeFixture, tor *torrent.Torrent, d downloads.Download) *downloads.Download {
	t.Helper()
	d.UserID, d.InfoHash = 1, tor.InfoHash().HexString()
	d.Magnet = "magnet:?xt=urn:btih:" + d.InfoHash
	got, err := f.st.Create(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (f *removeFixture) set(id int, args map[string]interface{}) {
	f.t.Helper()
	args["ids"] = []interface{}{float64(id)}
	f.call("torrent-set", sysIdent, args)
}

// get returns the requested fields of one row.
func (f *removeFixture) get(id int, fields ...interface{}) map[string]interface{} {
	f.t.Helper()
	r := f.call("torrent-get", sysIdent, map[string]interface{}{"ids": float64(id), "fields": fields})
	list := r.Arguments["torrents"].([]interface{})
	if len(list) != 1 {
		f.t.Fatalf("torrent-get returned %d torrents", len(list))
	}
	return list[0].(map[string]interface{})
}

func TestTorrentSet_TrackersLeaveTheCategoryAlone(t *testing.T) {
	f := newRemoveFixture(t)
	tor := livePack(t, f)
	d := packRow(t, f, tor, downloads.Download{Category: "tv", Tracker: "1337x"})
	f.set(d.ID, map[string]interface{}{"labels": []interface{}{"tv-imported"}, "trackerList": announce})

	got, err := f.st.Get(context.Background(), 1, d.ID)
	if err != nil || got.Category != "tv-imported" || got.Tracker != "1337x" {
		t.Errorf("row = category %q tracker %q (%v), want tv-imported and 1337x", got.Category, got.Tracker, err)
	}
	mi := tor.Metainfo()
	if tiers := mi.UpvertedAnnounceList(); len(tiers) != 1 || !slices.Equal(tiers[0], []string{announce}) {
		t.Errorf("trackers = %v, want only %s", tiers, announce)
	}
	if list := f.get(d.ID, "trackerList")["trackerList"]; list != announce {
		t.Errorf("trackerList = %q", list)
	}
}

// Sonarr/Radarr, after an import, write back every label they read, minus their
// category and plus the imported one: a tracker among them became the category.
func TestLabels_NeverCarryTheTracker(t *testing.T) {
	f := newRemoveFixture(t)
	d := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), Category: "tv", Tracker: "1337x"})
	got := f.get(d.ID, "labels", "trackers", "trackerList")
	if labels := got["labels"].([]string); !slices.Equal(labels, []string{"tv"}) {
		t.Errorf("labels = %v, want only the category", labels)
	}
	if trs := got["trackers"].([]interface{}); len(trs) != 0 || got["trackerList"] != "" {
		t.Errorf("an indexer name is reported as an announce URL: %v %q", trs, got["trackerList"])
	}
	byURL := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('b'), Tracker: announce})
	if got := f.get(byURL.ID, "trackerList")["trackerList"]; got != announce {
		t.Errorf("trackerList = %q, want the row's announce URL", got)
	}
}

func TestVerify_ChecksWhatTheRowDownloads(t *testing.T) {
	for name, tc := range map[string]struct{ index, pieces int }{
		"whole torrent": {downloads.FileIndexWholeTorrent, 2},
		"one file":      {1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRemoveFixture(t)
			tor := livePack(t, f)
			d := packRow(t, f, tor, downloads.Download{FileIndex: tc.index})
			for _, file := range []string{"a.mkv", "a.mkv.part", "b.mkv", "b.mkv.part"} {
				p := filepath.Join(f.data, "Pack", file)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, bytes.Repeat([]byte("z"), packPiece), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			f.call("torrent-verify", sysIdent, map[string]interface{}{"ids": float64(d.ID)})
			waitFor(t, "the verified pieces", func() bool { return tor.BytesCompleted() == int64(tc.pieces*packPiece) })
			if tc.pieces == 1 && tor.PieceState(0).Complete {
				t.Error("verified the file of another row")
			}
		})
	}
}

func TestSequentialDownload_WantsNothingNew(t *testing.T) {
	f := newRemoveFixture(t)
	tor := livePack(t, f)
	d := packRow(t, f, tor, downloads.Download{FileIndex: 1})
	tor.Files()[1].Download()
	for _, on := range []bool{true, false} {
		f.set(d.ID, map[string]interface{}{"sequentialDownload": on})
		if a, b := tor.PieceState(0).Priority, tor.PieceState(1).Priority; a != types.PiecePriorityNone || b == types.PiecePriorityNone {
			t.Errorf("sequentialDownload=%v: priorities %v/%v, want only the row's file wanted", on, a, b)
		}
		// Not even while paused, which used to report true.
		if err := f.s.Pause(tor.InfoHash()); err != nil {
			t.Fatal(err)
		}
		if got := f.get(d.ID, "sequentialDownload")["sequentialDownload"]; got != false {
			t.Errorf("sequentialDownload = %v, want false: it is not supported", got)
		}
	}
}

func TestPeerLimit_DoesNotResumeAPausedTorrent(t *testing.T) {
	set := map[string]func(f *removeFixture, d *downloads.Download, limit float64){
		"torrent-set peer-limit": func(f *removeFixture, d *downloads.Download, limit float64) {
			f.set(d.ID, map[string]interface{}{"peer-limit": limit})
		},
		"torrent-set peerLimit": func(f *removeFixture, d *downloads.Download, limit float64) {
			f.set(d.ID, map[string]interface{}{"peerLimit": limit})
		},
		"torrent-add peer-limit": func(f *removeFixture, d *downloads.Download, limit float64) {
			f.call("torrent-add", rpcIdentity{userID: 1}, map[string]interface{}{"filename": d.Magnet, "peer-limit": limit})
		},
	}
	for name, setLimit := range set {
		t.Run(name, func(t *testing.T) {
			f := newRemoveFixture(t)
			tor := livePack(t, f)
			d := packRow(t, f, tor, downloads.Download{FileIndex: downloads.FileIndexWholeTorrent})
			if err := f.s.Pause(tor.InfoHash()); err != nil {
				t.Fatal(err)
			}
			setLimit(f, d, 0) // no limit at all: ignored
			setLimit(f, d, 33)
			// SetMaxEstablishedConns returns the limit it replaces.
			if got := tor.SetMaxEstablishedConns(0); got != 0 {
				t.Errorf("paused torrent runs with %d connections", got)
			}
			got := f.get(d.ID, "peerLimit", "peer-limit", "maxConnectedPeers")
			if got["peerLimit"] != 33 || got["peer-limit"] != 33 || got["maxConnectedPeers"] != 33 {
				t.Errorf("reported limits = %v, want 33", got)
			}
			if err := f.s.Resume(tor.InfoHash()); err != nil {
				t.Fatal(err)
			}
			if got := tor.SetMaxEstablishedConns(1); got != 33 {
				t.Errorf("resumed with %d connections, want 33", got)
			}
		})
	}
}

// What JackUI cannot honour must not come back as if it were in force.
func TestUnsupportedArguments_AreNotEchoed(t *testing.T) {
	f := newRemoveFixture(t)
	d := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), Category: "tv"})
	f.set(d.ID, map[string]interface{}{
		"downloadLimit": float64(9), "downloadLimited": true, "uploadLimit": float64(9), "uploadLimited": true,
		"seedRatioLimit": float64(9), "seedRatioMode": float64(1), "seedIdleLimit": float64(9), "seedIdleMode": float64(1),
		"honorsSessionLimits": false, "trackerRemove": []interface{}{float64(0)},
	})
	got := f.get(d.ID, "downloadLimited", "uploadLimited", "seedRatioMode", "seedIdleMode", "honorsSessionLimits", "labels")
	for field, want := range map[string]interface{}{
		"downloadLimited": false, "uploadLimited": false, "seedRatioMode": 0, "seedIdleMode": 0, "honorsSessionLimits": true,
	} {
		if got[field] != want {
			t.Errorf("%s = %v, want %v", field, got[field], want)
		}
	}
	if !slices.Equal(got["labels"].([]string), []string{"tv"}) {
		t.Errorf("omitted labels changed the category: %v", got["labels"])
	}
}

// Hashing a large torrent takes minutes: the request must not wait for it. The
// data is a FIFO nobody writes to, so its hash check does not end by itself.
func TestVerify_DoesNotBlockTheRequest(t *testing.T) {
	f := newRemoveFixture(t)
	tor := livePack(t, f)
	d := packRow(t, f, tor, downloads.Download{FileIndex: downloads.FileIndexWholeTorrent})
	fifo := filepath.Join(f.data, "Pack", "a.mkv.part")
	if err := os.MkdirAll(filepath.Dir(fifo), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.h.dispatch(rpcRequest{Method: "torrent-verify", Arguments: map[string]interface{}{"ids": float64(d.ID)}}, sysIdent)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("torrent-verify waits for the hash check")
	}
	// Opening the write end releases the reader, once it is there.
	waitFor(t, "the background check to open the data", func() bool {
		w, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return false
		}
		_ = w.Close()
		return true
	})
}
