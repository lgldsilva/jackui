package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationbatch"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

// PreparedBatch is a validated "publish these files of one torrent" request
// (*publicationrequest.DirectBatch).
type PreparedBatch interface {
	Key() string
	Run(ctx context.Context, report func(publicationrequest.BatchProgress), each func(publicationintent.Intent)) (publicationrequest.BatchProgress, error)
}

// PublicationBatches prepares batch requests and runs them in the
// background (nil Runner or Validate: the batch routes are not mounted).
type PublicationBatches struct {
	Validate func(ctx context.Context, userID int64, r publicationrequest.DirectBatchRequest) (PreparedBatch, error)
	Runner   *publicationbatch.Runner
}

// maxBatchBody bounds a batch request: a list of MaxBatchFiles indices.
const maxBatchBody = 1 << 20

type batchRequest struct {
	Magnet       string `json:"magnet"`
	InfoHash     string `json:"infoHash"`
	FileIndices  []int  `json:"fileIndices"`
	All          bool   `json:"all"`
	AccountID    string `json:"accountId"`
	LogicalID    string `json:"logicalId"`
	Seed         bool   `json:"seed"`
	TargetNodeID string `json:"targetNodeId"`
	Subdir       string `json:"subdir"` // folder under the destination
	// Restage names the only files to stage again if cancelled (absent: all).
	Restage *[]int `json:"restage"`
}

// batchView is what the page polls of a batch job.
type batchView struct {
	ID         string          `json:"id"`
	Status     string          `json:"status"`
	Total      int             `json:"total"`
	Done       int             `json:"done"`
	Created    int             `json:"created"`
	Existing   int             `json:"existing"`
	Skipped    int             `json:"skipped"`
	Failed     int             `json:"failed"`
	FirstError string          `json:"firstError,omitempty"`
	Files      []batchFileView `json:"files,omitempty"`
	Error      string          `json:"error,omitempty"`
	StartedAt  time.Time       `json:"startedAt"`
	FinishedAt *time.Time      `json:"finishedAt,omitempty"`
}

