package transcode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/metrics/events"
)

// launch starts (or restarts) ffmpeg at segment `startSeg` and wires the exit
// watcher. Caller must hold no session lock. The watcher only marks the
// session closed if no newer launch superseded it (generation check), so a
// seek-restart doesn't look like the encoder dying for good.
func (s *HLSSession) launch(startSeg int) error {
	s.mu.Lock()
	if s.dead {
		s.mu.Unlock()
		return errSessionStopped
	}
	s.mu.Unlock()
	ffctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	// fixed/config binary; user values are operands of -i or integers; exec without shell
	cmd := exec.CommandContext(ffctx, s.spec.ffmpegPath, s.spec.args(startSeg)...)
	log.Printf("hls: ffmpeg %s", strings.Join(s.spec.args(startSeg), " "))
	oom := newOOMWatcher("hls/" + s.Key + " ")
	cmd.Stderr = oom
	var copied io.Reader
	if s.spec.long != nil {
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			cancel()
			return fmt.Errorf("ffmpeg pipe: %w", err)
		}
		copied = pipe
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return fmt.Errorf("ffmpeg start: %w", err)
	}
	if s.afterStart != nil {
		s.afterStart(cmd)
	}
	s.mu.Lock()
	// Re-check after Start: a reap may have landed in between. stop() already
	// snapshotted the OLD Cmd, so this brand-new encoder is ours to kill.
	if s.dead {
		s.mu.Unlock()
		cancel() // CommandContext kills the process; Wait reaps it.
		go func() { _ = cmd.Wait() }()
		return errSessionStopped
	}
	s.Cmd = cmd
	s.Cancel = cancel
	s.done = done
	s.oomDetector = oom
	s.startSeg = startSeg
	// Relaunching clears the "dead encoder" flag: a previous run may have ended
	// (closed=true) and this one resurrects it (e.g. a seek into a hole after the
	// ffmpeg completed near the end). Without this the session stays marked
	// closed and the GC reaps it. A previous hard exit no longer counts either.
	s.closed = false
	s.exitErr = nil
	s.gen++
	s.encodingSince = time.Now()
	myGen := s.gen
	s.mu.Unlock()

	if copied != nil {
		go s.superviseCopy(ffctx, cancel, cmd, copied, startSeg, myGen, done)
		return nil
	}
	go func() {
		err := cmd.Wait()
		s.mu.Lock()
		// Only this launch's natural exit closes the session — a later restart
		// (higher gen) means this exit was an intentional kill, not the end.
		superseded := s.gen != myGen
		if !superseded {
			s.closed = true
		}
		s.mu.Unlock()
		close(done)
		// CUDA-OOM recovery: ffmpeg died trying to create a hardware decoder with
		// no VRAM. Relaunch the SAME session in software decode (NVENC still
		// encodes) so playback succeeds. Only for a non-superseded HW-decode run
		// that actually failed; tryRecoverFromCUDAOOM no-ops otherwise (and only
		// downgrades once).
		if err != nil && !superseded && s.tryRecoverFromCUDAOOM(ffctx, oom, startSeg, myGen) {
			return
		}
		if err != nil && !errors.Is(ffctx.Err(), context.Canceled) && !superseded {
			log.Printf("hls: ffmpeg exited for session %q: %v", s.Key, err)
			events.HLSSessionFailed(events.HLSFailFFmpegExit)
			s.mu.Lock()
			s.exitErr = err
			s.mu.Unlock()
		}
	}()
	return nil
}

