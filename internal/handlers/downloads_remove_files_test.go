package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloadpurge"
	"github.com/lgldsilva/jackui/internal/downloads"
	localhandlers "github.com/lgldsilva/jackui/internal/handlers/local"
	lb "github.com/lgldsilva/jackui/internal/local"
)

// fakePurger answers once release is closed (nil: at once).
type fakePurger struct {
	release chan struct{}
	calls   chan []int
	err     error
	panics  bool
}

func (f *fakePurger) RemoveOwned(req downloadpurge.Request) (downloadpurge.Report, error) {
	owner, ids := req.Owner, req.IDs
	if f.calls != nil {
		f.calls <- append([]int{owner}, ids...)
	}
	if f.release != nil {
		<-f.release
	}
	if f.panics {
		panic("boom")
	}
	return downloadpurge.Report{Deleted: len(ids), Total: len(ids)}, f.err
}

func removalRouter(store *downloads.Store, rm *Removals, claims *auth.Claims) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(claimsMW(claims), auth.GuestRestrict())
	r.POST("/api/downloads/batch/delete", DownloadsBatchDelete(store, nil, rm))
	r.GET("/api/downloads/removals/:id", rm.Status())
	return r
}

func removalUser(id int) *auth.Claims { return &auth.Claims{UserID: id, Role: auth.RoleUser} }

func send(t *testing.T, r http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	out := map[string]any{}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: %d %q", method, path, w.Code, w.Body.String())
	}
	return w.Code, out
}

func shortWait(t *testing.T) {
	old := removalWait
	removalWait = 20 * time.Millisecond
	t.Cleanup(func() { removalWait = old })
}

const deletePath = "/api/downloads/batch/delete"

func TestRemoveFiles_OnlyWhenAsked(t *testing.T) {
	store, dir := newDownloadsStore(t), t.TempDir()
	rm := NewRemovals(downloadpurge.New(downloadpurge.Config{Store: store, DownloadDir: dir}), RemovalMounts{})
	add := func(owner int, name string) (string, string) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("payload"), 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := store.Create(t.Context(), downloads.Download{UserID: owner, InfoHash: strings.Repeat(name[:1], 40), FilePath: path, Magnet: "m"})
		if err == nil {
			err = store.SetStatus(t.Context(), owner, d.ID, downloads.StatusCompleted)
		}
		if err != nil {
			t.Fatal(err)
		}
		return path, strconv.Itoa(d.ID)
	}
	there := func(p string) bool { _, err := os.Stat(p); return err == nil }
	a, idA := add(5, "a.mkv")
	b, idB := add(5, "b.mkv")
	c, idC := add(7, "c.mkv")
	r := removalRouter(store, rm, &auth.Claims{UserID: 5, Role: auth.RoleAdmin})

	code, out := send(t, r, "POST", deletePath, `{"ids":[`+idA+`]}`)
	if code != http.StatusOK || !there(a) || out["torrents"] != nil || out["deleted"] != 1.0 {
		t.Errorf("without the flag: %d %v, file there = %v", code, out, there(a))
	}
	// Not even an admin deletes the files of another user's download.
	code, out = send(t, r, "POST", deletePath, `{"ids":[`+idB+`,`+idC+`],"deleteFiles":true}`)
	if code != http.StatusOK || there(b) || !there(c) || out["done"] != true || out["deleted"] != 1.0 || len(out["skipped"].([]any)) != 1 {
		t.Errorf("with the flag: %d %v", code, out)
	}
	if raw, _ := json.Marshal(out); strings.Contains(string(raw), dir) {
		t.Errorf("the answer names a server path: %s", raw)
	}
}

func TestRemoveFiles_GuestsAreRefused(t *testing.T) {
	p := &fakePurger{calls: make(chan []int, 1)}
	code, _ := send(t, removalRouter(nil, NewRemovals(p, RemovalMounts{}), &auth.Claims{UserID: 5, Role: auth.RoleGuest}), "POST", deletePath, `{"ids":[1],"deleteFiles":true}`)
	if code != http.StatusForbidden || len(p.calls) != 0 {
		t.Errorf("guest: %d, calls %d", code, len(p.calls))
	}
}

