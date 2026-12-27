package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func TestSeedPolicyConflictIsASettingsRefusal(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	respondSettingsError(c, streamer.ErrLoopbackServed)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"key":"seedTrackers"`) || !strings.Contains(w.Body.String(), `"reason":"loopback_served"`) || !strings.Contains(w.Body.String(), "Drive") {
		t.Fatalf("expected a refusal naming the preference: %d %s", w.Code, w.Body)
	}
}

func TestSettingsApplySeedPolicyOnlyAfterSaving(t *testing.T) {
	const source = "magnet:?tr=https%3A%2F%2Fseed.invalid%2Fannounce"
	const update = `{"seedTrackers":["seed.invalid"]}`
	for _, route := range []struct{ method, path string }{{"PUT", "/stream"}, {"PATCH", "/preferences"}} {
		t.Run(route.method, func(t *testing.T) {
			f := newPrefsFixture(t, "port: 8989\n")
			f.r = prefsRouter(f.cfg, t.TempDir(), f.s) // A directory cannot be replaced by the settings file.
			if w := f.do(route.method, route.path, update); w.Code != http.StatusInternalServerError || f.s.ProtectedMagnet(source) {
				t.Fatalf("a failed save must keep the previous policy: %d", w.Code)
			}
			f.r = prefsRouter(f.cfg, f.path, f.s)
			if w := f.do(route.method, route.path, update); w.Code != http.StatusOK || !f.s.ProtectedMagnet(source) {
				t.Fatalf("a successful save must update the live policy: %d", w.Code)
			}
		})
	}
}
