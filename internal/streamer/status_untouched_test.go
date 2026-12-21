package streamer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// statusUntouchedLastAccess reads the entry's lastAccess (helper for the
// "must not count as use" assertions below).
func statusUntouchedLastAccess(t *testing.T, s *Streamer, h metainfo.Hash) time.Time {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.active[h]
	if !ok {
		t.Fatal("fixture: torrent not active")
	}
	return e.lastAccess
}

func TestStatusUntouched_MissReturnsFalse(t *testing.T) {
	// Zero-value Streamer: nil active map must answer "not active", not panic.
	var empty Streamer
	if status, ok := empty.StatusUntouched(metainfo.Hash{0x1}); ok || status != "" {
		t.Errorf("nil-map miss = (%q, %v), want (\"\", false)", status, ok)
	}

	s := NewForTesting()
	if status, ok := s.StatusUntouched(metainfo.Hash{0x2}); ok || status != "" {
		t.Errorf("empty miss = (%q, %v), want (\"\", false)", status, ok)
	}
}

// The one contract the whole function exists for: the labels parity with
// ActiveList AND the untouched semantics — lastAccess never moves, no matter
// how often the manager polls.
func TestStatusUntouched_LabelsMatchActiveListAndDoNotTouchAccess(t *testing.T) {
	s := NewForTesting()
	oldAccess := time.Now().Add(-2 * time.Hour)
	hash, cleanup := s.SeedActiveForTesting("status-parity.bin", oldAccess)
	t.Cleanup(cleanup)

	status, ok := s.StatusUntouched(hash)
	if !ok {
		t.Fatal("active torrent answered ok=false")
	}
	// SeedActiveForTesting is info-complete with no verified bytes: the
	// ActiveList label for the same shape is "downloading".
	if status != "downloading" {
		t.Fatalf("StatusUntouched = %q, want downloading", status)
	}

	// Parity: the ActiveList row for the same hash must show the same label —
	// the manager's monitoring read never disagrees with the UI list.
	for _, info := range s.ActiveList() {
		if info.InfoHash == hash.HexString() && info.Status != status {
			t.Fatalf("status parity broken: StatusUntouched=%q ActiveList=%q", status, info.Status)
		}
	}

	// Untouched: a monitoring read must not refresh lastAccess (the idle
	// reaper would otherwise pin a torrent nobody watches).
	before := statusUntouchedLastAccess(t, s, hash)
	for i := 0; i < 3; i++ {
		if _, ok := s.StatusUntouched(hash); !ok {
			t.Fatal("torrent vanished across repeated untouched reads")
		}
	}
	if after := statusUntouchedLastAccess(t, s, hash); !after.Equal(before) {
		t.Fatalf("StatusUntouched moved lastAccess: %v -> %v", before, after)
	}

	// Paused: the soft-pause flag wins before any swarm/file probing, so a
	// paused torrent reports "paused" to the manager too.
	s.mu.Lock()
	s.active[hash].paused = true
	s.mu.Unlock()
	if status, ok := s.StatusUntouched(hash); !ok || status != "paused" {
		t.Fatalf("paused StatusUntouched = (%q, %v), want (paused, true)", status, ok)
	}
}

