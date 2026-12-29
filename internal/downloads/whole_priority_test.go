package downloads

import (
	"context"
	"testing"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// A whole-torrent row is wanted through piece priorities only: the torrent-wide
// label must still reach its files, and stop doing so once it is archived.
func TestWholeTorrentRow_FollowsPriorityUntilArchived(t *testing.T) {
	s, err := streamer.NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatalf("NewOfflineForTesting: %v", err)
	}
	t.Cleanup(func() { s.Client().Close() })
	src := wholeSpecTorrent(t, "Pack", [][]string{{"a.bin"}, {"b.bin"}})
	mi := src.Metainfo()
	if _, err := s.AddMetainfo(context.Background(), &mi); err != nil {
		t.Fatalf("AddMetainfo: %v", err)
	}
	h := src.InfoHash()
	tor, ok := s.Client().Torrent(h)
	if !ok {
		t.Fatal("torrent not in the client")
	}
	w := &Worker{streamer: s}

	if _, whole, ok := w.initTarget(context.Background(), &Download{ID: 1, FileIndex: FileIndexWholeTorrent}, h, tor); !ok || whole == nil {
		t.Fatal("whole-torrent init failed")
	}
	if err := s.SetPriority(h, "high"); err != nil {
		t.Fatalf("SetPriority: %v", err)
	}
	for i := range tor.Files() {
		wantPrio(t, tor.Files(), i, torrent.PiecePriorityNow, "whole torrent wanted")
	}

	w.idleArchivedTorrent(h, nil)
	if err := s.SetPriority(h, "high"); err != nil {
		t.Fatalf("SetPriority after archive: %v", err)
	}
	for i := range tor.Files() {
		wantPrio(t, tor.Files(), i, torrent.PiecePriorityNone, "archived")
	}
}

func TestReleaseWholeKeepsOnlySharedSelection(t *testing.T) {
	for _, action := range []string{"archive", "remove", "pause", "pending", "another whole", "viewer", "stall", "preempt", "rotate"} {
		t.Run(action, func(t *testing.T) {
			w, tor, d := sharedWhole(t, action)
			s, h := w.streamer, tor.InfoHash()
			if err := s.SetPriority(h, "high"); err != nil {
				t.Fatal(err)
			}
			releaseWhole(t, w, d, action)
			if err := s.SetPriority(h, "high"); err != nil {
				t.Fatal(err)
			}
			if action == "viewer" {
				wantPrio(t, tor.Files(), 0, torrent.PiecePriorityNone, "viewer only")
			} else {
				wantPrio(t, tor.Files(), 0, torrent.PiecePriorityNow, "remaining file")
			}
			want := torrent.PiecePriorityNone
			if action == "another whole" || action == "pending" {
				want = torrent.PiecePriorityNow
			}
			wantPrio(t, tor.Files(), 1, want, "other file")
		})
	}
}

func sharedWhole(t *testing.T, action string) (*Worker, *torrent.Torrent, Download) {
	t.Helper()
	s, err := streamer.NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Client().Close() })
	src := wholeSpecTorrent(t, "Pack", [][]string{{"a.bin"}, {"b.bin"}})
	mi := src.Metainfo()
	if _, err := s.AddMetainfo(t.Context(), &mi); err != nil {
		t.Fatal(err)
	}
	h := src.InfoHash()
	tor, _ := s.Client().Torrent(h)
	w := &Worker{streamer: s, tracked: map[int]*trackedDL{}, arch: newArchiveState(),
		pending: map[int]context.CancelFunc{}, pendingHash: map[int]metainfo.Hash{}, removed: map[int]struct{}{}}
	d := Download{ID: 1, InfoHash: h.HexString(), FileIndex: FileIndexWholeTorrent}
	if !w.startWhole(t.Context(), d, h, tor) {
		t.Fatal("whole init failed")
	}
	w.tracked[1] = &trackedDL{id: 1, hash: h, whole: tor}
	w.tracked[2] = &trackedDL{id: 2, hash: h, file: tor.Files()[0]}
	if action == "another whole" || action == "pending" {
		d2 := d
		d2.ID = 3
		gen := w.setPendingLocked(3, d.InfoHash, func() {})
		if !w.startWhole(withInitGen(t.Context(), gen), d2, h, tor) {
			t.Fatal("second whole init failed")
		}
		if action == "another whole" {
			w.tracked[3] = &trackedDL{id: 3, hash: h, whole: tor}
			w.clearPendingLocked(3)
		}
	}
	return w, tor, d
}

func releaseWhole(t *testing.T, w *Worker, d Download, action string) {
	t.Helper()
	s, h := w.streamer, parseHash(d.InfoHash)
	switch action {
	case "preempt":
		w.preemptTeardown(d)
	case "rotate":
		w.store = transitionStore(t)
		if _, err := w.store.db.ExecContext(t.Context(), `ALTER TABLE downloads ADD COLUMN active_magnet TEXT;
			CREATE TABLE download_sources (id INTEGER, download_id INTEGER, status TEXT);
			INSERT INTO download_sources VALUES (3,1,'candidate')`); err != nil {
			t.Fatal(err)
		}
		s.AcquireViewer(h)
		if !w.activateSource(w.tracked[1], d, Source{ID: 3, Magnet: "next"}) {
			t.Fatal("rotation failed")
		}
	case "stall":
		w.store = transitionStore(t)
		if _, err := w.store.db.ExecContext(t.Context(), `ALTER TABLE downloads ADD COLUMN queued_since TEXT;
					ALTER TABLE downloads ADD COLUMN stalls INTEGER DEFAULT 0;
					UPDATE downloads SET status='downloading' WHERE id=1`); err != nil {
			t.Fatal(err)
		}
		w.demoteStalledGroup([]*trackedDL{w.tracked[1]}, QueueSettings{})
		if w.tracked[1] != nil {
			t.Fatal("stalled row still tracked")
		}
	case "viewer":
		delete(w.tracked, 2)
		s.AcquireViewer(h)
		w.dropSeed = s.DropSeed
		w.Remove(1, d.InfoHash)
	case "remove":
		w.Remove(1, d.InfoHash)
	case "pause":
		_, released := w.untrackVanished(map[int]bool{2: true}, w.hashesStillWanted([]Download{d}))
		w.reconcileReleased(released)
	default:
		w.Archive(d)
	}
}

func TestArchiveAfterRotationReleasesActiveHandle(t *testing.T) {
	for _, state := range []string{"tracked", "pending", "already quiet"} {
		t.Run(state, func(t *testing.T) {
			w, tor, d := sharedWhole(t, "archive")
			h := tor.InfoHash()
			if state == "pending" {
				delete(w.tracked, d.ID)
				gen := w.setPendingLocked(d.ID, d.InfoHash, func() {})
				if !w.startWhole(withInitGen(t.Context(), gen), d, h, tor) {
					t.Fatal("pending whole init failed")
				}
			}
			if err := w.streamer.SetPriority(h, "high"); err != nil {
				t.Fatal(err)
			}
			original := h
			original[0] ^= 1
			d.InfoHash = original.HexString() // rotation updates active_magnet only
			if state == "already quiet" {
				w.arch.quiet[original] = struct{}{}
			}
			w.Archive(d)
			wantPrio(t, tor.Files(), 0, torrent.PiecePriorityNow, "remaining file")
			wantPrio(t, tor.Files(), 1, torrent.PiecePriorityNone, "unselected after rotation")
		})
	}
}
