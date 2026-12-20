package handlers

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrentcap"
)

// Only intercept Add. Cache recovery goes through the real streamer.
type recordingStreamAdder struct {
	*streamer.Streamer
	fetchErr error
	sources  []string
}

func (s *recordingStreamAdder) Add(_ context.Context, src string) (*streamer.TorrentInfo, error) {
	s.sources = append(s.sources, src)
	if len(s.sources) == 1 {
		return nil, s.fetchErr
	}
	return &streamer.TorrentInfo{}, nil
}

func busyStreamAdder(s *streamer.Streamer) *recordingStreamAdder {
	err := fmt.Errorf("%w from example.invalid: parse: %w", streamer.ErrTorrentFetch, torrentcap.ErrBusy)
	return &recordingStreamAdder{Streamer: s, fetchErr: fmt.Errorf("resolve: %w", err)}
}

func TestAddFallbackBusyMissPreservesOriginalError(t *testing.T) {
	s := busyStreamAdder(new(streamer.Streamer))
	req := streamAddReq{Magnet: "https://example.invalid/test.torrent", InfoHash: strings.Repeat("a", 40)}
	info, used, err := addWithHashFallback(t.Context(), s, req)
	if len(s.sources) != 1 || s.sources[0] != req.Magnet || err != s.fetchErr || info != nil || used != "" {
		t.Fatalf("busy cache miss must not try a magnet: sources=%q used=%q info=%v err=%v", s.sources, used, info, err)
	}
}

func TestAddFallbackBusyReusesDiskAndActiveTorrent(t *testing.T) {
	real, dir := realStreamerEnv(t)
	defer real.Close()
	hash := seedCachedMetainfo(t, dir)
	req := streamAddReq{Magnet: "https://example.invalid/test.torrent", InfoHash: " " + strings.ToUpper(hash.HexString()) + " "}
	for _, source := range []string{"disk", "active"} {
		if source == "active" {
			if err := os.Remove(real.MetainfoPath(hash)); err != nil {
				t.Fatal(err)
			}
		}
		s := busyStreamAdder(real)
		info, used, err := addWithHashFallback(t.Context(), s, req)
		if err != nil || info == nil || info.InfoHash != hash.HexString() || used != btihMagnetPrefix+hash.HexString() || len(s.sources) != 1 {
			t.Fatalf("busy with %s metadata: sources=%q used=%q info=%v err=%v", source, s.sources, used, info, err)
		}
	}
}

func TestAddFallbackOrdinaryFetchFailureStillTriesMagnet(t *testing.T) {
	s := &recordingStreamAdder{fetchErr: fmt.Errorf("%w: HTTP 404", streamer.ErrTorrentFetch)}
	req := streamAddReq{Magnet: "https://example.invalid/test.torrent", InfoHash: strings.Repeat("a", 40)}
	_, used, err := addWithHashFallback(t.Context(), s, req)
	if err != nil || len(s.sources) != 2 || used != btihMagnetPrefix+req.InfoHash || s.sources[1] != used {
		t.Fatalf("ordinary fallback: sources=%q used=%q err=%v", s.sources, used, err)
	}
}
