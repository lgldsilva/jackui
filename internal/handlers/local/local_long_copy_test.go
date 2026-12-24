package local

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/fftest"
	"github.com/lgldsilva/jackui/internal/localstream"
	"github.com/lgldsilva/jackui/internal/transcode"
)

// A long H.264 episode with AC3 keeps its video over the real HTTP chain, and a
// seek to the end is answered. The same file without smart=1 is converted.
func TestLongLocalFileIsCopiedOverHTTP(t *testing.T) {
	fftest.Require(t, "ffmpeg", "ffprobe")
	b, dir := hgBBrowser(t)
	if _, err := transcode.Probe(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x120:rate=12:duration=200",
		"-f", "lavfi", "-i", "sine=duration=200", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-level", "5.1", "-g", "100",
		"-c:a", "ac3", filepath.Join(dir, "episode.mkv")).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	m, err := transcode.NewHLSManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("auth.claims", &auth.Claims{UserID: 1, Role: auth.RoleAdmin})
		c.Next()
	})
	r.GET("/api/local/hls/index.m3u8", LocalHLSMaster(b, m, localstream.NewRegistry(1), nil))
	r.GET("/api/local/hls/seg", LocalHLSSegment(b, m))
	srv := httptest.NewServer(r)
	defer srv.Close()
	get := func(url string) string {
		t.Helper()
		res, err := srv.Client().Get(srv.URL + url)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %.200s", url, res.StatusCode, data)
		}
		return string(data)
	}
	for id, copied := range map[string]bool{"p1-copy": true, "p1-convert": false} {
		if !m.RegisterPlayback("u1", id) {
			t.Fatal("registration")
		}
		smart := ""
		if copied {
			smart = "&smart=1"
		}
		body := get("/api/local/hls/index.m3u8?mount=Test&path=episode.mkv&playback=" + id + smart)
		if got := m.PlaybackMode("u1", id) == "audio"; got != copied || strings.Contains(body, "INDEPENDENT") == copied || !strings.Contains(body, "#EXT-X-ENDLIST") {
			t.Fatalf("copied=%v mode=%q\n%.400s", copied, m.PlaybackMode("u1", id), body)
		}
		total, last := 0.0, ""
		for line := range strings.SplitSeq(body, "\n") {
			if v, ok := strings.CutPrefix(line, "#EXTINF:"); ok {
				d, _ := strconv.ParseFloat(strings.TrimSuffix(v, ","), 64)
				total += d
			} else if strings.HasPrefix(line, "/api/") {
				last = line
			}
		}
		if total < 199.5 || total > 200.5 || len(get(last)) < 188 {
			t.Fatalf("playlist covers %.2f s", total)
		}
	}
}

func TestCopiedPlaylistDeclaresRealLengths(t *testing.T) {
	got := string(buildCopiedVODPlaylist([]float64{4.5, 10.01, 3}, func(n string) string { return "/x/" + n }))
	want := "#EXTM3U\n#EXT-X-VERSION:6\n#EXT-X-TARGETDURATION:11\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n" +
		"#EXTINF:4.500,\n/x/seg_00000.ts\n#EXTINF:10.010,\n/x/seg_00001.ts\n#EXTINF:3.000,\n/x/seg_00002.ts\n#EXT-X-ENDLIST\n"
	if got != want {
		t.Fatalf("got:\n%s", got)
	}
}

func TestConvertedPlaylistIsUnchanged(t *testing.T) {
	got := string(localVODPlaylist(&transcode.HLSSession{DurationSec: 9.5}, func(n string) string { return n }))
	want := "#EXTM3U\n#EXT-X-VERSION:6\n#EXT-X-TARGETDURATION:5\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n" +
		"#EXTINF:4.000,\nseg_00000.ts\n#EXTINF:4.000,\nseg_00001.ts\n#EXTINF:1.500,\nseg_00002.ts\n#EXT-X-ENDLIST\n"
	if got != want {
		t.Fatalf("got:\n%s", got)
	}
}
