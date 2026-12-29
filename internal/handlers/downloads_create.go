package handlers

import (
	"cmp"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

// downloadAddRequest is what POST /api/downloads and /api/downloads/batch share.
// Everything below DestSubdir is optional: left out, a new torrent gets the
// default and one the user already has keeps what it had.
type downloadAddRequest struct {
	InfoHash   string `json:"infoHash"`
	Magnet     string `json:"magnet"`
	Name       string `json:"name"`
	Tracker    string `json:"tracker"`
	Category   string `json:"category"`
	DestBase   string `json:"destBase"`   // chosen destination (#16); empty = default
	DestSubdir string `json:"destSubdir"` // optional subfolder under DestBase

	Paused    bool   `json:"paused"`
	QueueTop  bool   `json:"queueTop"`
	Priority  string `json:"priority"`
	SeedAfter *bool  `json:"seedAfter"`
	DownLimit *int64 `json:"downLimit"` // bytes per second, 0 = no limit
	UpLimit   *int64 `json:"upLimit"`

	onlyNewFiles bool     // opt-in for the batch endpoint only
	topAfter     []string // idem
	destChosen   bool     // idem
	pendingAddOptions
}

// pendingAddOptions are options of the add dialog nothing honours yet. Ignoring
// them would tell the client they were accepted.
type pendingAddOptions struct {
	Sequential     any `json:"sequential"`
	FirstLastPiece any `json:"firstLastPiece"`
	StopCondition  any `json:"stopCondition"`
	ContentLayout  any `json:"contentLayout"`
	SkipChecking   any `json:"skipChecking"`
	Tags           any `json:"tags"`
}

func (o pendingAddOptions) refuse() error {
	for _, opt := range []struct {
		name  string
		value any
	}{
		{"sequential", o.Sequential}, {"firstLastPiece", o.FirstLastPiece}, {"stopCondition", o.StopCondition},
		{"contentLayout", o.ContentLayout}, {"skipChecking", o.SkipChecking}, {"tags", o.Tags},
	} {
		if opt.value != nil {
			return downloads.InvalidAddError("option not supported yet: " + opt.name)
		}
	}
	return nil
}

func (r downloadAddRequest) params(userID int, files []downloads.AddFile) downloads.AddParams {
	return downloads.AddParams{
		UserID: userID, InfoHash: r.InfoHash, Magnet: r.Magnet, Name: r.Name,
		Tracker: r.Tracker, Category: r.Category, Files: files,
		OnlyNewFiles: r.onlyNewFiles, TopAfter: r.topAfter, DestChosen: r.destChosen,
		Paused: r.Paused, QueueTop: r.QueueTop, Priority: r.Priority,
		SeedAfter: r.SeedAfter, DownLimit: r.DownLimit, UpLimit: r.UpLimit,
	}
}

// addDownloads validates the request, resolves its destination once and adds
// the files. It answers the request itself when it returns nil.
func addDownloads(c *gin.Context, store *downloads.Store, dests *DestinationService, r downloadAddRequest, files []downloads.AddFile) *downloads.AddResult {
	wctx, cancel := httpshared.DetachedCtx(c.Request.Context())
	defer cancel()
	userID, _, _ := auth.UserIDFromCtx(c)
	p := r.params(userID, files)
	if err := cmp.Or(r.refuse(), p.Validate()); err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return nil
	}
	// Rejects a path that is not one of the user's destinations; an empty base
	// is the default download dir.
	var err error
	if p.DestBase, p.DestSubdir, err = dests.Resolve(userID, r.DestBase, r.DestSubdir); err != nil {
		respondDestinationError(c, err)
		return nil
	}
	p.AllowDest = func(base, subdir string) error {
		_, _, err := dests.Resolve(userID, base, subdir)
		if err != nil {
			return &keptDestinationError{err}
		}
		return nil
	}
	res, err := store.Add(wctx, p)
	if respondKeptDestination(c, err) {
		return nil
	}
	if err != nil {
		httpshared.RespondError(c, http.StatusInternalServerError, err)
		return nil
	}
	if len(res.Rows) == 0 {
		return res
	}
	log.Printf("downloads: add user=%d id=%d infoHash=%s name=%q files=%d created=%d requeued=%d", userID, res.Rows[0].ID,
		httpshared.SanitizeForLog(p.InfoHash), httpshared.SanitizeForLog(p.Name), len(files), res.Created, res.Requeued)
	return res
}

