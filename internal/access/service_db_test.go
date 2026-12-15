package access

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
)

type fixture struct {
	svc                        *Service
	store                      *auth.Store
	admin, admin2, user, user2 int
	guest, pending, disabled   int
}

// newFixture seeds the phase-1 accounts: two admins, two users, a guest, a
// pending and a disabled account (no real data, isolated schema).
func newFixture(t *testing.T) fixture {
	t.Helper()
	db := dbtest.NewDB(t)
	ctx := context.Background()
	st, err := auth.New(db)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(name string, role auth.Role, status auth.Status) int {
		id, err := st.CreateUser(ctx, name, "pw-123456789", role)
		if err != nil {
			t.Fatal(err)
		}
		if status != auth.StatusActive {
			if err := st.SetStatus(ctx, id, status); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	f := fixture{svc: New(db, nil), store: st}
	f.admin = mk("root", auth.RoleAdmin, auth.StatusActive)
	f.admin2 = mk("root2", auth.RoleAdmin, auth.StatusActive)
	f.user = mk("ana", auth.RoleUser, auth.StatusActive)
	f.user2 = mk("bia", auth.RoleUser, auth.StatusActive)
	f.guest = mk("visita", auth.RoleGuest, auth.StatusActive)
	f.pending = mk("nova", auth.RoleUser, auth.StatusPending)
	f.disabled = mk("fora", auth.RoleUser, auth.StatusDisabled)
	return f
}

func (f fixture) activate(t *testing.T) {
	t.Helper()
	p, err := f.svc.Preview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Activate(context.Background(), f.admin, p.Digest); err != nil {
		t.Fatal(err)
	}
}

func claims(uid int, role auth.Role, device bool) *auth.Claims {
	c := &auth.Claims{UserID: uid, Role: role}
	if device {
		c.AMR = auth.AMRDevice
	}
	return c
}

// call runs one request through Enforce with the given caller.
func (f fixture) call(t *testing.T, c *auth.Claims, method, path string) int {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	// Same key auth.Required uses (auth's own tests set it the same way).
	r.Use(func(ctx *gin.Context) { ctx.Set("auth.claims", c) })
	r.Use(f.svc.Enforce())
	r.Handle(method, path, func(ctx *gin.Context) { ctx.Status(http.StatusNoContent) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w.Code
}

func TestEnforceChangesNothingBeforeActivation(t *testing.T) {
	f := newFixture(t)
	if got := f.call(t, claims(f.guest, auth.RoleGuest, false), "POST", "/api/stream/add"); got != http.StatusNoContent {
		t.Fatalf("inactive policy must keep legacy behaviour, got %d", got)
	}
	if got := f.call(t, claims(f.user, auth.RoleUser, false), "GET", "/api/brand-new"); got != http.StatusNoContent {
		t.Fatalf("inactive policy must not deny unknown routes yet, got %d", got)
	}
}

func TestEnforceAfterActivation(t *testing.T) {
	f := newFixture(t)
	f.activate(t)
	// f.call requests the route pattern itself, so the torrent it names is
	// ":hash". A guest plays what its library holds (torrent_db_test.go has
	// the refusals).
	f.hold(t, "library", f.guest, ":hash")
	cases := []struct {
		name         string
		c            *auth.Claims
		method, path string
		want         int
	}{
		{"guest plays", claims(f.guest, auth.RoleGuest, false), "GET", "/api/stream/:hash/:file", 204},
		{"guest saves progress", claims(f.guest, auth.RoleGuest, false), "PUT", "/api/library/progress", 204},
		// The handler limits this one to what the account already holds.
		{"guest reaches reactivation", claims(f.guest, auth.RoleGuest, false), "POST", "/api/stream/add", 204},
		{"guest cannot upload a torrent", claims(f.guest, auth.RoleGuest, false), "POST", "/api/stream/add-file", 403},
		{"guest cannot search", claims(f.guest, auth.RoleGuest, false), "GET", "/api/search", 403},
		{"guest cannot list downloads", claims(f.guest, auth.RoleGuest, false), "GET", "/api/downloads", 403},
		{"guest manages own security", claims(f.guest, auth.RoleGuest, false), "POST", "/api/auth/password", 204},
		{"user searches", claims(f.user, auth.RoleUser, false), "GET", "/api/search", 204},
		{"user has no watch folder by default", claims(f.user, auth.RoleUser, false), "GET", "/api/watch/held", 403},
		{"user is not admin", claims(f.user, auth.RoleUser, false), "GET", "/api/admin/audit", 403},
		{"token role is not trusted", claims(f.user, auth.RoleAdmin, false), "GET", "/api/admin/audit", 403},
		{"device keeps downloads", claims(f.user, auth.RoleUser, true), "GET", "/api/downloads", 204},
		{"device never publishes", claims(f.user, auth.RoleUser, true), "POST", "/api/publication/direct", 403},
		{"pending gets nothing", claims(f.pending, auth.RoleUser, false), "GET", "/api/stream/:hash/:file", 403},
		{"disabled gets nothing", claims(f.disabled, auth.RoleUser, false), "GET", "/api/library", 403},
		{"deleted account gets nothing", claims(999999, auth.RoleAdmin, false), "GET", "/api/library", 403},
		{"unknown route denied", claims(f.admin, auth.RoleAdmin, false), "GET", "/api/brand-new", 403},
		{"admin administers", claims(f.admin, auth.RoleAdmin, false), "GET", "/api/admin/audit", 204},
	}
	for _, c := range cases {
		if got := f.call(t, c.c, c.method, c.path); got != c.want {
			t.Errorf("%s: %s %s = %d, want %d", c.name, c.method, c.path, got, c.want)
		}
	}
}

func TestOverridesVersionedAndRevokeAtOnce(t *testing.T) {
	f := newFixture(t)
	f.activate(t)
	ctx := context.Background()
	user := claims(f.user, auth.RoleUser, false)
	if got := f.call(t, user, "GET", "/api/search"); got != 204 {
		t.Fatalf("baseline %d", got)
	}
	v, err := f.svc.SetOverrides(ctx, f.admin, f.user, map[string]bool{Search: false, Watch: true}, 0)
	if err != nil || v != 1 {
		t.Fatalf("set: v=%d err=%v", v, err)
	}
	if got := f.call(t, user, "GET", "/api/search"); got != 403 {
		t.Fatalf("revocation must apply on the next request, got %d", got)
	}
	if got := f.call(t, user, "GET", "/api/watch/held"); got != 204 {
		t.Fatalf("explicit watch exception not applied, got %d", got)
	}
	if _, err := f.svc.SetOverrides(ctx, f.admin, f.user, map[string]bool{}, 0); !errors.Is(err, ErrStale) {
		t.Fatalf("stale editor must be refused, got %v", err)
	}
	view, err := f.svc.ViewFor(ctx, f.user, false)
	if err != nil || view.Version != 1 || view.Overrides[Search] || !view.Active {
		t.Fatalf("view %+v %v", view, err)
	}
	if _, err := f.svc.SetOverrides(ctx, f.admin, 999999, nil, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing account: %v", err)
	}
	list, err := f.svc.AuditList(ctx, 0, 10)
	if err != nil || len(list) < 2 || list[0].Operation != "permissions.update" || list[0].Ref != "search=false,watch=true" {
		t.Fatalf("audit %+v %v", list, err)
	}
}

func TestLastAdminSurvivesConcurrentEdits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, id := range []int{f.admin, f.admin2} {
		wg.Add(1)
		go func(i, id int) {
			defer wg.Done()
			_, errs[i] = f.svc.SetOverrides(ctx, f.user, id, map[string]bool{Admin: false}, 0)
		}(i, id)
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrLastAdmin):
			t.Fatalf("unexpected error %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("exactly one admin may lose admin, %d did", ok)
	}
}

func TestActivationNeedsTheReviewedDigest(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, err := f.svc.Preview(ctx)
	if err != nil || p.Active || len(p.Digest) != 64 {
		t.Fatalf("preview %+v %v", p, err)
	}
	var guest PreviewUser
	for _, u := range p.Users {
		if u.ID == f.guest {
			guest = u
		}
		if u.ID == 0 {
			t.Fatal("the anonymous sentinel must not be listed")
		}
	}
	if len(guest.Changes) == 0 || guest.Changes[0] != "search:off" {
		t.Fatalf("guest changes %v", guest.Changes)
	}
	if _, err := f.svc.SetOverrides(ctx, f.admin, f.user, map[string]bool{Drive: false}, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Activate(ctx, f.admin, p.Digest); !errors.Is(err, ErrStale) {
		t.Fatalf("an edit after review must invalidate the digest, got %v", err)
	}
	if err := f.svc.Activate(ctx, f.admin, ""); !errors.Is(err, ErrStale) {
		t.Fatalf("empty digest: %v", err)
	}
	f.activate(t)
	again, _ := f.svc.Preview(ctx)
	if err := f.svc.Activate(ctx, f.admin, again.Digest); !errors.Is(err, ErrStale) {
		t.Fatalf("activating twice: %v", err)
	}
	if err := f.svc.Deactivate(ctx, f.admin); err != nil {
		t.Fatal(err)
	}
	if got := f.call(t, claims(f.guest, auth.RoleGuest, false), "POST", "/api/stream/add"); got != 204 {
		t.Fatalf("deactivation must restore the legacy rules, got %d", got)
	}
}

func TestStateCacheFailsClosedWithoutHistory(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.State(context.Background()); err != nil {
		t.Fatal(err)
	}
	cold := New(f.svc.DB, nil)
	_ = f.svc.DB.Close()
	if _, err := f.svc.State(context.Background()); err != nil {
		t.Fatalf("a warm cache must keep serving: %v", err)
	}
	base := time.Now()
	f.svc.now = func() time.Time { return base.Add(2 * f.svc.TTL) }
	if _, err := f.svc.State(context.Background()); err != nil {
		t.Fatalf("a briefly stale value may still serve: %v", err)
	}
	f.svc.now = func() time.Time { return base.Add(4 * f.svc.TTL) }
	if _, err := f.svc.State(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("a value older than the stale bound must fail closed, got %v", err)
	}
	cold.TTL = time.Nanosecond
	if _, err := cold.State(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("a cold cache must fail closed, got %v", err)
	}
	if got := (fixture{svc: cold}).call(t, claims(f.user, auth.RoleUser, false), "GET", "/api/search"); got != http.StatusServiceUnavailable {
		t.Fatalf("enforce must fail closed, got %d", got)
	}
}
