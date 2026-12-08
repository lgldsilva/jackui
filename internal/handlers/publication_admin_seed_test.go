package handlers

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationdrive"
)

// The admin sets a destination's seed path at creation or with PATCH, and
// may change enabled and seedPath together or alone.
func TestPublicationAdminDestinationSeedPath(t *testing.T) {
	r, _ := publicationAdminRouter(t)
	const base = "/api/publication/drive/destinations"
	if code, body := call(t, r, http.MethodPost, base, `{"accountId":"acct","logicalId":"lib","folderId":"f","enabled":true,"seedPath":"/mnt/gdrive/jackui"}`); code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, _ := call(t, r, http.MethodPost, base, `{"accountId":"acct","logicalId":"bad","folderId":"f","seedPath":"relative"}`); code != http.StatusBadRequest {
		t.Fatalf("relative seed path: %d, want 400", code)
	}
	list := func() publicationdrive.Destination {
		t.Helper()
		_, body := call(t, r, http.MethodGet, base, "")
		var out []publicationdrive.Destination
		if err := json.Unmarshal([]byte(body), &out); err != nil || len(out) != 1 {
			t.Fatalf("list: %s err=%v", body, err)
		}
		return out[0]
	}
	if d := list(); d.SeedPath != "/mnt/gdrive/jackui" {
		t.Fatalf("seed path = %q", d.SeedPath)
	}
	item := base + "/acct/lib"
	if code, body := call(t, r, http.MethodPatch, item, `{"seedPath":""}`); code != http.StatusNoContent {
		t.Fatalf("clear seed path: %d %s", code, body)
	}
	if d := list(); d.SeedPath != "" || !d.Enabled {
		t.Fatalf("after clear: %+v", d)
	}
	if code, body := call(t, r, http.MethodPatch, item, `{"enabled":false,"seedPath":"/mnt/x"}`); code != http.StatusNoContent {
		t.Fatalf("both: %d %s", code, body)
	}
	if d := list(); d.SeedPath != "/mnt/x" || d.Enabled {
		t.Fatalf("after both: %+v", d)
	}
	if code, _ := call(t, r, http.MethodPatch, item, `{"seedPath":"x/../y"}`); code != http.StatusBadRequest {
		t.Fatalf("bad seed path: %d, want 400", code)
	}
	if code, _ := call(t, r, http.MethodPatch, base+"/acct/missing", `{"seedPath":"/a"}`); code != http.StatusNotFound {
		t.Fatalf("missing: %d, want 404", code)
	}
}
