package local

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloadpurge"
	"github.com/lgldsilva/jackui/internal/downloads"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// media is larger than what the scan samples; hole empties its middle, as in a
// download written at its final size whose ends arrived first.
func media(hole bool) []byte {
	data := bytes.Repeat([]byte("0123456789abcdef"), 4*dupSampleBytes/16)
	if hole {
		clear(data[dupSampleBytes+1 : 3*dupSampleBytes])
	}
	return data
}

func dedupBody(t *testing.T, paths, keep []string) string {
	t.Helper()
	body, err := json.Marshal(dedupDeleteReq{Mount: "Downloads", Paths: paths, Keep: keep})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func postDedup(t *testing.T, b *lb.Browser, dls *downloads.Store, paths, keep []string) dedupResult {
	t.Helper()
	gin.SetMode(gin.TestMode)
	return postDedupWith(t, b, dedupPurger(t, dls), streamer.NewForTesting(), paths, keep)
}

func postDedupWith(t *testing.T, b *lb.Browser, p *downloadpurge.Purger, s *streamer.Streamer, paths, keep []string) dedupResult {
	t.Helper()
	return dedupAnswer(t, invokeDedup(t, LocalDuplicatesDelete(b, p, s), http.MethodPost,
		"/api/local/duplicates/delete", dedupBody(t, paths, keep)))
}

// dedupPurger works on dls, or on an empty list of downloads.
func dedupPurger(t *testing.T, dls *downloads.Store) *downloadpurge.Purger {
	t.Helper()
	if dls == nil {
		dls = dedupStore(t, seededPool(t))
	}
	return downloadpurge.New(downloadpurge.Config{Store: dls, Streamer: streamer.NewForTesting()})
}

func dedupStore(t *testing.T, pool *sql.DB) *downloads.Store {
	t.Helper()
	dls, err := downloads.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	return dls
}

func dedupAnswer(t *testing.T, w *httptest.ResponseRecorder) dedupResult {
	t.Helper()
	var res dedupResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); w.Code != http.StatusOK || err != nil {
		t.Fatalf("status %d, %v: %s", w.Code, err, w.Body.String())
	}
	return res
}

func wantRefused(t *testing.T, res dedupResult, want ...dedupRefusal) {
	t.Helper()
	if res.Deleted != 0 || len(res.DeletedPaths) != 0 || !reflect.DeepEqual(res.Refused, want) {
		t.Fatalf("got %+v, want nothing deleted and %v refused", res, want)
	}
}

func wantOnDisk(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		if _, err := os.Lstat(filepath.Join(dir, n)); err != nil {
			t.Errorf("%s must still be there: %v", n, err)
		}
	}
}

// Regression: the scan pairs a finished file with an unfinished one of the same
// size, and "mark extras" used to delete the finished one.
func TestDedupDelete_KeepsFinishedFileThatOnlyLooksLikeACopy(t *testing.T) {
	b, dir := testDedupBrowser(t)
	writeFile(t, filepath.Join(dir, "a-partial.mkv"), media(true))
	writeFile(t, filepath.Join(dir, "b-finished.mkv"), media(false))
	w := invokeDedup(t, LocalDuplicates(b, streamer.NewForTesting()), http.MethodGet, "/api/local/duplicates?mount=Downloads&path=", "")
	if !strings.Contains(w.Body.String(), `"total":1`) {
		t.Fatalf("the pair must be a candidate for this test to mean anything: %s", w.Body.String())
	}

	res := postDedup(t, b, nil, []string{"b-finished.mkv"}, []string{"a-partial.mkv"})
	wantRefused(t, res, dedupRefusal{"b-finished.mkv", refusedDifferent})
	wantOnDisk(t, dir, "a-partial.mkv", "b-finished.mkv")
}

