package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
)

func TestSeriesEdgeUsesDownloadPrimary(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test-Route", r.Method+" "+r.URL.RequestURI())
		w.WriteHeader(http.StatusNoContent)
	}))
	defer primary.Close()
	deps := routerDeps(t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: primary.URL})
	deps.tokenMgr = auth.NewTokenManager([]byte("test-secret-key-32-bytes-long!!"), time.Minute)
	token, _, err := deps.tokenMgr.SignAccess(&auth.User{ID: 7, Username: "viewer", Role: auth.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	router := setupRouter(deps)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/search?q=Example&seriesPreview=1"},
		{"GET", "/api/tmdb/tv/7/episodes"},
		{"GET", "/api/tmdb/search/tv?q=lost"},
		{"POST", "/api/stream/metadata/resolve"},
		{"GET", "/api/search"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if tc.path == "/api/search" {
			if w.Header().Get("X-Test-Route") != "" || w.Code != 400 {
				t.Errorf("ordinary search status %d", w.Code)
			}
		} else if w.Code != 204 || w.Header().Get("X-Test-Route") != tc.method+" "+tc.path {
			t.Errorf("%s status %d via %q", tc.path, w.Code, w.Header().Get("X-Test-Route"))
		}
	}
}
