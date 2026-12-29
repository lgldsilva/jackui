package cast

import (
	"context"
	"testing"

	"github.com/lgldsilva/jackui/internal/auth"
)

type changingContent struct {
	*fakeContent
	change func()
}

func (c changingContent) Stat(ctx context.Context, user int, hash string, index int) (File, error) {
	c.change()
	return c.fakeContent.Stat(ctx, user, hash, index)
}

func TestCastRechecksReservation(t *testing.T) {
	for _, edit := range []bool{false, true} {
		req := Request{Claims: ana, Device: Device{ID: 7, Host: "old"}, Hash: testHash}
		content := &fakeContent{name: "film.mkv"}
		m := New(Config{Client: &Client{}, Allowed: func(context.Context, *auth.Claims, int64, string, []int) (bool, error) {
			return edit, nil
		}})
		m.cfg.Content = changingContent{content, func() {
			if edit {
				m.EndDevice(req.Device.ID)
			}
		}}
		_, err := m.Start(t.Context(), req)
		m.Close()
		if err == nil || len(m.tokens) != 0 || len(m.sessions) != 0 || len(m.slots) != 0 || content.held.Load() != content.released.Load() {
			t.Errorf("edit during load = %v: stale reservation accepted or leaked: %v", edit, err)
		}
	}
}

func TestCastEditedBeforeReservation(t *testing.T) {
	for _, changed := range []Device{
		{ID: 7, Host: "new", Location: "url", UDN: "tv"},
		{ID: 7, Host: "old", Location: "url", UDN: "replacement"},
		{ID: 7, Host: "old", Location: "changed", UDN: "tv"},
	} {
		content := &fakeContent{name: "film.mkv"}
		m := New(Config{Content: content, Client: &Client{}, Allowed: func(context.Context, *auth.Claims, int64, string, []int) (bool, error) {
			return true, nil // the grant survived the edit
		}})
		req := Request{Claims: ana, Device: Device{ID: 7, Host: "old", Location: "url", UDN: "tv"}, Hash: testHash,
			LookupDevice: func(context.Context, int64) (Device, error) { return changed, nil }}
		m.EndDevice(7) // subtitle preparation has not reached Start yet
		_, err := m.Start(t.Context(), req)
		m.Close()
		if err == nil || len(m.sessions) != 0 || content.held.Load() != content.released.Load() {
			t.Errorf("accepted the old TV after an edit to %+v: %v", changed, err)
		}
	}
}
