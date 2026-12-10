package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/vault"
)

// rotationWorld is one encrypted mount backed by a real key store.
type rotationWorld struct {
	store    *vault.Store
	resolver *atrestStorageResolver
	crypto   *browserCrypto
	runner   *rotationRunner
	root     string
	files    map[string]string
}

func newRotationWorld(t *testing.T) *rotationWorld {
	t.Helper()
	pool := dbtest.NewIsolatedDB(t)
	if _, err := pool.Exec(`INSERT INTO users (id, username, password_hash) VALUES (1, 'alice', 'x'), (2, 'bob', 'x')`); err != nil {
		t.Fatal(err)
	}
	mk, err := vault.NewMasterKey(bytes.Repeat([]byte{9}, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	store, err := vault.NewStore(pool, mk)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "Media")
	mounts := func() []config.ExternalMount {
		return []config.ExternalMount{{Name: "Media", Path: root, Encrypt: true}, {Name: "Plain", Path: t.TempDir()}}
	}
	resolver := newAtRestStorageResolver(store, mounts)
	w := &rotationWorld{store: store, resolver: resolver, crypto: newBrowserCrypto(resolver), root: root,
		files: map[string]string{"a.txt": "alpha", "alice/Movies/heat.txt": "heat", "bob/deep/er/z.txt": "zed"}}
	for rel, data := range w.files {
		if err := w.crypto.WriteFile(filepath.Join(root, rel), []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	w.runner = newRotationRunner(store, resolver)
	return w
}

// assertReadable reads every file through the at-rest layer.
func (w *rotationWorld) assertReadable(t *testing.T) {
	t.Helper()
	for rel, want := range w.files {
		rc, _, err := w.crypto.OpenRead(filepath.Join(w.root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		got, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(got) != want {
			t.Fatalf("%s = %q, want %q", rel, got, want)
		}
	}
}

func TestRotationRunnerEndToEnd(t *testing.T) {
	w := newRotationWorld(t)
	ctx := context.Background()
	_, before, err := w.store.Scope(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	job, err := w.runner.Start(ctx, "Media", 1)
	if err != nil {
		t.Fatal(err)
	}
	w.runner.Wait()
	done, err := w.runner.Job(ctx, job.ID)
	if err != nil || done.State != vault.JobCompleted || done.FilesTotal != int64(len(w.files)) {
		t.Fatalf("job = %+v, %v", done, err)
	}
	_, after, err := w.store.Scope(ctx, "Media")
	if err != nil || bytes.Equal(before, after) {
		t.Fatalf("scope key not rotated: %v", err)
	}
	// Unfenced, cache dropped: reads open with the new key.
	w.assertReadable(t)
	trail, err := w.store.AuditTrail(ctx, "Media", 10)
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]bool{}
	for _, ev := range trail {
		actions[ev.Action] = true
	}
	if !actions[vault.AuditRotationStart] || !actions[vault.AuditRotationDone] {
		t.Fatalf("audit trail = %+v", trail)
	}
}

func TestRotationRunnerRefusals(t *testing.T) {
	w := newRotationWorld(t)
	ctx := context.Background()
	if _, err := w.runner.Start(ctx, "Plain", 1); err == nil || !strings.Contains(err.Error(), "not configured as encrypted") {
		t.Fatalf("plain mount: err = %v", err)
	}
	w.runner.migrating = func(string) bool { return true }
	if _, err := w.runner.Start(ctx, "Media", 1); !errors.Is(err, ErrRotationMigrating) {
		t.Fatalf("migrating: err = %v", err)
	}
	w.runner.migrating = nil
	w.runner.busy = func(context.Context, string) (bool, error) { return true, nil }
	if _, err := w.runner.Start(ctx, "Media", 1); !errors.Is(err, ErrRotationMountBusy) {
		t.Fatalf("busy: err = %v", err)
	}
	w.runner.busy = func(context.Context, string) (bool, error) { return false, errors.New("db down") }
	if _, err := w.runner.Start(ctx, "Media", 1); err == nil {
		t.Fatal("busy-check failure ignored")
	}
}

func TestRotationRecoverResumesAndFencesUntilDone(t *testing.T) {
	w := newRotationWorld(t)
	ctx := context.Background()
	// A previous process began the rotation and died before running it.
	job, err := w.store.BeginRotation(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.store.RequestPause(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.runner.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	// Paused: fenced, nothing runs.
	if _, _, err := w.crypto.OpenRead(filepath.Join(w.root, "a.txt")); !errors.Is(err, ErrMountRotating) {
		t.Fatalf("fenced read: err = %v", err)
	}
	if _, err := w.runner.Resume(ctx, job.ID, 1); err != nil {
		t.Fatal(err)
	}
	w.runner.Wait()
	if j, _ := w.runner.Job(ctx, job.ID); j.State != vault.JobCompleted {
		t.Fatalf("resumed job = %+v", j)
	}
	w.assertReadable(t)

	// A running job left by a dead process is resumed by Recover itself.
	job2, err := w.store.BeginRotation(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.runner.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	w.runner.Wait()
	if j, _ := w.runner.Job(ctx, job2.ID); j.State != vault.JobCompleted {
		t.Fatalf("recovered job = %+v", j)
	}
	w.assertReadable(t)
}

func TestRotationFailureIsRecordedAndResumable(t *testing.T) {
	w := newRotationWorld(t)
	ctx := context.Background()
	// Damage one directory marker: the walk cannot open it with either key.
	ns, _, _, err := w.resolver.NamespaceFor("Media")
	if err != nil {
		t.Fatal(err)
	}
	disk, err := ns.Resolve("bob/deep")
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(disk, ".jenc")
	good, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	job, err := w.runner.Start(ctx, "Media", 1)
	if err != nil {
		t.Fatal(err)
	}
	w.runner.Wait()
	failed, _ := w.runner.Job(ctx, job.ID)
	if failed.State != vault.JobFailed || failed.LastError == "" || failed.Owner != "" {
		t.Fatalf("failed job = %+v", failed)
	}
	if _, _, err := w.crypto.OpenRead(filepath.Join(w.root, "a.txt")); !errors.Is(err, ErrMountRotating) {
		t.Fatalf("a failed rotation must keep the mount fenced: err = %v", err)
	}
	// The parent already moved "deep" to its new-key name: find the damaged
	// marker wherever it is now and repair it.
	_ = filepath.Walk(w.root, func(p string, _ os.FileInfo, _ error) error {
		if b, rerr := os.ReadFile(p); filepath.Base(p) == ".jenc" && rerr == nil && string(b) == "garbage" {
			marker = p
		}
		return nil
	})
	if err := os.WriteFile(marker, good, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.runner.Resume(ctx, job.ID, 1); err != nil {
		t.Fatal(err)
	}
	w.runner.Wait()
	if j, _ := w.runner.Job(ctx, job.ID); j.State != vault.JobCompleted {
		t.Fatalf("resumed job = %+v", j)
	}
	w.assertReadable(t)
}

func TestRotationRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := newRotationWorld(t)
	r := gin.New()
	r.POST("/enc/rotate", rotationStart(w.runner))
	r.GET("/enc/jobs/:id", rotationJob(w.runner))
	r.POST("/enc/jobs/:id/pause", rotationControl(w.runner, false))
	r.POST("/enc/jobs/:id/resume", rotationControl(w.runner, true))
	r.GET("/enc/audit", encAudit(w.store))
	call := func(method, url, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	if rec := call(http.MethodPost, "/enc/rotate", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("no mount: %d", rec.Code)
	}
	if rec := call(http.MethodPost, "/enc/rotate", `{"mount":"Plain"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("plain mount: %d", rec.Code)
	}
	rec := call(http.MethodPost, "/enc/rotate", `{"mount":"Media"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	var started struct {
		JobID string `json:"jobId"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &started)
	w.runner.Wait()
	if rec := call(http.MethodGet, "/enc/jobs/"+started.JobID, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"completed"`) {
		t.Fatalf("job: %d %s", rec.Code, rec.Body)
	}
	if rec := call(http.MethodPost, "/enc/jobs/"+started.JobID+"/pause", ""); rec.Code != http.StatusConflict {
		t.Fatalf("pause a completed job: %d", rec.Code)
	}
	if rec := call(http.MethodPost, "/enc/jobs/"+started.JobID+"/resume", ""); rec.Code != http.StatusConflict {
		t.Fatalf("resume a completed job: %d", rec.Code)
	}
	if rec := call(http.MethodGet, "/enc/jobs/missing", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown job: %d", rec.Code)
	}
	if rec := call(http.MethodPost, "/enc/jobs/missing/pause", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("pause unknown job: %d", rec.Code)
	}
	if rec := call(http.MethodGet, "/enc/audit?mount=Media", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "rotation.start") {
		t.Fatalf("audit: %d %s", rec.Code, rec.Body)
	}
}

func TestUnderRoot(t *testing.T) {
	cases := []struct {
		paths []string
		want  bool
	}{
		{[]string{"/mnt/media/a"}, true},
		{[]string{"/mnt/media"}, true},
		{[]string{"/mnt/media2/a"}, false},
		{[]string{"", "/other"}, false},
		{[]string{"/other", "/mnt/media/x/y"}, true},
	}
	for _, tc := range cases {
		if got := underRoot("/mnt/media", tc.paths...); got != tc.want {
			t.Fatalf("underRoot(%v) = %v", tc.paths, got)
		}
	}
}
