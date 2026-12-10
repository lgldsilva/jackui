package local

import (
	"bytes"
	"context"
	"fmt"
	"github.com/lgldsilva/jackui/internal/config"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// T031: moves, renames, deletes, uploads and promotes across encryption
// settings. The encrypted mount is the in-memory encFS, so "nothing reached
// the protected tree's disk" is checked with assertNoDiskWrites.

func plainRootOf(t *testing.T, b *lb.Browser) string {
	t.Helper()
	for _, m := range b.MountsFor("") {
		if m.Name == "Plain" {
			return m.Path
		}
	}
	t.Fatal("plain mount root not found")
	return ""
}

// runMove posts a move and waits for its background job.
func runMove(t *testing.T, b *lb.Browser, body string) (*httptest.ResponseRecorder, []transfer.Snapshot) {
	t.Helper()
	tr := transfer.New()
	w := invokeMove(t, LocalMoveEntry(b, nil, nil, tr), http.MethodPost, "/api/local/move", body)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !tr.WaitIdle(ctx) {
		t.Fatal("move job did not finish")
	}
	return w, tr.List(0, true)
}

func TestMovePlainFileIntoEncryptedMountSeals(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{})
	plain := plainRootOf(t, b)
	writeFile(t, filepath.Join(plain, "secret.mkv"), []byte("PLAINTEXT"))

	w, jobs := runMove(t, b, `{"srcMount":"Plain","srcPath":"secret.mkv","dstMount":"Media","dstPath":"Movies"}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}
	if len(jobs) != 1 || jobs[0].Status != transfer.StatusDone {
		t.Fatalf("jobs = %+v", jobs)
	}
	if got := string(fsys.written["Movies/secret.mkv"]); got != "PLAINTEXT" {
		t.Fatalf("sealed content = %q", got)
	}
	if !fsys.ensured["Movies"] {
		t.Fatal("destination directory was not created through the name layer")
	}
	if _, err := os.Stat(filepath.Join(plain, "secret.mkv")); !os.IsNotExist(err) {
		t.Fatalf("plaintext source still present: %v", err)
	}
	assertNoDiskWrites(t, root)
}

func TestMoveEncryptedTreeToPlainMountDecrypts(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{
		"Show/e1.mkv":     []byte("one"),
		"Show/sub/e2.mkv": []byte("two"),
	})
	fsys.tree = true
	plain := plainRootOf(t, b)

	w, jobs := runMove(t, b, `{"srcMount":"Media","srcPath":"Show","dstMount":"Plain","dstPath":""}`)
	if w.Code != http.StatusAccepted || jobs[0].Status != transfer.StatusDone {
		t.Fatalf("status = %d jobs=%+v (%s)", w.Code, jobs, w.Body.String())
	}
	for rel, want := range map[string]string{"Show/e1.mkv": "one", "Show/sub/e2.mkv": "two"} {
		got, err := os.ReadFile(filepath.Join(plain, rel))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v", rel, got, err)
		}
	}
	if len(fsys.files) != 0 {
		t.Fatalf("encrypted source kept: %v", fsys.files)
	}
	if jobs[0].FilesDone != 2 || jobs[0].BytesTotal != 6 {
		t.Fatalf("progress = %+v", jobs[0])
	}
	assertNoDiskWrites(t, root)
}

func TestMovePlainTreeIntoEncryptedMount(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{})
	fsys.tree = true
	plain := plainRootOf(t, b)
	writeFile(t, filepath.Join(plain, "Pack", "a.mkv"), []byte("A"))
	writeFile(t, filepath.Join(plain, "Pack", "Extras", "b.srt"), []byte("B"))

	w, jobs := runMove(t, b, `{"srcMount":"Plain","srcPath":"Pack","dstMount":"Media","dstPath":""}`)
	if w.Code != http.StatusAccepted || jobs[0].Status != transfer.StatusDone {
		t.Fatalf("status = %d jobs=%+v", w.Code, jobs)
	}
	if string(fsys.written["Pack/a.mkv"]) != "A" || string(fsys.written["Pack/Extras/b.srt"]) != "B" {
		t.Fatalf("written = %v", fsys.written)
	}
	if _, err := os.Stat(filepath.Join(plain, "Pack")); !os.IsNotExist(err) {
		t.Fatalf("plaintext source tree still present: %v", err)
	}
	assertNoDiskWrites(t, root)
}

func TestMoveInsideEncryptedMountRenamesInNamespace(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{"In/a.mkv": []byte("data")})
	fsys.tree = true
	fsys.dirs["Out"] = true

	w, jobs := runMove(t, b, `{"srcMount":"Media","srcPath":"In/a.mkv","dstMount":"Media","dstPath":"Out"}`)
	if w.Code != http.StatusAccepted || jobs[0].Status != transfer.StatusDone {
		t.Fatalf("status = %d jobs=%+v", w.Code, jobs)
	}
	if len(fsys.renames) != 1 || fsys.renames[0] != "In/a.mkv->Out/a.mkv" {
		t.Fatalf("renames = %v", fsys.renames)
	}
	if len(fsys.written) != 0 {
		t.Fatal("a same-mount move rewrote content")
	}
	if jobs[0].FilesDone != 1 || jobs[0].BytesDone != 4 {
		t.Fatalf("progress = %+v", jobs[0])
	}
	assertNoDiskWrites(t, root)
}

func TestMoveIntoEncryptedMountRefusesClobber(t *testing.T) {
	b, fsys, _ := newEncMount(t, map[string][]byte{"secret.mkv": []byte("old")})
	plain := plainRootOf(t, b)
	writeFile(t, filepath.Join(plain, "secret.mkv"), []byte("new"))
	w := invokeMove(t, LocalMoveEntry(b, nil, nil, transfer.New()), http.MethodPost, "/api/local/move",
		`{"srcMount":"Plain","srcPath":"secret.mkv","dstMount":"Media","dstPath":""}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", w.Code)
	}
	if string(fsys.files["secret.mkv"]) != "old" {
		t.Fatal("existing encrypted file was overwritten")
	}
}

