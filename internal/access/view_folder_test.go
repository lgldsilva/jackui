package access

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/privateroots"
)

func privateFolders(t *testing.T) folderFixture {
	t.Helper()
	f := newFolders(t)
	f.activate(t)
	privateroots.Default.Replace([]string{f.mounts[1].Path})
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
	return f
}

// The account that stops being an administrator stops receiving, mid-file.
func TestViewedFolderEndsWithTheAdminRole(t *testing.T) {
	f := privateFolders(t)
	var watched *gin.Context
	r := gin.New()
	tok := claims(f.admin, auth.RoleAdmin, false)
	r.Use(func(c *gin.Context) { auth.SetClaims(c, tok) }, f.svc.Enforce())
	var before, after error
	r.GET("/api/local/file", func(c *gin.Context) {
		watched = c
		if ViewedFolder(c) != "ana" {
			t.Errorf("viewed = %q", ViewedFolder(c))
		}
		_, before = c.Writer.Write([]byte("a"))
		if _, err := f.svc.DB.Exec(`UPDATE users SET role = 'user' WHERE id = $1`, f.admin); err != nil {
			t.Error(err)
		}
		f.svc.Invalidate()
		watched.Writer.(*playbackWriter).next = time.Time{}
		_, after = c.Writer.Write([]byte("b"))
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/local/file?mount=Private&user=ana&path=secret/Films/movie.mp4", nil))
	if watched == nil {
		t.Fatalf("refused: %d %s", w.Code, w.Body)
	}
	if before != nil || after == nil || w.Body.String() != "a" {
		t.Errorf("before = %v, after = %v, sent %q", before, after, w.Body)
	}
}

// Sharing one's own private folder keeps working, and shows only that folder.
func TestSharingOnesPrivateFolder(t *testing.T) {
	f := privateFolders(t)
	base := f.createFilms()
	if got := f.request(f.guest, "GET", base+"/files", "", 200); !strings.Contains(got, "movie.mp4") {
		t.Error(got)
	}
	f.request(f.user2, "GET", base+"/files", "", 404)
	f.request(f.guest, "GET", base+"/files?path=../..", "", 400)
	if ok, _ := privateroots.Default.Reaches(filepath.Join(f.mounts[1].Path, "ana")); !ok {
		t.Error("the fixture is not private")
	}
}
