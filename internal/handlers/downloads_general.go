package handlers

import (
	"context"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrenttotals"
)

// torrentGeneral is the part of the General tab too costly, or too rarely
// needed, for the list. As in TorrentStats, an unknown field is absent. The next
// announce is not here: the engine does not expose it.
type torrentGeneral struct {
	Pieces      *torrentPieces      `json:"pieces,omitempty"`
	Comment     string              `json:"comment,omitempty"`
	CreatedBy   string              `json:"createdBy,omitempty"`
	CreatedAt   *time.Time          `json:"createdAt,omitempty"` // of the .torrent
	HashV1      string              `json:"hashV1,omitempty"`
	HashV2      string              `json:"hashV2,omitempty"`
	Wasted      *int64              `json:"wasted,omitempty"` // this session, estimated
	Connections *torrentConnections `json:"connections,omitempty"`
	RateLimits  *nodeRateLimits     `json:"rateLimits,omitempty"`
	AvgDownRate *int64              `json:"avgDownRate,omitempty"`
	AvgUpRate   *int64              `json:"avgUpRate,omitempty"`
}

type torrentPieces struct {
	Count int   `json:"count"`
	Size  int64 `json:"size"`
	Have  *int  `json:"have,omitempty"` // only while loaded
}

type torrentConnections struct {
	Established int `json:"established"`
	Max         int `json:"max"`
}

// nodeRateLimits are the caps in force, shared by every torrent of the node
// (there is none per torrent); 0 = unlimited.
type nodeRateLimits struct {
	Down int64 `json:"down"`
	Up   int64 `json:"up"`
}

// torrentDetails returns the stats of d's torrent, as the list sends them, and
// its general data.
func torrentDetails(ctx context.Context, store *downloads.Store, s *streamer.Streamer, totals TorrentTotals, d downloads.Download) (downloads.TorrentStats, torrentGeneral) {
	var live map[string]liveStats
	if st, ok := liveStatsOf(s, d.InfoHash); ok {
		live = map[string]liveStats{d.InfoHash: st}
	}
	stats := loadTorrentStats(ctx, torrentsOf([]downloads.Download{d}), live, s, totals)[torrenttotals.Asked{UserID: d.UserID, InfoHash: d.InfoHash}]
	if added, completed, err := store.TorrentTimes(ctx, d); err == nil {
		stats.AddedAt, stats.CompletedAt = &added, completed
	}
	var g torrentGeneral
	if s != nil {
		g = generalOf(s, d.InfoHash, live[d.InfoHash].torrent)
	}
	if f, ok := factsFor(s, d.InfoHash); ok && stats.Private == nil {
		stats.Private = &f.Private
	}
	g.AvgDownRate, g.AvgUpRate = averageRates(stats)
	return stats, g
}

func factsFor(s *streamer.Streamer, infoHash string) (streamer.MetainfoFacts, bool) {
	var h metainfo.Hash
	if s == nil || h.FromHexString(infoHash) != nil {
		return streamer.MetainfoFacts{}, false
	}
	return s.MetainfoFacts(h)
}

func generalOf(s *streamer.Streamer, infoHash string, live *streamer.LiveTorrent) torrentGeneral {
	var g torrentGeneral
	down, up := s.RateLimits()
	g.RateLimits = &nodeRateLimits{Down: down, Up: up}
	if f, ok := factsFor(s, infoHash); ok {
		g.Pieces = &torrentPieces{Count: f.Pieces, Size: f.PieceSize}
		g.Comment, g.CreatedBy, g.HashV1, g.HashV2 = f.Comment, f.CreatedBy, f.HashV1, f.HashV2
		if !f.CreatedAt.IsZero() {
			g.CreatedAt = &f.CreatedAt
		}
	}
	if live == nil {
		return g
	}
	c := live.Counters
	g.Wasted = &c.Wasted
	g.Connections = &torrentConnections{Established: c.ConnectedPeers, Max: s.ConnectionLimit()}
	if g.Pieces != nil {
		g.Pieces.Have = &c.PiecesHave
	}
	return g
}

// averageRates spreads the totals over the time they were counted in: downloads
// over the time before seeding, uploads over all of it.
func averageRates(st downloads.TorrentStats) (down, up *int64) {
	if st.ActiveSeconds == nil || st.SeedingSeconds == nil {
		return nil, nil
	}
	if secs := *st.ActiveSeconds - *st.SeedingSeconds; secs > 0 {
		v := *st.TotalDownloaded / secs
		down = &v
	}
	if secs := *st.ActiveSeconds; secs > 0 {
		v := *st.TotalUploaded / secs
		up = &v
	}
	return down, up
}
