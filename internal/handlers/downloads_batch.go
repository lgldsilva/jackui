package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloadpurge"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func DownloadsBatchPause(store *downloads.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		wctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		var req struct {
			IDs []int `json:"ids"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		n, err := store.SetStatusByIDs(wctx, userID, req.IDs, downloads.StatusPaused)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		log.Printf("downloads: batchPause user=%d ids=%v affected=%d", userID, httpshared.SanitizeIntSlice(req.IDs), n)
		c.JSON(http.StatusOK, gin.H{"affected": n})
	}
}

// DownloadsBatchResume handles PATCH /api/downloads/batch/resume — resume
// specific downloads by IDs. Body: { ids: [1, 2, 3] }
func DownloadsBatchResume(store *downloads.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		wctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		var req struct {
			IDs []int `json:"ids"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		n, err := store.RequeueByIDs(wctx, userID, req.IDs)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"affected": n})
	}
}

// DownloadsBatchDelete handles POST /api/downloads/batch/delete — delete
// specific downloads by IDs. Body: { ids: [1, 2, 3], wholeTorrent?: true, deleteFiles?: true, selection?: "…" }
//
// With wholeTorrent the ids stand for the caller's torrents, which go whole, all
// or none (see downloads.TorrentRows); deleteFiles implies it and deletes their
// files too (see Removals). Both require selection, the one of the confirmed
// preview: 409 when it is not what would go now. Without deleteFiles no file is
// touched. Without either, only the rows themselves go, as follows.
//
// Admin-aware (DeleteScoped honors isAdmin so the "all users" view can remove
// any row) and authoritative: each successful delete tears down the worker's
// in-memory state + drops the torrent. `failed` surfaces IDs the store errored
// on (vs. already-gone rows, which count as deleted) so the frontend can warn
// instead of silently leaving them to reappear on the next poll.
func DownloadsBatchDelete(store *downloads.Store, worker DownloadRemover, removals *Removals) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			IDs          []int  `json:"ids"`
			WholeTorrent bool   `json:"wholeTorrent"`
			DeleteFiles  bool   `json:"deleteFiles"`
			Selection    string `json:"selection"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		if req.DeleteFiles {
			removals.start(c, req.IDs, req.Selection)
			return
		}
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		if req.WholeTorrent {
			removeWholeTorrents(c, store, worker, userID, req.IDs, req.Selection)
			return
		}
		deleted := 0
		failed := make([]int, 0)
		for _, id := range req.IDs {
			ictx, icancel := itemCtx(c.Request.Context())
			row, err := store.DeleteScoped(ictx, userID, id, isAdmin)
			icancel()
			if err != nil {
				failed = append(failed, id)
				continue
			}
			deleted++
			notifyRemoved(worker, row)
		}
		log.Printf("downloads: batchDelete user=%d total=%d deleted=%d failed=%v admin=%v", userID, len(req.IDs), deleted, httpshared.SanitizeIntSlice(failed), isAdmin)
		c.JSON(http.StatusOK, gin.H{"deleted": deleted, "total": len(req.IDs), "failed": failed})
	}
}

func removeWholeTorrents(c *gin.Context, store *downloads.Store, worker DownloadRemover, userID int, ids []int, selection string) {
	if selection == "" {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, errSelectionRequired)
		return
	}
	ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
	defer cancel()
	removed, _, err := store.RemoveTorrents(ctx, userID, ids, downloadpurge.Confirmed(selection))
	switch {
	case errors.Is(err, downloadpurge.ErrSelectionChanged):
		httpshared.RespondErrorMessage(c, http.StatusConflict, errSelectionChanged)
		return
	case err != nil:
		httpshared.RespondError(c, http.StatusInternalServerError, err)
		return
	}
	for i := range removed {
		notifyRemoved(worker, &removed[i])
	}
	log.Printf("downloads: removed whole torrents: user=%d rows=%d", userID, len(removed))
	c.JSON(http.StatusOK, gin.H{"deleted": len(removed), "total": len(removed), "failed": []int{}})
}

// downloadsStopSeedBatchMax caps IDs per POST /downloads/batch/stop-seed (Perf #10).
const downloadsStopSeedBatchMax = 500

// DownloadsBatchStopSeed handles POST /api/downloads/batch/stop-seed {ids:[]} →
// {affected,total,failed,hashes} — stops seeding for MANY queue rows in ONE call
// so a multi-file seeding group does not fire N POST /downloads/:id/stop-seed
// (Perf #10). Unique info_hashes are DropSeed'd once; missing IDs land in failed.
// Same semantics as the singular endpoint: the rows leave the downloads list.
func DownloadsBatchStopSeed(store *downloads.Store, s *streamer.Streamer, worker DownloadRemover) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			IDs []int `json:"ids"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "ids is required")
			return
		}
		if len(req.IDs) > downloadsStopSeedBatchMax {
			httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, "too many ids")
			return
		}
		// Each id is its own detached block (fresh budget per item): Get → DropSeed
		// (persisted, irreversible) → DeleteScoped, so neither a disconnect nor an
		// earlier slow item may stop between the seed drop and the row delete.
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		affected, failed, hashes := stopSeedBatch(c.Request.Context(), store, s, worker, userID, isAdmin, req.IDs)
		c.JSON(http.StatusOK, gin.H{
			"affected": affected,
			"total":    len(req.IDs),
			"failed":   failed,
			"hashes":   hashes,
		})
	}
}