// tryRecoverFromCUDAOOM relaunches the session in SOFTWARE decode after ffmpeg
// failed creating a hardware decoder (CUDA_ERROR_OUT_OF_MEMORY / hwaccel init
// error). It only fires when: the run was NOT cancelled by us, the stderr shows
// the recoverable signature, the spec was using HW decode, and we haven't
// already downgraded this session. On a match it flips spec.swDecode, returns
// the held GPU slot (the HW decoder it couldn't allocate), clears `closed` and
// relaunches at the same segment. Returns true when it took over the recovery
// (caller must not log the exit as a hard failure).
// myGen is the generation of the run whose death triggered the recovery: a
// concurrent seek-restart bumps s.gen, and a recovery for a superseded run
// must not relaunch over the newer encoder.
func (s *HLSSession) tryRecoverFromCUDAOOM(ffctx context.Context, oom *oomWatcher, startSeg, myGen int) bool {
	if errors.Is(ffctx.Err(), context.Canceled) || oom == nil || !oom.sawOOM() {
		return false
	}
	// Serialize against seek-restarts: RestartAt holds restartMu across its
	// cancel→wait→launch sequence, so once we hold it, either a concurrent
	// seek-restart ALREADY bumped s.gen past myGen (we bail below) or it can't
	// interleave between our check and the relaunch. Without this a recovery
	// racing a seek relaunched the OLD segment over the newer encoder — two
	// ffmpegs, one of them uncancellable from the session's point of view.
	s.restartMu.Lock()
	defer s.restartMu.Unlock()
	s.mu.Lock()
	if s.dead || s.gen != myGen || s.swFallbackTried || s.spec == nil || s.spec.swDecode {
		s.mu.Unlock()
		return false
	}
	s.swFallbackTried = true
	s.spec.swDecode = true
	s.mu.Unlock()

	// The HW decoder failed to allocate — give the slot back so another session
	// can use the VRAM this one no longer holds.
	s.releaseGPUSlot()
	log.Printf("hls: CUDA-OOM on session %q — retrying with software decode (NVENC still encodes)", s.Key)
	events.HLSSessionFailed(events.HLSFailCUDAOOM)
	if err := s.launch(startSeg); err != nil {
		log.Printf("hls: software-decode relaunch of %q failed: %v", s.Key, err)
		events.HLSSessionFailed(events.HLSFailRelaunchError)
	}
	return true
}

// hlsForwardSeekThreshold is how many segments PAST the highest one on disk a
// request must be before we treat it as a real forward seek (and restart the
// encoder) instead of the player's normal read-ahead buffering. The sequential
// encoder reaches anything within this window on its own, so restarting for it
// just thrashes ffmpeg — killing the run that was about to produce the segment.
// Generous (~2 min) so Safari's aggressive VOD buffering never trips it.
// (Was a tiny aheadWindow=2, which made every buffer-ahead request restart the
// encoder, producing a cascade where NO segment ever finished — playback froze
// and the player bailed.)
const hlsForwardSeekThreshold = 30

// hlsRestartCooldown debounces restarts so the burst of parallel segment
// requests a seek fires (around the target) doesn't spawn competing encoders.
const hlsRestartCooldown = 3 * time.Second

// hlsInitialPrefetchWindow is the brief interval where Safari's far-forward
// request is known to be speculative startup prefetch. After it expires, a
// far-forward request is a user seek even if the sequential encoder has not
// yet reached the normal read-ahead threshold.
const hlsInitialPrefetchWindow = 5 * time.Second

// EnsureSegment makes sure an encoder is (or will soon be) producing segment
// `idx`. The segment handler calls this when `idx` isn't on disk yet. It only
// restarts the encoder for a real seek: backward (idx < startSeg — the encoder
// already passed it and won't return) or a far-forward jump (beyond the
// read-ahead window). Everything in between is normal buffering — the running
// sequential encoder will reach it, so we let the caller wait.
func (s *HLSSession) EnsureSegment(idx int) {
	if s.spec == nil || !s.spec.vod || idx < 0 {
		return
	}
	s.mu.Lock()
	start := s.startSeg
	closed := s.closed
	startedAt := s.StartedAt
	copyFailed := s.copyFailed
	s.lastRequested = idx
	s.mu.Unlock()
	if p := s.longPlan(); copyFailed || (p != nil && idx >= p.segments()) {
		return
	}
	// Relaunch when: the encoder died (closed — e.g. finished transcoding after a
	// seek near the end, leaving the middle without segments); backward seek
	// (idx < start, the sequential encoder already passed it and won't return);
	// or forward seek beyond the read-ahead window. Without the `closed` case, a
	// segment in a hole left by seeks 404s forever — and Safari, in VOD, doesn't
	// refetch the static playlist to respawn the session → playback freezes.
	if closed || idx < start || s.pastReadAhead(idx, s.highestSeg()) {
		// Native HLS prefetch guard: Safari/iOS requests a segment FAR ahead right
		// at the start of playback. Relaunching to serve it abandons the sequential
		// encode of seg 0 that the player actually needs → restart thrash
		// (forward/back) + stall at t≈0 (video only unlocked after ~minutes).
		// While still encoding FROM THE START (start==0) with little produced,
		// we treat the big jump as prefetch and let the sequential encode
		// continue — the player's real (low) position keeps being served. Backward
		// seeks and seeks after the encode has advanced still relaunch normally.
		// A planned copy has its first segment before anyone sees the playlist, so
		// there an early jump is a resume and must be served.
		if s.longPlan() == nil && !closed && start == 0 && time.Since(startedAt) < hlsInitialPrefetchWindow && s.pastReadAhead(idx, s.highestSeg()) && s.highestSeg() < hlsForwardSeekThreshold {
			return
		}
		_ = s.RestartAt(idx)
	}
}

