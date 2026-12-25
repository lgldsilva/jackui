package transcode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/lgldsilva/jackui/internal/metrics/events"
)

const (
	longCopyMaxBytes = 8 << 30
	copySeekBack     = 0.5
	copyBarrenRuns   = 2 // runs in a row without a new segment before giving up
	copyFailuresMax  = 512
	copyRetryAfter   = 10 * time.Minute // when the failure may be the disk, not the file
	copyFirstSegment = "seg_00000.ts"
)

// longCopyBudget bounds what planning and proving a copy may add before the
// playlist: hls.js gives up on it after 30 s.
var longCopyBudget = 20 * time.Second

// LongCopySource is a local H.264 file whose video may be copied whatever its
// length, on segments that follow the file's own keyframes.
type LongCopySource struct {
	Path      string // opened again to read the keyframe index
	Size      int64
	ModTime   time.Time
	BFrames   int     // frames the decoder reorders
	FPS       float64 // 0 = unknown, never copied
	StartTime float64

	open func(string) (indexFile, error) // test seam
}

func (c *LongCopySource) contentKey() string {
	return fmt.Sprintf("%s\x00%d\x00%d", c.Path, c.Size, c.ModTime.UnixNano())
}

// longCopy is the part of an encodeSpec that describes a planned copy.
type longCopy struct {
	plan      *copyPlan
	content   string
	offset    float64 // keeps decode times and audio priming above zero
	startTime float64
}

func newLongCopy(src *LongCopySource, plan *copyPlan) *longCopy {
	// The margin over the exact reorder delay absorbs timestamps that Matroska
	// rounds to milliseconds.
	return &longCopy{
		plan: plan, content: src.contentKey(), startTime: src.StartTime,
		offset: math.Max(float64(src.BFrames)/src.FPS+0.02, 0.1),
	}
}

func ffSeconds(v float64) string { return strconv.FormatFloat(v, 'f', 6, 64) }

func (c *longCopy) inputArgs(startSeg int) []string {
	args := []string{"-noaccurate_seek", "-copyts"}
	if startSeg > 0 {
		// Start at least one keyframe early: tsSplitter drops what comes before
		// the segment, whose audio then begins as in an uninterrupted run.
		args = append(args, "-ss", ffSeconds(max(c.plan.startOf(startSeg)-copySeekBack, 0)))
	}
	return args
}

func (c *longCopy) outputArgs() []string {
	return []string{
		"-bsf:v", "h264_mp4toannexb,dump_extra=freq=keyframe",
		"-avoid_negative_ts", "disabled", "-output_ts_offset", ffSeconds(c.offset - c.startTime),
		"-muxdelay", "0", "-muxpreload", "0",
		"-mpegts_flags", "+pat_pmt_at_frames", "-f", "mpegts", "pipe:1",
	}
}

// planLongCopy decides whether this playback can copy. nil means convert.
func (m *HLSSessionManager) planLongCopy(ctx context.Context, opts HLSStartOpts, vod bool, duration float64) *longCopy {
	src := opts.LongCopy
	if src == nil || !vod || opts.VideoCodec != "copy" || opts.AudioOnly || opts.Variant.Height != 0 ||
		!managedPlayback(opts.Playback) || src.FPS <= 0 || src.Size <= 0 || src.Size > longCopyMaxBytes {
		return nil
	}
	if until, bad := m.copyFailures.get(src.contentKey()); bad && (until.IsZero() || time.Now().Before(until)) {
		return nil
	}
	keys, err := m.keyframes.times(ctx, src)
	if err == nil {
		var plan *copyPlan
		if plan, err = planCopy(keys, src.StartTime, duration); err == nil {
			return newLongCopy(src, plan)
		}
	}
	log.Printf("hls: converting instead of copying: %v", err)
	return nil
}

// SegmentDurations lists the segment lengths of a planned copy, nil when every
// segment has the fixed length.
func (s *HLSSession) SegmentDurations() []float64 {
	if s.spec == nil || s.spec.long == nil {
		return nil
	}
	return s.spec.long.plan.durations()
}

func (s *HLSSession) longPlan() *copyPlan {
	if s.spec == nil || s.spec.long == nil {
		return nil
	}
	return s.spec.long.plan
}

// CopyFailed reports a planned copy that broke during playback. The player reads
// it from the playback status and starts again asking for conversion.
func (s *HLSSession) CopyFailed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.copyFailed
}

// readyFile is the file whose existence means the playlist can be served.
func (s *HLSSession) readyFile() string {
	if s.longPlan() != nil {
		return filepath.Join(s.Dir, copyFirstSegment)
	}
	return filepath.Join(s.Dir, hlsPlaylistFile)
}