// stopSeedBatch resolves each id, DropSeeds unique info_hashes once, deletes the
// rows and collects missing IDs. Extracted so DownloadsBatchStopSeed stays under
// S3776.
func stopSeedBatch(ctx context.Context, store *downloads.Store, s *streamer.Streamer, worker DownloadRemover, userID int, isAdmin bool, ids []int) (affected int, failed []int, hashCount int) {
	seen := make(map[string]struct{})
	failed = make([]int, 0)
	for _, id := range ids {
		ictx, icancel := itemCtx(ctx)
		ok := stopSeedOne(ictx, store, s, worker, userID, isAdmin, id, seen)
		icancel()
		if !ok {
			failed = append(failed, id)
			continue
		}
		affected++
	}
	return affected, failed, len(seen)
}

// stopSeedOne deletes a download row (any status), so the item leaves the
// downloads list, and stops its seed.
// Returns false when the row is missing (caller records failed).
func stopSeedOne(ctx context.Context, store *downloads.Store, s *streamer.Streamer, worker DownloadRemover, userID int, isAdmin bool, id int, seen map[string]struct{}) bool {
	d, err := store.Get(ctx, userID, id)
	if err != nil || d == nil {
		return false
	}
	if d.InfoHash != "" {
		seen[d.InfoHash] = struct{}{}
	}
	row, err := store.DeleteScoped(ctx, userID, id, isAdmin)
	if err != nil {
		return false
	}
	stopSeedOf(ctx, store, s, worker, row)
	return true
}

// stopSeedOf stops the seed of a row just deleted, and clears the persisted
// auto-seed so the next boot does not bring it back. The torrent is shared: it
// stays while another row, of any user, still needs it. The worker decides that
// on its own; a node without one asks here.
func stopSeedOf(ctx context.Context, store *downloads.Store, s *streamer.Streamer, worker DownloadRemover, row *downloads.Download) {
	if row == nil {
		return
	}
	if worker != nil {
		notifyRemoved(worker, row)
		return
	}
	var h metainfo.Hash
	if err := h.FromHexString(row.InfoHash); err != nil {
		return
	}
	other, err := store.OtherLiveRow(ctx, row.InfoHash, row.ID)
	if err != nil {
		log.Printf("downloads: stopSeed id=%d: seed kept, other rows unknown: %v", row.ID, err)
		return
	}
	if !other {
		_ = s.DropSeed(h) // best-effort: a viewer may still hold it
	}
}

