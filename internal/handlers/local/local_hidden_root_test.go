package local

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
)

// Hiding a root-like path would be a no-op locally but used to be stored; it
// is rejected. Unhiding stays allowed so legacy rows can be cleaned up.
func TestLocalSetHidden_RejectsRootLikePath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	b := lb.NewBrowser([]config.ExternalMount{{Name: "M", Path: t.TempDir()}})
	s, _ := newCurtainStreamer(t)
	router := gin.New()
	router.POST("/api/local/hidden", LocalSetHidden(b, s))

	post := func(body string) int {
		req := httptest.NewRequest("POST", "/api/local/hidden", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w.Code
	}
	for _, p := range []string{"/", ".", "./", "..", "/.."} {
		if code := post(`{"mount":"M","path":"` + p + `","hidden":true}`); code != http.StatusBadRequest {
			t.Errorf("hide %q: status %d, want 400", p, code)
		}
		if code := post(`{"mount":"M","path":"` + p + `","hidden":false}`); code != http.StatusOK {
			t.Errorf("unhide %q: status %d, want 200", p, code)
		}
	}
	if code := post(`{"mount":"M","path":"secret","hidden":true}`); code != http.StatusOK {
		t.Errorf("hide a real folder: status %d, want 200", code)
	}
}
