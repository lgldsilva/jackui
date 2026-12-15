package access

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

const trackerMagnet = "magnet:?xt=urn:btih:" + heldHash + "&tr=udp%3A%2F%2Ftracker.example%3A1337"

type readdAnswer struct {
	source     string
	restricted bool
	code       int
}

// reAdd asks ReAddSource from inside the real route, as handlers/stream.go does.
func (f fixture) reAdd(t *testing.T, c *auth.Claims, infoHash, magnet string) readdAnswer {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var got readdAnswer
	r.Use(func(ctx *gin.Context) { auth.SetClaims(ctx, c) }, f.svc.Enforce())
	r.POST("/api/stream/add", func(ctx *gin.Context) {
		got.source, got.restricted = ReAddSource(ctx, infoHash, magnet)
		ctx.Status(http.StatusNoContent)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/stream/add", nil))
	got.code = w.Code
	return got
}

func (f fixture) holdMagnet(t *testing.T, table string, uid int, hash, magnet string) {
	t.Helper()
	q := `INSERT INTO library(user_id, info_hash, magnet, name) VALUES($1,$2,$3,'x')`
	if table == "downloads" {
		q = `INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet) VALUES($1,$2,0,'',0,'x',$3)`
	}
	if _, err := f.svc.DB.ExecContext(context.Background(), q, uid, hash, magnet); err != nil {
		t.Fatal(err)
	}
}

// An account without `stream` may bring back only what it holds, and what is
// added is the server's record, never what the caller typed.
func TestReAddSourceIsTheCallersOwnRecord(t *testing.T) {
	f := newFixture(t)
	f.activate(t)
	guest := claims(f.guest, auth.RoleGuest, false)

	if got := f.reAdd(t, guest, heldHash, "magnet:?xt=urn:btih:"+otherHash); got.code != http.StatusNoContent || got.source != "" || !got.restricted {
		t.Fatalf("nothing held: %+v", got)
	}

	f.holdMagnet(t, "library", f.guest, heldHash, trackerMagnet)
	if got := f.reAdd(t, guest, strings.ToUpper(heldHash), "magnet:?xt=urn:btih:"+otherHash); got.source != trackerMagnet || !got.restricted {
		t.Fatalf("the recorded magnet (with its trackers) wins over what was sent: %+v", got)
	}
	if got := f.reAdd(t, guest, "", trackerMagnet); got.source != trackerMagnet {
		t.Fatalf("the hash can come from the magnet: %+v", got)
	}
	if got := f.reAdd(t, claims(f.user, auth.RoleUser, false), heldHash, ""); got.source != "" {
		t.Fatalf("another account holds nothing: %+v", got)
	}
}

func TestReAddSourceFallsBackToTheBareHash(t *testing.T) {
	f := newFixture(t)
	f.activate(t)
	guest := claims(f.guest, auth.RoleGuest, false)
	f.hold(t, "downloads", f.guest, heldHash) // its magnet names no valid hash
	want := bareMagnetPrefix + heldHash
	if got := f.reAdd(t, guest, heldHash, ""); got.source != want {
		t.Fatalf("got %q, want %q", got.source, want)
	}
}

func TestReAddSourceIgnoresSeedLinksAndGarbage(t *testing.T) {
	f := newFixture(t)
	f.activate(t)
	guest := claims(f.guest, auth.RoleGuest, false)
	f.seedLink(t, f.guest, seededHash) // a Drive seed is not the caller's to bring back
	if got := f.reAdd(t, guest, seededHash, ""); got.source != "" || !got.restricted {
		t.Fatalf("seed link: %+v", got)
	}
	for _, in := range [][2]string{{"", ""}, {"zz", "not a magnet"}, {"abcd", "magnet:?xt=urn:btih:"}} {
		if got := f.reAdd(t, guest, in[0], in[1]); got.source != "" || !got.restricted {
			t.Fatalf("%q/%q names no torrent: %+v", in[0], in[1], got)
		}
	}
}

func TestReAddSourceLeavesAccountsWithStreamAlone(t *testing.T) {
	f := newFixture(t)
	f.activate(t)
	if got := f.reAdd(t, claims(f.admin, auth.RoleAdmin, false), heldHash, ""); got.restricted || got.source != "" {
		t.Fatalf("an account that may add is not restricted: %+v", got)
	}
	// No service on the request: nothing to restrict.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	if src, restricted := ReAddSource(c, heldHash, ""); src != "" || restricted {
		t.Fatalf("no access service: %q %v", src, restricted)
	}
}

func TestHeldSourceFailsClosed(t *testing.T) {
	f := newFixture(t)
	f.hold(t, "library", f.guest, heldHash)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := f.svc.heldSource(ctx, f.guest, heldHash); got != "" {
		t.Fatalf("a failed read holds nothing, got %q", got)
	}
}