// DownloadsRecheck handles POST /api/downloads/:id/recheck — forces a
// qBittorrent-style "Force Recheck" on the download's file: re-hashes ALL
// of the file's pieces (not just the incomplete ones), zeroes bytes_downloaded and
// puts the status back to `downloading` so the worker reconciles with the disk
// truth afterwards. Typical use: the user suspects the bytes got corrupted
// (BitErrors, ungraceful shutdown without a grace period), or the row's file_size
// doesn't match reality.
// recheckPrepare resolves the download row + infoHash and (re-)attaches the
// torrent so RecheckFile/RecheckAllFiles have access to the files. It writes
// the error response itself and returns ok=false on failure.
func recheckPrepare(c *gin.Context, store *downloads.Store, s *streamer.Streamer, userID, id int) (*downloads.Download, metainfo.Hash, bool) {
	var h metainfo.Hash
	d, err := store.Get(c.Request.Context(), userID, id)
	if err != nil || d == nil {
		if httpshared.AbortIfClientGone(c, err) {
			return nil, h, false
		}
		httpshared.RespondErrorMessage(c, http.StatusNotFound, errDownloadNotFound)
		return nil, h, false
	}
	if err := h.FromHexString(d.InfoHash); err != nil {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid infoHash")
		return nil, h, false
	}
	// EnsureActive before the recheck — if the torrent was dropped (e.g. post-
	// completed without seed), it must be re-attached to access the files.
	if d.Magnet != "" {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		_, err := s.EnsureActive(ctx, d.Magnet)
		cancel()
		if err != nil {
			respondRecheckLoadError(c, id, err)
			return nil, h, false
		}
	}
	return d, h, true
}

func DownloadsRecheck(store *downloads.Store, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		d, h, ok := recheckPrepare(c, store, s, userID, id)
		if !ok {
			return
		}
		// Whole-torrent rows re-hash every file; per-file rows only theirs.
		recheckCtx := c.Request.Context()
		recheck := func(hash metainfo.Hash, fileIdx int) error {
			return s.RecheckFile(recheckCtx, hash, fileIdx)
		}
		if d.IsWholeTorrent() {
			recheck = func(_ metainfo.Hash, _ int) error { return s.RecheckAllFiles(recheckCtx, h) }
		}
		if err := recheck(h, d.FileIndex); err != nil {
			respondRecheckError(c, id, err)
			return
		}
		// Reset the row so the worker reconciles with reality after the hash check.
		// It goes to the queue (not straight to downloading) so the scheduler
		// respects the limit.
		// The re-hash above is done: the reset (progress 0 + queued) is a paired
		// write after a long step, so it is detached as one block (a client that
		// gave up during the recheck must not leave the old progress behind).
		wctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		if err := store.UpdateProgress(wctx, userID, id, 0); err != nil {
			respondRecheckInternal(c, id, "reset progress", err)
			return
		}
		if err := store.SetStatus(wctx, userID, id, downloads.StatusQueued); err != nil {
			respondRecheckInternal(c, id, "requeue", err)
			return
		}
		updated, err := store.Get(wctx, userID, id)
		if err != nil {
			respondRecheckInternal(c, id, "reload row", err)
			return
		}
		c.JSON(http.StatusOK, updated)
	}
}

// DownloadsDetails handles GET /api/downloads/:id/details — returns the
// download row + torrent info (all files, live peers/seeders,
// real on-disk sizes). Used by the inspection modal to show what the
// torrent holds beyond the downloaded file, tell apparent (sparse) from
// real, and enable per-file actions.
type downloadFileStat struct {
	Apparent int64 `json:"apparent"`
	OnDisk   int64 `json:"onDisk"`
	Exists   bool  `json:"exists"`
}

