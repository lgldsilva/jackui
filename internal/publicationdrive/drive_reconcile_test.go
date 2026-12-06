package publicationdrive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// Regressions for the recovery paths that do not upload this call's body: the
// status probe of a completed session (200/201) and the 409 of a re-initiation
// for a file id that already exists. Both may only reconcile the revision the
// journal ALREADY holds for this operation; the head the probe reports is not
// evidence (without a journaled revision the body is uploaded again as a new
// revision — drive_lostack_test.go). Every mutation (journal write, session initiation, keepForever
// pin) is preceded by the effect authorization carried on the context.

const (
	reconcileAccount = "drive-fixture@example.invalid"
	reconcileKey     = "publication-intent:reconcile"
	reconcileFolder  = "folder-id"
	reconcileFile    = "pregenerated-file-id"
	originalRev      = "revision-original"
	foreignRev       = "revision-foreign"
)

// reconcileDrive is a minimal Drive: one file id, one session, configurable
// session state and head, with counters for the effects a test must see (or
// not see) happen.
type reconcileDrive struct {
	srv                                             *httptest.Server
	sessionLive, sessionCompleted, objectExists     bool
	head                                            string
	omitRevision                                    bool
	initiations, patches, metadataGets, sessionPuts int32
	revisionGets                                    int32       // revision metadata reads (inside the pin)
	dataPutReceived                                 atomic.Bool // set once a data PUT's body was consumed
	dataPUTStatus                                   int         // non-zero: the data PUT answers this status after consuming the body
	// onProbe / onInitiate run once, inside the handler, before it answers:
	// barriers for revoking authorization while the uploader waits.
	onProbe, onInitiate func()
	// The lost-acknowledgement recovery: an update session on the same file
	// id. updateRevision is what its completion reports (empty: omitted);
	// headAfterUpdate is the file's head after it (default updateRevision).
	updateInitiations, updatePuts   int32
	updateRevision, headAfterUpdate string
	onUpdateInitiate                func()
	headless                        bool     // file metadata reports no head revision
	movedAway                       bool     // the file now lives in another folder
	updateDoneOnProbe               bool     // every update probe answers complete
	updateDoneProbes                int32    // the next N update probes answer complete
	updateExpired                   int32    // the next N update probes answer 404
	updateRange                     string   // the update probe's 308 Range header
	updateDataRanges                []string // Content-Range of each update data PUT (under mu)
	mu                              sync.Mutex
	pinned                          map[string]bool // revisions PATCHed keepForever
}

const recoveredRev = "revision-recovered"

func newReconcileDrive(t *testing.T) *reconcileDrive {
	t.Helper()
	d := &reconcileDrive{sessionLive: true, objectExists: true, head: originalRev, updateRevision: recoveredRev, pinned: map[string]bool{}}
	d.srv = httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.srv.Close)
	return d
}

func (d *reconcileDrive) provider(state StateStore) *Provider {
	return &Provider{Client: d.srv.Client(), BaseURL: d.srv.URL, UploadURL: d.srv.URL + "/upload", Token: "fixture-token", State: state,
		AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}}
}