// A magnet-style entry (info never arrived) must report fetching-metadata
// through the untouched read — the same label ActiveList shows while the
// metadata wait runs.
func TestStatusUntouched_FetchingMetadataWithoutInfo(t *testing.T) {
	dir := t.TempDir()
	s, err := NewOfflineForTesting(dir)
	if err != nil {
		t.Fatalf("NewOfflineForTesting: %v", err)
	}
	t.Cleanup(func() { _ = s.client.Close() })

	spec := &torrent.TorrentSpec{DisplayName: "metadata-never-arrives"}
	spec.InfoHash = metainfo.HashBytes([]byte("status-untouched-magnet-only"))
	tor, _, err := s.client.AddTorrentSpec(spec)
	if err != nil {
		t.Fatalf("AddTorrentSpec: %v", err)
	}
	if tor.Info() != nil {
		t.Fatal("fixture: torrent unexpectedly has metadata")
	}
	hash := tor.InfoHash()
	oldAccess := time.Now().Add(-time.Hour)
	s.mu.Lock()
	s.active[hash] = &entry{t: tor, lastAccess: oldAccess}
	s.mu.Unlock()

	status, ok := s.StatusUntouched(hash)
	if !ok || status != "fetching-metadata" {
		t.Fatalf("no-info StatusUntouched = (%q, %v), want (fetching-metadata, true)", status, ok)
	}
	if after := statusUntouchedLastAccess(t, s, hash); !after.Equal(oldAccess) {
		t.Fatalf("lastAccess moved on no-info torrent: %v -> %v", oldAccess, after)
	}
}

// A fully-verified torrent on a NON-seeding client (NewOfflineForTesting keeps
// the anacrolix default NoUpload=true) reports "complete": BytesCompleted
// reaches Length but Seeding() is false. The seeding client (streamer New,
// Seed=true/NoUpload=false) takes the same branch to "seeding" — the label
// decision is shared with ActiveList, so the parity check below pins it.
func TestStatusUntouched_CompleteTorrentReportsComplete(t *testing.T) {
	dir := t.TempDir()
	s, err := NewOfflineForTesting(dir)
	if err != nil {
		t.Fatalf("NewOfflineForTesting: %v", err)
	}
	t.Cleanup(func() { _ = s.client.Close() })

	const piece = 1 << 14
	data := bytes.Repeat([]byte("z"), piece)
	pieceHash := metainfo.HashBytes(data)
	info := metainfo.Info{
		Name:        "untouched-complete.bin",
		PieceLength: piece,
		Length:      piece,
		Pieces:      pieceHash[:],
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatalf("bencode.Marshal: %v", err)
	}
	// Data on disk BEFORE add, then verified: BytesCompleted reaches Length.
	if err := os.WriteFile(filepath.Join(dir, "untouched-complete.bin"), data, 0o600); err != nil {
		t.Fatalf("write fixture data: %v", err)
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(&metainfo.MetaInfo{InfoBytes: infoBytes})
	if err != nil {
		t.Fatalf("TorrentSpecFromMetaInfoErr: %v", err)
	}
	tor, _, err := s.client.AddTorrentSpec(spec)
	if err != nil {
		t.Fatalf("AddTorrentSpec: %v", err)
	}
	<-tor.GotInfo()
	if err := tor.VerifyDataContext(context.Background()); err != nil {
		t.Fatalf("VerifyDataContext: %v", err)
	}

	hash := tor.InfoHash()
	oldAccess := time.Now().Add(-30 * time.Minute)
	s.mu.Lock()
	s.active[hash] = &entry{t: tor, lastAccess: oldAccess}
	s.mu.Unlock()

	status, ok := s.StatusUntouched(hash)
	if !ok {
		t.Fatal("complete torrent answered ok=false")
	}
	if status != "complete" {
		t.Fatalf("complete, non-seeding client: StatusUntouched = %q, want complete", status)
	}
	// Deterministic parity: the single active torrent's ActiveList row must
	// exist (no silent pass on a missing row) and carry the same label.
	rows := s.ActiveList()
	if len(rows) != 1 || rows[0].InfoHash != hash.HexString() {
		t.Fatalf("fixture: want exactly one active row for %s, got %d rows", hash.HexString(), len(rows))
	}
	if rows[0].Status != status {
		t.Fatalf("parity broken: StatusUntouched=%q ActiveList=%q", status, rows[0].Status)
	}
	if after := statusUntouchedLastAccess(t, s, hash); !after.Equal(oldAccess) {
		t.Fatalf("lastAccess moved while seeding: %v -> %v", oldAccess, after)
	}
}
