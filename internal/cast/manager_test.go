package cast

import (
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/auth"
)

func TestDeviceAdminSessionScope(t *testing.T) {
	s := &session{req: Request{Claims: &auth.Claims{UserID: 1}}}
	m := &Manager{sessions: map[string]*session{"s": s}, slots: map[string]*session{"tv": s}}
	c := &auth.Claims{UserID: 2, Role: auth.RoleAdmin, AMR: auth.AMRDevice}
	if _, err := m.Get("s", c); !errors.Is(err, ErrNoSession) {
		t.Errorf("foreign session: %v", err)
	}
	if busy, v, _ := m.Busy("tv", c); !busy || v != nil {
		t.Error("foreign session details visible")
	}
	c.AMR = ""
	if _, err := m.Get("s", c); err != nil {
		t.Fatal(err)
	}
	c.AMR, c.UserID = auth.AMRDevice, 1
	if _, err := m.Get("s", c); err != nil {
		t.Fatal(err)
	}
}
