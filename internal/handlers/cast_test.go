package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/cast"
	"github.com/lgldsilva/jackui/internal/cast/casttest"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const castHash = "dddddddddddddddddddddddddddddddddddddddd"

type castEnv struct {
	t      *testing.T
	db     *sql.DB
	api    *Cast
	tv     *casttest.TV
	router *gin.Engine
	ids    map[string]int
	roles  map[string]auth.Role
}

// newCastEnv has a finished download of ana's: 0 film.mkv, 1 sub.vtt, 2
// clip.avi, 3 empty.srt.
func newCastEnv(t *testing.T, with ...func(*CastContent)) *castEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	e := &castEnv{t: t, db: dbtest.NewDB(t), tv: casttest.NewTV(t, "127.0.0.2"), ids: map[string]int{}, roles: map[string]auth.Role{"root": auth.RoleAdmin, "ana": auth.RoleUser, "bia": auth.RoleUser}}
	for name, role := range e.roles {
		var id int
		if err := e.db.QueryRowContext(t.Context(), `INSERT INTO users (username, password_hash, role, status) VALUES ($1,'x',$2,'active') RETURNING id`, name, role).Scan(&id); err != nil {
			t.Fatal(err)
		}
		e.ids[name] = id
	}
	dir := t.TempDir()
	for i, f := range []struct{ name, data string }{
		{"film.mkv", "0123456789"}, {"sub.vtt", "WEBVTT\n\n00:01.000 --> 00:02.000\nolá\n"}, {"clip.avi", "x"}, {"empty.srt", "nada"},
	} {
		path := filepath.Join(dir, f.name)
		if err := os.WriteFile(path, []byte(f.data), 0o600); err != nil {
			t.Fatal(err)
		}
		e.exec(`INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status) VALUES($1,$2,$3,$4,1,'x','magnet:?xt=urn:btih:x','completed')`, e.ids["ana"], castHash, i, path)
	}
	store, err := downloads.New(e.db)
	if err != nil {
		t.Fatal(err)
	}
	media := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { e.api.Manager.ServeHTTP(w, r) }))
	e.api = &Cast{
		Store: cast.NewStore(e.db), Client: cast.NewClient(netip.MustParsePrefix("127.0.0.0/8"), netip.MustParseAddr("127.0.0.1")),
		Content: CastContent{Streamer: streamer.NewForTesting(), Downloads: store}, Access: access.New(e.db, nil),
	}
	for _, set := range with {
		set(&e.api.Content)
	}
	e.api.Manager = cast.New(cast.Config{
		Client: e.api.Client, MediaURL: "http://" + media.Listener.Addr().String(), Content: e.api.Content, Allowed: e.api.Allowed, Moved: e.api.Store.Relocate,
		Timing: cast.Timing{Poll: 10 * time.Millisecond, Start: time.Second, Quarantine: time.Millisecond},
	})
	media.Start()
	t.Cleanup(media.Close)
	t.Cleanup(e.api.Manager.Close)
	e.router = castRouter(e, e.api)
	return e
}

// edit saves a TV as somebody who has just read it.
func (e *castEnv) edit(status int, code, id, body string) map[string]any {
	e.t.Helper()
	return e.want(status, code, "root", "PUT", "/admin/"+id, e.read(id, body))
}

// read returns body as an edit of the registration as it is now.
func (e *castEnv) read(id, body string) string {
	e.t.Helper()
	for _, d := range e.want(200, "", "root", "GET", "/admin", "")["devices"].([]any) {
		if d := d.(map[string]any); strconv.Itoa(int(d["id"].(float64))) == id {
			version, _ := d["version"].(string)
			return `{"version":"` + version + `",` + strings.TrimPrefix(body, "{")
		}
	}
	e.t.Fatalf("no TV %s", id)
	return ""
}

func castRouter(e *castEnv, h *Cast) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if who := c.GetHeader("X-Who"); who != "" {
			auth.SetClaims(c, &auth.Claims{UserID: e.ids[who], Username: who, Role: e.roles[who]})
		}
	}, middleware.Incognito())
	r.GET("/devices", CastDevices(h))
	r.GET("/admin", CastAdminList(h))
	if h != nil {
		r.POST("/sessions", CastStart(h))
		r.GET("/sessions/:id", CastGet(h))
		r.POST("/sessions/:id/command", CastCommand(h))
		r.DELETE("/sessions/:id", CastStop(h))
		r.POST("/admin", CastAdminSave(h))
		r.PUT("/admin/:id", CastAdminSave(h))
		r.DELETE("/admin/:id", CastAdminDelete(h))
	}
	return r
}

