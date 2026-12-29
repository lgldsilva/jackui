package handlers

import (
	"crypto/rand"
	"errors"
	"log"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloadpurge"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

const (
	maxRemovals    = 16               // running or waiting, all users
	removalsAtOnce = 2                // the rest wait: one with a slow disk holds up nobody else
	removalKept    = 10 * time.Minute // a finished one stays readable this long
)

// removalWait is how long a request waits for a removal before it answers that
// the removal still runs. A variable only so a test can change it.
var removalWait = 4 * time.Second

// filePurger is the part of downloadpurge.Purger the handlers use.
type filePurger interface {
	RemoveOwned(req downloadpurge.Request) (downloadpurge.Report, error)
}

// Removals runs the removals that also delete files, a few at a time. A pack can
// have thousands of files, so the work does not depend on the request: past
// removalWait it answers 202 with an id to ask for. They live in memory only:
// after a restart the id is unknown, and the client must say so.
type Removals struct {
	purger filePurger
	mounts RemovalMounts
	turn   chan struct{} // one per removal running
	now    func() time.Time
	stop   chan struct{} // closed by Stop
	mu     sync.Mutex
	closed bool
	jobs   map[string]*removal
}

// RemovalMounts is what a removal needs to know of the mounts; either may be nil.
type RemovalMounts struct {
	// Rule tells what the caller may delete.
	Rule func(c *gin.Context) downloadpurge.Rule
	// Changed runs once files were deleted, wherever they were.
	Changed func()
}

// removal is one request; done closes once the fields after it are set.
type removal struct {
	id       string
	owner    int
	done     chan struct{}
	finished time.Time
	report   downloadpurge.Report
	failure  string
	code     int
}

// NewRemovals returns the runner; a nil purger refuses every request.
func NewRemovals(p filePurger, m RemovalMounts) *Removals {
	return &Removals{purger: p, mounts: m, now: time.Now, turn: make(chan struct{}, removalsAtOnce), stop: make(chan struct{}), jobs: map[string]*removal{}}
}

// start answers the request to remove the torrents of ids, its user's, with their
// files. selection is what the user confirmed: see DownloadsRemovalPreview.
const (
	errSelectionRequired = "selection is required: ask for a preview first"
	errSelectionChanged  = "the downloads changed since they were confirmed; nothing was removed"
)

func (r *Removals) start(c *gin.Context, ids []int, selection string) {
	switch {
	case r == nil || r.purger == nil:
		httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, "deleting files is not available here; nothing was removed")
		return
	case len(ids) == 0:
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "ids is required")
		return
	case selection == "":
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, errSelectionRequired)
		return
	}
	owner, _, _ := auth.UserIDFromCtx(c)
	job := r.add(owner)
	if job == nil {
		httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, "too many removals running, or the server is stopping; nothing was removed")
		return
	}
	req := downloadpurge.Request{Owner: owner, IDs: ids, Selection: selection, Stop: r.stop}
	if claims, ok := auth.ClaimsFromCtx(c); ok {
		req.Folder = claims.Username
	}
	if r.mounts.Rule != nil {
		req.Rule = r.mounts.Rule(c) // now: c is gone once the request is answered
	}
	go r.run(job, req)
	respondRemoval(c, job)
}

// Status handles GET /api/downloads/removals/:id: like the request that started
// it, it answers as soon as the removal is over, or 202 after removalWait.
func (r *Removals) Status() gin.HandlerFunc {
	return func(c *gin.Context) {
		owner, _, _ := auth.UserIDFromCtx(c)
		job := r.find(c.Param("id"))
		if job == nil || job.owner != owner {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, ErrNotFound)
			return
		}
		respondRemoval(c, job)
	}
}

func (r *Removals) find(id string) *removal {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.forget()
	return r.jobs[id]
}

// forget drops the reports kept long enough and counts the removals not over yet.
// Caller holds mu.
func (r *Removals) forget() (running int) {
	for id, job := range r.jobs {
		switch {
		case job.finished.IsZero():
			running++
		case r.now().Sub(job.finished) > removalKept:
			delete(r.jobs, id)
		}
	}
	return running
}

