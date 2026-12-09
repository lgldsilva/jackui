package publicationdrive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

type memoryState struct {
	state        UploadState
	saves        []UploadState // every state saved, in order
	destinations map[string]string
	// destinationLookup overrides DestinationForFile (e.g. ambiguous journal).
	destinationLookup func(context.Context, string, string, string) (string, error)
}
type fixtureDestinationGuard struct{}

func (fixtureDestinationGuard) ResolveDriveDestination(_ context.Context, account, logical string) (DriveDestination, error) {
	if account == "" || logical == "" {
		return DriveDestination{}, ErrUnsupported
	}
	return DriveDestination{FolderID: "folder-id"}, nil
}
func (m *memoryState) Load(context.Context, string, string, string) (UploadState, error) {
	return m.state, nil
}
func (m *memoryState) Save(_ context.Context, account, destination, _ string, s UploadState) error {
	m.state = s
	m.saves = append(m.saves, s)
	if m.destinations == nil {
		m.destinations = map[string]string{}
	}
	m.destinations[account+"\x00"+s.FileID] = destination
	return nil
}
func (m *memoryState) DestinationForFile(ctx context.Context, account, fileID string) (string, error) {
	if m.destinationLookup != nil {
		return m.destinationLookup(ctx, account, fileID, "")
	}
	return m.destinations[account+"\x00"+fileID], nil
}

func TestProviderResumableUploadIdempotencyAndExactPinnedRevision(t *testing.T) {
	content := []byte("fixture video bytes")
	var state = &memoryState{}
	var fileCreated, sessionStarted, patched, sent bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Errorf("auth header absent for %s", r.URL.Path)
		}
		// Shared drives reject file/revision calls without supportsAllDrives=true
		// (generateIds is not a per-file call and has no such parameter).
		if strings.HasPrefix(r.URL.Path, "/files/") && r.URL.Path != "/files/generateIds" && r.URL.Query().Get("supportsAllDrives") != "true" {
			t.Errorf("supportsAllDrives missing on %s", r.URL.Path)
		}
		switch {
		case r.URL.Path == "/about":
			_, _ = io.WriteString(w, `{"user":{"emailAddress":"drive-fixture@example.invalid"}}`)
		case r.URL.Path == "/files/generateIds":
			_, _ = io.WriteString(w, `{"ids":["pregenerated-file-id"]}`)
		case r.URL.Path == "/upload/files" && r.Method == http.MethodPost:
			var metadata struct {
				ID      string   `json:"id"`
				Parents []string `json:"parents"`
			}
			if err := json.NewDecoder(r.Body).Decode(&metadata); err != nil {
				t.Error(err)
			}
			if metadata.ID != "pregenerated-file-id" || len(metadata.Parents) != 1 || metadata.Parents[0] != "folder-id" {
				t.Errorf("metadata=%+v", metadata)
			}
			sessionStarted = true
			w.Header().Set("Location", srv.URL+"/session/opaque")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/session/opaque" && r.Method == http.MethodPut:
			if r.Header.Get("Content-Range") == "bytes */19" {
				w.Header().Set("Range", "bytes=0-4")
				w.WriteHeader(308)
				return
			}
			if gotRange := r.Header.Get("Content-Range"); gotRange != "bytes 5-18/19" {
				t.Errorf("resumed range=%q", gotRange)
			}
			got, _ := io.ReadAll(r.Body)
			if !bytes.Equal(got, content[5:]) {
				t.Errorf("resumed upload bytes=%q", got)
			}
			sent = true
			fileCreated = true
			_, _ = io.WriteString(w, `{"id":"pregenerated-file-id","size":"19","headRevisionId":"revision-exact-1"}`)
		case r.URL.Path == "/files/pregenerated-file-id" && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"id":"pregenerated-file-id","size":"19","mimeType":"video/mp4","headRevisionId":"revision-exact-1","parents":["folder-id"]}`)
		case r.URL.Path == "/files/pregenerated-file-id/revisions/revision-exact-1" && r.Method == http.MethodGet && r.URL.Query().Get("alt") != "media":
			keep := "false"
			if patched {
				keep = "true"
			}
			_, _ = io.WriteString(w, `{"id":"revision-exact-1","size":"19","keepForever":`+keep+`}`)
		case r.URL.Path == "/files/pregenerated-file-id/revisions/revision-exact-1" && r.Method == http.MethodPatch:
			var b map[string]bool
			_ = json.NewDecoder(r.Body).Decode(&b)
			if !b["keepForever"] {
				t.Error("revision not pinned")
			}
			patched = true
			_, _ = io.WriteString(w, `{"id":"revision-exact-1","size":"19","keepForever":true}`)
		case r.URL.Path == "/files/pregenerated-file-id/revisions/revision-exact-1" && r.URL.Query().Get("alt") == "media":
			_, _ = w.Write(content)
		case r.URL.Path == "/files/pregenerated-file-id/revisions/revision-exact-1":
			_, _ = io.WriteString(w, `{"id":"revision-exact-1","size":"19","keepForever":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL + "/upload", Token: "fixture-token", State: state, AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}}
	caps, err := p.Capabilities(context.Background(), "drive-fixture@example.invalid")
	if err != nil || !caps.IdempotentCreateByKey || !caps.ExactVersionRead {
		t.Fatalf("caps=%+v err=%v", caps, err)
	}
	remote, err := p.Upload(context.Background(), "drive-fixture@example.invalid", "folder-id", "intent-key", int64(len(content)), bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	if remote.ObjectID != "pregenerated-file-id" || remote.Version != "revision-exact-1" || state.state.FileID != "pregenerated-file-id" || state.state.SessionURL == "" {
		t.Fatalf("remote=%+v state=%+v", remote, state.state)
	}
	if !fileCreated || !sessionStarted || !sent || !patched {
		t.Fatalf("create=%t session=%t sent=%t pinned=%t", fileCreated, sessionStarted, sent, patched)
	}
	if state.state.RevisionID != "revision-exact-1" || state.state.FolderID != "folder-id" {
		t.Fatalf("journal did not capture the created revision/binding: %+v", state.state)
	}
	lookup, found, err := p.LookupByIdempotencyKey(context.Background(), remote.AccountID, "folder-id", "intent-key")
	if err != nil || !found || lookup.ObjectID != remote.ObjectID || lookup.Version != remote.Version {
		t.Fatalf("lookup=%+v found=%t err=%v", lookup, found, err)
	}
	metadata, err := p.Lookup(context.Background(), remote.AccountID, remote.ObjectID)
	if err != nil || metadata.Version != remote.Version {
		t.Fatalf("metadata=%+v err=%v", metadata, err)
	}
	expected := publicationverify.Expectation{AccountID: remote.AccountID, ObjectID: remote.ObjectID, Version: remote.Version, Size: int64(len(content)), SHA256: "dummydigest"}
	// Use the real digest for the exact-version verifier exercise.
	expected.SHA256 = sha256Hex(content)
	verified, err := publicationverify.Verify(context.Background(), p, expected)
	if err != nil || verified.Version != remote.Version {
		t.Fatalf("verified=%+v err=%v", verified, err)
	}
}

