package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/events"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// End to end with the policy ACTIVE: the real router (authentication, the
// access policy, the legacy guards, the handlers) behind a real socket, real
// accounts and tokens, and the policy switched on through its own admin
// route. The torrent client is the offline test one: nothing reaches the
// network.

const (
	e2eHeld  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	e2eOther = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	e2eThird = "cccccccccccccccccccccccccccccccccccccccc"
)

type activeEnv struct {
	deps    *appDeps
	url     string
	ids     map[string]int
	tokens  map[string]string
	common  string
	private string
}

func newActiveEnv(t *testing.T, mutate ...func(*appDeps)) *activeEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	deps := authedDeps(t)
	e := &activeEnv{deps: deps, ids: map[string]int{}, tokens: map[string]string{}, common: t.TempDir(), private: t.TempDir()}
	deps.cfg.External.Mounts = []config.ExternalMount{{Name: "Common", Path: e.common}, {Name: "Private", Path: e.private, UserSubpath: true}}
	deps.cfg.Stream.DownloadDir = t.TempDir()
	deps.cfg.Stream.SharedDir = t.TempDir()
	deps.localBrowser = local.NewBrowser(deps.cfg.External.Mounts)
	deps.eventHub = events.NewHub()
	deps.access = access.New(deps.db, deps.localBrowser)
	deps.access.DownloadDir = deps.cfg.Stream.DownloadDir
	var err error
	if deps.libraryStore, err = library.New(deps.db); err != nil {
		t.Fatal(err)
	}
	if deps.downloadsStore, err = downloads.New(deps.db); err != nil {
		t.Fatal(err)
	}
	deps.promoteDests = buildPromoteDests(deps.cfg)
	deps.transferTracker = transfer.New(1)
	if deps.pendingTransfers, err = transfer.OpenStore(deps.db); err != nil {
		t.Fatal(err)
	}
	deps.destinations = newDestinationService(deps)
	for name, role := range map[string]auth.Role{"root": auth.RoleAdmin, "ana": auth.RoleUser, "bia": auth.RoleUser, "caio": auth.RoleUser, "visita": auth.RoleGuest} {
		id, err := deps.authStore.CreateUser(t.Context(), name, "pw-123456789", role)
		if err != nil {
			t.Fatal(err)
		}
		tok, _, err := deps.tokenMgr.SignAccess(&auth.User{ID: id, Username: name, Role: role})
		if err != nil {
			t.Fatal(err)
		}
		e.ids[name], e.tokens[name] = id, tok
	}
	if err := os.MkdirAll(filepath.Join(e.private, "ana", "Films"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, m := range mutate {
		m(deps)
	}
	srv := httptest.NewServer(setupRouter(deps))
	t.Cleanup(srv.Close)
	e.url = srv.URL
	return e
}

// call is one request: who asks, and what.
type call struct{ who, method, path, body string }

// do sends one request and returns the status and the body.
func (e *activeEnv) do(t *testing.T, c call) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), c.method, e.url+c.path, strings.NewReader(c.body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+e.tokens[c.who])
	if c.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func (e *activeEnv) want(t *testing.T, c call, status int) string {
	t.Helper()
	got, raw := e.do(t, c)
	if got != status {
		t.Fatalf("%s %s %s: status %d, want %d (%s)", c.who, c.method, c.path, got, status, raw)
	}
	return raw
}

func (e *activeEnv) activate(t *testing.T) {
	t.Helper()
	var preview struct {
		Digest string `json:"digest"`
	}
	raw := e.want(t, call{"root", "GET", "/api/admin/permissions/preview", ""}, 200)
	if err := json.Unmarshal([]byte(raw), &preview); err != nil || preview.Digest == "" {
		t.Fatalf("preview: %v", err)
	}
	e.want(t, call{"root", "POST", "/api/admin/permissions/activate", `{"digest":"` + preview.Digest + `"}`}, 200)
}