func TestDedupDelete_RemovesProvenCopies(t *testing.T) {
	b, dir := testDedupBrowser(t)
	for _, n := range []string{"a.mkv", "sub/b.mkv", "sub/c.mkv"} {
		writeFile(t, filepath.Join(dir, n), media(false))
	}
	writeFile(t, filepath.Join(dir, "other.mkv"), media(true))
	if _, err := b.List("Downloads", "sub"); err != nil { // a cached listing
		t.Fatal(err)
	}
	// The first copy named differs: the second one is the proof.
	res := postDedup(t, b, nil, []string{"sub/b.mkv", "sub/c.mkv"}, []string{"other.mkv", "a.mkv"})
	if res.Deleted != 2 || !reflect.DeepEqual(res.DeletedPaths, []string{"sub/b.mkv", "sub/c.mkv"}) || len(res.Refused) != 0 {
		t.Fatalf("got %+v", res)
	}
	wantOnDisk(t, dir, "a.mkv", "other.mkv")
	if left, err := b.List("Downloads", "sub"); err != nil || len(left) != 0 {
		t.Fatalf("listing not refreshed: %v %v", left, err)
	}
}

func TestDedupDelete_NeverRemovesEveryCopy(t *testing.T) {
	b, dir := testDedupBrowser(t)
	writeFile(t, filepath.Join(dir, "a.mkv"), media(false))
	writeFile(t, filepath.Join(dir, "b.mkv"), media(false))
	both := []string{"a.mkv", "b.mkv"}
	refused := []dedupRefusal{{"a.mkv", refusedNoCopy}, {"b.mkv", refusedNoCopy}}
	for name, keep := range map[string][]string{
		"no copy named (an older page)": nil,
		"the copies also go":            {"./a.mkv", "b.mkv"},
		"the copy is gone":              {"gone.mkv"},
		"the copy is outside":           {"../a.mkv", ""},
	} {
		t.Run(name, func(t *testing.T) {
			wantRefused(t, postDedup(t, b, nil, both, keep), refused...)
			wantOnDisk(t, dir, both...)
		})
	}
}

