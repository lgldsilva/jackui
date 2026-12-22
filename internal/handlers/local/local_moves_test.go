package local

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// A move waiting in the queue already tells what it needs.
func TestLocalMoveEntry_RecordsItsPathsWhileQueued(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	mkSrcFile(t, src, "film.mkv")
	b := lb.NewBrowser([]config.ExternalMount{{Name: "A", Path: src}, {Name: "B", Path: dst}})
	tr := transfer.New(1)
	gate, holding, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	tr.Submit("ahead", "test", 1, 1, func(j *transfer.Job) { close(holding); <-gate; j.Done() })
	<-holding

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/api/local/move", strings.NewReader(`{"srcMount":"A","srcPath":"film.mkv","dstMount":"B"}`))
	c.Set("auth.claims", &auth.Claims{UserID: 1, Username: "admin", Role: auth.RoleAdmin})
	LocalMoveEntry(b, nil, nil, tr)(c)
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	got := tr.MovingPaths()
	for _, want := range []string{filepath.Join(src, "film.mkv"), filepath.Join(dst, "film.mkv")} {
		if !slices.Contains(got, want) {
			t.Errorf("paths = %v, want %q among them", got, want)
		}
	}
	close(gate)
	go func() { tr.WaitIdle(t.Context()); close(done) }()
	<-done
	if _, err := os.Stat(filepath.Join(dst, "film.mkv")); err != nil {
		t.Error(err)
	}
}

// Every source of the batch counts from the start, before any name is looked up,
// and each destination before its copy.
func TestLocalPromote_RecordsItsPaths(t *testing.T) {
	src, shared := t.TempDir(), t.TempDir()
	mkSrcFile(t, src, "a.mkv")
	mkSrcFile(t, src, "b.mkv")
	tr := transfer.New()
	var seen [][]string
	tr.SetOnChange(func(int) { seen = append(seen, tr.MovingPaths()) }) // at the start, and when done
	r := gin.New()
	r.POST("/api/local/promote", LocalPromote(LocalPromoteDeps{Browser: lb.NewBrowser([]config.ExternalMount{{Name: "Meus downloads", Path: src}}), SharedDir: shared, Tracker: tr}))
	if w, _ := postPromote(t, r, localPromoteReq{Mount: "Meus downloads", Paths: []string{"a.mkv", "b.mkv"}}); w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	if len(seen) != 2 {
		t.Fatalf("changes = %v", seen)
	}
	sources := []string{filepath.Join(src, "a.mkv"), filepath.Join(src, "b.mkv")}
	if !slices.Equal(seen[0], sources) {
		t.Errorf("at the start = %v, want %v", seen[0], sources)
	}
	if want := append(sources, filepath.Join(shared, "a.mkv"), filepath.Join(shared, "b.mkv")); !slices.Equal(seen[1], want) {
		t.Errorf("before the end = %v, want %v", seen[1], want)
	}
	if got := tr.MovingPaths(); len(got) != 0 {
		t.Errorf("paths left = %v", got)
	}
}

// A panic (gin recovers it) must not leave the paths recorded until a restart.
func TestLocalPromote_PanicHoldsNothing(t *testing.T) {
	src, shared := t.TempDir(), t.TempDir()
	mkSrcFile(t, src, "a.mkv")
	tr := transfer.New()
	r := gin.New()
	r.Use(gin.RecoveryWithWriter(io.Discard))
	r.POST("/api/local/promote", LocalPromote(LocalPromoteDeps{
		Browser: lb.NewBrowser([]config.ExternalMount{{Name: "Meus downloads", Path: src}}), SharedDir: shared, Tracker: tr,
		Downloads: &downloads.Store{}, // panics when the moved row is looked up
	}))
	if w, _ := postPromote(t, r, localPromoteReq{Mount: "Meus downloads", Paths: []string{"a.mkv"}}); w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d: the test proves nothing", w.Code)
	}
	if got := tr.MovingPaths(); len(got) != 0 {
		t.Errorf("paths left = %v", got)
	}
	if jobs := tr.List(0, true); len(jobs) != 1 || jobs[0].Status != transfer.StatusFailed {
		t.Errorf("jobs = %+v, want one that failed", jobs)
	}
}
