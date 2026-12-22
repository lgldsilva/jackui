package handlers

import (
	"context"
	"strings"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrenttotals"
)

// TorrentTotals answers what torrents did since each asking user downloaded
// them (torrenttotals.Recorder), in one query however many are asked.
type TorrentTotals interface {
	Totals(ctx context.Context, live map[torrenttotals.Asked]torrenttotals.Live) (map[torrenttotals.Asked]torrenttotals.Totals, error)
}

// enrichTorrentStats fills torrentStats on one row of each torrent: the live
// readings the rates came from, plus one query for all the totals and one for
// all the swarm probes. No per-file walk, no stat, nothing per row.
func enrichTorrentStats(ctx context.Context, list []downloads.Download, live map[string]liveStats, s *streamer.Streamer, totals TorrentTotals) {
	stats := loadTorrentStats(ctx, torrentsOf(list), live, s, totals)
	downloads.AssignTorrentStats(list, func(userID int, infoHash string) downloads.TorrentStats {
		return stats[torrenttotals.Asked{UserID: userID, InfoHash: infoHash}]
	})
}

// torrentsOf returns each torrent once per owner. An admin's list has rows of
// everybody, each told what its owner would be.
func torrentsOf(list []downloads.Download) []torrenttotals.Asked {
	seen := map[torrenttotals.Asked]bool{}
	var out []torrenttotals.Asked
	for i := range list {
		k := torrenttotals.Asked{UserID: list[i].UserID, InfoHash: list[i].InfoHash}
		if k.InfoHash != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// spelled is a as the engine and the side tables spell its hash.
func spelled(a torrenttotals.Asked) torrenttotals.Asked {
	a.InfoHash = strings.ToLower(a.InfoHash)
	return a
}

// loadTorrentStats is best effort: a source that fails leaves its fields
// unknown (absent), it does not fail the list.
func loadTorrentStats(ctx context.Context, asked []torrenttotals.Asked, live map[string]liveStats, s *streamer.Streamer, totals TorrentTotals) map[torrenttotals.Asked]downloads.TorrentStats {
	readings := make(map[torrenttotals.Asked]torrenttotals.Live, len(asked))
	hashes := make([]string, len(asked))
	out := make(map[torrenttotals.Asked]downloads.TorrentStats, len(asked))
	for i, a := range asked {
		key := spelled(a)
		hashes[i] = key.InfoHash
		var st downloads.TorrentStats
		var reading torrenttotals.Live
		if l, ok := liveOf(s, a.InfoHash, live); ok {
			setLiveStats(&st, l)
			reading = torrenttotals.Live{Handle: l.Handle, Counters: l.Counters}
		}
		readings[key] = reading
		out[a] = st
	}
	lifetime := map[torrenttotals.Asked]torrenttotals.Totals{}
	if totals != nil && len(asked) > 0 {
		lifetime, _ = totals.Totals(ctx, readings)
	}
	var probes map[string]streamer.CachedHealth
	if s != nil {
		probes, _ = s.MetadataCache().GetHealths(ctx, hashes)
	}
	for i, a := range asked {
		st := out[a]
		if t, ok := lifetime[spelled(a)]; ok {
			setTotals(&st, t)
		}
		if p, ok := probes[hashes[i]]; ok {
			setSwarm(&st, p)
		}
		out[a] = st
	}
	return out
}

// liveOf reuses the reading the rates came from; a row without a size yet has
// none there.
func liveOf(s *streamer.Streamer, infoHash string, live map[string]liveStats) (streamer.LiveTorrent, bool) {
	if s == nil {
		return streamer.LiveTorrent{}, false
	}
	st, seen := live[infoHash]
	if !seen {
		st, _ = liveStatsOf(s, infoHash)
	}
	if st.torrent == nil {
		return streamer.LiveTorrent{}, false
	}
	return *st.torrent, true
}

func setLiveStats(st *downloads.TorrentStats, l streamer.LiveTorrent) {
	peers := max(l.Counters.ConnectedPeers-l.Counters.ConnectedSeeds, 0)
	st.SessionDownloaded, st.SessionUploaded = &l.Counters.Downloaded, &l.Counters.Uploaded
	st.ConnectedSeeds, st.ConnectedPeers = &l.Counters.ConnectedSeeds, &peers
	st.Private = &l.Private
}

func setTotals(st *downloads.TorrentStats, t torrenttotals.Totals) {
	st.TotalDownloaded, st.TotalUploaded = &t.Downloaded, &t.Uploaded
	st.ActiveSeconds, st.SeedingSeconds = &t.ActiveSeconds, &t.SeedingSeconds
	st.LastActivityAt, st.SeenCompleteAt = t.LastActivityAt, t.SeenCompleteAt
	st.TotalsSince = &t.CountedSince
}

func setSwarm(st *downloads.TorrentStats, p streamer.CachedHealth) {
	if p.Seeders >= 0 {
		st.SwarmSeeds = &p.Seeders
	}
	if p.Peers >= 0 {
		st.SwarmPeers = &p.Peers
	}
	st.SwarmCheckedAt = &p.CheckedAt
}
