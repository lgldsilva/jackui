package access

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

const (
	heldHash   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	otherHash  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	seededHash = "cccccccccccccccccccccccccccccccccccccccc"
)

// reach runs one request for url through Enforce on a route registered as
// pattern, so path parameters resolve like on the real router.
func (f fixture) reach(t *testing.T, c *auth.Claims, method, pattern, url string) int {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(ctx *gin.Context) { auth.SetClaims(ctx, c) }, f.svc.Enforce())
	r.Handle(method, pattern, func(ctx *gin.Context) { ctx.Status(http.StatusNoContent) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, url, nil))
	return w.Code
}

func (f fixture) hold(t *testing.T, table string, uid int, hash string) {
	t.Helper()
	q := `INSERT INTO library(user_id, info_hash, magnet, name) VALUES($1,$2,'magnet:?xt=urn:btih:x','x')`
	if table == "downloads" {
		q = `INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet) VALUES($1,$2,0,'',0,'x','magnet:?xt=urn:btih:x')`
	}
	if _, err := f.svc.DB.ExecContext(context.Background(), q, uid, hash); err != nil {
		t.Fatal(err)
	}
}

// seedLink writes the row that seeds a Drive publication, as the seed
// reconciler does (downloads.CreateSeedingFromFile).
func (f fixture) seedLink(t *testing.T, uid int, hash string) {
	t.Helper()
	if _, err := f.svc.DB.ExecContext(context.Background(), `INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status, keep_seeding)
		VALUES($1,$2,0,'/mnt/drive/seed.mkv',1,'seed','magnet:?xt=urn:btih:x','completed',true)`, uid, hash); err != nil {
		t.Fatal(err)
	}
}

// Whatever is active in the client was added by someone. An account that may
// not add torrents reaches only into the ones it already holds.
func TestTorrentPlaybackStaysInsideTheCollection(t *testing.T) {
	folders := newFolders(t)
	f := folders.fixture
	if err := os.WriteFile(filepath.Join(folders.mounts[0].Path, "a.zip"), []byte("zip"), 0600); err != nil {
		t.Fatal(err)
	}
	guest, user := claims(f.guest, auth.RoleGuest, false), claims(f.user, auth.RoleUser, false)
	const file = "/api/stream/:hash/:file"
	if got := f.reach(t, guest, "GET", file, "/api/stream/"+otherHash+"/0"); got != http.StatusNoContent {
		t.Fatalf("inactive policy: got %d, the legacy behaviour must stay", got)
	}
	f.activate(t)
	f.hold(t, "library", f.guest, heldHash)

	for name, try := range map[string][3]string{
		"file":             {"GET", file, "/api/stream/" + otherHash + "/0"},
		"hls":              {"GET", "/api/stream/hls/:hash/:file/index.m3u8", "/api/stream/hls/" + otherHash + "/0/index.m3u8"},
		"thumbnail":        {"GET", "/api/stream/thumb/:hash/:file", "/api/stream/thumb/" + otherHash + "/0"},
		"prefetch":         {"POST", "/api/stream/prefetch/:hash/:file", "/api/stream/prefetch/" + otherHash + "/0"},
		"viewer":           {"POST", "/api/stream/:hash/viewer", "/api/stream/" + otherHash + "/viewer"},
		"auto subtitles":   {"GET", "/api/subtitles/auto/:hash/:file", "/api/subtitles/auto/" + otherHash + "/0"},
		"preview":          {"GET", "/api/preview/archive", "/api/preview/archive?hash=" + otherHash + "&file=0"},
		"preview, a mount": {"GET", "/api/preview/archive", "/api/preview/archive?mount=Common&path=a.zip&hash=" + otherHash},
	} {
		if got := f.reach(t, guest, try[0], try[1], try[2]); got != http.StatusForbidden {
			t.Errorf("%s of a torrent outside the collection: got %d, want 403", name, got)
		}
		if got := f.reach(t, user, try[0], try[1], try[2]); got != http.StatusNoContent {
			t.Errorf("%s by an account that may add torrents: got %d, want 204", name, got)
		}
	}
	// The mount alone is the guest's to read: only the hash was refused above.
	if got := f.reach(t, guest, "GET", "/api/preview/archive", "/api/preview/archive?mount=Common&path=a.zip"); got != http.StatusNoContent {
		t.Fatalf("local preview without a torrent: got %d, want 204", got)
	}
	for _, url := range []string{"/api/stream/" + heldHash + "/0", "/api/stream/" + strings.ToUpper(heldHash) + "/0"} {
		if got := f.reach(t, guest, "GET", file, url); got != http.StatusNoContent {
			t.Errorf("%s is in the guest's library: got %d, want 204", url, got)
		}
	}
}

