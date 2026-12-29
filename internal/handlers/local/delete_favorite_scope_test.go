package local

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const (
	favName = "Same.Name.2026"
	hashA   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashB   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	nobody  = 0 // the only account while authentication is off
)

type favDeleteFixture struct {
	pool *sql.DB
	favs *streamer.FavoritesStore
	r    *gin.Engine
}

// newFavDeleteFixture: alice downloaded hashA into a shared mount. as is who asks.
func newFavDeleteFixture(t *testing.T, as int) *favDeleteFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	file := filepath.Join(dir, "a.mkv")
	for _, name := range []string{file, filepath.Join(dir, "copy.mkv")} {
		if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pool := seededPool(t, alice, boss)
	favs, err := streamer.NewFavorites(pool)
	if err != nil {
		t.Fatal(err)
	}
	dls, err := downloads.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(`INSERT INTO downloads(user_id,info_hash,file_index,name,magnet,file_path,status,file_size) VALUES ($1,$2,0,$3,'magnet:?xt=x',$4,'completed',1)`,
		alice, hashA, favName, file); err != nil {
		t.Fatal(err)
	}
	s := streamer.NewForTesting()
	s.SetFavorites(favs)
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Meus downloads", Path: dir}})
	f := &favDeleteFixture{pool: pool, favs: favs, r: gin.New()}
	f.r.Use(func(c *gin.Context) {
		if as != nobody {
			c.Set("auth.claims", &auth.Claims{UserID: as, Username: "u", Role: auth.RoleAdmin})
		}
	})
	f.r.DELETE("/file", LocalDelete(b, dls, s))
	f.r.POST("/dups", LocalDuplicatesDelete(b, dedupPurger(t, dls), s))
	return f
}

func (f *favDeleteFixture) favorite(t *testing.T, user int, hash string) {
	t.Helper()
	if err := f.favs.Add(context.Background(), favName, hash, "magnet:?xt=x", "", user); err != nil {
		t.Fatal(err)
	}
}

func (f *favDeleteFixture) delete(t *testing.T, bulk bool) {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, "/file?mount=Meus+downloads&path=a.mkv", nil)
	if bulk {
		req = httptest.NewRequest(http.MethodPost, "/dups", strings.NewReader(`{"mount":"Meus downloads","paths":["a.mkv"],"keep":["copy.mkv"]}`))
	}
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var rows int
	if err := f.pool.QueryRow(`SELECT COUNT(*) FROM downloads`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("the download row should be gone: %d %v", rows, err)
	}
}

// Deleting a file takes away only the caller's own favorite of that very torrent.
func TestDeletingAFileKeepsOtherFavorites(t *testing.T) {
	for name, tc := range map[string]struct {
		as         int
		hash       string // of the caller's favorite
		keepCaller bool
	}{
		"owner":                         {as: alice, hash: hashA},
		"owner, hash in capitals":       {as: alice, hash: strings.ToUpper(hashA)},
		"admin deletes someone's file":  {as: boss, hash: hashA},
		"favorite is another torrent":   {as: alice, hash: hashB, keepCaller: true},
		"favorite of unknown info_hash": {as: alice, hash: "", keepCaller: true},
	} {
		for _, bulk := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "/file", true: "/duplicates"}[bulk], func(t *testing.T) {
				f := newFavDeleteFixture(t, tc.as)
				other := alice + boss - tc.as
				f.favorite(t, tc.as, tc.hash)
				f.favorite(t, other, hashA)
				f.delete(t, bulk)
				ctx := context.Background()
				if !f.favs.IsFavoriteOf(ctx, favName, other) {
					t.Error("another user's favorite was deleted")
				}
				if got := f.favs.IsFavoriteOf(ctx, favName, tc.as); got != tc.keepCaller {
					t.Errorf("caller's favorite kept = %v, want %v", got, tc.keepCaller)
				}
			})
		}
	}
}

func TestDeletingAFileWithoutAuthenticationKeepsOtherFavorites(t *testing.T) {
	f := newFavDeleteFixture(t, nobody)
	f.favorite(t, nobody, hashA)
	f.favorite(t, alice, hashA)
	f.delete(t, false)
	if f.favs.IsFavoriteOf(context.Background(), favName, nobody) || !f.favs.IsFavoriteOf(context.Background(), favName, alice) {
		t.Error("want only the favorite of the unauthenticated account gone")
	}
}

func TestDeletingAFileKeepsAFavoriteOfAnotherName(t *testing.T) {
	f := newFavDeleteFixture(t, alice)
	if err := f.favs.Add(context.Background(), "Another.Name", hashA, "magnet:?xt=x", "", alice); err != nil {
		t.Fatal(err)
	}
	f.delete(t, false)
	if !f.favs.IsFavoriteOf(context.Background(), "Another.Name", alice) {
		t.Error("a favorite of another name was deleted")
	}
}
