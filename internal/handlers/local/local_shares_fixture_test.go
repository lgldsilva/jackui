package local

import (
	"bytes"
	"context"
	"crypto/md5" // #nosec G501 -- test identities only, not security relevant
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/vault"
)

// Identity gives the fake crypto deterministic identities: md5 of the
// mount-relative path. Paths in legacy are plaintext (no identity).
func (e *encFS) Identity(abs string) (lb.ItemIdentity, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	rel := e.rel(abs)
	if rel == "." {
		rel = ""
	}
	if e.legacy[rel] {
		return lb.ItemIdentity{}, lb.ErrNoIdentity
	}
	_, isFile := e.files[rel]
	if !isFile && !e.isDirLocked(rel) {
		return lb.ItemIdentity{}, &fs.PathError{Op: "identity", Path: rel, Err: fs.ErrNotExist}
	}
	out := lb.ItemIdentity{IsDir: !isFile, ID: fakeID(rel)}
	for p := rel; p != ""; {
		p = path.Dir(p)
		if p == "." {
			p = ""
		}
		out.Ancestors = append(out.Ancestors, fakeID(p))
	}
	return out, nil
}

func fakeID(rel string) [16]byte { return md5.Sum([]byte("id:" + rel)) } // #nosec G401

// memShares is an in-memory ShareStore.
type memShares struct {
	mu      sync.Mutex
	scopes  map[string]vault.Scope
	shares  map[string]vault.ShareRecord
	audits  []vault.AuditEvent
	users   map[int64]string
	failAll bool
	seq     int
}

func newMemShares(users map[int64]string) *memShares {
	return &memShares{
		scopes: map[string]vault.Scope{"Meus downloads": {ID: "scope-1", MountName: "Meus downloads"}},
		shares: map[string]vault.ShareRecord{}, users: users,
	}
}

var errInjected = errors.New("injected store failure")

func (m *memShares) ScopeOf(_ context.Context, mount string) (vault.Scope, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAll {
		return vault.Scope{}, errInjected
	}
	sc, ok := m.scopes[mount]
	if !ok {
		return vault.Scope{}, vault.ErrScopeMissing
	}
	return sc, nil
}

func (m *memShares) GrantShare(_ context.Context, in vault.NewShare) (vault.ShareRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAll {
		return vault.ShareRecord{}, errInjected
	}
	m.seq++
	rec := vault.ShareRecord{
		ID: "s" + strconv.Itoa(m.seq), ScopeID: in.Scope.ID, MountName: in.Scope.MountName,
		OwnerUserID: in.OwnerUserID, OwnerUsername: m.users[in.OwnerUserID], ItemKind: in.ItemKind,
		ItemID: in.ItemID, MountPath: in.MountPath, RecipientUserID: in.RecipientUserID,
		RecipientUsername: m.users[in.RecipientUserID], CanWrite: in.CanWrite, CreatedAt: time.Unix(0, 0).UTC(),
	}
	m.shares[rec.ID] = rec
	return rec, nil
}

func (m *memShares) RevokeShare(_ context.Context, id string) (vault.ShareRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAll {
		return vault.ShareRecord{}, errInjected
	}
	rec, ok := m.shares[id]
	if !ok {
		return vault.ShareRecord{}, vault.ErrShareNotFound
	}
	rec.Revoked = true
	m.shares[id] = rec
	return rec, nil
}

func (m *memShares) Share(_ context.Context, id string) (vault.ShareRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAll {
		return vault.ShareRecord{}, errInjected
	}
	rec, ok := m.shares[id]
	if !ok {
		return vault.ShareRecord{}, vault.ErrShareNotFound
	}
	return rec, nil
}