func TestRemoveFiles_LongRemovalIsPolledByItsOwner(t *testing.T) {
	shortWait(t)
	p := &fakePurger{release: make(chan struct{}), calls: make(chan []int, 1)}
	rm := NewRemovals(p, RemovalMounts{})
	mine, theirs := removalRouter(nil, rm, removalUser(5)), removalRouter(nil, rm, removalUser(6))
	code, out := send(t, mine, "POST", deletePath, `{"ids":[1,2],"deleteFiles":true}`)
	if code != http.StatusAccepted || out["done"] != false {
		t.Fatalf("start: %d %v", code, out)
	}
	if got := <-p.calls; len(got) != 3 || got[0] != 5 {
		t.Errorf("purger called with %v", got)
	}
	poll := "/api/downloads/removals/" + out["removal"].(string)
	if code, out = send(t, mine, "GET", poll, ""); code != http.StatusAccepted || out["done"] != false {
		t.Errorf("still running: %d %v", code, out)
	}
	if code, _ = send(t, theirs, "GET", poll, ""); code != http.StatusNotFound {
		t.Errorf("another user: %d", code)
	}
	close(p.release)
	removalWait = time.Minute
	if code, out = send(t, mine, "GET", poll, ""); code != http.StatusOK || out["done"] != true || out["deleted"] != 2.0 {
		t.Errorf("done: %d %v", code, out)
	}
}

func TestRemoveFiles_FailuresAreNotReportedAsDeleted(t *testing.T) {
	for name, tc := range map[string]struct {
		purger filePurger
		body   string
		code   int
		text   string
	}{
		"nothing could be read": {&fakePurger{err: errors.New("pq: /secret")}, `{"ids":[1],"deleteFiles":true}`, http.StatusInternalServerError, "nothing was removed"},
		"stopped midway":        {&fakePurger{panics: true}, `{"ids":[1],"deleteFiles":true}`, http.StatusInternalServerError, "stopped before the end"},
		"no ids":                {&fakePurger{}, `{"ids":[],"deleteFiles":true}`, http.StatusBadRequest, "ids is required"},
		"not available here":    {nil, `{"ids":[1],"deleteFiles":true}`, http.StatusServiceUnavailable, "not available"},
	} {
		t.Run(name, func(t *testing.T) {
			code, out := send(t, removalRouter(nil, NewRemovals(tc.purger, RemovalMounts{}), removalUser(5)), "POST", deletePath, tc.body)
			msg, _ := out["error"].(string)
			if code != tc.code || !strings.Contains(msg, tc.text) || strings.Contains(msg, "secret") {
				t.Errorf("%d %v", code, out)
			}
		})
	}
}

func TestRemoveFiles_BoundsAndForgets(t *testing.T) {
	shortWait(t)
	p := &fakePurger{release: make(chan struct{})}
	rm := NewRemovals(p, RemovalMounts{})
	var later atomic.Int64
	rm.now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
	r := removalRouter(nil, rm, removalUser(5))
	body := `{"ids":[1],"deleteFiles":true}`
	_, first := send(t, r, "POST", deletePath, body)
	for range maxRemovals - 1 {
		send(t, r, "POST", deletePath, body)
	}
	if code, _ := send(t, r, "POST", deletePath, body); code != http.StatusServiceUnavailable {
		t.Errorf("over the bound: %d", code)
	}
	close(p.release)
	removalWait = time.Minute
	poll := "/api/downloads/removals/" + first["removal"].(string)
	if code, _ := send(t, r, "GET", poll, ""); code != http.StatusOK {
		t.Errorf("finished: %d", code)
	}
	later.Store(int64(removalKept + time.Second))
	if code, _ := send(t, r, "POST", deletePath, body); code != http.StatusOK {
		t.Errorf("after the others finished: %d", code)
	}
	if code, _ := send(t, r, "GET", poll, ""); code != http.StatusNotFound {
		t.Errorf("an old one must be forgotten: %d", code)
	}
}