// Losing the stream permission leaves an account with what it already has:
// its library and its own downloads. Favorites are bookmarks, not a grant.
func TestTorrentCollectionIsLibraryAndDownloads(t *testing.T) {
	f := newFixture(t)
	f.activate(t)
	ctx := context.Background()
	view, err := f.svc.ViewFor(ctx, f.user, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetOverrides(ctx, f.admin, f.user, map[string]bool{Stream: false}, view.Version); err != nil {
		t.Fatal(err)
	}
	f.hold(t, "downloads", f.user, heldHash)
	if _, err := f.svc.DB.ExecContext(ctx, `INSERT INTO favorites(name, info_hash, magnet, user_id) VALUES('x',$2,'magnet:?xt=urn:btih:x',$1)`, f.user, otherHash); err != nil {
		t.Fatal(err)
	}
	f.hold(t, "library", f.user2, otherHash) // somebody else's library is not this account's
	// A Drive publication being seeded leaves a row here too. It was asked
	// about Drive, never about adding torrents: it is not a holding.
	f.seedLink(t, f.user, seededHash)
	user := claims(f.user, auth.RoleUser, false)
	const file = "/api/stream/:hash/:file"
	if got := f.reach(t, user, "GET", file, "/api/stream/"+heldHash+"/0"); got != http.StatusNoContent {
		t.Errorf("own download: got %d, want 204", got)
	}
	if got := f.reach(t, user, "GET", file, "/api/stream/"+otherHash+"/0"); got != http.StatusForbidden {
		t.Errorf("a favorite alone, or another account's library: got %d, want 403", got)
	}
	if got := f.reach(t, user, "GET", file, "/api/stream/"+seededHash+"/0"); got != http.StatusForbidden {
		t.Errorf("the seed of a Drive publication: got %d, want 403", got)
	}
	// The swarm probe belongs to search, not to playback.
	if got := f.reach(t, user, "GET", "/api/stream/health/:hash", "/api/stream/health/"+otherHash); got != http.StatusNoContent {
		t.Errorf("swarm health for a search result: got %d, want 204", got)
	}
}

// A stream that was let in is cut when its torrent leaves the collection.
func TestTorrentPlaybackIsCutWhenTheTitleLeavesTheCollection(t *testing.T) {
	f := newFixture(t)
	f.activate(t)
	f.hold(t, "library", f.guest, heldHash)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(ctx *gin.Context) { auth.SetClaims(ctx, claims(f.guest, auth.RoleGuest, false)) }, f.svc.Enforce())
	var first, second error
	r.GET("/api/stream/:hash/:file", func(c *gin.Context) {
		_, first = c.Writer.WriteString("a")
		if _, err := f.svc.DB.ExecContext(c.Request.Context(), `DELETE FROM library WHERE user_id=$1`, f.guest); err != nil {
			t.Error(err)
		}
		c.Writer.(*playbackWriter).next = time.Time{}
		_, second = c.Writer.WriteString("b")
	})
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/stream/"+heldHash+"/0", nil))
	if first != nil || second == nil {
		t.Fatalf("first write %v (want nil), write after the title left the library %v (want an error)", first, second)
	}
}

// Handlers that find hashes in the body ask the same question.
func TestTorrentAllowedAndFilter(t *testing.T) {
	f := newFixture(t)
	ask := func(c *auth.Claims, hash string) (one bool, many bool) {
		t.Helper()
		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.Use(func(ctx *gin.Context) { auth.SetClaims(ctx, c) }, f.svc.Enforce())
		r.PUT("/api/library/progress", func(ctx *gin.Context) {
			one, many = TorrentAllowed(ctx, hash), TorrentFilter(ctx)(hash)
		})
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("PUT", "/api/library/progress", nil))
		return one, many
	}
	guest := claims(f.guest, auth.RoleGuest, false)
	if one, many := ask(guest, otherHash); !one || !many {
		t.Fatal("inactive policy: nothing may be refused")
	}
	f.activate(t)
	f.hold(t, "library", f.guest, heldHash)
	f.seedLink(t, f.guest, seededHash) // the seed of a Drive publication is not a holding
	for hash, want := range map[string]bool{heldHash: true, strings.ToUpper(heldHash): true, otherHash: false, seededHash: false, "local-abc": true} {
		if one, many := ask(guest, hash); one != want || many != want {
			t.Errorf("guest, %s: got %t/%t, want %t", hash, one, many, want)
		}
	}
	if one, many := ask(claims(f.user, auth.RoleUser, false), otherHash); !one || !many {
		t.Error("an account that may add torrents is not limited to its collection")
	}
}