type driveQuestion struct {
	file   int
	onDisk bool
}

// drivePolicy refuses the files in it; the error, if any, is every answer's.
type drivePolicy struct {
	mu      sync.Mutex
	refused map[int]bool
	err     error
	asked   map[driveQuestion]bool
}

func (d *drivePolicy) Allowed(_ context.Context, _ int, _ metainfo.Hash, file int, onDisk bool) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked[driveQuestion{file, onDisk}] = true
	return !d.refused[file] && d.err == nil, d.err
}

func (d *drivePolicy) refuse(file int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refused[file] = true
}

func TestCastAsksAboutPrivateDriveCopies(t *testing.T) {
	policy := &drivePolicy{refused: map[int]bool{}, asked: map[driveQuestion]bool{}}
	e := newCastEnv(t, func(c *CastContent) { c.Drive = policy })
	tv := e.register("ana")
	policy.refuse(1)
	e.want(422, "subtitle", "ana", "POST", "/sessions", body(tv, `,"sidecarIndex":1`))
	id := e.want(202, "", "ana", "POST", "/sessions", body(tv, ""))["id"].(string)
	e.until(id, "playing")
	policy.refuse(0) // the grant is revoked while it plays
	e.until(id, "ended")
	e.want(403, "forbidden", "ana", "POST", "/sessions", body(tv, ""))
	ctx := t.Context()
	if _, err := e.api.Content.Open(ctx, e.ids["ana"], castHash, 0, cast.File{}); !errors.Is(err, errCastForbidden) {
		t.Errorf("open: %v, want refused", err)
	}
	if _, err := e.api.Content.Stat(ctx, e.ids["ana"], castHash, 0); !errors.Is(err, errCastForbidden) {
		t.Errorf("stat: %v, want refused", err)
	}
	if _, err := e.api.Content.mayPlay(ctx, 1, "x", 0, false); err == nil {
		t.Error("a bad hash was accepted")
	}
	allowed, err := e.api.Content.Stat(ctx, e.ids["ana"], castHash, 3)
	if err != nil {
		t.Fatal(err)
	}
	policy.err = errors.New("no database")
	if _, err := e.api.Content.Stat(ctx, e.ids["ana"], castHash, 0); !errors.Is(err, policy.err) {
		t.Errorf("stat without a database: %v", err)
	}
	if _, err := e.api.Content.open(ctx, e.ids["ana"], castHash, 1); !errors.Is(err, policy.err) {
		t.Errorf("a new session read its subtitle without a database: %v", err)
	}
	if f, err := e.api.Content.Open(ctx, e.ids["ana"], castHash, 3, allowed); err != nil {
		t.Errorf("a session already allowed stops at once: %v", err)
	} else {
		_ = f.Close()
	}
	e.want(500, "internal", "ana", "POST", "/sessions", body(tv, ""))
}

// The subtitle of a session may be a private copy too, and go on its own.
func TestCastEndsWhenOnlyTheSubtitleIsRevoked(t *testing.T) {
	policy := &drivePolicy{refused: map[int]bool{}, asked: map[driveQuestion]bool{}}
	e := newCastEnv(t, func(c *CastContent) { c.Drive = policy })
	id := e.want(202, "", "ana", "POST", "/sessions", body(e.register("ana"), `,"sidecarIndex":1`))["id"].(string)
	e.until(id, "playing")
	policy.mu.Lock()
	policy.asked = map[driveQuestion]bool{}
	policy.mu.Unlock()
	policy.refuse(1)
	e.until(id, "ended")
	policy.mu.Lock()
	defer policy.mu.Unlock()
	if !policy.asked[driveQuestion{0, false}] || !policy.asked[driveQuestion{1, false}] || policy.asked[driveQuestion{1, true}] {
		t.Errorf("watching asked %v", policy.asked)
	}
}

func (e *castEnv) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.db.ExecContext(e.t.Context(), q, args...); err != nil {
		e.t.Fatal(err)
	}
	if e.api != nil {
		e.api.Access.Invalidate()
	}
}

