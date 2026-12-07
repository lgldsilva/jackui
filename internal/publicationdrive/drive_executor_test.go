package publicationdrive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// Integration of the real Drive adapter over HTTP with the real executor and
// its PostgreSQL stores (intent journal and the encrypted upload journal), on
// the SNAPSHOT path (StreamStager == nil). The reconciliation marker is not
// injected: it is produced by the adapter from Drive's documented HTTP 409.

const (
	executorAccount = "drive-executor@example.invalid"
	executorDest    = "drive-library-executor"
	executorFile    = "executor-pregenerated-file-id"
	executorRev     = "revision-executor-original"
)

// executorDrive is a minimal Drive for one file whose content was already
// uploaded by a previous worker: the pre-generated file id exists, its head is
// the journaled revision, the resumable session is gone (probe answers 404) and
// a re-initiation answers the documented 409. metadataMissOnce makes the next
// metadata read answer 404 (a transient miss on the idempotency lookup).
// Everything the adapter sent is recorded in order, so a test can prove no
// body byte ever left the executor.
type executorDrive struct {
	srv         *httptest.Server
	content     []byte
	mu          sync.Mutex
	events      []string
	metadata404 int
	dataPuts    int32
	bodyBytes   int64
	initiations int32
	patches     int32
	probes      int32
	mediaGets   int32
	// dataPUT409: the data PUT consumes the whole body and then answers 409
	// (the pre-generated id is new, so the session initiates normally).
	dataPUT409 bool
	// head is the file's current head revision (default executorRev); an
	// update session's completion makes it executorRecoveredRev.
	head string
}

const executorRecoveredRev = "revision-executor-recovered"

func newExecutorDrive(t *testing.T, content []byte) *executorDrive {
	t.Helper()
	d := &executorDrive{content: content, head: executorRev}
	d.srv = httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.srv.Close)
	return d
}

func (d *executorDrive) record(event string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, event)
}

func (d *executorDrive) snapshotEvents() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.events...)
}

func (d *executorDrive) provider(state StateStore) *Provider {
	return &Provider{Client: d.srv.Client(), BaseURL: d.srv.URL, UploadURL: d.srv.URL + "/upload", Token: "fixture-token", State: state,
		AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}}
}

func (d *executorDrive) fileJSON() string {
	size := len(d.content)
	d.mu.Lock()
	head := d.head
	d.mu.Unlock()
	return `{"id":"` + executorFile + `","size":"` + fmt.Sprint(size) + `","mimeType":"application/octet-stream","headRevisionId":"` + head + `","parents":["folder-id"]}`
}

