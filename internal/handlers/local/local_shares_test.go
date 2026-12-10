package local

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/vault"
)

const sharedMount = "/api/local/list?mount=Meus%20downloads"

func TestShareCreateRefusals(t *testing.T) {
	f := newShareFix(t)
	cases := []struct {
		name, user, url string
		body            gin.H
		status          int
		code            string
	}{
		{"plaintext mount", "alice", "/api/local/shares",
			gin.H{"mount": "Plain", "path": "x", "recipientUserId": 2}, http.StatusConflict, codeShareNotEncrypted},
		{"unknown mount", "alice", "/api/local/shares",
			gin.H{"mount": "Nope", "path": "x", "recipientUserId": 2}, http.StatusConflict, codeShareNotEncrypted},
		{"not per-user", "alice", "/api/local/shares",
			gin.H{"mount": "Media", "path": "x", "recipientUserId": 2}, http.StatusConflict, codeShareNotPerUser},
		{"missing item", "alice", "/api/local/shares",
			gin.H{"mount": "Meus downloads", "path": "Movies/none", "recipientUserId": 2}, http.StatusNotFound, codeShareTargetMissing},
		{"traversal", "alice", "/api/local/shares",
			gin.H{"mount": "Meus downloads", "path": "../bob", "recipientUserId": 2}, http.StatusNotFound, codeShareTargetMissing},
		{"legacy item", "alice", "/api/local/shares",
			gin.H{"mount": "Meus downloads", "path": "legacy.txt", "recipientUserId": 2}, http.StatusConflict, codeShareNotEncrypted},
		{"recipient not on mount", "alice", "/api/local/shares",
			gin.H{"mount": "Meus downloads", "path": "Movies", "recipientUserId": 4}, http.StatusForbidden, codeShareRecipientDenied},
		{"recipient disabled", "alice", "/api/local/shares",
			gin.H{"mount": "Meus downloads", "path": "Movies", "recipientUserId": 6}, http.StatusForbidden, codeShareRecipientDenied},
		{"recipient unknown", "alice", "/api/local/shares",
			gin.H{"mount": "Meus downloads", "path": "Movies", "recipientUserId": 99}, http.StatusForbidden, codeShareRecipientDenied},
		{"self", "alice", "/api/local/shares",
			gin.H{"mount": "Meus downloads", "path": "Movies", "recipientUserId": 1}, http.StatusForbidden, codeShareRecipientDenied},
		{"non-owner via ?user=", "bob", "/api/local/shares?user=alice",
			gin.H{"mount": "Meus downloads", "path": "Movies", "recipientUserId": 3}, http.StatusForbidden, codeShareOwnerOnly},
		{"bad body", "alice", "/api/local/shares", gin.H{"mount": "Meus downloads"}, http.StatusBadRequest, "invalid request"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := f.do(tc.user, http.MethodPost, tc.url, tc.body)
			if w.Code != tc.status || errorCode(w) != tc.code {
				t.Fatalf("got %d %q, want %d %q", w.Code, errorCode(w), tc.status, tc.code)
			}
		})
	}
}

func TestShareCreateListAndAudit(t *testing.T) {
	f := newShareFix(t)
	s := f.grant("Movies/Heat", 2, false)
	if s.ItemKind != vault.ItemDir || s.RecipientUsername != "bob" || s.CanWrite || s.Path != "Movies/Heat" || s.Mount != "Meus downloads" {
		t.Fatalf("unexpected share %+v", s)
	}
	file := f.grant("Movies/other.txt", 3, true)
	if file.ItemKind != vault.ItemFile || !file.CanWrite {
		t.Fatalf("file share %+v", file)
	}
	if n := f.store.auditCount(vault.AuditShareGrant); n != 2 {
		t.Fatalf("grant audits = %d", n)
	}
	w := f.do("alice", http.MethodGet, "/api/local/shares?mount=Meus%20downloads&path=Movies/Heat", nil)
	var list []shareJSON
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 1 || list[0].ID != s.ID {
		t.Fatalf("owner list: %d %s", w.Code, w.Body)
	}
	// An admin sees the grants of alice's item through ?user=.
	w = f.do("admin", http.MethodGet, "/api/local/shares?mount=Meus%20downloads&path=Movies/Heat&user=alice", nil)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 1 {
		t.Fatalf("admin list: %d %s", w.Code, w.Body)
	}
	// The recipient may read the folder but not list who else it is shared with.
	w = f.do("bob", http.MethodGet, "/api/local/shares?mount=Meus%20downloads&path=Movies/Heat&user=alice", nil)
	if w.Code != http.StatusForbidden || errorCode(w) != codeShareOwnerOnly {
		t.Fatalf("recipient list: %d %s", w.Code, w.Body)
	}
}