// pastReadAhead tells a seek from normal buffering.
func (s *HLSSession) pastReadAhead(idx, highest int) bool {
	if p := s.longPlan(); p != nil {
		return p.startOf(idx)-p.startOf(highest+1) > copyRestartSec
	}
	return idx > highest+hlsForwardSeekThreshold
}

func (s *HLSSession) requested(idx int) {
	s.mu.Lock()
	s.lastRequested = idx
	s.mu.Unlock()
}

// waitForPlayer holds ffmpeg back (its pipe fills up) while the player is far
// behind, so opening a film does not read and store all of it.
func (s *HLSSession) waitForPlayer(ctx context.Context, plan *copyPlan, seg int) error {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		s.mu.Lock()
		at := s.lastRequested
		s.mu.Unlock()
		if plan.startOf(seg+1)-plan.startOf(at) <= copyAheadSec {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// superviseCopy owns one copying ffmpeg from start to exit. The order matters:
// split to the end, reap, publish the last segment, and only then report closed.
func (s *HLSSession) superviseCopy(ctx context.Context, cancel context.CancelFunc, cmd *exec.Cmd, out io.Reader, startSeg, gen int, done chan struct{}) {
	long := s.spec.long
	produced := 0
	split := &tsSplitter{dir: s.Dir, plan: long.plan, seg: startSeg, offset: long.offset}
	split.published = func(seg int) error {
		produced++
		s.mu.Lock()
		s.barrenRuns = 0
		s.mu.Unlock()
		if seg == long.plan.segments()-1 {
			return nil
		}
		return s.waitForPlayer(ctx, long.plan, seg)
	}
	err := split.run(out)
	stopped := ctx.Err() != nil
	if err != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if err == nil && !stopped {
		if err = waitErr; err == nil {
			err = split.finish()
		}
	}
	split.discard()
	cancel()

	s.mu.Lock()
	if s.gen == gen {
		s.closed = true
		if err != nil && !stopped {
			s.noteCopyErrorLocked(err, produced)
		}
	}
	failed := s.copyFailed
	s.mu.Unlock()
	if failed && s.mgr != nil {
		s.mgr.refuseCopy(long.content, err)
	}
	close(done)
}

func (s *HLSSession) noteCopyErrorLocked(err error, produced int) {
	log.Printf("hls: copy for session %q ended: %v", s.Key, err)
	events.HLSSessionFailed(events.HLSFailFFmpegExit)
	s.exitErr = err
	if produced == 0 {
		s.barrenRuns++
	}
	s.copyFailed = errors.Is(err, errCopyDiverged) || s.barrenRuns >= copyBarrenRuns
}

// refuseCopy remembers not to copy this content: for good when the file does not
// suit, for a while when reading it failed.
func (m *HLSSessionManager) refuseCopy(content string, reason error) {
	var until time.Time
	if !errors.Is(reason, errCopyDiverged) {
		until = time.Now().Add(copyRetryAfter)
	}
	m.copyFailures.put(content, until)
}

// proveCopy waits for the first copied segment before anyone gets the playlist.
// It returns false when the copy already failed. Running out of time or losing
// the request proves nothing: the session goes on as it is.
func (s *HLSSession) proveCopy(ctx context.Context) bool {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if fileHasData(s.readyFile()) {
			return true
		}
		if s.isClosed() {
			return fileHasData(s.readyFile())
		}
		select {
		case <-ctx.Done():
			return true
		case <-tick.C:
		}
	}
}

// convertInstead turns a session nobody has seen yet into a conversion that
// reads the same source.
func (m *HLSSessionManager) convertInstead(ctx context.Context, s *HLSSession, opts HLSStartOpts, encoder string) error {
	s.mu.Lock()
	done, reason := s.done, s.exitErr
	s.mu.Unlock()
	<-done
	m.refuseCopy(s.spec.long.content, reason)
	files, err := filepath.Glob(filepath.Join(s.Dir, "seg_*.ts"))
	if err != nil {
		return err
	}
	for _, f := range files {
		_ = os.Remove(f)
	}
	if err := m.reserveConversion(ctx, s, opts); err != nil {
		return err
	}
	s.mu.Lock()
	s.spec.long, s.spec.copyAudio, s.spec.encoder = nil, false, encoder
	s.copyFailed, s.barrenRuns, s.StartedAt = false, 0, time.Now()
	s.mu.Unlock()
	m.reserveDecodeMode(s)
	log.Printf("hls: session %q could not be copied, converting", s.Key)
	return s.launch(0)
}