func (d *executorDrive) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer fixture-token" {
		d.record("unauthorized:" + r.Method + " " + r.URL.Path)
		http.Error(w, "missing bearer", http.StatusUnauthorized)
		return
	}
	filePath := "/files/" + executorFile
	revPath := filePath + "/revisions/" + executorRev
	if rev := strings.TrimPrefix(r.URL.Path, filePath+"/revisions/"); rev == executorRecoveredRev {
		revPath = r.URL.Path
	}
	revID := strings.TrimPrefix(revPath, filePath+"/revisions/")
	switch {
	case r.URL.Path == "/about":
		d.record("about")
		_, _ = io.WriteString(w, `{"user":{"emailAddress":"`+executorAccount+`"}}`)
	case r.Method == http.MethodGet && r.URL.Path == filePath && r.URL.Query().Get("alt") == "":
		d.mu.Lock()
		miss := d.metadata404 > 0
		if miss {
			d.metadata404--
		}
		d.mu.Unlock()
		if miss {
			d.record("metadata:404")
			http.Error(w, "file not found (transient)", http.StatusNotFound)
			return
		}
		d.record("metadata:200")
		_, _ = io.WriteString(w, d.fileJSON())
	case r.Method == http.MethodGet && r.URL.Path == revPath && r.URL.Query().Get("alt") == "media":
		atomic.AddInt32(&d.mediaGets, 1)
		d.record("revision:media")
		_, _ = w.Write(d.content)
	case r.Method == http.MethodGet && r.URL.Path == revPath:
		keep := atomic.LoadInt32(&d.patches) > 0
		d.record(fmt.Sprintf("revision:keep=%t", keep))
		_, _ = io.WriteString(w, fmt.Sprintf(`{"id":%q,"size":"%d","keepForever":%t}`, revID, len(d.content), keep))
	case r.Method == http.MethodPatch && r.URL.Path == revPath:
		// The pin must be exactly keepForever=true on the journaled revision:
		// any other body is refused, so a missing or altered pin fails the test
		// instead of being confirmed.
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<10))
		if string(bytes.TrimSpace(body)) != `{"keepForever":true}` {
			d.record("unexpected:patch " + string(body))
			http.Error(w, "pin must be exactly keepForever:true", http.StatusBadRequest)
			return
		}
		atomic.AddInt32(&d.patches, 1)
		d.record("revision:patch:" + revID)
		_, _ = io.WriteString(w, fmt.Sprintf(`{"id":%q,"size":"%d","keepForever":true}`, revID, len(d.content)))
	case r.Method == http.MethodPatch && r.URL.Path == "/upload/files/"+executorFile:
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Query().Get("uploadType") != "resumable" || r.Header.Get("X-Upload-Content-Length") != fmt.Sprint(len(d.content)) {
			d.record("unexpected:update-initiate")
			http.Error(w, "bad update initiation", http.StatusBadRequest)
			return
		}
		d.record("update:initiate")
		w.Header().Set("Location", d.srv.URL+"/session/update")
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPut && r.URL.Path == "/session/update":
		n, _ := io.Copy(io.Discard, r.Body)
		if strings.HasPrefix(r.Header.Get("Content-Range"), "bytes */") {
			d.record("update:probe:308")
			w.WriteHeader(http.StatusPermanentRedirect)
			return
		}
		atomic.AddInt64(&d.bodyBytes, n)
		d.record("update:DATA-PUT")
		d.mu.Lock()
		d.head = executorRecoveredRev
		d.mu.Unlock()
		_, _ = io.WriteString(w, `{"id":"`+executorFile+`","size":"`+fmt.Sprint(len(d.content))+`","headRevisionId":"`+executorRecoveredRev+`"}`)
	case r.Method == http.MethodGet && r.URL.Path == "/files/generateIds":
		d.record("generateIds")
		_, _ = io.WriteString(w, `{"ids":["`+executorFile+`"]}`)
	case r.Method == http.MethodPost && r.URL.Path == "/upload/files":
		// The 409 is Drive's answer for the pre-generated id that already
		// exists, bound to the physical folder: the re-initiation must carry
		// exactly that id, that parent, this operation's key and the manifest
		// size, otherwise it is not this operation's session and the fake
		// refuses it instead of answering 409.
		atomic.AddInt32(&d.initiations, 1)
		var meta struct {
			ID       string   `json:"id"`
			Name     string   `json:"name"`
			Parents  []string `json:"parents"`
			MimeType string   `json:"mimeType"`
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<10))
		if err := json.Unmarshal(bytes.TrimSpace(body), &meta); err != nil || meta.ID != executorFile || len(meta.Parents) != 1 || meta.Parents[0] != "folder-id" ||
			meta.MimeType != "application/octet-stream" || meta.Name != "publication-intent:drive-executor-intent" ||
			r.Header.Get("X-Upload-Content-Length") != fmt.Sprint(len(d.content)) || r.Header.Get("X-Upload-Content-Type") != "application/octet-stream" ||
			r.URL.Query().Get("uploadType") != "resumable" {
			d.record("unexpected:initiate " + string(body))
			http.Error(w, "initiation does not match the journaled file, folder, key or size", http.StatusBadRequest)
			return
		}
		if d.dataPUT409 {
			d.record("initiate:200")
			w.Header().Set("Location", d.srv.URL+"/session/executor")
			w.WriteHeader(http.StatusOK)
			return
		}
		d.record("initiate:409")
		http.Error(w, "file id already used", http.StatusConflict)
	case r.Method == http.MethodPut && r.URL.Path == "/session/executor":
		n, _ := io.Copy(io.Discard, r.Body)
		atomic.AddInt64(&d.bodyBytes, n)
		if rangeHdr := r.Header.Get("Content-Range"); strings.HasPrefix(rangeHdr, "bytes */") {
			if rangeHdr != fmt.Sprintf("bytes */%d", len(d.content)) || n != 0 {
				d.record("unexpected:probe " + rangeHdr)
				http.Error(w, "status probe must carry no body and the manifest size", http.StatusBadRequest)
				return
			}
			atomic.AddInt32(&d.probes, 1)
			if d.dataPUT409 {
				// Nothing received yet: 308 without Range means offset 0.
				d.record("session:probe:308")
				w.WriteHeader(http.StatusPermanentRedirect)
				return
			}
			d.record("session:probe:404")
			http.Error(w, "session expired", http.StatusNotFound)
			return
		}
		atomic.AddInt32(&d.dataPuts, 1)
		// The 409 is Drive's answer to THIS operation's data PUT only when the
		// chunk is exactly the manifest's single range from byte zero (what the
		// adapter sends after a 308 at offset 0). Any other Content-Range is not
		// the PUT under test: the fake refuses it with 400 and records it as
		// unexpected, so it can never be mistaken for the documented conflict.
		if rangeHdr := r.Header.Get("Content-Range"); d.dataPUT409 && rangeHdr == fmt.Sprintf("bytes 0-%d/%d", len(d.content)-1, len(d.content)) {
			d.record("session:DATA-PUT:409")
			http.Error(w, "conflict after the body was consumed", http.StatusConflict)
			return
		}
		d.record("unexpected:data-put " + r.Header.Get("Content-Range"))
		http.Error(w, "data PUT is not this operation's chunk", http.StatusBadRequest)
	default:
		d.record("unexpected:" + r.Method + " " + r.URL.Path)
		http.NotFound(w, r)
	}
}

