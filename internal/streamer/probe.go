package streamer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/metrics/events"
)

const (
	pipe0        = "pipe:0"
	pipe1        = "pipe:1"
	ffBinary     = "ffmpeg"
	ffHideBanner = "-hide_banner"
	ffLogLevel   = "-loglevel"
)

// Track describes one audio or subtitle stream inside a container.
type Track struct {
	Index    int    `json:"index"`              // absolute stream index in the container (use with `-map 0:N`)
	Type     string `json:"type"`               // "audio" | "subtitle"
	Codec    string `json:"codec"`              // e.g. "aac", "ac3", "subrip", "ass", "hdmv_pgs_subtitle"
	Language string `json:"language,omitempty"` // ISO 639-2 (e.g. "por", "eng") from container tags
	Title    string `json:"title,omitempty"`    // human-friendly title set by uploader, if any
	Default  bool   `json:"default"`
	Forced   bool   `json:"forced,omitempty"`
	Channels int    `json:"channels,omitempty"`
	Image    bool   `json:"image,omitempty"` // true if subtitle is image-based (PGS, DVD) — needs burn-in
}

// Chapter is one chapter marker embedded in the media (MKV/MP4). Times are in
// seconds. The player navigates by setting video.currentTime to StartSec — this
// works for both direct-play and HLS (the transcode drops embedded chapters, so
// a <track kind="chapters"> would be empty; the probe list is the source).
type Chapter struct {
	Index    int     `json:"index"`
	StartSec float64 `json:"startSec"`
	EndSec   float64 `json:"endSec,omitempty"`
	Title    string  `json:"title,omitempty"`
}

// ProbeResult lists all switchable tracks in a torrent file.
type ProbeResult struct {
	Audio     []Track   `json:"audio"`
	Subtitles []Track   `json:"subtitles"`
	Chapters  []Chapter `json:"chapters"`
	// DurationSec is the total media duration in seconds, 0 when ffprobe
	// couldn't determine it (e.g. MP4 with moov-at-end whose tail isn't
	// downloaded yet). Callers must treat 0 as "unknown" and fall back.
	DurationSec float64 `json:"durationSec"`
	// VideoCodec / Container / AudioCodec are the source facts; NeedsTranscode is
	// the DECISION (browser-agnostic): MKV/HEVC/AV1/AC3/DTS don't direct-play in
	// any browser → must be transcoded to HLS. The frontend decides based on this
	// (no longer on the file NAME, which misfired and sent incompatible files to
	// direct-play → errorCode 4 on Safari). Same logic as classifyForBrowser for
	// local files. Empty until ffprobe runs.
	VideoCodec      string `json:"videoCodec"`
	Container       string `json:"container"`
	AudioCodec      string `json:"audioCodec"`
	NeedsTranscode  bool   `json:"needsTranscode"`
	TranscodeReason string `json:"transcodeReason,omitempty"`
	// VideoWidth / VideoHeight are the dimensions of the first video stream, 0
	// when unknown (ffprobe didn't run, stream without video, or header not yet
	// downloaded). The HLS master variant ladder (Phase 2) uses the height;
	// 0 → single-variant (can't build tiers without knowing the source resolution).
	VideoProfile     string  `json:"videoProfile,omitempty"`
	VideoPixelFormat string  `json:"videoPixelFormat,omitempty"`
	VideoLevel       int     `json:"videoLevel,omitempty"`
	VideoBitrate     int64   `json:"videoBitrate,omitempty"`
	VideoFrameRate   float64 `json:"videoFrameRate,omitempty"`
	VideoWidth       int     `json:"videoWidth,omitempty"`
	VideoHeight      int     `json:"videoHeight,omitempty"`
	// Timing facts a planned HLS copy needs; not part of the API.
	VideoBFrames int     `json:"-"`
	StartTimeSec float64 `json:"-"`
}

// Sets the browser <video> element plays DIRECTLY (no transcode). Anything else →
// HLS. Mirrors browserSafe* from internal/handlers/local_play.go.
var (
	browserSafeContainers  = map[string]bool{"mp4": true, "m4v": true, "mov": true, "webm": true, "isom": true, "mp42": true, "qt": true}
	browserSafeVideoCodecs = map[string]bool{"h264": true, "vp8": true, "vp9": true}
	browserSafeAudioCodecs = map[string]bool{"aac": true, "mp3": true, "opus": true, "vorbis": true}
)