// highestSeg returns the largest segment produced by the active ffmpeg
// invocation, or startSeg-1 when it has not produced one yet. Older seek
// segments intentionally remain reusable on disk, but must not make a new
// encoder appear farther ahead than it is.
func (s *HLSSession) highestSeg() int {
	s.mu.Lock()
	since := s.encodingSince
	start := s.startSeg
	s.mu.Unlock()
	entries, _ := os.ReadDir(s.Dir)
	hi := start - 1
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || (!since.IsZero() && info.ModTime().Before(since)) {
			continue
		}
		if n, ok := parseSegName(e.Name()); ok && n > hi {
			hi = n
		}
	}
	return hi
}

// IsVOD reports whether this session serves a finite VOD playlist (full
// seekbar) vs the incremental EVENT/live playlist. Decided once at start from
// the VOD policy + known duration; handler and encoder read this single flag.
func (s *HLSSession) IsVOD() bool { return s.spec != nil && s.spec.vod }

// ParseSegIndex is the exported form of parseSegName for handlers that need to
// map a requested segment filename back to its index.
func ParseSegIndex(name string) (int, bool) { return parseSegName(name) }

// parseSegName extracts N from "seg_00042.ts". Returns ok=false for anything
// else (index.m3u8, temp files, etc.).
func parseSegName(name string) (int, bool) {
	if !strings.HasPrefix(name, "seg_") || !strings.HasSuffix(name, ".ts") {
		return 0, false
	}
	n, err := strconv.Atoi(name[len("seg_") : len(name)-len(".ts")])
	if err != nil {
		return 0, false
	}
	return n, true
}

// RestartAt relaunches ffmpeg to begin producing at segment `seg`. Only
// meaningful in VOD mode. The decision of WHETHER to restart lives in
// EnsureSegment; this just performs it, serialised so concurrent segment
// requests can't spawn duplicate encoders. No-op when already encoding from
// `seg`. Older segments on disk are kept so backward seeks reuse them.
func (s *HLSSession) RestartAt(seg int) error {
	if s.spec == nil || !s.spec.vod {
		return nil
	}
	s.restartMu.Lock()
	defer s.restartMu.Unlock()

	s.mu.Lock()
	cur := s.startSeg
	cancel := s.Cancel
	done := s.done
	since := time.Since(s.lastRestart)
	closed := s.closed
	dead := s.dead || s.copyFailed
	s.mu.Unlock()
	if dead {
		// Reaped/closed by the manager — the segment dir is gone. The client's
		// next master request recreates a fresh session via GetOrStart.
		return errSessionStopped
	}
	// LIVE encoder already producing from here: nothing to do. But if it's closed
	// (dead), it must be resurrected even when seg == cur — the segments may not
	// exist.
	if seg == cur && !closed {
		return nil // already encoding from here
	}
	// Debounce normal read-ahead, but never let a superseding seek be absorbed
	// by the cooldown. Safari can issue a request for an abandoned scrub target
	// immediately before the actual target; the active encoder then starts too
	// far away and the requested segment times out. A segment outside the
	// active encoder's own read-ahead window is a new seek and replaces it.
	// A DEAD encoder (closed) ignores the cooldown — otherwise playback stays 404
	// until the cooldown expires.
	if since < hlsRestartCooldown && !closed {
		highest := s.highestSeg()
		if seg >= cur && !s.pastReadAhead(seg, highest) {
			return nil
		}
	}

	log.Printf("hls: seek-restart session %q from seg %d → %d (closed=%v)", s.Key, cur, seg, closed)
	if cancel != nil {
		cancel()
		// Do not overlap encoders: besides unnecessary GPU consumption, an old
		// process could finish a segment after the replacement begins and make
		// stale output look like it belongs to the new seek.
		if done != nil {
			<-done
		}
	}
	s.mu.Lock()
	s.lastRestart = time.Now()
	s.mu.Unlock()
	return s.launch(seg)
}