func (d *reconcileDrive) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/about":
		_, _ = io.WriteString(w, `{"user":{"emailAddress":"`+reconcileAccount+`"}}`)
	case r.URL.Path == "/files/"+reconcileFile && r.Method == http.MethodGet && r.URL.Query().Get("alt") == "":
		atomic.AddInt32(&d.metadataGets, 1)
		d.mu.Lock()
		head := d.head
		if d.headless {
			head = ""
		}
		d.mu.Unlock()
		parent := reconcileFolder
		if d.movedAway {
			parent = "another-folder"
		}
		_, _ = io.WriteString(w, `{"id":"`+reconcileFile+`","size":"3","mimeType":"application/octet-stream","headRevisionId":"`+head+`","parents":["`+parent+`"]}`)
	case strings.HasPrefix(r.URL.Path, "/files/"+reconcileFile+"/revisions/") && r.Method == http.MethodGet:
		atomic.AddInt32(&d.revisionGets, 1)
		rev := strings.TrimPrefix(r.URL.Path, "/files/"+reconcileFile+"/revisions/")
		d.mu.Lock()
		keep := d.pinned[rev]
		d.mu.Unlock()
		_, _ = io.WriteString(w, fmt.Sprintf(`{"id":%q,"size":"3","keepForever":%t}`, rev, keep))
	case strings.HasPrefix(r.URL.Path, "/files/"+reconcileFile+"/revisions/") && r.Method == http.MethodPatch:
		_, _ = io.Copy(io.Discard, r.Body)
		rev := strings.TrimPrefix(r.URL.Path, "/files/"+reconcileFile+"/revisions/")
		atomic.AddInt32(&d.patches, 1)
		d.mu.Lock()
		d.pinned[rev] = true
		d.mu.Unlock()
		_, _ = io.WriteString(w, fmt.Sprintf(`{"id":%q,"size":"3","keepForever":true}`, rev))
	case r.URL.Path == "/upload/files/"+reconcileFile && r.Method == http.MethodPatch:
		atomic.AddInt32(&d.updateInitiations, 1)
		if hook := d.onUpdateInitiate; hook != nil {
			d.onUpdateInitiate = nil
			hook()
		}
		if r.URL.Query().Get("uploadType") != "resumable" || r.Header.Get("X-Upload-Content-Length") != "3" {
			http.Error(w, "bad update initiation", http.StatusBadRequest)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Location", d.srv.URL+"/session/update")
		w.WriteHeader(http.StatusOK)
	case r.URL.Path == "/session/update" && r.Method == http.MethodPut:
		atomic.AddInt32(&d.updatePuts, 1)
		if strings.HasPrefix(r.Header.Get("Content-Range"), "bytes */") {
			if atomic.AddInt32(&d.updateExpired, -1) >= 0 {
				http.Error(w, "update session expired", http.StatusNotFound)
				return
			}
			if d.updateDoneOnProbe || atomic.AddInt32(&d.updateDoneProbes, -1) >= 0 {
				_, _ = io.WriteString(w, `{"id":"`+reconcileFile+`","size":"3","headRevisionId":"`+recoveredRev+`"}`)
				return
			}
			if d.updateRange != "" {
				w.Header().Set("Range", d.updateRange)
			}
			w.WriteHeader(http.StatusPermanentRedirect)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		d.mu.Lock()
		d.updateDataRanges = append(d.updateDataRanges, r.Header.Get("Content-Range"))
		d.head = d.updateRevision
		if d.headAfterUpdate != "" {
			d.head = d.headAfterUpdate
		}
		d.mu.Unlock()
		rev := ""
		if d.updateRevision != "" {
			rev = `,"headRevisionId":"` + d.updateRevision + `"`
		}
		_, _ = io.WriteString(w, `{"id":"`+reconcileFile+`","size":"3"`+rev+`}`)
	case r.URL.Path == "/files/generateIds":
		_, _ = io.WriteString(w, `{"ids":["`+reconcileFile+`"]}`)
	case r.URL.Path == "/upload/files" && r.Method == http.MethodPost:
		atomic.AddInt32(&d.initiations, 1)
		if hook := d.onInitiate; hook != nil {
			d.onInitiate = nil
			hook()
		}
		if d.objectExists {
			http.Error(w, "file id already used", http.StatusConflict)
			return
		}
		w.Header().Set("Location", d.srv.URL+"/session/opaque")
		w.WriteHeader(http.StatusOK)
	case r.URL.Path == "/session/opaque" && r.Method == http.MethodPut:
		atomic.AddInt32(&d.sessionPuts, 1)
		if strings.HasPrefix(r.Header.Get("Content-Range"), "bytes */") {
			if hook := d.onProbe; hook != nil {
				d.onProbe = nil
				hook()
			}
		}
		if !d.sessionLive {
			http.Error(w, "session expired", http.StatusNotFound)
			return
		}
		if strings.HasPrefix(r.Header.Get("Content-Range"), "bytes */") {
			if !d.sessionCompleted {
				w.WriteHeader(http.StatusPermanentRedirect)
				return
			}
			head := ""
			if !d.omitRevision {
				d.mu.Lock()
				head = `,"headRevisionId":"` + d.head + `"`
				d.mu.Unlock()
			}
			_, _ = io.WriteString(w, `{"id":"`+reconcileFile+`","size":"3"`+head+`}`)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		d.dataPutReceived.Store(true)
		if d.dataPUTStatus != 0 {
			http.Error(w, "conflict after the body was consumed", d.dataPUTStatus)
			return
		}
		_, _ = io.WriteString(w, `{"id":"`+reconcileFile+`","size":"3","headRevisionId":"`+originalRev+`"}`)
	default:
		http.NotFound(w, r)
	}
}

func (d *reconcileDrive) counts() (initiations, patches, metadataGets int32) {
	return atomic.LoadInt32(&d.initiations), atomic.LoadInt32(&d.patches), atomic.LoadInt32(&d.metadataGets)
}

// countingBody proves the body was not read on a reconciliation path.
type countingBody struct{ n int }

func (c *countingBody) Read(p []byte) (int, error) {
	c.n += len(p)
	return copy(p, "abc"), io.EOF
}

func journaledState(session string) UploadState {
	return UploadState{FileID: reconcileFile, FolderID: reconcileFolder, RevisionID: originalRev, SessionURL: session}
}

// The lost acknowledgement (no journaled revision) is recovered by a new
// revision: see drive_lostack_test.go.

// TestProviderSwappedHeadIsRefusedBeforeAnyPin: the journal holds the original
// revision and the probe reports a foreign head. Nothing is adopted, journaled
// or pinned; the refusal is not reported as a reconciliation.
func TestProviderSwappedHeadIsRefusedBeforeAnyPin(t *testing.T) {
	d := newReconcileDrive(t)
	d.sessionCompleted, d.head = true, foreignRev
	state := &memoryState{state: journaledState(d.srv.URL + "/session/opaque")}
	body := &countingBody{}
	remote, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, body)
	if err == nil || errors.Is(err, publicationintent.ErrCompletionReconciled) || errors.Is(err, ErrRevisionUnproven) {
		t.Fatalf("err=%v, want the changed-head refusal", err)
	}
	if remote != (publicationintent.RemoteObject{}) || remote.Version == foreignRev {
		t.Fatalf("remote=%+v: the foreign head was adopted", remote)
	}
	if state.state.RevisionID != originalRev {
		t.Fatalf("journal revision=%q, want %q untouched", state.state.RevisionID, originalRev)
	}
	if init, patches, _ := d.counts(); init != 0 || patches != 0 {
		t.Fatalf("effects: initiations=%d patches=%d, want none", init, patches)
	}
	if body.n != 0 {
		t.Fatal("body read on a refused reconciliation")
	}
}

