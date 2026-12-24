package access

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
)

func (f fixture) override(t *testing.T, uid int, key string, allowed bool) {
	t.Helper()
	e, err := loadSubject(t.Context(), f.svc.DB, uid)
	if err != nil {
		t.Fatal(err)
	}
	overrides := map[string]bool{key: allowed}
	for k, v := range e.subject.Overrides {
		if k != key {
			overrides[k] = v
		}
	}
	if _, err := f.svc.SetOverrides(t.Context(), f.admin, uid, overrides, e.version); err != nil {
		t.Fatal(err)
	}
}

const (
	streamRoute = "/api/stream/:hash/:file"
	streamURL   = "/api/stream/" + seededHash + "/0"
	driveFile   = "/api/publication/intents/:id/file"
	driveGoogle = "/api/publication/intents/:id/google"
)

// Keeping a file is more than playing it (or, for Drive, than publishing).
func TestSavingAFileNeedsTheExportPermission(t *testing.T) {
	f := newFixture(t)
	f.activate(t)
	user := claims(f.user, auth.RoleUser, false)
	requests := map[string]string{streamURL + "?download=1": streamRoute, "/api/publication/intents/x/file": driveFile, "/api/publication/intents/x/google": driveGoogle}
	for url, route := range requests {
		if got := f.reach(t, user, "GET", route, url); got != http.StatusNoContent {
			t.Errorf("%s with export: %d", url, got)
		}
	}
	f.override(t, f.user, Export, false)
	for url, route := range requests {
		if got := f.reach(t, user, "GET", route, url); got != http.StatusForbidden {
			t.Errorf("%s without export: %d", url, got)
		}
	}
	if got := f.reach(t, user, "GET", streamRoute, streamURL); got != http.StatusNoContent {
		t.Errorf("playing without export: %d", got)
	}
	f.override(t, f.user, Export, true)
	f.override(t, f.user, Drive, false)
	for _, route := range []string{driveFile, driveGoogle} {
		if got := f.reach(t, user, "GET", route, route); got != http.StatusForbidden {
			t.Errorf("%s without drive: %d", route, got)
		}
	}
}

// A paired device never reaches Drive, not even to read.
func TestDevicesNeverReachPublishedFiles(t *testing.T) {
	f := newFixture(t)
	f.activate(t)
	for _, route := range []string{driveFile, driveGoogle} {
		if got := f.reach(t, claims(f.user, auth.RoleUser, true), "GET", route, route); got != http.StatusForbidden {
			t.Errorf("%s from a device: %d", route, got)
		}
	}
}

// Taking a permission away cuts a transfer already running.
func TestRevokingExportCutsAnOpenDownload(t *testing.T) {
	for _, tc := range []struct{ route, url, revoked string }{
		{streamRoute, streamURL + "?download=1", Export},
		{driveFile, "/api/publication/intents/x/file", Export},
		{driveFile, "/api/publication/intents/x/file", Drive},
	} {
		t.Run(tc.route+" "+tc.revoked, func(t *testing.T) {
			f := newFixture(t)
			f.activate(t)
			gin.SetMode(gin.TestMode)
			r := gin.New()
			r.Use(func(c *gin.Context) { auth.SetClaims(c, claims(f.user, auth.RoleUser, false)) }, f.svc.Enforce())
			var second error
			r.GET(tc.route, func(c *gin.Context) {
				if _, err := c.Writer.Write([]byte("first")); err != nil {
					t.Error(err)
				}
				f.override(t, f.user, tc.revoked, false)
				c.Writer.(*playbackWriter).next = time.Time{}
				_, second = c.Writer.Write([]byte("second"))
				if c.Request.Context().Err() == nil {
					t.Error("the request goes on after the revocation")
				}
			})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", tc.url, nil))
			if second == nil || w.Body.String() != "first" {
				t.Fatalf("sent %q, err %v", w.Body, second)
			}
		})
	}
}

func TestExportAllowedFollowsTheFolderRules(t *testing.T) {
	f := newFolders(t)
	ctx := t.Context()
	own := filepath.Join(f.mounts[1].Path, "ana/secret/Films/movie.mp4")
	outside := filepath.Join(t.TempDir(), "movie.mp4")
	ask := func(uid int, path string, want bool) {
		t.Helper()
		if got, err := f.svc.ExportAllowed(ctx, uid, path); err != nil || got != want {
			t.Fatalf("user %d %s: %t %v, want %t", uid, path, got, err, want)
		}
	}
	ask(f.user2, own, true) // policy off: nothing applies
	f.activate(t)
	ask(f.user, own, true)
	ask(f.user, outside, true)
	ask(f.user, "", false)
	ask(f.user2, own, false) // somebody else's folder
	ask(f.disabled, outside, false)
	f.override(t, f.user, Export, false)
	ask(f.user, own, false)
}
