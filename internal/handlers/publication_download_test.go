package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/drivecrypt"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

type oneIntent struct {
	in  publicationintent.Intent
	err error
}

func (o oneIntent) Get(_ context.Context, id string) (publicationintent.Intent, error) {
	if id != o.in.ID {
		return publicationintent.Intent{}, publicationintent.ErrNotFound
	}
	return o.in, o.err
}

// driveFixture serves one published file to its owner, with the grant read
// from the database on every ask.
type driveFixture struct {
	t       *testing.T
	db      *sql.DB
	owner   int64
	caller  int64
	content []byte
	files   PublicationFiles
	opened  atomic.Int32
	// open replaces the Drive body when set.
	open func(offset int64) (io.ReadCloser, error)
}

func newDriveFixture(t *testing.T) *driveFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := &driveFixture{t: t, db: dbtest.NewDB(t), content: bytes.Repeat([]byte("drive-bytes-"), 100000)}
	if err := f.db.QueryRow(`INSERT INTO users (username, password_hash, role, status) VALUES ('ana','x','user','active') RETURNING id`).Scan(&f.owner); err != nil {
		t.Fatal(err)
	}
	f.caller = f.owner
	f.exec(`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id) VALUES ('acct','library','folder')`)
	f.exec(`INSERT INTO publication_drive_grants (user_id, account_id, logical_id) VALUES ($1,'acct','library')`, f.owner)
	authorizer, err := publicationdrive.NewSQLAuthorizer(f.db, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.files = PublicationFiles{Authorize: authorizer.Authorize,
		Intents: oneIntent{in: publicationintent.Intent{ID: "pub-1", OwnerID: f.owner, State: publicationintent.RemoteVerified, TargetAccountID: "acct", DestinationID: "library",
			DisplayName: savedName, ContentSize: int64(len(f.content)), Remote: &publicationintent.RemoteObject{AccountID: "acct", ObjectID: "file/1", Version: "r1"}}},
		Encrypted: func(context.Context, string, string) (bool, error) { return false, nil },
		Open: func(_ context.Context, o publicationdrive.Published, offset int64) (io.ReadCloser, error) {
			f.opened.Add(1)
			if o != (publicationdrive.Published{Account: "acct", Destination: "library", ObjectID: "file/1", Version: "r1"}) {
				t.Errorf("opened %+v", o)
			}
			if f.open != nil {
				return f.open(offset)
			}
			return io.NopCloser(bytes.NewReader(f.content[offset:])), nil
		}}
	return f
}

func (f *driveFixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *driveFixture) revoke() { f.exec(`DELETE FROM publication_drive_grants`) }

func (f *driveFixture) router() *gin.Engine {
	r := gin.New()
	RegisterPublicationUser(r.Group("/api"), PublicationUserDeps{Files: &f.files, UserOf: func(*gin.Context) (int64, bool) { return f.caller, true }})
	return r
}

func (f *driveFixture) get(path string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/publication/intents/"+path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	f.router().ServeHTTP(w, req)
	return w
}

func TestPublishedFileIsSaved(t *testing.T) {
	f := newDriveFixture(t)
	w := f.get("pub-1/file")
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), f.content) || w.Header().Get("ETag") != `"pub-1"` || !strings.HasPrefix(w.Header().Get(HeaderContentDisp), "attachment;") {
		t.Fatalf("%d, %d bytes, %v", w.Code, w.Body.Len(), w.Header())
	}
	part := f.get("pub-1/file", "Range", "bytes=1199990-", "If-Range", `"pub-1"`)
	if part.Code != http.StatusPartialContent || !bytes.Equal(part.Body.Bytes(), f.content[1199990:]) || part.Header().Get("Content-Range") != "bytes 1199990-1199999/1200000" {
		t.Fatalf("range: %d %q %v", part.Code, part.Body, part.Header())
	}
	before := f.opened.Load()
	if many := f.get("pub-1/file", "Range", "bytes=0-1,5-6"); many.Code != http.StatusOK || many.Body.Len() != len(f.content) || f.opened.Load() != before+1 {
		t.Fatalf("several ranges: %d, %d bytes, %d opens", many.Code, many.Body.Len(), f.opened.Load()-before)
	}
	intent := f.files.Intents.(oneIntent)
	intent.in.ContentSize = 0
	f.files.Intents = intent
	if empty := f.get("pub-1/file", "Range", "bytes=0-0"); empty.Code != http.StatusOK || empty.Body.Len() != 0 {
		t.Fatalf("empty file: %d", empty.Code)
	}
}

// Revoked before the download: refused, and not one byte leaves Drive.
func TestPublishedFileRevokedBeforeTheDownload(t *testing.T) {
	f := newDriveFixture(t)
	f.revoke()
	for _, path := range []string{"pub-1/file", "pub-1/google"} {
		w := f.get(path)
		if w.Code != http.StatusForbidden || w.Header().Get(HeaderContentDisp) != "" || strings.Contains(w.Body.String(), "drive-bytes") || strings.Contains(w.Body.String(), "file/1") {
			t.Fatalf("%s: %d %.80s", path, w.Code, w.Body)
		}
	}
	if f.opened.Load() != 0 {
		t.Fatal("the file was opened in Drive")
	}
}

