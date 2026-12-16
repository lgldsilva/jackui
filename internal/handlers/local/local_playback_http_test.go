package local

import (
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/fftest"
	"github.com/lgldsilva/jackui/internal/transcode"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSmartLiveHTTP(t *testing.T) {
	fftest.Require(t, "ffmpeg", "ffprobe")
	b, dir := hgBBrowser(t)
	if _, err := transcode.Probe(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	o, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=size=320x180:rate=24:duration=8", "-threads", "1", "-c:v", "libx264", "-g", "96", "-pix_fmt", "yuv420p", filepath.Join(dir, "video.mkv")).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(o))
	}
	m, err := transcode.NewHLSManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	m.SetSessionLimits(1, 0)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("auth.claims", &auth.Claims{UserID: 1, Role: auth.RoleAdmin}); c.Next() })
	r.GET("/api/local/hls/index.m3u8", LocalHLSMaster(b, m, nil, nil))
	r.GET("/api/local/hls/seg", LocalHLSSegment(b, m))
	srv := httptest.NewServer(r)
	defer srv.Close()
	get := func(url string, code int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+url, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != code {
			t.Fatalf("%s got %d want %d: %.140s", url, res.StatusCode, code, data)
		}
		return string(data)
	}
	var prior string
	for _, id := range []string{"p1-a", "p1-b"} {
		if !m.RegisterPlayback("u1", id) {
			t.Fatal("registration")
		}
		body := get("/api/local/hls/index.m3u8?mount=Test&path=video.mkv&smart=1&playback="+id, 200)
		if m.PlaybackMode("u1", id) != "remux" {
			t.Fatal(m.PlaybackMode("u1", id), body)
		}
		if prior != "" {
			get(prior, 410)
		}
		var seg string
		for _, s := range strings.Split(body, "\n") {
			if strings.HasPrefix(s, "/api/") {
				seg = s
				break
			}
		}
		if seg == "" || len(get(seg, 200)) < 188 {
			t.Fatalf("bad manifest %s", body)
		}
		prior = seg
	}
}
