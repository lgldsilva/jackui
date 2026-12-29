package handlers

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // BitTorrent v1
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

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloadpurge"
	"github.com/lgldsilva/jackui/internal/downloads"
	localhandlers "github.com/lgldsilva/jackui/internal/handlers/local"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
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
	r.POST("/api/downloads/removals/preview", DownloadsRemovalPreview(store))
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
	srv := metainfoServer(t)
	rm := NewRemovals(downloadpurge.New(downloadpurge.Config{Store: store, Streamer: srv, DownloadDir: dir}), RemovalMounts{})
	add := func(owner int, name string) (string, string) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("payload"), 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := store.Create(t.Context(), downloads.Download{UserID: owner, InfoHash: cacheFilm(t, srv, name), FilePath: path, Magnet: "m"})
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
	code, out = send(t, r, "POST", deletePath, `{"ids":[`+idB+`,`+idC+`],"deleteFiles":true,"selection":"`+selectionOf(t, r, idB, idC)+`"}`)
	if code != http.StatusOK || there(b) || !there(c) || out["done"] != true || out["deleted"] != 1.0 || len(out["skipped"].([]any)) != 1 {
		t.Errorf("with the flag: %d %v", code, out)
	}
	if raw, _ := json.Marshal(out); strings.Contains(string(raw), dir) {
		t.Errorf("the answer names a server path: %s", raw)
	}
}

func TestRemoveFiles_GuestsAreRefused(t *testing.T) {
	p := &fakePurger{calls: make(chan []int, 1)}
	code, _ := send(t, removalRouter(nil, NewRemovals(p, RemovalMounts{}), &auth.Claims{UserID: 5, Role: auth.RoleGuest}), "POST", deletePath, `{"ids":[1],"deleteFiles":true,"selection":"sel"}`)
	if code != http.StatusForbidden || len(p.calls) != 0 {
		t.Errorf("guest: %d, calls %d", code, len(p.calls))
	}
}

func TestRemoveFiles_LongRemovalIsPolledByItsOwner(t *testing.T) {
	shortWait(t)
	p := &fakePurger{release: make(chan struct{}), calls: make(chan []int, 1)}
	rm := NewRemovals(p, RemovalMounts{})
	mine, theirs := removalRouter(nil, rm, removalUser(5)), removalRouter(nil, rm, removalUser(6))
	code, out := send(t, mine, "POST", deletePath, `{"ids":[1,2],"deleteFiles":true,"selection":"sel"}`)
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
		"nothing could be read": {&fakePurger{err: errors.New("pq: /secret")}, `{"ids":[1],"deleteFiles":true,"selection":"sel"}`, http.StatusInternalServerError, "no file was deleted"},
		"changed since":         {&fakePurger{err: downloadpurge.ErrSelectionChanged}, `{"ids":[1],"deleteFiles":true,"selection":"sel"}`, http.StatusConflict, "nothing was removed"},
		"stopped midway":        {&fakePurger{panics: true}, `{"ids":[1],"deleteFiles":true,"selection":"sel"}`, http.StatusInternalServerError, "stopped before the end"},
		"no ids":                {&fakePurger{}, `{"ids":[],"deleteFiles":true,"selection":"sel"}`, http.StatusBadRequest, "ids is required"},
		"not confirmed":         {&fakePurger{}, `{"ids":[1],"deleteFiles":true}`, http.StatusBadRequest, "selection is required"},
		"not available here":    {nil, `{"ids":[1],"deleteFiles":true,"selection":"sel"}`, http.StatusServiceUnavailable, "not available"},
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
	body := `{"ids":[1],"deleteFiles":true,"selection":"sel"}`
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
	if code, _ := send(t, r, "GET", poll, ""); code != http.StatusNotFound {
		t.Errorf("kept past its time: %d", code)
	}
	if code, _ := send(t, r, "POST", deletePath, body); code != http.StatusOK {
		t.Errorf("after the others finished: %d", code)
	}
}

// selectionOf is the server's word on what removing these rows takes.
func selectionOf(t *testing.T, r http.Handler, ids ...string) string {
	t.Helper()
	_, out := send(t, r, "POST", "/api/downloads/removals/preview", `{"ids":[`+strings.Join(ids, ",")+`]}`)
	return out["selection"].(string)
}

func metainfoServer(t *testing.T) *streamer.Streamer {
	t.Helper()
	srv, err := streamer.NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	return srv
}

