package transmissionrpc

import (
	"fmt"
	"path/filepath"

	"github.com/lgldsilva/jackui/internal/downloads"
)

const (
	errSetLocationUnsupported = "torrent-set-location is not supported: the data was not moved"
	errLocationOutside        = "location outside allowed download directory"
)

// ─── torrent-set-location ──────────────────────────────────────────────────

// methodTorrentSetLocation never writes: a row's file_path is where streaming,
// seeding, promote and delete-local-data look for the data, so recording a
// location nothing was moved to detaches the row from its files (and used to
// aim the next delete-local-data at that location). Naming the location a
// torrent already has succeeds; any other one is refused instead of faked.
func (h *Handler) methodTorrentSetLocation(args map[string]interface{}, ident rpcIdentity) rpcResponse {
	ids := parseIDs(args["ids"])
	if ids == nil {
		return failResp("missing 'ids' argument")
	}
	location, _ := args["location"].(string)
	if location == "" {
		return successResp(nil)
	}
	loc, allowed := h.confinePath(location)
	if !allowed {
		// Under auto-promote the location reported for an *arr download is in the
		// shared library: naming it back is fine, for that download.
		loc = filepath.Clean(location)
	}
	if h.store == nil {
		return successResp(nil)
	}
	all, err := h.store.ListAll(rpcCtx())
	if err != nil {
		return failResp(fmt.Sprintf(errListDownloads, err))
	}
	for _, d := range all {
		if !ids[d.ID] || !ident.owns(d) {
			continue
		}
		if !h.isAt(d, loc) {
			if allowed {
				return failResp(errSetLocationUnsupported)
			}
			return failResp(errLocationOutside)
		}
		allowed = true
	}
	if !allowed {
		return failResp(errLocationOutside)
	}
	return successResp(nil)
}

// isAt reports whether loc is already d's location: its data, the folder
// holding it, or the downloadDir torrent-get reports for it.
func (h *Handler) isAt(d downloads.Download, loc string) bool {
	reported := h.reportDir(d)
	if reported == "" {
		reported = h.dataDir
	}
	if filepath.Clean(reported) == loc {
		return true
	}
	return d.FilePath != "" && (filepath.Clean(d.FilePath) == loc || filepath.Dir(d.FilePath) == loc)
}