// TestProviderCompletedSessionAnd409ReconcileTheJournaledRevisionExplicitly:
// with the revision journaled, both recovery paths return the explicit
// reconciliation for exactly that revision (never a plain success, which the
// stream would read as an incomplete pass) and pin it.
func TestProviderCompletedSessionAnd409ReconcileTheJournaledRevisionExplicitly(t *testing.T) {
	cases := []struct {
		name    string
		arrange func(d *reconcileDrive)
	}{
		{"status probe of the completed session", func(d *reconcileDrive) { d.sessionCompleted = true }},
		{"expired session, re-initiation answers 409", func(d *reconcileDrive) { d.sessionLive = false }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newReconcileDrive(t)
			tc.arrange(d)
			state := &memoryState{state: journaledState(d.srv.URL + "/session/opaque")}
			body := &countingBody{}
			remote, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, body)
			if !errors.Is(err, publicationintent.ErrCompletionReconciled) || errors.Is(err, publicationintent.ErrIncompleteStream) {
				t.Fatalf("err=%v, want ErrCompletionReconciled", err)
			}
			if remote.AccountID != reconcileAccount || remote.ObjectID != reconcileFile || remote.Version != originalRev {
				t.Fatalf("remote=%+v want %s at %s", remote, reconcileFile, originalRev)
			}
			if _, patches, _ := d.counts(); patches != 1 {
				t.Fatalf("patches=%d, want the journaled revision pinned exactly once", patches)
			}
			if body.n != 0 || d.dataPutReceived.Load() {
				t.Fatalf("body read (%d bytes) on a reconciliation", body.n)
			}
			if state.state.RevisionID != originalRev {
				t.Fatalf("journal revision=%q", state.state.RevisionID)
			}
		})
	}
}

