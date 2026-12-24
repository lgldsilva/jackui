package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const savedName = "Épico final.mkv"

// saveFixture is a torrent of two files known to the node (no swarm) and two
// users.
type saveFixture struct {
	t        *testing.T
	db       *sql.DB
	store    *downloads.Store
	s        *streamer.Streamer
	dir      string
	hash     metainfo.Hash
	content  [2][]byte
	ana, bia int
	deps     FileDownloadDeps
}

func newSaveFixture(t *testing.T) *saveFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := &saveFixture{t: t, db: dbtest.NewDB(t), content: [2][]byte{bytes.Repeat([]byte("0123456789abcdef"), 4096), bytes.Repeat([]byte("z"), 32768)}}
	var err error
	if f.store, err = downloads.New(f.db); err != nil {
		t.Fatal(err)
	}
	f.s, f.dir = realStreamerEnv(t)
	t.Cleanup(f.s.Close)
	src := f.lay(filepath.Join(t.TempDir(), "Pack"))
	info := metainfo.Info{PieceLength: 16384}
	if err := info.BuildFromFilePath(src); err != nil {
		t.Fatal(err)
	}
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: raw}
	f.hash = mi.HashInfoBytes()
	var out bytes.Buffer
	if err := mi.Write(&out); err != nil {
		t.Fatal(err)
	}
	f.write(filepath.Join(f.dir, ".metainfo", f.hash.HexString()+".torrent"), out.Bytes())
	for name, id := range map[string]*int{"ana": &f.ana, "bia": &f.bia} {
		if err := f.db.QueryRow(`INSERT INTO users (username, password_hash, role, status) VALUES ($1,'x','user','active') RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	f.deps = FileDownloadDeps{Streamer: f.s, Downloads: f.store}
	return f
}

func (f *saveFixture) write(path string, b []byte) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// lay writes both files of the torrent under root.
func (f *saveFixture) lay(root string) string {
	f.write(filepath.Join(root, "a.mkv"), f.content[0])
	f.write(filepath.Join(root, "b", savedName), f.content[1])
	return root
}

// row records a download; a status other than queued is set directly.
func (f *saveFixture) row(user, index int, path, status string) {
	f.t.Helper()
	if _, err := f.db.Exec(`INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status) VALUES($1,$2,$3,$4,1,'Pack',$5,$6)`,
		user, f.hash.HexString(), index, path, f.magnet(), status); err != nil {
		f.t.Fatal(err)
	}
}

func (f *saveFixture) magnet() string { return MagnetPrefix + f.hash.HexString() }

// activate opens the torrent and lets it check what is on disk.
func (f *saveFixture) activate(in *streamer.DownloadStorageSpec) {
	f.t.Helper()
	var err error
	if in != nil {
		_, err = f.s.EnsureActiveForDownload(context.Background(), f.magnet(), *in)
	} else {
		_, err = f.s.EnsureActive(context.Background(), f.magnet())
	}
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.s.RecheckAllFiles(context.Background(), f.hash); err != nil {
		f.t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // the last verdict is published after its hash
}

func (f *saveFixture) get(user, index int, query string, header ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := gin.New()
	r.Use(func(c *gin.Context) { auth.SetClaims(c, &auth.Claims{UserID: user, Role: auth.RoleUser}) })
	r.GET("/api/stream/:hash/:file", StreamFileOrDownload(f.deps, func(c *gin.Context) { c.String(http.StatusOK, "played") }))
	req := httptest.NewRequest(http.MethodGet, "/api/stream/"+f.hash.HexString()+"/"+strconv.Itoa(index)+query, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func (f *saveFixture) want(user, index, code int) *httptest.ResponseRecorder {
	f.t.Helper()
	w := f.get(user, index, "?download=1")
	if w.Code != code {
		f.t.Fatalf("user %d file %d: %d %.80s, want %d", user, index, w.Code, w.Body, code)
	}
	if code == http.StatusOK && !bytes.Equal(w.Body.Bytes(), f.content[index]) {
		f.t.Fatalf("file %d: other bytes (%d)", index, w.Body.Len())
	}
	if code != http.StatusOK && w.Header().Get(HeaderContentDisp) != "" {
		f.t.Fatal("a refusal is presented as a file")
	}
	return w
}

func TestSaveFinishedDownload(t *testing.T) {
	f := newSaveFixture(t)
	root := f.lay(filepath.Join(t.TempDir(), "done"))
	f.row(f.ana, downloads.FileIndexWholeTorrent, root, "completed")

	w := f.want(f.ana, 1, http.StatusOK)
	_, params, err := mime.ParseMediaType(w.Header().Get(HeaderContentDisp))
	if err != nil || params["filename"] != savedName || w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers %v, name %q, err %v", w.Header(), params["filename"], err)
	}
	// Somebody else's finished download is not there for the others.
	f.want(f.bia, 1, http.StatusNotFound)
	if got := f.get(f.ana, 1, ""); got.Body.String() != "played" {
		t.Fatalf("without the parameter: %s", got.Body)
	}

	// A download that stopped resumes, but only on the same bytes.
	etag := w.Header().Get("ETag")
	part := f.get(f.ana, 0, "?download=1", "Range", "bytes=65000-")
	if part.Code != http.StatusPartialContent || !bytes.Equal(part.Body.Bytes(), f.content[0][65000:]) {
		t.Fatalf("range: %d, %d bytes", part.Code, part.Body.Len())
	}
	if got := f.get(f.ana, 1, "?download=1", "Range", "bytes=10-", "If-Range", etag); got.Code != http.StatusPartialContent {
		t.Fatalf("same file: %d", got.Code)
	}
	f.write(filepath.Join(root, "b", savedName), []byte("something else"))
	if got := f.get(f.ana, 1, "?download=1", "Range", "bytes=10-", "If-Range", etag); got.Code != http.StatusOK || got.Body.String() != "something else" {
		t.Fatalf("changed file: %d", got.Code)
	}
	f.write(filepath.Join(root, "b", savedName), nil)
	if got := f.get(f.ana, 1, "?download=1", "Range", "bytes=0-0"); got.Code != http.StatusOK || got.Body.Len() != 0 {
		t.Fatalf("empty file: %d", got.Code)
	}
}

func TestSaveFromAnUnfinishedTorrent(t *testing.T) {
	f := newSaveFixture(t)
	f.row(f.ana, downloads.FileIndexWholeTorrent, "", "downloading")
	f.want(f.ana, 0, http.StatusConflict) // not even active
	f.write(filepath.Join(f.dir, "Pack", "a.mkv"), f.content[0])
	f.activate(nil)
	f.want(f.ana, 0, http.StatusOK)
	f.want(f.ana, 1, http.StatusConflict)
	f.want(f.bia, 0, http.StatusOK) // the piece cache is nobody's download
	f.want(f.ana, 7, http.StatusConflict)
	f.want(f.bia, 7, http.StatusNotFound)
	if got := f.get(f.ana, 0, "?download=1", "Range", "bytes=5-9"); got.Code != http.StatusPartialContent || got.Body.String() != "56789" {
		t.Fatalf("range: %d %q", got.Code, got.Body)
	}
	for _, path := range []string{"/api/stream/nothash/0?download=1", "/api/stream/" + f.hash.HexString() + "/x?download=1"} {
		r := gin.New()
		r.GET("/api/stream/:hash/:file", StreamFileOrDownload(f.deps, nil))
		if code, _ := call(t, r, http.MethodGet, path, ""); code != http.StatusBadRequest {
			t.Fatalf("%s: %d", path, code)
		}
	}
}

// The bytes a handle reads in somebody's download folder are that person's,
// whatever state their row is in.
func TestSaveNeverReadsAnotherUsersFolder(t *testing.T) {
	t.Run("downloading in place", func(t *testing.T) {
		f := newSaveFixture(t)
		base := t.TempDir()
		f.lay(filepath.Join(base, "Pack"))
		f.row(f.ana, downloads.FileIndexWholeTorrent, "", "downloading")
		f.activate(&streamer.DownloadStorageSpec{BaseDir: base})
		f.want(f.ana, 0, http.StatusOK)
		f.want(f.bia, 0, http.StatusNotFound)
	})
	for _, status := range []string{"completed", "queued", "moving", "paused"} {
		t.Run("finished, now "+status, func(t *testing.T) {
			f := newSaveFixture(t)
			root := f.lay(filepath.Join(t.TempDir(), "ana"))
			f.relocate(root)
			f.row(f.ana, downloads.FileIndexWholeTorrent, root, status)
			f.activate(nil)
			if !f.s.IsRelocated(f.hash) {
				t.Fatal("the fixture does not read the user's folder")
			}
			f.want(f.ana, 0, http.StatusOK)
			f.want(f.bia, 0, http.StatusNotFound)
			// Asking for the same torrent does not open that folder either.
			f.row(f.bia, 0, "", "queued")
			f.want(f.bia, 0, http.StatusConflict)
		})
	}
}

// relocate makes the client read the torrent from root.
func (f *saveFixture) relocate(root string) {
	f.s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string {
		return map[int]string{0: filepath.Join(root, "a.mkv"), 1: filepath.Join(root, "b", savedName)}
	})
}

// A Drive copy kept seeding is a completed row whose file is on the Drive
// mount. This route has no grant to check, so it never hands that copy out:
// not with the grant, not after it is revoked, active or not.
func TestSaveNeverReadsADriveCopyKeptSeeding(t *testing.T) {
	f := newSaveFixture(t)
	mount := f.lay(filepath.Join(t.TempDir(), "drive", "Pack"))
	for index, name := range []string{"a.mkv", filepath.Join("b", savedName)} {
		if _, err := f.store.CreateSeedingFromFile(t.Context(), downloads.Download{UserID: f.ana, InfoHash: f.hash.HexString(), FileIndex: index,
			FilePath: filepath.Join(mount, name), FileSize: int64(len(f.content[index])), Name: name, Magnet: f.magnet()}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when string) {
		t.Helper()
		for _, user := range []int{f.ana, f.bia} {
			w := f.want(user, 0, http.StatusNotFound)
			if bytes.Contains(w.Body.Bytes(), f.content[0][:16]) {
				t.Fatalf("%s: bytes of the Drive copy were sent", when)
			}
		}
	}
	f.grant()
	check("granted, inactive")
	f.relocate(mount)
	f.activate(nil)
	if !f.s.IsRelocated(f.hash) {
		t.Fatal("the fixture does not seed from the Drive copy")
	}
	check("granted, seeding")
	if _, err := f.db.Exec(`DELETE FROM publication_drive_grants`); err != nil {
		t.Fatal(err)
	}
	check("revoked, still seeding")
	f.s.Drop(f.hash)
	check("revoked, stopped")
}

// grant gives ana the destination "library" of the account "acct".
func (f *saveFixture) grant() {
	f.t.Helper()
	for _, q := range []string{
		`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path) VALUES ('acct','library','folder','/drive') ON CONFLICT DO NOTHING`,
		`INSERT INTO publication_drive_grants (user_id, account_id, logical_id) VALUES (` + strconv.Itoa(f.ana) + `,'acct','library')`,
	} {
		if _, err := f.db.Exec(q); err != nil {
			f.t.Fatal(err)
		}
	}
}

func TestSaveAsksTheFolderRules(t *testing.T) {
	f := newSaveFixture(t)
	root := f.lay(filepath.Join(t.TempDir(), "done"))
	f.row(f.ana, downloads.FileIndexWholeTorrent, root, "completed")
	f.lay(filepath.Join(f.dir, "Pack")) // another whole copy, in the cache
	f.activate(nil)
	var asked []string
	answer, fails := false, error(nil)
	f.deps.Exportable = func(_ context.Context, user int, path string) (bool, error) {
		asked = append(asked, strconv.Itoa(user)+" "+path)
		return answer, fails
	}
	f.want(f.ana, 0, http.StatusForbidden)
	if len(asked) != 1 || asked[0] != strconv.Itoa(f.ana)+" "+filepath.Join(root, "a.mkv") {
		t.Fatalf("asked %v", asked)
	}
	fails = errors.New("mount /secret/path not answering")
	if w := f.want(f.ana, 0, http.StatusServiceUnavailable); bytes.Contains(w.Body.Bytes(), []byte("/secret")) {
		t.Fatalf("leaks the path: %s", w.Body)
	}
	answer, fails = true, nil
	f.want(f.ana, 0, http.StatusOK)
}

// A file read where it is being downloaded answers to the same rules.
func TestSaveInPlaceAsksTheFolderRules(t *testing.T) {
	g := newSaveFixture(t)
	base := t.TempDir()
	g.lay(filepath.Join(base, "Pack"))
	g.row(g.ana, 0, "", "downloading")
	g.activate(&streamer.DownloadStorageSpec{BaseDir: base})
	g.deps.Exportable = func(context.Context, int, string) (bool, error) { return false, nil }
	g.want(g.ana, 0, http.StatusForbidden)
}

// An edge shares the database but not the disks: what it lacks, or holds in
// part, is for the primary to answer.
func TestSaveOnAnEdgeAsksThePrimary(t *testing.T) {
	f := newSaveFixture(t)
	relayed := 0
	f.deps.Relay = func(c *gin.Context) { relayed++; c.Data(http.StatusOK, "", f.content[0]) }
	f.deps.Exportable = func(_ context.Context, _ int, path string) (bool, error) {
		t.Errorf("the edge judged a path of the primary: %s", path)
		return false, nil
	}
	f.want(f.ana, 0, http.StatusOK)
	f.write(filepath.Join(f.dir, "Pack", "b", savedName), f.content[1])
	f.activate(nil)
	f.want(f.ana, 0, http.StatusOK) // partial here, whole there
	if relayed != 2 {
		t.Fatalf("relayed %d times", relayed)
	}
	f.want(f.ana, 1, http.StatusOK) // whole in the edge's own cache
	if relayed != 2 {
		t.Fatal("relayed a file the edge has")
	}
	f.row(f.ana, 0, "/primary/only/a.mkv", "completed")
	f.want(f.ana, 0, http.StatusOK)
	if relayed != 3 {
		t.Fatal("did not relay a file finished on the primary")
	}
}

func TestSaveWithoutADatabaseAnswer(t *testing.T) {
	f := newSaveFixture(t)
	_ = f.db.Close()
	f.want(f.ana, 0, http.StatusServiceUnavailable)
	f.deps.Downloads = nil
	f.want(f.ana, 0, http.StatusNotFound)
}

type oneTorrent struct{ info *streamer.TorrentInfo }

func (o oneTorrent) Info(string) (*streamer.TorrentInfo, bool) { return o.info, true }

// A live torrent reports the files kept out of its seed as missing. The row
// says they are on disk, so both file lists do too.
func TestAFinishedPackListsHiddenFilesAsWhole(t *testing.T) {
	d := downloads.Download{ID: 7, InfoHash: strings.Repeat("a", 40), Status: downloads.StatusCompleted, FileIndex: downloads.FileIndexWholeTorrent}
	live := &streamer.TorrentInfo{InfoHash: d.InfoHash, Status: "seeding", Files: []streamer.FileInfo{
		{Index: 0, Path: "Pack/a.mkv", Size: 10, Downloaded: 10, Progress: 1},
		{Index: 1, Path: "Pack/b.mkv", Size: 20},
	}}
	check := func(row downloads.Download, downloaded int64, progress float64) {
		t.Helper()
		info := withFinishedFiles(live, nil, &row)
		if b := info.Files[1]; b.Downloaded != downloaded || b.Progress != progress || info.Status != "seeding" {
			t.Errorf("details of a %s row: %+v", row.Status, b)
		}
		items := managerLocalItems(row, oneTorrent{live})
		if len(items) != 2 || items[1].Downloaded != downloaded || items[1].Progress != progress {
			t.Errorf("manager list of a %s row: %+v", row.Status, items)
		}
	}
	check(d, 20, 1)
	d.Status = downloads.StatusDownloading
	check(d, 0, 0)
	if live.Files[1].Progress != 0 {
		t.Error("the streamer's own list was changed")
	}
}

func TestDetailsListsAFinishedPackThatIsNotActive(t *testing.T) {
	f := newSaveFixture(t)
	d := &downloads.Download{InfoHash: f.hash.HexString(), Name: "Pack", Status: downloads.StatusCompleted, FileIndex: downloads.FileIndexWholeTorrent}
	info := withFinishedFiles(&streamer.TorrentInfo{Trackers: []string{"udp://t"}}, f.s, d)
	if info == nil || len(info.Files) != 2 || info.Files[1].Progress != 1 || info.Files[1].Downloaded != 32768 || len(info.Trackers) != 1 || info.Status != "inactive" {
		t.Fatalf("info = %+v", info)
	}
	if got := withFinishedFiles(nil, f.s, d); got == nil || len(got.Files) != 2 {
		t.Fatalf("no info at all: %+v", got)
	}
	for name, other := range map[string]downloads.Download{
		"unfinished":  {InfoHash: d.InfoHash, Status: downloads.StatusQueued, FileIndex: d.FileIndex},
		"single file": {InfoHash: d.InfoHash, Status: d.Status, FileIndex: 0},
		"bad hash":    {InfoHash: "x", Status: d.Status, FileIndex: d.FileIndex},
		"unknown":     {InfoHash: "0123456789abcdef0123456789abcdef01234567", Status: d.Status, FileIndex: d.FileIndex},
	} {
		if got := withFinishedFiles(nil, f.s, &other); got != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// What stands at the recorded path may no longer be a readable file.
func TestSaveSkipsWhatIsNotAReadableFile(t *testing.T) {
	f := newSaveFixture(t)
	dir := t.TempDir()
	f.row(f.ana, 0, dir, "completed")
	f.want(f.ana, 0, http.StatusNotFound)
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	locked := filepath.Join(dir, "locked.mkv")
	f.write(locked, []byte("x"))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	f.row(f.ana, 1, locked, "completed")
	if w := f.want(f.ana, 1, http.StatusServiceUnavailable); strings.Contains(w.Body.String(), dir) {
		t.Fatalf("the path leaked: %s", w.Body)
	}
}

func TestOpeningWriterSendsNothingAfterAFailure(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	boom := errors.New("boom")
	o := &openingWriter{ResponseWriter: c.Writer, open: func() error { return boom }}
	o.WriteHeader(http.StatusOK)
	o.WriteHeader(http.StatusOK)
	if _, err := o.Write([]byte("x")); !errors.Is(err, boom) || w.Body.Len() != 0 {
		t.Fatalf("err = %v, body %q", err, w.Body)
	}
}

func TestAttachmentWithoutANameLeavesItToThePage(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	attachment(c, "", "tag")
	if got := w.Header().Get(HeaderContentDisp); got != "attachment" {
		t.Fatalf("sent as %q", got)
	}
}

func TestAttachmentNamesSurviveAnyCharacter(t *testing.T) {
	for _, name := range []string{"Épico 日本.mkv", `say "hi"; x=1.mkv`, "a\r\nSet-Cookie: x=1.mkv", "100%.mkv", `back\slash.mkv`} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		attachment(c, "folder/"+name, "tag")
		raw := w.Header().Get(HeaderContentDisp)
		kind, params, err := mime.ParseMediaType(raw)
		if err != nil || kind != "attachment" || params["filename"] != name {
			t.Errorf("%q sent as %q: %v %v", name, raw, params, err)
		}
		for _, r := range raw {
			if r < ' ' || r > '~' {
				t.Errorf("%q leaves %q raw in the header", name, r)
			}
		}
	}
}