func TestDedupDelete_OneFileUnderTwoNames(t *testing.T) {
	b, dir := testDedupBrowser(t)
	writeFile(t, filepath.Join(dir, "real/a.mkv"), media(false))
	if err := os.Link(filepath.Join(dir, "real/a.mkv"), filepath.Join(dir, "hard.mkv")); err != nil {
		t.Fatal(err)
	}
	for target, link := range map[string]string{"link.mkv": "real/a.mkv", "alias": "real"} {
		if err := os.Symlink(filepath.Join(dir, link), filepath.Join(dir, target)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ target, keep, reason string }{
		{"hard.mkv", "real/a.mkv", refusedSameFile},
		{"alias/a.mkv", "real/a.mkv", refusedSameFile},
		{"real/a.mkv", "alias/a.mkv", refusedSameFile},
		{"link.mkv", "real/a.mkv", refusedNotFile},
		{"real/a.mkv", "link.mkv", refusedNoCopy},
	} {
		t.Run(tc.target+" against "+tc.keep, func(t *testing.T) {
			wantRefused(t, postDedup(t, b, nil, []string{tc.target}, []string{tc.keep}), dedupRefusal{tc.target, tc.reason})
			wantOnDisk(t, dir, "real/a.mkv", "hard.mkv", "link.mkv")
		})
	}
}

func TestDedupDelete_RejectsBadPaths(t *testing.T) {
	b, dir := testDedupBrowser(t)
	writeFile(t, filepath.Join(dir, "keep.mkv"), media(false))
	writeFile(t, filepath.Join(dir, "folder/x"), []byte("x"))
	res := postDedup(t, b, nil, []string{"../escape.txt", "", "folder", "missing.txt"}, []string{"keep.mkv"})
	wantRefused(t, res, dedupRefusal{"../escape.txt", refusedDenied}, dedupRefusal{"", refusedDenied},
		dedupRefusal{"folder", refusedNotFile}, dedupRefusal{"missing.txt", refusedNotFile})
}

// A whole read of a remote file downloads it, and a shortcut looks like a copy.
func TestDedup_RemoteMount(t *testing.T) {
	fakeRemoteFS(t, true, nil)
	b, dir := testDedupBrowser(t)
	writeFile(t, filepath.Join(dir, "a.mkv"), media(false))
	writeFile(t, filepath.Join(dir, "b.mkv"), media(false))
	wantRefused(t, postDedup(t, b, nil, []string{"b.mkv"}, []string{"a.mkv"}), dedupRefusal{"b.mkv", refusedRemote})
	wantOnDisk(t, dir, "a.mkv", "b.mkv")
	w := invokeDedup(t, LocalDuplicates(b, streamer.NewForTesting()), http.MethodGet, "/api/local/duplicates?mount=Downloads&path=", "")
	if !strings.Contains(w.Body.String(), `"remote":true`) {
		t.Errorf("the page must know: %s", w.Body.String())
	}
}

func fakeRemoteFS(t *testing.T, remote bool, err error) {
	t.Helper()
	prev := statRemoteFS
	statRemoteFS = func(string) (bool, error) { return remote, err }
	t.Cleanup(func() { statRemoteFS = prev })
}

// Regression: a disk that does not say what it is was taken for a local one.
func TestDedupDelete_DiskThatDoesNotAnswer(t *testing.T) {
	fakeRemoteFS(t, false, syscall.EIO)
	b, dir := testDedupBrowser(t)
	writeFile(t, filepath.Join(dir, "a.mkv"), media(false))
	writeFile(t, filepath.Join(dir, "b.mkv"), media(false))
	wantRefused(t, postDedup(t, b, nil, []string{"b.mkv"}, []string{"a.mkv"}), dedupRefusal{"b.mkv", refusedRemote})
	wantOnDisk(t, dir, "a.mkv", "b.mkv")
	if isRemoteFS(dir) {
		t.Error("elsewhere it still counts as local")
	}
}

// Two preallocated downloads are equal byte by byte: both are still all zeros.
func TestDedupDelete_UnfinishedDownload(t *testing.T) {
	for _, tc := range []struct {
		name, status, filePath, dest string
		refused                      bool
	}{
		{"the file itself, paused", downloads.StatusPaused, "pack/a.mkv", "", true},
		{"its folder, downloading", downloads.StatusDownloading, "", "pack", true},
		{"its destination, failed", downloads.StatusFailed, "", "pack", true},
		{"through a symlinked folder", downloads.StatusQueued, "alias/a.mkv", "", true},
		{"a neighbour", downloads.StatusDownloading, "pack/a.mkv.other", "", false},
		{"finished", downloads.StatusCompleted, "pack/a.mkv", "pack", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, dir := testDedupBrowser(t)
			writeFile(t, filepath.Join(dir, "pack/a.mkv"), make([]byte, 1000))
			writeFile(t, filepath.Join(dir, "b.mkv"), make([]byte, 1000))
			if err := os.Symlink(filepath.Join(dir, "pack"), filepath.Join(dir, "alias")); err != nil {
				t.Fatal(err)
			}
			pool := seededPool(t)
			dls, err := downloads.New(pool)
			if err != nil {
				t.Fatal(err)
			}
			at := func(p string) string {
				if p == "" {
					return ""
				}
				return filepath.Join(dir, p)
			}
			if _, err := pool.Exec(`INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet,status,completion_dest)
				VALUES(1,'h',0,$1,1000,'a','m',$2,$3)`, at(tc.filePath), tc.status, at(tc.dest)); err != nil {
				t.Fatal(err)
			}
			if tc.refused { // neither may it go nor be the proof for the other
				wantRefused(t, postDedup(t, b, dls, []string{"pack/a.mkv"}, []string{"b.mkv"}), dedupRefusal{"pack/a.mkv", refusedDownload})
				wantRefused(t, postDedup(t, b, dls, []string{"b.mkv"}, []string{"pack/a.mkv"}), dedupRefusal{"b.mkv", refusedDownload})
				wantOnDisk(t, dir, "pack/a.mkv", "b.mkv")
				return
			}
			if res := postDedup(t, b, dls, []string{"b.mkv"}, []string{"pack/a.mkv"}); res.Deleted != 1 {
				t.Fatalf("got %+v", res)
			}
		})
	}
}

