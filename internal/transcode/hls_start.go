package transcode

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/metrics/events"
)

// HLS session start/build (GetOrStart, buildSession, GPU reservation) — extracted from hls.go.
// GetOrStart returns an existing session keyed by opts.Key or starts a new one.
// On new-session, ffmpeg begins encoding immediately; the caller should poll
// for index.m3u8 to appear via WaitForMaster.
//
// Ownership: GetOrStart takes opts.Source. A new session keeps it (and closes
// it on stop); when an existing session is returned or creation fails, the
// source is closed here (io.Closer sources only). Callers must NOT close it.
func (m *HLSSessionManager) GetOrStart(ctx context.Context, opts HLSStartOpts) (*HLSSession, error) {
	key := m.EffectiveKey(opts.Key, opts.NativeHLS)
	for {
		claim, err := m.claimSession(ctx, key, opts)
		if err != nil || claim.hit != nil {
			closeIfCloser(opts.Source)
			return claim.hit, err
		}
		if claim.cleanup != nil {
			claim.cleanup()
		}
		if claim.build != nil {
			return m.runBuild(claim.build, key, opts)
		}
		if claim.wait != nil {
			select {
			case <-claim.wait:
			case <-ctx.Done():
				closeIfCloser(opts.Source)
				return nil, ctx.Err()
			}
		}
	}
}

// Admission is atomic under mu. Cleanup, waits and launches must run outside
// the lock. A cleanup without a builder reaps a failed hit before retrying.
type sessionClaim struct {
	hit     *HLSSession
	cleanup func()
	wait    <-chan struct{}
	build   context.Context
}

func (m *HLSSessionManager) claimSession(ctx context.Context, key string, opts HLSStartOpts) (sessionClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return sessionClaim{}, ErrManagerStopped
	}
	if err := ctx.Err(); err != nil {
		return sessionClaim{}, err
	}
	p, err := m.intentLocked(opts.Owner, opts.Playback)
	if err != nil {
		return sessionClaim{}, err
	}
	if p != nil && m.singleTrackLocked(opts) {
		if opts.Segment && p.track != key {
			return sessionClaim{}, ErrTrackReplaced
		}
		if ch := m.starting[p.track]; ch != nil {
			return sessionClaim{wait: ch}, nil
		}
	}
	if s := m.sess[key]; s != nil {
		return m.claimExistingLocked(opts, s)
	}
	if ch := m.retiring[key]; ch != nil {
		return sessionClaim{wait: ch}, nil
	}
	if ch := m.starting[key]; ch != nil {
		return sessionClaim{wait: ch}, nil
	}
	if m.draining != nil {
		return sessionClaim{wait: m.draining}, nil
	}
	cleanup, err := m.prepareSlotLocked(opts, p)
	if err != nil {
		return sessionClaim{}, err
	}
	return sessionClaim{cleanup: cleanup, build: m.reserveBuildLocked(ctx, key, opts)}, nil
}

func (m *HLSSessionManager) claimExistingLocked(opts HLSStartOpts, s *HLSSession) (sessionClaim, error) {
	if !s.matchesPlayback(opts.Owner, opts.Playback) {
		return sessionClaim{}, ErrPlaybackReplaced
	}
	if s.failedBeforeOutput() {
		delete(m.sess, s.Key)
		return sessionClaim{cleanup: s.stop}, nil
	}
	s.mu.Lock()
	s.LastAccess = time.Now()
	s.mu.Unlock()
	return sessionClaim{hit: s}, nil
}

func (m *HLSSessionManager) prepareSlotLocked(opts HLSStartOpts, p *playbackIntent) (func(), error) {
	if id := m.replacementLocked(p); id != "" {
		events.HLSAdmissionEvent(events.HLSAdmitReplaced)
		return m.retireLocked(id), nil
	}
	victim, err := m.admitIntentLocked(opts, p)
	if victim != nil {
		return victim.stop, nil
	}
	return nil, err
}

