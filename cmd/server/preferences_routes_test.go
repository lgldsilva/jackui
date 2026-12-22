package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/routers/legacy"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
)

// Only a signed-in admin reaches /api/preferences, on either node; the edge
// answers for its own config instead of relaying to the primary.
func TestPreferencesRoutesAreAdminOnlyAndNodeLocal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("%s %s reached the primary", r.Method, r.URL.Path)
	}))
	defer primary.Close()
	tokens := auth.NewTokenManager([]byte("test-secret-0123456789abcdef0123"), 15*time.Minute)
	bearer := func(sign func(*auth.User) (string, time.Time, error), role auth.Role) string {
		tok, _, err := sign(&auth.User{ID: 1, Username: "u", Role: role})
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + tok
	}
	spec, err := openapi3.NewLoader().LoadFromFile("../../docs/api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	specRouter, err := legacy.NewRouter(spec)
	if err != nil {
		t.Fatal(err)
	}
	callers := map[string]struct {
		header string
		want   int
	}{
		"anonymous": {"", http.StatusUnauthorized},
		"guest":     {bearer(tokens.SignAccess, auth.RoleGuest), http.StatusForbidden},
		"user":      {bearer(tokens.SignAccess, auth.RoleUser), http.StatusForbidden},
		"device":    {bearer(tokens.SignDeviceAccess, auth.RoleAdmin), http.StatusForbidden},
		"admin":     {bearer(tokens.SignAccess, auth.RoleAdmin), http.StatusOK},
	}
	for name, node := range map[string]config.NodeConfig{
		"primary": {}, "edge": {Role: config.NodeRoleEdge, PrimaryURL: primary.URL},
	} {
		deps := routerDeps(t, node)
		deps.tokenMgr = tokens
		deps.cfg.Auth.Enabled = true
		deps.configPath = filepath.Join(t.TempDir(), "config.yaml")
		r := setupRouter(deps)
		for who, c := range callers {
			for method, body := range map[string]string{http.MethodGet: "", http.MethodPatch: `{"readaheadMB":24}`} {
				req := httptest.NewRequest(method, "/api/preferences", strings.NewReader(body))
				if c.header != "" {
					req.Header.Set("Authorization", c.header)
				}
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				if w.Code != c.want {
					t.Errorf("%s: %s as %s = %d, want %d: %s", name, method, who, w.Code, c.want, w.Body)
				}
				resp := w.Result()
				resp.Request = req
				validateAgainstSpec(t, specRouter, resp)
			}
		}
		if deps.cfg.StreamSnapshot().ReadaheadMB != 24 {
			t.Errorf("%s: the admin's change was not applied", name)
		}
	}
}
