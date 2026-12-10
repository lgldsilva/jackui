package publicationdrive

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationfence"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

const (
	orphanAccount = "orphan@example.invalid"
	orphanFolder  = "orphan-folder"
	orphanOwner   = int64(9)
)

// orphanDrive is a fake Drive holding files by id: parents, trashed, and
// what the sweep did to them.
type orphanDrive struct {
	mu          sync.Mutex
	account     string
	files       map[string]*orphanFile
	patches     []string
	patchStatus int
	// patchStarted/patchRelease, when set, hold the trash PATCH open.
	patchStarted chan struct{}
	patchRelease chan struct{}
}

type orphanFile struct {
	parent  string
	trashed bool
}

func (d *orphanDrive) handler(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.URL.Path == "/about" {
		_, _ = io.WriteString(w, `{"user":{"emailAddress":"`+d.account+`"}}`)
		return
	}
	id, ok := strings.CutPrefix(r.URL.Path, "/files/")
	f := d.files[id]
	if !ok || f == nil {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		trashed := "false"
		if f.trashed {
			trashed = "true"
		}
		_, _ = io.WriteString(w, `{"id":"`+id+`","size":"7","parents":["`+f.parent+`"],"trashed":`+trashed+`}`)
	case http.MethodPatch:
		if d.patchRelease != nil {
			started, release := d.patchStarted, d.patchRelease
			d.patchStarted, d.patchRelease = nil, nil
			d.mu.Unlock()
			close(started)
			<-release
			d.mu.Lock()
		}
		body, _ := io.ReadAll(r.Body)
		d.patches = append(d.patches, id+" "+string(body))
		if d.patchStatus != 0 {
			w.WriteHeader(d.patchStatus)
			return
		}
		f.trashed = true
		_, _ = io.WriteString(w, `{"id":"`+id+`","trashed":true}`)
	default:
		http.Error(w, "unexpected", http.StatusMethodNotAllowed)
	}
}

type orphanEnv struct {
	db      *sql.DB
	journal *publicationintent.Store
	state   *SQLStateStore
	drive   *orphanDrive
	sweeper *OrphanSweeper
}

func newOrphanEnv(t *testing.T) *orphanEnv {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	state, err := NewSQLStateStore(db, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	journal, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	drive := &orphanDrive{account: orphanAccount, files: map[string]*orphanFile{}}
	srv := httptest.NewServer(http.HandlerFunc(drive.handler))
	t.Cleanup(srv.Close)
	p := &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL + "/upload", Token: "fixture-token", State: state,
		AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}}
	return &orphanEnv{db: db, journal: journal, state: state, drive: drive, sweeper: &OrphanSweeper{DB: db, Provider: p, Grace: time.Nanosecond}}
}

