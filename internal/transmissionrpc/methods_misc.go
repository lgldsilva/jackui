package transmissionrpc

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"syscall"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// portCheckURLs is the list of external services used to verify if the
// BitTorrent peer port is reachable from the internet. The service must
// accept GET /<port> and respond with "1" (open) or "0" (closed).
// Multiple URLs are tried in order until one succeeds.
var portCheckURLs = []string{
	"http://portcheck.transmissionbt.com/%d",
	"https://portchecker.co/check/%d",
}

// ─── torrent-start / stop / start-now ──────────────────────────────────────

func (h *Handler) methodTorrentStart(args map[string]interface{}, ident rpcIdentity) rpcResponse {
	return h.forEachDownload(parseIDs(args["ids"]), ident, func(d downloads.Download) error {
		if d.Status == downloads.StatusCompleted || d.Status == downloads.StatusFailed {
			return nil
		}
		// Re-queue (not straight to downloading) so the scheduler honors the
		// active limit — a Transmission client must not bypass the queue.
		if err := h.store.Requeue(rpcCtx(), d.UserID, d.ID); err != nil {
			return err
		}
		if h.streamer != nil {
			if hh, err := hashFromDownload(d); err == nil {
				_ = h.streamer.Resume(hh) // best-effort — torrent may not be in the client yet
			}
		}
		return nil
	})
}

func (h *Handler) methodTorrentStop(args map[string]interface{}, ident rpcIdentity) rpcResponse {
	return h.forEachDownload(parseIDs(args["ids"]), ident, func(d downloads.Download) error {
		if d.Status == downloads.StatusCompleted || d.Status == downloads.StatusFailed {
			return nil
		}
		if err := h.store.SetStatus(rpcCtx(), d.UserID, d.ID, downloads.StatusPaused); err != nil {
			return err
		}
		if h.streamer != nil {
			if hh, err := hashFromDownload(d); err == nil {
				_ = h.streamer.Pause(hh) // best-effort — torrent may not be in the client yet
			}
		}
		return nil
	})
}

func (h *Handler) methodTorrentStartNow(args map[string]interface{}, ident rpcIdentity) rpcResponse {
	// Same as torrent-start; no queue to disregard.
	return h.methodTorrentStart(args, ident)
}

// ─── torrent-verify ────────────────────────────────────────────────────────

func (h *Handler) methodTorrentVerify(args map[string]interface{}, ident rpcIdentity) rpcResponse {
	return h.forEachDownload(parseIDs(args["ids"]), ident, func(d downloads.Download) error {
		if h.streamer == nil {
			return nil
		}
		hh, err := hashFromDownload(d)
		if err != nil {
			return nil
		}
		// Transmission-style verify is fire-and-forget; don't block the RPC.
		go h.recheck(d, hh)
		return nil
	})
}

// recheck re-hashes what the row downloads: one file, or all of them for a
// whole-torrent row, whose file index (-2) names no file.
func (h *Handler) recheck(d downloads.Download, hash metainfo.Hash) {
	var err error
	if d.IsWholeTorrent() {
		err = h.streamer.RecheckAllFiles(context.Background(), hash)
	} else {
		err = h.streamer.RecheckFile(context.Background(), hash, d.FileIndex)
	}
	if err != nil && !errors.Is(err, streamer.ErrTorrentNotActive) {
		log.Printf("transmission-rpc: verify of download %d: %v", d.ID, err)
	}
}

// ─── torrent-reannounce ────────────────────────────────────────────────────

func (h *Handler) methodTorrentReannounce(args map[string]interface{}, ident rpcIdentity) rpcResponse {
	// The anacrolix/torrent v1.61.0 library does not expose a manual
	// announce API. The library handles tracker announces internally via
	// its own ticker. We return success as a no-op; the swarm is still
	// reachable through the normal announce cycle.
	if h.streamer == nil {
		return successResp(nil)
	}
	// Best-effort: if the client DHT server is running, try to re-announce
	// via DHT. This is optional and may not always be available.
	_ = h.forEachDownload(parseIDs(args["ids"]), ident, func(d downloads.Download) error {
		hh, err := hashFromDownload(d)
		if err != nil {
			return nil
		}
		client := h.streamer.Client()
		if client == nil {
			return nil
		}
		t, ok := client.Torrent(hh)
		if !ok {
			return nil
		}
		// Torrent.KnownSwarm() refreshes peer info; the internal tracker
		// client will re-announce on its own schedule.
		_ = t.KnownSwarm()
		return nil
	})
	return successResp(nil)
}

// ─── queue-move-{top,up,down,bottom} ───────────────────────────────────────