func TestMoveIntoEncryptedMountWriteFailureKeepsSource(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{})
	fsys.failWrite = true
	plain := plainRootOf(t, b)
	writeFile(t, filepath.Join(plain, "keep.mkv"), []byte("x"))
	_, jobs := runMove(t, b, `{"srcMount":"Plain","srcPath":"keep.mkv","dstMount":"Media","dstPath":""}`)
	if jobs[0].Status != transfer.StatusFailed {
		t.Fatalf("job = %+v", jobs[0])
	}
	if _, err := os.Stat(filepath.Join(plain, "keep.mkv")); err != nil {
		t.Fatalf("source lost after a failed seal: %v", err)
	}
	assertNoDiskWrites(t, root)
}

func TestRenameAndDeleteOnEncryptedMount(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{"a.mkv": []byte("x"), "b.mkv": []byte("y")})
	w := invokeJSONHandler(t, LocalRename(b, nil, nil), http.MethodPost, "/api/local/rename",
		renameEntryReq{Mount: "Media", Path: "a.mkv", NewName: "c.mkv"}, true)
	if w.Code != http.StatusOK {
		t.Fatalf("rename = %d (%s)", w.Code, w.Body.String())
	}
	if _, ok := fsys.files["c.mkv"]; !ok || len(fsys.renames) != 1 {
		t.Fatalf("files=%v renames=%v", fsys.files, fsys.renames)
	}
	// Renaming onto an existing name is a conflict, resolved via the name layer.
	w = invokeJSONHandler(t, LocalRename(b, nil, nil), http.MethodPost, "/api/local/rename",
		renameEntryReq{Mount: "Media", Path: "c.mkv", NewName: "b.mkv"}, true)
	if w.Code != http.StatusConflict {
		t.Fatalf("rename clobber = %d", w.Code)
	}

	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleAdmin}))
	r.DELETE("/del", LocalDelete(b, nil, nil))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/del?mount=Media&path=c.mkv", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d (%s)", rec.Code, rec.Body.String())
	}
	if _, ok := fsys.files["c.mkv"]; ok {
		t.Fatal("encrypted file not deleted")
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/del?mount=Media&path=gone.mkv", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing = %d, want 404", rec.Code)
	}
	assertNoDiskWrites(t, root)
}

