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
	mount, other := t.TempDir(), t.TempDir()
	const base = "/api/publication/drive/destinations"
	if code, body := call(t, r, http.MethodPost, base, `{"accountId":"acct","logicalId":"lib","folderId":"f","enabled":true,"seedPath":"`+mount+`"}`); code != http.StatusCreated {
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
	if d := list(); d.SeedPath != mount {
		t.Fatalf("seed path = %q", d.SeedPath)
	}
	item := base + "/acct/lib"
	if code, body := call(t, r, http.MethodPatch, item, `{"seedPath":""}`); code != http.StatusNoContent {
		t.Fatalf("clear seed path: %d %s", code, body)
	}
	if d := list(); d.SeedPath != "" || !d.Enabled {
		t.Fatalf("after clear: %+v", d)
	}
	if code, body := call(t, r, http.MethodPatch, item, `{"enabled":false,"seedPath":"`+other+`"}`); code != http.StatusNoContent {
		t.Fatalf("both: %d %s", code, body)
	}
	if d := list(); d.SeedPath != other || d.Enabled {
		t.Fatalf("after both: %+v", d)
	}
	if code, body := call(t, r, http.MethodPatch, item, `{"seedPath":"/mnt/not-mounted-here"}`); code != http.StatusNoContent {
		t.Fatalf("a path missing on the serving node: %d %s, want 204", code, body)
	}
	for _, bad := range []string{"x/../y", "/", "//"} {
		if code, _ := call(t, r, http.MethodPatch, item, `{"seedPath":"`+bad+`"}`); code != http.StatusBadRequest {
			t.Fatalf("bad seed path %q: %d, want 400", bad, code)
		}
	}
	if code, _ := call(t, r, http.MethodPatch, base+"/acct/missing", `{"seedPath":"`+other+`"}`); code != http.StatusNotFound {
		t.Fatalf("missing: %d, want 404", code)
	}
}
