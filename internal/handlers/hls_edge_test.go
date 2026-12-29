package handlers

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/fftest"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transcode"
)

// torrentHLSRig serves a downloaded 1080p torrent with two audio tracks through
// the real routes, on a node that runs one session at a time.
func torrentHLSRig(t *testing.T, hash string) (*transcode.HLSSessionManager, func(path string) *httptest.ResponseRecorder) {
	t.Helper()
	fftest.Require(t, "ffmpeg", "ffprobe")
	gin.SetMode(gin.TestMode)
	transcode.ResetCachedForTesting()
	t.Cleanup(transcode.ResetCachedForTesting)
	if _, err := transcode.Probe(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(t.TempDir(), "film.mkv")
	out, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error",
		"-f", "lavfi", "-i", "color=size=1920x1080:rate=24:duration=8", "-f", "lavfi", "-i", "sine=duration=8",
		"-map", "0:v", "-map", "1:a", "-map", "1:a", "-c:v", "mpeg4", "-c:a", "aac", media).CombinedOutput()
	if err != nil {
		fftest.Skipf(t, "fixture: %v %s", err, out)
	}
	st, err := downloads.New(seededPool(t))
	if err != nil {
		t.Fatal(err)
	}
	const user = 1
	d, err := st.Create(t.Context(), downloads.Download{UserID: user, InfoHash: hash, Magnet: MagnetPrefix + hash, Name: "film"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetFilePath(t.Context(), user, d.ID, media); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetStatusForUser(t.Context(), user, downloads.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	s := streamer.NewForTesting()
	s.SetFilePathResolver(func(metainfo.Hash, int) (string, bool) { return media, true })
	m, err := transcode.NewHLSManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	m.SetSessionLimits(1, 0)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("auth.claims", &auth.Claims{UserID: user, Role: auth.RoleAdmin})
		c.Next()
	})
	r.GET("/hls/:hash/:file/index.m3u8", StreamHLSMaster(s, m, st, nil))
	r.GET("/hls/:hash/:file/:seg", StreamHLSSegment(s, m, st))
	r.GET("/hls/:hash/:file/v/:variant/index.m3u8", StreamHLSVariant(s, m, st))
	r.GET("/hls/:hash/:file/v/:variant/:seg", StreamHLSSegment(s, m, st))
	return m, func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/hls/"+hash+"/0/"+path, nil))
		return w
	}
}

func videoHeight(t *testing.T, segment []byte) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "seg.ts")
	if err := os.WriteFile(file, segment, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=height", "-of", "csv=p=0", file).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
}

// The ARM edge offered 1080p and 720p with room for one session: Safari opened
// the first, asked for the second and was told the server was full by itself.
func TestEdgeServesTorrentInOneQuality(t *testing.T) {
	m, get := torrentHLSRig(t, "e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1")
	m.SetConvertLimits(480, 2)
	m.RegisterPlayback("u1", "p1-edge")

	w := get("index.m3u8?native_hls=1&playback=p1-edge")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "#EXT-X-STREAM-INF") || !strings.Contains(w.Body.String(), "seg_00000.ts") {
		t.Fatalf("%d, want a media playlist:\n%s", w.Code, w.Body.String())
	}
	seg := get("seg_00000.ts?native_hls=1&playback=p1-edge")
	if got := videoHeight(t, seg.Body.Bytes()); got != "480" {
		t.Fatalf("height %s (%d), want 480", got, seg.Code)
	}
	if got := m.PlaybackStatus("u1", "p1-edge"); got != "active" {
		t.Fatalf("playback is %q", got)
	}
}

// Without conversion limits the master stays, and a refused quality leaves the
// one on screen alone.
func TestRefusedQualityDoesNotEndThePlayback(t *testing.T) {
	m, get := torrentHLSRig(t, "e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2")
	m.RegisterPlayback("u1", "p1-full")
	const q = "index.m3u8?native_hls=1&playback=p1-full"

	if w := get(q); countStreamInf(w.Body.String()) != 2 {
		t.Fatalf("%d, want a master with two qualities:\n%s", w.Code, w.Body.String())
	}
	if w := get("v/0/" + q); w.Code != http.StatusOK {
		t.Fatalf("first quality: %d %s", w.Code, w.Body.String())
	}
	if w := get("v/1/" + q); w.Code != http.StatusTooManyRequests {
		t.Fatalf("second quality: %d", w.Code)
	}
	if got := m.PlaybackStatus("u1", "p1-full"); got != "active" {
		t.Fatalf("playback is %q", got)
	}
}

func TestEdgeSwitchesTorrentAudioTrack(t *testing.T) {
	checkTorrentAudioSwitch(t, 24, 8)
}

func TestEdgeSwitchesTorrentAudioTrackAtCapacity(t *testing.T) {
	checkTorrentAudioSwitch(t, 1, 1)
}

func checkTorrentAudioSwitch(t *testing.T, global, perUser int) {
	t.Helper()
	m, get := torrentHLSRig(t, "e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3")
	m.SetSessionLimits(global, perUser)
	m.SetConvertLimits(480, 2)
	m.RegisterPlayback("u1", "p1-audio")
	const q = "native_hls=1&playback=p1-audio"
	if w := get("index.m3u8?" + q); w.Code != http.StatusOK {
		t.Fatalf("default track: %d %s", w.Code, w.Body.String())
	}
	if w := get("index.m3u8?audio=2&" + q); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "audio=2") {
		t.Fatalf("second track: %d %s", w.Code, w.Body.String())
	}
	if w := get("seg_00000.ts?" + q); w.Code != http.StatusNotFound {
		t.Fatalf("late segment of the old track: %d", w.Code)
	}
	if w := get("seg_00000.ts?audio=2&" + q); w.Code != http.StatusOK {
		t.Fatalf("segment of the new track: %d", w.Code)
	}
	if got := m.PlaybackStatus("u1", "p1-audio"); got != "active" {
		t.Fatalf("playback is %q", got)
	}
}
