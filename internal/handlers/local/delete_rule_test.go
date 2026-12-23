package local

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloadpurge"
	"github.com/lgldsilva/jackui/internal/downloads"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const (
	alice = 1 // testuser1
	boss  = 2 // testuser2, administrator
)

type ruleFixture struct {
	base string
	b    *lb.Browser
	svc  *access.Service
	s    *streamer.Streamer
	r    *gin.Engine
	rule *DeleteRule // of the last request to /rule
	as   *auth.Claims
}

// newRuleFixture serves DELETE /api/local/file as the server does, and a downloads
// route where the rule is taken from.
func newRuleFixture(t *testing.T, policy bool) *ruleFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := &ruleFixture{base: t.TempDir()}
	dir := func(p string) string { return filepath.Join(f.base, p) }
	f.b = lb.NewBrowser([]config.ExternalMount{
		{Name: "Meus downloads", Path: dir("mine"), UserSubpath: true},
		{Name: "NAS", Path: dir("nas")},
		{Name: "Vault", Path: dir("nas/vault"), AllowedUsers: []string{"nobody"}},
		{Name: "Alias", Path: dir("alias")},
		{Name: "Deep", Path: dir("real/deep"), AllowedUsers: []string{"nobody"}},
	})
	for _, p := range []string{"mine/testuser1/a.mkv", "mine/testuser2/b.mkv", "nas/c.mkv", "nas/vault/d.mkv", "nas/hidden/e.mkv", "nas/denied/f.mkv", "real/g.mkv", "real/deep/h.mkv", "other.mkv"} {
		if err := os.MkdirAll(filepath.Dir(dir(p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir(p), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(dir("real"), dir("alias")); err != nil {
		t.Fatal(err)
	}
	pool := seededPool(t, alice, boss)
	for _, q := range []string{
		`UPDATE users SET role='admin' WHERE id=2`,
		`INSERT INTO resource_permissions(user_id,mount,mount_key,path,actions,deny) VALUES (2,'NAS',repeat('0',64),'denied','{delete}',true)`,
	} {
		if _, err := pool.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	f.svc, f.s = access.New(pool, f.b), streamer.NewForTesting()
	if policy {
		if _, err := pool.Exec(`INSERT INTO access_policy(id, active) VALUES (1, true) ON CONFLICT (id) DO UPDATE SET active=true`); err != nil {
			t.Fatal(err)
		}
	}
	fav, err := streamer.NewFavorites(pool)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fav.Close() })
	f.s.SetFavorites(fav)
	if err := fav.SetLocalPathHidden(context.Background(), boss, "NAS", "hidden", true); err != nil {
		t.Fatal(err)
	}
	dls, err := downloads.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	f.r = gin.New()
	f.r.Use(func(c *gin.Context) { c.Set("auth.claims", f.as) }, middleware.RevealHidden(), f.svc.Enforce())
	f.r.DELETE("/api/local/file", LocalHiddenGate(f.s), LocalDelete(f.b, dls, f.s))
	f.r.POST("/api/downloads/batch/delete", func(c *gin.Context) { f.rule = NewDeleteRule(c, f.b, f.s, f.svc); f.rule.Refresh(c) })
	return f
}

func (f *ruleFixture) signIn(user int, reveal bool) string {
	f.as = &auth.Claims{UserID: user, Username: "testuser1", Role: auth.RoleUser}
	if user == boss {
		f.as.Username, f.as.Role = "testuser2", auth.RoleAdmin
	}
	if reveal {
		return "revealHidden=1"
	}
	return ""
}

// The rule gives the answer DELETE /api/local/file gives, file by file.
func TestDeleteRule_AnswersLikeLocalDelete(t *testing.T) {
	for name, tc := range map[string]struct {
		user        int
		mount, path string // as the Local page names it
		file, root  string // on disk; root "" when refused
		reveal      bool
		policy      bool // only what the access policy adds
	}{
		"own folder":                    {user: alice, mount: "Meus downloads", path: "a.mkv", file: "mine/testuser1/a.mkv", root: "mine/testuser1"},
		"a mount a user cannot modify":  {user: alice, mount: "NAS", path: "c.mkv", file: "nas/c.mkv"},
		"an administrator":              {user: boss, mount: "NAS", path: "c.mkv", file: "nas/c.mkv", root: "nas"},
		"a mount of other people":       {user: boss, mount: "Vault", path: "d.mkv", file: "nas/vault/d.mkv"},
		"hidden":                        {user: boss, mount: "NAS", path: "hidden/e.mkv", file: "nas/hidden/e.mkv"},
		"hidden, curtain open":          {user: boss, mount: "NAS", path: "hidden/e.mkv", file: "nas/hidden/e.mkv", root: "nas", reveal: true},
		"a folder rule against it":      {user: boss, mount: "NAS", path: "denied/f.mkv", file: "nas/denied/f.mkv", policy: true},
		"a mount that is itself a link": {user: boss, mount: "Alias", path: "g.mkv", file: "alias/g.mkv", root: "alias"},
	} {
		for _, policy := range []bool{false, true} {
			if tc.policy && !policy {
				continue
			}
			t.Run(name+map[bool]string{true: ", policy on"}[policy], func(t *testing.T) {
				f := newRuleFixture(t, policy)
				query := f.signIn(tc.user, tc.reveal)
				w := httptest.NewRecorder()
				f.r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/downloads/batch/delete?"+query, nil))
				if w.Code != http.StatusOK {
					t.Fatalf("downloads route: %d %s", w.Code, w.Body)
				}
				root, where := f.rule.RootOf(t.Context(), filepath.Join(f.base, tc.file))
				ok := where == downloadpurge.Allowed
				want := tc.root
				if want != "" {
					want = filepath.Join(f.base, want)
				}
				if ok != (want != "") || root != want {
					t.Errorf("RootOf = %q %v, want %q", root, ok, want)
				}
				w = httptest.NewRecorder()
				f.r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/local/file?mount="+url.QueryEscape(tc.mount)+"&path="+tc.path+"&"+query, nil))
				if (w.Code == http.StatusOK) != ok {
					t.Errorf("Local answers %d %s, the rule %v", w.Code, w.Body, ok)
				}
			})
		}
	}
}

func (f *ruleFixture) ask(t *testing.T, user int) *DeleteRule {
	t.Helper()
	f.r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/downloads/batch/delete?"+f.signIn(user, false), nil))
	return f.rule
}

// What the Local page has no way to name for this caller.
func TestDeleteRule_Refuses(t *testing.T) {
	f := newRuleFixture(t, false)
	link := filepath.Join(f.base, "nas", "link")
	if err := os.Symlink(filepath.Join(f.base, "real"), link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.base, "nas"), filepath.Join(f.base, "names")); err != nil {
		t.Fatal(err)
	}
	for name, file := range map[string]string{
		"another user's folder":           "mine/testuser1/a.mkv",
		"a mount inside another":          "nas/vault/d.mkv",
		"a mount inside, by another name": "alias/deep/h.mkv",
		"out of the mount by a link":      "nas/link/g.mkv",
		"the mount itself":                "nas",
		"in a mount by another name":      "names/c.mkv",
	} {
		if root, ok := f.ask(t, boss).RootOf(t.Context(), filepath.Join(f.base, file)); ok != downloadpurge.Denied {
			t.Errorf("%s: %v below %q", name, ok, root)
		}
	}
	if _, where := f.ask(t, boss).RootOf(t.Context(), filepath.Join(f.base, "other.mkv")); where != downloadpurge.Unmounted {
		t.Errorf("in no mount: %v", where)
	}
	// Nor through a personal folder that leads to somebody else's.
	mine := filepath.Join(f.base, "mine")
	if err := os.RemoveAll(filepath.Join(mine, "testuser2")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(mine, "testuser1"), filepath.Join(mine, "testuser2")); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.ask(t, boss).RootOf(t.Context(), filepath.Join(mine, "testuser2", "a.mkv")); ok != downloadpurge.Denied {
		t.Error("allowed through a personal folder that is a link")
	}
}

// A file that is gone is not a refusal. What an administrator changes while the
// removal runs counts from the next Refresh on, an access policy activated after
// the request was accepted included.
func TestDeleteRule_WhileTheRemovalRuns(t *testing.T) {
	for name, tc := range map[string]struct {
		policy bool
		file   string // allowed at first
		change string
		where  downloadpurge.Place
	}{
		"no administrator any more":    {true, "nas/gone.mkv", `UPDATE users SET role='user' WHERE id=2`, downloadpurge.Denied},
		"the same without a policy":    {false, "nas/gone.mkv", `UPDATE users SET role='user' WHERE id=2`, downloadpurge.Denied},
		"account disabled, own folder": {false, "mine/testuser2/b.mkv", `UPDATE users SET status='disabled' WHERE id=2`, downloadpurge.Denied},
		"policy activated":             {false, "nas/denied/f.mkv", `INSERT INTO access_policy(id, active) VALUES (1, true) ON CONFLICT (id) DO UPDATE SET active=true`, downloadpurge.Denied},
		"nothing that matters":         {true, "nas/gone.mkv", `UPDATE users SET role='user' WHERE id=1`, downloadpurge.Allowed},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRuleFixture(t, tc.policy)
			rule, path := f.ask(t, boss), filepath.Join(f.base, tc.file)
			if _, where := rule.RootOf(t.Context(), path); where != downloadpurge.Allowed {
				t.Fatalf("refused at first: %v", where)
			}
			if _, err := f.svc.DB.Exec(tc.change); err != nil {
				t.Fatal(err)
			}
			rule.Refresh(t.Context())
			if _, where := rule.RootOf(t.Context(), path); where != tc.where {
				t.Errorf("then: %v, want %v", where, tc.where)
			}
			_ = f.svc.DB.Close()
			rule.Refresh(t.Context())
			if _, where := rule.RootOf(t.Context(), path); where != downloadpurge.Denied {
				t.Errorf("without an answer from the policy: %v", where)
			}
		})
	}
}

