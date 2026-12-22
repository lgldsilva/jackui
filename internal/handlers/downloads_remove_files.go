package handlers

import (
	"crypto/rand"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloadpurge"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

const (
	maxRemovals = 16               // running or waiting, all users
	removalKept = 10 * time.Minute // a finished one stays readable this long
)

// removalWait is how long a request waits for a removal before it answers that
// the removal still runs. A variable only so a test can change it.
var removalWait = 4 * time.Second

// filePurger is the part of downloadpurge.Purger the handlers use.
type filePurger interface {
	RemoveOwned(req downloadpurge.Request) (downloadpurge.Report, error)
}

// Removals runs the removals that also delete files, one at a time. A pack can
// have thousands of files, so the work does not depend on the request: past
// removalWait it answers 202 with an id to ask for. They live in memory only:
// after a restart the id is unknown, and the client must say so.
type Removals struct {
	purger filePurger
	mounts RemovalMounts
	turn   sync.Mutex // one removal runs at a time
	now    func() time.Time
	mu     sync.Mutex
	jobs   map[string]*removal
}

// RemovalMounts is what a removal needs to know of the mounts; either may be nil.
type RemovalMounts struct {
	// Rule tells which folders outside the download roots the caller may delete from.
	Rule func(c *gin.Context) downloadpurge.Mounts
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
}

// NewRemovals returns the runner; a nil purger refuses every request.
func NewRemovals(p filePurger, m RemovalMounts) *Removals {
	return &Removals{purger: p, mounts: m, now: time.Now, jobs: map[string]*removal{}}
}

// start answers the request to remove the torrents of ids, its user's, with their
// files.
func (r *Removals) start(c *gin.Context, ids []int) {
	switch {
	case r == nil || r.purger == nil:
		httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, "deleting files is not available here; nothing was removed")
		return
	case len(ids) == 0:
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "ids is required")
		return
	}
	owner, _, _ := auth.UserIDFromCtx(c)
	job := r.add(owner)
	if job == nil {
		httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, "too many removals running; nothing was removed")
		return
	}
	req := downloadpurge.Request{Owner: owner, IDs: ids}
	if r.mounts.Rule != nil {
		req.Mounts = r.mounts.Rule(c) // now: c is gone once the request is answered
	}
	go r.run(job, req)
	respondRemoval(c, job)
}

// Status handles GET /api/downloads/removals/:id: like the request that started
// it, it answers as soon as the removal is over, or 202 after removalWait.
func (r *Removals) Status() gin.HandlerFunc {
	return func(c *gin.Context) {
		owner, _, _ := auth.UserIDFromCtx(c)
		r.mu.Lock()
		job := r.jobs[c.Param("id")]
		r.mu.Unlock()
		if job == nil || job.owner != owner {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, ErrNotFound)
			return
		}
		respondRemoval(c, job)
	}
}

func (r *Removals) add(owner int) *removal {
	r.mu.Lock()
	defer r.mu.Unlock()
	running := 0
	for id, job := range r.jobs {
		switch {
		case job.finished.IsZero():
			running++
		case r.now().Sub(job.finished) > removalKept:
			delete(r.jobs, id)
		}
	}
	if running >= maxRemovals {
		return nil
	}
	job := &removal{id: rand.Text(), owner: owner, done: make(chan struct{})}
	r.jobs[job.id] = job
	return job
}

func (r *Removals) run(job *removal, req downloadpurge.Request) {
	r.turn.Lock()
	defer r.turn.Unlock()
	job.failure = "the removal stopped before the end; check which files are left"
	defer func() {
		if p := recover(); p != nil {
			log.Printf("downloads: removal with files panicked: user=%d: %v", job.owner, p)
		}
		r.mu.Lock()
		job.finished = r.now()
		r.mu.Unlock()
		close(job.done)
	}()
	report, err := r.purger.RemoveOwned(req)
	job.report, job.failure = report, ""
	if err != nil {
		log.Printf("downloads: removal with files: user=%d: %v", job.owner, err)
		job.failure = "the downloads could not be read; nothing was removed"
	}
	logRemoval(job.owner, report)
	if r.mounts.Changed != nil && slices.ContainsFunc(report.Torrents, func(t downloadpurge.Torrent) bool { return t.DeletedFiles > 0 }) {
		r.mounts.Changed()
	}
}

func logRemoval(owner int, rep downloadpurge.Report) {
	log.Printf("downloads: removal with files: user=%d total=%d deleted=%d failed=%d skipped=%d", owner, rep.Total, rep.Deleted, len(rep.Failed), len(rep.Skipped))
	if rep.RowErr != nil {
		log.Printf("downloads: removal with files: user=%d: %v", owner, rep.RowErr)
	}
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
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, job.failure)
		return
	}
	c.JSON(http.StatusOK, struct {
		Done bool `json:"done"`
		downloadpurge.Report
	}{true, job.report})
}