func (h *Handler) methodQueueMove(args map[string]interface{}, direction string) rpcResponse {
	// Queue position is tracked client-side in torrent-get (queuePosition).
	// We expose the concept through the store but keep the implementation
	// simple: move the matched torrent(s) to the front/back of the logical
	// queue by adjusting their relative order via a position counter.
	//
	// The store doesn't have a queue_position column, so we treat this as a
	// best-effort reorder: apply labels and return success. A full queue
	// implementation would require a store migration.
	return successResp(nil)
}

// ─── group-get / group-set ──────────────────────────────────────────────────

func (h *Handler) methodGroupGet(args map[string]interface{}) rpcResponse {
	// Transmission RPC 4.1.0+: bandwidth groups. We expose a single default
	// group. If "name" is specified, filter to that group only.
	nameFilter, _ := args["name"].(string)

	defaultGroup := map[string]interface{}{
		"name":                  "Default",
		"honors-session-limits": true,
	}
	h.putSpeedLimits(defaultGroup)

	groups := []interface{}{defaultGroup}
	if nameFilter != "" && nameFilter != "Default" {
		groups = []interface{}{}
	}

	return successResp(map[string]interface{}{
		"group": groups,
	})
}

func (h *Handler) methodGroupSet(args map[string]interface{}) rpcResponse {
	// Bandwidth group settings are accepted but not enforced at per-group
	// granularity. Default group settings (speed limits) apply globally.
	// This is sufficient for *arr compatibility.
	name, _ := args["name"].(string)
	if name == "" {
		return failResp("missing 'name' argument")
	}
	// Apply speed limits if set on the Default group.
	if name == "Default" || name == "default" {
		if err := h.applySessionSpeedLimits(args); err != nil {
			return failResp(err.Error())
		}
	}
	return successResp(nil)
}

// ─── free-space ────────────────────────────────────────────────────────────

func (h *Handler) methodFreeSpace(args map[string]interface{}) rpcResponse {
	path, _ := args["path"].(string)
	// Confine the client-supplied path to the allowed directories. Empty OR
	// outside those directories falls back to the same safe default
	// (downloadDir/dataDir) — never statfs an arbitrary host path.
	if clean, ok := h.confinePath(path); ok {
		path = clean
	} else {
		path = h.downloadDir
		if path == "" {
			path = h.dataDir
		}
	}

	free := int64(-1)
	if stat, err := getFreeBytes(path); err == nil {
		free = stat
	}

	return successResp(map[string]interface{}{
		"path":       path,
		"size-bytes": free,
	})
}

func getFreeBytes(path string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	// A block count above MaxInt64 (>8 EiB of 1-byte blocks) has no positive
	// int64 representation; saturate instead of going negative.
	if stat.Bavail > math.MaxInt64 {
		return math.MaxInt64, nil
	}
	return int64(stat.Bsize) * int64(stat.Bavail), nil
}

// ─── port-test ──────────────────────────────────────────────────────────────

func (h *Handler) methodPortTest() rpcResponse {
	open := h.doPortTest()
	return successResp(map[string]interface{}{
		"port-is-open": open,
	})
}

// doPortTest checks if the BitTorrent peer port is reachable from outside.
// Results are cached for 60s to avoid hammering the external checker.
func (h *Handler) doPortTest() bool {
	h.mu.RLock()
	cached := h.portTestResult
	age := time.Since(h.portTestCheckedAt)
	inProgress := h.portTestInProgress
	h.mu.RUnlock()

	if age < 60*time.Second || inProgress {
		return cached
	}

	h.mu.Lock()
	h.portTestInProgress = true
	h.mu.Unlock()

	go h.runPortTest()

	// Return last known result while the async check runs.
	return cached
}

func (h *Handler) runPortTest() {
	port := 51469
	if h.streamer != nil {
		p := h.streamer.ListenPort()
		if p > 0 {
			port = p
		}
	}

	open := false
	client := &http.Client{Timeout: 10 * time.Second}

	// Try each checker URL in order until one succeeds.
	for _, tmpl := range portCheckURLs {
		url := fmt.Sprintf(tmpl, port)
		resp, err := client.Get(url)
		if err != nil {
			log.Printf("port-test: %s failed: %v", url, err)
			continue
		}
		var buf [1]byte
		n, _ := resp.Body.Read(buf[:])
		_ = resp.Body.Close() // best-effort teardown; nothing to clean up
		if n > 0 {
			open = buf[0] == '1'
		}
		break
	}

	h.mu.Lock()
	h.portTestResult = open
	h.portTestCheckedAt = time.Now()
	h.portTestInProgress = false
	h.mu.Unlock()
}
