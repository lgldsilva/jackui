package main

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// Playing what this node seeds from Drive needs access to the destination,
// whatever the route: every GET that hands content out is asked here, and a
// new one has to be put in one of the lists.

type routeKind int

const (
	guarded  routeKind = iota // hands out a file of the torrent
	picture                   // may hand out an image taken from it
	metadata                  // names, sizes, states, other sources
)

var contentRoutes = map[string]routeKind{
	"/api/stream/:hash/:file":                           guarded,
	"/api/stream/:hash/:file/subtitles/auto":            guarded,
	"/api/stream/artwork/:hash/:file":                   guarded,
	"/api/stream/audio/meta/:hash/:file":                guarded,
	"/api/stream/hls/:hash/:file/:seg":                  guarded,
	"/api/stream/hls/:hash/:file/a/:track/:seg":         guarded,
	"/api/stream/hls/:hash/:file/a/:track/index.m3u8":   guarded,
	"/api/stream/hls/:hash/:file/index.m3u8":            guarded,
	"/api/stream/hls/:hash/:file/sub/:track/index.m3u8": guarded,
	"/api/stream/hls/:hash/:file/v/:variant/:seg":       guarded,
	"/api/stream/hls/:hash/:file/v/:variant/index.m3u8": guarded,
	"/api/stream/playlist/:hash/:file":                  guarded,
	"/api/stream/probe/:hash/:file":                     guarded,
	"/api/stream/sidecar/:hash/:file":                   guarded,
	"/api/stream/sidecars/:hash/:file":                  guarded,
	"/api/stream/subtrack/:hash/:file/:track":           guarded,
	"/api/stream/thumb/:hash/:file":                     guarded,
	"/api/stream/transcode/:hash/:file":                 guarded,
	"/api/subtitles/auto/:hash/:file":                   guarded,
	"/api/preview/archive":                              guarded,
	"/api/preview/archive/entry":                        guarded,
	"/api/preview/comic":                                guarded,
	"/api/preview/comic/page":                           guarded,
	"/api/preview/epub":                                 guarded,
	"/api/preview/epub/chapter":                         guarded,
	"/api/preview/epub/res":                             guarded,
	"/api/stream/art/:hash":                             picture,
	"/api/stream/art/*path":                             metadata, // edge: relayed, judged by the primary
	"/api/stream/active":                                metadata,
	"/api/stream/cache":                                 metadata,
	"/api/stream/favorites":                             metadata,
	"/api/stream/favorites/folders":                     metadata,
	"/api/stream/health/:hash":                          metadata,
	"/api/stream/info/:hash":                            metadata,
	"/api/stream/limits":                                metadata,
	"/api/stream/metadata/:hash":                        metadata,
	"/api/stream/rate":                                  metadata,
	"/api/stream/settings":                              metadata,
	"/api/stream/trackers/:hash":                        metadata,
	"/api/subtitles/download/:fileId":                   metadata, // OpenSubtitles, not the torrent
	"/api/subtitles/enabled":                            metadata,
	"/api/subtitles/search":                             metadata,
}

func contentGETs(r *gin.Engine) []string {
	var out []string
	for _, rt := range r.Routes() {
		if rt.Method != http.MethodGet {
			continue
		}
		for _, prefix := range []string{"/api/stream/", "/api/preview/", "/api/subtitles/"} {
			if strings.HasPrefix(rt.Path, prefix) {
				out = append(out, rt.Path)
			}
		}
	}
	return out
}

func TestEveryContentRouteIsClassified(t *testing.T) {
	seen := map[string]bool{}
	for name, node := range map[string]config.NodeConfig{"primary": {}, "edge": {Role: config.NodeRoleEdge, PrimaryURL: "http://127.0.0.1:1"}} {
		deps := authedDeps(t)
		deps.cfg.Node = node
		withOptionalRoutes(t)(deps)
		routes := contentGETs(setupRouter(deps))
		if len(routes) < 30 {
			t.Fatalf("%s: only %d routes: the optional ones are missing", name, len(routes))
		}
		for _, p := range routes {
			seen[p] = true
			if _, ok := contentRoutes[p]; !ok {
				t.Errorf("%s: GET %s is not classified: does it hand out content of a torrent file?", name, p)
			}
		}
	}
	for p := range contentRoutes {
		if !seen[p] {
			t.Errorf("%s is no longer a route", p)
		}
	}
}

