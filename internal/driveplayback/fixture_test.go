package driveplayback

import (
	"context"
	"database/sql"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const hashA, hashB = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

const (
	owner = 11
	other = 12
	boss  = 13
)

// fixture is a guard over a real database; no torrent is active, no path
// exists, and the clock is the test's.
type fixture struct {
	t     *testing.T
	db    *sql.DB
	g     *Guard
	clock time.Time
	disk  map[string]error // what a stat answers; missing = absent
	next  int
}

func newFixture(t *testing.T, edge bool) *fixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := &fixture{t: t, db: dbtest.NewDB(t), clock: time.Now(), disk: map[string]error{}}
	for id, role := range map[int]string{owner: "user", other: "user", boss: "admin"} {
		f.sql(`INSERT INTO users (id, username, password_hash, role, status) VALUES ($1::bigint, 'u'||$1::text, 'x', $2, 'active')`, id, role)
	}
	store, err := downloads.New(f.db)
	if err != nil {
		t.Fatal(err)
	}
	cache, err := streamer.NewMetadataCache(f.db)
	if err != nil {
		t.Fatal(err)
	}
	s := streamer.NewForTesting()
	s.SetMetadataCache(cache)
	if f.g, err = New(Config{DB: f.db, Streamer: s, Downloads: store, Access: access.New(f.db, nil), Edge: edge}); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return f.clock }
	f.g.recent.now, f.g.presence.now = now, now
	f.g.presence.stat = func(p string) (os.FileInfo, error) {
		if err, ok := f.disk[p]; ok {
			return nil, err
		}
		return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
	}
	return f
}

func (f *fixture) sql(query string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) destination(logical, root string) {
	f.t.Helper()
	f.sql(`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path) VALUES ('acct',$1,'folder',$2)`, logical, root)
}

func (f *fixture) grant(user int, logical string) {
	f.t.Helper()
	f.sql(`INSERT INTO publication_drive_grants (user_id, account_id, logical_id) VALUES ($1,'acct',$2)`, user, logical)
}

type dl struct {
	user   int
	hash   string
	file   int
	path   string
	keep   bool
	linked int
}

func (f *fixture) row(d dl) int {
	f.t.Helper()
	if d.hash == "" {
		d.hash = hashA
	}
	if d.user == 0 {
		d.user = owner
	}
	var id int
	if err := f.db.QueryRow(`INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status, keep_seeding, linked)
		VALUES($1,$2,$3,$4,1,'x','m','completed',$5,$6) RETURNING id`, d.user, d.hash, d.file, d.path, d.keep, d.linked).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) intent(logical string, row int) {
	f.t.Helper()
	f.next++
	const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	f.sql(`INSERT INTO publication_intents (id, idempotency_key, owner_id, source_node_id, source_path, asset_id, asset_version, destination_id,
		target_account_id, content_size, content_digest_algorithm, content_digest, state, revision, display_name, seed_requested, remote_account_id,
		remote_object_id, remote_version, verification_method, verification_algorithm, verification_digest, verified_at, seed_download_id)
		VALUES ('p'||$1::text, 'k'||$1::text, $2, 'node-a', 'swarm/x/0', 'a'||$1::text, 'v1', $3, 'acct', 5, 'sha256', $4, 'remote_verified', 1, 'x', true,
		'acct', 'o'||$1::text, 'rev', 'exact_version_full_read', 'sha256', $4, now(), $5)`, strconv.Itoa(f.next), owner, logical, digest, row)
}

func of(hash string, file int) target {
	return target{hash: metainfo.NewHashFromHex(hash), file: file}
}

// may asks the guard the way a request does.
func (f *fixture) may(user int, t target) bool {
	f.t.Helper()
	copies, err := f.g.copiesOf(context.Background(), t)
	if err != nil {
		f.t.Fatal(err)
	}
	if len(copies) == 0 {
		return true
	}
	ok, err := f.g.allowed(context.Background(), question{user, t, copies}, !f.g.Edge)
	if err != nil {
		f.t.Fatal(err)
	}
	return ok
}

func (f *fixture) want(when string, t target, want map[int]bool) {
	f.t.Helper()
	for user, ok := range want {
		if got := f.may(user, t); got != ok {
			f.t.Errorf("%s: user %d may play = %v, want %v", when, user, got, ok)
		}
	}
}

// request runs the middleware in front of a handler that says "played".
func (f *fixture) request(user int, route, path string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := gin.New()
	r.Use(func(c *gin.Context) { auth.SetClaims(c, &auth.Claims{UserID: user, Role: auth.RoleUser}) }, f.g.Middleware())
	r.GET(route, func(c *gin.Context) { c.String(http.StatusOK, "played") })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func (f *fixture) hls(user int) int {
	return f.request(user, "/api/stream/hls/:hash/:file/:seg", "/api/stream/hls/"+hashA+"/0/seg_00001.ts").Code
}

func (f *fixture) plain(user int) int {
	return f.request(user, "/api/stream/:hash/:file", "/api/stream/"+hashA+"/0").Code
}

var drive = filepath.FromSlash("/drive/lib")
