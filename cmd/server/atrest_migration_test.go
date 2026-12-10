package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/vault"
)

// migrationWorld is one encrypted mount (plaintext library) on a real store.
type migrationWorld struct {
	store  *vault.Store
	runner *migrationRunner
	root   string
	mounts func() []config.ExternalMount
}

func newMigrationWorld(t *testing.T) *migrationWorld {
	t.Helper()
	pool := dbtest.NewIsolatedDB(t)
	mk, err := vault.NewMasterKey(bytes.Repeat([]byte{7}, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	store, err := vault.NewStore(pool, mk)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "Media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	mounts := migrationMounts(root)
	w := &migrationWorld{store: store, root: root, mounts: mounts}
	w.runner = newMigrationRunner(store, newAtRestStorageResolver(store, mounts), mounts)
	t.Cleanup(w.runner.Shutdown)
	return w
}

func migrationMounts(root string) func() []config.ExternalMount {
	return func() []config.ExternalMount {
		return []config.ExternalMount{
			{Name: "Media", Path: root, Encrypt: true},
			{Name: "Plain", Path: filepath.Join(root, "plain")},
		}
	}
}

func writePlain(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func waitState(t *testing.T, r *migrationRunner, mount string, want ...string) migrationStatus {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last migrationStatus
	for time.Now().Before(deadline) {
		last, _ = r.Snapshot(context.Background(), mount)
		for _, w := range want {
			if last.State == w {
				return last
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("migration %q never reached %v (last %+v)", mount, want, last)
	return migrationStatus{}
}

// assertNoPlaintext fails on any regular file under root that is neither
// namespace metadata nor a container.
func assertNoPlaintext(t *testing.T, root string) int {
	t.Helper()
	var containers int
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || d.Name() == atrest.MarkerName || d.Name() == atrest.IndexName {
			return werr
		}
		f, oerr := os.Open(path)
		if oerr != nil {
			return oerr
		}
		defer f.Close()
		head := make([]byte, len(atrest.Magic))
		if _, rerr := f.Read(head); rerr != nil {
			return rerr
		}
		if !atrest.IsEncrypted(head) {
			t.Fatalf("%s is not a container", path)
		}
		containers++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return containers
}

func TestMigrationRunnerMigratesMount(t *testing.T) {
	w := newMigrationWorld(t)
	writePlain(t, w.root, "a.txt", []byte("alpha"))
	writePlain(t, w.root, "Movies/b.mkv", bytes.Repeat([]byte("m"), 40<<10))
	ctx := context.Background()
	if files, size, err := w.runner.LegacyCount(ctx, "Media"); err != nil || files != 2 || size != 5+40<<10 {
		t.Fatalf("legacy before = %d files, %d bytes, %v", files, size, err)
	}
	st, err := w.runner.Start(ctx, "Media")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if st.State != vault.JobRunning || st.JobID == "" {
		t.Fatalf("initial status = %+v", st)
	}
	w.runner.Wait()
	done := waitState(t, w.runner, "Media", vault.JobCompleted)
	if done.FilesDone != 2 || done.FilesTotal != 2 || done.BytesDone != done.BytesTotal || done.Current != "" {
		t.Fatalf("completed = %+v", done)
	}
	if _, err := os.Stat(filepath.Join(w.root, "Movies", atrest.MarkerName)); err != nil {
		t.Fatalf("adopted Movies dir has no marker: %v", err)
	}
	if n := assertNoPlaintext(t, w.root); n != 2 {
		t.Fatalf("containers = %d, want 2", n)
	}
	if files, _, err := w.runner.LegacyCount(ctx, "Media"); err != nil || files != 0 {
		t.Fatalf("legacy after = %d, %v", files, err)
	}
	if w.runner.Running("Media") {
		t.Fatal("a completed migration reports running")
	}
}

func TestMigrationRunnerRejectsPlainMount(t *testing.T) {
	w := newMigrationWorld(t)
	ctx := context.Background()
	if _, err := w.runner.Start(ctx, "Plain"); !errors.Is(err, ErrMigrationMount) {
		t.Fatalf("plain mount start: %v, want ErrMigrationMount", err)
	}
	if _, _, err := w.runner.LegacyCount(ctx, "Plain"); !errors.Is(err, ErrMigrationMount) {
		t.Fatalf("plain mount count: %v", err)
	}
	if st, _ := w.runner.Snapshot(ctx, "Plain"); st.State != vault.JobIdle {
		t.Fatalf("plain mount state = %q", st.State)
	}
	if st, err := w.runner.Pause(ctx, "Media"); err != nil || st.State != vault.JobIdle {
		t.Fatalf("pause with no job = %+v, %v", st, err)
	}
	if w.runner.Running("Media") {
		t.Fatal("no job reports running")
	}
}

func TestMigrationRunnerPausesAndResumes(t *testing.T) {
	w := newMigrationWorld(t)
	data := bytes.Repeat([]byte("p"), 6<<20)
	writePlain(t, w.root, "big.bin", data)
	// Hold the first run at its first progress update until it is paused, so
	// a fast disk cannot finish the job before Pause lands.
	flowing := make(chan struct{})
	var hold sync.Once
	w.runner.onProgress = func(ctx context.Context) {
		hold.Do(func() {
			close(flowing)
			<-ctx.Done()
		})
	}
	ctx := context.Background()
	if _, err := w.runner.Start(ctx, "Media"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-flowing:
	case <-time.After(10 * time.Second):
		t.Fatal("the migration never reported progress")
	}
	if !w.runner.Running("Media") {
		t.Fatal("a running migration is not reported running")
	}
	if _, err := w.runner.Start(ctx, "Media"); !errors.Is(err, vault.ErrJobActive) {
		t.Fatalf("second start = %v, want ErrJobActive", err)
	}
	st, err := w.runner.Pause(ctx, "Media")
	if err != nil || st.State != vault.JobPaused {
		t.Fatalf("paused state = %+v, %v", st, err)
	}
	w.runner.Wait()
	got, err := os.ReadFile(filepath.Join(w.root, "big.bin"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("source after pause: %d bytes, %v", len(got), err)
	}
	if _, err := w.runner.Start(ctx, "Media"); err != nil {
		t.Fatalf("resume: %v", err)
	}
	w.runner.Wait()
	if done := waitState(t, w.runner, "Media", vault.JobCompleted); done.FilesDone != 1 {
		t.Fatalf("resumed = %+v", done)
	}
}

// A job whose holder crashed (row running, lease held by a dead owner) is
// resumed by the Sweep of another instance once the lease expires.
func TestMigrationSweepTakesOverAnOrphanedJob(t *testing.T) {
	w := newMigrationWorld(t)
	writePlain(t, w.root, "x/y.txt", []byte("orphaned"))
	ctx := context.Background()
	if _, _, _, err := w.runner.resolver.NamespaceFor("Media"); err != nil {
		t.Fatal(err)
	}
	job, err := w.store.BeginMigration(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.store.AcquireLease(ctx, job.ID, "dead-instance", time.Second); err != nil {
		t.Fatal(err)
	}
	if err := w.runner.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	w.runner.Wait()
	if st, _ := w.runner.Snapshot(ctx, "Media"); st.State != vault.JobRunning || st.FilesDone != 0 {
		t.Fatalf("a live lease was taken over: %+v", st)
	}
	time.Sleep(1200 * time.Millisecond)
	if err := w.runner.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	w.runner.Wait()
	if st := waitState(t, w.runner, "Media", vault.JobCompleted); st.FilesDone != 1 {
		t.Fatalf("taken-over job = %+v", st)
	}
	assertNoPlaintext(t, w.root)
}

// A rotation and a migration never own the same mount at once.
func TestMigrationAndRotationExcludeEachOther(t *testing.T) {
	w := newMigrationWorld(t)
	ctx := context.Background()
	if _, _, _, err := w.runner.resolver.NamespaceFor("Media"); err != nil {
		t.Fatal(err)
	}
	job, err := w.store.BeginMigration(ctx, "Media")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.BeginRotation(ctx, "Media"); !errors.Is(err, vault.ErrOtherJobActive) {
		t.Fatalf("rotation during a migration = %v", err)
	}
	if err := w.store.RequestPause(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.BeginRotation(ctx, "Media"); err != nil {
		t.Fatalf("rotation after the pause: %v", err)
	}
	if _, err := w.store.BeginMigration(ctx, "Media"); !errors.Is(err, vault.ErrOtherJobActive) {
		t.Fatalf("migration during a rotation = %v", err)
	}
}

func TestMigrationRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := newMigrationWorld(t)
	writePlain(t, w.root, "one.txt", []byte("1"))
	r := gin.New()
	r.GET("/enc/migration", atRestMigrationStatus(w.runner))
	r.POST("/enc/migration", atRestMigrationStart(w.runner))
	r.POST("/enc/migration/pause", atRestMigrationPause(w.runner))
	call := func(method, url, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	cases := []struct {
		method, url, body string
		code              int
		contains          string
	}{
		{http.MethodPost, "/enc/migration", `{}`, http.StatusBadRequest, "mount is required"},
		{http.MethodPost, "/enc/migration", `{"mount":"Plain"}`, http.StatusBadRequest, "not configured"},
		{http.MethodPost, "/enc/migration/pause", `{}`, http.StatusBadRequest, "mount is required"},
		{http.MethodPost, "/enc/migration/pause", `{"mount":"Media"}`, http.StatusOK, `"idle"`},
		{http.MethodGet, "/enc/migration", "", http.StatusOK, `"Media"`},
		{http.MethodGet, "/enc/migration?mount=Media&legacy=1", "", http.StatusOK, `"legacyFiles":1`},
		{http.MethodGet, "/enc/migration?mount=Plain&legacy=1", "", http.StatusBadRequest, "not configured"},
		{http.MethodPost, "/enc/migration", `{"mount":"Media"}`, http.StatusAccepted, `"running"`},
	}
	for _, tc := range cases {
		rec := call(tc.method, tc.url, tc.body)
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.contains) {
			t.Fatalf("%s %s %s = %d %s", tc.method, tc.url, tc.body, rec.Code, rec.Body)
		}
	}
	w.runner.Wait()
	if rec := call(http.MethodGet, "/enc/migration?mount=Media&legacy=1", ""); !strings.Contains(rec.Body.String(), `"legacyFiles":0`) ||
		!strings.Contains(rec.Body.String(), `"completed"`) {
		t.Fatalf("after: %d %s", rec.Code, rec.Body)
	}
}

func TestMigrationErrorCodes(t *testing.T) {
	for err, want := range map[error]int{
		ErrMigrationMount:       http.StatusBadRequest,
		vault.ErrJobActive:      http.StatusConflict,
		vault.ErrOtherJobActive: http.StatusConflict,
		ErrMountRotating:        http.StatusConflict,
		errors.New("disk"):      http.StatusInternalServerError,
	} {
		if got := migrationErrorCode(err); got != want {
			t.Fatalf("%v → %d, want %d", err, got, want)
		}
	}
}

// migrationLookup is a fixed-key scope lookup for tests that need no store.
type migrationLookup struct{ key []byte }

func (m *migrationLookup) Scope(_ context.Context, name string) (vault.Scope, []byte, error) {
	return vault.Scope{ID: "id-" + name, MountName: name}, m.key, nil
}

// A rotation refused because a migration owns the mount answers 409, not 500.
func TestRotationErrorMapsAMigrationConflict(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for err, want := range map[error]int{
		vault.ErrOtherJobActive: http.StatusConflict,
		vault.ErrJobNotFound:    http.StatusNotFound,
		vault.ErrScopeMissing:   http.StatusNotFound,
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		respondRotationError(c, err)
		if rec.Code != want {
			t.Fatalf("%v → %d, want %d", err, rec.Code, want)
		}
	}
}