func TestShareGateReadMatrix(t *testing.T) {
	f := newShareFix(t)
	f.grant("Movies/Heat", 2, false)
	cases := []struct {
		name, user, url string
		status          int
	}{
		{"own space without ?user=", "bob", sharedMount, http.StatusOK},
		{"?user= naming oneself", "bob", sharedMount + "&user=bob", http.StatusOK},
		{"shared folder", "bob", sharedMount + "&path=Movies/Heat&user=alice", http.StatusOK},
		{"file inside the shared folder", "bob", "/api/local/file?mount=Meus%20downloads&path=Movies/Heat/heat.txt&user=alice", http.StatusOK},
		{"sibling outside the grant", "bob", "/api/local/file?mount=Meus%20downloads&path=Movies/other.txt&user=alice", http.StatusNotFound},
		{"parent of the grant", "bob", sharedMount + "&path=Movies&user=alice", http.StatusNotFound},
		{"owner root", "bob", sharedMount + "&user=alice", http.StatusNotFound},
		{"no share at all", "carol", sharedMount + "&path=Movies/Heat&user=alice", http.StatusNotFound},
		{"missing path", "bob", sharedMount + "&path=Movies/Heat/none&user=alice", http.StatusNotFound},
		{"plaintext mount", "bob", "/api/local/list?mount=Plain&path=x&user=alice", http.StatusNotFound},
		{"no mount", "bob", "/api/local/list?user=alice", http.StatusNotFound},
		{"admin view-as", "admin", sharedMount + "&user=alice", http.StatusOK},
		{"read targeted by URL param is owner-only", "bob", "/api/local/subtitles/auto/abc/0?mount=Meus%20downloads&path=Movies/Heat&user=alice", http.StatusForbidden},
		{"same route on one's own space", "bob", "/api/local/subtitles/auto/abc/0?mount=Meus%20downloads", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if w := f.do(tc.user, http.MethodGet, tc.url, nil); w.Code != tc.status {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body, tc.status)
			}
		})
	}
	// The shared read really serves alice's file, not a same-named one of bob.
	w := f.do("bob", http.MethodGet, "/api/local/file?mount=Meus%20downloads&path=Movies/Heat/heat.txt&user=alice", nil)
	if w.Body.String() != "heat" {
		t.Fatalf("shared read served %q", w.Body)
	}
}

func TestShareGateWriteMatrix(t *testing.T) {
	f := newShareFix(t)
	f.grant("Movies/Heat", 2, false) // bob: read-only
	f.grant("Movies/Heat", 3, true)  // carol: write
	text := func(p string) gin.H { return gin.H{"mount": "Meus downloads", "path": p, "content": "x"} }
	cases := []struct {
		name, user, method, url string
		body                    gin.H
		status                  int
		code                    string
	}{
		{"read-only share cannot edit", "bob", http.MethodPut, "/api/local/text?user=alice", text("Movies/Heat/heat.txt"), http.StatusForbidden, codeShareReadOnly},
		{"write share edits inside", "carol", http.MethodPut, "/api/local/text?user=alice", text("Movies/Heat/heat.txt"), http.StatusOK, ""},
		{"write share creates inside", "carol", http.MethodPut, "/api/local/text?user=alice", text("Movies/Heat/new.txt"), http.StatusOK, ""},
		{"write share cannot write outside", "carol", http.MethodPut, "/api/local/text?user=alice", text("Movies/other.txt"), http.StatusNotFound, ""},
		{"mkdir inside", "carol", http.MethodPost, "/api/local/mkdir?user=alice", gin.H{"mount": "Meus downloads", "parentPath": "Movies/Heat", "name": "Extras"}, http.StatusCreated, ""},
		{"mkdir beside the grant", "carol", http.MethodPost, "/api/local/mkdir?user=alice", gin.H{"mount": "Meus downloads", "parentPath": "Movies", "name": "Sneaky"}, http.StatusNotFound, ""},
		{"rename inside", "carol", http.MethodPost, "/api/local/rename?user=alice", gin.H{"mount": "Meus downloads", "path": "Movies/Heat/heat.txt", "newName": "heat2.txt"}, http.StatusOK, ""},
		{"rename the shared root", "carol", http.MethodPost, "/api/local/rename?user=alice", gin.H{"mount": "Meus downloads", "path": "Movies/Heat", "newName": "Cold"}, http.StatusNotFound, ""},
		{"delete is owner-only", "carol", http.MethodDelete, "/api/local/file?mount=Meus%20downloads&path=Movies/Heat/heat2.txt&user=alice", nil, http.StatusForbidden, codeShareOwnerOnly},
		{"lock is owner-only", "carol", http.MethodPost, "/api/local/lock?user=alice", gin.H{"mount": "Meus downloads", "path": "Movies/Heat"}, http.StatusForbidden, codeShareOwnerOnly},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := f.do(tc.user, tc.method, tc.url, tc.body)
			if w.Code != tc.status || (tc.code != "" && errorCode(w) != tc.code) {
				t.Fatalf("got %d %s, want %d %q", w.Code, w.Body, tc.status, tc.code)
			}
		})
	}
	if _, ok := f.fs.files["alice/Movies/Heat/new.txt"]; !ok {
		t.Fatal("shared write did not land in the owner's subtree")
	}
	if _, ok := f.fs.files["carol/Movies/Heat/new.txt"]; ok {
		t.Fatal("shared write landed in the recipient's own subtree")
	}
}

