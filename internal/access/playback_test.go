package access

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/local"
)

func TestWatchPlaybackStopsOpenResponse(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/local/file", nil)
	permit := true
	if !WatchPlayback(c, func(context.Context) bool { return permit }) {
		t.Fatal("initial authorization refused")
	}
	c.Header("Cache-Control", "public")
	if _, err := c.Writer.WriteString("authorized"); err != nil {
		t.Fatal(err)
	}
	permit = false
	c.Writer.(*playbackWriter).next = time.Time{}
	if _, err := c.Writer.Write([]byte("revoked")); err == nil {
		t.Fatal("write after revocation")
	}
	permit = true
	if _, err := c.Writer.WriteString("again"); err == nil {
		t.Fatal("revoked stream reopened")
	}
	if w.Body.String() != "authorized" || w.Result().Header.Get("Cache-Control") != "private, no-store" {
		t.Fatal(w.Body.String(), w.Header())
	}
}

func TestSafeLocalPathRejectsAliases(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "ana", "hidden"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("hidden", filepath.Join(dir, "ana", "other")); err != nil {
		t.Fatal(err)
	}
	b := local.NewBrowser([]config.ExternalMount{{Name: "demo", Path: dir, UserSubpath: true}})
	for _, p := range []string{"other", "other/new", "../bia", "./hidden", "folder//file", "a\\b"} {
		if SafeLocalPath(b, "ana", "demo", p) {
			t.Errorf("accepted %q", p)
		}
	}
	if !SafeLocalPath(b, "ana", "demo", "new/child") || SafeLocalPath(b, "", "demo", "") {
		t.Fatal("incorrect user scope")
	}
}

func TestGuestResumeWithActualMiddleware(t *testing.T) {
	f := newFixture(t)
	r := gin.New()
	r.Use(func(c *gin.Context) { auth.SetClaims(c, claims(f.guest, auth.RoleGuest, false)) }, f.svc.Enforce(), auth.GuestRestrict())
	ok := func(c *gin.Context) { c.Status(204) }
	r.PATCH("/api/library/:id", ok)
	r.PUT("/api/library/progress", ok)
	r.DELETE("/api/library/:id", ok)
	call := func(method, path string, want int) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != want {
			t.Errorf("%s %s got %d want %d", method, path, w.Code, want)
		}
	}
	call("PATCH", "/api/library/9", 403)
	f.activate(t)
	call("PATCH", "/api/library/9", 204)
	call("PUT", "/api/library/progress", 204)
	call("DELETE", "/api/library/9", 403)
}

func TestRPCRequiresCurrentDownloadAndStreamAccess(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if ok, admin := f.svc.RPCAllowed(ctx, f.user, true); !ok || !admin {
		t.Fatal("legacy changed")
	}
	f.activate(t)
	if ok, admin := f.svc.RPCAllowed(ctx, f.user, true); !ok || admin {
		t.Fatal("trusted token")
	}
	if ok, admin := f.svc.RPCAllowed(ctx, f.admin, true); !ok || !admin {
		t.Fatal("admin refused")
	}
	if ok, _ := f.svc.RPCAllowed(ctx, f.guest, false); ok {
		t.Fatal("guest accepted")
	}
	if _, err := f.svc.SetOverrides(ctx, f.admin, f.user, map[string]bool{Stream: false}, 0); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.svc.RPCAllowed(ctx, f.user, false); ok {
		t.Fatal("stream revoked")
	}
}

func TestActiveAdminDoesNotInheritPrivateOwnership(t *testing.T) {
	f := newFixture(t)
	token := claims(f.admin, auth.RoleAdmin, false)
	f.activate(t)
	for _, p := range []string{"/api/library/7", "/api/playlists", "/api/history", "/api/downloads/5"} {
		if code, admin := f.seenRole(t, token, "GET", p); code != 204 || admin {
			t.Errorf("%s status %d admin %v", p, code, admin)
		}
	}
}

// A subscriber that only waits for events writes nothing by itself: once the
// grant is gone the request must end, or the client never learns to reconnect.
func TestWatchPlaybackEndsTheRequestOnceRevoked(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/api/events", nil)
	permit := true
	if !WatchPlayback(c, func(context.Context) bool { return permit }) {
		t.Fatal("initial authorization refused")
	}
	waiting := c.Request.Context() // what the handler's loop selects on
	if _, err := c.Writer.WriteString(": connected\n\n"); err != nil || waiting.Err() != nil {
		t.Fatalf("an allowed subscriber was cut: %v, %v", err, waiting.Err())
	}
	permit = false
	c.Writer.(*playbackWriter).next = time.Time{}
	if _, err := c.Writer.WriteString(": ping\n\n"); err == nil {
		t.Fatal("wrote after revocation")
	}
	if waiting.Err() == nil {
		t.Fatal("the connection stays open with nothing left to say")
	}
}