func multipartUpload(t *testing.T, name, content string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte(content))
	_ = mw.Close()
	return &buf, mw.FormDataContentType()
}

func TestUploadIntoEncryptedMountSeals(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{"d/clip.mkv": []byte("first")})
	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleAdmin}))
	r.POST("/up", LocalUpload(b, 1<<20))
	body, ctype := multipartUpload(t, "clip.mkv", "second")
	req := httptest.NewRequest(http.MethodPost, "/up?mount=Media&path=d", body)
	req.Header.Set("Content-Type", ctype)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("upload = %d (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "clip (1).mkv") {
		t.Fatalf("collision was not auto-renamed: %s", w.Body.String())
	}
	if string(fsys.written["d/clip (1).mkv"]) != "second" || string(fsys.files["d/clip.mkv"]) != "first" {
		t.Fatalf("files = %v", fsys.files)
	}
	assertNoDiskWrites(t, root)

	fsys.failWrite = true
	body, ctype = multipartUpload(t, "other.mkv", "z")
	req = httptest.NewRequest(http.MethodPost, "/up?mount=Media&path=d", body)
	req.Header.Set("Content-Type", ctype)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "crypto") {
		t.Fatalf("failed seal = %d %s", w.Code, w.Body.String())
	}
}

func TestPromoteFromEncryptedMountDecryptsIntoLibrary(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{"film.mkv": []byte("movie")})
	shared := t.TempDir()
	w := invokeJSONHandler(t, LocalPromote(LocalPromoteDeps{Browser: b, SharedDir: shared}), http.MethodPost,
		"/api/local/promote", map[string]any{"mount": "Media", "paths": []string{"film.mkv"}}, true)
	if w.Code != http.StatusOK {
		t.Fatalf("promote = %d (%s)", w.Code, w.Body.String())
	}
	got, err := os.ReadFile(filepath.Join(shared, "film.mkv"))
	if err != nil || string(got) != "movie" {
		t.Fatalf("promoted = %q, %v", got, err)
	}
	if _, ok := fsys.files["film.mkv"]; ok {
		t.Fatal("encrypted source kept after promote")
	}
	assertNoDiskWrites(t, root)
}

func TestPromoteIntoEncryptedDestinationSeals(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{})
	plain := plainRootOf(t, b)
	writeFile(t, filepath.Join(plain, "film.mkv"), []byte("movie"))
	deps := LocalPromoteDeps{Browser: b, SharedDir: root}
	w := invokeJSONHandler(t, LocalPromote(deps), http.MethodPost,
		"/api/local/promote", map[string]any{"mount": "Plain", "paths": []string{"film.mkv"}, "targetSubdir": "Movies"}, true)
	if w.Code != http.StatusOK {
		t.Fatalf("promote = %d (%s)", w.Code, w.Body.String())
	}
	if string(fsys.written["Movies/film.mkv"]) != "movie" {
		t.Fatalf("written = %v", fsys.written)
	}
	assertNoDiskWrites(t, root)
}

func TestDuplicatesDeleteOnEncryptedMount(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{"a.mkv": []byte("same"), "b.mkv": []byte("same")})
	w := invokeJSONHandler(t, LocalDuplicatesDelete(b, nil, nil), http.MethodPost, "/api/local/duplicates/delete",
		map[string]any{"mount": "Media", "paths": []string{"b.mkv", "nope.mkv"}}, true)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deleted":1`) {
		t.Fatalf("dedup delete = %d %s", w.Code, w.Body.String())
	}
	if _, ok := fsys.files["b.mkv"]; ok {
		t.Fatal("duplicate not removed")
	}
	assertNoDiskWrites(t, root)
}

