package transmissionrpc

import (
	"errors"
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
	if err := h.applyTrackerList(d, args["trackerList"]); err != nil {
		return err
	}
	if err := h.applyTrackerAdd(d, args["trackerAdd"]); err != nil {
		return err
	}
	return h.applyTrackerReplace(d, args["trackerReplace"])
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

func (h *Handler) applyTrackerList(d downloads.Download, raw interface{}) error {
	list, ok := raw.(string)
	if !ok || list == "" {
		return nil
	}
	return h.editTrackers(d, parseTrackerTiers(list), true)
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

// Keep unloaded torrents best-effort, but tell the caller when a protected
// tracker would inherit a local publication's upload total.
func (h *Handler) editTrackers(d downloads.Download, tiers [][]string, replace bool) error {
	if h.streamer == nil || len(tiers) == 0 {
		return nil
	}
	hh, err := hashFromDownload(d)
	if err != nil {
		return nil
	}
	err = h.streamer.EditTrackers(hh, tiers, replace)
	if errors.Is(err, streamer.ErrTorrentNotActive) {
		return nil
	}
	return err
}

func (h *Handler) applyTrackerAdd(d downloads.Download, raw interface{}) error {
	urls, ok := raw.([]interface{})
	if !ok || len(urls) == 0 {
		return nil
	}
	var announceList [][]string
	for _, u := range urls {
		if s, ok := u.(string); ok && s != "" {
			announceList = append(announceList, []string{s})
		}
	}
	return h.editTrackers(d, announceList, false)
}

func (h *Handler) applyTrackerReplace(d downloads.Download, raw interface{}) error {
	pairs, ok := raw.([]interface{})
	if !ok || len(pairs) == 0 {
		return nil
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
	return h.editTrackers(d, announceList, false)
}
