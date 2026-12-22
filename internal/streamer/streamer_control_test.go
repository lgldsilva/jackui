package streamer

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/types"
)

const ctlPiece = 1 << 14

// ctlStreamer is a Streamer over a client that talks to nobody, tuned by the
// same applyPeerTuning call New uses.
func ctlStreamer(t *testing.T, cfg Config) *Streamer {
	t.Helper()
	tcfg := torrent.NewDefaultClientConfig()
	tcfg.DataDir = t.TempDir()
	tcfg.NoDHT, tcfg.DisableTrackers, tcfg.DisableTCP, tcfg.DisableUTP = true, true, true, true
	tcfg.ListenPort = 0
	applyPeerTuning(tcfg, cfg)
	cl, err := torrent.NewClient(tcfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { cl.Close() })
	s := NewForTesting()
	cfg.DataDir, cfg.MetadataWait = tcfg.DataDir, 5*time.Second
	s.client, s.cfg = cl, cfg
	return s
}

// ctlAdd adds a pack of three files, 4 pieces each, with no data on disk. It is
// private so the add never touches the public fallback trackers.
func ctlAdd(t *testing.T, s *Streamer, name string) *torrent.Torrent {
	t.Helper()
	private := true
	info := metainfo.Info{Name: name, PieceLength: ctlPiece, Private: &private}
	for _, f := range []string{"a.mkv", "b.mkv", "c.mkv"} {
		info.Files = append(info.Files, metainfo.FileInfo{Path: []string{f}, Length: 4 * ctlPiece})
	}
	hash := metainfo.HashBytes(bytes.Repeat([]byte("z"), ctlPiece))
	info.Pieces = bytes.Repeat(hash[:], 12)
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatalf("marshal info: %v", err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: raw}
	if _, err := s.AddMetainfo(context.Background(), mi); err != nil {
		t.Fatalf("AddMetainfo: %v", err)
	}
	tor, ok := s.client.Torrent(mi.HashInfoBytes())
	if !ok {
		t.Fatal("torrent not in the client")
	}
	// A piece reports priority None until its initial hash check is over.
	deadline := time.Now().Add(5 * time.Second)
	for i := 0; i < tor.NumPieces(); {
		if st := tor.PieceState(i); st.Ok && !st.Checking {
			i++
			continue
		}
		if time.Now().After(deadline) {
			t.Fatalf("piece %d never settled: %+v", i, tor.PieceState(i))
		}
		time.Sleep(time.Millisecond)
	}
	return tor
}

func ctlWantPrios(t *testing.T, tor *torrent.Torrent, want ...types.PiecePriority) {
	t.Helper()
	for i, f := range tor.Files() {
		if got := f.Priority(); got != want[i] {
			t.Errorf("file %d priority = %v, want %v", i, got, want[i])
		}
	}
}

func ctlSetPriority(t *testing.T, s *Streamer, tor *torrent.Torrent, label string) {
	t.Helper()
	if err := s.SetPriority(tor.InfoHash(), label); err != nil {
		t.Fatalf("SetPriority(%q): %v", label, err)
	}
}

func TestSetPriority_LeavesUnselectedFilesAlone(t *testing.T) {
	s := ctlStreamer(t, Config{})
	tor := ctlAdd(t, s, "subset")
	tor.Files()[1].Download()
	for label, want := range map[string]types.PiecePriority{
		"high": types.PiecePriorityNow, "low": types.PiecePriorityNormal, "normal": types.PiecePriorityHigh,
	} {
		ctlSetPriority(t, s, tor, label)
		ctlWantPrios(t, tor, types.PiecePriorityNone, want, types.PiecePriorityNone)
	}
}

// The web Manager offers the control on a stream-only torrent too: nothing is
// selected there, and the playhead's own piece window must survive.
func TestSetPriority_StreamOnlyTorrentSelectsNothing(t *testing.T) {
	s := ctlStreamer(t, Config{})
	tor := ctlAdd(t, s, "stream-only")
	r := &trackingReader{
		Reader: tor.Files()[0].NewReader(), streamer: s, hash: tor.InfoHash(),
		file: tor.Files()[0], window: ctlPiece,
	}
	defer func() { _ = r.Reader.Close() }()
	r.applyWindow(0)

	for _, label := range []string{"high", "low"} {
		ctlSetPriority(t, s, tor, label)
		ctlWantPrios(t, tor, types.PiecePriorityNone, types.PiecePriorityNone, types.PiecePriorityNone)
		if got := tor.Piece(0).State().Priority; got != types.PiecePriorityNow {
			t.Errorf("%s: playhead piece priority = %v, want Now", label, got)
		}
		if got := tor.Piece(4).State().Priority; got != types.PiecePriorityNone {
			t.Errorf("%s: unselected sibling's piece priority = %v, want None", label, got)
		}
	}
}