func TestDuplicatesScanEncryptedMountComparesPlaintext(t *testing.T) {
	big := bytes.Repeat([]byte("m"), 3*dupSampleBytes)
	other := append(bytes.Repeat([]byte("m"), 3*dupSampleBytes-1), 'x')
	b, fsys, _ := newEncMount(t, map[string][]byte{
		"a.mkv":     big,
		"Sub/b.mkv": big,
		"c.mkv":     other,
		"tiny.srt":  []byte("s"),
	})
	fsys.tree = true
	groups, err := findDuplicates(context.Background(), b, "Media", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || len(groups[0].Files) != 2 {
		t.Fatalf("groups = %+v", groups)
	}
	if groups[0].Files[0].Path != "Sub/b.mkv" || groups[0].Files[1].Path != "a.mkv" {
		t.Fatalf("files = %+v", groups[0].Files)
	}
}

func TestTransferResumeExistingDestination(t *testing.T) {
	b, fsys, _ := newEncMount(t, map[string][]byte{"same.mkv": []byte("abc"), "diff.mkv": []byte("zzz")})
	plain := plainRootOf(t, b)
	writeFile(t, filepath.Join(plain, "same.mkv"), []byte("abc"))
	writeFile(t, filepath.Join(plain, "diff.mkv"), []byte("abc"))
	ctx := context.Background()
	media := b.MountsFor("")[0].Path
	if err := TransferPathJob(ctx, b, filepath.Join(plain, "same.mkv"), filepath.Join(media, "same.mkv"), nil); err != nil {
		t.Fatalf("resume of an identical sealed copy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(plain, "same.mkv")); !os.IsNotExist(err) {
		t.Fatal("source kept after a verified resume")
	}
	if err := TransferPathJob(ctx, b, filepath.Join(plain, "diff.mkv"), filepath.Join(media, "diff.mkv"), nil); err == nil {
		t.Fatal("a different existing destination must be a conflict")
	}
	if string(fsys.files["diff.mkv"]) != "zzz" {
		t.Fatal("conflicting destination was modified")
	}
	if _, err := os.Stat(filepath.Join(plain, "diff.mkv")); err != nil {
		t.Fatal("source lost on conflict")
	}
}

// Review ⚪: the upload chose the transform by mount name, so a plaintext
// mount whose subtree is another (encrypted) mount wrote plaintext into it.
func TestUploadIntoNestedEncryptedMountSeals(t *testing.T) {
	gin.SetMode(gin.TestMode)
	outer := t.TempDir()
	vault := filepath.Join(outer, "secret")
	if err := os.Mkdir(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Plain", Path: outer}, {Name: "Vault", Path: vault, Encrypt: true}})
	fsys := newEncFS(vault, map[string][]byte{})
	b.SetCrypto(fsys)
	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleAdmin}))
	r.POST("/up", LocalUpload(b, 1<<20))
	body, ctype := multipartUpload(t, "clip.mkv", "data")
	req := httptest.NewRequest(http.MethodPost, "/up?mount=Plain&path=secret", body)
	req.Header.Set("Content-Type", ctype)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("upload = %d (%s)", w.Code, w.Body.String())
	}
	if string(fsys.written["clip.mkv"]) != "data" {
		t.Fatalf("not sealed: %v", fsys.written)
	}
	assertNoDiskWrites(t, vault)
}

type legacyRenameFS struct{ *encFS }

func (legacyRenameFS) Rename(string, string) error {
	return fmt.Errorf("%w: legacy", lb.ErrRenameNeedsCopy)
}

// Review 🟡: renaming a legacy (unmigrated) entry fell back to a synchronous
// seal-copy of the whole tree inside the HTTP request. It is a clear 409 now.
func TestRenameLegacyEntryOnEncryptedMountIsRefused(t *testing.T) {
	b, fsys, root := newEncMount(t, map[string][]byte{"a.mkv": []byte("x")})
	b.SetCrypto(legacyRenameFS{fsys})
	w := invokeJSONHandler(t, LocalRename(b, nil, nil), http.MethodPost, "/api/local/rename",
		renameEntryReq{Mount: "Media", Path: "a.mkv", NewName: "c.mkv"}, true)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "migration") {
		t.Fatalf("legacy rename = %d (%s)", w.Code, w.Body.String())
	}
	if len(fsys.written) != 0 || string(fsys.files["a.mkv"]) != "x" {
		t.Fatalf("legacy rename copied: written=%v files=%v", fsys.written, fsys.files)
	}
	assertNoDiskWrites(t, root)
}