// classifyTranscode decides whether the source needs transcode→HLS (true) or can
// play directly, and why. Browser-agnostic: the "unsafe" codecs/containers fail
// in every browser.
func classifyTranscode(container, vcodec, acodec string) (bool, string) {
	if container != "" && !browserSafeContainers[container] {
		return true, "container=" + container
	}
	if vcodec != "" && !browserSafeVideoCodecs[vcodec] {
		return true, "vcodec=" + vcodec
	}
	if acodec != "" && !browserSafeAudioCodecs[acodec] {
		return true, "acodec=" + acodec
	}
	return false, ""
}

// ProbeLocal runs ffprobe on a local file path and returns the parsed tracks,
// chapters, duration and codec/container facts. It reuses parseProbeOutput — the
// SAME decoder the torrent path (Probe) uses — so /api/local/* handlers share
// ONE ffprobe invocation + parser with the torrent side instead of duplicating
// it. The caller owns the ctx/timeout.
func ProbeLocal(ctx context.Context, path string) (ProbeResult, error) {
	out, err := runFFprobe(ctx, path, nil)
	if err != nil {
		return ProbeResult{}, err
	}
	result, perr := parseProbeOutput(out)
	if perr != nil {
		return ProbeResult{}, fmt.Errorf("decode ffprobe: %w", perr)
	}
	return *result, nil
}

// openStdinPipe is os.Pipe in production. Creation fails only on EMFILE/ENFILE,
// which tests cannot force without starving the process, so the var is the seam
// that covers the error return.
var openStdinPipe = os.Pipe

func runFFprobe(ctx context.Context, input string, stdin io.Reader) ([]byte, error) {
	// fixed/config binary; user values are operands of -i or integers; exec without shell
	cmd := exec.CommandContext(ctx, "ffprobe",
		ffHideBanner, ffLogLevel, "error",
		"-of", "json",
		"-show_streams",
		"-show_format",
		"-show_chapters",
		"-i", input,
	)
	// A non-*os.File Stdin makes Output()→Wait() block on the internal copy
	// goroutine that feeds the process pipe. With a starved torrent reader that
	// copy stays blocked long past the ctx deadline that already killed ffprobe
	// (the production failure held /api/stream/probe requests for 3–6 min).
	// Bridging through an os.Pipe hands ffprobe the fd directly so Wait() has
	// no copy in its way; our feeder goroutine unblocks when the caller's
	// closeFn closes the torrent reader right after this function returns.
	if stdin != nil {
		pr, pw, perr := openStdinPipe()
		if perr != nil {
			return nil, fmt.Errorf("ffprobe stdin pipe: %w", perr)
		}
		cmd.Stdin = pr
		go func() {
			_, _ = io.Copy(pw, stdin)
			_ = pw.Close()
		}()
		defer func() { _ = pr.Close() }() // unblocks a feeder stuck on a full pipe
	}
	out, err := cmd.Output()
	if err != nil {
		events.FFprobeExecFailed(ctx, events.ProbeMedia)
		// Output that is not even JSON is already counted above: return the exec
		// error instead of letting parseProbeOutput count it a second time.
		if len(out) == 0 || !json.Valid(out) {
			return nil, fmt.Errorf("ffprobe: %w", err)
		}
	}
	return out, nil
}

type ffprobeStream struct {
	Profile     string            `json:"profile"`
	PixelFormat string            `json:"pix_fmt"`
	Level       int               `json:"level"`
	Bitrate     string            `json:"bit_rate"`
	FrameRate   string            `json:"avg_frame_rate"`
	BFrames     int               `json:"has_b_frames"`
	Index       int               `json:"index"`
	CodecType   string            `json:"codec_type"`
	CodecName   string            `json:"codec_name"`
	Channels    int               `json:"channels"`
	Width       int               `json:"width"`  // pixels; video streams only (0 otherwise)
	Height      int               `json:"height"` // same — source of the variant ladder (HLS Phase 2)
	Tags        map[string]string `json:"tags"`
	Disposition struct {
		Default int `json:"default"`
		Forced  int `json:"forced"`
	} `json:"disposition"`
}

type ffprobeChapter struct {
	ID        int               `json:"id"`
	StartTime string            `json:"start_time"`
	EndTime   string            `json:"end_time"`
	Tags      map[string]string `json:"tags"`
}

type ffprobeOutput struct {
	Streams  []ffprobeStream  `json:"streams"`
	Chapters []ffprobeChapter `json:"chapters"`
	Format   struct {
		Duration   string `json:"duration"`
		StartTime  string `json:"start_time"`
		FormatName string `json:"format_name"`
	} `json:"format"`
}