// Drive's documented 409 on initiation (pre-generated id already exists) is
// reconciled only with journal evidence of the revision this operation
// created, and then reported as an EXPLICIT reconciliation (the body was not
// read). No byte is sent. Without the evidence the body is uploaded again as
// a new revision (drive_lostack_test.go).
func TestProviderInitiation409RequiresPersistedRevisionEvidence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		revision string
		wantErr  error
	}{
		{"with evidence", "r1", publicationintent.ErrCompletionReconciled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var initiates, dataPuts int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/about":
					_, _ = io.WriteString(w, `{"user":{"emailAddress":"account@example.invalid"}}`)
				case r.URL.Path == "/upload/files" && r.Method == http.MethodPost:
					initiates++
					w.WriteHeader(http.StatusConflict)
				case r.URL.Path == "/session/unused" && r.Method == http.MethodPut:
					dataPuts++
					w.WriteHeader(http.StatusNotFound)
				case r.URL.Path == "/files/persisted-file-id":
					_, _ = io.WriteString(w, `{"id":"persisted-file-id","size":"3","headRevisionId":"r1","parents":["folder-id"]}`)
				case r.URL.Path == "/files/persisted-file-id/revisions/r1":
					_, _ = io.WriteString(w, `{"id":"r1","size":"3","keepForever":true}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			state := &memoryState{state: UploadState{FileID: "persisted-file-id", FolderID: "folder-id", RevisionID: tc.revision}}
			p := &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL + "/upload", Token: "token", State: state, AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}}
			remote, err := p.Upload(context.Background(), "account@example.invalid", "folder", "key", 3, strings.NewReader("abc"))
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err=%v want %v", err, tc.wantErr)
				}
				if dataPuts != 0 {
					t.Fatalf("inconclusive recovery sent %d data PUTs", dataPuts)
				}
				if errors.Is(tc.wantErr, publicationintent.ErrCompletionReconciled) && (remote.ObjectID != "persisted-file-id" || remote.Version != "r1" || initiates != 1) {
					t.Fatalf("reconciled remote=%+v initiates=%d, want the journaled revision after one 409", remote, initiates)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if remote.ObjectID != "persisted-file-id" || remote.Version != "r1" || initiates != 1 || dataPuts != 0 {
				t.Fatalf("remote=%+v initiates=%d dataPuts=%d", remote, initiates, dataPuts)
			}
		})
	}
}

func TestProviderFailsClosedOnBadAccountOrRevisionAndRequiresState(t *testing.T) {
	for _, tc := range []struct {
		name, account, meta string
		code                int
	}{
		{"wrong account", "wrong@example.invalid", `{"id":"f","size":"1"}`, 200},
		{"missing size", "account@example.invalid", `{"id":"f"}`, 200},
		{"negative size", "account@example.invalid", `{"id":"f","size":"-1"}`, 200},
		{"not found", "account@example.invalid", "", 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/about" {
					_, _ = io.WriteString(w, `{"user":{"emailAddress":"account@example.invalid"}}`)
					return
				}
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.meta)
			}))
			defer s.Close()
			p := &Provider{Client: s.Client(), BaseURL: s.URL, Token: "t", State: &memoryState{}, AllowLoopbackHTTP: true}
			if _, err := p.Lookup(context.Background(), tc.account, "f"); err == nil {
				t.Fatal("accepted invalid metadata/account")
			}
		})
	}
	p := &Provider{BaseURL: "https://www.googleapis.com/drive/v3"}
	if _, err := p.Capabilities(context.Background(), "account"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("missing credentials/state err=%v", err)
	}
}

// #350: an intent whose destination account differs from the authenticated
// Drive account must fail with the terminal account-mismatch classification
// (the executor fails the intent on it instead of backing off forever), and
// no upload session may be initiated under the wrong account.
func TestProviderUploadAccountMismatchIsClassified(t *testing.T) {
	var writes int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/about":
			_, _ = io.WriteString(w, `{"user":{"emailAddress":"someone-else@example.invalid"}}`)
		default:
			writes++
			w.WriteHeader(http.StatusCreated)
		}
	}))
	defer srv.Close()
	p := &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL + "/upload", Token: "token", State: &memoryState{}, AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}}
	_, err := p.Upload(context.Background(), "account@example.invalid", "folder", "key", 3, strings.NewReader("abc"))
	if !errors.Is(err, publicationintent.ErrAccountMismatch) {
		t.Fatalf("err=%v, want publicationintent.ErrAccountMismatch", err)
	}
	if writes != 0 {
		t.Fatalf("account mismatch still initiated %d write calls", writes)
	}
}

func TestProviderRejectsUntrustedSessionURL(t *testing.T) {
	p := &Provider{BaseURL: "https://www.googleapis.com/drive/v3"}
	if p.validSessionURL("https://attacker.invalid/upload-session", "https://www.googleapis.com/upload/drive/v3") {
		t.Fatal("accepted cross-origin resumable URL")
	}
	if p.validSessionURL("http://www.googleapis.com/session", "https://www.googleapis.com/upload/drive/v3") {
		t.Fatal("accepted downgraded session URL")
	}
}

func TestProviderRejectsPlainHTTPOriginUnlessLoopbackIsExplicitlyAllowed(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	defer s.Close()
	// Default: a cleartext origin (even loopback) is refused before any request.
	for _, base := range []string{s.URL, "http://www.googleapis.com/drive/v3", "https://attacker.invalid/drive/v3", "https://www.googleapis.com.attacker.invalid/drive/v3", "http://127.0.0.1.evil.invalid/drive/v3"} {
		p := &Provider{Client: s.Client(), BaseURL: base, Token: "secret-token", State: &memoryState{}}
		if _, _, _, err := p.config(); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("origin %q accepted err=%v", base, err)
		}
		if caps, err := p.Capabilities(context.Background(), "account"); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("origin %q advertised capabilities: %+v err=%v", base, caps, err)
		}
	}
	// Test-only opt-in for httptest loopback; the real API stays trusted without it.
	loopback := &Provider{Client: s.Client(), BaseURL: s.URL, Token: "secret-token", State: &memoryState{}, AllowLoopbackHTTP: true}
	if _, _, _, err := loopback.config(); err != nil {
		t.Fatalf("explicit loopback opt-in rejected: %v", err)
	}
	if loopback.UploadURL = "https://www.googleapis.com/upload/drive/v3"; func() bool { _, _, _, err := loopback.config(); return err == nil }() {
		t.Fatal("upload host on a different scheme/origin than the API base accepted")
	}
	production := &Provider{Token: "secret-token", State: &memoryState{}}
	if _, base, upload, err := production.config(); err != nil || base != defaultAPI || upload != "https://www.googleapis.com/upload/drive/v3" {
		t.Fatalf("default API config: base=%q upload=%q err=%v", base, upload, err)
	}
}

func TestProviderUsesBoundedTransportAndRefusesUnboundedClient(t *testing.T) {
	// No client supplied: the package transport bounds dial, TLS handshake and
	// response headers, while redirects stay disabled.
	automatic := &Provider{Token: "t", State: &memoryState{}}
	client, _, _, err := automatic.config()
	if err != nil || client == nil || client.Transport != boundedTransport || client.Timeout != 0 {
		t.Fatalf("automatic client=%+v err=%v", client, err)
	}
	if client.CheckRedirect == nil {
		t.Fatal("automatic client follows redirects")
	}
	tr := boundedTransport
	if tr.DialContext == nil || tr.TLSHandshakeTimeout <= 0 || tr.ResponseHeaderTimeout <= 0 {
		t.Fatalf("transport leaves connection setup or response headers unbounded: %+v", tr)
	}
	// A bare http.Client{} inherits http.DefaultTransport (no response-header
	// bound, no overall timeout) and must be refused, not trusted.
	bare := &Provider{Client: &http.Client{}, Token: "t", State: &memoryState{}}
	if _, _, _, err := bare.config(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unbounded client accepted err=%v", err)
	}
	// Supplied clients are copied and never mutated. An *http.Transport —
	// including http.DefaultTransport, which has no timeouts of its own — is
	// cloned and given every bound it lacks; a client with no transport and no
	// overall timeout was already refused above.
	for name, supplied := range map[string]*http.Client{
		"overall timeout":   {Timeout: 5 * time.Second},
		"own transport":     {Transport: &http.Transport{ResponseHeaderTimeout: time.Second}},
		"default transport": {Transport: http.DefaultTransport},
	} {
		c, _, _, err := (&Provider{Client: supplied, Token: "t", State: &memoryState{}}).config()
		if err != nil || c == supplied || c.Timeout != supplied.Timeout || c.CheckRedirect == nil {
			t.Fatalf("%s: client=%+v err=%v", name, c, err)
		}
		if supplied.CheckRedirect != nil {
			t.Fatalf("%s: caller's client mutated", name)
		}
		if supplied.Transport == nil {
			continue // bounded by the overall Timeout
		}
		tr, ok := c.Transport.(*http.Transport)
		if !ok || tr == supplied.Transport {
			t.Fatalf("%s: transport was not cloned and bounded: %T", name, c.Transport)
		}
		if tr.ResponseHeaderTimeout <= 0 || tr.TLSHandshakeTimeout <= 0 || tr.DialContext == nil {
			t.Fatalf("%s: cloned transport still unbounded: header=%s tls=%s dial=%v", name, tr.ResponseHeaderTimeout, tr.TLSHandshakeTimeout, tr.DialContext != nil)
		}
		original := supplied.Transport.(*http.Transport)
		if original.ResponseHeaderTimeout != time.Second && original.ResponseHeaderTimeout != 0 {
			t.Fatalf("%s: caller's transport mutated", name)
		}
		if name == "default transport" && original.ResponseHeaderTimeout != 0 {
			t.Fatal("http.DefaultTransport mutated")
		}
		_ = c
	}
}

func TestProviderWriteCapabilitiesAreDisabledByDefault(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	defer s.Close()
	p := &Provider{Client: s.Client(), BaseURL: s.URL, UploadURL: s.URL, Token: "fixture", State: &memoryState{}, AllowLoopbackHTTP: true}
	caps, err := p.Capabilities(context.Background(), "account@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	if caps.IdempotentCreateByKey || caps.ExactVersionRead {
		t.Fatalf("default capabilities must fail closed: %+v", caps)
	}
}

func TestProviderDoesNotFollowSessionRedirectAndSanitizesTransportError(t *testing.T) {
	redirected := 0
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected++; w.WriteHeader(200) }))
	defer evil.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/session" {
			http.Redirect(w, r, evil.URL+"/steal", http.StatusTemporaryRedirect)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	p := &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL, Token: "fixture", State: &memoryState{}, AllowLoopbackHTTP: true}
	client, _, upload, _ := p.config()
	_, _, err := p.transfer(context.Background(), client, upload, srv.URL+"/session?secret=session-token", "id", 3, strings.NewReader("abc"))
	if err == nil {
		t.Fatal("redirect response unexpectedly accepted")
	}
	if redirected != 0 {
		t.Fatalf("redirect followed to other origin %d times", redirected)
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	deadURL := closed.URL
	closed.Close()
	_, _, err = p.transfer(context.Background(), client, deadURL, deadURL+"/opaque?secret=private-token", "id", 1, strings.NewReader("x"))
	if !errors.Is(err, ErrTransport) {
		t.Fatalf("transport error=%v", err)
	}
	if strings.Contains(err.Error(), "private-token") {
		t.Fatalf("session secret leaked: %v", err)
	}
}

func sha256Hex(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

// A persisted session is bound to the physical folder/drive it was opened for.
// If the logical destination now resolves elsewhere (remap), the adapter
// refuses before any HTTP request — for upload and for idempotency recovery.
func TestProviderRejectsRemappedDestinationBeforeAnyRequest(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		http.NotFound(w, r)
	}))
	defer srv.Close()
	state := &memoryState{state: UploadState{FileID: "file-1", FolderID: "folder-old", DriveID: "drive-1", RevisionID: "r1", SessionURL: srv.URL + "/upload/session/old"}}
	p := &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL + "/upload", Token: "t", State: state, AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}}
	if _, err := p.Upload(context.Background(), "acct", "dest", "key", 3, strings.NewReader("abc")); !errors.Is(err, ErrDestinationChanged) {
		t.Fatalf("upload after remap err=%v", err)
	}
	if _, _, err := p.LookupByIdempotencyKey(context.Background(), "acct", "dest", "key"); !errors.Is(err, ErrDestinationChanged) {
		t.Fatalf("idempotency lookup after remap err=%v", err)
	}
	if requests != 0 {
		t.Fatalf("remapped session reached Drive %d times", requests)
	}
}

// The revision pinned for the intent is the one Drive reported in the upload
// response for these bytes. If the file's head changed between that response
// and the first metadata query (same-size edit), the pin fails and the journal
// keeps the original revision instead of authenticating someone else's bytes.
func TestProviderPinsOnlyTheRevisionItCreatedAndRejectsHeadSwap(t *testing.T) {
	content := []byte("head swap fixture!")
	var patches int
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/about":
			_, _ = io.WriteString(w, `{"user":{"emailAddress":"acct"}}`)
		case r.URL.Path == "/files/generateIds":
			_, _ = io.WriteString(w, `{"ids":["file-1"]}`)
		case r.URL.Path == "/upload/files":
			w.Header().Set("Location", srv.URL+"/session/s")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/session/s":
			if r.ContentLength == 0 {
				w.WriteHeader(308)
				return
			}
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = io.WriteString(w, `{"id":"file-1","size":"18","headRevisionId":"rev-created"}`)
		case r.URL.Path == "/files/file-1":
			// Concurrent same-size edit became the head.
			_, _ = io.WriteString(w, `{"id":"file-1","size":"18","headRevisionId":"rev-edited","parents":["folder-id"]}`)
		case r.URL.Path == "/files/file-1/revisions/rev-created":
			_, _ = io.WriteString(w, `{"id":"rev-created","size":"18","keepForever":true}`)
		case r.URL.Path == "/files/file-1/revisions/rev-edited" && r.Method == http.MethodPatch:
			patches++
			_, _ = io.WriteString(w, `{"id":"rev-edited","size":"18","keepForever":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	state := &memoryState{}
	p := &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL + "/upload", Token: "t", State: state, AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}}
	remote, err := p.Upload(context.Background(), "acct", "dest", "key", int64(len(content)), bytes.NewReader(content))
	if err == nil {
		t.Fatalf("edited head was pinned as this operation's revision: %+v", remote)
	}
	if remote.Version == "rev-edited" || patches != 0 {
		t.Fatalf("edited revision pinned/retained: remote=%+v patches=%d", remote, patches)
	}
	if state.state.RevisionID != "rev-created" {
		t.Fatalf("journal revision=%q, want the created revision", state.state.RevisionID)
	}
}

// A 404 from the data PUT (after body bytes were consumed) is typed so the
// caller restarts from byte zero; the adapter never internally re-reads the
// partially consumed body.
func TestProviderDataPUT404RequiresRestartFromSource(t *testing.T) {
	for _, tc := range []struct {
		name  string
		readN int64
	}{
		{"404 after partial consumption", 2},
		{"404 after total consumption", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := []byte("restart fixture bytes")
			var initiates, dataPuts int
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/about":
					_, _ = io.WriteString(w, `{"user":{"emailAddress":"acct"}}`)
				case r.URL.Path == "/files/generateIds":
					_, _ = io.WriteString(w, `{"ids":["file-1"]}`)
				case r.URL.Path == "/upload/files":
					initiates++
					w.Header().Set("Location", srv.URL+"/session/s")
					w.WriteHeader(http.StatusOK)
				case r.URL.Path == "/session/s" && r.ContentLength == 0:
					w.Header().Set("Range", "bytes=0-4")
					w.WriteHeader(308)
				case r.URL.Path == "/session/s":
					dataPuts++
					if tc.readN == 0 {
						_, _ = io.Copy(io.Discard, r.Body)
					} else {
						_, _ = io.CopyN(io.Discard, r.Body, tc.readN)
					}
					w.WriteHeader(http.StatusNotFound)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			p := &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL + "/upload", Token: "t", State: &memoryState{}, AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}}
			_, err := p.Upload(context.Background(), "acct", "dest", "key", int64(len(content)), bytes.NewReader(content))
			var restart publicationintent.RestartRequired
			if !errors.As(err, &restart) || !restart.RestartFromSource() {
				t.Fatalf("data PUT 404 err=%v, want a restart-from-source error", err)
			}
			var expired *sessionExpiredError
			if !errors.As(err, &expired) || !expired.consumed {
				t.Fatalf("data PUT 404 classified as probe expiry: %v", err)
			}
			if initiates != 1 || dataPuts != 1 {
				t.Fatalf("adapter retried internally: initiates=%d dataPuts=%d", initiates, dataPuts)
			}
		})
	}
}