// Regression: deleting a finished download wipes its torrent's cache entry, where
// the "copy that stays" was, so both were lost.
func TestDedupDelete_CopyOnlyInTheCache(t *testing.T) {
	b, dir := testDedupBrowser(t)
	writeFile(t, filepath.Join(dir, "cache/Movie.mkv"), media(false))
	writeFile(t, filepath.Join(dir, "library/Movie.mkv"), media(false))
	s, err := streamer.New(streamer.Config{DataDir: filepath.Join(dir, "cache"), ListenPort: freePort(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	pool := seededPool(t)
	dls, err := downloads.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(`INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet,status)
		VALUES(1,'h',0,$1,1000,'Movie.mkv','m','completed')`, filepath.Join(dir, "library/Movie.mkv")); err != nil {
		t.Fatal(err)
	}
	p := downloadpurge.New(downloadpurge.Config{Store: dls, Streamer: s, DataDir: filepath.Join(dir, "cache")})
	post := func(path, keep string) dedupResult {
		return postDedupWith(t, b, p, s, []string{path}, []string{keep})
	}
	wantRefused(t, post("library/Movie.mkv", "cache/Movie.mkv"), dedupRefusal{"library/Movie.mkv", refusedCache})
	wantOnDisk(t, dir, "library/Movie.mkv", "cache/Movie.mkv")
	if res := post("cache/Movie.mkv", "library/Movie.mkv"); res.Deleted != 1 {
		t.Fatalf("the cached one may go: %+v", res)
	}
	wantOnDisk(t, dir, "library/Movie.mkv")
}

func TestDedupDelete_FileBeingMoved(t *testing.T) {
	b, dir := testDedupBrowser(t)
	writeFile(t, filepath.Join(dir, "a.mkv"), media(false))
	writeFile(t, filepath.Join(dir, "b.mkv"), media(false))
	pool := seededPool(t)
	dls, err := downloads.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(`INSERT INTO pending_transfers(kind,src,dst,payload) VALUES('promote','/elsewhere',$1,'{}')`, filepath.Join(dir, "a.mkv")); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, postDedup(t, b, dls, []string{"b.mkv"}, []string{"a.mkv"}), dedupRefusal{"b.mkv", refusedDownload})
}

func execSQL(t *testing.T, pool *sql.DB, query string) {
	t.Helper()
	if _, err := pool.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func testDeleter(t *testing.T, b *lb.Browser, dir string) dedupDeleter {
	t.Helper()
	s := streamer.NewForTesting()
	return dedupDeleter{b: b, copies: dedupPurger(t, nil), purge: linkedPurge{s: s}, mount: "Downloads", baseAbs: dir}
}

// Not knowing which downloads there are is not the same as there being none.
func TestDedupDelete_FailedLookupKeepsFile(t *testing.T) {
	b, dir := testDedupBrowser(t)
	writeFile(t, filepath.Join(dir, "a.mkv"), media(false))
	writeFile(t, filepath.Join(dir, "b.mkv"), media(false))
	pool := seededPool(t)
	dls := dedupStore(t, pool)
	execSQL(t, pool, `ALTER TABLE downloads RENAME TO downloads_gone`) // the rest of the database answers
	t.Cleanup(func() { execSQL(t, pool, `ALTER TABLE downloads_gone RENAME TO downloads`) })
	wantRefused(t, postDedup(t, b, dls, []string{"b.mkv"}, []string{"a.mkv"}), dedupRefusal{"b.mkv", refusedFailed})
	wantOnDisk(t, dir, "a.mkv", "b.mkv")
}

// hangingDisk stops answering halfway through the first removal.
type hangingDisk struct{ asked []string }

func (*hangingDisk) CheckCopy(_, _ downloadpurge.Copy) error { return nil }
func (h *hangingDisk) RemoveCopy(_ context.Context, target, _ downloadpurge.Copy) (downloadpurge.CopyRemoval, error) {
	h.asked = append(h.asked, filepath.Base(target.Path))
	return downloadpurge.CopyRemoval{}, downloadpurge.ErrUnsettled
}

// Regression: a file nobody could tell about read as one that was kept, and the next
// copy was tried.
func TestDedupDelete_UnknownResult(t *testing.T) {
	b, dir := testDedupBrowser(t)
	for _, name := range []string{"a.mkv", "b.mkv", "c.mkv"} {
		writeFile(t, filepath.Join(dir, name), media(false))
	}
	d, disk := testDeleter(t, b, dir), &hangingDisk{}
	d.copies = disk
	wantRefused(t, d.run(t.Context(), []string{"b.mkv"}, []string{"a.mkv", "c.mkv"}), dedupRefusal{"b.mkv", refusedUnsettled})
	if len(disk.asked) != 1 {
		t.Errorf("asked %v", disk.asked)
	}
}

func TestDedupDelete_CancelledRequest(t *testing.T) {
	b, dir := testDedupBrowser(t)
	writeFile(t, filepath.Join(dir, "a.mkv"), media(false))
	writeFile(t, filepath.Join(dir, "b.mkv"), media(false))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := testDeleter(t, b, dir).run(ctx, []string{"b.mkv"}, []string{"a.mkv"})
	wantRefused(t, res, dedupRefusal{"b.mkv", refusedCancelled})
	wantOnDisk(t, dir, "a.mkv", "b.mkv")
}

// What was compared must be what is deleted, and the copy must still be there.
func TestDedupCommit_RefusesWhatChangedSinceTheComparison(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, path string){
		"written": func(t *testing.T, path string) {
			writeFile(t, path, media(true))
			if err := os.Chtimes(path, time.Time{}, time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
		},
		"grown": func(t *testing.T, path string) {
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, err = io.WriteString(f, "x")
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			if err != nil {
				t.Fatal(err)
			}
		},
		"replaced": func(t *testing.T, path string) {
			st, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, path+".new", media(true))
			if err := os.Chtimes(path+".new", st.ModTime(), st.ModTime()); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path+".new", path); err != nil {
				t.Fatal(err)
			}
		},
		"removed": func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		},
	} {
		for _, changed := range []string{"target.mkv", "kept.mkv"} {
			t.Run(changed+" "+name, func(t *testing.T) {
				b, dir := testDedupBrowser(t)
				files := map[string]*comparedFile{}
				for _, n := range []string{"target.mkv", "kept.mkv"} {
					writeFile(t, filepath.Join(dir, n), media(false))
					f, reason := openCompared(filepath.Join(dir, n))
					if reason != "" {
						t.Fatal(reason)
					}
					t.Cleanup(func() { _ = f.Close() })
					files[n] = f
				}
				target, kept := files["target.mkv"], files["kept.mkv"]
				if reason := sameContent(t.Context(), target, kept); reason != "" {
					t.Fatal(reason)
				}
				change(t, filepath.Join(dir, changed))
				_, err := testDeleter(t, b, dir).copies.RemoveCopy(t.Context(), target.copy(), kept.copy())
				if got := refusalOf(t.Context(), target, err); err == nil || got != refusedChanged {
					t.Fatalf("reason %q, want %q", got, refusedChanged)
				}
			})
		}
	}
}