// Revoked during the download: over a real connection, the browser gets a
// broken transfer, never a complete file.
func TestPublishedFileRevokedDuringTheDownload(t *testing.T) {
	for name, revoke := range map[string]func(*driveFixture){
		"grant removed":        (*driveFixture).revoke,
		"destination disabled": func(f *driveFixture) { f.exec(`UPDATE publication_drive_destinations SET enabled=false`) },
		"account disabled":     func(f *driveFixture) { f.exec(`UPDATE users SET status='disabled' WHERE id=$1`, f.owner) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newDriveFixture(t)
			const before = 100000
			goOn := make(chan struct{})
			f.open = func(offset int64) (io.ReadCloser, error) {
				rest := bytes.NewReader(f.content[offset:])
				return io.NopCloser(io.MultiReader(io.LimitReader(rest, before), waitFor{goOn}, rest)), nil
			}
			srv := httptest.NewServer(f.router())
			defer srv.Close()
			resp, err := http.Get(srv.URL + "/api/publication/intents/pub-1/file")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			head := make([]byte, before/2)
			if _, err := io.ReadFull(resp.Body, head); err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("the download did not start: %d %v", resp.StatusCode, err)
			}
			revoke(f)
			close(goOn)
			rest, err := io.ReadAll(resp.Body)
			// The read already under way may finish (32 KiB); the next is refused.
			if got := len(head) + len(rest); err == nil || got > before+64<<10 {
				t.Fatalf("%d of %d bytes delivered, err %v", got, len(f.content), err)
			}
			if f.opened.Load() != 1 {
				t.Fatalf("opened %d times", f.opened.Load())
			}
		})
	}
}

// waitFor is an empty body that ends once the channel closes.
type waitFor struct{ c <-chan struct{} }

func (w waitFor) Read([]byte) (int, error) { <-w.c; return 0, io.EOF }

// throttled is what the provider returns when Drive asks to slow down.
func throttled(t *testing.T) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	p := &publicationdrive.Provider{Client: srv.Client(), BaseURL: srv.URL, Token: "t", AllowLoopbackHTTP: true,
		State: struct{ publicationdrive.StateStore }{}}
	err := p.CheckFolder(context.Background(), "acct", publicationdrive.DriveDestination{FolderID: "folder"})
	if _, ok := publicationdrive.ThrottleOf(err); !ok {
		t.Fatalf("not a throttle: %v", err)
	}
	return err
}

func TestPublishedFileRefusals(t *testing.T) {
	change := func(edit func(*publicationintent.Intent)) func(*driveFixture) {
		return func(f *driveFixture) {
			o := f.files.Intents.(oneIntent)
			edit(&o.in)
			f.files.Intents = o
		}
	}
	fails := func(err error) func(*driveFixture) {
		return func(f *driveFixture) { f.open = func(int64) (io.ReadCloser, error) { return nil, err } }
	}
	for name, tc := range map[string]struct {
		set  func(*driveFixture)
		want int
	}{
		"another owner":   {func(f *driveFixture) { f.caller++ }, http.StatusNotFound},
		"unknown":         {change(func(in *publicationintent.Intent) { in.ID = "other" }), http.StatusNotFound},
		"still uploading": {change(func(in *publicationintent.Intent) { in.State = publicationintent.Publishing }), http.StatusConflict},
		"no object":       {change(func(in *publicationintent.Intent) { in.Remote = nil }), http.StatusConflict},
		"database": {func(f *driveFixture) {
			o := f.files.Intents.(oneIntent)
			o.err = errors.New("pq: down at 10.0.0.1")
			f.files.Intents = o
		}, http.StatusBadGateway},
		"other account": {fails(publicationintent.ErrAccountMismatch), http.StatusConflict},
		"no password":   {fails(publicationdrive.ErrCryptKeyMissing), http.StatusConflict},
		"damaged":       {fails(drivecrypt.ErrCorrupt), http.StatusBadGateway},
		"throttled":     {fails(throttled(t)), http.StatusServiceUnavailable},
		"drive down":    {fails(errors.New("dial tcp 10.0.0.1: refused")), http.StatusBadGateway},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDriveFixture(t)
			tc.set(f)
			w := f.get("pub-1/file")
			if w.Code != tc.want || strings.Contains(w.Body.String(), "10.0.0.1") || !strings.Contains(w.Body.String(), `"error"`) {
				t.Fatalf("%d %s, want %d", w.Code, w.Body, tc.want)
			}
			if got := w.Header().Get("Retry-After"); (got == "60") != (name == "throttled") {
				t.Errorf("Retry-After = %q", got)
			}
			if n := f.opened.Load(); n > 1 {
				t.Errorf("a refused download asked Drive %d times", n)
			}
			for _, h := range []string{HeaderContentDisp, "Content-Length", "ETag", "Accept-Ranges"} {
				if w.Header().Get(h) != "" {
					t.Errorf("%s left on a refusal", h)
				}
			}
		})
	}
}

func TestPublishedFileInGoogleDrive(t *testing.T) {
	f := newDriveFixture(t)
	w := f.get("pub-1/google")
	if w.Code != http.StatusOK || w.Body.String() != `{"url":"https://drive.google.com/file/d/file%2F1/view"}` || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	f.files.Encrypted = func(context.Context, string, string) (bool, error) { return true, nil }
	if w := f.get("pub-1/google"); w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "google.com") {
		t.Fatalf("encrypted: %d %s", w.Code, w.Body)
	}
	f.files.Encrypted = func(context.Context, string, string) (bool, error) { return false, errors.New("db") }
	if w := f.get("pub-1/google"); w.Code != http.StatusBadGateway {
		t.Fatalf("unknown destination: %d", w.Code)
	}
}