// parseChapters maps ffprobe's chapter list to Chapters. start_time/end_time are
// seconds as strings (same shape as Format.Duration); a missing/garbage value
// just leaves the field at 0. Always returns a non-nil slice.
func parseChapters(chs []ffprobeChapter) []Chapter {
	out := []Chapter{}
	for _, ch := range chs {
		c := Chapter{Index: ch.ID}
		if s, err := strconv.ParseFloat(ch.StartTime, 64); err == nil {
			c.StartSec = s
		}
		if e, err := strconv.ParseFloat(ch.EndTime, 64); err == nil {
			c.EndSec = e
		}
		if ch.Tags != nil {
			c.Title = ch.Tags["title"]
		}
		out = append(out, c)
	}
	return out
}

func streamToTrack(st ffprobeStream) Track {
	t := Track{
		Index:    st.Index,
		Codec:    st.CodecName,
		Channels: st.Channels,
		Default:  st.Disposition.Default == 1,
		Forced:   st.Disposition.Forced == 1,
	}
	if st.Tags != nil {
		t.Language = st.Tags["language"]
		t.Title = st.Tags["title"]
	}
	return t
}

// classifyStreams separates tracks by type and captures the codec + dimensions of
// the first video stream (ignores an attached cover/thumbnail later on).
func classifyStreams(streams []ffprobeStream) (audio, subs []Track, videoCodec string, videoW, videoH int) {
	audio, subs = []Track{}, []Track{}
	for _, st := range streams {
		t := streamToTrack(st)
		switch st.CodecType {
		case "audio":
			t.Type = "audio"
			audio = append(audio, t)
		case "subtitle":
			t.Type = "subtitle"
			t.Image = isImageSubtitle(st.CodecName)
			subs = append(subs, t)
		case "video":
			if videoCodec == "" {
				videoCodec = strings.ToLower(st.CodecName)
				videoW, videoH = st.Width, st.Height
			}
		}
	}
	return audio, subs, videoCodec, videoW, videoH
}

// defaultAudioCodec returns the codec of the default audio track (or the first one).
func defaultAudioCodec(audio []Track) string {
	codec := ""
	for _, a := range audio {
		codec = strings.ToLower(a.Codec)
		if a.Default {
			break
		}
	}
	return codec
}

func parseProbeOutput(out []byte) (*ProbeResult, error) {
	var parsed ffprobeOutput
	if err := json.Unmarshal(out, &parsed); err != nil {
		events.FFprobeFailed(events.ProbeMedia, events.ProbeReasonParse)
		return nil, err
	}

	audio, subs, videoCodec, videoW, videoH := classifyStreams(parsed.Streams)
	result := &ProbeResult{
		Audio:       audio,
		Subtitles:   subs,
		Chapters:    parseChapters(parsed.Chapters),
		VideoCodec:  videoCodec,
		VideoWidth:  videoW,
		VideoHeight: videoH,
	}
	result.setVideoFacts(parsed.Streams)
	if parsed.Format.Duration != "" {
		if d, perr := strconv.ParseFloat(parsed.Format.Duration, 64); perr == nil {
			result.DurationSec = d
		}
	}
	if v, perr := strconv.ParseFloat(parsed.Format.StartTime, 64); perr == nil {
		result.StartTimeSec = v
	}
	// Container = first name in format_name (e.g. "matroska,webm" → "matroska").
	if fn := parsed.Format.FormatName; fn != "" {
		result.Container = strings.ToLower(strings.SplitN(fn, ",", 2)[0])
	}
	result.AudioCodec = defaultAudioCodec(result.Audio)
	result.NeedsTranscode, result.TranscodeReason = classifyTranscode(result.Container, result.VideoCodec, result.AudioCodec)
	return result, nil
}

func isImageSubtitle(codec string) bool {
	switch codec {
	case "hdmv_pgs_subtitle", "dvd_subtitle", "dvdsub", "pgssub", "xsub", "bd_pcm_dvb_subtitle":
		return true
	}
	return false
}

type probeInput struct {
	input   string
	stdin   io.Reader
	closeFn func() error
}

func (s *Streamer) resolveProbeInput(hash metainfo.Hash, fileIdx int, readahead int64) (probeInput, error) {
	if s.filePathResolver != nil {
		if path, ok := s.filePathResolver(hash, fileIdx); ok {
			return probeInput{input: path}, nil
		}
	}
	s.mu.Lock()
	e, ok := s.active[hash]
	if !ok {
		s.mu.Unlock()
		return probeInput{}, ErrTorrentNotActive
	}
	files := e.t.Files()
	s.mu.Unlock()
	if fileIdx < 0 || fileIdx >= len(files) {
		return probeInput{}, errors.New(ErrFileIndexOutOfRange)
	}
	f := files[fileIdx]
	r := s.openReader(f)
	r.SetReadahead(readahead)
	r.SetResponsive()
	return probeInput{input: pipe0, stdin: r, closeFn: r.Close}, nil
}