// Lowering a torrent that is downloaded AND watched must not pull the
// playhead's pieces down with it.
func TestSetPriority_KeepsPlayheadOfASelectedFile(t *testing.T) {
	s := ctlStreamer(t, Config{})
	tor := ctlAdd(t, s, "watched")
	f := tor.Files()[0]
	f.Download()
	r := &trackingReader{Reader: f.NewReader(), streamer: s, hash: tor.InfoHash(), file: f, window: ctlPiece}
	defer func() { _ = r.Reader.Close() }()
	r.applyWindow(0)

	ctlSetPriority(t, s, tor, "low")
	if got := tor.Piece(0).State().Priority; got != types.PiecePriorityNow {
		t.Errorf("playhead piece priority = %v, want Now", got)
	}
}

func TestResume_RestoresConfiguredConns(t *testing.T) {
	resume := map[string]func(*Streamer, metainfo.Hash) error{
		"Resume":    (*Streamer).Resume,
		"ResumeAll": func(s *Streamer, _ metainfo.Hash) error { s.ResumeAll(); return nil },
	}
	for name, do := range resume {
		for _, configured := range []int{0, 120} {
			s := ctlStreamer(t, Config{MaxConnsPerTorrent: configured})
			tor := ctlAdd(t, s, "resumed")
			if err := s.Pause(tor.InfoHash()); err != nil {
				t.Fatalf("Pause: %v", err)
			}
			if err := do(s, tor.InfoHash()); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			// SetMaxEstablishedConns returns the limit it replaces.
			got := tor.SetMaxEstablishedConns(1)
			fresh := ctlAdd(t, s, "fresh").SetMaxEstablishedConns(1)
			if got != fresh {
				t.Errorf("%s with configured=%d: resumed at %d conns, a fresh add gets %d", name, configured, got, fresh)
			}
			if configured > 0 && got != configured {
				t.Errorf("%s: resumed at %d conns, want the configured %d", name, got, configured)
			}
		}
	}
}

// The limit is read when the torrent resumes, not remembered from the pause.
func TestResume_UsesLimitChangedWhilePaused(t *testing.T) {
	s := ctlStreamer(t, Config{MaxConnsPerTorrent: 120})
	tor := ctlAdd(t, s, "changed")
	if err := s.Pause(tor.InfoHash()); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	s.mu.Lock()
	s.cfg.MaxConnsPerTorrent = 30
	s.mu.Unlock()
	if err := s.Resume(tor.InfoHash()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := tor.SetMaxEstablishedConns(1); got != 30 {
		t.Errorf("resumed at %d conns, want 30", got)
	}
}

func TestSetPriority_WholeTorrent(t *testing.T) {
	s := ctlStreamer(t, Config{})
	tor := ctlAdd(t, s, "whole")
	tor.DownloadAll()
	s.SetWholeWanted(tor.InfoHash(), true)
	ctlSetPriority(t, s, tor, "high")
	now := types.PiecePriorityNow
	ctlWantPrios(t, tor, now, now, now)
	if got := tor.PieceState(11).Priority; got != now {
		t.Errorf("last piece priority = %v, want Now", got)
	}

	// Once nobody wants it as a whole, the label must not select files again.
	tor.CancelPieces(0, tor.NumPieces())
	for _, f := range tor.Files() {
		f.SetPriority(types.PiecePriorityNone)
	}
	s.SetWholeWanted(tor.InfoHash(), false)
	ctlSetPriority(t, s, tor, "high")
	ctlWantPrios(t, tor, types.PiecePriorityNone, types.PiecePriorityNone, types.PiecePriorityNone)

	s.SetWholeWanted(metainfo.Hash{}, true) // unknown torrent: no-op
}

func TestSetPriority_RefusesNone(t *testing.T) {
	s := ctlStreamer(t, Config{})
	tor := ctlAdd(t, s, "none")
	tor.Files()[0].Download()
	if err := s.SetPriority(tor.InfoHash(), "none"); err == nil {
		t.Error("a torrent-wide none must be refused")
	}
	ctlWantPrios(t, tor, types.PiecePriorityNormal, types.PiecePriorityNone, types.PiecePriorityNone)
}
