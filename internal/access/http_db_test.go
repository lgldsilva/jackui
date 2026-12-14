package access

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAccountPermissionAPI(t *testing.T) {
	f := newFolders(t)
	self := f.request(f.user, "GET", "/auth/me/permissions", "", 200)
	if self != f.request(f.admin, "GET", fmt.Sprintf("/auth/users/%d/permissions", f.user), "", 200) {
		t.Fatal("views differ")
	}
	endpoint := fmt.Sprintf("/auth/users/%d/permissions", f.user)
	f.request(f.admin, "GET", "/auth/users/bad/permissions", "", 400)
	f.request(f.admin, "PUT", "/auth/users/0/permissions", "{}", 400)
	f.request(f.admin, "PUT", endpoint, "{}", 400)
	f.request(f.admin, "PUT", endpoint, `{"version":0,"overrides":{"unknown":true}}`, 400)
	f.request(f.admin, "PUT", endpoint, `{"version":0,"overrides":{"search":false}}`, 200)
	f.request(f.admin, "PUT", endpoint, `{"version":0,"overrides":{}}`, 409)
	f.request(f.admin, "GET", "/auth/users/99999/permissions", "", 404)
	const activate = "/admin/permissions/activate"
	f.request(f.admin, "POST", activate, "{}", 400)
	f.request(f.admin, "POST", activate, `{"digest":"stale"}`, 409)
	p := Preview{}
	if err := json.Unmarshal([]byte(f.request(f.admin, "GET", "/admin/permissions/preview", "", 200)), &p); err != nil {
		t.Fatal(err)
	}
	f.request(f.admin, "POST", activate, fmt.Sprintf(`{"digest":%q}`, p.Digest), 200)
	f.request(f.user, "GET", endpoint, "", 403)
	f.request(f.admin, "GET", "/admin/audit?limit=1", "", 200)
	f.request(f.admin, "POST", "/admin/permissions/deactivate", "", 200)
}

func TestEdgeForwardsResources(t *testing.T) {
	s := New(nil, nil)
	r := gin.New()
	g := r.Group("/api")
	s.RegisterEdge(g, g, func(c *gin.Context) { c.Status(202) })
	for _, p := range []string{"/api/shares", "/api/shares/1/media", "/api/shares/1/files", "/api/admin/permissions/resources"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		if w.Code != 202 {
			t.Errorf("%s got %d", p, w.Code)
		}
	}
}