// Two requests that each keep the file the other deletes.
func TestDedupDelete_CrossedRequestsLeaveOne(t *testing.T) {
	for range 30 {
		b, dir := testDedupBrowser(t)
		writeFile(t, filepath.Join(dir, "a.mkv"), media(false))
		writeFile(t, filepath.Join(dir, "b.mkv"), media(false))
		d := testDeleter(t, b, dir)
		var wg sync.WaitGroup
		for _, pair := range [][2]string{{"a.mkv", "b.mkv"}, {"b.mkv", "a.mkv"}} {
			wg.Go(func() { d.run(context.Background(), []string{pair[0]}, []string{pair[1]}) })
		}
		wg.Wait()
		if left, err := os.ReadDir(dir); err != nil || len(left) != 1 {
			t.Fatalf("%d files left, want 1 (%v)", len(left), err)
		}
	}
}

func TestSameContent(t *testing.T) {
	dir := t.TempDir()
	open := func(name string, data []byte) *comparedFile {
		writeFile(t, filepath.Join(dir, name), data)
		f, reason := openCompared(filepath.Join(dir, name))
		if reason != "" {
			t.Fatal(reason)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	for _, size := range []int{1, compareChunk - 1, compareChunk, compareChunk + 1} {
		data := bytes.Repeat([]byte("x"), size)
		a, same := open("a", data), open("same", data)
		data[size-1] = 'y'
		last := open("last", data)
		if got := sameContent(t.Context(), a, same); got != "" {
			t.Errorf("size %d: equal files refused: %s", size, got)
		}
		if got := sameContent(t.Context(), a, last); got != refusedDifferent {
			t.Errorf("size %d: last byte differs: %q", size, got)
		}
		if got := sameContent(t.Context(), a, open("longer", append(data, 'z'))); got != refusedDifferent {
			t.Errorf("size %d: other size: %q", size, got)
		}
	}
	a, cut := open("a", []byte("xx")), open("cut", []byte("xx"))
	if err := os.Truncate(cut.abs, 1); err != nil {
		t.Fatal(err)
	}
	if got := sameContent(t.Context(), a, cut); got != refusedUnreadable {
		t.Errorf("shortened while read: %q", got)
	}
}

// The copy to compare with must be readable by the caller, or the answer would
// tell what is in it.
func TestDedupDelete_CopyTheCallerMayNotRead(t *testing.T) {
	r, s, root := localPolicyFixture(t)
	r.POST("/dedup", LocalDuplicatesDelete(s.Browser, dedupPurger(t, nil), nil))
	denyPath(t, s, "movies/restricted.mp3", "play")
	w := postJSON(t, r, "/dedup", gin.H{"mount": "Test", "paths": []string{"movies/ok.mp3"}, "keep": []string{"movies/restricted.mp3"}})
	wantRefused(t, dedupAnswer(t, w), dedupRefusal{"movies/ok.mp3", refusedNoCopy})
	wantOnDisk(t, root, "movies/ok.mp3", "movies/restricted.mp3")
}

// A reverse proxy drops a silent answer, so spaces go out while files are read.
func TestKeepResponseAlive(t *testing.T) {
	prev := dedupKeepAlive
	dedupKeepAlive = time.Millisecond
	t.Cleanup(func() { dedupKeepAlive = prev })
	release := make(chan struct{})
	r := gin.New()
	r.Use(middleware.Gzip()) // as the server does: it must not hold the spaces back
	r.GET("/", func(c *gin.Context) {
		stop := keepResponseAlive(c)
		<-release
		stop()
		c.JSON(http.StatusOK, dedupResult{Deleted: 3})
	})
	srv := httptest.NewServer(r)
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	first := make([]byte, 1)
	if _, err := io.ReadFull(resp.Body, first); err != nil || first[0] != ' ' {
		t.Fatalf("nothing sent while working: %q %v", first, err)
	}
	close(release)
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("content type %q", got)
	}
	var res dedupResult
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil || res.Deleted != 3 {
		t.Errorf("got %+v, %v", res, err)
	}
}

// Regression: the scan compared a hidden folder with the path inside the user's own
// folder, the delete with the whole one, so a hidden file could be deleted, or be
// the copy whose content the answer gives away.
func TestDedupDelete_HiddenFolderOfAUser(t *testing.T) {
	root := t.TempDir()
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Downloads", Path: root, UserSubpath: true}})
	for _, n := range []string{"admin/secret/a.mkv", "admin/b.mkv"} {
		writeFile(t, filepath.Join(root, n), media(false))
	}
	pool := seededPool(t)
	favs, err := streamer.NewFavorites(pool)
	if err != nil {
		t.Fatal(err)
	}
	if err := favs.SetLocalPathHidden(t.Context(), 1, "Downloads", "secret", true); err != nil {
		t.Fatal(err)
	}
	s := streamer.NewForTesting()
	s.SetFavorites(favs)
	p := dedupPurger(t, dedupStore(t, pool))
	post := func(path, keep string) *httptest.ResponseRecorder {
		return invokeDedup(t, LocalDuplicatesDelete(b, p, s), http.MethodPost, "/api/local/duplicates/delete", dedupBody(t, []string{path}, []string{keep}))
	}
	for _, hidden := range []string{"admin/secret/a.mkv", "./admin//secret/a.mkv"} {
		if w := post(hidden, "admin/b.mkv"); w.Code != http.StatusNotFound {
			t.Errorf("%s: status %d: %s", hidden, w.Code, w.Body.String())
		}
	}
	wantRefused(t, dedupAnswer(t, post("admin/b.mkv", "admin/secret/a.mkv")), dedupRefusal{"admin/b.mkv", refusedNoCopy})
	wantOnDisk(t, root, "admin/secret/a.mkv", "admin/b.mkv")
}

// Regression: with the file gone and its download still listed the answer was that
// all went well.
func TestDedupDelete_DownloadStaysListed(t *testing.T) {
	b, dir := testDedupBrowser(t)
	writeFile(t, filepath.Join(dir, "a.mkv"), media(false))
	writeFile(t, filepath.Join(dir, "b.mkv"), media(false))
	pool := seededPool(t)
	dls := dedupStore(t, pool)
	if _, err := pool.Exec(`INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet,status) VALUES(1,'h',0,$1,1,'a','m','completed')`,
		filepath.Join(dir, "b.mkv")); err != nil {
		t.Fatal(err)
	}
	execSQL(t, pool, `CREATE FUNCTION refuse() RETURNS trigger AS 'BEGIN RAISE EXCEPTION ''no''; END' LANGUAGE plpgsql`)
	t.Cleanup(func() { execSQL(t, pool, `DROP FUNCTION refuse CASCADE`) })
	execSQL(t, pool, `CREATE TRIGGER refuse BEFORE DELETE ON downloads FOR EACH ROW EXECUTE FUNCTION refuse()`)
	res := postDedup(t, b, dls, []string{"b.mkv"}, []string{"a.mkv"})
	if !reflect.DeepEqual(res.DeletedPaths, []string{"b.mkv"}) || !reflect.DeepEqual(res.Unlisted, []string{"b.mkv"}) {
		t.Fatalf("got %+v", res)
	}
	wantOnDisk(t, dir, "a.mkv")
}

func TestDedupDelete_WithoutDownloads(t *testing.T) {
	b, dir := testDedupBrowser(t)
	writeFile(t, filepath.Join(dir, "a.mkv"), media(false))
	writeFile(t, filepath.Join(dir, "b.mkv"), media(false))
	w := invokeDedup(t, LocalDuplicatesDelete(b, nil, nil), http.MethodPost, "/", dedupBody(t, []string{"b.mkv"}, []string{"a.mkv"}))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status %d", w.Code)
	}
	wantOnDisk(t, dir, "a.mkv", "b.mkv")
}
