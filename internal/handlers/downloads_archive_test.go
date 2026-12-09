package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
)

type fakeArchiver struct {
	mu         sync.Mutex
	archived   []int
	unarchived []int
}

func (f *fakeArchiver) Archive(d downloads.Download) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.archived = append(f.archived, d.ID)
}

func (f *fakeArchiver) Unarchive(d downloads.Download) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unarchived = append(f.unarchived, d.ID)
}

func archiveRouter(store *downloads.Store, arch DownloadArchiver, claims *auth.Claims) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(claimsMW(claims))
	r.POST("/api/downloads/batch/archive", DownloadsBatchArchive(store, arch))
	r.PUT("/api/downloads/:id/archive", DownloadsArchive(store, arch, true))
	r.DELETE("/api/downloads/:id/archive", DownloadsArchive(store, arch, false))
	return r
}

func serveArchive(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func createArchivable(t *testing.T, store *downloads.Store, user, idx int) *downloads.Download {
	t.Helper()
	d, err := store.Create(context.Background(), downloads.Download{UserID: user, InfoHash: delTestHash, FileIndex: idx, Magnet: "m", Name: "Archivable"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// PUT archives the caller's row (JSON carries archivedAt, the worker is told),
// DELETE unarchives it; another user's row is 404 and stays untouched.
func TestDownloadsArchive_OwnerScoped(t *testing.T) {
	store := newDownloadsStore(t)
	d := createArchivable(t, store, 7, 0)
	arch := &fakeArchiver{}

	other := archiveRouter(store, arch, &auth.Claims{UserID: 8, Role: auth.RoleUser})
	if w := serveArchive(other, "PUT", "/api/downloads/"+itoa(d.ID)+"/archive", ""); w.Code != http.StatusNotFound {
		t.Fatalf("other user: status=%d body=%s", w.Code, w.Body.String())
	}
	owner := archiveRouter(store, arch, &auth.Claims{UserID: 7, Role: auth.RoleUser})
	w := serveArchive(owner, "PUT", "/api/downloads/"+itoa(d.ID)+"/archive", "")
	if w.Code != http.StatusOK {
		t.Fatalf("archive: status=%d body=%s", w.Code, w.Body.String())
	}
	var got downloads.Download
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.ArchivedAt == nil || got.Status != downloads.StatusQueued {
		t.Fatalf("archive body = %+v, %v", got, err)
	}
	if w := serveArchive(owner, "PUT", "/api/downloads/"+itoa(d.ID)+"/archive", ""); w.Code != http.StatusOK {
		t.Fatalf("re-archive must be idempotent: %d", w.Code)
	}
	if w := serveArchive(owner, "DELETE", "/api/downloads/"+itoa(d.ID)+"/archive", ""); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"archivedAt":null`) {
		t.Fatalf("unarchive: status=%d body=%s", w.Code, w.Body.String())
	}
	if len(arch.archived) != 2 || len(arch.unarchived) != 1 {
		t.Fatalf("worker calls: archived=%v unarchived=%v", arch.archived, arch.unarchived)
	}
	if w := serveArchive(owner, "PUT", "/api/downloads/abc/archive", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad id: %d", w.Code)
	}
}

// An admin acts on any row; a nil worker is fine.
func TestDownloadsArchive_AdminWithoutWorker(t *testing.T) {
	store := newDownloadsStore(t)
	d := createArchivable(t, store, 7, 0)
	admin := archiveRouter(store, nil, &auth.Claims{UserID: 1, Role: auth.RoleAdmin})
	if w := serveArchive(admin, "PUT", "/api/downloads/"+itoa(d.ID)+"/archive", ""); w.Code != http.StatusOK {
		t.Fatalf("admin archive: status=%d body=%s", w.Code, w.Body.String())
	}
	row, err := store.Get(context.Background(), 7, d.ID)
	if err != nil || row.ArchivedAt == nil {
		t.Fatalf("row = %+v, %v", row, err)
	}
}

func TestDownloadsBatchArchive(t *testing.T) {
	store := newDownloadsStore(t)
	mine := createArchivable(t, store, 7, 0)
	mine2 := createArchivable(t, store, 7, 1)
	theirs := createArchivable(t, store, 8, 0)
	arch := &fakeArchiver{}
	r := archiveRouter(store, arch, &auth.Claims{UserID: 7, Role: auth.RoleUser})

	body := `{"ids":[` + itoa(mine.ID) + `,` + itoa(mine2.ID) + `,` + itoa(theirs.ID) + `],"archived":true}`
	w := serveArchive(r, "POST", "/api/downloads/batch/archive", body)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Affected int   `json:"affected"`
		Total    int   `json:"total"`
		Failed   []int `json:"failed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Affected != 2 || resp.Total != 3 ||
		len(resp.Failed) != 1 || resp.Failed[0] != theirs.ID {
		t.Fatalf("resp = %+v, %v", resp, err)
	}
	if len(arch.archived) != 2 {
		t.Fatalf("worker archived = %v", arch.archived)
	}
	w = serveArchive(r, "POST", "/api/downloads/batch/archive", `{"ids":[`+itoa(mine.ID)+`],"archived":false}`)
	if w.Code != http.StatusOK || len(arch.unarchived) != 1 {
		t.Fatalf("unarchive batch: %d %s %v", w.Code, w.Body.String(), arch.unarchived)
	}
	for _, bad := range []string{`{"ids":[]}`, `{"ids":[1]}`, `{"archived":true}`, `nope`} {
		if w := serveArchive(r, "POST", "/api/downloads/batch/archive", bad); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: status=%d", bad, w.Code)
		}
	}
	many := make([]string, downloadsArchiveBatchMax+1)
	for i := range many {
		many[i] = "1"
	}
	tooMany := `{"ids":[` + strings.Join(many, ",") + `],"archived":true}`
	if w := serveArchive(r, "POST", "/api/downloads/batch/archive", tooMany); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too many: %d", w.Code)
	}
}

// The seed row of a Drive publication follows its publication: the downloads
// archive route answers 409 and leaves it (and the worker) alone.
func TestDownloadsArchive_RefusesPublicationSeedRow(t *testing.T) {
	pool := seededPool(t)
	store, err := downloads.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := store.CreateSeedingFromFile(context.Background(), downloads.Download{UserID: 7, InfoHash: delTestHash,
		FileIndex: 0, FilePath: "/mnt/drive/x.mkv", FileSize: 10, Name: "x.mkv", Magnet: "m"})
	if err != nil {
		t.Fatal(err)
	}
	const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := pool.Exec(`INSERT INTO publication_intents (id, idempotency_key, owner_id, source_node_id, source_path, asset_id,
	 asset_version, destination_id, target_account_id, content_size, content_digest_algorithm, content_digest, state, revision,
	 display_name, seed_requested, remote_account_id, remote_object_id, remote_version, verification_method, verification_algorithm,
	 verification_digest, verified_at, seed_download_id)
	 VALUES ('pub-h', 'key-h', 7, 'node-a', '/src/x', 'asset-h', 'v1', 'dest', 'acct', 5, 'sha256', $1, 'remote_verified', 1,
	 'x.mkv', true, 'acct', 'obj-h', 'rev', 'exact_version_full_read', 'sha256', $1, now(), $2)`, digest, kept.ID); err != nil {
		t.Fatalf("insert intent: %v", err)
	}
	arch := &fakeArchiver{}
	r := archiveRouter(store, arch, &auth.Claims{UserID: 7, Role: auth.RoleUser})
	w := serveArchive(r, "PUT", "/api/downloads/"+itoa(kept.ID)+"/archive", "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "seeds_publication") {
		t.Fatalf("status=%d body=%s, want 409 seeds_publication", w.Code, w.Body.String())
	}
	b := serveArchive(r, "POST", "/api/downloads/batch/archive", `{"ids":[`+itoa(kept.ID)+`],"archived":true}`)
	if b.Code != http.StatusOK || !strings.Contains(b.Body.String(), `"affected":0`) {
		t.Fatalf("batch: status=%d body=%s", b.Code, b.Body.String())
	}
	if len(arch.archived) != 0 {
		t.Fatalf("worker told to archive %v", arch.archived)
	}
}