func (m *HLSSessionManager) runBuild(ctx context.Context, key string, opts HLSStartOpts) (*HLSSession, error) {
	if err := ctx.Err(); err != nil {
		return m.finishBuild(key, opts, nil, err)
	}
	s, err := m.buildSession(ctx, key, opts)
	return m.finishBuild(key, opts, s, err)
}

// finishBuild publishes a freshly built session (or its failure) and releases
// the `starting` slot, waking the waiters. A build that raced Stop() is torn
// down instead of registered: the stopped gcLoop would never reap it.
func (m *HLSSessionManager) finishBuild(effKey string, opts HLSStartOpts, s *HLSSession, err error) (*HLSSession, error) {
	m.mu.Lock()
	var orphan *HLSSession
	m.conversionBuiltLocked(s)
	if _, stale := m.intentLocked(opts.Owner, opts.Playback); stale != nil {
		orphan, s, err = s, nil, stale
	} else if err == nil && m.stopped {
		orphan, s, err = s, nil, ErrManagerStopped
	}
	if err == nil {
		s.playback = opts.Playback
		s.owner = opts.Owner
		m.sess[effKey] = s
	}
	ch := m.starting[effKey]
	delete(m.starting, effKey)
	delete(m.startingOwner, effKey)
	var retire *HLSSession
	if b, ok := m.pending[effKey]; ok {
		retire = m.finishTrackLocked(b, ch, err)
		b.cancel()
		delete(m.pending, effKey)
	}
	m.mu.Unlock()
	defer close(ch) // cancelled builders only wake replacements after teardown
	if retire != nil {
		retire.stop()
		m.mu.Lock()
		delete(m.retiring, retire.Key)
		m.mu.Unlock()
	}
	switch {
	case orphan != nil:
		orphan.stop() // owns (and closes) opts.Source
		return nil, err
	case err != nil:
		if !errors.Is(err, ErrTooManySessions) { // counted as a refused admission
			events.HLSSessionFailed(events.HLSFailStartError)
		}
		closeIfCloser(opts.Source)
		return nil, err
	}
	return s, nil
}

// Conversions hand off slots during the build. A stream copy instead
// retires its predecessor here and fences its directory until stop returns.
func (m *HLSSessionManager) finishTrackLocked(b pendingPlayback, done chan struct{}, err error) *HLSSession {
	old := b.previous
	if old == nil || m.sess[old.Key] != old {
		return nil
	}
	if err != nil {
		p := m.intents[b.id]
		p.track, p.busy = old.Key, false
		return nil
	}
	delete(m.sess, old.Key)
	if m.retiring == nil {
		m.retiring = make(map[string]chan struct{})
	}
	m.retiring[old.Key] = done
	return old
}

// resolveDuration determines the total media duration for a new session.
// Prefer a value the caller already probed (KnownDurationSec, set by the
// local-file path), then the per-content cache (a re-created session reuses
// it), and only then run the 30s seekable probe. The probe also pulls the
// moov/Cues tail into the torrent cache — but ffmpeg reads through the same
// Range-capable source, so skipping it just defers that fetch to ffmpeg, not
// a correctness loss. A non-zero result unlocks VOD; 0 means unknown (EVENT).
func (m *HLSSessionManager) resolveDuration(ctx context.Context, effKey string, opts HLSStartOpts, ffmpegPath, inputURL string) float64 {
	if opts.KnownDurationSec > 0 {
		log.Printf("hls: using known duration=%.1fs for session %q", opts.KnownDurationSec, effKey)
		return opts.KnownDurationSec
	}
	if cached := m.cachedDuration(opts.Key); cached > 0 {
		log.Printf("hls: using cached duration=%.1fs for session %q", cached, effKey)
		return cached
	}
	durationSec := probeDurationFn(ctx, ffmpegPath, inputURL)
	log.Printf("hls: probed duration=%.1fs for session %q (0 = unknown → EVENT fallback)", durationSec, effKey)
	return durationSec
}