func getDownloadFileStat(filePath string) downloadFileStat {
	var stat downloadFileStat
	if filePath == "" {
		return stat
	}
	st, err := os.Stat(filePath)
	if err != nil {
		return stat
	}
	stat.Apparent = st.Size()
	stat.OnDisk = streamer.PhysicalBytes(st)
	stat.Exists = true
	return stat
}

func getDownloadTorrentInfo(s *streamer.Streamer, infoHash, magnet string) *streamer.TorrentInfo {
	var info *streamer.TorrentInfo
	var h metainfo.Hash
	if err := h.FromHexString(infoHash); err == nil {
		// A poll is monitoring, not use: GetUntouched — the downloads-details
		// poll must not stamp lastAccess (same rule as the other poll sites).
		if got, gerr := s.GetUntouched(h); gerr == nil {
			info = got
		}
	}
	magnetTrackers := parseMagnetTrackers(magnet)
	if len(magnetTrackers) == 0 {
		return info
	}
	if info != nil {
		existing := make(map[string]bool, len(info.Trackers))
		for _, t := range info.Trackers {
			existing[t] = true
		}
		for _, t := range magnetTrackers {
			if !existing[t] {
				info.Trackers = append(info.Trackers, t)
			}
		}
		return info
	}
	return &streamer.TorrentInfo{Trackers: magnetTrackers}
}

// peerWire is the per-requester JSON view of one connected peer. The
// always-safe fields (masked addr + OWNER-SCOPED ephemeral connId, see
// wirePeerConnID) are set for everyone; IP/Port are set ONLY for interactive
// admins (see interactiveAdminPeerViewer) and stay omitted otherwise. This is
// the single place a raw peer address can reach JSON: streamer.PeerSnapshot
// and streamer.PeerInfo never carry serializable raw fields, and the
// streamer's internal connId NEVER serializes as-is. No direction and no
// encryption claim ship on the wire: the UI derives direction from
// downloaded/uploaded deltas between polls, and anacrolix exposes only an
// encryption PREFERENCE, never negotiated state.
type peerWire struct {
	Addr         string  `json:"addr"`   // masked prefix — safe for everyone
	ConnID       string  `json:"connId"` // owner-scoped ephemeral connection id (wirePeerConnID)
	Client       string  `json:"client,omitempty"`
	Network      string  `json:"network,omitempty"` // "tcp" | "utp" | ...
	Availability float64 `json:"availability"`      // 0..1 fraction of pieces the peer has
	DownRate     int64   `json:"downRate"`          // bytes/s we receive from this peer
	UpRate       int64   `json:"upRate"`            // bytes/s we send to this peer
	Downloaded   int64   `json:"downloaded"`        // data bytes read from this peer
	Uploaded     int64   `json:"uploaded"`          // data bytes written to this peer
	IsSeeder     bool    `json:"isSeeder"`          // peer reports all pieces
	IP           string  `json:"ip,omitempty"`      // raw validated IPv4/IPv6 — interactive admin only
	Port         int     `json:"port,omitempty"`    // raw remote port — interactive admin only
}

// wirePeerConnIDSalt is the process-private random salt for the wire connId
// derivation (see wirePeerConnID): ids are stable within a process, ephemeral
// across restarts and not comparable between instances. Fixed fallback only if
// the system entropy source is broken.
var wirePeerConnIDSalt = func() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return []byte("jackui-peer-wire-id-fallback")
	}
	return b
}()