func TestRemoveFiles_ClientGone(t *testing.T) {
	p := &fakePurger{release: make(chan struct{})}
	defer close(p.release)
	w := serveGone(DownloadsBatchDelete(nil, nil, NewRemovals(p, RemovalMounts{})), "POST", "/b", "/b", `{"ids":[1],"deleteFiles":true}`)
	if w.Body.Len() != 0 {
		t.Errorf("answered a client that left: %s", w.Body.String())
	}
}

func TestRemoveDownloads_WholeTorrent(t *testing.T) {
	store := newDownloadsStore(t)
	add := func(owner int, hash string, index int) int {
		d, err := store.Create(t.Context(), downloads.Download{UserID: owner, InfoHash: strings.Repeat(hash, 40), FileIndex: index, Magnet: "m"})
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	first, second, theirs, other := add(5, "a", 0), add(5, "a", 1), add(7, "a", 0), add(5, "b", 0)
	left := func() (ids []int) {
		all, err := store.ListAllStrict(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range all {
			ids = append(ids, d.ID)
		}
		slices.Sort(ids)
		return ids
	}
	r := removalRouter(store, nil, &auth.Claims{UserID: 5, Role: auth.RoleAdmin})
	code, out := send(t, r, "POST", deletePath, fmt.Sprintf(`{"ids":[%d,%d],"wholeTorrent":true}`, first, theirs))
	if code != http.StatusOK || out["deleted"] != 2.0 || !slices.Equal(left(), []int{theirs, other}) {
		t.Errorf("whole torrent: %d %v, left %v (second was %d)", code, out, left(), second)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", deletePath, strings.NewReader(fmt.Sprintf(`{"ids":[%d],"wholeTorrent":true}`, other))))
	if w.Code != http.StatusInternalServerError || len(left()) != 2 {
		t.Errorf("rows unreadable: %d, left %v", w.Code, left())
	}
}

// From the request to the disk, with the Local page's own rule.
func TestRemoveFiles_InAMountOfTheCaller(t *testing.T) {
	store, base := newDownloadsStore(t), t.TempDir()
	browser := lb.NewBrowser([]config.ExternalMount{{Name: "Meus downloads", Path: filepath.Join(base, "mine"), UserSubpath: true}, {Name: "NAS", Path: filepath.Join(base, "nas")}})
	changed := 0
	rm := NewRemovals(downloadpurge.New(downloadpurge.Config{Store: store, DownloadDir: filepath.Join(base, "dl")}), RemovalMounts{
		Rule:    func(c *gin.Context) downloadpurge.Mounts { return localhandlers.NewDeleteRule(c, browser, nil) },
		Changed: func() { changed++ },
	})
	r := removalRouter(store, rm, &auth.Claims{UserID: 5, Username: "ana", Role: auth.RoleUser})
	for i, tc := range []struct {
		folder string
		gone   bool
	}{{"mine/ana/Pack", true}, {"mine/bia/Pack", false}, {"nas/Pack", false}} {
		path, hash := filepath.Join(base, tc.folder, "film.mkv"), strings.Repeat(strconv.Itoa(i), 40)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("payload"), 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := store.Create(t.Context(), downloads.Download{UserID: 5, InfoHash: hash, FilePath: path, Magnet: "m"})
		if err == nil {
			err = errors.Join(store.SetCompletionDest(t.Context(), 5, d.ID, filepath.Dir(path)), store.SetStatus(t.Context(), 5, d.ID, downloads.StatusCompleted))
		}
		if err != nil {
			t.Fatal(err)
		}
		before := changed
		code, out := send(t, r, "POST", deletePath, fmt.Sprintf(`{"ids":[%d],"deleteFiles":true}`, d.ID))
		_, err = os.Stat(path)
		if code != http.StatusOK || os.IsNotExist(err) != tc.gone || (changed > before) != tc.gone {
			t.Errorf("%s: %d %v, on disk: %v, told %d times", tc.folder, code, out, err == nil, changed-before)
		}
		if raw, _ := json.Marshal(out); strings.Contains(string(raw), base) || strings.Contains(string(raw), "outside_roots") == tc.gone {
			t.Errorf("%s: %s", tc.folder, raw)
		}
	}
}