// ExtractSubtitle pulls one embedded text-subtitle track out of the file as WebVTT.
// Image-based subs (PGS, DVD) are rejected — those need burn-in via transcoding.
// trackIdx must be the absolute stream index from Probe()'s Subtitles[i].Index.
// ExtractThumbnail seeks `atSeconds` into the given file and grabs a single
// frame as JPEG. Cached on disk under .thumbs/{hash}/{file}/{bucket}.jpg where
// bucket = round(seconds / 10), so consecutive hover positions reuse the same
// thumb and the disk doesn't explode. Resolution capped at 240 wide to keep
// payloads tiny (~20 KB each).
//
// Returns (jpeg, fromCache, error). Empty bytes + nil error means we couldn't
// decode at that timestamp (rare — likely seeking past the end). The handler
// translates that into HTTP 204.
func (s *Streamer) ExtractThumbnail(ctx context.Context, hash metainfo.Hash, fileIdx int, atSeconds int) ([]byte, bool, error) {
	return s.extractThumbnail(ctx, hash, fileIdx, atSeconds, true)
}

// TryExtractThumbnail is ExtractThumbnail for the hover preview: when every
// extraction slot is busy it returns ErrThumbnailBusy at once instead of
// queueing, so scrubbing across the bar can't pile up ffmpeg runs.
func (s *Streamer) TryExtractThumbnail(ctx context.Context, hash metainfo.Hash, fileIdx int, atSeconds int) ([]byte, bool, error) {
	return s.extractThumbnail(ctx, hash, fileIdx, atSeconds, false)
}

// thumbExtractions is process-wide: one streamer per process, and the bound is
// about host resources (bandwidth, RSS), not per-instance state.
var thumbExtractions = newThumbGate(maxThumbExtractions)

func (s *Streamer) extractThumbnail(ctx context.Context, hash metainfo.Hash, fileIdx int, atSeconds int, waitForSlot bool) ([]byte, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if atSeconds < 0 {
		atSeconds = 0
	}
	bucket := atSeconds / 10 // quantize to 10s — keeps hover responsive without spamming ffmpeg
	cacheDir := filepath.Join(s.cfg.DataDir, ".thumbs", hash.HexString(), fmt.Sprintf("%d", fileIdx))
	cachePath := filepath.Join(cacheDir, fmt.Sprintf("%d.jpg", bucket))
	// #nosec G304 -- path validated by Browser.ResolvePath (traversal/symlink guard) or derived from internal hash/config
	if data, err := os.ReadFile(cachePath); err == nil {
		return data, true, nil
	}

	run := func() ([]byte, error) { return s.runThumbnailFFmpeg(ctx, hash, fileIdx, bucket, cacheDir, cachePath) }
	key := cachePath
	var out []byte
	var err error
	if waitForSlot {
		out, err = thumbExtractions.wait(ctx, key, run)
	} else {
		out, err = thumbExtractions.try(key, run)
	}
	return out, false, err
}

// runThumbnailFFmpeg grabs one frame at bucket*10s and caches it. A failed
// decode returns (nil, nil) — the caller answers 204.
func (s *Streamer) runThumbnailFFmpeg(ctx context.Context, hash metainfo.Hash, fileIdx, bucket int, cacheDir, cachePath string) ([]byte, error) {
	pi, ierr := s.resolveProbeInput(hash, fileIdx, 8*1024*1024)
	if ierr != nil {
		return nil, ierr
	}
	if pi.closeFn != nil {
		defer pi.closeFn()
	}

	// -ss before -i is "fast seek" via container index; less accurate but much faster.
	// We're only producing a preview tooltip image — pixel-accuracy is overkill.
	// fixed/config binary; user values are operands of -i or integers; exec without shell
	cmd := exec.CommandContext(ctx, ffBinary,
		ffHideBanner, ffLogLevel, "error",
		"-ss", fmt.Sprintf("%d", bucket*10),
		"-i", pi.input,
		"-frames:v", "1",
		"-vf", "scale=240:-2", // 240 wide preserving aspect — height auto-computed
		"-q:v", "5", // 1-31, lower=better; 5 is sweet spot for previews
		"-f", "mjpeg",
		"-y",
		pipe1,
	)
	if pi.stdin != nil {
		cmd.Stdin = pi.stdin
	}
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil, nil
	}
	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	if err := os.MkdirAll(cacheDir, 0o755); err == nil {
		// media/cache file; 0644 intentional for readability
		_ = os.WriteFile(cachePath, out, 0o644)
	}
	return out, nil
}

