package streamer

import (
	"context"
	"os"
	"slices"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/torrentcap"
)

type twinJob struct {
	ctx        context.Context
	cancel     context.CancelFunc
	candidates []replacement
	done       chan struct{}
}

// TwinPaths returns the non-empty files a wanted replacement actually reads.
// The handle may still use a former owner's copy after their links are gone.
func (s *Streamer) TwinPaths(wanted map[metainfo.Hash][]int64) map[metainfo.Hash]map[string]int64 {
	var paths map[metainfo.Hash]map[string]int64
	if len(wanted) == 0 {
		return nil
	}
	for old, saved := range s.replacements() {
		if !slices.ContainsFunc(saved, func(r replacement) bool { return slices.Contains(wanted[old], r.owner) }) {
			continue
		}
		seed, layout := s.relocatedSeed(old)
		if seed == nil {
			continue
		}
		if paths == nil {
			paths = make(map[metainfo.Hash]map[string]int64)
		}
		files := make(map[string]int64, len(layout))
		for i, f := range seed.Files() {
			if f.Length() > 0 {
				files[layout[i]] = f.Length()
			}
		}
		paths[old] = files
	}
	return paths
}

// WithdrawTwin stops both a pending opening and an existing twin immediately.
func (s *Streamer) WithdrawTwin(old metainfo.Hash) {
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	s.cancelTwinJobLocked(old)
	s.closeTwinLocked(old)
}

func (s *Streamer) cancelTwinJobLocked(old metainfo.Hash) {
	if job := s.twinJobs[old]; job != nil {
		job.cancel()
		delete(s.twinJobs, old)
	}
}

// SyncTwins withdraws revoked replacements immediately. Layout checks run
// off the publication tick, at most once per unchanged pack.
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
			s.cancelTwinJobLocked(old)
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
	s.twinMu.Lock()
	defer s.twinMu.Unlock()
	if s.twinJobs[old] != job {
		return
	}
	delete(s.twinJobs, old)
	if !running {
		s.closeTwinLocked(old)
	}

	for r, reason := range status {
		// A read can fail just before this worker publishes its verdict.
		if reason == "seeding" && s.twins[old] == nil && s.twinStatus[r] == "unavailable" {
			continue
		}
		s.twinStatus[r] = reason
	}
}

// Bound the whole opening, including the raw .torrent buffers allocated
// before torrentcap's large-parse gate. Healthy twins never need a slot.
var twinOpenSlots = make(chan struct{}, 2)

func (s *Streamer) loadTwin(ctx context.Context, seed *torrent.Torrent, r replacement, layout map[int]string) string {
	old := seed.InfoHash()
	s.mu.Lock()
	e := s.active[old]
	if e == nil || e.t != seed {
		s.mu.Unlock()
		return "unavailable"
	}
	retry := e.twinRetry
	s.mu.Unlock()
	if time.Now().Before(retry.next) || retry.read.Length > 0 && !s.retryTwinRead(ctx, seed, retry, layout[retry.file]) {
		return "unavailable"
	}
	select {
	case twinOpenSlots <- struct{}{}:
		defer func() { <-twinOpenSlots }()
	case <-ctx.Done():
		return "waiting"
	}
	mi, err := r.load(ctx)
	if err == torrentcap.ErrBusy {
		return "waiting"
	}
	if err != nil {
		return "invalid"
	}
	tw := &seedTwin{ctx: ctx, seed: seed, tiers: mi.UpvertedAnnounceList(), from: r}
	return s.openTwin(old, tw, mi, layout)
}

// Whichever path closes N first must retain its failed block. Cancel any
// concurrent opening so its earlier stat results cannot clear the failure.
func (s *Streamer) deferTwinRead(old metainfo.Hash, seed *torrent.Torrent, failure packRetry) {
	if job := s.twinJobs[old]; job != nil {
		job.cancel()
	}
	s.setPackRetry(s.lifetimeCtx, seed, failure.failed(failure.file, time.Now()))
}

// Retry only the failed block before parsing metainfo or scanning the pack.
// Saturation leaves the pending probe intact without increasing its delay.
func (s *Streamer) retryTwinRead(ctx context.Context, seed *torrent.Torrent, retry packRetry, path string) bool {
	select {
	case packReadSlots <- struct{}{}:
	default:
		return false
	}
	probe, cancel := context.WithTimeout(ctx, packReadTimeout)
	defer cancel()
	done := make(chan bool, 1)
	go func() {
		defer func() { <-packReadSlots }()
		f, err := os.Open(path)
		if err == nil {
			err = readPackBlock(f, make([]byte, retry.read.Length), retry.read.Start)
			_ = f.Close()
		}
		done <- err == nil
	}()
	select {
	case ok := <-done:
		if ok && probe.Err() == nil {
			s.setPackRetry(ctx, seed, packRetry{})
			return true
		}
	case <-probe.Done():
	}
	s.setPackRetry(ctx, seed, retry.failed(retry.file, time.Now()))
	return false
}
