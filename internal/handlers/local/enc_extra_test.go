package local

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/transcode"
)

// Auto-subtitle hashing opens the file by path; on an encrypted mount that
// path is ciphertext, so the fetch must NOT start there (and still starts on a
// plaintext mount).
func TestLocalPlayAutoSubtitlesOnlyOnPlaintextMounts(t *testing.T) {
	b, _, root := newEncMount(t, map[string][]byte{"m.mp4": []byte("not a real video")})
	// resolveLocalFile stats the plaintext name, so a placeholder lets the play
	// reach the fetcher decision.
	if err := os.WriteFile(filepath.Join(root, "m.mp4"), []byte("ct"), 0o600); err != nil {
		t.Fatal(err)
	}
	plainRoot := plainMountRoot(t, b)
	if err := os.WriteFile(filepath.Join(plainRoot, "p.mp4"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &fakeLocalFetcher{}
	r := gin.New()
	r.GET("/play", LocalPlay(b, nil, f))
	if w := hgBGET(t, r, "/play?mount=Media&path=m.mp4"); w.Code != http.StatusOK {
		t.Fatalf("encrypted play: %d %s", w.Code, w.Body.String())
	}
	if n := f.startCalls(); n != 0 {
		t.Fatalf("auto-subtitle fetch started %d times on an encrypted mount", n)
	}
	if w := hgBGET(t, r, "/play?mount=Plain&path=p.mp4"); w.Code != http.StatusOK {
		t.Fatalf("plain play: %d", w.Code)
	}
	if n := f.startCalls(); n != 1 {
		t.Fatalf("plain mount fetch calls = %d, want 1", n)
	}
}

func plainMountRoot(t *testing.T, b *lb.Browser) string {
	t.Helper()
	for _, m := range b.MountsFor("") {
		if m.Name == "Plain" {
			return m.Path
		}
	}
	t.Fatal("no Plain mount")
	return ""
}

// The curtain still hides entries of an encrypted mount in the batch resolver:
// same answer as a missing file, and the decrypted view is never opened.
func TestLocalPlayBatchEncryptedHiddenCurtain(t *testing.T) {
	b, fsys, _ := newEncMount(t, map[string][]byte{"secret/a.wav": wavBytes(), "open.wav": wavBytes()})
	s, fav := newCurtainStreamer(t)
	if err := fav.SetLocalPathHidden(context.Background(), 1, "Media", "secret", true); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "test", Role: auth.RoleUser}))
	r.POST("/api/local/play/batch", LocalPlayBatch(b, s))
	w := doBatch(r, `{"mount":"Media","paths":["secret/a.wav","open.wav"]}`)
	var resp struct {
		Items []LocalPlayBatchItem `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || len(resp.Items) != 2 {
		t.Fatalf("%v %s", err, w.Body.String())
	}
	if resp.Items[0].Error != "not found" || resp.Items[0].URL != "" {
		t.Fatalf("hidden item leaked: %+v", resp.Items[0])
	}
	if resp.Items[1].Error != "" || resp.Items[1].URL == "" {
		t.Fatalf("visible item = %+v", resp.Items[1])
	}
	if got := fsys.openCount(); got == 0 {
		t.Fatal("visible item never read the decrypted view")
	}
}

func TestLocalThumbEncryptedMountAccessDenied(t *testing.T) {
	root := t.TempDir()
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Media", Path: root, Encrypt: true, AllowedUsers: []string{"bob"}}})
	fsys := newEncFS(root, map[string][]byte{"p.png": pngBytes(t)})
	b.SetCrypto(fsys)
	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleUser}))
	r.GET("/thumb", LocalThumb(b))
	r.GET("/file", LocalFile(b, nil, nil))
	if w := thumbGET(t, r, "/thumb?mount=Media&path=p.png"); w.Code != http.StatusForbidden {
		t.Fatalf("thumb: %d", w.Code)
	}
	if w := thumbGET(t, r, "/file?mount=Media&path=p.png"); w.Code != http.StatusForbidden {
		t.Fatalf("file: %d", w.Code)
	}
	if fsys.openCount() != 0 {
		t.Fatal("a forbidden request reached the key store")
	}
}

func TestDuplicatesDeleteEncryptedGuardOrder(t *testing.T) {
	b, fsys, _ := newEncMount(t, map[string][]byte{"a.mkv": []byte("x")})
	body := map[string]any{"mount": "Media", "paths": []string{"a.mkv"}}
	// Non-admin: stopped by the write gate (403) before the encryption answer.
	if w := invokeJSONHandler(t, LocalDuplicatesDelete(b, nil, nil), http.MethodPost, "/d", body, false); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin: %d", w.Code)
	}
	if w := invokeJSONHandler(t, LocalDuplicatesDelete(b, nil, nil), http.MethodPost, "/d", map[string]any{"mount": "Media"}, true); w.Code != http.StatusBadRequest {
		t.Fatalf("no paths: %d", w.Code)
	}
	if fsys.openCount() != 0 {
		t.Fatal("refused request reached the key store")
	}
}

// Plain (non-encrypted) HLS still works end to end through the same session
// plumbing: the cache-ready / probe / stat.Size() branch of resolveLocalHLSInput.
func TestLocalHLSMasterPlainMountStillServes(t *testing.T) {
	if !hasBinary("ffmpeg") {
		t.Skip("ffmpeg not installed")
	}
	ffmpeg, _ := exec.LookPath("ffmpeg")
	transcode.SetCachedForTesting(&transcode.Capabilities{FFmpegPath: ffmpeg, Preferred: "libx264"})
	t.Cleanup(transcode.ResetCachedForTesting)
	b, dir := hgBBrowser(t)
	if err := os.WriteFile(filepath.Join(dir, "a.wav"), wavBytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr := hgBManager(t)
	t.Cleanup(mgr.Stop)
	r := gin.New()
	r.GET("/hls", LocalHLSMaster(b, mgr, nil, nil))
	w := hgBGET(t, r, "/hls?mount=Test&path=a.wav")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "#EXTM3U") {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
}
