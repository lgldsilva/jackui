package transmissionrpc

import (
	"strings"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// ─── torrent-set ───────────────────────────────────────────────────────────

func (h *Handler) methodTorrentSet(args map[string]interface{}, ident rpcIdentity) rpcResponse {
	if h.store == nil {
		return successResp(nil)
	}
	rows, err := h.selectRows(parseIDs(args["ids"]), ident)
	if err != nil {
		return failResp(err.Error())
	}
	for _, d := range rows {
		if err := h.applyAllTorrentSetArgs(d, args); err != nil {
			return failResp(err.Error())
		}
	}
	return successResp(nil)
}

// applyAllTorrentSetArgs applies the arguments JackUI can honour. The others
// (per-torrent speed and seed limits, sequential download, queue position,
// trackerRemove, …) are ignored, and torrent-get never echoes them back: see
// "torrent-set" in docs/TRANSMISSION_RPC.md.
func (h *Handler) applyAllTorrentSetArgs(d downloads.Download, args map[string]interface{}) error {
	if err := h.applyPausedArg(d, args["paused"]); err != nil {
		return err
	}
	if err := h.applyLabelsArg(d, args["labels"]); err != nil {
		return err
	}
	h.applyBandwidthPriority(d, args["bandwidthPriority"])
	h.applyPeerLimit(d, peerLimitArg(args))
	h.applyTrackerList(d, args["trackerList"])
	h.applyTrackerAdd(d, args["trackerAdd"])
	h.applyTrackerReplace(d, args["trackerReplace"])
	return nil
}

func (h *Handler) applyPausedArg(d downloads.Download, raw interface{}) error {
	b, ok := raw.(bool)
	if !ok {
		return nil
	}
	if b {
		if err := h.store.SetStatus(rpcCtx(), d.UserID, d.ID, downloads.StatusPaused); err != nil {
			return err
		}
	} else if d.Status == downloads.StatusPaused {
		if err := h.store.SetStatus(rpcCtx(), d.UserID, d.ID, downloads.StatusDownloading); err != nil {
			return err
		}
	}
	return nil
}

func (h *Handler) applyLabelsArg(d downloads.Download, raw interface{}) error {
	labels, ok := raw.([]interface{})
	if !ok || len(labels) == 0 {
		return nil
	}
	cat, ok := labels[0].(string)
	if !ok {
		return nil
	}
	if err := h.store.SetCategory(rpcCtx(), d.UserID, d.ID, cat); err != nil {
		return err
	}
	return nil
}

func (h *Handler) applyBandwidthPriority(d downloads.Download, raw interface{}) {
	v, ok := raw.(float64)
	if !ok || h.streamer == nil {
		return
	}
	hh, err := hashFromDownload(d)
	if err != nil {
		return
	}
	// Map Transmission priority (-1 low, 0 normal, 1 high) to streamer labels.
	label := "normal"
	switch int(v) {
	case -1:
		label = "low"
	case 1:
		label = "high"
	}
	_ = h.streamer.SetPriority(hh, label)
}

func (h *Handler) applyPeerLimit(d downloads.Download, limit float64) {
	if limit < 1 || h.streamer == nil {
		return
	}
	if hh, err := hashFromDownload(d); err == nil {
		// Best-effort: the torrent may not be loaded. Bounded before the conversion,
		// which is undefined for a float beyond int.
		_ = h.streamer.SetPeerLimit(hh, int(min(limit, streamer.MaxPeerLimit)))
	}
}

// peerLimitArg reads the spec's "peer-limit"; older releases only took "peerLimit".
func peerLimitArg(args map[string]interface{}) float64 {
	if v, ok := args["peer-limit"].(float64); ok {
		return v
	}
	return argFloat(args, "peerLimit")
}

func (h *Handler) applyTrackerList(d downloads.Download, raw interface{}) {
	list, ok := raw.(string)
	if !ok || list == "" {
		return
	}
	tiers := parseTrackerTiers(list)
	if len(tiers) == 0 {
		return
	}
	h.applyTrackerTiers(d, tiers)
}

// parseTrackerTiers converte uma string multi-tier do Transmission
// (tier 1, linha vazia, tier 2, ...) em [][]string.
func parseTrackerTiers(list string) [][]string {
	var tiers [][]string
	for _, block := range strings.Split(list, "\n\n") {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		var urls []string
		for _, line := range strings.Split(block, "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				urls = append(urls, line)
			}
		}
		if len(urls) > 0 {
			tiers = append(tiers, urls)
		}
	}
	return tiers
}

func (h *Handler) applyTrackerTiers(d downloads.Download, tiers [][]string) {
	if h.streamer != nil {
		if hh, err := hashFromDownload(d); err == nil {
			if t, ok := h.streamer.Client().Torrent(hh); ok {
				t.ModifyTrackers(tiers)
			}
		}
	}
}

func (h *Handler) applyTrackerAdd(d downloads.Download, raw interface{}) {
	urls, ok := raw.([]interface{})
	if !ok || len(urls) == 0 {
		return
	}
	var announceList [][]string
	for _, u := range urls {
		if s, ok := u.(string); ok && s != "" {
			announceList = append(announceList, []string{s})
		}
	}
	if len(announceList) == 0 || h.streamer == nil {
		return
	}
	if hh, err := hashFromDownload(d); err == nil {
		client := h.streamer.Client()
		if t, ok := client.Torrent(hh); ok {
			t.AddTrackers(announceList)
		}
	}
}

func (h *Handler) applyTrackerReplace(d downloads.Download, raw interface{}) {
	pairs, ok := raw.([]interface{})
	if !ok || len(pairs) == 0 {
		return
	}
	// trackerReplace: array of [trackerId, newUrl] pairs.
	var announceList [][]string
	for _, pair := range pairs {
		p, ok := pair.([]interface{})
		if !ok || len(p) < 2 {
			continue
		}
		url, ok := p[1].(string)
		if !ok || url == "" {
			continue
		}
		announceList = append(announceList, []string{url})
	}
	if len(announceList) == 0 || h.streamer == nil {
		return
	}
	if hh, err := hashFromDownload(d); err == nil {
		client := h.streamer.Client()
		if t, ok := client.Torrent(hh); ok {
			t.AddTrackers(announceList)
		}
	}
}