func (e *castEnv) do(who, method, path, body string) (int, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-Who", who)
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (e *castEnv) want(status int, code, who, method, path, body string) map[string]any {
	e.t.Helper()
	got, out := e.do(who, method, path, body)
	gotCode, _ := out["code"].(string)
	if got != status || gotCode != code {
		e.t.Fatalf("%s %s %s %s: %d %v, want %d %q", who, method, path, body, got, out, status, code)
	}
	return out
}

// register adds the simulated TV for users and returns its id.
func (e *castEnv) register(users ...string) string {
	e.t.Helper()
	ids := []int{}
	for _, u := range users {
		ids = append(ids, e.ids[u])
	}
	raw, _ := json.Marshal(gin.H{"name": " Sala ", "location": e.tv.Location, "users": ids})
	out := e.want(200, "", "root", "POST", "/admin", string(raw))
	if out["name"] != "Sala" || out["host"] != "127.0.0.2" || out["udn"] != "uuid:tv" {
		e.t.Fatalf("registered %v", out)
	}
	return strconv.Itoa(int(out["id"].(float64)))
}

func (e *castEnv) until(id, state string) map[string]any {
	e.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if _, v := e.do("root", "GET", "/sessions/"+id, ""); v["state"] == state {
			return v
		}
	}
	e.t.Fatalf("session never %s", state)
	return nil
}

func (e *castEnv) devices(who string) []any {
	e.t.Helper()
	out := e.want(200, "", who, "GET", "/devices", "")
	return out["devices"].([]any)
}

func body(device, extra string) string {
	return `{"deviceId":` + device + `,"infoHash":"` + strings.ToUpper(castHash) + `"` + extra + `}`
}

func TestCastFromListToStop(t *testing.T) {
	e := newCastEnv(t)
	id := e.register("ana")
	if len(e.devices("bia")) != 0 || len(e.devices("ana")) != 1 || len(e.devices("root")) != 1 {
		t.Fatal("each one sees only the TVs they may use")
	}
	v := e.want(202, "", "ana", "POST", "/sessions", body(id, `,"fileIndex":0,"sidecarIndex":1`))
	sid := v["id"].(string)
	if v["title"] != "film" || v["infoHash"] != castHash {
		t.Fatalf("%v", v)
	}
	e.until(sid, "playing")
	uri := e.tv.Now().URI
	resp, err := e.tv.Fetch(t.Context(), "GET", strings.Replace(uri, "video.mkv", "sub.srt", 1), "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if raw, _ := io.ReadAll(resp.Body); !strings.Contains(string(raw), "00:00:01,000 --> 00:00:02,000\nolá") {
		t.Fatalf("subtitle %q", raw)
	}
	film, err := e.tv.Fetch(t.Context(), "GET", uri, "bytes=3-5")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = film.Body.Close() }()
	if raw, _ := io.ReadAll(film.Body); string(raw) != "345" {
		t.Fatalf("film %q", raw)
	}
	if d := e.devices("ana")[0].(map[string]any); d["busy"] != true || d["session"].(map[string]any)["id"] != sid {
		t.Fatalf("the owner finds the session again: %v", d)
	}
	e.want(409, "busy", "root", "POST", "/sessions", body(id, ""))
	e.want(404, "session", "bia", "GET", "/sessions/"+sid, "")
	e.want(404, "session", "bia", "DELETE", "/sessions/"+sid, "")
	e.want(202, "", "ana", "POST", "/sessions/"+sid+"/command", `{"action":"pause"}`)
	e.until(sid, "paused")
	e.want(400, "command", "ana", "POST", "/sessions/"+sid+"/command", `{"action":"x"}`)
	e.want(400, "bad_request", "ana", "POST", "/sessions/"+sid+"/command", `{"action":"seek","position":-1}`)
	e.want(202, "", "ana", "DELETE", "/sessions/"+sid, "")
	if v := e.until(sid, "ended"); v["reason"] != "stopped_here" {
		t.Fatalf("%v", v)
	}
}

func TestCastStartRefusals(t *testing.T) {
	e := newCastEnv(t)
	id := e.register("ana")
	for _, bad := range []string{"", `{"deviceId":1}`, body(id, `,"fileIndex":-1`), body(id, `,"position":-2`), body(id, `,"position":1e9`),
		body(id, `,"subtitleOffsetMs":1.5`), body(id, `,"subtitleOffsetMs":"1500"`), body(id, `,"subtitleOffsetMs":172800001`), body(id, `,"subtitleOffsetMs":-172800001`)} {
		e.want(400, "bad_request", "ana", "POST", "/sessions", bad)
	}
	e.want(403, "forbidden", "bia", "POST", "/sessions", body(id, ""))
	e.want(403, "forbidden", "", "POST", "/sessions", body(id, ""))
	e.want(403, "forbidden", "root", "POST", "/sessions", body("999", ""))
	e.want(403, "incognito", "ana", "POST", "/sessions?incognito=1", body(id, ""))
	e.want(422, "format", "ana", "POST", "/sessions", body(id, `,"fileIndex":2`))
	e.want(404, "content", "ana", "POST", "/sessions", body(id, `,"fileIndex":9`))
	e.want(404, "content", "root", "POST", "/sessions", body(id, "")) // ana's download is not root's
	for _, sub := range []string{`,"sidecarIndex":0`, `,"sidecarIndex":3`, `,"sidecarIndex":9`, `,"subtitleFileId":"12"`} {
		e.want(422, "subtitle", "ana", "POST", "/sessions", body(id, sub))
	}
	e.exec(`UPDATE users SET status='disabled' WHERE username='ana'`)
	e.want(403, "forbidden", "ana", "POST", "/sessions", body(id, ""))
	if acts := e.tv.Now().Actions; len(acts) != 0 {
		t.Fatalf("a refused start reached the TV: %v", acts)
	}
	_ = e.db.Close()
	e.api.Access.Invalidate()
	e.want(500, "internal", "ana", "POST", "/sessions", body(id, ""))
	e.want(500, "internal", "ana", "GET", "/devices", "")
	e.want(500, "internal", "root", "GET", "/admin", "")
}