// Stop refuses new removals and tells the running ones to stop at the next file;
// it waits for them up to limit. The files left are kept, and their reports say so.
func (r *Removals) Stop(limit time.Duration) {
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		close(r.stop)
	}
	jobs := slices.Collect(maps.Values(r.jobs))
	r.mu.Unlock()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for _, job := range jobs {
		select {
		case <-job.done:
		case <-timer.C:
			log.Printf("downloads: a removal with files still runs after %s", limit)
			return
		}
	}
}

func (r *Removals) add(owner int) *removal {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.forget() >= maxRemovals || r.closed {
		return nil
	}
	job := &removal{id: rand.Text(), owner: owner, done: make(chan struct{})}
	r.jobs[job.id] = job
	return job
}

func (r *Removals) run(job *removal, req downloadpurge.Request) {
	r.turn <- struct{}{}
	defer func() { <-r.turn }()
	job.fail(http.StatusInternalServerError, "the removal stopped before the end; check which files are left")
	defer func() {
		if p := recover(); p != nil {
			log.Printf("downloads: removal with files panicked: user=%d: %v", job.owner, p)
		}
		r.mu.Lock()
		job.finished = r.now()
		r.mu.Unlock()
		close(job.done)
	}()
	select {
	case <-r.stop: // it was still waiting for its turn
		job.fail(http.StatusServiceUnavailable, "the server is stopping; nothing was removed")
		return
	default:
	}
	report, err := r.purger.RemoveOwned(req)
	switch {
	case errors.Is(err, downloadpurge.ErrSelectionChanged):
		job.fail(http.StatusConflict, errSelectionChanged)
	case err != nil:
		log.Printf("downloads: removal with files: user=%d: %v", job.owner, err)
		job.fail(http.StatusInternalServerError, "the downloads could not be removed; no file was deleted")
	default:
		job.fail(0, "")
	}
	logRemoval(job.owner, report)
	report.Results = nil // for the log only: it names paths
	job.report = report
	if r.mounts.Changed != nil && slices.ContainsFunc(report.Torrents, func(t downloadpurge.Torrent) bool { return t.DeletedFiles > 0 }) {
		r.mounts.Changed()
	}
}

func (j *removal) fail(code int, why string) { j.code, j.failure = code, why }

func logRemoval(owner int, rep downloadpurge.Report) {
	log.Printf("downloads: removal with files: user=%d total=%d deleted=%d skipped=%d", owner, rep.Total, rep.Deleted, len(rep.Skipped))
	for _, res := range rep.Results {
		if res.Deleted > 0 {
			log.Printf("downloads: removed %d files of %q (download %d)", res.Deleted, res.Row.Name, res.Row.ID)
		}
		if res.Err != nil {
			log.Printf("downloads: kept files of %q (download %d): %v", res.Row.FilePath, res.Row.ID, res.Err)
		}
	}
}

func respondRemoval(c *gin.Context, job *removal) {
	timer := time.NewTimer(removalWait)
	defer timer.Stop()
	select {
	case <-job.done:
	case <-c.Request.Context().Done():
		c.Abort()
		return
	case <-timer.C:
		c.JSON(http.StatusAccepted, gin.H{"done": false, "removal": job.id})
		return
	}
	if job.failure != "" {
		// done tells this end of the removal from a request that failed on its way.
		c.JSON(job.code, gin.H{"done": true, "error": job.failure})
		return
	}
	c.JSON(http.StatusOK, struct {
		Done bool `json:"done"`
		downloadpurge.Report
	}{true, job.report})
}

// DownloadsRemovalPreview handles POST /api/downloads/removals/preview {ids}: what
// removing the torrents of these rows would take from the caller's list, which the
// page may show only in part. selection goes back with the confirmed removal, and a
// different one by then removes nothing. archived and archivedLeft count the
// archived rows that go and that stay: the page may not have seen them archived.
func DownloadsRemovalPreview(store *downloads.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			IDs []int `json:"ids"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "ids is required")
			return
		}
		owner, _, _ := auth.UserIDFromCtx(c)
		rows, archivedLeft, err := store.TorrentRows(c.Request.Context(), owner, req.IDs)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		size, archived, torrents := int64(0), 0, map[string]bool{}
		for _, d := range rows {
			size += d.FileSize
			torrents[d.InfoHash] = true
			if d.Archived() {
				archived++
			}
		}
		c.JSON(http.StatusOK, gin.H{"rows": len(rows), "torrents": len(torrents), "size": size, "archived": archived, "archivedLeft": archivedLeft, "selection": downloads.SelectionOf(rows)})
	}
}
