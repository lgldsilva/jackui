package handlers

import (
	"context"
	"strings"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrenttotals"
)

// TorrentTotals answers what torrents did over their whole life
// (torrenttotals.Recorder), in one query however many are asked.
type TorrentTotals interface {
	Totals(ctx context.Context, live map[string]torrenttotals.Live) (map[string]torrenttotals.Totals, error)
}

// enrichTorrentStats fills torrentStats on one row of each torrent: the live
// readings the rates came from, plus one query for all the totals and one for
// all the swarm probes. No per-file walk, no stat, nothing per row.
func enrichTorrentStats(ctx context.Context, list []downloads.Download, live map[string]liveStats, s *streamer.Streamer, totals TorrentTotals) {
	byHash := loadTorrentStats(ctx, torrentHashes(list), live, s, totals)
	downloads.AssignTorrentStats(list, func(infoHash string) downloads.TorrentStats {
		return byHash[infoHash]
	})
}

func torrentHashes(list []downloads.Download) []string {
	seen := map[string]bool{}
	var out []string
	for i := range list {
		if h := list[i].InfoHash; h != "" && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}

// loadTorrentStats is best effort: a source that fails leaves its fields
// unknown (absent), it does not fail the list.
func loadTorrentStats(ctx context.Context, hashes []string, live map[string]liveStats, s *streamer.Streamer, totals TorrentTotals) map[string]downloads.TorrentStats {
	readings := make(map[string]torrenttotals.Live, len(hashes))
	keys := make([]string, len(hashes))
	out := make(map[string]downloads.TorrentStats, len(hashes))
	for i, h := range hashes {
		keys[i] = strings.ToLower(h) // how the engine and the side tables spell it
		var st downloads.TorrentStats
		var reading torrenttotals.Live
		if l, ok := liveOf(s, h, live); ok {
			setLiveStats(&st, l)
			reading = torrenttotals.Live{Handle: l.Handle, Counters: l.Counters}
		}
		readings[keys[i]] = reading
		out[h] = st
	}
	lifetime := map[string]torrenttotals.Totals{}
	if totals != nil && len(hashes) > 0 {
		lifetime, _ = totals.Totals(ctx, readings)
	}
	var probes map[string]streamer.CachedHealth
	if s != nil {
		probes, _ = s.MetadataCache().GetHealths(ctx, keys)
	}
	for i, h := range hashes {
		st := out[h]
		if t, ok := lifetime[keys[i]]; ok {
			setTotals(&st, t)
		}
		if p, ok := probes[keys[i]]; ok {
			setSwarm(&st, p)
		}
		out[h] = st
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