// ExtractArtwork pulls the embedded cover-art picture stream out of an audio
// file (MP3 APIC frame, FLAC PICTURE block, M4A covr atom, etc.) via ffmpeg and
// caches the JPEG on disk. Subsequent requests hit the disk cache for free.
//
// Returns (jpegBytes, fromCache, error). Empty bytes + nil error means the file
// has no embedded artwork — caller should serve a fallback placeholder.
func (s *Streamer) ExtractArtwork(ctx context.Context, hash metainfo.Hash, fileIdx int) ([]byte, bool, error) {
	cacheDir := filepath.Join(s.cfg.DataDir, ".artwork")
	cachePath := filepath.Join(cacheDir, fmt.Sprintf("%s-%d.jpg", hash.HexString(), fileIdx))
	// Empty marker: same path + ".empty" suffix to negative-cache "no artwork" without re-running ffmpeg.
	emptyMarker := cachePath + ".empty"
	if _, err := os.Stat(emptyMarker); err == nil {
		return nil, true, nil
	}
	// #nosec G304 -- path validated by Browser.ResolvePath (traversal/symlink guard) or derived from internal hash/config
	if data, err := os.ReadFile(cachePath); err == nil {
		return data, true, nil
	}

	// Cover art typically sits in the header for MP3/FLAC, so a smaller readahead
	// is enough — we don't need to wait for the whole audio file.
	pi, ierr := s.resolveProbeInput(hash, fileIdx, 2*1024*1024)
	if ierr != nil {
		return nil, false, ierr
	}
	if pi.closeFn != nil {
		defer pi.closeFn()
	}

	// `-map 0:v -map -0:V` selects attached pictures only, excluding regular
	// video streams (e.g. a music-video stream baked into the same file).
	// fixed/config binary; user values are operands of -i or integers; exec without shell
	cmd := exec.CommandContext(ctx, ffBinary,
		ffHideBanner, ffLogLevel, "error",
		"-i", pi.input,
		"-map", "0:v",
		"-map", "-0:V",
		"-c", "copy",
		"-f", "mjpeg",
		"-frames:v", "1",
		"-y",
		pipe1,
	)
	if pi.stdin != nil {
		cmd.Stdin = pi.stdin
	}
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		// Negative-cache so we don't burn ffmpeg again next time.
		// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
		_ = os.MkdirAll(cacheDir, 0o755)
		// media/cache file; 0644 intentional for readability
		_ = os.WriteFile(emptyMarker, []byte{}, 0o644)
		return nil, false, nil
	}
	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	if err := os.MkdirAll(cacheDir, 0o755); err == nil {
		// media/cache file; 0644 intentional for readability
		_ = os.WriteFile(cachePath, out, 0o644)
	}
	return out, false, nil
}

func (s *Streamer) ExtractSubtitle(ctx context.Context, hash metainfo.Hash, fileIdx, trackIdx int) ([]byte, error) {
	var input string
	var stdin io.Reader
	var closeFn func() error

	if s.filePathResolver != nil {
		if path, ok := s.filePathResolver(hash, fileIdx); ok {
			input = path
		}
	}

	if input == "" {
		s.mu.Lock()
		e, ok := s.active[hash]
		if !ok {
			s.mu.Unlock()
			return nil, ErrTorrentNotActive
		}
		files := e.t.Files()
		s.mu.Unlock()
		if fileIdx < 0 || fileIdx >= len(files) {
			return nil, errors.New(ErrFileIndexOutOfRange)
		}
		f := files[fileIdx]
		r := s.openReader(f)
		r.SetReadahead(4 * 1024 * 1024)
		r.SetResponsive()
		closeFn = r.Close

		input = pipe0
		stdin = r
	}

	if closeFn != nil {
		defer closeFn()
	}

	// fixed/config binary; user values are operands of -i or integers; exec without shell
	cmd := exec.CommandContext(ctx, ffBinary,
		ffHideBanner, ffLogLevel, "error",
		"-i", input,
		"-map", fmt.Sprintf("0:%d", trackIdx),
		"-c:s", "webvtt",
		"-f", "webvtt",
		"-y",
		pipe1,
	)
	if stdin != nil {
		cmd.Stdin = stdin
	}

	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg extract: %w", err)
	}
	if len(out) == 0 {
		return nil, errors.New("ffmpeg returned empty subtitle (track may be image-based or unsupported codec)")
	}
	return out, nil
}