// fileSnapshotStager is the executor's Stager for the snapshot path: it opens
// the staged file read-only and counts the opens.
type fileSnapshotStager struct {
	path  string
	opens int32
}

func (s *fileSnapshotStager) Open(context.Context, string, string, string, string) (io.ReadCloser, error) {
	atomic.AddInt32(&s.opens, 1)
	return os.Open(s.path)
}

type allowAuthorizer struct{}

func (allowAuthorizer) Authorize(context.Context, publicationintent.Authorization) error { return nil }

// seedDriveJournal writes the upload journal a previous worker left behind:
// the pre-generated file id bound to the physical folder, the revision Drive
// reported for the bytes it uploaded (captured from the completion response)
// and the resumable session, which has expired on Drive since.
func seedDriveJournal(t *testing.T, db *sql.DB, account, destination, intentID, sessionURL string) {
	t.Helper()
	seedDriveJournalRevision(t, db, account, destination, intentID, sessionURL, executorRev)
}

// seedDriveJournalRevision is seedDriveJournal with the journaled revision
// given ("" for a lost acknowledgement: no evidence of the created revision).
func seedDriveJournalRevision(t *testing.T, db *sql.DB, account, destination, intentID, sessionURL, revision string) {
	t.Helper()
	key := "publication-intent:" + intentID
	journal := &SQLStateStore{key: []byte("0123456789abcdef0123456789abcdef")}
	ciphertext, err := journal.encrypt(account, destination, key, "folder-id", sessionURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), `INSERT INTO publication_drive_uploads(account_id,destination_id,idempotency_key,drive_file_id,drive_folder_id,drive_id,revision_id,fencing_token,resumable_session_ciphertext) VALUES($1,$2,$3,$4,'folder-id','',$5,1,$6)`,
		account, destination, key, executorFile, revision, ciphertext); err != nil {
		t.Fatal(err)
	}
}