// batchFileView is a file the batch did not create: "failed" with the reason,
// "skipped" (empty, or cancelled and left so) or "existing" with the folder it is published in.
type batchFileView struct {
	Index  int    `json:"index"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	Folder string `json:"folder,omitempty"`
}

func batchFileViews(files []publicationbatch.File) []batchFileView {
	out := make([]batchFileView, len(files))
	for i, f := range files {
		out[i] = batchFileView{Index: f.Index, Status: "existing", Error: f.Error, Folder: f.Folder}
		switch {
		case f.Error != "":
			out[i].Status = "failed"
		case f.Skipped:
			out[i].Status = "skipped"
		}
	}
	return out
}

func batchViewOf(s publicationbatch.Snapshot) batchView {
	p := s.Progress
	return batchView{ID: s.ID, Status: s.Status, Total: p.Total, Done: p.Done, Created: p.Created, Existing: p.Existing,
		Skipped: p.Skipped, Failed: p.Failed, FirstError: p.FirstError, Files: batchFileViews(p.Files), Error: s.Error, StartedAt: s.StartedAt, FinishedAt: s.FinishedAt}
}

// registerPublicationBatch mounts:
//
//	POST /publication/direct/batch       {magnet, infoHash, fileIndices | all, accountId, logicalId, seed?, targetNodeId?, subdir?, restage?} → 202 job
//	GET  /publication/direct/batch/:id   the job's progress (its owner only)
//
// The request is checked (grant, node, shape) before the 202; the job then
// resolves the metainfo and creates every intent on the server, whether or
// not the page that asked is still open.
func registerPublicationBatch(p *gin.RouterGroup, deps PublicationUserDeps) {
	b := deps.Batches
	p.POST("/direct/batch", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBatchBody)
		var req batchRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPublication)
			return
		}
		user := c.GetInt64(publicationUserKey)
		prepared, err := b.Validate(c.Request.Context(), user, publicationrequest.DirectBatchRequest{
			Magnet: req.Magnet, InfoHash: req.InfoHash, FileIndices: req.FileIndices, All: req.All,
			Account: req.AccountID, Logical: req.LogicalID, TargetNode: req.TargetNodeID, Subdir: req.Subdir, Restage: req.Restage})
		if err != nil {
			respondPublication(c, err)
			return
		}
		// The seed request is part of what is asked: the same files asked
		// with seeding is another batch, never folded into one without it.
		snap, err := b.Runner.Start(user, batchKey(prepared.Key(), req.Seed), batchJob(prepared, user, req.Seed, deps.Seeds))
		if errors.Is(err, publicationbatch.ErrBusy) {
			httpshared.RespondErrorMessage(c, http.StatusTooManyRequests, "too many Drive requests are being prepared; try again shortly")
			return
		}
		if err != nil {
			publicationInternal(c, err)
			return
		}
		c.JSON(http.StatusAccepted, batchViewOf(snap))
	})
	p.GET("/direct/batch/:id", func(c *gin.Context) {
		snap, ok := b.Runner.Get(c.GetInt64(publicationUserKey), c.Param("id"))
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, "batch not found")
			return
		}
		c.JSON(http.StatusOK, batchViewOf(snap))
	})
}

func batchKey(key string, seed bool) string {
	if seed {
		return key + "\x00seed"
	}
	return key
}

// batchJob runs a prepared batch, asking for seeding where requested and
// turning its errors into the texts the single-file route answers with.
func batchJob(prepared PreparedBatch, user int64, seed bool, seeds PublicationSeeds) publicationbatch.RunFunc {
	return func(ctx context.Context, report func(publicationbatch.Progress)) (publicationbatch.Progress, string) {
		var each func(publicationintent.Intent)
		if seed && seeds != nil {
			each = func(in publicationintent.Intent) { requestSeedQuietly(ctx, seeds, user, in) }
		}
		var texts errorTexts
		p, err := prepared.Run(ctx, func(p publicationrequest.BatchProgress) { report(texts.progressOf(ctx, p)) }, each)
		out := texts.progressOf(ctx, p)
		if err != nil {
			return out, batchErrorText(ctx, err)
		}
		return out, ""
	}
}

// errorTexts turns a batch's per-file errors into their texts ONCE: the
// progress is reported after every file, and an unknown error is logged.
type errorTexts struct {
	set   bool
	text  string
	files []publicationbatch.File
}

func (e *errorTexts) progressOf(ctx context.Context, p publicationrequest.BatchProgress) publicationbatch.Progress {
	out := publicationbatch.Progress{Total: p.Total, Done: p.Done, Created: p.Created, Existing: p.Existing, Skipped: p.Skipped, Failed: p.Failed}
	if p.FirstError == nil {
		out.Files = e.filesOf(p.Files)
		return out
	}
	// FirstError is set once and never changes afterwards.
	if !e.set {
		e.set, e.text = true, batchErrorText(ctx, p.FirstError)
	}
	out.FirstError = e.text
	out.Files = e.filesOf(p.Files)
	return out
}

// filesOf adds the files reported since the last call. A reason the owner
// cannot read (an internal error) is the generic text; FirstError logged it.
func (e *errorTexts) filesOf(files []publicationrequest.FileResult) []publicationbatch.File {
	for _, f := range files[len(e.files):] {
		out := publicationbatch.File{Index: f.Index, Folder: f.Folder, Skipped: f.Skipped}
		if f.Err != nil {
			out.Error = genericBatchError
			if _, msg, ok := publicationErrorMessage(f.Err); ok {
				out.Error = msg
			}
		}
		e.files = append(e.files, out)
	}
	return e.files
}

const genericBatchError = "publication unavailable"

// batchErrorText is the user-facing text of a batch error: the same as the
// single-file route's for a known refusal, a generic one otherwise (logged).
func batchErrorText(ctx context.Context, err error) string {
	if _, msg, ok := publicationErrorMessage(err); ok {
		return msg
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "the batch was interrupted; ask again to resume it"
	}
	slog.ErrorContext(ctx, "publication batch failed", "err", err)
	return genericBatchError
}

// RequestSeedQuietly is requestSeedQuietly for the watch folder's Drive
// batches (a _seed drop).
func RequestSeedQuietly(ctx context.Context, seeds PublicationSeeds, user int64, in publicationintent.Intent) {
	requestSeedQuietly(ctx, seeds, user, in)
}

// requestSeedQuietly asks to keep seeding a published file; a file that
// cannot seed (yet) is not an error of the batch.
func requestSeedQuietly(ctx context.Context, seeds PublicationSeeds, user int64, in publicationintent.Intent) {
	if in.SeedRequested {
		return
	}
	var err error
	if svc, ok := seeds.(publicationintent.SeedRequests); ok && in.BatchOrder != nil {
		err = svc.RequestBatchSeed(ctx, in.BatchOrder, in.ID)
	} else {
		_, err = seeds.RequestSeed(ctx, user, in.ID)
	}
	if err != nil && !errors.Is(err, publicationintent.ErrNotSeedable) && !errors.Is(err, publicationintent.ErrNotSwarmSource) &&
		!errors.Is(err, publicationintent.ErrConflict) && !errors.Is(err, publicationintent.ErrSeedNotGranted) {
		slog.WarnContext(ctx, "publication batch: seed request failed", "intent", in.ID, "err", err)
	}
}
