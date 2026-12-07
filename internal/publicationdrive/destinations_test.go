package publicationdrive

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// recordingFolders is a FolderChecker that records its calls.
type recordingFolders struct {
	mu    sync.Mutex
	calls []DriveDestination
	err   error
}

func (r *recordingFolders) CheckFolder(_ context.Context, _ string, d DriveDestination) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, d)
	return r.err
}

func insertDestination(t *testing.T, db *sql.DB, account, logical, folder, drive string, enabled bool) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, drive_id, enabled) VALUES ($1,$2,$3,$4,$5)`,
		account, logical, folder, drive, enabled); err != nil {
		t.Fatal(err)
	}
}

func TestSQLDestinationGuardResolvesAnEnabledMappingAndChecksTheFolder(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	insertDestination(t, db, driveAccount, "media", "folder-media", "shared-drive", true)
	folders := &recordingFolders{}
	g, err := NewSQLDestinationGuard(db, folders)
	if err != nil {
		t.Fatal(err)
	}
	got, err := g.ResolveDriveDestination(context.Background(), driveAccount, "media")
	want := DriveDestination{FolderID: "folder-media", DriveID: "shared-drive"}
	if err != nil || got != want {
		t.Fatalf("got=%+v err=%v, want %+v", got, err, want)
	}
	if len(folders.calls) != 1 || folders.calls[0] != want {
		t.Fatalf("folder checks=%+v, want exactly the resolved destination", folders.calls)
	}
}

// Nothing is checked on Drive for a destination the table does not enable
// for THIS account.
func TestSQLDestinationGuardRefusesUnknownAndDisabledDestinations(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	insertDestination(t, db, driveAccount, "media", "folder-media", "", true)
	insertDestination(t, db, driveAccount, "retired", "folder-retired", "", false)
	folders := &recordingFolders{}
	g, err := NewSQLDestinationGuard(db, folders)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"unknown":       {driveAccount, "nope"},
		"disabled":      {driveAccount, "retired"},
		"other account": {"someone-else@example.com", "media"},
		"empty logical": {driveAccount, ""},
		"empty account": {"", "media"},
	} {
		got, err := g.ResolveDriveDestination(context.Background(), c[0], c[1])
		if !errors.Is(err, ErrDestinationUnknown) || !errors.Is(err, ErrUnsupported) || got != (DriveDestination{}) {
			t.Fatalf("%s: got=%+v err=%v, want ErrDestinationUnknown", name, got, err)
		}
	}
	if len(folders.calls) != 0 {
		t.Fatalf("folder checks=%+v, want none", folders.calls)
	}
}

func TestSQLDestinationGuardReturnsNothingWhenTheFolderCheckFails(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	insertDestination(t, db, driveAccount, "media", "folder-media", "", true)
	g, err := NewSQLDestinationGuard(db, &recordingFolders{err: ErrDestinationInvalid})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := g.ResolveDriveDestination(context.Background(), driveAccount, "media"); !errors.Is(err, ErrDestinationInvalid) || got != (DriveDestination{}) {
		t.Fatalf("got=%+v err=%v, want ErrDestinationInvalid and no destination", got, err)
	}
}

// A database failure is not "unknown": it stays retryable, never
// ErrUnsupported.
func TestSQLDestinationGuardKeepsADatabaseFailureRetryable(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	folders := &recordingFolders{}
	g, err := NewSQLDestinationGuard(db, folders)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.ResolveDriveDestination(ctx, driveAccount, "media"); err == nil || errors.Is(err, ErrUnsupported) || !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v, want the database failure (context.Canceled), not ErrUnsupported", err)
	}
	if len(folders.calls) != 0 {
		t.Fatal("folder checked after a failed lookup")
	}
}

func TestNewSQLDestinationGuardRequiresItsDependencies(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	if _, err := NewSQLDestinationGuard(nil, &recordingFolders{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("nil db err=%v", err)
	}
	if _, err := NewSQLDestinationGuard(db, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("nil folder checker err=%v", err)
	}
	var g *SQLDestinationGuard
	if _, err := g.ResolveDriveDestination(context.Background(), driveAccount, "media"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("nil guard err=%v", err)
	}
}

// The table refuses what the guard could not use.
func TestPublicationDriveDestinationsConstraints(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	for name, args := range map[string][]any{
		"empty folder":  {driveAccount, "a", "", ""},
		"empty logical": {driveAccount, "", "f", ""},
		"empty account": {"", "a", "f", ""},
		"padded folder": {driveAccount, "a", " f", ""},
		"root alias":    {driveAccount, "a", "root", ""},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, drive_id) VALUES ($1,$2,$3,$4)`, args...); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	insertDestination(t, db, driveAccount, "a", "f", "", true)
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id) VALUES ($1,'a','g')`, driveAccount); err == nil {
		t.Fatal("a second mapping for the same (account, logical) was accepted")
	}
}

// folderServer is a Drive that answers /about and GET /files/<folder>.
type folderServer struct {
	mu       sync.Mutex
	account  string
	folders  map[string]map[string]any
	status   int // when set, every folder GET answers it
	requests []string
}

func newFolderServer(t *testing.T) (*Provider, *folderServer) {
	t.Helper()
	fs := &folderServer{account: driveAccount, folders: map[string]map[string]any{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		fs.requests = append(fs.requests, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.Error(w, "no", http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/about" {
			_ = json.NewEncoder(w).Encode(map[string]any{"user": map[string]string{"emailAddress": fs.account}})
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/files/")
		if fs.status != 0 {
			http.Error(w, "fault", fs.status)
			return
		}
		if r.URL.Query().Get("supportsAllDrives") != "true" {
			t.Errorf("folder GET without supportsAllDrives")
		}
		m, ok := fs.folders[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(onlyFields(m, r.URL.Query().Get("fields")))
	}))
	t.Cleanup(srv.Close)
	p := &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL + "/upload", Token: "fixture-token", State: &memoryState{}, AllowLoopbackHTTP: true}
	return p, fs
}

func folderMeta(id, driveID string) map[string]any {
	m := map[string]any{"id": id, "mimeType": folderMimeType, "trashed": false, "capabilities": map[string]any{"canAddChildren": true}}
	if driveID != "" {
		m["driveId"] = driveID // only shared-drive items carry driveId
	} else {
		m["ownedByMe"] = true
	}
	return m
}

func TestProviderCheckFolderAcceptsOnlyTheConfiguredLiveFolder(t *testing.T) {
	ctx := context.Background()
	p, fs := newFolderServer(t)
	fs.folders["my-folder"] = folderMeta("my-folder", "")
	fs.folders["shared-folder"] = folderMeta("shared-folder", "drive-1")
	file := folderMeta("a-file", "")
	file["mimeType"] = "application/octet-stream"
	fs.folders["a-file"] = file
	trashed := folderMeta("trashed", "")
	trashed["trashed"] = true
	fs.folders["trashed"] = trashed
	fs.folders["liar"] = folderMeta("someone-else", "")
	sharedWithMe := folderMeta("shared-with-me", "")
	sharedWithMe["ownedByMe"] = false
	fs.folders["shared-with-me"] = sharedWithMe
	readOnly := folderMeta("read-only", "drive-1")
	readOnly["capabilities"] = map[string]any{"canAddChildren": false}
	fs.folders["read-only"] = readOnly
	noCaps := folderMeta("no-caps", "")
	delete(noCaps, "capabilities")
	fs.folders["no-caps"] = noCaps

	if err := p.CheckFolder(ctx, driveAccount, DriveDestination{FolderID: "my-folder"}); err != nil {
		t.Fatalf("my drive folder: %v", err)
	}
	if err := p.CheckFolder(ctx, driveAccount, DriveDestination{FolderID: "shared-folder", DriveID: "drive-1"}); err != nil {
		t.Fatalf("shared drive folder: %v", err)
	}
	for name, d := range map[string]DriveDestination{
		"missing":                 {FolderID: "gone"},
		"not a folder":            {FolderID: "a-file"},
		"trashed":                 {FolderID: "trashed"},
		"another id":              {FolderID: "liar"},
		"shared drive unexpected": {FolderID: "shared-folder"},
		"other shared drive":      {FolderID: "shared-folder", DriveID: "drive-2"},
		"my drive, not shared":    {FolderID: "my-folder", DriveID: "drive-1"},
		"empty folder id":         {},
		"another user's my drive": {FolderID: "shared-with-me"},
		"cannot add children":     {FolderID: "read-only", DriveID: "drive-1"},
		"capabilities omitted":    {FolderID: "no-caps"},
	} {
		if err := p.CheckFolder(ctx, driveAccount, d); !errors.Is(err, ErrDestinationInvalid) {
			t.Fatalf("%s: err=%v, want ErrDestinationInvalid", name, err)
		}
	}
}

func TestProviderCheckFolderKeepsTransientFailuresRetryable(t *testing.T) {
	p, fs := newFolderServer(t)
	fs.status = http.StatusServiceUnavailable
	err := p.CheckFolder(context.Background(), driveAccount, DriveDestination{FolderID: "my-folder"})
	if status, ok := HTTPStatus(err); !ok || status != 503 || errors.Is(err, ErrUnsupported) {
		t.Fatalf("err=%v, want the sanitized 503, not ErrUnsupported", err)
	}
}

func TestProviderCheckFolderRefusesAnotherAccountBeforeReadingTheFolder(t *testing.T) {
	p, fs := newFolderServer(t)
	fs.folders["my-folder"] = folderMeta("my-folder", "")
	fs.account = "intruder@example.com"
	if err := p.CheckFolder(context.Background(), driveAccount, DriveDestination{FolderID: "my-folder"}); err == nil {
		t.Fatal("a token of another account was accepted")
	}
	for _, r := range fs.requests {
		if strings.HasPrefix(r, "GET /files/") {
			t.Fatalf("requests=%v: the folder was read under the wrong account", fs.requests)
		}
	}
}

func TestProviderCheckFolderRefusesInvalidArgumentsWithoutRequests(t *testing.T) {
	p, fs := newFolderServer(t)
	//nolint:staticcheck // a nil context is the invalid argument under test
	if err := p.CheckFolder(nil, driveAccount, DriveDestination{FolderID: "f"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("nil ctx err=%v", err)
	}
	if err := p.CheckFolder(context.Background(), "", DriveDestination{FolderID: "f"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("empty account err=%v", err)
	}
	if len(fs.requests) != 0 {
		t.Fatalf("requests=%v, want none", fs.requests)
	}
}

// A 403 on the folder (no access at all) is the sanitized status, not a
// verdict on the folder: it is left to the caller to classify.
func TestProviderCheckFolderReportsAForbiddenFolderAsItsStatus(t *testing.T) {
	p, fs := newFolderServer(t)
	fs.status = http.StatusForbidden
	err := p.CheckFolder(context.Background(), driveAccount, DriveDestination{FolderID: "f"})
	if status, ok := HTTPStatus(err); !ok || status != http.StatusForbidden || errors.Is(err, ErrDestinationInvalid) {
		t.Fatalf("err=%v, want the sanitized 403", err)
	}
}

// onlyFields is Drive's partial response: only the requested keys come back
// (a dropped field decodes as its zero value, exactly as with real Drive).
func onlyFields(m map[string]any, fields string) map[string]any {
	out := map[string]any{}
	for _, f := range strings.Split(fields, ",") {
		top, sub, nested := strings.Cut(f, "/")
		v, ok := m[top]
		if !ok {
			continue
		}
		if !nested {
			out[top] = v
			continue
		}
		inner, _ := v.(map[string]any)
		if sv, ok := inner[sub]; ok {
			dst, _ := out[top].(map[string]any)
			if dst == nil {
				dst = map[string]any{}
			}
			dst[sub] = sv
			out[top] = dst
		}
	}
	return out
}