func TestCastOpenSubtitles(t *testing.T) {
	e := newCastEnv(t)
	id := e.register("ana")
	var asked string
	answer := "WEBVTT\n\n00:01.000 --> 00:02.000\noi\n"
	var fail error
	e.api.Subtitle = func(fileID string) ([]byte, error) { asked = fileID; return []byte(answer), fail }
	e.want(422, "subtitle", "ana", "POST", "/sessions", body(id, `,"subtitleFileId":"../1"`))
	if asked != "" {
		t.Fatal("an odd id reached the subtitle client")
	}
	fail = errors.New("quota")
	e.want(422, "subtitle", "ana", "POST", "/sessions", body(id, `,"subtitleFileId":"12"`))
	fail, answer = nil, "nada"
	e.want(422, "subtitle", "ana", "POST", "/sessions", body(id, `,"subtitleFileId":"12"`))
	answer = "WEBVTT\n\n00:01.000 --> 00:02.000\noi\n"
	v := e.want(202, "", "ana", "POST", "/sessions", body(id, `,"subtitleFileId":"12"`))
	e.until(v["id"].(string), "playing")
	if asked != "12" || !strings.Contains(e.tv.Now().Metadata, "sub.srt") {
		t.Fatalf("asked %q", asked)
	}
}

func TestCastAdmin(t *testing.T) {
	e := newCastEnv(t)
	id := e.register("ana")
	list := e.want(200, "", "root", "GET", "/admin", "")
	if list["enabled"] != true || len(list["devices"].([]any)) != 1 {
		t.Fatalf("%v", list)
	}
	good := `{"location":"` + e.tv.Location + `","users":[` + strconv.Itoa(e.ids["ana"]) + `]}`
	e.want(409, "duplicate", "root", "POST", "/admin", good)
	e.want(400, "bad_request", "root", "POST", "/admin", `{`)
	e.want(400, "bad_request", "root", "POST", "/admin", `{"name":"`+strings.Repeat("a", maxCastName+1)+`"}`)
	e.want(400, "address", "root", "POST", "/admin", `{"location":"http://8.8.8.8/x"}`)
	e.edit(400, "user", id, `{"location":"`+e.tv.Location+`","users":[4040]}`)
	e.want(400, "bad_request", "root", "PUT", "/admin/x", good)
	e.want(400, "bad_request", "root", "DELETE", "/admin/0", "")
	e.want(404, "device", "root", "PUT", "/admin/999", good)
	e.want(404, "device", "root", "DELETE", "/admin/999", "")

	v := e.want(202, "", "ana", "POST", "/sessions", body(id, ""))
	e.until(v["id"].(string), "playing")
	verify := strings.Replace(good, "{", `{"verify":true,`, 1)
	if out := e.edit(200, "", id, good); out["name"] != "Sala" {
		t.Fatalf("an empty name keeps the one saved: %v", out)
	}
	if out := e.edit(200, "", id, verify); out["name"] != "TV & sala" {
		t.Fatalf("an empty name takes the TV's: %v", out)
	}
	// The admin finds and may stop another user's session, told apart from own.
	if d := e.devices("root")[0].(map[string]any); d["session"].(map[string]any)["id"] != v["id"] || d["mine"] != false {
		t.Fatalf("admin sees %v", d)
	}
	if _, v := e.do("root", "GET", "/sessions/"+v["id"].(string), ""); v["state"] != "playing" {
		t.Fatalf("a rename ended the session: %v", v)
	}
	// Another identity at the address: only an explicit check approves it, and
	// what played there was started on another TV.
	e.tv.Do(func(s *casttest.State) { s.UDN = "uuid:new" })
	if out := e.edit(200, "", id, good); out["udn"] != "uuid:tv" {
		t.Fatalf("a plain save approved another TV: %v", out)
	}
	e.edit(200, "", id, verify)
	if v := e.until(v["id"].(string), "ended"); v["reason"] != "not_allowed" {
		t.Fatalf("%v", v)
	}
	e.tv.Do(func(s *casttest.State) { s.Description = "<root/>" })
	e.edit(422, "not_renderer", id, verify)
	e.tv.Do(func(s *casttest.State) { s.Off = true })
	e.edit(502, "unreachable", id, verify)
	revoked := `{"location":"` + e.tv.Location + `","users":[]}`
	if out := e.edit(200, "", id, revoked); len(out["users"].([]any)) != 0 || len(e.devices("ana")) != 0 {
		t.Fatalf("access is taken away with the TV off: %v", out)
	}
	if code, _ := e.do("root", "DELETE", "/admin/"+id, ""); code != 204 {
		t.Fatalf("delete: %d", code)
	}
}

