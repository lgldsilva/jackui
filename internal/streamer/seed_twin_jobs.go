package streamer

import (
	"context"
	"slices"

	"github.com/anacrolix/torrent/metainfo"
)

type twinJob struct {
	ctx        context.Context
	cancel     context.CancelFunc
	candidates []replacement
	done       chan struct{}
}

// SyncTwins withdraws revoked replacements immediately. Layout checks and
// recovery run off the publication tick, at most once per unchanged pack.
func (s *Streamer) SyncTwins(wanted map[metainfo.Hash][]int64) {
	if s.client == nil {
		return
	}
	saved := s.replacements()
	status := map[replacement]string{}
	for old, of := range saved {
		for _, r := range of {
			status[r] = "waiting"
		}
		saved[old] = s.usable(old, of, wanted[old])
	}
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	s.withdrawTwinsLocked(saved)
	s.queueTwinsLocked(saved, status)
	s.twinStatus = status
}

func (s *Streamer) withdrawTwinsLocked(saved map[metainfo.Hash][]replacement) {
	for old, job := range s.twinJobs {
		if !slices.Equal(job.candidates, saved[old]) {
			job.cancel()
			delete(s.twinJobs, old)
		}
	}
	for old, tw := range s.twins {
		if !slices.Contains(saved[old], tw.from) {
			s.closeTwinLocked(old)
		}
	}
}

func (s *Streamer) queueTwinsLocked(saved map[metainfo.Hash][]replacement, status map[replacement]string) {
	if s.twinJobs == nil {
		s.twinJobs = map[metainfo.Hash]*twinJob{}
	}
	for old, of := range saved {
		for _, r := range of {
			if previous := s.twinStatus[r]; previous != "" {
				status[r] = previous
			}
		}
		if len(of) == 0 || s.twinJobs[old] != nil {
			continue
		}
		ctx, cancel := context.WithCancel(s.lifetimeCtx)
		job := &twinJob{ctx: ctx, cancel: cancel, candidates: of, done: make(chan struct{})}
		s.twinJobs[old] = job
		go s.runTwinJob(old, job)
	}
}

func (s *Streamer) runTwinJob(old metainfo.Hash, job *twinJob) {
	defer close(job.done)
	defer job.cancel()
	status := map[replacement]string{}
	running := false
	for _, r := range job.candidates {
		if job.ctx.Err() != nil {
			break
		}
		status[r] = "busy"
		if !running {
			status[r] = s.keepTwin(job.ctx, old, r)
			running = status[r] == "seeding"
		}
	}
	if !running && job.ctx.Err() == nil {
		s.closeFailedTwin(old, job)
		s.recoverSeed(job.ctx, old)
	}
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	if s.twinJobs[old] != job {
		return
	}
	delete(s.twinJobs, old)

	for r, reason := range status {
		// A read can fail just before this worker publishes its verdict.
		if reason == "seeding" && s.twins[old] == nil && s.twinStatus[r] == "unavailable" {
			continue
		}
		s.twinStatus[r] = reason
	}
}

func (s *Streamer) closeFailedTwin(old metainfo.Hash, job *twinJob) {
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	if s.twinJobs[old] == job {
		s.closeTwinLocked(old)
	}
}
