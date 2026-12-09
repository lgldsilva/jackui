package local

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/localstream"
	"github.com/lgldsilva/jackui/internal/transcode"
)

func encHLSRouter(t *testing.T, b gin.HandlerFunc) *gin.Engine {
	t.Helper()
	r := gin.New()
	r.GET("/hls", b)
	return r
}

func TestLocalHLSMasterEncryptedMissingFile(t *testing.T) {
	b, _, root := newEncMount(t, map[string][]byte{"a.wav": wavBytes()})
	mgr := hgBManager(t)
	t.Cleanup(mgr.Stop)
	r := encHLSRouter(t, LocalHLSMaster(b, mgr, nil, nil))

	w := hgBGET(t, r, "/hls?mount=Media&path=missing.wav")
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing: status = %d, want 404 (%s)", w.Code, w.Body.String())
	}
	// A broken key store must never be mistaken for a plaintext file.
	b.SetCrypto(nil)
	w = hgBGET(t, r, "/hls?mount=Media&path=a.wav")
	if w.Code != http.StatusNotFound {
		t.Fatalf("no key store: status = %d, want 404 (%s)", w.Code, w.Body.String())
	}
	assertNoDiskWrites(t, root)
}

// The whole encrypted HLS path: size from the container header, duration probed
// off the loopback view, then the transcoder reads the decrypted handle.
func TestLocalHLSMasterEncryptedServesVODPlaylist(t *testing.T) {
	if !hasBinary("ffmpeg") || !hasBinary("ffprobe") {
		t.Skip("ffmpeg/ffprobe not installed")
	}
	ffmpeg, _ := exec.LookPath("ffmpeg")
	transcode.SetCachedForTesting(&transcode.Capabilities{FFmpegPath: ffmpeg, Preferred: "libx264"})
	t.Cleanup(transcode.ResetCachedForTesting)
	b, fsys, root := newEncMount(t, map[string][]byte{"a.wav": wavBytes()})
	mgr := hgBManager(t)
	t.Cleanup(mgr.Stop)
	reg := localstream.NewRegistry(1)
	r := gin.New()
	r.GET("/hls", LocalHLSMaster(b, mgr, reg, nil))
	r.GET("/seg", LocalHLSSegment(b, mgr))

	w := hgBGET(t, r, "/hls?mount=Media&path=a.wav&token=tk")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.HasPrefix(body, "#EXTM3U") || !strings.Contains(body, "/api/local/hls/seg?") ||
		!strings.Contains(body, "mount=Media") || !strings.Contains(body, "token=tk") {
		t.Fatalf("playlist = %s", body)
	}
	if fsys.openCount() < 2 {
		t.Fatalf("decrypted view opened %d times, want probe + transcoder", fsys.openCount())
	}
	assertNoDiskWrites(t, root)

	// The segment endpoint validates the path without touching the disk.
	w = hgBGET(t, r, "/seg?mount=Media&path=a.wav&seg=..%2Fx.ts")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad seg name status = %d", w.Code)
	}
	w = hgBGET(t, r, "/seg?mount=Media&path=other.wav&seg=seg_00000.ts")
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown session status = %d, want 404", w.Code)
	}
}

func TestStartLocalHLSSessionEncryptedOpenFailure(t *testing.T) {
	mgr := hgBManager(t)
	t.Cleanup(mgr.Stop)
	c, w := newTestCtx()
	boom := errors.New("crypto: open failed")
	sess, err := startLocalHLSSession(c, mgr, nil, localHLSSource{
		mount: "Media", path: "a.wav",
		open: func() (io.ReadSeekCloser, int64, error) { return nil, 0, boom },
	})
	if sess != nil || !errors.Is(err, boom) {
		t.Fatalf("sess=%v err=%v", sess, err)
	}
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
}

func TestStartLocalHLSSessionPlainOpenFailure(t *testing.T) {
	mgr := hgBManager(t)
	t.Cleanup(mgr.Stop)
	c, w := newTestCtx()
	sess, err := startLocalHLSSession(c, mgr, nil, localHLSSource{mount: "Test", path: "x", abs: "/nonexistent/x.mkv"})
	if sess != nil || err == nil || w.Code != http.StatusInternalServerError {
		t.Fatalf("sess=%v err=%v code=%d", sess, err, w.Code)
	}
}

func TestMountSourceWrapsOnlyWithRegistry(t *testing.T) {
	rc := encReader{nil}
	if got := mountSource(nil, "k", rc, 0); got != io.ReadSeekCloser(rc) {
		t.Fatal("nil registry must return the raw handle")
	}
	reg := localstream.NewRegistry(1)
	if got := mountSource(reg, "k", rc, 4); got == io.ReadSeekCloser(rc) {
		t.Fatal("registry must wrap the handle in a metered session")
	}
}

func TestResolveLocalHLSInputEncryptedHandle(t *testing.T) {
	b, _, _ := newEncMount(t, map[string][]byte{"a.wav": wavBytes()})
	c, _ := newTestCtx()
	c.Request = httptest.NewRequest("GET", "/hls", nil)
	abs, st, size, open, _, ok := resolveLocalHLSInput(c, b, nil, "Media", "a.wav")
	if !ok || abs != "" || st != nil || size != int64(len(wavBytes())) || open == nil {
		t.Fatalf("abs=%q st=%v size=%d open=%v ok=%v", abs, st, size, open != nil, ok)
	}
	rc, n, err := open()
	if err != nil || n != size {
		t.Fatalf("open: n=%d err=%v", n, err)
	}
	head := make([]byte, 4)
	_, _ = io.ReadFull(rc, head)
	_ = rc.Close()
	if string(head) != "RIFF" {
		t.Fatalf("handle did not serve plaintext: %q", head)
	}
}

func TestServeLocalPlaylistEventRewritesSegments(t *testing.T) {
	dir := t.TempDir()
	m3u8 := "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4.0,\nseg_00000.ts\n\n#EXTINF:2.0,\nseg_00001.ts\n"
	if err := os.WriteFile(filepath.Join(dir, "index.m3u8"), []byte(m3u8), 0o600); err != nil {
		t.Fatal(err)
	}
	c, w := newTestCtx()
	serveLocalPlaylist(c, &transcode.HLSSession{Dir: dir}, func(n string) string { return "/s/" + n })
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status=%d cc=%q", w.Code, w.Header().Get("Cache-Control"))
	}
	got := w.Body.String()
	if !strings.Contains(got, "\n/s/seg_00000.ts\n") || !strings.Contains(got, "\n/s/seg_00001.ts\n") ||
		!strings.Contains(got, "#EXTINF:4.0,") {
		t.Fatalf("playlist = %q", got)
	}
}

func TestServeLocalPlaylistEventUnreadable(t *testing.T) {
	c, w := newTestCtx()
	serveLocalPlaylist(c, &transcode.HLSSession{Dir: t.TempDir()}, func(n string) string { return n })
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
}