// A TV may come back on another port: playing on it, or checking it,
// finds it there and saves the new address without touching who may use it.
func TestCastFollowsATVThatMoved(t *testing.T) {
	saved := func(e *castEnv) map[string]any {
		return e.want(200, "", "root", "GET", "/admin", "")["devices"].([]any)[0].(map[string]any)
	}
	for name, find := range map[string]func(e *castEnv, id string){
		"playing": func(e *castEnv, id string) {
			e.until(e.want(202, "", "ana", "POST", "/sessions", body(id, ""))["id"].(string), "playing")
		},
		"checking": func(e *castEnv, id string) {
			e.edit(200, "", id, `{"verify":true,"location":"`+e.tv.Location+`","users":[`+strconv.Itoa(e.ids["ana"])+`]}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newCastEnv(t)
			id := e.register("ana")
			where := e.tv.Move(t)
			find(e, id)
			if d := saved(e); d["location"] != where || d["udn"] != "uuid:tv" || len(d["users"].([]any)) != 1 {
				t.Fatalf("saved %v, the TV is at %s", d, where)
			}
		})
	}
}

// The form was loaded before the TV was found on another port. It leaves out the
// address nobody edited, and the TV may even be off by then.
func TestCastUsersAreSavedAfterTheTVMoved(t *testing.T) {
	e := newCastEnv(t)
	id := e.register("ana")
	where := e.tv.Move(t)
	e.until(e.want(202, "", "ana", "POST", "/sessions", body(id, ""))["id"].(string), "playing")
	e.tv.Do(func(s *casttest.State) { s.Off = true })
	out := e.edit(200, "", id, `{"name":"Quarto","users":[]}`)
	if out["location"] != where || out["name"] != "Quarto" || len(out["users"].([]any)) != 0 {
		t.Fatalf("saved %v, the TV is at %s", out, where)
	}
	e.want(400, "address", "root", "POST", "/admin", `{"users":[]}`)
}

// Somebody takes ana's access away while another administrator's check waits for
// the TV: the check may not give it back.
func TestCastCheckDoesNotUndoAnotherEdit(t *testing.T) {
	e := newCastEnv(t)
	id := e.register("ana")
	var once sync.Once
	e.tv.Do(func(s *casttest.State) {
		s.Described = func() {
			once.Do(func() { e.edit(200, "", id, `{"location":"`+e.tv.Location+`","users":[]}`) })
		}
	})
	e.edit(409, "changed", id, `{"verify":true,"location":"`+e.tv.Location+`","users":[`+strconv.Itoa(e.ids["ana"])+`]}`)
	if len(e.devices("ana")) != 0 {
		t.Fatal("the check gave the access back")
	}
}

// The film goes on being commanded, and stopped, where the check found the TV.
func TestCastCheckTakesTheSessionAlong(t *testing.T) {
	e := newCastEnv(t)
	id := e.register("ana")
	v := e.want(202, "", "ana", "POST", "/sessions", body(id, ""))["id"].(string)
	e.until(v, "playing")
	e.tv.Move(t)
	e.edit(200, "", id, `{"verify":true,"location":"`+e.tv.Location+`","users":[`+strconv.Itoa(e.ids["ana"])+`]}`)
	e.want(202, "", "ana", "POST", "/sessions/"+v+"/command", `{"action":"pause"}`)
	e.until(v, "paused")
	e.want(202, "", "ana", "DELETE", "/sessions/"+v, "")
	for deadline := time.Now().Add(5 * time.Second); e.devices("ana")[0].(map[string]any)["busy"] == true; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the TV stays reserved")
		}
	}
	if s := e.tv.Now(); s.Transport != "STOPPED" {
		t.Fatalf("TV left %s", s.Transport)
	}
}

// The registration passes to another TV while the session on the first one is
// still trying to tell it to stop: checking the new TV must not send it there.
func TestCastOldSessionNeverCommandsTheNewTV(t *testing.T) {
	e := newCastEnv(t)
	id := e.register("ana")
	next := casttest.NewTV(t, "127.0.0.3")
	v := e.want(202, "", "ana", "POST", "/sessions", body(id, ""))["id"].(string)
	e.until(v, "playing")
	e.tv.Do(func(s *casttest.State) { s.Off = true })
	replaced := `{"location":"` + next.Location + `","users":[]`
	e.edit(200, "", id, replaced+`}`)
	e.until(v, "ended")
	e.edit(200, "", id, replaced+`,"verify":true}`)
	time.Sleep(200 * time.Millisecond) // twenty readings
	if got := next.Now().Actions; len(got) != 0 {
		t.Fatalf("the new TV was sent %v", got)
	}
}

// Pages loaded before somebody else's edit, and saved after it.
func TestCastOldPageUndoesNothing(t *testing.T) {
	for name, meanwhile := range map[string]func(e *castEnv, id string){
		"access taken away": func(e *castEnv, id string) {
			e.edit(200, "", id, `{"users":[]}`)
		},
		"TV replaced": func(e *castEnv, id string) {
			next := casttest.NewTV(e.t, "127.0.0.3")
			e.edit(200, "", id, `{"location":"`+next.Location+`","users":[]}`)
		},
	} {
		for _, verify := range []string{"false", "true"} {
			t.Run(name+", verify "+verify, func(t *testing.T) {
				e := newCastEnv(t)
				id := e.register("ana")
				page := `{"name":"Quarto","verify":` + verify + `,"users":[` + strconv.Itoa(e.ids["ana"]) + `]}`
				old := e.read(id, page)
				meanwhile(e, id)
				e.want(409, "changed", "root", "PUT", "/admin/"+id, old)
				e.want(409, "changed", "root", "PUT", "/admin/"+id, page) // a page that knows no versions
				if len(e.devices("ana")) != 0 {
					t.Fatal("the old page gave the access back")
				}
			})
		}
	}
}

// Only the port changed since the page was loaded: that is no conflict.
func TestCastOldPageIsSavedWhenOnlyThePortChanged(t *testing.T) {
	e := newCastEnv(t)
	id := e.register("ana")
	old := e.read(id, `{"users":[]}`)
	where := e.tv.Move(t)
	e.until(e.want(202, "", "ana", "POST", "/sessions", body(id, ""))["id"].(string), "playing")
	out := e.want(200, "", "root", "PUT", "/admin/"+id, old)
	if out["location"] != where || len(out["users"].([]any)) != 0 {
		t.Fatalf("saved %v, the TV is at %s", out, where)
	}
	// The answer's version serves the next edit.
	e.want(200, "", "root", "PUT", "/admin/"+id, `{"version":"`+out["version"].(string)+`","name":"Quarto"}`)
}

func TestCastGrantTakenAwayEndsTheSession(t *testing.T) {
	e := newCastEnv(t)
	id := e.register("ana")
	v := e.want(202, "", "ana", "POST", "/sessions", body(id, ""))
	e.until(v["id"].(string), "playing")
	e.exec(`DELETE FROM cast_device_grants`)
	if v := e.until(v["id"].(string), "ended"); v["reason"] != "not_allowed" {
		t.Fatalf("%v", v)
	}
}

func TestCastOff(t *testing.T) {
	e := &castEnv{t: t, ids: map[string]int{"ana": 2}, roles: map[string]auth.Role{"ana": auth.RoleUser}}
	e.router = castRouter(e, nil)
	for _, path := range []string{"/devices", "/admin"} {
		if out := e.want(200, "", "ana", "GET", path, ""); out["enabled"] != false || len(out["devices"].([]any)) != 0 {
			t.Fatalf("%v", out)
		}
	}
}

func TestTruncateRunes(t *testing.T) {
	if truncateRunes("ação", 3) != "açã" || truncateRunes("a", 3) != "a" {
		t.Fatal("cuts by character")
	}
}

type cancelRecorder struct {
	SubtitleAutoFetcher
	hash string
}

func (r *cancelRecorder) Cancel(hash string) { r.hash = hash }

// An active torrent that nobody downloaded: read through the client, held by a
// lease of the session's own.
func TestCastContentFromTheSwarm(t *testing.T) {
	s := streamer.NewForTesting()
	h, done := s.SeedActiveForTesting("pack", time.Now())
	defer done()
	fetcher := &cancelRecorder{}
	c := CastContent{Streamer: s, Fetcher: fetcher}
	c.Hold(5, h.HexString(), "s1")
	if !s.ViewedBy(h, "u5") {
		t.Fatal("no lease")
	}
	f, err := c.Stat(t.Context(), 5, h.HexString(), 0)
	if err != nil || f.Size != 4 || f.Name != "file.bin" {
		t.Fatalf("%+v %v", f, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	r, err := c.Open(ctx, 5, h.HexString(), 0, cast.File{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if _, err := r.Read(make([]byte, 1)); err == nil {
		t.Fatal("no peer can have answered")
	}
	c.Release(5, h.HexString(), "another")
	if !s.ViewedBy(h, "u5") || fetcher.hash != "" {
		t.Fatal("another session's release took the lease")
	}
	c.Release(5, h.HexString(), "s1")
	if s.ViewedBy(h, "u5") || fetcher.hash != h.HexString() {
		t.Fatal("the last viewer left: lease and subtitle search must go")
	}
	c.Hold(5, "bad", "x")
	c.Release(5, "bad", "x")
	if _, err := c.Stat(t.Context(), 5, "bad", 0); err == nil {
		t.Fatal("bad hash")
	}
	if _, err := c.Open(t.Context(), 5, "bad", 0, cast.File{}); err == nil {
		t.Fatal("bad hash")
	}
	var absent metainfo.Hash
	absent[0] = 1
	if _, err := c.Open(t.Context(), 5, absent.HexString(), 0, cast.File{}); err == nil {
		t.Fatal("inactive torrent")
	}
}

// While nobody can say what the account may play, a session goes on from the
// copy it was allowed, and never moves to another one.
func TestCastStaysOnItsCopyWhenNobodyCanTell(t *testing.T) {
	policy := &drivePolicy{refused: map[int]bool{}, asked: map[driveQuestion]bool{}}
	var e *castEnv
	outages := map[string]func(){
		"no answer about the Drive": func() { policy.err = errors.New("no database") },
		"no answer about the download": func() {
			if err := e.db.Close(); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, fail := range outages {
		t.Run(name, func(t *testing.T) {
			policy.err = nil
			dir := t.TempDir()
			e = newCastEnv(t, func(c *CastContent) { c.Drive, c.Streamer = policy, activeTorrent(t, dir) })
			hash := activeHash(t)
			own := filepath.Join(dir, "own.mkv")
			if err := os.WriteFile(own, []byte("own"), 0o600); err != nil {
				t.Fatal(err)
			}
			read := func(user string, stated cast.File) string {
				f, err := e.api.Content.Open(t.Context(), e.ids[user], hash, 0, stated)
				if err != nil {
					return "refused"
				}
				defer func() { _ = f.Close() }()
				got, err := io.ReadAll(f)
				if err != nil {
					t.Fatal(err)
				}
				return string(got)
			}
			e.exec(`INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status) VALUES($1,$2,0,$3,3,'x','m','completed')`, e.ids["ana"], hash, own)
			state := map[string]cast.File{}
			for _, who := range []string{"ana", "bia"} {
				f, err := e.api.Content.Stat(t.Context(), e.ids[who], hash, 0)
				if err != nil {
					t.Fatal(err)
				}
				state[who] = f
			}
			fail()
			if _, err := e.api.Content.Stat(t.Context(), e.ids["ana"], hash, 0); !errors.Is(err, errCastUnsure) {
				t.Errorf("a new session: %v", err)
			}
			for what, got := range map[string]string{
				"own": read("ana", state["ana"]), "swarm": read("bia", state["bia"]),
				"refused": read("bia", cast.File{Source: "disk:/drive/of/ana.mkv"}), "refused ": read("bia", cast.File{}),
			} {
				if got != strings.TrimSpace(what) {
					t.Errorf("read %q, want %q", got, what)
				}
			}
			if err := os.Remove(own); err != nil { // the torrent has another copy
				t.Fatal(err)
			}
			if got := read("ana", state["ana"]); got != "refused" {
				t.Errorf("read %q after its copy went", got)
			}
		})
	}
}

func activeInfo(t *testing.T) (*metainfo.MetaInfo, string) {
	t.Helper()
	piece := metainfo.HashBytes([]byte("swarm"))
	raw, err := bencode.Marshal(metainfo.Info{Name: "film.mkv", PieceLength: 1 << 14, Length: 5, Pieces: piece[:]})
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: raw}
	return mi, mi.HashInfoBytes().HexString()
}

func activeHash(t *testing.T) string {
	_, hash := activeInfo(t)
	return hash
}

// activeTorrent runs a torrent of one file, already in the cache folder.
func activeTorrent(t *testing.T, dir string) *streamer.Streamer {
	t.Helper()
	mi, hash := activeInfo(t)
	s, err := streamer.NewOfflineForTesting(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	out, err := os.Create(filepath.Join(dir, ".metainfo", hash+".torrent"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	if err := mi.Write(out); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "film.mkv"), []byte("swarm"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnsureActive(t.Context(), "magnet:?xt=urn:btih:"+hash); err != nil {
		t.Fatal(err)
	}
	if err := s.RecheckAllFiles(t.Context(), metainfo.NewHashFromHex(hash)); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDeviceAdminCastList(t *testing.T) {
	db := dbtest.NewFailRowsDBQueries(t, dbtest.QueryResult{Match: "FROM cast_devices", Rows: [][]any{{1, "other TV", "", "a", ""}, {2, "my TV", "", "b", ""}}},
		dbtest.QueryResult{Match: "FROM cast_device_grants", Rows: [][]any{{2, 7}}})
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/", nil)
	c.Set("auth.claims", &auth.Claims{UserID: 7, Role: auth.RoleAdmin, AMR: auth.AMRDevice})
	CastDevices(&Cast{Store: cast.NewStore(db.DB), Manager: &cast.Manager{}})(c)
	if w.Code != 200 || strings.Contains(w.Body.String(), "other TV") || !strings.Contains(w.Body.String(), "my TV") {
		t.Fatal(w.Body.String())
	}
}

func TestCastSubtitleOffset(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra string
		want  string
	}{
		{"zero", `,"sidecarIndex":1`, "00:00:01,000 --> 00:00:02,000"},
		{"delay", `,"sidecarIndex":1,"subtitleOffsetMs":1500`, "00:00:02,500 --> 00:00:03,500"},
		{"advance", `,"sidecarIndex":1,"subtitleOffsetMs":-1500`, "00:00:00,000 --> 00:00:00,500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newCastEnv(t)
			id := e.register("ana")
			sid := e.want(202, "", "ana", "POST", "/sessions", body(id, tc.extra))["id"].(string)
			e.until(sid, "playing")
			resp, err := e.tv.Fetch(t.Context(), "GET", strings.Replace(e.tv.Now().URI, "video.mkv", "sub.srt", 1), "")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			raw, _ := io.ReadAll(resp.Body)
			if !strings.Contains(string(raw), tc.want) {
				t.Fatalf("subtitle %q, want %q", raw, tc.want)
			}
		})
	}
}

func TestCastOpenSubtitlesOffset(t *testing.T) {
	e := newCastEnv(t)
	id := e.register("ana")
	e.api.Subtitle = func(string) ([]byte, error) {
		return []byte("WEBVTT\n\n00:01.000 --> 00:02.000\noi\n"), nil
	}
	sid := e.want(202, "", "ana", "POST", "/sessions", body(id, `,"subtitleFileId":"12","subtitleOffsetMs":-1500`))["id"].(string)
	e.until(sid, "playing")
	resp, err := e.tv.Fetch(t.Context(), "GET", strings.Replace(e.tv.Now().URI, "video.mkv", "sub.srt", 1), "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(raw), "00:00:00,000 --> 00:00:00,500") {
		t.Fatalf("subtitle %q", raw)
	}
}

func TestCastOffsetThatRemovesEveryCueStartsWithoutSubtitle(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra string
		setup func(*Cast)
	}{
		{"sidecar", `,"sidecarIndex":1,"subtitleOffsetMs":-3000`, nil},
		{"open subtitles", `,"subtitleFileId":"12","subtitleOffsetMs":-1500`, func(h *Cast) {
			h.Subtitle = func(string) ([]byte, error) {
				return []byte("WEBVTT\n\n00:00:00.200 --> 00:00:00.800\nantes\n"), nil
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newCastEnv(t)
			if tc.setup != nil {
				tc.setup(e.api)
			}
			id := e.register("ana")
			v := e.want(202, "", "ana", "POST", "/sessions", body(id, tc.extra))
			if v["notice"] != cast.NoticeSubtitleOffset {
				t.Fatalf("notice %v, want %q", v["notice"], cast.NoticeSubtitleOffset)
			}
			e.until(v["id"].(string), "playing")
			if strings.Contains(e.tv.Now().Metadata, "sub.srt") {
				t.Fatalf("the TV was given a subtitle: %s", e.tv.Now().Metadata)
			}
		})
	}
	e := newCastEnv(t)
	id := e.register("ana")
	e.want(422, "subtitle", "ana", "POST", "/sessions", body(id, `,"sidecarIndex":3,"subtitleOffsetMs":-3000`))
}