// contentCalls is one request per guarded route, with something its body must
// show ("" = any answer of the handler).
func (e *driveEnv) contentCalls() map[string][2]string {
	at := func(route, name, rest string) string {
		return fmt.Sprintf("/api/stream/%s/%s/%d%s", route, e.hash, fileAt(name), rest)
	}
	preview := func(kind, name, rest string) string {
		// The torrent wins over a mount named in the same request.
		return fmt.Sprintf("/api/preview/%s?hash=%s&idx=%d&mount=Common&path=x%s", kind, e.hash, fileAt(name), rest)
	}
	return map[string][2]string{
		"/api/stream/:hash/:file":                           {e.url("movie.srt"), "legenda secreta"},
		"/api/stream/:hash/:file/subtitles/auto":            {e.url("movie.mkv") + "/subtitles/auto", ""},
		"/api/stream/artwork/:hash/:file":                   {at("artwork", "song.mp3", ""), "JFIF"},
		"/api/stream/audio/meta/:hash/:file":                {at("audio/meta", "song.mp3", ""), "Segredo"},
		"/api/stream/hls/:hash/:file/index.m3u8":            {at("hls", "movie.mkv", "/index.m3u8"), "#EXTM3U"},
		"/api/stream/hls/:hash/:file/:seg":                  {at("hls", "movie.mkv", "/seg_00000.ts"), "G@"},
		"/api/stream/hls/:hash/:file/a/:track/index.m3u8":   {at("hls", "movie.mkv", "/a/1/index.m3u8"), "#EXTM3U"},
		"/api/stream/hls/:hash/:file/a/:track/:seg":         {at("hls", "movie.mkv", "/a/1/seg_00000.ts"), "G@"},
		"/api/stream/hls/:hash/:file/sub/:track/index.m3u8": {at("hls", "movie.mkv", "/sub/2/index.m3u8"), "#EXTM3U"},
		"/api/stream/hls/:hash/:file/v/:variant/index.m3u8": {at("hls", "movie.mkv", "/v/0/index.m3u8"), ""},
		"/api/stream/hls/:hash/:file/v/:variant/:seg":       {at("hls", "movie.mkv", "/v/0/seg_00000.ts"), ""},
		"/api/stream/playlist/:hash/:file":                  {at("playlist", "movie.mkv", ""), "#EXTM3U"},
		"/api/stream/probe/:hash/:file":                     {at("probe", "movie.mkv", ""), "aac"},
		"/api/stream/sidecar/:hash/:file":                   {at("sidecar", "movie.srt", ""), "legenda secreta"},
		"/api/stream/sidecars/:hash/:file":                  {at("sidecars", "movie.mkv", ""), "movie.srt"},
		"/api/stream/subtrack/:hash/:file/:track":           {at("subtrack", "movie.mkv", "/2"), "legenda secreta"},
		"/api/stream/thumb/:hash/:file":                     {at("thumb", "movie.mkv", "?at=1"), "JFIF"},
		"/api/stream/transcode/:hash/:file":                 {at("transcode", "movie.mkv", ""), "ftyp"},
		"/api/subtitles/auto/:hash/:file":                   {fmt.Sprintf("/api/subtitles/auto/%s/%d", e.hash, fileAt("movie.mkv")), ""},
		"/api/preview/archive":                              {preview("archive", "pack.zip", ""), "a.txt"},
		"/api/preview/archive/entry":                        {preview("archive/entry", "pack.zip", "&name=a.txt"), "conteudo"},
		"/api/preview/comic":                                {preview("comic", "comic.cbz", ""), "1.jpg"},
		"/api/preview/comic/page":                           {preview("comic/page", "comic.cbz", "&name=1.jpg"), "JFIF"},
		"/api/preview/epub":                                 {preview("epub", "book.epub", ""), "c.xhtml"},
		"/api/preview/epub/chapter":                         {preview("epub/chapter", "book.epub", "&name=c.xhtml"), "capitulo"},
		"/api/preview/epub/res":                             {preview("epub/res", "book.epub", "&name=s.css"), "p{}"},
	}
}

func TestDriveCopyNeedsTheDestinationOnEveryRoute(t *testing.T) {
	e := newDriveEnv(t, withOptionalRoutes(t))
	e.seed()
	calls := e.contentCalls()
	for route, kind := range contentRoutes {
		if _, ok := calls[route]; kind == guarded && !ok {
			t.Errorf("no request exercises %s", route)
		}
	}
	// ana first: what she makes (a shared HLS session, thumbnails, tags) is
	// there to be reused, and bia still gets none of it.
	for _, who := range []string{"ana", "root"} {
		for route, c := range calls {
			code, body := e.get(who, c[0])
			if code == http.StatusForbidden || c[1] != "" && (code != http.StatusOK || !strings.Contains(body, c[1])) {
				t.Errorf("%s %s: %d %.120q, want %q", who, route, code, body, c[1])
			}
		}
	}
	for route, c := range calls {
		if code, body := e.get("bia", c[0]); code != http.StatusForbidden || !strings.Contains(body, "Drive destination") {
			t.Errorf("bia %s: %d %.120q, want the refusal", route, code, body)
		}
	}
	// Saving keeps its own rule, which never reads the Drive copy.
	if code, body := e.get("ana", e.url("movie.srt")+"?download=1"); code == http.StatusOK || strings.Contains(body, "Drive destination") {
		t.Errorf("?download=1: %d %q", code, body)
	}
	// Bad parameters are still the handler's to refuse.
	if code, _ := e.get("bia", "/api/stream/nothex/0"); code != http.StatusBadRequest {
		t.Errorf("bad hash: %d", code)
	}
}