// keptDestinationError is a refusal of the folder the torrent's rows already
// use: it is answered like the refusal of one named in the request.
type keptDestinationError struct{ err error }

func (e *keptDestinationError) Error() string { return e.err.Error() }
func (e *keptDestinationError) Unwrap() error { return e.err }

// respondKeptDestination answers an add stopped by the folders the torrent
// already downloads to, and reports whether it did. A choice between several
// is the caller's: 409 with the folders.
func respondKeptDestination(c *gin.Context, err error) bool {
	if conflict, ok := errors.AsType[*downloads.DestConflictError](err); ok {
		c.JSON(http.StatusConflict, gin.H{"error": conflict.Error(), "destinations": conflict.Dests})
		return true
	}
	if kept, ok := errors.AsType[*keptDestinationError](err); ok {
		respondDestinationError(c, kept.err)
		return true
	}
	return false
}

// DownloadsCreate handles POST /api/downloads — enqueues one file of a torrent,
// or one of the fileIndex sentinels (-1 auto-pick, -2 whole torrent):
// { fileIndex, filePath, fileSize } and the fields of downloadAddRequest.
func DownloadsCreate(store *downloads.Store, dests *DestinationService) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			downloadAddRequest
			downloadAddFile
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		if res := addDownloads(c, store, dests, req.downloadAddRequest, []downloads.AddFile{req.file()}); res != nil {
			c.JSON(http.StatusOK, res.Rows[0])
		}
	}
}

type downloadAddFile struct {
	FileIndex int    `json:"fileIndex"`
	FilePath  string `json:"filePath"`
	FileSize  int64  `json:"fileSize"`
}

// file keeps the path relative: an absolute one means that the server resolved
// where the file is, and with it the torrent's real name (see managerCurtain).
func (f downloadAddFile) file() downloads.AddFile {
	return downloads.AddFile{Index: f.FileIndex, Path: strings.TrimLeft(f.FilePath, "/"), Size: f.FileSize}
}

// DownloadsBatchCreate handles POST /api/downloads/batch — enqueues every selected
// file of ONE torrent in a single transaction (replaces N single-file POSTs):
// { files: [{ fileIndex, filePath, fileSize }] } and the fields of
// downloadAddRequest, shared by every file.
//
// Returns { created: [...], requeued: n } — `requeued` counts files that already
// existed (the row came back unchanged or re-queued rather than freshly inserted).
// With onlyNew, created holds new rows only, skipped counts omitted files and
// optionsIgnored says the torrent kept the priority and place it had. With
// queueTop, the torrents in queueTopAfter are not overtaken.
func DownloadsBatchCreate(store *downloads.Store, dests *DestinationService) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			downloadAddRequest
			OnlyNew       bool     `json:"onlyNew"`
			QueueTopAfter []string `json:"queueTopAfter"`
			DestChosen    bool     `json:"destChosen"`
			Files         []struct {
				downloadAddFile
				Priority any `json:"priority"`
			} `json:"files"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		files := make([]downloads.AddFile, 0, len(req.Files))
		for _, f := range req.Files {
			if f.Priority != nil {
				httpshared.RespondErrorMessage(c, http.StatusBadRequest, "option not supported yet: files.priority")
				return
			}
			files = append(files, f.file())
		}
		req.onlyNewFiles, req.topAfter, req.destChosen = req.OnlyNew, req.QueueTopAfter, req.DestChosen
		if res := addDownloads(c, store, dests, req.downloadAddRequest, files); res != nil {
			body := gin.H{"created": res.Rows, "requeued": res.Requeued}
			if req.OnlyNew {
				body["skipped"] = len(files) - res.Created
				body["optionsIgnored"] = res.OptionsIgnored
			}
			c.JSON(http.StatusOK, body)
		}
	}
}