// wirePeerConnID scopes the streamer's internal connection id to the download
// OWNER before serialization: sha256(process-private salt ‖ owner id ‖ internal
// id). Two owners looking at the SAME torrent (same hash, same swarm
// connections) get different ids, so the value cannot correlate one user's
// swarm view with another's; the same owner sees stable ids per connection
// across polls (UI row keys). Stable within the process, ephemeral across
// restarts, irreversible without the salt, and the internal id never leaks.
func wirePeerConnID(ownerID int, connID string) string {
	h := sha256.New()
	_, _ = h.Write(wirePeerConnIDSalt)
	_, _ = h.Write([]byte(strconv.Itoa(ownerID)))
	_, _ = h.Write([]byte(connID))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// interactiveAdminPeerViewer applies auth.AdminOnly's policy (admin role,
// interactive login — a paired-device token never qualifies) as an OPTIONAL
// field gate instead of a hard 403: non-admins still get the masked peer list.
// Auth-disabled deployments attach no claims at all, so they never see raw
// addresses either. Nothing here is logged: raw peer addresses never reach logs.
func interactiveAdminPeerViewer(c *gin.Context) bool {
	claims, ok := auth.ClaimsFromCtx(c)
	return ok && claims.Role == auth.RoleAdmin && claims.AMR != auth.AMRDevice
}

// DownloadsPeers returns the live connected-peer list for a download's torrent.
// When the torrent isn't active (dropped/never opened) it returns an empty list
// with active=false instead of an error, so the polling UI can show "inactive".
// Addr is masked for every requester; ip/port are added only for authenticated
// interactive admins. The response is private and never stored (per-requester
// field exposure makes any intermediary caching a leak vector).
func DownloadsPeers(store *downloads.Store, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		d, err := store.Get(c.Request.Context(), userID, id)
		if err != nil || d == nil {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, errDownloadNotFound)
			return
		}
		c.Header(httpshared.CacheControl, "private, "+httpshared.CacheNoStore)
		exposeRaw := interactiveAdminPeerViewer(c)
		peers := []peerWire{}
		active := false
		var h metainfo.Hash
		if herr := h.FromHexString(d.InfoHash); herr == nil && s != nil {
			if snaps, perr := s.PeerSnapshots(h); perr == nil {
				active = true
				for _, snap := range snaps {
					w := peerWire{
						Addr:         snap.Addr,
						ConnID:       wirePeerConnID(d.UserID, snap.ConnID),
						Client:       snap.Client,
						Network:      snap.Network,
						Availability: snap.Availability,
						DownRate:     snap.DownRate,
						UpRate:       snap.UpRate,
						Downloaded:   snap.Downloaded,
						Uploaded:     snap.Uploaded,
						IsSeeder:     snap.IsSeeder,
					}
					if exposeRaw {
						// Empty when the raw address failed validation — omitted via omitempty.
						w.IP, w.Port = snap.IP, snap.Port
					}
					peers = append(peers, w)
				}
			}
		}
		c.JSON(http.StatusOK, gin.H{"peers": peers, "active": active})
	}
}

// DownloadsDetails returns one download row, its file on disk and its torrent:
// the files (while loaded), the stats of the list and the general data.
func DownloadsDetails(store *downloads.Store, s *streamer.Streamer, totals TorrentTotals) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		d, err := store.Get(c.Request.Context(), userID, id)
		if err != nil || d == nil {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, errDownloadNotFound)
			return
		}

		stat := getDownloadFileStat(d.FilePath)
		info := withFinishedFiles(getDownloadTorrentInfo(s, d.InfoHash, d.Magnet), s, d)
		stats, general := torrentDetails(c.Request.Context(), store, s, totals, *d)

		c.JSON(http.StatusOK, gin.H{
			"download": d,
			"file":     stat,
			"torrent":  info,
			"stats":    stats,
			"general":  general,
		})
	}
}

// itemCtxTimeout bounds ONE item of a batch. A variable only so a test can
// shrink it.
var itemCtxTimeout = httpshared.DetachedWriteTimeout

// itemCtx is a fresh detached budget for one item of a batch loop, so a slow item
// cannot starve the ones after it (a shared deadline expiring mid-list could cut
// stop-seed between its irreversible seed drop and the row delete).
func itemCtx(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(parent), itemCtxTimeout)
}