// Who may play, as access comes and goes between requests.
func TestDriveCopyFollowsTheAccess(t *testing.T) {
	e := newDriveEnv(t)
	e.seed()
	all := func(ana, bia, root bool) map[string]bool {
		return map[string]bool{"ana": ana, "bia": bia, "root": root}
	}
	e.wantPlays("at first", all(true, false, true))
	e.grant("bia", "lib")
	e.wantPlays("bia granted", all(true, true, true))
	e.revoke("ana")
	e.wantPlays("the owner loses the grant", all(false, true, true))

	// With a finished download of her own (the whole torrent) she plays again.
	own := filepath.Join(t.TempDir(), "done")
	for _, name := range driveFiles {
		copyDriveFile(t, filepath.Join(e.media, name), filepath.Join(own, name))
	}
	e.sql(`INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status) VALUES($1,$2,$3,$4,1,'Pack',$5,'downloading')`,
		e.ids["ana"], e.hash, downloads.FileIndexWholeTorrent, own, e.magnet())
	e.wantPlays("own download unfinished", all(false, true, true))
	e.sql(`UPDATE downloads SET status='completed' WHERE file_index = $1`, downloads.FileIndexWholeTorrent)
	e.wantPlays("own download", all(true, true, true))
	e.sql(`DELETE FROM downloads WHERE file_index = $1`, downloads.FileIndexWholeTorrent)

	e.sql(`UPDATE publication_drive_destinations SET enabled = false`)
	e.wantPlays("destination disabled", all(false, false, true))
	e.sql(`UPDATE publication_drive_destinations SET enabled = true`)
	e.wantPlays("destination enabled", all(false, true, true))
	e.sql(`UPDATE users SET status = 'disabled' WHERE id = $1`, e.ids["bia"])
	e.wantPlays("account disabled", all(false, false, true))
	e.sql(`UPDATE users SET status = 'active' WHERE id = $1`, e.ids["bia"])
	e.sql(`UPDATE users SET role = 'user' WHERE id = $1`, e.ids["root"])
	e.wantPlays("admin demoted, old token", all(false, true, false))
	e.sql(`UPDATE users SET role = 'admin' WHERE id = $1`, e.ids["root"])

	// The seed goes away, the handle and the memory of the copy do not.
	e.unseed()
	e.wantPlays("seed withdrawn", all(false, true, true))
	e.revoke("bia")
	e.wantPlays("then revoked", all(false, false, true))
	e.sql(`DELETE FROM publication_drive_destinations`)
	e.wantPlays("destination deleted", all(false, false, true))
}

// The handle in the piece cache reads no Drive file, and the rule is the same.
func TestDriveCopyWithTheHandleInTheCache(t *testing.T) {
	e := newDriveEnv(t)
	e.cachePieces()
	e.wantPlays("no copy", map[string]bool{"ana": true, "bia": true})
	e.sql(`INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status, keep_seeding) VALUES($1,$2,$3,$4,1,'x',$5,'completed',true)`,
		e.ids["ana"], e.hash, fileAt("movie.srt"), filepath.Join(e.pack, "movie.srt"), e.magnet())
	if src := e.deps.streamSrv.SourcePath(hashOf(e.hash), fileAt("movie.srt")); src.State != streamer.SourceCache {
		t.Fatalf("source %+v, want the piece cache", src)
	}
	e.wantPlays("copy elsewhere", map[string]bool{"ana": true, "bia": false})
}