func TestRevokeIsEffectiveOnTheNextRequest(t *testing.T) {
	f := newShareFix(t)
	s := f.grant("Movies/Heat", 2, true)
	url := sharedMount + "&path=Movies/Heat&user=alice"
	if w := f.do("bob", http.MethodGet, url, nil); w.Code != http.StatusOK {
		t.Fatalf("before revoke: %d", w.Code)
	}
	// Only the owner (or an admin) may revoke.
	if w := f.do("bob", http.MethodDelete, "/api/local/shares/"+s.ID, nil); w.Code != http.StatusForbidden {
		t.Fatalf("recipient revoke: %d", w.Code)
	}
	if w := f.do("alice", http.MethodDelete, "/api/local/shares/"+s.ID, nil); w.Code != http.StatusNoContent {
		t.Fatalf("owner revoke: %d %s", w.Code, w.Body)
	}
	if w := f.do("bob", http.MethodGet, url, nil); w.Code != http.StatusNotFound {
		t.Fatalf("after revoke: %d", w.Code)
	}
	if n := f.store.auditCount(vault.AuditShareRevoke); n != 1 {
		t.Fatalf("revoke audits = %d", n)
	}
	if w := f.do("alice", http.MethodDelete, "/api/local/shares/missing", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown share: %d", w.Code)
	}
	if w := f.do("", http.MethodDelete, "/api/local/shares/"+s.ID, nil); w.Code != http.StatusNotFound {
		t.Fatalf("anonymous revoke: %d", w.Code)
	}
	s2 := f.grant("Movies/Heat", 3, true)
	if w := f.do("admin", http.MethodDelete, "/api/local/shares/"+s2.ID+"?user=alice", nil); w.Code != http.StatusNoContent {
		t.Fatalf("admin revoke: %d %s", w.Code, w.Body)
	}
}

func TestSharedWithMeReportsStaleEntries(t *testing.T) {
	f := newShareFix(t)
	f.grant("Movies/Heat", 2, false)
	f.grant("Movies/other.txt", 2, true)
	// The file is renamed by its owner: the grant follows the identity in
	// real life, but the recorded path no longer resolves to it.
	f.fs.files["alice/Movies/renamed.txt"] = f.fs.files["alice/Movies/other.txt"]
	delete(f.fs.files, "alice/Movies/other.txt")

	w := f.do("bob", http.MethodGet, "/api/local/shares/shared-with-me", nil)
	var got []shareJSON
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got) != 2 {
		t.Fatalf("shared-with-me: %d %s", w.Code, w.Body)
	}
	stale := map[string]bool{}
	for _, s := range got {
		stale[s.Path] = s.Stale
		if s.OwnerUsername != "alice" {
			t.Fatalf("owner = %q", s.OwnerUsername)
		}
	}
	if stale["Movies/Heat"] || !stale["Movies/other.txt"] {
		t.Fatalf("stale flags = %v", stale)
	}
	if w := f.do("carol", http.MethodGet, "/api/local/shares/shared-with-me", nil); w.Body.String() != "[]" {
		t.Fatalf("carol sees %s", w.Body)
	}
	if w := f.do("", http.MethodGet, "/api/local/shares/shared-with-me", nil); w.Body.String() != "[]" {
		t.Fatalf("anonymous sees %s", w.Body)
	}
}

func TestShareRecipients(t *testing.T) {
	f := newShareFix(t)
	w := f.do("alice", http.MethodGet, "/api/local/shares/recipients?mount=Meus%20downloads", nil)
	var got []recipientJSON
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("recipients: %d %s", w.Code, w.Body)
	}
	names := map[string]bool{}
	for _, r := range got {
		names[r.Username] = true
	}
	if !names["bob"] || !names["carol"] || !names["admin"] || names["alice"] || names["dave"] || names["eve"] {
		t.Fatalf("recipients = %v", names)
	}
	if w := f.do("alice", http.MethodGet, "/api/local/shares/recipients?mount=Plain", nil); w.Code != http.StatusConflict {
		t.Fatalf("plain mount: %d", w.Code)
	}
	f.users.failAll = true
	if w := f.do("alice", http.MethodGet, "/api/local/shares/recipients?mount=Meus%20downloads", nil); w.Code != http.StatusInternalServerError {
		t.Fatalf("directory failure: %d", w.Code)
	}
}

