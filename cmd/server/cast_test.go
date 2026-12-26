package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

func loopbackCast(deps *appDeps) {
	deps.cfg.Cast = config.CastConfig{Enabled: true, MediaURL: "http://127.0.0.1:1", MediaAddr: "127.0.0.1:0", Subnet: "127.0.0.0/24"}
	initCast(deps)
}

func TestInitCastGuards(t *testing.T) {
	deps := &appDeps{cfg: &config.Config{}}
	initCast(deps) // off
	deps.cfg.Cast.Enabled = true
	deps.cfg.Node.Role = config.NodeRoleEdge
	initCast(deps)
	deps.cfg.Node.Role = ""
	initCast(deps) // no auth
	if deps.cast != nil || len(deps.cleanup) != 0 {
		t.Fatal("nothing may start")
	}
}

func TestCastBadSettingsOnlyTurnItOff(t *testing.T) {
	e := newActiveEnv(t)
	for _, c := range []config.CastConfig{
		{Enabled: true},
		{Enabled: true, MediaURL: "http://127.0.0.1:1", MediaAddr: "127.0.0.1:99999", Subnet: "127.0.0.0/24"},
	} {
		e.deps.cfg.Cast = c
		initCast(e.deps)
		if e.deps.cast != nil {
			t.Fatalf("%+v started", c)
		}
	}
	if raw := e.want(t, call{"ana", "GET", "/api/cast/devices", ""}, 200); !strings.Contains(raw, `"enabled":false`) {
		t.Fatal(raw)
	}
	e.want(t, call{"ana", "POST", "/api/cast/sessions", `{}`}, 404)
}

// The real router, before and with the access policy active.
func TestCastRoutes(t *testing.T) {
	e := newActiveEnv(t, loopbackCast)
	t.Cleanup(e.deps.runCleanup)
	check := func() {
		t.Helper()
		if raw := e.want(t, call{"ana", "GET", "/api/cast/devices", ""}, 200); !strings.Contains(raw, `"enabled":true`) {
			t.Fatal(raw)
		}
		e.want(t, call{"ana", "GET", "/api/admin/cast/devices", ""}, 403)
		e.want(t, call{"ana", "POST", "/api/admin/cast/devices", `{}`}, 403)
		e.want(t, call{"root", "GET", "/api/admin/cast/devices", ""}, 200)
		e.want(t, call{"root", "POST", "/api/admin/cast/devices", `{"location":"http://192.0.2.1/x"}`}, 400)
		e.want(t, call{"visita", "POST", "/api/cast/sessions", `{}`}, 403)
		e.want(t, call{"ana", "GET", "/api/cast/sessions/none", ""}, 404)
		e.want(t, call{"ana", "POST", "/api/cast/sessions", `{"deviceId":1,"infoHash":"` + e2eHeld + `"}`}, 403)
		e.want(t, call{"nobody", "GET", "/api/cast/devices", ""}, 401)
	}
	check()
	e.activate(t)
	check()
	// The media port serves neither the interface nor the API.
	for _, path := range []string{"/", "/api/status", "/healthz", "/m/x/video.mkv"} {
		resp, err := http.Get("http://" + e.deps.cast.media.String() + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("media port answers %s with %d", path, resp.StatusCode)
		}
	}
}