func TestDriveCopyUnderTheActivePolicy(t *testing.T) {
	e := newDriveEnv(t)
	e.seed()
	e.activeEnv.activate(t)
	e.wantPlays("active", map[string]bool{"ana": true, "bia": false, "root": true})
	e.want(t, call{"root", "PUT", fmt.Sprintf("/api/auth/users/%d/permissions", e.ids["ana"]), `{"overrides":{"drive":false},"version":0}`}, 200)
	e.wantPlays("ana loses the drive permission", map[string]bool{"ana": false, "root": true})
	device, _, err := e.deps.tokenMgr.SignDeviceAccess(&auth.User{ID: e.ids["root"], Username: "root", Role: auth.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	e.tokens["tv"] = device
	e.wantPlays("the administrator on the TV", map[string]bool{"tv": true})
}

func TestDrivePicture(t *testing.T) {
	e := newDriveEnv(t)
	e.seed()
	h := hashOf(e.hash)
	path, err := e.deps.streamSrv.SaveArtBytes(h, []byte("\xff\xd8 quadro"))
	if err != nil {
		t.Fatal(err)
	}
	set := func(a streamer.CachedArt) {
		if err := e.deps.streamSrv.MetadataCache().SetArt(t.Context(), e.hash, &a); err != nil {
			t.Fatal(err)
		}
	}
	want := func(who string, code int) {
		t.Helper()
		if got, body := e.get(who, "/api/stream/art/"+e.hash); got != code || code == 204 && body != "" {
			t.Errorf("%s: %d %q, want %d", who, got, body, code)
		}
	}
	for _, source := range []string{"frame", "torrent"} {
		set(streamer.CachedArt{Source: source, Path: path})
		want("ana", 200)
		want("root", 200)
		want("bia", 204)
	}
	set(streamer.CachedArt{Source: "web", Path: path})
	want("bia", 200)
	set(streamer.CachedArt{Source: "frame", Path: path})
	e.unseed()
	want("bia", 204) // the handle still reads the Drive
	e.sql(`INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status) VALUES($1,$2,0,$3,1,'x',$4,'completed')`,
		e.ids["bia"], e.hash, filepath.Join(e.media, "big.bin"), e.magnet())
	want("bia", 200)
}

// long opens the big file and reads its first bytes; rest drains it.
func (e *driveEnv) long(who string) (rest func() int64) {
	e.t.Helper()
	req, _ := http.NewRequestWithContext(e.t.Context(), http.MethodGet, e.activeEnv.url+e.url("big.bin"), nil)
	req.Header.Set("Authorization", "Bearer "+e.tokens[who])
	resp, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}}).Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength != bigSize {
		e.t.Fatalf("%s: %d, %d bytes", who, resp.StatusCode, resp.ContentLength)
	}
	head, _ := io.CopyN(io.Discard, resp.Body, 1<<20)
	return func() int64 {
		defer func() { _ = resp.Body.Close() }()
		n, _ := io.Copy(io.Discard, resp.Body)
		return head + n
	}
}

// Revoked while the file is being sent, the seed withdrawn first: the response
// stops. The ones whose access stands arrive whole.
func TestDriveCopyRevokedDuringTheResponse(t *testing.T) {
	e := newDriveEnv(t)
	e.seed()
	e.grant("bia", "lib")
	cut, kept, admin := e.long("bia"), e.long("ana"), e.long("root")
	e.unseed()
	e.revoke("bia")
	time.Sleep(2100 * time.Millisecond) // past the recheck interval
	if n := cut(); n >= bigSize {
		t.Errorf("bia got all %d bytes after the revocation", n)
	}
	if n := kept(); n != bigSize {
		t.Errorf("ana got %d bytes of %d", n, bigSize)
	}
	if n := admin(); n != bigSize {
		t.Errorf("root got %d bytes of %d", n, bigSize)
	}
}

// Without a copy nothing changes: no header, nobody refused.
func TestPlainTorrentIsLeftAlone(t *testing.T) {
	e := newDriveEnv(t)
	own := filepath.Join(t.TempDir(), "nas", "Pack")
	for n, name := range driveFiles {
		copyDriveFile(t, filepath.Join(e.media, name), filepath.Join(own, name))
		e.sql(`INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status, linked) VALUES($1,$2,$3,$4,1,'x',$5,'completed',1)`,
			e.ids["ana"], e.hash, n, filepath.Join(own, name), e.magnet())
	}
	e.activate(t)
	e.wantPlays("linked file on a NAS", map[string]bool{"ana": true, "bia": true})
	e.sql(`DELETE FROM downloads`)
	e.wantPlays("the handle outlives the row", map[string]bool{"ana": true, "bia": true})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, e.activeEnv.url+e.url("movie.srt"), nil)
	req.Header.Set("Authorization", "Bearer "+e.tokens["bia"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if cc := resp.Header.Get("Cache-Control"); strings.Contains(cc, "no-store") {
		t.Errorf("Cache-Control %q: the guard wrapped a plain torrent", cc)
	}
}