// cacheFilm caches the metainfo of a torrent of one file holding "payload".
func cacheFilm(t *testing.T, srv *streamer.Streamer, name string) string {
	t.Helper()
	sum := sha1.Sum([]byte("payload")) //nolint:gosec // BitTorrent v1
	raw, err := bencode.Marshal(metainfo.Info{Name: name, Length: 7, PieceLength: 7, Pieces: sum[:]})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: raw}).Write(&buf); err != nil {
		t.Fatal(err)
	}
	hash, _, err := srv.ImportTorrentBytes(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

// One removal held up by its disk leaves room for another; the third waits, and is
// refused when the server stops, with every row in place.
func TestRemoveFiles_SlowOnesAndStop(t *testing.T) {
	shortWait(t)
	p := &fakePurger{release: make(chan struct{}), calls: make(chan []int, removalsAtOnce+1)}
	rm := NewRemovals(p, RemovalMounts{})
	r := removalRouter(nil, rm, removalUser(5))
	var last map[string]any
	for range removalsAtOnce {
		_, last = send(t, r, "POST", deletePath, `{"ids":[1],"deleteFiles":true,"selection":"sel"}`)
		<-p.calls
	}
	_, waiting := send(t, r, "POST", deletePath, `{"ids":[1],"deleteFiles":true,"selection":"sel"}`)
	rm.Stop(10 * time.Millisecond) // some still run
	if code, _ := send(t, r, "POST", deletePath, `{"ids":[1],"deleteFiles":true,"selection":"sel"}`); code != http.StatusServiceUnavailable {
		t.Errorf("started while stopping: %d", code)
	}
	close(p.release)
	rm.Stop(time.Minute)
	if len(p.calls) != 0 {
		t.Error("the waiting removal ran")
	}
	if code, out := send(t, r, "GET", "/api/downloads/removals/"+waiting["removal"].(string), ""); code != http.StatusServiceUnavailable || out["done"] != true || out["error"] == nil {
		t.Errorf("waiting: %d %v", code, out)
	}
	if code, out := send(t, r, "GET", "/api/downloads/removals/"+last["removal"].(string), ""); code != http.StatusOK || out["done"] != true {
		t.Errorf("running: %d %v", code, out)
	}
}

// The preview is of the whole torrents, and a removal confirmed on another one
// removes nothing.
func TestRemovalPreview(t *testing.T) {
	store, dir := newDownloadsStore(t), t.TempDir()
	add := func(owner int, hash string, index int) int {
		d, err := store.Create(t.Context(), downloads.Download{UserID: owner, InfoHash: strings.Repeat(hash, 40), FileIndex: index, FileSize: 10, Magnet: "m"})
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	first, theirs := add(5, "a", 0), add(6, "a", 0)
	add(5, "a", 1)
	rm := NewRemovals(downloadpurge.New(downloadpurge.Config{Store: store, DownloadDir: dir}), RemovalMounts{})
	r := removalRouter(store, rm, &auth.Claims{UserID: 5, Role: auth.RoleAdmin})
	const path = "/api/downloads/removals/preview"
	ids := fmt.Sprintf(`"ids":[%d,%d]`, first, theirs)
	code, out := send(t, r, "POST", path, "{"+ids+"}")
	if code != http.StatusOK || out["rows"] != 2.0 || out["torrents"] != 1.0 || out["size"] != 20.0 {
		t.Fatalf("%d %v", code, out)
	}
	add(5, "a", 2)
	confirmed := fmt.Sprintf(`{%s,"deleteFiles":true,"selection":%q}`, ids, out["selection"])
	for range 2 { // the same confirmation is of no use again either
		if code, out := send(t, r, "POST", deletePath, confirmed); code != http.StatusConflict {
			t.Errorf("another file was added meanwhile: %d %v", code, out)
		}
	}
	_, out = send(t, r, "POST", path, "{"+ids+"}")
	if code, res := send(t, r, "POST", deletePath, fmt.Sprintf(`{%s,"deleteFiles":true,"selection":%q}`, ids, out["selection"])); code != http.StatusOK || res["deleted"] != 3.0 {
		t.Errorf("as confirmed: %d %v", code, res)
	}
	// Archived in another tab while the page still shows them all as they were.
	one, two := add(5, "b", 0), add(5, "b", 1)
	for i, want := range []struct{ archived, left float64 }{{0, 1}, {2, 0}} {
		if _, err := store.SetArchivedScoped(t.Context(), 5, []int{two, one}[i], false, true); err != nil {
			t.Fatal(err)
		}
		if _, out := send(t, r, "POST", path, fmt.Sprintf(`{"ids":[%d]}`, one)); out["archived"] != want.archived || out["archivedLeft"] != want.left {
			t.Errorf("archived %d: %v, want %v", i+1, out, want)
		}
	}
	if code, _ := send(t, r, "POST", path, `{"ids":[]}`); code != http.StatusBadRequest {
		t.Errorf("no ids: %d", code)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader("{"+ids+"}")))
	if w.Code != http.StatusInternalServerError {
		t.Errorf("rows unreadable: %d", w.Code)
	}
}

func TestRemoveFiles_ClientGone(t *testing.T) {
	p := &fakePurger{release: make(chan struct{})}
	defer close(p.release)
	w := serveGone(DownloadsBatchDelete(nil, nil, NewRemovals(p, RemovalMounts{})), "POST", "/b", "/b", `{"ids":[1],"deleteFiles":true,"selection":"sel"}`)
	if w.Body.Len() != 0 {
		t.Errorf("answered a client that left: %s", w.Body.String())
	}
}

func TestRemoveDownloads_WholeTorrent(t *testing.T) {
	db := seededPool(t)
	store, err := downloads.New(db)
	if err != nil {
		t.Fatal(err)
	}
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
	if code != http.StatusBadRequest || len(left()) != 4 {
		t.Errorf("without a selection: %d %v, left %v", code, out, left())
	}
	// Archived in another tab between the question and the answer: the archived
	// sibling, which the question left out, would go too.
	archive := func(id int, at string) {
		if _, err := db.ExecContext(t.Context(), `UPDATE downloads SET archived_at=`+at+` WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
	whole := func(selection string) (int, map[string]any) {
		return send(t, r, "POST", deletePath, fmt.Sprintf(`{"ids":[%d,%d],"wholeTorrent":true,"selection":%q}`, first, theirs, selection))
	}
	ids := []string{strconv.Itoa(first), strconv.Itoa(theirs)}
	archive(second, "now()")
	confirmed := selectionOf(t, r, ids...)
	archive(first, "now()")
	if code, out = whole(confirmed); code != http.StatusConflict || len(left()) != 4 {
		t.Errorf("changed since the question: %d %v, left %v", code, out, left())
	}
	archive(first, "NULL")
	archive(second, "NULL")
	code, out = whole(selectionOf(t, r, ids...))
	if code != http.StatusOK || out["deleted"] != 2.0 || !slices.Equal(left(), []int{theirs, other}) {
		t.Errorf("whole torrent: %d %v, left %v (second was %d)", code, out, left(), second)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", deletePath, strings.NewReader(fmt.Sprintf(`{"ids":[%d],"wholeTorrent":true,"selection":%q}`, other, selectionOf(t, r, strconv.Itoa(other))))))
	if w.Code != http.StatusOK || !slices.Equal(left(), []int{theirs}) {
		t.Errorf("the client hung up: %d, left %v; a removal that began ends", w.Code, left())
	}
}

// From the request to the disk, with the Local page's own rule.
func TestRemoveFiles_InAMountOfTheCaller(t *testing.T) {
	store, base := newDownloadsStore(t), t.TempDir()
	browser := lb.NewBrowser([]config.ExternalMount{{Name: "Meus downloads", Path: filepath.Join(base, "mine"), UserSubpath: true}, {Name: "NAS", Path: filepath.Join(base, "nas")}})
	changed, srv := 0, metainfoServer(t)
	hash := cacheFilm(t, srv, "film.mkv")
	rm := NewRemovals(downloadpurge.New(downloadpurge.Config{Store: store, Streamer: srv, DownloadDir: filepath.Join(base, "dl")}), RemovalMounts{
		Rule:    func(c *gin.Context) downloadpurge.Rule { return localhandlers.NewDeleteRule(c, browser, nil, nil) },
		Changed: func() { changed++ },
	})
	r := removalRouter(store, rm, &auth.Claims{UserID: 5, Username: "ana", Role: auth.RoleUser})
	for _, tc := range []struct {
		folder string
		gone   bool
	}{{"mine/ana/Pack", true}, {"mine/bia/Pack", false}, {"nas/Pack", false}} {
		path := filepath.Join(base, tc.folder, "film.mkv")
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
		code, out := send(t, r, "POST", deletePath, fmt.Sprintf(`{"ids":[%d],"deleteFiles":true,"selection":%q}`, d.ID, selectionOf(t, r, strconv.Itoa(d.ID))))
		_, err = os.Stat(path)
		if code != http.StatusOK || os.IsNotExist(err) != tc.gone || (changed > before) != tc.gone {
			t.Errorf("%s: %d %v, on disk: %v, told %d times", tc.folder, code, out, err == nil, changed-before)
		}
		if raw, _ := json.Marshal(out); strings.Contains(string(raw), base) || strings.Contains(string(raw), "outside_roots") == tc.gone {
			t.Errorf("%s: %s", tc.folder, raw)
		}
	}
}