func (m *memShares) filter(keep func(vault.ShareRecord) bool) ([]vault.ShareRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAll {
		return nil, errInjected
	}
	var out []vault.ShareRecord
	for _, r := range m.shares {
		if !r.Revoked && keep(r) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memShares) SharesOnItem(_ context.Context, scopeID string, item [16]byte) ([]vault.ShareRecord, error) {
	return m.filter(func(r vault.ShareRecord) bool { return r.ScopeID == scopeID && r.ItemID == item })
}

func (m *memShares) SharesForRecipient(_ context.Context, recipient int64) ([]vault.ShareRecord, error) {
	return m.filter(func(r vault.ShareRecord) bool { return r.RecipientUserID == recipient })
}

func (m *memShares) ActiveShares(_ context.Context, scopeID string, recipient int64) ([]vault.ShareRecord, error) {
	return m.filter(func(r vault.ShareRecord) bool { return r.ScopeID == scopeID && r.RecipientUserID == recipient })
}

func (m *memShares) Audit(_ context.Context, ev vault.AuditEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.audits = append(m.audits, ev)
	if m.failAll {
		return errInjected
	}
	return nil
}

func (m *memShares) auditCount(action string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, a := range m.audits {
		if a.Action == action {
			n++
		}
	}
	return n
}

// memUsers is an in-memory UserDirectory.
type memUsers struct {
	users   []auth.User
	failAll bool
}

func (u *memUsers) GetUserByID(_ context.Context, id int) (*auth.User, error) {
	for i := range u.users {
		if u.users[i].ID == id {
			return &u.users[i], nil
		}
	}
	return nil, errors.New("no such user")
}

func (u *memUsers) GetUserByUsername(_ context.Context, name string) (*auth.User, error) {
	for i := range u.users {
		if u.users[i].Username == name {
			return &u.users[i], nil
		}
	}
	return nil, errors.New("no such user")
}

func (u *memUsers) ListUsers(context.Context) ([]auth.User, error) {
	if u.failAll {
		return nil, errInjected
	}
	return u.users, nil
}

// shareFix is the share test world: one encrypted per-user mount
// "Meus downloads" (alice, bob, carol allowed; dave is not), an encrypted
// shared mount "Media", and a plaintext mount "Plain".
type shareFix struct {
	t      *testing.T
	r      *gin.Engine
	fs     *encFS
	store  *memShares
	users  *memUsers
	shares *Shares
}

func newShareFix(t *testing.T) *shareFix {
	t.Helper()
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	b := lb.NewBrowser([]config.ExternalMount{
		{Name: "Meus downloads", Path: root, Encrypt: true, UserSubpath: true, AllowedUsers: []string{"alice", "bob", "carol", "admin"}},
		{Name: "Media", Path: t.TempDir(), Encrypt: true},
		{Name: "Plain", Path: t.TempDir(), UserSubpath: true},
	})
	efs := newEncFS(root, map[string][]byte{
		"alice/Movies/Heat/heat.txt": []byte("heat"),
		"alice/Movies/other.txt":     []byte("other"),
		"alice/legacy.txt":           []byte("legacy"),
		"bob/own.txt":                []byte("bob's"),
	})
	efs.tree = true
	efs.legacy = map[string]bool{"alice/legacy.txt": true}
	b.SetCrypto(efs)
	users := &memUsers{users: []auth.User{
		{ID: 1, Username: "alice", Status: auth.StatusActive},
		{ID: 2, Username: "bob", Status: auth.StatusActive},
		{ID: 3, Username: "carol", Status: auth.StatusActive},
		{ID: 4, Username: "dave", Status: auth.StatusActive},
		{ID: 5, Username: "admin", Status: auth.StatusActive, Role: auth.RoleAdmin},
		{ID: 6, Username: "eve", Status: auth.StatusDisabled},
	}}
	store := newMemShares(map[int64]string{1: "alice", 2: "bob", 3: "carol", 4: "dave", 5: "admin"})
	f := &shareFix{t: t, fs: efs, store: store, users: users}
	f.shares = NewShares(b, store, users)
	f.r = shareRouter(b, f.shares)
	return f
}

// shareRouter mounts the routes the way cmd/server does.
func shareRouter(b *lb.Browser, s *Shares) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if h := c.GetHeader("X-Test-User"); h != "" {
			parts := strings.Split(h, ":")
			id, _ := strconv.Atoi(parts[1])
			role := auth.RoleUser
			if len(parts) > 2 && parts[2] == "admin" {
				role = auth.RoleAdmin
			}
			c.Set("auth.claims", &auth.Claims{UserID: id, Username: parts[0], Role: role})
		}
		c.Next()
	})
	local := r.Group("/api/local", s.Gate())
	local.POST("/shares", s.Create())
	local.GET("/shares", s.List())
	local.GET("/shares/shared-with-me", s.SharedWithMe())
	local.GET("/shares/recipients", s.Recipients())
	local.DELETE("/shares/:id", s.Delete())
	local.GET("/list", LocalList(b, nil))
	local.GET("/file", LocalFile(b, nil, nil))
	local.PUT("/text", LocalWriteText(b, nil))
	local.POST("/mkdir", LocalMkdir(b, nil))
	local.POST("/rename", LocalRename(b, nil, nil))
	local.DELETE("/file", LocalDelete(b, nil, nil))
	local.POST("/lock", LocalSetFolderLock(b, nil))
	// A read that names its target outside ?mount=&path= (the subtitle status
	// route decodes it from :hash): never reachable through a share.
	local.GET("/subtitles/auto/:hash/:file", func(c *gin.Context) { c.String(http.StatusOK, scopeUser(c)) })
	return r
}

var userIDs = map[string]int{"alice": 1, "bob": 2, "carol": 3, "dave": 4, "admin": 5}

// do runs one request as user ("" = anonymous).
func (f *shareFix) do(user, method, url string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			f.t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, url, &buf)
	req.Header.Set("Content-Type", "application/json")
	if user != "" {
		hdr := fmt.Sprintf("%s:%d", user, userIDs[user])
		if user == "admin" {
			hdr += ":admin"
		}
		req.Header.Set("X-Test-User", hdr)
	}
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	return w
}

// grant shares alice's rel with recipient through the API.
func (f *shareFix) grant(rel string, recipient int, canWrite bool) shareJSON {
	f.t.Helper()
	w := f.do("alice", http.MethodPost, "/api/local/shares",
		gin.H{"mount": "Meus downloads", "path": rel, "recipientUserId": recipient, "canWrite": canWrite})
	if w.Code != http.StatusCreated {
		f.t.Fatalf("grant %s: %d %s", rel, w.Code, w.Body)
	}
	var out shareJSON
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func errorCode(w *httptest.ResponseRecorder) string {
	var body struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return body.Error
}