// TestProviderDataPUT409AfterConsumingBodyIsAConflict: the data PUT of a
// resumable session received the whole body and Drive then answered 409. The
// body WAS read, so this is not a reconciliation without send: the adapter must
// return the conflict itself (HTTP 409), never ErrCompletionReconciled, even
// when the journal holds a revision that a reconciliation would have used.
func TestProviderDataPUT409AfterConsumingBodyIsAConflict(t *testing.T) {
	d := newReconcileDrive(t)
	d.objectExists, d.dataPUTStatus = false, http.StatusConflict // new id: the session initiates; the data PUT conflicts
	state := &memoryState{state: journaledState("")}             // revision journaled: a reconciliation would have had evidence
	body := &countingBody{}
	remote, err := d.provider(state).Upload(context.Background(), reconcileAccount, reconcileFolder, reconcileKey, 3, body)
	if status, ok := HTTPStatus(err); !ok || status != http.StatusConflict {
		t.Fatalf("err=%v, want the preserved HTTP 409 conflict", err)
	}
	if errors.Is(err, publicationintent.ErrCompletionReconciled) || remote != (publicationintent.RemoteObject{}) {
		t.Fatalf("err=%v remote=%+v: a conflict after sending reported as a reconciliation without send", err, remote)
	}
	if !d.dataPutReceived.Load() {
		t.Fatal("arrangement broken: the data PUT did not consume the body")
	}
	if init, patches, _ := d.counts(); init != 1 || patches != 0 {
		t.Fatalf("initiations=%d patches=%d, want exactly one initiation and no pin of the journaled revision", init, patches)
	}
	if rev := atomic.LoadInt32(&d.revisionGets); rev != 0 {
		t.Fatalf("revisionGets=%d, want no reconcile of the journaled revision", rev)
	}
	// The journal keeps the journaled revision (nothing new is claimed) and
	// holds the session the adapter initiated BEFORE the body was sent, so the
	// next attempt resumes instead of starting over.
	if state.state.RevisionID != originalRev || state.state.SessionURL != d.srv.URL+"/session/opaque" {
		t.Fatalf("journal=%+v, want the journaled revision untouched and the initiated session persisted", state.state)
	}
}

