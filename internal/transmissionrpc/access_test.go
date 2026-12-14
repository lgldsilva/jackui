package transmissionrpc

import (
	"context"
	"testing"

	"github.com/lgldsilva/jackui/internal/auth"
)

func TestRPCPolicyRecheckedOnExistingSession(t *testing.T) {
	f := newRPCAuthFixture(t)
	id := f.addUser(t, "admin", auth.RoleAdmin)
	_, sid := f.handshake(t, "admin")
	allow := true
	f.h.SetAccessCheck(func(_ context.Context, userID int, admin bool) (bool, bool) {
		if userID != id || !admin {
			t.Fatal("wrong identity")
		}
		return allow, false
	})
	if code, r := f.call(t, sid, `{"method":"session-set","arguments":{}}`); code != 200 || r.Result == "success" {
		t.Fatal("kept administrator rights")
	}
	allow = false
	for _, body := range []string{`{"method":"session-get"}`, `{"jsonrpc":"2.0","id":1,"method":"session_get"}`} {
		if code, _ := f.call(t, sid, body); code != 403 {
			t.Fatalf("revoked session got %d", code)
		}
	}
}
