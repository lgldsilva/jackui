package handlers

import (
	"fmt"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrenttotals"
)

func TestDownloadsDetails_General(t *testing.T) {
	store := newDownloadsStore(t)
	s, err := streamer.NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	mi := detailsTorrent(t)
	hash := mi.HashInfoBytes().HexString()
	if _, err := s.AddMetainfo(t.Context(), mi); err != nil {
		t.Fatal(err)
	}
	s.SetRateLimits(1000, 0)
	d := newStatsRow(t, store, hash, 0)
	totals := &fakeTotals{out: map[torrenttotals.Asked]torrenttotals.Totals{{InfoHash: hash}: {Downloaded: 1000, Uploaded: 300, ActiveSeconds: 30, SeedingSeconds: 10}}}
	details := DownloadsDetails(store, s, totals)

	type answer struct {
		Stats   downloads.TorrentStats
		General torrentGeneral
		Torrent struct{ Trackers []string }
	}
	var got answer
	url := fmt.Sprintf("/d/%d", d.ID)
	getJSON(t, details, "/d/:id", url, &got)
	g := got.General
	if g.Pieces == nil || g.Pieces.Count != 1 || g.Pieces.Size != 16384 || g.Pieces.Have == nil || *g.Pieces.Have != 0 {
		t.Errorf("pieces = %+v", g.Pieces)
	}
	if g.Comment != "hello" || g.CreatedBy != "me" || g.CreatedAt == nil || g.HashV1 != hash || g.HashV2 != "" {
		t.Errorf("general = %+v", g)
	}
	if g.Wasted == nil || g.Connections == nil || g.Connections.Max <= 0 || *g.RateLimits != (nodeRateLimits{Down: 1000}) {
		t.Errorf("transfer = %+v %+v %+v", g.Wasted, g.Connections, g.RateLimits)
	}
	if g.AvgDownRate == nil || *g.AvgDownRate != 50 || g.AvgUpRate == nil || *g.AvgUpRate != 10 {
		t.Errorf("averages = %v %v, want 1000/20 and 300/30", g.AvgDownRate, g.AvgUpRate)
	}
	if got.Stats.AddedAt == nil || got.Stats.Private == nil || !*got.Stats.Private {
		t.Errorf("stats = %+v", got.Stats)
	}
	if strings.Join(got.Torrent.Trackers, " ") != "https://tracker.example" {
		t.Errorf("trackers = %v, want origins only", got.Torrent.Trackers)
	}

	// Not loaded any more: what the .torrent says stays, the session goes.
	if err := s.DropSeed(mi.HashInfoBytes()); err != nil {
		t.Fatal(err)
	}
	var after answer
	getJSON(t, details, "/d/:id", url, &after)
	if g := after.General; g.Pieces == nil || g.Pieces.Have != nil || g.Wasted != nil || g.Connections != nil || g.Comment != "hello" {
		t.Errorf("after the drop = %+v", g)
	}
	if after.Stats.Private == nil || !*after.Stats.Private || after.Stats.ConnectedSeeds != nil {
		t.Errorf("after the drop, stats = %+v", after.Stats)
	}
}

func TestDownloadsDetails_WithoutStreamerData(t *testing.T) {
	store := newDownloadsStore(t)
	d := newStatsRow(t, store, "not-hex", 0)
	var got map[string]map[string]any
	getJSON(t, DownloadsDetails(store, streamer.NewForTesting(), nil), "/d/:id", fmt.Sprintf("/d/%d", d.ID), &got)
	if len(got["general"]) != 1 || got["general"]["rateLimits"] == nil {
		t.Errorf("general = %v, want only the node's limits", got["general"])
	}
}

func detailsTorrent(t *testing.T) *metainfo.MetaInfo {
	t.Helper()
	private := true // or the public fallback trackers would be added
	raw, err := bencode.Marshal(metainfo.Info{Name: "a.bin", Length: 3, PieceLength: 16384, Pieces: make([]byte, 20), Private: &private})
	if err != nil {
		t.Fatal(err)
	}
	return &metainfo.MetaInfo{InfoBytes: raw, Announce: "https://tracker.example/SECRET/announce",
		Comment: "hello", CreatedBy: "me", CreationDate: 1_700_000_000}
}