// Reads revalidate the binding before opening bytes: the object must still be
// in the folder its journal destination resolves to (same credential may reach
// several folders), not trashed, and its reverse lookup must be unambiguous.
func TestProviderReadsRevalidateDestinationBeforeOpeningBytes(t *testing.T) {
	type fixture struct {
		name    string
		parents string
		trashed string
		lookup  func(context.Context, string, string, string) (string, error)
	}
	cases := []fixture{
		{"moved to another folder of the same account", `["folder-a"]`, "false", nil},
		{"trashed", `["folder-b"]`, "true", nil},
		{"ambiguous journal", `["folder-b"]`, "false", func(context.Context, string, string, string) (string, error) { return "", ErrState }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mediaRequests int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/about":
					_, _ = io.WriteString(w, `{"user":{"emailAddress":"acct"}}`)
				case r.URL.Path == "/files/file-1" && r.Method == http.MethodGet:
					_, _ = io.WriteString(w, `{"id":"file-1","size":"3","headRevisionId":"r1","parents":`+tc.parents+`,"trashed":`+tc.trashed+`}`)
				case r.URL.Path == "/files/file-1/revisions/r1" && r.URL.Query().Get("alt") == "media":
					mediaRequests++
					_, _ = io.WriteString(w, "abc")
				case r.URL.Path == "/files/file-1/revisions/r1":
					_, _ = io.WriteString(w, `{"id":"r1","size":"3","keepForever":true}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			state := &memoryState{destinations: map[string]string{"acct\x00file-1": "dest-b"}}
			if tc.lookup != nil {
				state.destinationLookup = tc.lookup
			}
			// Same credential resolves two logical destinations to two folders.
			guard := twoFolderGuard{}
			p := &Provider{Client: srv.Client(), BaseURL: srv.URL, Token: "t", State: state, AllowLoopbackHTTP: true, DestinationGuard: guard}
			body, err := p.OpenVersion(context.Background(), "acct", "file-1", "r1")
			if err == nil {
				_ = body.Close()
				t.Fatal("opened bytes of an object outside its bound destination")
			}
			if mediaRequests != 0 {
				t.Fatalf("media bytes requested %d times for an unbound object", mediaRequests)
			}
			if _, err := p.Lookup(context.Background(), "acct", "file-1"); err == nil {
				t.Fatal("metadata lookup accepted an object outside its bound destination")
			}
		})
	}
	// Happy path through the same two-folder guard: the object in folder-b is
	// readable because its journal destination resolves to folder-b.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/about":
			_, _ = io.WriteString(w, `{"user":{"emailAddress":"acct"}}`)
		case r.URL.Path == "/files/file-1" && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"id":"file-1","size":"3","headRevisionId":"r1","parents":["folder-b"]}`)
		case r.URL.Path == "/files/file-1/revisions/r1" && r.URL.Query().Get("alt") == "media":
			_, _ = io.WriteString(w, "abc")
		case r.URL.Path == "/files/file-1/revisions/r1":
			_, _ = io.WriteString(w, `{"id":"r1","size":"3","keepForever":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	state := &memoryState{destinations: map[string]string{"acct\x00file-1": "dest-b"}}
	p := &Provider{Client: srv.Client(), BaseURL: srv.URL, Token: "t", State: state, AllowLoopbackHTTP: true, DestinationGuard: twoFolderGuard{}}
	body, err := p.OpenVersion(context.Background(), "acct", "file-1", "r1")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(body)
	_ = body.Close()
	if string(got) != "abc" {
		t.Fatalf("body=%q", got)
	}
}

// A request or response body that stops making progress is cut off by the
// streaming idle timeout instead of hanging forever under a context without a
// deadline (which would let the lease heartbeat renew indefinitely).
func TestProviderStalledBodiesAreBoundedByIdleTimeout(t *testing.T) {
	// release lets the deliberately blocked handlers return during cleanup:
	// net/http only notices a closed client connection once the request body
	// has been consumed, so a handler blocked mid-body would otherwise keep
	// httptest.Server.Close waiting forever.
	release := make(chan struct{})
	blocked := func(r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}
	var stall *httptest.Server
	stall = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/about":
			_, _ = io.WriteString(w, `{"user":{"emailAddress":"acct"}}`)
		case r.URL.Path == "/files/generateIds":
			_, _ = io.WriteString(w, `{"ids":["file-1"]}`)
		case r.URL.Path == "/upload/files":
			w.Header().Set("Location", stall.URL+"/session/s")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/session/s" && r.ContentLength == 0:
			w.WriteHeader(308)
		case r.URL.Path == "/session/s":
			// Accept one byte, then never read again nor answer.
			_, _ = io.CopyN(io.Discard, r.Body, 1)
			blocked(r)
		case r.URL.Path == "/files/file-1":
			// Headers arrive, body never does.
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			blocked(r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer stall.Close()
	defer close(release)
	p := &Provider{Client: stall.Client(), BaseURL: stall.URL, UploadURL: stall.URL + "/upload", Token: "t", State: &memoryState{destinations: map[string]string{"acct\x00file-1": "dest-b"}}, AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}, StreamIdleTimeout: 200 * time.Millisecond}
	start := time.Now()
	_, err := p.Upload(context.Background(), "acct", "dest", "key", 5, strings.NewReader("abcde"))
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("stalled request body err=%v", err)
	}
	if _, err := p.Lookup(context.Background(), "acct", "file-1"); !errors.Is(err, ErrStalled) {
		t.Fatalf("stalled response body err=%v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("stall handling took %s", elapsed)
	}
}

type twoFolderGuard struct{}

func (twoFolderGuard) ResolveDriveDestination(_ context.Context, account, logical string) (DriveDestination, error) {
	switch logical {
	case "dest-a":
		return DriveDestination{FolderID: "folder-a"}, nil
	case "dest-b":
		return DriveDestination{FolderID: "folder-b"}, nil
	}
	return DriveDestination{}, ErrUnsupported
}
