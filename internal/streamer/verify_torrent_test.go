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

	// Nil verifiedFiles + cancelled ctx with active verifyLim: acquireVerify
	// fails and the defer rolls back every claim it just made.
	s.verifiedMu.Lock()
	s.verifiedFiles = nil
	s.verifiedMu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.VerifyTorrent(ctx, hash); err == nil {
		t.Fatal("expected context cancellation error with verifyLim")
	}
	s.verifiedMu.Lock()
	if len(s.verifiedFiles) != 0 {
		s.verifiedMu.Unlock()
		t.Fatalf("cancelled pass left claims behind: %v", s.verifiedFiles)
	}
	s.verifiedMu.Unlock()

	// Cancelled ctx with nil verifyLim exercises the mid-loop ctx.Err() exit
	// and rollback path too.
	origLim := s.verifyLim
	s.verifyLim = nil
	if err := s.VerifyTorrent(ctx, hash); err == nil {
		t.Fatal("expected context cancellation error inside piece loop")
	}
	s.verifyLim = origLim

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