// TestExecutorSnapshot409ThroughDriveAdapterReconcilesWithoutResendingBody:
// no StreamStager. The previous worker uploaded the bytes and journaled the
// revision but its acknowledgement never reached the executor. On the retry,
// the idempotency lookup's metadata read misses once (HTTP 404), the snapshot
// is validated, and the adapter's Upload ends on Drive's documented HTTP 409
// (the session is gone, the pre-generated file id exists): the adapter
// reports the explicit reconciliation for the JOURNALED revision, which the
// executor accepts only through the common RemoteCreated path and the exact
// readback. Nothing of the body is ever sent again.
func TestExecutorSnapshot409ThroughDriveAdapterReconcilesWithoutResendingBody(t *testing.T) {
	content := []byte("snapshot bytes a previous worker uploaded before its acknowledgement was lost")
	db := dbtest.NewIsolatedDB(t)
	journal, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	driveState, err := NewSQLStateStore(db, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	d := newExecutorDrive(t, content)
	provider := d.provider(driveState)
	ctx := context.Background()

	path := filepath.Join(t.TempDir(), "staged.bin")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	created, err := journal.Create(ctx, publicationintent.Intent{
		ID: "drive-executor-intent", IdempotencyKey: "client-key-executor", OwnerID: 0,
		SourceNodeID: "node", SourcePath: path, AssetID: "asset", AssetVersion: "version",
		DestinationID: executorDest, TargetAccountID: executorAccount,
		ContentSize: int64(len(content)), DigestAlgorithm: "sha256", ContentDigest: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	seedDriveJournal(t, db, executorAccount, executorDest, created.ID, d.srv.URL+"/session/executor")
	stager := &fileSnapshotStager{path: path}
	executor := &publicationintent.Executor{Store: journal, Provider: provider, Stager: stager, Authorizer: allowAuthorizer{}, LeaseTTL: time.Minute, SnapshotDir: t.TempDir(), Node: nodeLeaseOf(t, db, "node")}
	if executor.StreamStager != nil {
		t.Fatal("this regression is the snapshot path: StreamStager must be nil")
	}

	d.mu.Lock()
	d.metadata404 = 1 // the idempotency lookup's metadata read misses once
	d.mu.Unlock()
	in, err := executor.Execute(ctx, 0, created.ID, "worker-retry")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if in.State != publicationintent.RemoteVerified || in.Remote == nil || in.Remote.AccountID != executorAccount || in.Remote.ObjectID != executorFile || in.Remote.Version != executorRev {
		t.Fatalf("state=%s remote=%+v, want %s at %s verified", in.State, in.Remote, executorFile, executorRev)
	}
	if in.Verification == nil || in.Verification.Method != publicationintent.EvidenceExactVersionFullRead || in.Verification.Digest != hex.EncodeToString(sum[:]) {
		t.Fatalf("verification=%+v, want the exact-version full read of the manifest digest", in.Verification)
	}

	// What Drive saw: the lookup's transient 404, then the snapshot upload's
	// probe (expired session), the re-initiation answered 409, the pin of the
	// journaled revision, and the readback. Never a data PUT, never a byte of
	// the body, never a new file id. (Every metadata/revision read of the
	// adapter is preceded by its own account check, hence the "about" events.)
	events := d.snapshotEvents()
	prefix := []string{"about", "about", "metadata:404", "about", "session:probe:404", "initiate:409", "about", "metadata:200", "about", "revision:keep=false", "revision:patch:" + executorRev, "about", "metadata:200"}
	if len(events) < len(prefix) || strings.Join(events[:len(prefix)], " ") != strings.Join(prefix, " ") {
		t.Fatalf("events=%v\nwant prefix %v (lookup 404, expired-session probe, 409, pin of the journaled revision)", events, prefix)
	}
	for _, event := range events {
		if strings.HasPrefix(event, "session:DATA-PUT") || strings.HasPrefix(event, "unexpected") || strings.HasPrefix(event, "unauthorized") || strings.HasPrefix(event, "generateIds") {
			t.Fatalf("forbidden effect %q in %v", event, events)
		}
	}
	// The lookup missed exactly once, and the readback of the exact revision
	// happened only after that revision was pinned.
	misses, patchAt, mediaAt := 0, -1, -1
	for i, event := range events {
		switch event {
		case "metadata:404":
			misses++
		case "revision:patch:" + executorRev:
			patchAt = i
		case "revision:media":
			mediaAt = i
		}
	}
	if misses != 1 || patchAt < 0 || mediaAt < patchAt {
		t.Fatalf("metadata404=%d patchAt=%d mediaAt=%d, want one lookup miss and the readback after the pin (%v)", misses, patchAt, mediaAt, events)
	}
	if initiations, probes, patches := atomic.LoadInt32(&d.initiations), atomic.LoadInt32(&d.probes), atomic.LoadInt32(&d.patches); initiations != 1 || probes != 1 || patches != 1 {
		t.Fatalf("initiations=%d probes=%d patches=%d, want one expired-session probe, one 409 re-initiation and one pin of the journaled revision (%v)", initiations, probes, patches, events)
	}
	if dataPuts, bodyBytes := atomic.LoadInt32(&d.dataPuts), atomic.LoadInt64(&d.bodyBytes); dataPuts != 0 || bodyBytes != 0 {
		t.Fatalf("dataPuts=%d bodyBytes=%d, want the body never resent", dataPuts, bodyBytes)
	}
	if media := atomic.LoadInt32(&d.mediaGets); media != 1 {
		t.Fatalf("mediaGets=%d, want exactly one exact-version read", media)
	}
	if opens := atomic.LoadInt32(&stager.opens); opens != 1 {
		t.Fatalf("snapshot stager opened %d times, want exactly one validated snapshot", opens)
	}

	// The journal still binds the operation to the journaled revision and the
	// (expired) session; the reconciliation wrote nothing.
	state, err := driveState.Load(ctx, executorAccount, executorDest, "publication-intent:"+created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.FileID != executorFile || state.FolderID != "folder-id" || state.RevisionID != executorRev || state.SessionURL != d.srv.URL+"/session/executor" {
		t.Fatalf("journal state=%+v, want the previous worker's binding untouched", state)
	}
	persisted, err := journal.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.State != publicationintent.RemoteVerified || persisted.Remote == nil || persisted.Remote.Version != executorRev || persisted.Lease != nil {
		t.Fatalf("persisted state=%s remote=%+v lease=%+v", persisted.State, persisted.Remote, persisted.Lease)
	}

	// A further attempt is a no-op: no new provider call at all.
	before := len(d.snapshotEvents())
	again, err := executor.Execute(ctx, 0, created.ID, "worker-again")
	if err != nil || again.State != publicationintent.RemoteVerified || len(d.snapshotEvents()) != before {
		t.Fatalf("second Execute: state=%s err=%v events before=%d after=%d", again.State, err, before, len(d.snapshotEvents()))
	}
}

// TestExecutorSnapshotDataPUT409IsAConflictNotAReconciliation: the snapshot
// path against the real adapter. Drive's data PUT consumed the whole body and
// answered 409. The adapter must surface the conflict (HTTP 409), never the
// reconciliation marker whose contract says the body was not read: the
// executor leaves the intent publishing with nothing recorded, nothing is
// pinned or read back, and the body WAS sent exactly once.
func TestExecutorSnapshotDataPUT409IsAConflictNotAReconciliation(t *testing.T) {
	content := []byte("snapshot bytes Drive accepted in full before answering 409")
	db := dbtest.NewIsolatedDB(t)
	journal, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	driveState, err := NewSQLStateStore(db, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	d := newExecutorDrive(t, content)
	d.dataPUT409 = true
	provider := d.provider(driveState)
	ctx := context.Background()

	path := filepath.Join(t.TempDir(), "staged.bin")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	created, err := journal.Create(ctx, publicationintent.Intent{
		ID: "drive-executor-intent", IdempotencyKey: "client-key-executor", OwnerID: 0,
		SourceNodeID: "node", SourcePath: path, AssetID: "asset", AssetVersion: "version",
		DestinationID: executorDest, TargetAccountID: executorAccount,
		ContentSize: int64(len(content)), DigestAlgorithm: "sha256", ContentDigest: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	stager := &fileSnapshotStager{path: path}
	executor := &publicationintent.Executor{Store: journal, Provider: provider, Stager: stager, Authorizer: allowAuthorizer{}, LeaseTTL: time.Minute, SnapshotDir: t.TempDir(), Node: nodeLeaseOf(t, db, "node")}

	returned, err := executor.Execute(ctx, 0, created.ID, "worker-data-put-409")
	if status, ok := HTTPStatus(err); !ok || status != http.StatusConflict || errors.Is(err, publicationintent.ErrCompletionReconciled) {
		t.Fatalf("Execute err=%v, want the preserved HTTP 409 conflict and no reconciliation marker", err)
	}
	if returned.Remote != nil || returned.Verification != nil {
		t.Fatalf("returned remote=%+v verification=%+v, want nothing recorded", returned.Remote, returned.Verification)
	}
	in, err := journal.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != publicationintent.Publishing || in.Remote != nil || in.Failure != "" || in.Verification != nil {
		t.Fatalf("journal state=%s remote=%+v failure=%q verification=%+v, want publishing and resumable with nothing recorded", in.State, in.Remote, in.Failure, in.Verification)
	}
	events := d.snapshotEvents()
	// Exactly one data PUT, and it must be the 409 for the manifest's whole
	// range: a PUT the fake refused (wrong Content-Range, answered 400) or
	// answered without the conflict is not the scenario under test.
	dataPUTEvents := 0
	for _, event := range events {
		if event == "session:DATA-PUT:409" {
			dataPUTEvents++
			continue
		}
		if strings.HasPrefix(event, "session:DATA-PUT") || strings.HasPrefix(event, "revision:patch") || strings.HasPrefix(event, "revision:media") || strings.HasPrefix(event, "unexpected") || strings.HasPrefix(event, "unauthorized") {
			t.Fatalf("forbidden effect %q in %v: nothing may be pinned or read back on a conflict, and only the 409 data PUT is expected", event, events)
		}
	}
	if dataPUTEvents != 1 {
		t.Fatalf("session:DATA-PUT:409 events=%d, want exactly one (%v)", dataPUTEvents, events)
	}
	if dataPuts, bodyBytes, media := atomic.LoadInt32(&d.dataPuts), atomic.LoadInt64(&d.bodyBytes), atomic.LoadInt32(&d.mediaGets); dataPuts != 1 || bodyBytes != int64(len(content)) || media != 0 {
		t.Fatalf("dataPuts=%d bodyBytes=%d mediaGets=%d, want the body sent exactly once and never read back (%v)", dataPuts, bodyBytes, media, events)
	}
	if initiations, patches := atomic.LoadInt32(&d.initiations), atomic.LoadInt32(&d.patches); initiations != 1 || patches != 0 {
		t.Fatalf("initiations=%d patches=%d, want one session and no pin (%v)", initiations, patches, events)
	}
	// The session the adapter opened is journaled (durable before the body
	// was sent); the next attempt resumes it rather than starting over.
	state, err := driveState.Load(ctx, executorAccount, executorDest, "publication-intent:"+created.ID)
	if err != nil || state.FileID != executorFile || state.SessionURL == "" || state.RevisionID != "" {
		t.Fatalf("journal state=%+v err=%v, want the initiated session journaled and no revision claimed", state, err)
	}
	if opens := atomic.LoadInt32(&stager.opens); opens != 1 {
		t.Fatalf("snapshot stager opened %d times", opens)
	}
}

// executorDrive.fileJSON must stay a valid fileMeta for the adapter: the
// decoder is strict about the id and a negative size.
func TestExecutorDriveFixtureDecodesAsTheAdapterExpects(t *testing.T) {
	d := newExecutorDrive(t, []byte("abc"))
	var m fileMeta
	if err := json.NewDecoder(strings.NewReader(d.fileJSON())).Decode(&m); err != nil {
		t.Fatal(err)
	}
	if m.ID != executorFile || m.Size != 3 || m.HeadRevisionID != executorRev || !containsString(m.Parents, "folder-id") {
		t.Fatalf("fixture metadata=%+v", m)
	}
}