// WaitForMaster blocks up to `timeout` waiting for the master `index.m3u8`
// to appear. ffmpeg only writes the playlist after the first segment is
// completely encoded, so the wait is bounded by `-hls_time 4` plus encoder
// startup. We bail if the session ends without writing one, or when ctx (the
// request) is done — a client that went away must stop holding the handler
// goroutine and stop refreshing LastAccess (which kept the session alive).
func (s *HLSSession) WaitForMaster(ctx context.Context, timeout time.Duration) error {
	path := s.readyFile()
	// Keep the session alive on every tick while a client is actively waiting.
	return s.pollReady(ctx, path, timeout, true,
		errors.New("hls session ended before producing playlist"),
		fmt.Errorf("hls master not ready within %s", timeout))
}

// WaitForSegment blocks for the named segment file (basename only) to exist
// and be fully written. ffmpeg's `temp_file` flag means segments appear
// atomically — once `seg_NNN.ts` is visible, it's complete. Returns ctx.Err()
// when the request is done first.
func (s *HLSSession) WaitForSegment(ctx context.Context, name string, timeout time.Duration) (string, error) {
	// Defensively reject anything with a slash to prevent path traversal.
	if strings.ContainsAny(name, "/\\") || strings.Contains(name, "..") {
		return "", errors.New("invalid segment name")
	}
	path := filepath.Join(s.Dir, name)
	// Any segment request counts as activity — even when it doesn't exist yet
	// (404) — otherwise the GC reaps the session during the post-seek hole
	// window where the player insists on requesting not-yet-generated segments.
	s.touch()
	if idx, ok := parseSegName(name); ok {
		s.requested(idx) // also for a segment already on disk, or a paced copy never resumes
	}
	if err := s.pollReady(ctx, path, timeout, false,
		errors.New("segment not found and encoder ended"),
		fmt.Errorf("segment %s not ready within %s", name, timeout)); err != nil {
		return "", err
	}
	s.touch()
	return path, nil
}

// pollReady polls every 150ms until path holds data. It fails with closedErr
// when the encoder ended without producing it (after one last check — ffmpeg
// may have written it just before exiting), with timeoutErr past the timeout,
// or with ctx.Err() when ctx is done. touchEachTick refreshes LastAccess on
// every poll.
func (s *HLSSession) pollReady(ctx context.Context, path string, timeout time.Duration, touchEachTick bool, closedErr, timeoutErr error) error {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		// Check the file FIRST so a fast encode that closes between the last
		// check and now still gets a positive result.
		if fileHasData(path) {
			return nil
		}
		if touchEachTick {
			s.touch()
		}
		if s.isClosed() {
			if fileHasData(path) {
				return nil
			}
			return closedErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if time.Now().After(deadline) {
				return timeoutErr
			}
		}
	}
}

func fileHasData(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Size() > 0
}

func (s *HLSSession) touch() {
	s.mu.Lock()
	s.LastAccess = time.Now()
	s.mu.Unlock()
}

func (s *HLSSession) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// failedBeforeOutput reports a session whose encoder exited with a hard error
// before writing the playlist: it can never serve this content, but without a
// reap it stays in the manager map until the idle GC (minutes) — every client
// retry gets the dead session and an instant failure with no relaunch.
func (s *HLSSession) failedBeforeOutput() bool {
	s.mu.Lock()
	err, copyFailed := s.exitErr, s.copyFailed
	s.mu.Unlock()
	if copyFailed {
		return true // rebuilt as a conversion
	}
	if err == nil {
		return false
	}
	fi, statErr := os.Stat(s.readyFile())
	return statErr != nil || fi.Size() == 0
}

// stop kills ffmpeg, shuts down the loopback source server, closes the input
// source, and removes the segment dir. Idempotent. Cmd/Cancel are snapshotted
// UNDER s.mu (launch writes them under the same lock — reading them bare was a
// data race), and `dead` is set first so a concurrent launch/RestartAt holding
// a stale session pointer can't resurrect an encoder into the removed dir.
func (s *HLSSession) stop() {
	s.mu.Lock()
	already := s.closed
	s.dead = true
	cancel, cmd, srv, src := s.Cancel, s.Cmd, s.sourceSrv, s.source
	retryCancel := s.retryCancel
	s.mu.Unlock()
	if retryCancel != nil {
		retryCancel() // halt the background duration re-probe, if any
	}
	if cancel != nil {
		cancel()
	}
	if !already && cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if srv != nil {
		shutdownCtx, cancelSrv := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(shutdownCtx)
		cancelSrv()
	}
	closeIfCloser(src)
	s.releaseGPUSlot() // return the GPU-decode slot (if held) to the semaphore
	s.releaseConversion()
	_ = os.RemoveAll(s.Dir)
}