func TestDeleteRule_HiddenFoldersUnreadable(t *testing.T) {
	f := newRuleFixture(t, false)
	rule := f.ask(t, boss)
	_ = f.svc.DB.Close()
	if _, ok := rule.RootOf(t.Context(), filepath.Join(f.base, "nas", "c.mkv")); ok != downloadpurge.Denied {
		t.Error("allowed without knowing what is hidden")
	}
}

// The claim holds the only connection there is: the rule reads through it.
func TestDeleteRule_ReadsThroughTheClaim(t *testing.T) {
	f := newRuleFixture(t, true)
	rule, path := f.ask(t, boss), filepath.Join(f.base, "nas", "c.mkv")
	dls, err := downloads.New(f.svc.DB)
	if err != nil {
		t.Fatal(err)
	}
	f.svc.DB.SetMaxOpenConns(1)
	claim, err := dls.ClaimFiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer claim.Release()
	ctx, cancel := context.WithTimeout(claim.Reads(t.Context()), 5*time.Second)
	defer cancel()
	if !rule.Refresh(ctx) {
		t.Error("the caller is refused")
	}
	if _, where := rule.RootOf(ctx, path); where != downloadpurge.Allowed {
		t.Errorf("answer = %v", where)
	}
}

// What a removal asks about files no mount shows: may the account still remove.
func TestDeleteRule_AccountDisabled(t *testing.T) {
	for name, policy := range map[string]bool{"without the policy": false, "with it": true} {
		t.Run(name, func(t *testing.T) {
			f := newRuleFixture(t, policy)
			rule := f.ask(t, boss)
			if !rule.Refresh(t.Context()) {
				t.Fatal("refused at first")
			}
			if _, err := f.svc.DB.Exec(`UPDATE users SET status='disabled' WHERE id=2`); err != nil {
				t.Fatal(err)
			}
			if rule.Refresh(t.Context()) {
				t.Error("a disabled account may still remove")
			}
		})
	}
}
