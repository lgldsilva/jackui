package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
)

func publicationAdminRouter(t *testing.T) (*gin.Engine, func(string) int64) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := dbtest.NewIsolatedDB(t)
	reg, err := publicationdrive.NewRegistry(db)
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	RegisterPublicationAdmin(r.Group("/api"), reg)
	user := func(name string) int64 {
		var id int64
		if err := db.QueryRowContext(context.Background(), `INSERT INTO users (username, password_hash, role, status) VALUES ($1,'x','user','active') RETURNING id`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	return r, user
}

func call(t *testing.T, r http.Handler, method, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func TestPublicationAdminDestinationsLifecycle(t *testing.T) {
	r, _ := publicationAdminRouter(t)
	const base = "/api/publication/drive/destinations"
	if code, body := call(t, r, http.MethodGet, base, ""); code != http.StatusOK || strings.TrimSpace(body) != "[]" {
		t.Fatalf("empty list: %d %s", code, body)
	}
	create := `{"accountId":"acct@example.com","logicalId":"library","folderId":"folder-1","enabled":true}`
	if code, body := call(t, r, http.MethodPost, base, create); code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, _ := call(t, r, http.MethodPost, base, create); code != http.StatusConflict {
		t.Fatalf("duplicate: %d, want 409", code)
	}
	for name, body := range map[string]string{
		"root folder": `{"accountId":"a","logicalId":"l","folderId":"root"}`,
		"padded":      `{"accountId":" a","logicalId":"l","folderId":"f"}`,
		"not json":    `{`,
	} {
		if code, _ := call(t, r, http.MethodPost, base, body); code != http.StatusBadRequest {
			t.Fatalf("%s: %d, want 400", name, code)
		}
	}
	item := base + "/" + url.PathEscape("acct@example.com") + "/library"
	if code, body := call(t, r, http.MethodPatch, item, `{"enabled":false}`); code != http.StatusNoContent {
		t.Fatalf("disable: %d %s", code, body)
	}
	if code, _ := call(t, r, http.MethodPatch, item, `{}`); code != http.StatusBadRequest {
		t.Fatalf("patch without enabled: %d, want 400", code)
	}
	if code, _ := call(t, r, http.MethodPatch, base+"/acct/missing", `{"enabled":true}`); code != http.StatusNotFound {
		t.Fatalf("patch missing: %d, want 404", code)
	}
	code, body := call(t, r, http.MethodGet, base, "")
	var list []publicationdrive.Destination
	if err := json.Unmarshal([]byte(body), &list); err != nil || code != http.StatusOK || len(list) != 1 || list[0].Enabled || list[0].FolderID != "folder-1" {
		t.Fatalf("list: %d %s err=%v", code, body, err)
	}
	if code, _ := call(t, r, http.MethodDelete, item, ""); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
	if code, _ := call(t, r, http.MethodDelete, item, ""); code != http.StatusNotFound {
		t.Fatalf("delete twice: %d, want 404", code)
	}
}

func TestPublicationAdminGrantsLifecycle(t *testing.T) {
	r, user := publicationAdminRouter(t)
	if code, body := call(t, r, http.MethodPost, "/api/publication/drive/destinations", `{"accountId":"acct","logicalId":"library","folderId":"f","enabled":true}`); code != http.StatusCreated {
		t.Fatalf("create destination: %d %s", code, body)
	}
	alice := user("alice")
	const base = "/api/publication/drive/grants"
	grant := `{"userId":` + itoa64(alice) + `,"accountId":"acct","logicalId":"library"}`
	if code, body := call(t, r, http.MethodPost, base, grant); code != http.StatusCreated {
		t.Fatalf("grant: %d %s", code, body)
	}
	if code, _ := call(t, r, http.MethodPost, base, grant); code != http.StatusConflict {
		t.Fatalf("duplicate grant: %d, want 409", code)
	}
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"unknown destination": {`{"userId":` + itoa64(alice) + `,"accountId":"acct","logicalId":"nope"}`, http.StatusNotFound},
		"unknown user":        {`{"userId":999999,"accountId":"acct","logicalId":"library"}`, http.StatusNotFound},
		"anonymous user 0":    {`{"userId":0,"accountId":"acct","logicalId":"library"}`, http.StatusBadRequest},
		"not json":            {`[`, http.StatusBadRequest},
	} {
		if code, _ := call(t, r, http.MethodPost, base, tc.body); code != tc.want {
			t.Fatalf("%s: %d, want %d", name, code, tc.want)
		}
	}
	code, body := call(t, r, http.MethodGet, base, "")
	var list []publicationdrive.Grant
	if err := json.Unmarshal([]byte(body), &list); err != nil || code != http.StatusOK || len(list) != 1 || list[0].Username != "alice" {
		t.Fatalf("list: %d %s err=%v", code, body, err)
	}
	item := base + "/" + itoa64(alice) + "/acct/library"
	if code, _ := call(t, r, http.MethodDelete, item, ""); code != http.StatusNoContent {
		t.Fatalf("revoke: %d", code)
	}
	if code, _ := call(t, r, http.MethodDelete, item, ""); code != http.StatusNotFound {
		t.Fatalf("revoke twice: %d, want 404", code)
	}
	if code, _ := call(t, r, http.MethodDelete, base+"/x/acct/library", ""); code != http.StatusBadRequest {
		t.Fatalf("bad user id: %d, want 400", code)
	}
}

func itoa64(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestPatchDestinationSingleWrite(t *testing.T) {
	db := dbtest.NewFailRowsDB(t, nil, nil)
	reg, err := publicationdrive.NewRegistry(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	RegisterPublicationAdmin(r.Group("/api"), reg)
	code, body := call(t, r, http.MethodPatch, "/api/publication/drive/destinations/a/l", `{"enabled":false,"seedPath":"/mnt/new","perUser":true}`)
	if code != http.StatusNoContent || db.Execs() != 1 {
		t.Fatalf("%d %s, writes = %d, want one atomic update", code, body, db.Execs())
	}
}

func TestConflictingPatchKeepsDestination(t *testing.T) {
	r, _ := publicationAdminRouter(t)
	const base = "/api/publication/drive/destinations"
	for _, body := range []string{
		`{"accountId":"a","logicalId":"first","folderId":"f","enabled":true,"seedPath":"/old"}`,
		`{"accountId":"a","logicalId":"second","folderId":"f","enabled":true}`,
	} {
		if code, resp := call(t, r, http.MethodPost, base, body); code != http.StatusCreated {
			t.Fatal(code, resp)
		}
	}
	if code, resp := call(t, r, http.MethodPatch, base+"/a/first", `{"enabled":false,"seedPath":"/new","perUser":true}`); code != http.StatusConflict {
		t.Fatal(code, resp)
	}
	code, resp := call(t, r, http.MethodGet, base, "")
	var list []publicationdrive.Destination
	if code != http.StatusOK || json.Unmarshal([]byte(resp), &list) != nil || len(list) != 2 {
		t.Fatal(code, resp)
	}
	for _, d := range list {
		if d.LogicalID == "first" && (!d.Enabled || d.PerUser || d.SeedPath != "/old") {
			t.Errorf("partial change: %+v", d)
		}
	}
}