// publishing creates an intent, claims it, journals the pre-generated file
// id as the Drive adapter does before initiating, and returns it.
func (e *orphanEnv) publishing(t *testing.T, id, fileID string) publicationintent.Intent {
	t.Helper()
	ctx := context.Background()
	digest := sha256.Sum256([]byte(id))
	in, err := e.journal.Create(ctx, publicationintent.Intent{ID: id, IdempotencyKey: "client-" + id, OwnerID: orphanOwner,
		SourceNodeID: "node", SourcePath: "/staging/" + id, AssetID: "asset-" + id, AssetVersion: "v", DestinationID: "dest",
		TargetAccountID: orphanAccount, ContentSize: 7, DigestAlgorithm: "sha256", ContentDigest: hex.EncodeToString(digest[:])})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := e.journal.Claim(ctx, in.ID, nodeLeaseOf(t, e.db, "node"), "worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err = e.journal.StartPublishing(ctx, *claimed.Lease)
	if err != nil {
		t.Fatal(err)
	}
	fenced := publicationfence.WithToken(ctx, claimed.Lease.FencingToken)
	if err := e.state.Save(fenced, orphanAccount, "dest", "publication-intent:"+id, UploadState{FileID: fileID, FolderID: orphanFolder}); err != nil {
		t.Fatal(err)
	}
	return claimed
}

func (e *orphanEnv) journaled(t *testing.T, id string) bool {
	t.Helper()
	var n int
	if err := e.db.QueryRowContext(context.Background(), `SELECT count(*) FROM publication_drive_uploads WHERE idempotency_key=$1`, "publication-intent:"+id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// TestSweepTrashesTheFileACancelledIntentLeftAndForgetsIt: the final chunk
// landed after Cancel — the file exists in its folder. The sweep trashes it
// and drops the journal row, so a restage starts over with a fresh id.
// Intents that are still publishing, failed for another reason, or not
// cancelled long enough are left alone.
func TestSweepTrashesTheFileACancelledIntentLeftAndForgetsIt(t *testing.T) {
	e := newOrphanEnv(t)
	ctx := context.Background()
	e.publishing(t, "orphan-a", "file-a")
	e.drive.files["file-a"] = &orphanFile{parent: orphanFolder}
	e.publishing(t, "still-publishing", "file-b")
	e.drive.files["file-b"] = &orphanFile{parent: orphanFolder}
	if _, err := e.journal.Cancel(ctx, orphanOwner, "orphan-a"); err != nil {
		t.Fatal(err)
	}

	res, err := e.sweeper.Sweep(ctx)
	if err != nil || res != (SweepResult{Trashed: 1, Forgotten: 1}) {
		t.Fatalf("Sweep = %+v, %v; want one file trashed and forgotten", res, err)
	}
	if !e.drive.files["file-a"].trashed || len(e.drive.patches) != 1 || !strings.Contains(e.drive.patches[0], `"trashed":true`) {
		t.Fatalf("file-a trashed=%v patches=%v", e.drive.files["file-a"].trashed, e.drive.patches)
	}
	if e.journaled(t, "orphan-a") {
		t.Fatal("the swept intent's journal row survived")
	}
	if !e.journaled(t, "still-publishing") || e.drive.files["file-b"].trashed {
		t.Fatal("a publishing intent was swept")
	}
	// The restage that follows finds no journaled id.
	if _, err := e.journal.Restage(ctx, orphanOwner, "orphan-a"); err != nil {
		t.Fatalf("Restage after the sweep: %v", err)
	}
	if again, err := e.sweeper.Sweep(ctx); err != nil || again != (SweepResult{}) {
		t.Fatalf("second Sweep = %+v, %v; want nothing", again, err)
	}

	// Within the grace period nothing is touched.
	e.publishing(t, "orphan-young", "file-c")
	e.drive.files["file-c"] = &orphanFile{parent: orphanFolder}
	if _, err := e.journal.Cancel(ctx, orphanOwner, "orphan-young"); err != nil {
		t.Fatal(err)
	}
	patient := &OrphanSweeper{DB: e.db, Provider: e.sweeper.Provider}
	if res, err := patient.Sweep(ctx); err != nil || res != (SweepResult{}) || !e.journaled(t, "orphan-young") {
		t.Fatalf("young cancel swept: %+v, %v", res, err)
	}
}

// TestSweepForgetsWithoutTrashingWhatIsNotItsToTrash: a file never created
// (404), already trashed, or moved out of its folder by someone is not
// trashed; only the journal forgets it.
func TestSweepForgetsWithoutTrashingWhatIsNotItsToTrash(t *testing.T) {
	e := newOrphanEnv(t)
	ctx := context.Background()
	e.publishing(t, "never-created", "file-none")
	e.publishing(t, "already-trashed", "file-trashed")
	e.drive.files["file-trashed"] = &orphanFile{parent: orphanFolder, trashed: true}
	e.publishing(t, "moved-away", "file-moved")
	e.drive.files["file-moved"] = &orphanFile{parent: "someone-elses-folder"}
	for _, id := range []string{"never-created", "already-trashed", "moved-away"} {
		if _, err := e.journal.Cancel(ctx, orphanOwner, id); err != nil {
			t.Fatal(err)
		}
	}
	res, err := e.sweeper.Sweep(ctx)
	if err != nil || res != (SweepResult{Forgotten: 3}) {
		t.Fatalf("Sweep = %+v, %v", res, err)
	}
	if len(e.drive.patches) != 0 || e.drive.files["file-moved"].trashed {
		t.Fatalf("patches=%v", e.drive.patches)
	}
}

// TestSweepLeavesTheRowWhenDriveRefuses: another account authenticated, or a
// trash that fails, keeps the journal row for the next sweep.
func TestSweepLeavesTheRowWhenDriveRefuses(t *testing.T) {
	e := newOrphanEnv(t)
	ctx := context.Background()
	e.publishing(t, "orphan-x", "file-x")
	e.drive.files["file-x"] = &orphanFile{parent: orphanFolder}
	if _, err := e.journal.Cancel(ctx, orphanOwner, "orphan-x"); err != nil {
		t.Fatal(err)
	}
	e.drive.account = "someone-else@example.invalid"
	if res, err := e.sweeper.Sweep(ctx); err != nil || res != (SweepResult{Failed: 1}) || !e.journaled(t, "orphan-x") {
		t.Fatalf("account mismatch: %+v, %v", res, err)
	}
	e.drive.account = orphanAccount
	e.drive.patchStatus = http.StatusForbidden
	if res, err := e.sweeper.Sweep(ctx); err != nil || res != (SweepResult{Failed: 1}) || !e.journaled(t, "orphan-x") {
		t.Fatalf("trash refused: %+v, %v", res, err)
	}
	e.drive.patchStatus = http.StatusNotFound
	if res, err := e.sweeper.Sweep(ctx); err != nil || res != (SweepResult{Forgotten: 1}) || e.journaled(t, "orphan-x") {
		t.Fatalf("trash 404: %+v, %v", res, err)
	}
}

// TestSweepSkipsAnIntentSomeoneHoldsAndRefusesWithoutConfig: an intent row
// locked by a concurrent Restage/Claim is skipped (SKIP LOCKED), never
// waited for; a sweeper without its dependencies does nothing.
func TestSweepSkipsAnIntentSomeoneHoldsAndRefusesWithoutConfig(t *testing.T) {
	e := newOrphanEnv(t)
	ctx := context.Background()
	e.publishing(t, "orphan-held", "file-held")
	e.drive.files["file-held"] = &orphanFile{parent: orphanFolder}
	if _, err := e.journal.Cancel(ctx, orphanOwner, "orphan-held"); err != nil {
		t.Fatal(err)
	}
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM publication_intents WHERE id='orphan-held' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	res, err := e.sweeper.Sweep(ctx)
	_ = tx.Rollback()
	if err != nil || res != (SweepResult{}) || e.drive.files["file-held"].trashed {
		t.Fatalf("held intent: %+v, %v", res, err)
	}
	for _, s := range []*OrphanSweeper{nil, {}, {DB: e.db}} {
		if _, err := s.Sweep(ctx); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("%+v: Sweep = %v", s, err)
		}
	}
	readOnly := *e.sweeper.Provider
	readOnly.EnableWrites = false
	if _, err := readOnly.trashOrphan(ctx, orphanAccount, "file-held", orphanFolder); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("writes disabled: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := e.sweeper.Sweep(cancelled); err == nil {
		t.Fatal("Sweep on a cancelled context succeeded")
	}
}

// TestSweepDatabaseFailures: a failed candidate listing is returned; a
// failed lock or journal read counts the intent as failed; a journal row
// that vanished between the listing and the lock is skipped.
func TestSweepDatabaseFailures(t *testing.T) {
	boom := errors.New("connection dropped")
	ctx := context.Background()
	p := &Provider{Token: "t", State: &memoryState{}, EnableWrites: true}
	listing := dbtest.NewFailRowsDBQueries(t, dbtest.QueryResult{Match: "ORDER BY random()", Err: boom})
	if _, err := (&OrphanSweeper{DB: listing.DB, Provider: p}).Sweep(ctx); !errors.Is(err, boom) {
		t.Fatalf("listing failure: %v", err)
	}
	lock := dbtest.NewFailRowsDBQueries(t,
		dbtest.QueryResult{Match: "ORDER BY random()", Rows: [][]any{{"intent-1"}}},
		dbtest.QueryResult{Match: "SKIP LOCKED", Err: boom})
	if res, err := (&OrphanSweeper{DB: lock.DB, Provider: p}).Sweep(ctx); err != nil || res != (SweepResult{Failed: 1}) {
		t.Fatalf("lock failure: %+v, %v", res, err)
	}
	journal := dbtest.NewFailRowsDBQueries(t,
		dbtest.QueryResult{Match: "ORDER BY random()", Rows: [][]any{{"intent-1"}}},
		dbtest.QueryResult{Match: "SKIP LOCKED", Rows: [][]any{{orphanAccount, "dest"}}},
		dbtest.QueryResult{Match: "drive_file_id", Err: boom})
	if res, err := (&OrphanSweeper{DB: journal.DB, Provider: p}).Sweep(ctx); err != nil || res != (SweepResult{Failed: 1}) {
		t.Fatalf("journal failure: %+v, %v", res, err)
	}
	vanished := dbtest.NewFailRowsDBQueries(t,
		dbtest.QueryResult{Match: "ORDER BY random()", Rows: [][]any{{"intent-1"}}},
		dbtest.QueryResult{Match: "SKIP LOCKED", Rows: [][]any{{orphanAccount, "dest"}}},
		dbtest.QueryResult{Match: "drive_file_id"})
	if res, err := (&OrphanSweeper{DB: vanished.DB, Provider: p}).Sweep(ctx); err != nil || res != (SweepResult{}) {
		t.Fatalf("vanished journal row: %+v, %v", res, err)
	}
	// Drive unreachable (no trusted origin configured): the intent waits.
	unreachable := dbtest.NewFailRowsDBQueries(t,
		dbtest.QueryResult{Match: "ORDER BY random()", Rows: [][]any{{"intent-1"}}},
		dbtest.QueryResult{Match: "SKIP LOCKED", Rows: [][]any{{orphanAccount, "dest"}}},
		dbtest.QueryResult{Match: "drive_file_id", Rows: [][]any{{"file-1", orphanFolder}}})
	if res, err := (&OrphanSweeper{DB: unreachable.DB, Provider: &Provider{BaseURL: "http://example.invalid", Token: "t", State: &memoryState{}, EnableWrites: true}}).Sweep(ctx); err != nil || res != (SweepResult{Failed: 1}) || unreachable.Execs() != 0 {
		t.Fatalf("unreachable Drive: %+v, %v, execs=%d", res, err, unreachable.Execs())
	}
}

// TestSweepIsNotStarvedByIntentsThatKeepFailing: more permanently failing
// intents than one batch holds never keep a sweepable one from its turn.
func TestSweepIsNotStarvedByIntentsThatKeepFailing(t *testing.T) {
	e := newOrphanEnv(t)
	ctx := context.Background()
	e.sweeper.Batch = 2
	for _, id := range []string{"stuck-1", "stuck-2", "stuck-3"} {
		e.publishing(t, id, "file-"+id)
		e.drive.files["file-"+id] = &orphanFile{parent: orphanFolder}
		if _, err := e.journal.Cancel(ctx, orphanOwner, id); err != nil {
			t.Fatal(err)
		}
	}
	e.publishing(t, "sweepable", "file-ok")
	e.drive.files["file-ok"] = &orphanFile{parent: orphanFolder}
	if _, err := e.journal.Cancel(ctx, orphanOwner, "sweepable"); err != nil {
		t.Fatal(err)
	}
	// The stuck ones were cancelled first (oldest), and Drive refuses them.
	failing := &failingTrash{inner: e.drive, fail: map[string]bool{"file-stuck-1": true, "file-stuck-2": true, "file-stuck-3": true}}
	srv := httptest.NewServer(http.HandlerFunc(failing.handler))
	t.Cleanup(srv.Close)
	e.sweeper.Provider.Client, e.sweeper.Provider.BaseURL = srv.Client(), srv.URL
	for i := 0; i < 60 && e.journaled(t, "sweepable"); i++ {
		if _, err := e.sweeper.Sweep(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if e.journaled(t, "sweepable") || !e.drive.files["file-ok"].trashed {
		t.Fatal("the sweepable orphan was starved by the failing ones")
	}
}

// failingTrash answers 403 to the trash of the files in fail.
type failingTrash struct {
	inner *orphanDrive
	fail  map[string]bool
}

func (f *failingTrash) handler(w http.ResponseWriter, r *http.Request) {
	if id, ok := strings.CutPrefix(r.URL.Path, "/files/"); ok && r.Method == http.MethodPatch && f.fail[id] {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	f.inner.handler(w, r)
}

// TestRestageWaitsForTheSweepAndStartsFromAFreshID: the sweep holds the
// intent row locked across the trash; a concurrent Restage blocks until the
// sweep commits, then finds no journaled id — the old file id is never
// reused for the restaged upload.
func TestRestageWaitsForTheSweepAndStartsFromAFreshID(t *testing.T) {
	e := newOrphanEnv(t)
	ctx := context.Background()
	e.publishing(t, "racing", "file-racing")
	e.drive.files["file-racing"] = &orphanFile{parent: orphanFolder}
	if _, err := e.journal.Cancel(ctx, orphanOwner, "racing"); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	e.drive.mu.Lock()
	e.drive.patchStarted, e.drive.patchRelease = started, release
	e.drive.mu.Unlock()
	swept := make(chan SweepResult, 1)
	go func() {
		res, _ := e.sweeper.Sweep(ctx)
		swept <- res
	}()
	<-started
	restaged := make(chan error, 1)
	go func() {
		_, err := e.journal.Restage(ctx, orphanOwner, "racing")
		restaged <- err
	}()
	select {
	case err := <-restaged:
		t.Fatalf("Restage returned (%v) while the sweep held the intent", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if res := <-swept; res != (SweepResult{Trashed: 1, Forgotten: 1}) {
		t.Fatalf("Sweep = %+v", res)
	}
	if err := <-restaged; err != nil {
		t.Fatalf("Restage after the sweep: %v", err)
	}
	if e.journaled(t, "racing") {
		t.Fatal("the restaged intent still finds the swept file id")
	}
	if st, err := e.state.Load(ctx, orphanAccount, "dest", "publication-intent:racing"); err != nil || st.FileID != "" {
		t.Fatalf("journal Load after the sweep = %+v, %v; want no file id (a fresh one will be generated)", st, err)
	}
}
