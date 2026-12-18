package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
)

func TestManagerPortStatus(t *testing.T) {
	const path = "/api/downloads/peer-port"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"port":12345}`)) }))
	defer srv.Close()
	router := gin.New()
	router.GET(path, peerStatus(srv.URL, func() int { return 12345 }))
	matched := doReq(router, http.MethodGet, path, "")
	if matched.Body.String() != `{"forwarded":12345,"listen":12345,"vpn":"aligned"}` || matched.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("aligned port response: %s", matched.Body.String())
	}
	for _, tc := range []struct{ url, want string }{
		{"", `{"listen":0,"vpn":"off"}`},
		{srv.URL, `{"forwarded":12345,"listen":0,"vpn":"mismatch"}`},
		{":secret", `{"listen":0,"vpn":"unknown"}`},
	} {
		t.Setenv("JACKUI_GLUETUN_CONTROL_URL", tc.url)
		if got := doReq(streamRoleRouter(t, auth.RoleUser), "GET", path, ""); got.Code != 403 {
			t.Fatalf("user got %d", got.Code)
		}
		if got := doReq(streamRoleRouter(t, auth.RoleAdmin), "GET", path, ""); got.Code != 200 || got.Body.String() != tc.want {
			t.Errorf("admin got %d %s", got.Code, got.Body.String())
		}
	}
}
