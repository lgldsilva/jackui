package publicationdrive

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// The production guard composed with the adapter: an upload to an enabled
// mapping lands in the mapped folder after a read-only folder check; once the
// mapping is disabled (or its folder trashed) the next upload is refused
// before any write reaches Drive.
func TestUploadThroughTheSQLDestinationGuard(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	insertDestination(t, db, driveAccount, "media", "folder-id", "", true)
	content := bytes.Repeat([]byte("guarded upload, "), 64)
	fake := &fakeDrive{content: content, served: content}
	folderTrashed := false
	var srv *httptest.Server
	inner := fake.handler(t, func() string { return srv.URL })
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/files/folder-id" {
			fake.mu.Lock()
			fake.gets++
			fake.requests = append(fake.requests, "GET /files/folder-id")
			trashed := folderTrashed
			fake.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"folder-id","mimeType":"` + folderMimeType + `","ownedByMe":true,"capabilities":{"canAddChildren":true},"trashed":` + map[bool]string{true: "true", false: "false"}[trashed] + `}`))
			return
		}
		inner(w, r)
	}))
	t.Cleanup(srv.Close)
	p := &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL + "/upload", Token: "fixture-token",
		State: &memoryState{}, AllowLoopbackHTTP: true, EnableWrites: true}
	guard, err := NewSQLDestinationGuard(db, p)
	if err != nil {
		t.Fatal(err)
	}
	p.DestinationGuard = guard
	ctx := context.Background()

	remote, err := p.Upload(ctx, driveAccount, "media", "publication-intent:guarded", int64(len(content)), bytes.NewReader(content))
	if err != nil || remote.ObjectID != "pregenerated-file-id" || remote.Version == "" {
		t.Fatalf("remote=%+v err=%v, want the upload into the mapped folder", remote, err)
	}
	if !strings.Contains(strings.Join(fake.requests, "\n"), "GET /files/folder-id") {
		t.Fatalf("requests=%v, want the folder checked", fake.requests)
	}

	refused := func(stage string, want error) {
		t.Helper()
		fake.mu.Lock()
		posts, puts, patches := fake.posts, fake.puts, fake.patches
		fake.mu.Unlock()
		p.State = &memoryState{}
		if _, err := p.Upload(ctx, driveAccount, "media", "publication-intent:"+stage, int64(len(content)), bytes.NewReader(content)); !errors.Is(err, want) {
			t.Fatalf("%s: err=%v, want %v", stage, err, want)
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if fake.posts != posts || fake.puts != puts || fake.patches != patches {
			t.Fatalf("%s: a write reached Drive (POST %d→%d, PUT %d→%d, PATCH %d→%d)", stage, posts, fake.posts, puts, fake.puts, patches, fake.patches)
		}
	}
	fake.mu.Lock()
	folderTrashed = true
	fake.mu.Unlock()
	refused("trashed-folder", ErrDestinationInvalid)
	fake.mu.Lock()
	folderTrashed = false
	fake.mu.Unlock()
	if _, err := db.ExecContext(ctx, `UPDATE publication_drive_destinations SET enabled = FALSE WHERE logical_id = 'media'`); err != nil {
		t.Fatal(err)
	}
	refused("disabled", ErrDestinationUnknown)
}