// startSourceServer exposes the seekable input through the loopback Range
// server used by ffmpeg.
func startSourceServer(opts HLSStartOpts) (*http.Server, string, error) {
	// Stand up an ephemeral loopback HTTP server that serves the source via
	// http.ServeContent — gives ffmpeg full Range support so it can seek to
	// `moov` atoms at end of file (the production failure mode with MP4
	// torrents that aren't faststart-encoded).
	if opts.Source == nil {
		return nil, "", errors.New("HLSStartOpts.Source is required (seekable input)")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", fmt.Errorf("loopback listen: %w", err)
	}
	srcSize := opts.SourceSize
	// If the caller didn't pass a size we discover it once at startup, before
	// any request can touch the cursor. This path is exercised mainly by
	// tests; production always supplies SourceSize from torrent.File.Length().
	if srcSize <= 0 {
		if sz, err := (&readSeekerContent{ReadSeeker: opts.Source}).size(); err == nil {
			srcSize = sz
		}
	}
	sourceReader := newRangeSource(opts.Source)
	mux := http.NewServeMux()
	mux.HandleFunc("/source", func(w http.ResponseWriter, r *http.Request) {
		// Custom Range handler — see serveSource for the race condition that
		// makes http.ServeContent unsafe with a single-cursor underlying reader.
		serveSource(w, r, sourceReader, srcSize)
	})
	// ReadHeaderTimeout guards this loopback source server against a stuck
	// header read (gosec G112). It only serves ffmpeg on localhost, but the
	// bound is free hardening; the body read stays unbounded for long streams.
	// IdleTimeout/MaxHeaderBytes are intentionally left at the defaults: an
	// IdleTimeout could drop ffmpeg's connection mid-pause during long
	// transcode reads, and the default header cap already applies.
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = srv.Serve(listener) }()
	return srv, fmt.Sprintf("http://%s/source", listener.Addr().String()), nil
}