// TestProviderEffectsRequireCurrentAuthorization: the effect authorization on
// the context is consulted before the journal write, the session initiation
// and the keepForever pin; a refusal at any of them stops that effect.
func TestProviderEffectsRequireCurrentAuthorization(t *testing.T) {
	d := newReconcileDrive(t)
	d.sessionCompleted = false
	state := &memoryState{}
	deny := errors.New("revoked")

	// Revoked up front: no journal write, no session, no PUT.
	ctx := publicationintent.WithEffectAuthorization(context.Background(), func(context.Context) error { return deny })
	if _, err := d.provider(state).Upload(ctx, reconcileAccount, reconcileFolder, reconcileKey, 3, strings.NewReader("abc")); !errors.Is(err, publicationintent.ErrUnauthorized) || !strings.Contains(err.Error(), deny.Error()) {
		t.Fatalf("err=%v, want the authorization refusal", err)
	}
	if state.state.FileID != "" {
		t.Fatalf("journal written after revocation: %+v", state.state)
	}
	if init, patches, _ := d.counts(); init != 0 || patches != 0 || d.sessionPuts != 0 {
		t.Fatalf("effects after revocation: initiations=%d patches=%d sessionPuts=%d", init, patches, d.sessionPuts)
	}

	// Revoked while the data PUT is in flight (the body's per-read check last
	// ran before it): the pin that follows the completion must be refused.
	d2 := newReconcileDrive(t)
	d2.objectExists = false // the pre-generated id is new: the session initiates
	state2 := &memoryState{}
	ctx2 := publicationintent.WithEffectAuthorization(context.Background(), func(context.Context) error {
		if d2.dataPutReceived.Load() {
			return deny
		}
		return nil
	})
	_, err := d2.provider(state2).Upload(ctx2, reconcileAccount, reconcileFolder, reconcileKey, 3, strings.NewReader("abc"))
	if !errors.Is(err, publicationintent.ErrUnauthorized) || !strings.Contains(err.Error(), deny.Error()) {
		t.Fatalf("err=%v, want the refusal before the pin", err)
	}
	if init, patches, _ := d2.counts(); init != 1 || patches != 0 || !d2.dataPutReceived.Load() {
		t.Fatalf("initiations=%d patches=%d dataPut=%t, want one session, the data PUT sent and NO pin", init, patches, d2.dataPutReceived.Load())
	}

	// Revoked after the revision metadata was read, i.e. between the pin's
	// last read and its keepForever PATCH: on the probe path nothing else
	// precedes the pin, so only the PATCH's own check can stop it.
	d3 := newReconcileDrive(t)
	d3.sessionCompleted = true
	state3 := &memoryState{state: journaledState(d3.srv.URL + "/session/opaque")}
	ctx3 := publicationintent.WithEffectAuthorization(context.Background(), func(context.Context) error {
		if atomic.LoadInt32(&d3.revisionGets) > 0 {
			return deny
		}
		return nil
	})
	_, err = d3.provider(state3).Upload(ctx3, reconcileAccount, reconcileFolder, reconcileKey, 3, strings.NewReader("abc"))
	if !errors.Is(err, publicationintent.ErrUnauthorized) || !strings.Contains(err.Error(), deny.Error()) {
		t.Fatalf("err=%v, want the refusal before the keepForever PATCH", err)
	}
	if init, patches, _ := d3.counts(); init != 0 || patches != 0 || atomic.LoadInt32(&d3.revisionGets) != 1 {
		t.Fatalf("initiations=%d patches=%d revisionGets=%d, want the pin's read done and NO PATCH", init, patches, atomic.LoadInt32(&d3.revisionGets))
	}
	if state3.state.RevisionID != originalRev {
		t.Fatalf("journal revision=%q changed on refusal", state3.state.RevisionID)
	}
}

// TestProviderLookupRefusesSwappedHeadBeforeAnyPin: the idempotency lookup pins
// the journaled revision only while it is still the file's head; a swapped
// head is refused before the PATCH, so neither revision is pinned.
func TestProviderLookupRefusesSwappedHeadBeforeAnyPin(t *testing.T) {
	d := newReconcileDrive(t)
	d.head = foreignRev
	state := &memoryState{state: journaledState("")}
	remote, found, err := d.provider(state).LookupByIdempotencyKey(context.Background(), reconcileAccount, reconcileFolder, reconcileKey)
	if err == nil || found || remote != (publicationintent.RemoteObject{}) {
		t.Fatalf("lookup remote=%+v found=%t err=%v, want a refusal", remote, found, err)
	}
	if errors.Is(err, ErrRevisionUnproven) || errors.Is(err, publicationintent.ErrCompletionReconciled) {
		t.Fatalf("err=%v: the revision is journaled; the refusal is about the changed head", err)
	}
	if init, patches, _ := d.counts(); init != 0 || patches != 0 {
		t.Fatalf("effects: initiations=%d patches=%d, want none", init, patches)
	}
	if state.state.RevisionID != originalRev {
		t.Fatalf("journal revision=%q", state.state.RevisionID)
	}
}

