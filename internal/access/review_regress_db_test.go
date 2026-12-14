package access

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
)

// seenRole runs one request through Enforce and reports the profile the
// handler saw through the shared helpers (what isAdmin-scoped handlers use).
func (f fixture) seenRole(t *testing.T, c *auth.Claims, method, path string) (int, bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(ctx *gin.Context) { auth.SetClaims(ctx, c) })
	r.Use(f.svc.Enforce())
	admin := false
	r.Handle(method, path, func(ctx *gin.Context) {
		_, admin, _ = auth.UserIDFromCtx(ctx)
		ctx.Status(http.StatusNoContent)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w.Code, admin
}

// Review 🔴1: a blocked admin operation must reach every handler, not only the
// route gate: the token's admin role is narrowed to user.
func TestBlockedAdminIsNotAdminInsideHandlers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SetOverrides(ctx, f.admin2, f.admin, map[string]bool{Admin: false}, 0); err != nil {
		t.Fatal(err)
	}
	f.activate2(t)
	token := claims(f.admin, auth.RoleAdmin, false)
	for _, path := range []string{"/api/local/list", "/api/events"} {
		code, admin := f.seenRole(t, token, "GET", path)
		if code != http.StatusNoContent || admin {
			t.Errorf("%s: code=%d admin=%v, want 204 and not admin", path, code, admin)
		}
	}
	if code, admin := f.seenRole(t, claims(f.admin2, auth.RoleAdmin, false), "GET", "/api/events"); code != 204 || !admin {
		t.Errorf("a real admin must stay admin: %d %v", code, admin)
	}
	// Demoted in the database but still holding an admin token.
	if _, err := f.svc.DB.ExecContext(ctx, `UPDATE users SET role = 'guest' WHERE id = $1`, f.user); err != nil {
		t.Fatal(err)
	}
	f.svc.Invalidate()
	if code, _ := f.seenRole(t, claims(f.user, auth.RoleAdmin, false), "GET", "/api/search"); code != 403 {
		t.Errorf("demoted account kept search: %d", code)
	}
	// ⚪11: an inactive account gets no Self route either.
	if code, _ := f.seenRole(t, claims(f.disabled, auth.RoleUser, false), "POST", "/api/auth/media-token"); code != 403 {
		t.Errorf("disabled account minted a media token: %d", code)
	}
}

// activate2 activates as admin2 (the fixture's activate uses admin).
func (f fixture) activate2(t *testing.T) {
	t.Helper()
	p, err := f.svc.Preview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Activate(context.Background(), f.admin2, p.Digest); err != nil {
		t.Fatal(err)
	}
}

// Review 🔴3: activation never leaves nobody able to administer, and status or
// deletion changes share the same guard.
func TestLastAdminAcrossActivationStatusAndDeletion(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SetOverrides(ctx, f.admin2, f.admin, map[string]bool{Admin: false}, 0); err != nil {
		t.Fatal(err)
	}
	// Inactive policy: the blocked exception doesn't bite yet, so admin is
	// still a full legacy admin and admin2 may be disabled...
	if err := f.store.SetStatus(ctx, f.admin2, auth.StatusDisabled); err != nil {
		t.Fatalf("legacy rules still count admin: %v", err)
	}
	// ...but the last one never.
	if err := f.store.DeleteUser(ctx, f.admin); !errors.Is(err, auth.ErrLastAdmin) {
		t.Fatalf("deleting the last admin: %v", err)
	}
	p, err := f.svc.Preview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Activate(ctx, f.admin, p.Digest); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("activation without an effective admin: %v", err)
	}
	if err := f.store.SetStatus(ctx, f.user, auth.StatusDisabled); err != nil {
		t.Fatalf("ordinary accounts are not guarded: %v", err)
	}
}

// Second review 🔴A: blocking play (or any operation) never locks an active
// account out of its own security routes.
func TestBlockingPlayKeepsOwnSecurity(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SetOverrides(ctx, f.admin, f.user, map[string]bool{Play: false}, 0); err != nil {
		t.Fatal(err)
	}
	f.activate(t)
	c := claims(f.user, auth.RoleUser, false)
	for _, path := range []string{"/api/auth/me", "/api/auth/me/permissions", "/api/auth/password"} {
		method := "GET"
		if path == "/api/auth/password" {
			method = "POST"
		}
		if code, _ := f.seenRole(t, c, method, path); code != http.StatusNoContent {
			t.Errorf("%s %s = %d", method, path, code)
		}
	}
	if code, _ := f.seenRole(t, c, "GET", "/api/stream/:hash/:file"); code != 403 {
		t.Errorf("play must stay blocked: %d", code)
	}
}