// sessionDir resolves the session directory under baseDir. The key derives from
// caller content (infohash hex or a local path validated by ResolvePath),
// but a traversal here would escape baseDir — any key that tries is
// rejected. It is the path-injection barrier for playlist/segment reads.
func (m *HLSSessionManager) sessionDir(effKey string) (string, error) {
	// Legitimate keys are infohash hex or relative suffixes — an absolute key is
	// never intentional and Join would absorb it as relative.
	if effKey == "" || strings.HasPrefix(effKey, "/") || strings.HasPrefix(effKey, `\`) {
		return "", fmt.Errorf("invalid HLS session key")
	}
	dir := filepath.Join(m.baseDir, effKey)
	if rel, err := filepath.Rel(m.baseDir, dir); err != nil || strings.HasPrefix(filepath.Clean(rel), "..") {
		return "", fmt.Errorf("invalid HLS session key")
	}
	return dir, nil
}

// buildSession does the slow part of GetOrStart (loopback server, duration
// probe, ffmpeg launch) outside the manager lock. The caller holds the
// `starting` slot for effKey, so exactly one build runs per key.
func (m *HLSSessionManager) buildSession(ctx context.Context, effKey string, opts HLSStartOpts) (*HLSSession, error) {
	caps := Cached()
	if caps == nil {
		return nil, errors.New("transcode caps not probed yet")
	}

	dir, dirErr := m.sessionDir(effKey)
	if dirErr != nil {
		return nil, dirErr
	}
	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir hls dir: %w", err)
	}

	encoder := caps.Preferred
	if opts.VideoCodec != "" && opts.VideoCodec != "copy" {
		encoder = opts.VideoCodec
	}

	srv, inputURL, err := startSourceServer(opts)
	if err != nil {
		_ = os.RemoveAll(dir) // created above; nothing else will ever reap it
		return nil, err
	}

	durationSec := m.resolveDuration(ctx, effKey, opts, caps.FFmpegPath, inputURL)
	if err := ctx.Err(); err != nil {
		_ = srv.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	m.cacheDuration(opts.Key, durationSec)

	// Encoding flags live in encodeSpec.args so seek-restart can rebuild them.
	// vod=true switches on forced 4s keyframes + the handler's synthesised finite
	// playlist; vod=false keeps the proven EVENT/live path. See shouldVOD.
	mode := m.vodMode
	vod := shouldVOD(durationSec, opts.ForceVOD, mode, opts.NativeHLS)
	copyVideo := opts.allowCopy(vod, durationSec)
	var long *longCopy
	budget, endBudget := context.WithTimeout(ctx, longCopyBudget)
	defer endBudget()
	if !copyVideo {
		long = m.planLongCopy(budget, opts, vod, durationSec)
		if err := ctx.Err(); err != nil {
			_ = srv.Close()
			_ = os.RemoveAll(dir)
			return nil, err
		}
		copyVideo = long != nil
	}
	convertWith := encoder
	if copyVideo {
		encoder = "copy"
	}
	s := &HLSSession{
		Key:         effKey,
		Dir:         dir,
		StartedAt:   time.Now(),
		LastAccess:  time.Now(),
		DurationSec: durationSec,
		sourceSrv:   srv,
		source:      opts.Source,
		mgr:         m,
		spec: &encodeSpec{
			dir:             dir,
			inputURL:        inputURL,
			encoder:         encoder,
			ffmpegPath:      caps.FFmpegPath,
			vod:             vod && (!copyVideo || long != nil),
			copyVOD:         copyVideo && vod && long == nil,
			long:            long,
			copyAudio:       copyVideo && opts.PreserveSourceAudio,
			audioOnly:       opts.AudioOnly,
			audioTrack:      opts.AudioTrack,
			variantHeight:   m.convertHeight(opts),
			variantBitrateK: opts.Variant.VBitrateK,
			variantLevel:    opts.Variant.Level,
		},
	}

	// Cap concurrent HARDWARE decoders so the GPU doesn't run out of VRAM. When
	// the spec would use HW decode but no slot is free, this downgrades the spec
	// to software decode (NVENC still encodes) so the session always starts.
	m.reserveDecodeMode(s)

	reason := ""
	if copyVideo {
		reason = " mode=" + s.PlaybackMode()
	} else if !vod {
		reason = " reason=" + vodReason(durationSec, opts.ForceVOD, mode, opts.NativeHLS)
	}
	log.Printf("hls: starting session %q (vod=%v sw_decode=%v%s)", effKey, vod, s.spec.swDecode, reason)
	abandon := func(err error) (*HLSSession, error) {
		s.releaseGPUSlot()
		_ = srv.Close()
		_ = os.RemoveAll(dir)
		s.releaseConversion()
		return nil, err
	}
	if !copyVideo {
		if err := m.reserveConversion(ctx, s, opts); err != nil {
			return abandon(err)
		}
	}
	if err := s.launch(0); err != nil {
		return abandon(err)
	}
	if long != nil && !s.proveCopy(budget) {
		copyVideo = false
		if err := m.convertInstead(ctx, s, opts, convertWith); err != nil {
			return abandon(err)
		}
	}
	if copyVideo {
		events.HLSCopyStarted(vod, s.spec.copyAudio)
	} else {
		events.HLSSessionStarted(vod, !s.spec.usesHWDecode())
	}

	if durationSec <= 0 && mode != VODOff {
		// Born EVENT only because the probe failed — re-probe in background so
		// a later session can be VOD. Pointless when VOD is disabled entirely.
		// the duration cache is warm for the next session (started AFTER launch:
		// a failed build tears the loopback server down). Detached from the
		// request ctx on purpose; stop() cancels it via retryCancel.
		retryCtx, cancel := context.WithCancel(context.Background())
		s.mu.Lock()
		s.retryCancel = cancel
		s.mu.Unlock()
		go m.retryDuration(retryCtx, s, opts.Key, durationRetryAttempts, durationRetryBackoff, probeDurationFn)
	}

	return s, nil
}

// reserveDecodeMode decides whether a new session decodes on the GPU or in
// software, and reserves a GPU-decode slot when it does. A spec that wouldn't
// use HW decode anyway (CPU encoder) needs no slot and is left as-is. When the
// semaphore is at its cap it first tries to RECLAIM a slot by reaping the
// oldest idle HW-decode session (a superseded play the user moved on from), and
// only if that still leaves no slot does it downgrade THIS session to software
// decode. Sets s.spec.swDecode / s.holdsGPUSlot accordingly.
func (m *HLSSessionManager) reserveDecodeMode(s *HLSSession) {
	if !s.spec.usesHWDecode() {
		return // CPU encoder — no GPU decoder to cap.
	}
	if m.gpuSem.tryAcquire() {
		s.mu.Lock()
		s.holdsGPUSlot = true
		s.mu.Unlock()
		return
	}
	// At the cap. Free the oldest idle HW-decode session (a play the user likely
	// moved on from) and retry once before falling back to software decode.
	if m.reclaimIdleGPUSlot() && m.gpuSem.tryAcquire() {
		s.mu.Lock()
		s.holdsGPUSlot = true
		s.mu.Unlock()
		return
	}
	log.Printf("hls: GPU-decode cap reached (%d in use) — session %q decodes in software (NVENC still encodes)", m.gpuSem.held(), s.Key)
	s.spec.swDecode = true
}

// reclaimIdleGPUSlot reaps the single oldest IDLE hardware-decode session to
// free a GPU-decode slot for a new play. "Idle" = no segment request for at
// least gpuReclaimIdleAfter (a much shorter window than the 5-min general idle
// reaper) so a session a viewer is actively watching is never torn out from
// under them. Returns true when it reaped one (its slot is released by stop()).
func (m *HLSSessionManager) reclaimIdleGPUSlot() bool {
	now := time.Now()
	m.mu.Lock()
	var victim *HLSSession
	var victimKey string
	var oldest time.Time
	for k, cand := range m.sess {
		if managedPlayback(cand.playback) {
			continue
		}
		cand.mu.Lock()
		idle := now.Sub(cand.LastAccess)
		holds := cand.holdsGPUSlot
		last := cand.LastAccess
		cand.mu.Unlock()
		if !holds || idle < gpuReclaimIdleAfter {
			continue
		}
		if victim == nil || last.Before(oldest) {
			victim, victimKey, oldest = cand, k, last
		}
	}
	if victim != nil {
		delete(m.sess, victimKey)
	}
	m.mu.Unlock()
	if victim == nil {
		return false
	}
	log.Printf("hls: reclaiming GPU slot from idle session %q (idle=%s) for a new play", victimKey, now.Sub(oldest))
	victim.stop() // releases its GPU slot
	return true
}

// gpuReclaimIdleAfter is how long a HW-decode session must have gone without a
// segment request before a NEW play may reap it to reclaim its GPU slot. Short
// (vs the 5-min general idle reaper) because the goal is to free VRAM the moment
// the user starts a new file, but long enough not to disturb a session whose
// player merely paused its segment loop after pre-buffering.
const gpuReclaimIdleAfter = 20 * time.Second

// releaseGPUSlot returns this session's GPU-decode slot to the semaphore, if it
// held one. Idempotent: clears holdsGPUSlot so a double stop()/downgrade can't
// under-count the semaphore. Safe with a nil manager.
func (s *HLSSession) releaseGPUSlot() {
	s.mu.Lock()
	held := s.holdsGPUSlot
	s.holdsGPUSlot = false
	mgr := s.mgr
	s.mu.Unlock()
	if held && mgr != nil {
		mgr.gpuSem.release()
	}
}