// TestProviderRevalidatesBeforeRestartPOSTAndBeforeSavingSession: the probe
// reads no body, so the per-read check never runs while it is in flight.
// (a) revoked while the probe waits, probe answers 404: the re-initiation POST
// must not be sent. (b) revoked while the first session's POST waits: the
// session URL must not be journaled afterwards.
func TestProviderRevalidatesBeforeRestartPOSTAndBeforeSavingSession(t *testing.T) {
	deny := errors.New("revoked")
	authorized := func(revoked *atomic.Bool) context.Context {
		return publicationintent.WithEffectAuthorization(context.Background(), func(context.Context) error {
			if revoked.Load() {
				return deny
			}
			return nil
		})
	}
	refusal := func(err error) bool {
		return errors.Is(err, publicationintent.ErrUnauthorized) && strings.Contains(err.Error(), deny.Error())
	}

	d := newReconcileDrive(t)
	d.sessionLive = false // the probe answers 404: Upload re-initiates internally
	var revoked atomic.Bool
	d.onProbe = func() { revoked.Store(true) }
	sessionURL := d.srv.URL + "/session/opaque"
	state := &memoryState{state: UploadState{FileID: reconcileFile, FolderID: reconcileFolder, SessionURL: sessionURL}}
	_, err := d.provider(state).Upload(authorized(&revoked), reconcileAccount, reconcileFolder, reconcileKey, 3, strings.NewReader("abc"))
	if !refusal(err) {
		t.Fatalf("(a) err=%v, want the refusal before the re-initiation POST", err)
	}
	if init, _, _ := d.counts(); init != 0 {
		t.Fatalf("(a) re-initiation POST sent after revocation: initiations=%d", init)
	}
	if state.state.SessionURL != sessionURL {
		t.Fatalf("(a) journal changed after revocation: %+v", state.state)
	}

	d2 := newReconcileDrive(t)
	d2.objectExists = false // new pre-generated id: the first session is initiated
	var revoked2 atomic.Bool
	d2.onInitiate = func() { revoked2.Store(true) }
	state2 := &memoryState{}
	_, err = d2.provider(state2).Upload(authorized(&revoked2), reconcileAccount, reconcileFolder, reconcileKey, 3, strings.NewReader("abc"))
	if !refusal(err) {
		t.Fatalf("(b) err=%v, want the refusal after the POST", err)
	}
	if init, _, _ := d2.counts(); init != 1 {
		t.Fatalf("(b) initiations=%d, want exactly the one POST that was already in flight", init)
	}
	if state2.state.FileID == "" {
		t.Fatalf("(b) the pre-generated id was not journaled before the POST: %+v", state2.state)
	}
	if state2.state.SessionURL != "" {
		t.Fatalf("(b) session URL journaled after revocation: %+v", state2.state)
	}
}

// TestHTTPStatusClassifiesOnlySanitizedAPIErrors: the accessor exposes the
// bare status of an apiError and nothing else (transport failures, which
// carry no response, are not HTTP errors).
func TestHTTPStatusClassifiesOnlySanitizedAPIErrors(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", &apiError{status: 503})
	if status, ok := HTTPStatus(err); !ok || status != 503 {
		t.Fatalf("status=%d ok=%t, want 503 through the wrap", status, ok)
	}
	for _, other := range []error{ErrTransport, ErrRevisionUnproven, context.Canceled, nil} {
		if _, ok := HTTPStatus(other); ok {
			t.Fatalf("%v classified as an HTTP error", other)
		}
	}
}
