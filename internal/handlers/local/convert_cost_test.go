package local

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/fftest"
	"github.com/lgldsilva/jackui/internal/transcode"
)

// On a limited node the first viewer gets 480 lines and the next one a 429.
func TestLimitedNodeConvertsAt480LinesOverHTTP(t *testing.T) {
	fftest.Require(t, "ffmpeg", "ffprobe")
	b, dir := hgBBrowser(t)
	if _, err := transcode.Probe(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=size=1280x720:rate=24:duration=8",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p10le", filepath.Join(dir, "film.mkv")).CombinedOutput()
	if err != nil {
		t.Skipf("this ffmpeg has no 10-bit H.264: %s", out)
	}
	m, err := transcode.NewHLSManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	m.SetConvertLimits(480, 2)
	user := 1
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("auth.claims", &auth.Claims{UserID: user, Role: auth.RoleAdmin})
		c.Next()
	})
	r.GET("/api/local/hls/index.m3u8", LocalHLSMaster(b, m, nil, nil))
	r.GET("/api/local/hls/seg", LocalHLSSegment(b, m))
	get := func(url string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, url, nil))
		return w
	}
	const playlist = "/api/local/hls/index.m3u8?mount=Test&path=film.mkv&smart=1&playback="
	m.RegisterPlayback("u1", "p1-a")
	first := get(playlist + "p1-a")
	_, rest, _ := strings.Cut(first.Body.String(), "/api/local/hls/seg")
	seg, _, _ := strings.Cut(rest, "\n")
	body, _ := io.ReadAll(get("/api/local/hls/seg" + seg).Body)
	file := filepath.Join(t.TempDir(), "seg.ts")
	if err := os.WriteFile(file, body, 0o600); err != nil {
		t.Fatal(err)
	}
	size, err := exec.CommandContext(t.Context(), "ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=height", "-of", "csv=p=0", file).Output()
	if err != nil || strings.TrimSpace(strings.SplitN(string(size), "\n", 2)[0]) != "480" {
		t.Fatalf("height %q, %v (playlist %d)", size, err, first.Code)
	}
	user = 2
	m.RegisterPlayback("u2", "p1-b")
	if w := get(playlist + "p1-b"); w.Code != http.StatusTooManyRequests || m.PlaybackStatus("u2", "p1-b") != "busy" {
		t.Fatalf("second viewer: %d, %q", w.Code, m.PlaybackStatus("u2", "p1-b"))
	}
}