func TestAdminAccessIsAuditedOncePerWindow(t *testing.T) {
	f := newShareFix(t)
	now := time.Unix(1000, 0)
	f.shares.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		f.do("admin", http.MethodGet, sharedMount+"&user=alice", nil)
	}
	if n := f.store.auditCount(vault.AuditAdminRead); n != 1 {
		t.Fatalf("admin reads audited %d times, want 1", n)
	}
	f.do("admin", http.MethodPut, "/api/local/text?mount=Meus%20downloads&user=alice",
		gin.H{"mount": "Meus downloads", "path": "Movies/x.txt", "content": "x"})
	if n := f.store.auditCount(vault.AuditAdminWrite); n != 1 {
		t.Fatalf("admin writes audited %d times, want 1", n)
	}
	now = now.Add(adminAuditWindow)
	f.do("admin", http.MethodGet, sharedMount+"&user=alice", nil)
	if n := f.store.auditCount(vault.AuditAdminRead); n != 2 {
		t.Fatalf("after the window: %d, want 2", n)
	}
	// Plaintext mounts are not audited (nothing encrypted is read).
	f.do("admin", http.MethodGet, "/api/local/list?mount=Plain&user=alice", nil)
	if n := f.store.auditCount(vault.AuditAdminRead); n != 2 {
		t.Fatalf("plaintext mount audited: %d", n)
	}
}

func TestShareStoreFailuresFailClosed(t *testing.T) {
	f := newShareFix(t)
	s := f.grant("Movies/Heat", 2, true)
	f.store.failAll = true
	checks := []struct {
		name, user, method, url string
		body                    gin.H
		status                  int
	}{
		{"gate read", "bob", http.MethodGet, sharedMount + "&path=Movies/Heat&user=alice", nil, http.StatusNotFound},
		{"grant", "alice", http.MethodPost, "/api/local/shares", gin.H{"mount": "Meus downloads", "path": "Movies", "recipientUserId": 3}, http.StatusInternalServerError},
		{"list", "alice", http.MethodGet, "/api/local/shares?mount=Meus%20downloads&path=Movies/Heat", nil, http.StatusInternalServerError},
		{"shared-with-me", "bob", http.MethodGet, "/api/local/shares/shared-with-me", nil, http.StatusInternalServerError},
		{"revoke", "alice", http.MethodDelete, "/api/local/shares/" + s.ID, nil, http.StatusInternalServerError},
	}
	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			w := f.do(tc.user, tc.method, tc.url, tc.body)
			if w.Code != tc.status {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body, tc.status)
			}
			// Store errors are never echoed (they may carry key-store detail).
			if strings.Contains(w.Body.String(), "injected") {
				t.Fatalf("store error leaked: %s", w.Body)
			}
		})
	}
}

func TestShareCreateDefaultsToReadOnly(t *testing.T) {
	f := newShareFix(t)
	w := f.do("alice", http.MethodPost, "/api/local/shares", gin.H{"mount": "Meus downloads", "path": "Movies/Heat", "recipientUserId": 2})
	if w.Code != http.StatusCreated || strings.Contains(w.Body.String(), `"canWrite":true`) {
		t.Fatalf("omitted canWrite: %d %s", w.Code, w.Body)
	}
}

func TestRespondShareFailureRekeying(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	respondShareFailure(c, fmt.Errorf("x: %w", lb.ErrMountRekeying))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "re-keyed") {
		t.Fatalf("rekeying: %d %s", w.Code, w.Body)
	}
}

func TestSharesWithoutKeyStore(t *testing.T) {
	f := newShareFix(t)
	f.shares.Store = nil
	if w := f.do("alice", http.MethodPost, "/api/local/shares",
		gin.H{"mount": "Meus downloads", "path": "Movies", "recipientUserId": 2}); w.Code != http.StatusConflict {
		t.Fatalf("grant without key store: %d", w.Code)
	}
	if w := f.do("bob", http.MethodGet, sharedMount+"&user=alice", nil); w.Code != http.StatusNotFound {
		t.Fatalf("gate without key store: %d", w.Code)
	}
	if w := f.do("bob", http.MethodGet, "/api/local/shares/shared-with-me", nil); w.Body.String() != "[]" {
		t.Fatalf("shared-with-me without key store: %s", w.Body)
	}
	// Anonymous requests (auth disabled) pass the gate untouched.
	if w := f.do("", http.MethodGet, "/api/local/list?mount=Media&user=alice", nil); w.Code == http.StatusNotFound {
		t.Fatalf("anonymous request was gated: %d", w.Code)
	}
}