// The subtests run in order on one server and one policy, as a session would:
// the last one disables ana, so nothing that needs her may follow it.
func TestActivePolicyEndToEnd(t *testing.T) {
	e := newActiveEnv(t)
	ctx := context.Background()
	if _, err := e.deps.db.ExecContext(ctx, `INSERT INTO library(user_id, info_hash, magnet, name) VALUES($1,$2,'magnet:?xt=urn:btih:x','held')`, e.ids["visita"], e2eHeld); err != nil {
		t.Fatal(err)
	}
	play := func(t *testing.T, hash string) int {
		code, _ := e.do(t, call{"visita", "GET", "/api/stream/info/" + hash, ""})
		return code
	}
	// Before activation nothing below is refused by the policy.
	if play(t, e2eOther) == http.StatusForbidden {
		t.Fatal("inactive policy: a guest was refused a torrent route")
	}
	e.activate(t)

	t.Run("a guest reaches only the torrents of its own collection", func(t *testing.T) {
		if code := play(t, e2eOther); code != http.StatusForbidden {
			t.Errorf("torrent outside the collection: %d, want 403", code)
		}
		if play(t, e2eHeld) == http.StatusForbidden {
			t.Error("torrent of the guest's own library refused")
		}
		e.want(t, call{"visita", "PUT", "/api/library/progress", `{"infoHash":"` + e2eOther + `","position":5,"duration":100}`}, 403)
		e.want(t, call{"visita", "PUT", "/api/library/progress", `{"infoHash":"` + e2eHeld + `","position":5,"duration":100}`}, 200)
		if code := play(t, e2eOther); code != http.StatusForbidden {
			t.Errorf("after the refused heartbeat the torrent is still outside: %d, want 403", code)
		}
		if code, _ := e.do(t, call{"ana", "GET", "/api/stream/info/" + e2eOther, ""}); code == http.StatusForbidden {
			t.Error("an account that may add torrents was limited to its collection")
		}
	})

	t.Run("a share names a folder, never the personal root", func(t *testing.T) {
		browse := call{"ana", "GET", "/api/downloads/dest/browse?base=" + url.QueryEscape(filepath.Join(e.private, "ana")), ""}
		e.want(t, browse, 200)
		// Once ana shares a folder (below) she must still browse her own.
		defer e.want(t, browse, 200)
		e.want(t, call{"ana", "POST", "/api/shares", `{"mount":"Private","path":"","username":"visita","actions":["list","play"]}`}, 400)
		e.want(t, call{"ana", "POST", "/api/shares", `{"mount":"Private","path":"Films","username":"visita","actions":["list","play"]}`}, 200)
	})

	t.Run("download destinations are the ones the worker accepts", func(t *testing.T) {
		own := filepath.Join(e.private, "ana")
		var offered []struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(e.want(t, call{"ana", "GET", "/api/downloads/destinations", ""}, 200)), &offered); err != nil {
			t.Fatal(err)
		}
		if len(offered) != 1 || offered[0].Path != own {
			t.Errorf("offered %+v, want only the personal root %s", offered, own)
		}
		create := func(base string) string {
			return fmt.Sprintf(`{"infoHash":%q,"magnet":"magnet:?xt=urn:btih:%s","name":"x","fileIndex":0,"destBase":%q}`, e2eOther, e2eOther, base)
		}
		e.want(t, call{"ana", "POST", "/api/downloads", create(e.common)}, 403)
		if code, raw := e.do(t, call{"ana", "POST", "/api/downloads", create(own)}); code >= 300 {
			t.Errorf("own root: %d (%s)", code, raw)
		}
		// No destination chosen: the default folder, not yet on disk, is the
		// account's own and stays accepted.
		byDefault := fmt.Sprintf(`{"infoHash":%q,"magnet":"magnet:?xt=urn:btih:%s","name":"y","fileIndex":0}`, e2eHeld, e2eHeld)
		if code, raw := e.do(t, call{"ana", "POST", "/api/downloads", byDefault}); code >= 300 {
			t.Errorf("default destination: %d (%s)", code, raw)
		}
	})

	t.Run("a watchlist adds nothing its owner could not add", func(t *testing.T) {
		// bia keeps her lists but may neither add torrents nor queue downloads.
		limits := map[string]bool{access.Stream: false, access.Downloads: false}
		if _, err := e.deps.access.SetOverrides(ctx, e.ids["root"], e.ids["bia"], limits, 0); err != nil {
			t.Fatal(err)
		}
		queue := watchlistEnqueuer(e.deps)
		hit := func(who string) error {
			_, err := queue.EnqueueMagnet(ctx, e.ids[who], e2eThird, "hit", "magnet:?xt=urn:btih:"+e2eThird, "")
			return err
		}
		if err := hit("bia"); !errors.Is(err, errAutoDownloadRefused) {
			t.Fatalf("watchlist hit queued for bia: %v", err)
		}
		if code, _ := e.do(t, call{"bia", "GET", "/api/stream/info/" + e2eThird, ""}); code != http.StatusForbidden {
			t.Errorf("bia reached the torrent her watchlist found: %d, want 403", code)
		}
		if err := hit("ana"); err != nil {
			t.Errorf("watchlist hit refused for ana: %v", err)
		}
	})

	t.Run("a queued promotion is asked about again when it starts", func(t *testing.T) {
		promote := func(name string) (src, dst string) {
			src = filepath.Join(e.private, "caio", name)
			if err := os.MkdirAll(filepath.Dir(src), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(src, []byte(name), 0o600); err != nil {
				t.Fatal(err)
			}
			d, err := e.deps.downloadsStore.Create(ctx, downloads.Download{UserID: e.ids["caio"], InfoHash: e2eThird, FileIndex: len(name), Name: name, Magnet: "magnet:?xt=urn:btih:" + e2eThird, FilePath: src})
			if err != nil {
				t.Fatal(err)
			}
			if err := e.deps.downloadsStore.SetStatus(ctx, e.ids["caio"], d.ID, downloads.StatusCompleted); err != nil {
				t.Fatal(err)
			}
			e.want(t, call{"caio", "POST", fmt.Sprintf("/api/downloads/%d/promote", d.ID), `{}`}, 200)
			return src, filepath.Join(e.deps.cfg.Stream.SharedDir, name)
		}
		drain := func() {
			wait, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if !e.deps.transferTracker.WaitIdle(wait) {
				t.Fatal("the transfer queue did not drain")
			}
		}
		if _, dst := promote("allowed.mkv"); true {
			drain()
			if _, err := os.Stat(dst); err != nil {
				t.Fatalf("an allowed promotion did not run: %v", err)
			}
		}
		gate, holding := make(chan struct{}), make(chan struct{})
		e.deps.transferTracker.Submit("ahead", "test", 1, 1, func(j *transfer.Job) { close(holding); <-gate; j.Done() })
		<-holding // the promotion below really waits
		src, dst := promote("queued.mkv")
		if _, err := e.deps.access.SetOverrides(ctx, e.ids["root"], e.ids["caio"], map[string]bool{access.Downloads: false}, 0); err != nil {
			t.Fatal(err)
		}
		close(gate)
		drain()
		if _, err := os.Stat(src); err != nil {
			t.Errorf("the source must stay where it is: %v", err)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Error("the file was moved after the permission went away")
		}
		if l, err := e.deps.pendingTransfers.List(ctx); err != nil || len(l) != 1 {
			t.Errorf("pending entries = %d (%v), want the refused one kept", len(l), err)
		}
	})

	t.Run("an event stream ends when the account is cut off", func(t *testing.T) {
		req, _ := http.NewRequestWithContext(t.Context(), "GET", e.url+"/api/events", nil)
		req.Header.Set("Authorization", "Bearer "+e.tokens["ana"])
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("subscribe: %v, %v", err, resp)
		}
		defer func() { _ = resp.Body.Close() }()
		lines := bufio.NewReader(resp.Body)
		if first, err := lines.ReadString('\n'); err != nil || !strings.Contains(first, "connected") {
			t.Fatalf("first line %q, %v", first, err)
		}
		if err := e.deps.authStore.SetStatus(ctx, e.ids["ana"], auth.StatusDisabled); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2100 * time.Millisecond) // past the recheck interval
		e.deps.eventHub.PublishUser(e.ids["ana"], "downloads", map[string]int{"n": 1})
		closed := make(chan string, 1)
		go func() {
			rest, _ := io.ReadAll(lines)
			closed <- string(rest)
		}()
		select {
		case rest := <-closed:
			if strings.Contains(rest, "event:") {
				t.Errorf("an event reached a disabled account: %q", rest)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the connection stayed open after the account was disabled")
		}
	})
}
