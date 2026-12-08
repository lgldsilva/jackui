package local

import (
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
)

func TestClassifyThumbKind(t *testing.T) {
	cases := map[string]thumbMediaKind{
		"clip.mp4":   thumbKindVideo,
		"movie.MKV":  thumbKindVideo,
		"photo.heic": thumbKindHeic,
		"IMG.HEIF":   thumbKindHeic,
		"pic.jpg":    thumbKindImage,
		"art.png":    thumbKindImage,
		"scan.tiff":  thumbKindImage,
		"notes.md":   thumbKindUnsupported,
		"book.pdf":   thumbKindUnsupported,
	}
	for name, want := range cases {
		if got := classifyThumbKind(name); got != want {
			t.Errorf("classifyThumbKind(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestParseThumbWidthBuckets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := map[string]int{
		"":     320,
		"bad":  320,
		"-5":   320,
		"120":  160,
		"160":  160,
		"200":  320,
		"320":  320,
		"500":  640,
		"640":  640,
		"1200": 1600,
		"4096": 1600,
	}
	for q, want := range cases {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		url := "/api/local/thumb"
		if q != "" {
			url += "?w=" + q
		}
		c.Request = httptest.NewRequest(http.MethodGet, url, nil)
		if got := parseThumbWidth(c); got != want {
			t.Errorf("parseThumbWidth(w=%q) = %d, want %d", q, got, want)
		}
	}
}

func TestLocalThumb_ImagePNGConversionAndCache(t *testing.T) {
	if _, err := exec.LookPath(ffBinary); err != nil {
		t.Skip("ffmpeg not installed on host")
	}
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "cache")
	origCache := localThumbCacheDir
	SetLocalThumbCacheDir(cacheDir)
	t.Cleanup(func() { localThumbCacheDir = origCache })

	imgPath := filepath.Join(dir, "sample.png")
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 180, B: 90, A: 255})
		}
	}
	f, err := os.Create(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	b := lb.NewBrowser([]config.ExternalMount{{Name: "Pics", Path: dir}})
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/local/thumb", LocalThumb(b))

	req := httptest.NewRequest(http.MethodGet, "/api/local/thumb?mount=Pics&path=sample.png&w=160", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("Content-Type = %q, want image/jpeg", ct)
	}
	if w.Body.Len() == 0 {
		t.Fatal("expected non-empty JPEG thumbnail body")
	}
}

func TestAllowedUploadExtsAndImageContentTypes(t *testing.T) {
	for _, ext := range []string{".heic", ".heif", ".png", ".jpg", ".md", ".mmd", ".csv", ".json", ".pdf"} {
		if !allowedUploadExts[ext] {
			t.Errorf("expected %s to be allowed in allowedUploadExts", ext)
		}
	}
	for _, blocked := range []string{".html", ".htm", ".js", ".svg", ".exe"} {
		if allowedUploadExts[blocked] {
			t.Errorf("expected active/dangerous ext %s to remain blocked", blocked)
		}
	}
	if localMediaContentType[".heic"] != "image/heic" {
		t.Errorf("expected .heic content type image/heic, got %q", localMediaContentType[".heic"])
	}
}
