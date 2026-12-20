package streamer

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

func TestVerifyTorrent_NotActive(t *testing.T) {
	s := NewForTesting()
	if err := s.VerifyTorrent(context.Background(), metainfo.Hash{}); err == nil {
		t.Error("expected error for a torrent that isn't active")
	}
}

func TestRecheckAllFiles_NotActive(t *testing.T) {
	s := NewForTesting()
	if err := s.RecheckAllFiles(context.Background(), metainfo.Hash{}); err == nil {
		t.Error("expected error for a torrent that isn't active")
	}
}

// VerifyTorrent over an active info-complete torrent must claim every file's
// verify key (the per-process dedupe VerifyFile uses), proving each file got a
// reconciliation pass.
func TestVerifyTorrent_ClaimsEveryFile(t *testing.T) {
	dir := t.TempDir()
	s, err := newTestStreamer(t, Config{DataDir: dir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	spec := str3TorrentSpec(t)
	tor, _, err := s.client.AddTorrentSpec(spec)
	if err != nil {
		t.Fatalf("AddTorrentSpec: %v", err)
	}
	hash := tor.InfoHash()
	s.mu.Lock()
	s.active[hash] = &entry{t: tor, lastAccess: time.Now()}
	s.mu.Unlock()

	if err := s.VerifyTorrent(context.Background(), hash); err != nil {
		t.Fatalf("VerifyTorrent: %v", err)
	}
	s.verifiedMu.Lock()
	defer s.verifiedMu.Unlock()
	for i := range tor.Files() {
		key := fmt.Sprintf("%s-%d", hash.HexString(), i)
		if !s.verifiedFiles[key] {
			t.Errorf("file %d was not verified (key %q missing)", i, key)
		}
	}
}

// RecheckAllFiles re-hashes every file sequentially. After it returns, every
// file must hold a verify claim again (recheckFilePieces marks them as it completes).
func TestRecheckAllFiles_RehashesEveryFile(t *testing.T) {
	dir := t.TempDir()
	s, err := newTestStreamer(t, Config{DataDir: dir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	spec := str3TorrentSpec(t)
	tor, _, err := s.client.AddTorrentSpec(spec)
	if err != nil {
		t.Fatalf("AddTorrentSpec: %v", err)
	}
	hash := tor.InfoHash()
	s.mu.Lock()
	s.active[hash] = &entry{t: tor, lastAccess: time.Now()}
	s.mu.Unlock()

	if err := s.RecheckAllFiles(context.Background(), hash); err != nil {
		t.Fatalf("RecheckAllFiles: %v", err)
	}
	s.verifiedMu.Lock()
	defer s.verifiedMu.Unlock()
	for i := range tor.Files() {
		key := fmt.Sprintf("%s-%d", hash.HexString(), i)
		if !s.verifiedFiles[key] {
			t.Errorf("file %d was not rechecked (key %q missing)", i, key)
		}
	}
}

// VerifyTorrent and VerifyFile must not spam standard log (INFO) with per-file
// piece-verify acquired/released lines (#394 item 2), and a cancelled pass
// must roll back only its own claims.
func TestVerifyTorrent_SilentInfoLogsAndCancelRollback(t *testing.T) {
	dir := t.TempDir()
	s, err := newTestStreamer(t, Config{DataDir: dir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	spec := str3TorrentSpec(t)
	tor, _, err := s.client.AddTorrentSpec(spec)
	if err != nil {
		t.Fatalf("AddTorrentSpec: %v", err)
	}
	hash := tor.InfoHash()
	s.mu.Lock()
	s.active[hash] = &entry{t: tor, lastAccess: time.Now()}
	s.mu.Unlock()

	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(origOut)

	// Pre-claim file 0, cancel context, verify file 0 stays claimed while others roll back.
	key0 := fmt.Sprintf("%s-0", hash.HexString())
	s.verifiedMu.Lock()
	s.verifiedFiles = map[string]bool{key0: true}
	s.verifiedMu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.VerifyTorrent(ctx, hash); err == nil {
		t.Fatal("expected context cancellation error")
	}
	s.verifiedMu.Lock()
	if !s.verifiedFiles[key0] {
		s.verifiedMu.Unlock()
		t.Fatal("pre-existing claim for file 0 was dropped on cancel")
	}
	for i := 1; i < len(tor.Files()); i++ {
		if s.verifiedFiles[fmt.Sprintf("%s-%d", hash.HexString(), i)] {
			s.verifiedMu.Unlock()
			t.Fatalf("cancelled pass left file %d claimed", i)
		}
	}
	s.verifiedMu.Unlock()

	// Full pass succeeds and writes no piece-verify acquired/released INFO lines.
	if err := s.VerifyTorrent(context.Background(), hash); err != nil {
		t.Fatalf("VerifyTorrent: %v", err)
	}
	// Second pass is an instant no-op (already claimed).
	if err := s.VerifyTorrent(context.Background(), hash); err != nil {
		t.Fatalf("second VerifyTorrent: %v", err)
	}
	if strings.Contains(buf.String(), "piece-verify acquired") || strings.Contains(buf.String(), "piece-verify released") {
		t.Fatalf("unexpected INFO piece-verify logs: %s", buf.String())
	}
}
