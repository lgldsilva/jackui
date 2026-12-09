package local

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func playGET(t *testing.T, b http.Handler, url string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	b.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
	return w
}

// LocalPlay on an encrypted mount must resolve the file through the crypto
// layer. The protected tree holds only ciphertext under protected names, so
// there is NO plaintext-named file on disk to stat.
func TestLocalPlayEncryptedResolvesThroughCrypto(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{"song.wav": wavBytes()})
	r := gin.New()
	r.GET("/api/local/play", LocalPlay(b, nil))

	w := playGET(t, r, "/api/local/play?mount=Media&path=song.wav")
	if w.Code != http.StatusOK {
		t.Fatalf("regression: LocalPlay on an encrypted mount answers %d (%s): resolveLocalFile "+
			"(local_play.go:44-70) os.Stat()s the plaintext-named abs path, which never exists "+
			"under protected names, so the encrypted branch at local_play.go:269 is unreachable "+
			"in production", w.Code, strings.TrimSpace(w.Body.String()))
	}
	var resp LocalPlayResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Kind != "direct" || !strings.Contains(resp.URL, "/api/local/file") {
		t.Fatalf("resp = %+v", resp)
	}
	if hasBinary("ffprobe") && resp.ACodec != "pcm_s16le" {
		t.Fatalf("ffprobe did not read the decrypted view: %+v", resp)
	}
	if fsys.openCount() == 0 {
		t.Fatal("decrypted view was never opened")
	}
	assertNoDiskWrites(t, root)
}

// The encrypted branch must probe the DECRYPTED loopback view: the protected
// tree holds only ciphertext, so probing anything on disk would read garbage.
func TestLocalPlayEncryptedProbesDecryptedView(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{"song.wav": wavBytes(), "clip.mp4": []byte("not media yet")})
	r := gin.New()
	r.GET("/api/local/play", LocalPlay(b, nil))

	w := playGET(t, r, "/api/local/play?mount=Media&path=song.wav&token=tk")
	if w.Code != http.StatusOK {
		t.Fatalf("audio status = %d: %s", w.Code, w.Body.String())
	}
	var resp LocalPlayResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Kind != "direct" || !strings.HasSuffix(resp.URL, "&token=tk") {
		t.Fatalf("audio resp = %+v", resp)
	}
	if hasBinary("ffprobe") && resp.ACodec != "pcm_s16le" {
		t.Fatalf("audio probe read the ciphertext placeholder: %+v", resp)
	}

	// Forced HLS never needs a probe.
	w = playGET(t, r, "/api/local/play?mount=Media&path=clip.mp4&transcode=hls")
	if !strings.Contains(w.Body.String(), `"client_forced"`) {
		t.Fatalf("forced hls = %s", w.Body.String())
	}

	t.Run("video codec comes from the decrypted view", func(t *testing.T) {
		video := mpeg4Video(t)
		fsys.mu.Lock()
		fsys.files["clip.mp4"] = video
		fsys.mu.Unlock()
		w := playGET(t, r, "/api/local/play?mount=Media&path=clip.mp4")
		if w.Code != http.StatusOK {
			t.Fatalf("video status = %d: %s", w.Code, w.Body.String())
		}
		var resp LocalPlayResp
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if hasBinary("ffprobe") && (resp.Kind != "hls" || resp.VCodec != "mpeg4") {
			t.Fatalf("video resp = %+v", resp)
		}
	})
	assertNoDiskWrites(t, root)
}

func TestLocalPlayBatchEncrypted(t *testing.T) {
	b, fsys, _ := newEncMount(t, map[string][]byte{
		"a.wav": wavBytes(),
		"b.mp4": []byte("not really a video"),
	})
	r := gin.New()
	r.POST("/api/local/play/batch", LocalPlayBatch(b, nil))

	w := doBatch(r, `{"mount":"Media","paths":["a.wav","b.mp4","missing.mkv","../escape.mkv"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Items []LocalPlayBatchItem `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 4 {
		t.Fatalf("items = %+v", resp.Items)
	}
	if it := resp.Items[0]; it.Kind != "direct" || it.Error != "" || (hasBinary("ffprobe") && it.ACodec != "pcm_s16le") {
		t.Fatalf("audio item = %+v", it)
	}
	// An unreadable video falls back to the safe-extension direct play.
	if it := resp.Items[1]; it.Error != "" || it.URL == "" {
		t.Fatalf("video item = %+v", it)
	}
	if it := resp.Items[2]; it.Error != "not found" || it.URL != "" {
		t.Fatalf("missing item = %+v", it)
	}
	if it := resp.Items[3]; it.Error == "" || it.URL != "" {
		t.Fatalf("traversal item = %+v", it)
	}

	// A failing key store hides the file (no ciphertext fallback, no stat leak).
	fsys.mu.Lock()
	fsys.failOpen = true
	fsys.mu.Unlock()
	w = doBatch(r, `{"mount":"Media","paths":["a.wav"]}`)
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp.Items) != 1 || resp.Items[0].Error != "not found" {
		t.Fatalf("failed crypto item = %+v", resp.Items)
	}
}

func TestLocalPlayBatchEncryptedWithoutKeyStore(t *testing.T) {
	b, _, _ := newEncMount(t, map[string][]byte{"a.wav": wavBytes()})
	b.SetCrypto(nil)
	r := gin.New()
	r.POST("/api/local/play/batch", LocalPlayBatch(b, nil))
	w := doBatch(r, `{"mount":"Media","paths":["a.wav"]}`)
	var resp struct {
		Items []LocalPlayBatchItem `json:"items"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp.Items) != 1 || resp.Items[0].Error != "not found" || resp.Items[0].URL != "" {
		t.Fatalf("items = %+v", resp.Items)
	}
}
