package handlers

import (
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

// The route is open to every account, and the topic may be the server's.
func TestNotifyTestErrorHidesTheServerTopic(t *testing.T) {
	for base, cause := range map[string]string{"http://127.0.0.1:1": "connection refused", "http://h:bad": "invalid port"} {
		cfg := &config.Config{Notifications: config.NotificationsConfig{NtfyBaseURL: base, NtfyDefaultTopic: "SECRETTOPIC"}}
		c, w := hgDnewCtx("POST", "/api/user/notify-test")
		NotifyTest(cfg, nil)(c)
		if got := w.Body.String(); strings.Contains(got, "SECRETTOPIC") || !strings.Contains(got, cause) {
			t.Errorf("%s: body = %q, want %q without the topic", base, got, cause)
		}
	}
}
