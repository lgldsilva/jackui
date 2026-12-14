package local

import (
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

// An explicit restricted mount with nobody listed must stay closed to every
// account (listing AND access), never fall back to the legacy "open" reading.
func TestRestrictedMountWithoutRecipientsIsClosed(t *testing.T) {
	b := NewBrowser([]config.ExternalMount{
		{Name: "Closed", Path: t.TempDir(), Restricted: true},
		{Name: "Open", Path: t.TempDir()},
		{Name: "Shared", Path: t.TempDir(), Restricted: true, AllowedUsers: []string{"ana"}},
	})
	for _, u := range []string{"", "ana", "bia"} {
		if b.UserCanAccess(u, "Closed") {
			t.Errorf("%q reached an empty restricted mount", u)
		}
		for _, m := range b.MountsFor(u) {
			if m.Name == "Closed" {
				t.Errorf("%q lists an empty restricted mount", u)
			}
		}
	}
	if !b.UserCanAccess("ana", "Shared") || b.UserCanAccess("bia", "Shared") || b.UserCanAccess("", "Shared") {
		t.Error("restricted audience not enforced")
	}
	if !b.UserCanAccess("bia", "Open") {
		t.Error("legacy open mount must stay open")
	}
	for _, m := range b.MountsFor("ana") {
		if m.Name == "Shared" && !m.Restricted {
			t.Error("restricted flag not exposed")
		}
	}
}
