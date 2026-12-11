package publicationdrive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// The torrent_v1_pieces evidence mode through the REAL Drive adapter over a
// fake Drive: the body has no prior digest, so what a readback is held to is
// the digest the pass OBSERVED at the upload boundary. Three Drive
// behaviours matter here. A 308 resume acknowledges a prefix the adapter
// re-reads from the body (io.CopyN to Discard) instead of re-sending it: the
// prefix must still be hashed, so the pass covers the whole file — what was
// DELIVERED to the adapter, including a prefix that was re-read, not sent. A
// body may also return, in the same call, the last bytes of that prefix and
// an error — the three tracked refusals, a GENERIC failure, or a composite
// errors.Join(io.EOF, ErrUnauthorized): the data PUT must not start after
// it, whatever the body would deliver next (gate 308). A status
// probe that answers 200 (the final acknowledgement was lost after the
// session completed) reads NOTHING from the body: there is no pass, and the
// journaled revision is read back only against a FRESH complete pass. And a
// refusal raised by the body while Drive is reading — the authorization
// guard, a cancellation — must keep its classification through both the
// prefix re-read and the data PUT, where the transport would otherwise
// report a generic send error and the sanitizing client would turn it into
// ErrTransport.
//
// The evidence is NOT integrable (no lease, no journal: see
// publicationintent/observed.go); the readbacks below are what a TEST holds
// the exact revision to, never something the packages produce.

const (
	driveAccount     = "drive-observed@example.invalid"
	driveRevision    = "revision-observed-1"
	driveAcknowledge = 5 // bytes Drive acknowledges before the 308
)

// observedDriveBody is a publicationintent.ProvenBody over fixed bytes that
// hashes what it DELIVERED (a pass), so the digest exists only once the
// whole file went through it.
type observedDriveBody struct {
	data    []byte
	origin  publicationintent.OriginIdentity
	off     int64
	closed  bool
	sha     [32]byte
	halfway bool

	// readCalls counts every Read: who read the body, and how many times.
	readCalls atomic.Int64
	// refuseAt/refuseErr/refuseOnce model a reader that returns, in the SAME
	// call, the last bytes before refuseAt and refuseErr (io.Reader may do
	// so; io.CopyN reads through a LimitReader that caps p to exactly the
	// remaining count, so the boundary is n reaching refuseAt, not passing
	// it); once=true lets it resume delivering on the next call.
	refuseAt   int64
	refuseErr  error
	refuseOnce bool
}

func (b *observedDriveBody) Read(p []byte) (int, error) {
	b.readCalls.Add(1)
	if b.refuseErr != nil && b.off >= b.refuseAt {
		err := b.refuseErr
		if b.refuseOnce {
			b.refuseErr = nil
		}
		return 0, err
	}
	if b.off >= int64(len(b.data)) {
		return 0, io.EOF
	}
	n := copy(p, b.data[b.off:])
	if b.refuseErr != nil && b.off+int64(n) >= b.refuseAt {
		// The last bytes before the refusal, together with it.
		n = int(b.refuseAt - b.off)
		err := b.refuseErr
		b.sha = sha256.Sum256(b.data[:b.off+int64(n)])
		b.off += int64(n)
		if b.refuseOnce {
			b.refuseErr = nil
		}
		return n, err
	}
	if b.halfway && b.off < int64(len(b.data))/2 && b.off+int64(n) >= int64(len(b.data))/2 {
		return 0, io.ErrUnexpectedEOF // the pass dies inside the file
	}
	b.sha = sha256.Sum256(b.data[:b.off+int64(n)]) // re-hashed over the prefix: fine for a fixture
	b.off += int64(n)
	return n, nil
}
func (b *observedDriveBody) Close() error                             { b.closed = true; return nil }
func (b *observedDriveBody) Origin() publicationintent.OriginIdentity { return b.origin }
func (b *observedDriveBody) Observed(size int64) (string, bool) {
	if b.off != size || b.halfway {
		return "", false
	}
	return hex.EncodeToString(b.sha[:]), true
}

type observedDriveStager struct {
	mu      sync.Mutex
	data    []byte
	origin  publicationintent.OriginIdentity
	bodies  []*observedDriveBody
	halfway bool
	// refusal handed to every body (see observedDriveBody.refuseAt).
	refuseAt   int64
	refuseErr  error
	refuseOnce bool
}

func (s *observedDriveStager) OpenProvenBody(context.Context, string, string, string, string) (publicationintent.ProvenBody, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := &observedDriveBody{data: s.data, origin: s.origin, halfway: s.halfway,
		refuseAt: s.refuseAt, refuseErr: s.refuseErr, refuseOnce: s.refuseOnce}
	s.bodies = append(s.bodies, b)
	return b, nil
}

func driveObservedRequest(size int64) publicationintent.ObservedRequest {
	origin := publicationintent.OriginIdentity{InfoHash: "0123456789abcdef0123456789abcdef01234567", FileIndex: 1, Offset: 300_000, Length: size}
	return publicationintent.ObservedRequest{OwnerID: 5, IntentID: "intent-drive-observed",
		NodeID: "node-pieces", SourcePath: "/disposable/staging/part-b.bin", AssetID: "asset-logical-1", AssetVersion: "local-version-1",
		AccountID: driveAccount, DestinationID: "folder-id", Key: "publication-intent:intent-drive-observed", Origin: origin}
}

// readGuard allows `allow` reads and refuses the next ones with err: it
// never touches a byte (publicationintent.ReadGuard).
type readGuard struct {
	allow int
	calls int
	err   error
}

func (g *readGuard) AuthorizeRead(context.Context) error {
	g.calls++
	if g.calls > g.allow {
		return g.err
	}
	return nil
}

// fakeDrive is the Drive v3 surface the adapter uses for one resumable
// upload and one exact-revision read: generateIds, session initiation, the
// status probe, the data PUT, file metadata, the revision pin and the
// revision download. `probeComplete` makes the status probe answer 200 (a
// session that is already complete — the lost final acknowledgement);
// `served` is what the revision download returns; `putAttempts` and
// `putReadErr` record the data PUTs, including those whose body broke off.
type fakeDrive struct {
	mu            sync.Mutex
	content       []byte
	served        []byte
	probeComplete bool
	pinned        bool // keepForever after the adapter's PATCH
	dataPUTs      int  // data PUTs that carried the whole remainder
	putAttempts   int  // data PUT requests seen, complete or not
	probes        int  // status probes (bytes */size, no body) answered 308
	putRanges     []string
	putReadErr    error
	// methodTally counts EVERY request by method, so a test can assert the
	// exact write surface the adapter exposed.
	gets, posts, puts, patches, deletes, others int
	// mediaGETs counts the alt=media full reads of a pinned revision — the
	// exact-version readback the closing cycle proves its verdict against.
	mediaGETs int
	// requests records every request as "METHOD path+rawquery" (no '?'),
	// before routing — so a 404 is logged too.
	requests []string
	// headAdvanceTo, when set, models a later edit of the SAME Drive file:
	// once the adapter's own pin has re-checked the head (the first file GET
	// after the PATCH), every later file GET reports this newer head. The
	// newer revision answers with the same size and keepForever =
	// headAdvanceKeep (a real edit by another client is NOT retained by
	// default).
	headAdvanceTo   string
	headAdvanceKeep bool
	pinHeadChecked  bool
	// recovered: an update session (the lost-acknowledgement recovery)
	// received the whole body; the head is then observedRecoveredRev, which
	// is pinned and served like the original revision.
	recovered, recoveredPinned bool
	updatePUTs                 int
	// refuseData, when set, answers every data PUT with this status and
	// JSON body (a Drive throttle mid-upload).
	refuseData     int
	refuseDataBody string
}

const observedRecoveredRev = "revision-observed-recovered"

func (f *fakeDrive) handler(t *testing.T, srvURL func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path+r.URL.RawQuery)
		switch r.Method {
		case http.MethodGet:
			f.gets++
		case http.MethodPost:
			f.posts++
		case http.MethodPut:
			f.puts++
		case http.MethodPatch:
			f.patches++
		case http.MethodDelete:
			f.deletes++
		default:
			f.others++
		}
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Errorf("auth header absent for %s", r.URL.Path)
		}
		f.mu.Lock()
		content, complete := f.content, f.probeComplete
		advanceTo, advanceKeep := f.headAdvanceTo, f.headAdvanceKeep
		f.mu.Unlock()
		size := strconv.Itoa(len(content))
		switch {
		case r.URL.Path == "/about":
			_, _ = io.WriteString(w, `{"user":{"emailAddress":"`+driveAccount+`"}}`)
		case r.URL.Path == "/files/generateIds":
			_, _ = io.WriteString(w, `{"ids":["pregenerated-file-id"]}`)
		case r.URL.Path == "/upload/files" && r.Method == http.MethodPost:
			w.Header().Set("Location", srvURL()+"/session/opaque")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/session/opaque" && r.Method == http.MethodPut:
			if r.Header.Get("Content-Range") == "bytes */"+size {
				if complete {
					// The session finished earlier; the head is the journaled revision.
					_, _ = io.WriteString(w, `{"id":"pregenerated-file-id","size":"`+size+`","headRevisionId":"`+driveRevision+`"}`)
					return
				}
				f.mu.Lock()
				f.probes++
				f.mu.Unlock()
				w.Header().Set("Range", "bytes=0-"+strconv.Itoa(driveAcknowledge-1))
				w.WriteHeader(308) // http.StatusResumeIncomplete: Drive's resumable "incomplete"
				return
			}
			f.mu.Lock()
			f.putAttempts++
			f.putRanges = append(f.putRanges, r.Header.Get("Content-Range"))
			refuse, refuseBody := f.refuseData, f.refuseDataBody
			f.mu.Unlock()
			if refuse != 0 {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(refuse)
				_, _ = io.WriteString(w, refuseBody)
				return
			}
			got, err := io.ReadAll(r.Body)
			if err != nil {
				// The client's body broke off mid-request: nothing to answer.
				f.mu.Lock()
				f.putReadErr = err
				f.mu.Unlock()
				return
			}
			want := "bytes " + strconv.Itoa(driveAcknowledge) + "-" + strconv.Itoa(len(content)-1) + "/" + size
			if gotRange := r.Header.Get("Content-Range"); gotRange != want {
				t.Errorf("data PUT range=%q want %q", gotRange, want)
			}
			if !bytes.Equal(got, content[driveAcknowledge:]) {
				t.Errorf("data PUT carried %d bytes that differ from the file's remainder", len(got))
			}
			f.mu.Lock()
			f.dataPUTs++
			f.mu.Unlock()
			_, _ = io.WriteString(w, `{"id":"pregenerated-file-id","size":"`+size+`","headRevisionId":"`+driveRevision+`"}`)
		case r.URL.Path == "/upload/files/pregenerated-file-id" && r.Method == http.MethodPatch:
			w.Header().Set("Location", srvURL()+"/session/update")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/session/update" && r.Method == http.MethodPut:
			if r.Header.Get("Content-Range") == "bytes */"+size {
				w.WriteHeader(308) // nothing received: offset 0
				return
			}
			got, err := io.ReadAll(r.Body)
			if err != nil || r.Header.Get("Content-Range") != "bytes 0-"+strconv.Itoa(len(content)-1)+"/"+size || !bytes.Equal(got, content) {
				t.Errorf("update PUT range=%q carried %d bytes (err %v), want the whole body from byte zero", r.Header.Get("Content-Range"), len(got), err)
				http.Error(w, "bad update body", http.StatusBadRequest)
				return
			}
			f.mu.Lock()
			f.recovered = true
			f.updatePUTs++
			f.mu.Unlock()
			_, _ = io.WriteString(w, `{"id":"pregenerated-file-id","size":"`+size+`","headRevisionId":"`+observedRecoveredRev+`"}`)
		case r.URL.Path == "/files/pregenerated-file-id/revisions/"+observedRecoveredRev && r.Method == http.MethodPatch:
			f.mu.Lock()
			f.recoveredPinned = true
			f.mu.Unlock()
			_, _ = io.WriteString(w, `{"id":"`+observedRecoveredRev+`","size":"`+size+`","keepForever":true}`)
		case r.URL.Path == "/files/pregenerated-file-id/revisions/"+observedRecoveredRev && r.URL.Query().Get("alt") == "media":
			f.mu.Lock()
			f.mediaGETs++
			served := append([]byte(nil), f.served...)
			f.mu.Unlock()
			_, _ = w.Write(served)
		case r.URL.Path == "/files/pregenerated-file-id/revisions/"+observedRecoveredRev:
			f.mu.Lock()
			keep := strconv.FormatBool(f.recoveredPinned)
			f.mu.Unlock()
			_, _ = io.WriteString(w, `{"id":"`+observedRecoveredRev+`","size":"`+size+`","keepForever":`+keep+`}`)
		case r.URL.Path == "/files/pregenerated-file-id" && r.Method == http.MethodGet:
			head := f.currentHead()
			_, _ = io.WriteString(w, `{"id":"pregenerated-file-id","size":"`+size+`","mimeType":"video/mp4","headRevisionId":"`+head+`","parents":["folder-id"]}`)
		case advanceTo != "" && r.URL.Path == "/files/pregenerated-file-id/revisions/"+advanceTo && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"id":"`+advanceTo+`","size":"`+size+`","keepForever":`+strconv.FormatBool(advanceKeep)+`}`)
		case r.URL.Path == "/files/pregenerated-file-id/revisions/"+driveRevision && r.Method == http.MethodPatch:
			f.mu.Lock()
			f.pinned = true
			f.mu.Unlock()
			_, _ = io.WriteString(w, `{"id":"`+driveRevision+`","size":"`+size+`","keepForever":true}`)
		case r.URL.Path == "/files/pregenerated-file-id/revisions/"+driveRevision && r.URL.Query().Get("alt") == "media":
			f.mu.Lock()
			f.mediaGETs++
			served := append([]byte(nil), f.served...)
			f.mu.Unlock()
			_, _ = w.Write(served)
		case r.URL.Path == "/files/pregenerated-file-id/revisions/"+driveRevision:
			f.mu.Lock()
			keep := "false"
			if f.pinned {
				keep = "true"
			}
			f.mu.Unlock()
			_, _ = io.WriteString(w, `{"id":"`+driveRevision+`","size":"`+size+`","keepForever":`+keep+`}`)
		default:
			http.NotFound(w, r)
		}
	}
}

// currentHead is the head revision a file GET reports. Without
// headAdvanceTo it is always the journaled revision; with it, the head moves
// once the adapter's post-PATCH pin check has been answered.
func (f *fakeDrive) currentHead() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recovered {
		return observedRecoveredRev
	}
	if f.headAdvanceTo == "" || !f.pinned {
		return driveRevision
	}
	if !f.pinHeadChecked {
		f.pinHeadChecked = true
		return driveRevision
	}
	return f.headAdvanceTo
}

func newFakeDriveProvider(t *testing.T, content []byte, state *memoryState) (*Provider, *fakeDrive, *observedDriveStager) {
	t.Helper()
	fake := &fakeDrive{content: content, served: content}
	var srv *httptest.Server
	srv = httptest.NewServer(fake.handler(t, func() string { return srv.URL }))
	t.Cleanup(srv.Close)
	p := &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL + "/upload", Token: "fixture-token", State: state, AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}}
	req := driveObservedRequest(int64(len(content)))
	stager := &observedDriveStager{data: content, origin: req.Origin}
	return p, fake, stager
}

// readback is what a TEST holds the exact-revision readback to.
func readback(ctx context.Context, provider publicationverify.Provider, remote publicationintent.RemoteObject, pass publicationintent.ObservedPass) error {
	_, err := publicationverify.Verify(ctx, provider, publicationverify.Expectation{
		AccountID: remote.AccountID, ObjectID: remote.ObjectID, Version: remote.Version, Size: pass.Size(), SHA256: pass.SHA256()})
	return err
}

func TestUploadObservedWithDrive308ResumeHashesTheAcknowledgedPrefixAndReadsBackThePinnedRevision(t *testing.T) {
	content := bytes.Repeat([]byte("observed-over-drive-308, "), 64)
	state := &memoryState{}
	provider, fake, stager := newFakeDriveProvider(t, content, state)
	req := driveObservedRequest(int64(len(content)))
	want := sha256Hex(content)

	obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, req, nil, publicationintent.DefaultStreamRestarts)
	if err != nil {
		t.Fatalf("UploadObserved: %v", err)
	}
	body := stager.bodies[0]
	// Drive acknowledged 5 bytes; the adapter RE-READ them from the body and
	// sent only the remainder: the pass still went through the whole file,
	// so the digest is the whole file's — the fixture's oracle, not Drive's.
	if body.off != int64(len(content)) || !body.closed || fake.dataPUTs != 1 {
		t.Fatalf("body off=%d closed=%v dataPUTs=%d, want the whole file read through the pass, one data PUT", body.off, body.closed, fake.dataPUTs)
	}
	pass := obs.Pass()
	if !pass.Complete() || pass.SHA256() != want || pass.Attempt() != 1 || pass.Origin() != req.Origin {
		t.Fatalf("pass=%+v, want the whole file's digest %s bound to the request's origin", pass, want)
	}
	if obs.Remote().AccountID != driveAccount || obs.Remote().ObjectID != "pregenerated-file-id" || obs.Remote().Version != driveRevision {
		t.Fatalf("remote=%+v, want the pre-generated id with the revision Drive reported for these bytes", obs.Remote())
	}
	if state.state.RevisionID != driveRevision {
		t.Fatalf("journal revision=%q, want the created revision captured before anything else", state.state.RevisionID)
	}
	// The exact revision is read back in full and held to the OBSERVED digest.
	if err := readback(context.Background(), provider, obs.Remote(), pass); err != nil {
		t.Fatalf("exact-version readback: %v", err)
	}
	// A Drive that serves other bytes at that revision is refused by the
	// readback; the observed digest is the only arbiter.
	fake.mu.Lock()
	fake.served = append([]byte(nil), content...)
	fake.served[7] ^= 0xff
	fake.mu.Unlock()
	if err := readback(context.Background(), provider, obs.Remote(), pass); !errors.Is(err, publicationverify.ErrDigestMismatch) {
		t.Fatalf("altered revision bytes: err=%v, want ErrDigestMismatch", err)
	}
}

func TestUploadObservedLostAcknowledgementNeedsAFreshPassBeforeTheReadback(t *testing.T) {
	content := bytes.Repeat([]byte("lost-acknowledgement, "), 48)
	// The journal proves the revision this operation created; the status
	// probe finds the session complete and the adapter reconciles WITHOUT
	// reading the body. (The revision is pre-loaded here: this models a
	// journaled revision, not the recovery of a response that never came.)
	state := &memoryState{state: UploadState{FileID: "pregenerated-file-id", FolderID: "folder-id", RevisionID: driveRevision}}
	// The journal row Save wrote at initiation: the file id is bound to its
	// logical destination, which every later metadata lookup re-resolves.
	state.destinations = map[string]string{driveAccount + "\x00pregenerated-file-id": "folder-id"}
	provider, fake, stager := newFakeDriveProvider(t, content, state)
	// The journaled session is the one the fake would have handed out.
	state.state.SessionURL = provider.BaseURL + "/session/opaque"
	fake.probeComplete = true
	req := driveObservedRequest(int64(len(content)))

	obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, req, nil, publicationintent.DefaultStreamRestarts)
	if !errors.Is(err, publicationintent.ErrCompletionReconciled) {
		t.Fatalf("err=%v, want ErrCompletionReconciled", err)
	}
	if body := stager.bodies[0]; body.off != 0 || !body.closed || fake.dataPUTs != 0 {
		t.Fatalf("body off=%d closed=%v dataPUTs=%d, want an unread body and no data PUT", body.off, body.closed, fake.dataPUTs)
	}
	if obs.Pass().Complete() || obs.Remote().Version != driveRevision {
		t.Fatalf("pass complete=%v remote=%+v, want no evidence and the journaled revision", obs.Pass().Complete(), obs.Remote())
	}
	// A dying source cannot produce the missing evidence either.
	stager.mu.Lock()
	stager.halfway = true
	stager.mu.Unlock()
	if _, err := publicationintent.ObservePass(context.Background(), stager, req, nil); !errors.Is(err, publicationintent.ErrStreamSource) {
		t.Fatalf("ObservePass over a dying source: err=%v, want ErrStreamSource", err)
	}
	// The revision is proven but no digest is durable: a FRESH complete pass
	// — nothing sent — is the only way to a readback, which then passes
	// against the exact revision and fails against other bytes.
	stager.mu.Lock()
	stager.halfway = false
	stager.mu.Unlock()
	pass, err := publicationintent.ObservePass(context.Background(), stager, req, nil)
	if err != nil {
		t.Fatalf("ObservePass: %v", err)
	}
	if !pass.Complete() || pass.SHA256() != sha256Hex(content) || pass.Attempt() != 0 || pass.Origin() != req.Origin {
		t.Fatalf("pass=%+v, want a whole-file observation bound to the request's origin", pass)
	}
	if fake.dataPUTs != 0 {
		t.Fatalf("an observation pass sent %d data PUTs, want none", fake.dataPUTs)
	}
	if err := readback(context.Background(), provider, obs.Remote(), pass); err != nil {
		t.Fatalf("exact-version readback of the reconciled revision: %v", err)
	}
	fake.mu.Lock()
	fake.served = bytes.Repeat([]byte("x"), len(content))
	fake.mu.Unlock()
	if err := readback(context.Background(), provider, obs.Remote(), pass); !errors.Is(err, publicationverify.ErrDigestMismatch) {
		t.Fatalf("foreign bytes at the pinned revision: err=%v, want ErrDigestMismatch", err)
	}
	// A body that serves another origin is refused by the contract before
	// Drive is asked for anything: no session is initiated for it.
	other := req
	other.Origin.InfoHash = "89abcdef0123456789abcdef0123456789abcdef"
	fake.mu.Lock()
	before := fake.putAttempts
	fake.mu.Unlock()
	if _, err := publicationintent.UploadObserved(context.Background(), provider, stager, other, nil, 0); !errors.Is(err, publicationintent.ErrSourceMismatch) {
		t.Fatalf("another origin: err=%v, want ErrSourceMismatch", err)
	}
	if stager.bodies[len(stager.bodies)-1].off != 0 || !stager.bodies[len(stager.bodies)-1].closed {
		t.Fatal("the refused body was read or left open")
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.putAttempts != before {
		t.Fatal("a data PUT was attempted for a refused origin")
	}
}

// TestDriveBodyRefusingOnTheLastPrefixBytePreventsThePUT: an io.Reader may
// return, in the SAME call, the last bytes of the acknowledged prefix AND a
// refusal. io.CopyN then reports success (the count was reached) while the
// tracker holds the refusal: the adapter must consult it and never start the
// data PUT. With a body that would RESUME delivering on the next call, the
// alternative is worse than a lost classification — the PUT would go on and
// the upload would "succeed" over a refusal.
func TestDriveBodyRefusingOnTheLastPrefixBytePreventsThePUT(t *testing.T) {
	content := bytes.Repeat([]byte("refused-on-the-last-prefix-byte, "), 48)
	for _, after := range []struct {
		name string
		once bool
	}{
		{"then resuming", true},
		{"keeping the refusal", false},
	} {
		for _, refusal := range []struct {
			name string
			err  error
		}{
			{"authorization", publicationintent.ErrUnauthorized},
			{"canceled", context.Canceled},
		} {
			t.Run(after.name+"/"+refusal.name, func(t *testing.T) {
				state := &memoryState{}
				provider, fake, stager := newFakeDriveProvider(t, content, state)
				stager.mu.Lock()
				stager.refuseAt, stager.refuseErr, stager.refuseOnce = driveAcknowledge, refusal.err, after.once
				stager.mu.Unlock()
				obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, driveObservedRequest(int64(len(content))), nil, publicationintent.DefaultStreamRestarts)
				if !errors.Is(err, refusal.err) || errors.Is(err, ErrTransport) {
					t.Fatalf("err=%v, want %v preserved and not ErrTransport", err, refusal.err)
				}
				if obs.Pass().Complete() || obs.Remote() != (publicationintent.RemoteObject{}) {
					t.Fatalf("a refused upload left evidence: %+v", obs)
				}
				body := stager.bodies[0]
				// Exactly ONE read: the one that returned the prefix's last bytes
				// with the refusal. A second one means the data PUT started
				// reading the body after the refusal.
				if calls := body.readCalls.Load(); calls != 1 || body.off != driveAcknowledge || !body.closed {
					t.Fatalf("body read %d times, off=%d closed=%v, want one read ending exactly at the acknowledged offset, then closed", calls, body.off, body.closed)
				}
				fake.mu.Lock()
				defer fake.mu.Unlock()
				if fake.dataPUTs != 0 || state.state.RevisionID != "" {
					t.Fatalf("dataPUTs=%d journal revision=%q, want no completed PUT and no revision journaled after a refusal", fake.dataPUTs, state.state.RevisionID)
				}
			})
		}
	}
}

// TestDriveKeepsTheBodyRefusalThroughThe308PrefixAndTheDataPUT: a refusal
// raised by the body's guard while Drive reads — ErrUnauthorized, a
// cancellation, a deadline — must arrive at the caller with its
// classification intact, both when it lands in the acknowledged prefix the
// adapter re-reads (io.CopyN) and when it lands in the data PUT (where the
// transport reports a send failure). In every case: no evidence, no
// revision journaled, no data PUT completed.
func TestDriveKeepsTheBodyRefusalThroughThe308PrefixAndTheDataPUT(t *testing.T) {
	content := bytes.Repeat([]byte("refused-mid-upload, "), 64) // 1,216 bytes: the acknowledged prefix (5) is only a fraction of it
	for _, phase := range []struct {
		name  string
		allow int // reads allowed before the guard refuses: 0 = prefix, 1 = data PUT
	}{
		{"308 prefix", 0},
		{"data PUT", 1},
	} {
		for _, refusal := range []struct {
			name string
			err  error
		}{
			{"authorization", publicationintent.ErrUnauthorized},
			{"canceled", context.Canceled},
			{"deadline", context.DeadlineExceeded},
		} {
			t.Run(phase.name+"/"+refusal.name, func(t *testing.T) {
				state := &memoryState{}
				provider, fake, stager := newFakeDriveProvider(t, content, state)
				guard := &readGuard{allow: phase.allow, err: refusal.err}
				obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, driveObservedRequest(int64(len(content))), guard, publicationintent.DefaultStreamRestarts)
				if !errors.Is(err, refusal.err) || errors.Is(err, ErrTransport) {
					t.Fatalf("err=%v, want %v preserved and not ErrTransport", err, refusal.err)
				}
				if obs.Pass().Complete() || obs.Remote() != (publicationintent.RemoteObject{}) {
					t.Fatalf("a refused upload left evidence: %+v", obs)
				}
				// Through the boundary the body delivered exactly the reads the
				// guard allowed: nothing in the prefix phase, the acknowledged
				// prefix (re-read, not re-sent) in the PUT phase. Either way far
				// short of the file, so nothing could be hashed.
				wantOff := int64(0)
				if phase.allow == 1 {
					wantOff = driveAcknowledge
				}
				if stager.bodies[0].off != wantOff || !stager.bodies[0].closed {
					t.Fatalf("body off=%d closed=%v, want %d delivered through the boundary and closed", stager.bodies[0].off, stager.bodies[0].closed, wantOff)
				}
				fake.mu.Lock()
				defer fake.mu.Unlock()
				if fake.dataPUTs != 0 || state.state.RevisionID != "" {
					t.Fatalf("dataPUTs=%d journal revision=%q, want no completed PUT and no revision journaled for a refused upload", fake.dataPUTs, state.state.RevisionID)
				}
				// In the PUT phase the body refuses on the transport's FIRST read
				// of it, and net/http flushes a request's headers only when its
				// write ended cleanly: whether the server even SAW the aborted
				// attempt is transport timing, not a guarantee. What is: no
				// completed PUT, at most one attempt, and any attempt seen starts
				// at the acknowledged offset.
				if fake.putAttempts > 1 {
					t.Fatalf("putAttempts=%d, want at most one data PUT attempt", fake.putAttempts)
				}
				for _, r := range fake.putRanges {
					if !strings.HasPrefix(r, "bytes "+strconv.Itoa(driveAcknowledge)+"-") {
						t.Fatalf("data PUT range=%q, want it to start at the acknowledged offset", r)
					}
				}
				if phase.allow == 0 && fake.putAttempts != 0 {
					t.Fatalf("putAttempts=%d, want none: the refusal landed in the prefix re-read", fake.putAttempts)
				}
				// The body delivered nothing at the boundary: the guard
				// refused before the first byte, so nothing could be hashed.
				if _, ok := stager.bodies[0].Observed(int64(len(content))); ok {
					t.Fatal("an unread body observed a digest")
				}
			})
		}
	}
}

// TestDriveBodyFailingOnTheLastPrefixBytePreventsThePUT closes gate 308 for
// every error the body may return with the prefix's last bytes, not only the
// three tracked refusals: a GENERIC error (a staging read failure, whose
// text may carry a path, a session URL or a token) and a COMPOSITE one
// (errors.Join(io.EOF, ErrUnauthorized) satisfies errors.Is(err, io.EOF),
// so a tracker that filters on errors.Is would drop it). io.CopyN reports
// success on the count either way. With a body that would RESUME delivering
// on the next call, the data PUT would otherwise start and the upload
// would "succeed" over a source that failed. Expected: exactly ONE status
// probe, ZERO data PUT attempts, no evidence, no revision journaled; the
// classification is kept (authorization) and no raw message leaves.
func TestDriveBodyFailingOnTheLastPrefixBytePreventsThePUT(t *testing.T) {
	const secret = "session-token-SECRET-do-not-publish"
	content := bytes.Repeat([]byte("failing-on-the-last-prefix-byte, "), 48)
	for _, after := range []struct {
		name string
		once bool
	}{
		{"then resuming", true},
		{"keeping the failure", false},
	} {
		for _, failure := range []struct {
			name    string
			err     error
			want    error // errors.Is must hold
			generic bool
		}{
			{"generic", errors.New("read /staging/part-b.bin?session=" + secret + " failed"), ErrSourceFailed, true},
			{"generic unexpected EOF", fmt.Errorf("staged read: %w", io.ErrUnexpectedEOF), ErrSourceFailed, true},
			{"composite EOF and authorization", errors.Join(io.EOF, publicationintent.ErrUnauthorized), publicationintent.ErrUnauthorized, false},
			{"composite EOF and cancellation", errors.Join(io.EOF, context.Canceled), context.Canceled, false},
			{"composite EOF and deadline", errors.Join(io.EOF, context.DeadlineExceeded), context.DeadlineExceeded, false},
		} {
			t.Run(after.name+"/"+failure.name, func(t *testing.T) {
				state := &memoryState{}
				provider, fake, stager := newFakeDriveProvider(t, content, state)
				stager.mu.Lock()
				stager.refuseAt, stager.refuseErr, stager.refuseOnce = driveAcknowledge, failure.err, after.once
				stager.mu.Unlock()
				obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, driveObservedRequest(int64(len(content))), nil, publicationintent.DefaultStreamRestarts)
				if err == nil || !errors.Is(err, failure.want) || errors.Is(err, ErrTransport) {
					t.Fatalf("err=%v, want %v preserved and not ErrTransport", err, failure.want)
				}
				if errors.Is(err, publicationintent.ErrUnauthorized) != errors.Is(failure.err, publicationintent.ErrUnauthorized) {
					t.Fatalf("err=%v, want the authorization classification of the body's failure %v", err, failure.err)
				}
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("the source's raw failure text leaked: %v", err)
				}
				if failure.generic && err.Error() != ErrSourceFailed.Error() {
					t.Fatalf("generic failure text=%q, want exactly the sanitized sentinel %q", err.Error(), ErrSourceFailed)
				}
				if obs.Pass().Complete() || obs.Remote() != (publicationintent.RemoteObject{}) {
					t.Fatalf("a failed upload left evidence: %+v", obs)
				}
				body := stager.bodies[0]
				// Exactly ONE read: the one that returned the prefix's last bytes
				// with the failure. A second one means the data PUT started
				// reading the body after the failure.
				if calls := body.readCalls.Load(); calls != 1 || body.off != driveAcknowledge || !body.closed {
					t.Fatalf("body read %d times, off=%d closed=%v, want one read ending exactly at the acknowledged offset, then closed", calls, body.off, body.closed)
				}
				fake.mu.Lock()
				defer fake.mu.Unlock()
				if fake.probes != 1 || fake.putAttempts != 0 || fake.dataPUTs != 0 {
					t.Fatalf("probes=%d putAttempts=%d dataPUTs=%d, want one permitted status probe and no data PUT after a source failure", fake.probes, fake.putAttempts, fake.dataPUTs)
				}
				if state.state.RevisionID != "" {
					t.Fatalf("journal revision=%q, want no revision journaled after a source failure", state.state.RevisionID)
				}
			})
		}
	}
}

// TestDriveKeepsACompositeFailureThroughTheDataPUT covers the SAME hole on
// the data PUT's side over the real net/http client: the body returns bytes
// TOGETHER with errors.Join(io.EOF, ErrUnauthorized) and then RESUMES.
// net/http reads an identity body with io.Copy over a LimitReader, so the
// body's error reaches the client even when the count was reached — but
// roundTrip selects between that write error and the server's response with
// no priority, and a server that already received every byte answers 200
// (the fake records a completed PUT). Whether the error or the 200 wins is
// timing, which is why the DETERMINISTIC proof of the post-200 gate is
// TestDriveTransferRefusesA200ObtainedOverAFailedSource; this one holds the
// whole loopback path to the same contract: the result is the refusal with
// its classification, no evidence, no revision journaled. The bytes already
// in flight cannot be recalled — which is why this is a refusal, never a
// proof, and why nothing is journaled from it.
func TestDriveKeepsACompositeFailureThroughTheDataPUT(t *testing.T) {
	content := bytes.Repeat([]byte("composite-in-the-data-put, "), 64) // 1,664 bytes: one transport buffer; the refusal lands mid-body or on its last byte
	for _, where := range []struct {
		name string
		at   int64
		// wantPUT: the most data PUTs the fake can COMPLETE. With the failure
		// riding the final bytes the server may see a clean end and answer 200
		// — the client must refuse that success (or the transport reports the
		// body error first); mid-PUT the body breaks off, so none can complete.
		wantPUT int
	}{
		{"mid PUT", driveAcknowledge + 1, 0},
		{"last PUT byte, Drive may answer 200", int64(len(content)), 1},
	} {
		// Each composite carries exactly one classification; the result must
		// carry THAT one (and the raw composite's text never).
		for _, refusal := range []struct {
			err  error
			want error
		}{
			{errors.Join(io.EOF, publicationintent.ErrUnauthorized), publicationintent.ErrUnauthorized},
			{errors.Join(io.EOF, context.Canceled), context.Canceled},
			{errors.Join(io.EOF, context.DeadlineExceeded), context.DeadlineExceeded},
		} {
			t.Run(where.name+"/"+strings.ReplaceAll(refusal.err.Error(), "\n", "+"), func(t *testing.T) {
				state := &memoryState{}
				provider, fake, stager := newFakeDriveProvider(t, content, state)
				// The body fails on the transport's read of the data PUT that
				// reaches `at`, with bytes, and then RESUMES: the only thing
				// standing between that and a "successful" upload over a
				// refusal is the adapter consulting the tracker.
				stager.mu.Lock()
				stager.refuseAt, stager.refuseErr, stager.refuseOnce = where.at, refusal.err, true
				stager.mu.Unlock()
				obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, driveObservedRequest(int64(len(content))), nil, publicationintent.DefaultStreamRestarts)
				if err == nil {
					t.Fatal("an upload whose source refused with a composite error succeeded")
				}
				if !errors.Is(err, refusal.want) || errors.Is(err, ErrTransport) {
					t.Fatalf("err=%v, want the refusal's classification %v (from %v) kept and not ErrTransport", err, refusal.want, refusal.err)
				}
				for _, other := range []error{publicationintent.ErrUnauthorized, context.Canceled, context.DeadlineExceeded} {
					if other != refusal.want && errors.Is(err, other) {
						t.Fatalf("err=%v, want only %v classified, not %v", err, refusal.want, other)
					}
				}
				if strings.Contains(err.Error(), "\n") {
					t.Fatalf("the composite's raw text leaked: %q", err.Error())
				}
				if obs.Pass().Complete() || obs.Remote() != (publicationintent.RemoteObject{}) {
					t.Fatalf("a refused upload left evidence: %+v", obs)
				}
				fake.mu.Lock()
				defer fake.mu.Unlock()
				// Exactly one probe; AT MOST one data PUT attempt and at most wantPUT
				// completed PUTs. What the fake witnessed is transport timing, not
				// a guarantee (see TestDriveKeepsTheBodyRefusalThroughThe308PrefixAndTheDataPUT):
				// net/http flushes a request's headers only when its write ended
				// cleanly, so a mid-PUT abort may never reach the server; and with
				// the failure on the last byte the client still gives up before
				// flushing, so the server may read a short body. The contract is on
				// the client side: the refusal, no evidence, no journal.
				if fake.probes != 1 || fake.putAttempts > 1 || fake.dataPUTs > where.wantPUT {
					t.Fatalf("probes=%d putAttempts=%d dataPUTs=%d, want one probe, at most one data PUT attempt and at most %d completed PUTs", fake.probes, fake.putAttempts, fake.dataPUTs, where.wantPUT)
				}
				if state.state.RevisionID != "" {
					t.Fatalf("journal revision=%q, want no revision journaled for a refused upload", state.state.RevisionID)
				}
				for _, r := range fake.putRanges {
					if !strings.HasPrefix(r, "bytes "+strconv.Itoa(driveAcknowledge)+"-") {
						t.Fatalf("data PUT range=%q, want it to start at the acknowledged offset", r)
					}
				}
			})
		}
	}
}

// TestBodyReadTrackerKeepsTheFirstNonEOFError pins the tracker's own
// contract: a pure io.EOF is not a failure; everything else — including a
// composite that merely satisfies errors.Is(err, io.EOF) — is, and the FIRST
// one wins; the mapped error keeps the classification (authorization,
// cancellation, deadline) and never carries the body's raw text.
func TestBodyReadTrackerKeepsTheFirstNonEOFError(t *testing.T) {
	composite := errors.Join(io.EOF, publicationintent.ErrUnauthorized)
	for _, tc := range []struct {
		name  string
		errs  []error
		want  error
		zero  bool
		exact string
	}{
		{"no error", nil, nil, true, ""},
		{"pure EOF only", []error{io.EOF, io.EOF}, nil, true, ""},
		{"generic", []error{errors.New("token=SECRET")}, ErrSourceFailed, false, ErrSourceFailed.Error()},
		// A WRAPPED io.EOF is not io.EOF: a body ending with fmt.Errorf("...:
		// %w", io.EOF) is not announcing its end the way an io.Reader must,
		// and the adapter does not guess — it is a failure, sanitized like
		// any generic one (distinct from the composite cases below, which
		// carry a classification and keep it).
		{"wrapped EOF only", []error{fmt.Errorf("end of stream: %w", io.EOF)}, ErrSourceFailed, false, ErrSourceFailed.Error()},
		{"composite EOF and authorization", []error{composite}, publicationintent.ErrUnauthorized, false, ""},
		{"composite EOF and cancellation", []error{errors.Join(io.EOF, context.Canceled)}, context.Canceled, false, ""},
		{"composite EOF and deadline", []error{errors.Join(io.EOF, context.DeadlineExceeded)}, context.DeadlineExceeded, false, ""},
		{"first failure wins", []error{errors.New("first-SECRET"), composite, context.Canceled}, ErrSourceFailed, false, ErrSourceFailed.Error()},
		{"first refusal wins", []error{context.Canceled, composite}, context.Canceled, false, ""},
		{"EOF after a failure keeps it", []error{composite, io.EOF}, publicationintent.ErrUnauthorized, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tracker := &bodyReadTracker{body: &scriptedReader{errs: tc.errs}}
			buf := make([]byte, 8)
			for range tc.errs {
				_, _ = tracker.Read(buf)
			}
			got := tracker.failure()
			if tc.zero {
				if got != nil {
					t.Fatalf("failure=%v, want none", got)
				}
				return
			}
			if got == nil || !errors.Is(got, tc.want) {
				t.Fatalf("failure=%v, want %v", got, tc.want)
			}
			if strings.Contains(got.Error(), "SECRET") || strings.Contains(got.Error(), "\n") {
				t.Fatalf("raw failure text leaked: %q", got.Error())
			}
			if tc.exact != "" && got.Error() != tc.exact {
				t.Fatalf("failure text=%q, want exactly %q", got.Error(), tc.exact)
			}
			// Stable: a later failure() call maps the SAME remembered error to the
			// same sanitized text and classification (the wrappers are fresh
			// values, so compare content, not pointers).
			again := tracker.failure()
			if again == nil || again.Error() != got.Error() || !errors.Is(again, tc.want) {
				t.Fatalf("failure() is not stable: the tracker must never clear or replace the first failure (now %v)", again)
			}
		})
	}
}

// scriptedReader returns one scripted result per Read.
type scriptedReader struct {
	errs []error
	i    int
}

func (r *scriptedReader) Read([]byte) (int, error) {
	if r.i >= len(r.errs) {
		return 0, io.EOF
	}
	err := r.errs[r.i]
	r.i++
	if err == nil || errors.Is(err, io.EOF) {
		return 0, err
	}
	return 0, err
}

// TestDriveTransferRefusesA200ObtainedOverAFailedSource is the DETERMINISTIC
// proof of the data PUT's own gate, which the httptest loopback cannot give:
// net/http reads an identity body with io.Copy over a LimitReader and reports
// the body's error even when the count was reached, but roundTrip selects
// between that write error and the server's response with no priority — and
// a server that already received every byte answers 200. Whether the error or
// the 200 wins is timing. Here the transport is a fake RoundTripper with the
// semantics the adapter must not rely on: it reads exactly the announced
// remainder with io.CopyN (the body's failure, riding the last bytes, is
// dropped) and answers 200. The adapter must still refuse: the result is the
// sanitized classification, consumed (the bytes were sent), no meta to
// journal. A clean body must still succeed (control).
func TestDriveTransferRefusesA200ObtainedOverAFailedSource(t *testing.T) {
	const size = 64
	content := bytes.Repeat([]byte("x"), size)
	for _, tc := range []struct {
		name  string
		err   error // returned by the body with the LAST bytes of the data PUT
		want  error // errors.Is must hold; nil = success expected
		exact string
	}{
		{"clean control", nil, nil, ""},
		{"composite EOF and authorization", errors.Join(io.EOF, publicationintent.ErrUnauthorized), publicationintent.ErrUnauthorized, ""},
		{"composite EOF and cancellation", errors.Join(io.EOF, context.Canceled), context.Canceled, ""},
		{"generic", errors.New("read failed: token=SECRET"), ErrSourceFailed, ErrSourceFailed.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &putCompletesRT{t: t, content: content}
			provider := &Provider{Client: &http.Client{Transport: rt}, Token: "fixture-token"}
			session := "https://drive.invalid/upload/session/opaque"
			body := &lastByteFails{data: content, err: tc.err} // from byte zero: the adapter itself re-reads the acknowledged prefix
			meta, consumed, err := provider.transfer(context.Background(), provider.Client, "https://drive.invalid/upload", session, "pregenerated-file-id", size, body)
			if tc.want == nil {
				if err != nil || !consumed || meta.ID != "pregenerated-file-id" {
					t.Fatalf("clean upload: meta=%+v consumed=%v err=%v, want success", meta, consumed, err)
				}
			} else {
				if err == nil || !errors.Is(err, tc.want) || errors.Is(err, ErrTransport) || !consumed {
					t.Fatalf("meta=%+v consumed=%v err=%v, want the source's failure %v kept (not ErrTransport) and consumed", meta, consumed, err, tc.want)
				}
				if meta.ID != "" || meta.Size != 0 || meta.HeadRevisionID != "" {
					t.Fatalf("a refused upload returned meta to journal: %+v", meta)
				}
				if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "\n") {
					t.Fatalf("raw failure text leaked: %q", err.Error())
				}
				if tc.exact != "" && err.Error() != tc.exact {
					t.Fatalf("failure text=%q, want exactly the sanitized sentinel %q", err.Error(), tc.exact)
				}
			}
			rt.mu.Lock()
			defer rt.mu.Unlock()
			if rt.probes != 1 || rt.puts != 1 || rt.putBytes != size-driveAcknowledge {
				t.Fatalf("probes=%d puts=%d putBytes=%d, want one status probe and one data PUT carrying exactly the remainder", rt.probes, rt.puts, rt.putBytes)
			}
		})
	}
}

// putCompletesRT answers the status probe with a 308 acknowledging
// driveAcknowledge bytes, then reads the data PUT's body with io.CopyN (a
// failure returned with the bytes that complete the count is dropped, as a
// transport that reached its count would) and answers 200 with a complete
// upload document.
type putCompletesRT struct {
	t        *testing.T
	content  []byte
	mu       sync.Mutex
	probes   int
	puts     int
	putBytes int64
}

func (rt *putCompletesRT) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Authorization") != "Bearer fixture-token" {
		rt.t.Errorf("auth header absent")
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if req.Method != http.MethodPut || req.URL.Path != "/upload/session/opaque" {
		rt.t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
		return nil, errors.New("unexpected request")
	}
	if req.Body == nil {
		rt.probes++
		// 308 Resume Incomplete: Drive's resumable "incomplete", as the loopback fake answers.
		return &http.Response{StatusCode: 308, Header: http.Header{"Range": {"bytes=0-" + strconv.Itoa(driveAcknowledge-1)}}, Body: http.NoBody, Request: req}, nil
	}
	rt.puts++
	n, err := io.CopyN(io.Discard, req.Body, rt.contentLen())
	rt.putBytes += n
	if err != nil {
		rt.t.Errorf("the fake transport did not reach its count: %v", err)
	}
	_ = req.Body.Close()
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"pregenerated-file-id","size":"` + strconv.Itoa(len(rt.content)) + `","headRevisionId":"` + driveRevision + `"}`)), Request: req}, nil
}

func (rt *putCompletesRT) contentLen() int64 { return int64(len(rt.content)) - driveAcknowledge }

// lastByteFails serves the acknowledged prefix cleanly and, when reading
// the data PUT, returns ALL remaining bytes together with err (once); err
// nil makes it a clean body.
type lastByteFails struct {
	data    []byte
	off     int64
	err     error
	failErr error
}

func (b *lastByteFails) Read(p []byte) (int, error) {
	if b.off >= int64(len(b.data)) {
		return 0, io.EOF
	}
	n := copy(p, b.data[b.off:])
	b.off += int64(n)
	if b.err != nil && b.off >= int64(len(b.data)) && b.failErr == nil {
		b.failErr = b.err
		return n, b.err
	}
	return n, nil
}

// TestDriveTransferRefusesA200ArrivingWhileTheSourceIsStillBeingRead pins
// the SUCCESS side of gate 308. failure() only sees reads that already
// returned; net/http may hand the adapter the response while its write loop
// is still inside the body's Read (transport.go roundTrip, Go 1.27). A
// 200/201 that arrives then is not accepted: the adapter requires, before it
// takes any meta, that no read is in course, that the bytes of COMPLETED
// reads equal the remainder it announced, and that no failure was recorded.
// Otherwise it refuses (ErrSourceUnsettled, consumed: the bytes were sent),
// closes the response — which cancels the request's context and releases
// the connection — and forbids new reads. It does NOT wait for the read in
// course: that read ends when the SOURCE returns (a cooperative source
// returns once its owner closes it; a source stuck in Read keeps that one
// transport goroutine until it does). What the late read then returns —
// clean bytes or a refusal — changes nothing: the upload was already refused
// and nothing was journaled.
func TestDriveTransferRefusesA200ArrivingWhileTheSourceIsStillBeingRead(t *testing.T) {
	const size = 64
	content := bytes.Repeat([]byte("y"), size)
	for _, tc := range []struct {
		name string
		late error // what the blocked read returns once released
	}{
		{"late clean bytes", nil},
		{"late refusal", errors.Join(io.EOF, publicationintent.ErrUnauthorized)},
		{"late generic failure", errors.New("token=SECRET")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := newBlockingSource(content)
			body.late = tc.late
			t.Cleanup(body.unblock)
			rt := newAsync200RT(t, body)
			provider := &Provider{Client: &http.Client{Transport: rt}, Token: "fixture-token"}
			type result struct {
				meta     fileMeta
				consumed bool
				err      error
			}
			done := make(chan result, 1)
			go func() {
				meta, consumed, err := provider.transfer(context.Background(), provider.Client, "https://drive.invalid/upload", "https://drive.invalid/upload/session/opaque", "pregenerated-file-id", size, body)
				done <- result{meta, consumed, err}
			}()
			// The PUT's read has begun and is blocked INSIDE the source.
			select {
			case <-body.blocked:
			case <-time.After(5 * time.Second):
				t.Fatal("the data PUT never started reading the body")
			}
			// The adapter must refuse WITHOUT waiting for that read.
			var got result
			select {
			case got = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("transfer waited for a read in course instead of refusing")
			}
			if !errors.Is(got.err, ErrSourceUnsettled) || !got.consumed || got.meta.ID != "" {
				t.Fatalf("meta=%+v consumed=%v err=%v, want ErrSourceUnsettled, consumed and no meta", got.meta, got.consumed, got.err)
			}
			if strings.Contains(got.err.Error(), "SECRET") {
				t.Fatalf("raw failure text leaked: %q", got.err.Error())
			}
			select {
			case <-rt.requestDone:
			case <-time.After(5 * time.Second):
				t.Fatal("the request context was not canceled")
			}
			if rt.puts != 1 || rt.probes != 1 {
				t.Fatalf("probes=%d puts=%d, want one probe and one data PUT", rt.probes, rt.puts)
			}
			// Let the read in course end. The transport's goroutine then asks
			// the body for more: the tracker must refuse to start a new read.
			readsAtBlock := body.reads.Load()
			body.unblock()
			select {
			case <-rt.finished:
			case <-time.After(5 * time.Second):
				t.Fatal("the transport goroutine did not finish after the read was released")
			}
			// The read in course returned the bytes it had taken, with
			// whatever it had to say; from then on NO read reached the source
			// (its count did not move) and the transport's next read was
			// refused with nothing.
			if body.reads.Load() != readsAtBlock || rt.bytes.Load() != int64(size)-driveAcknowledge || rt.afterBytes.Load() != 0 || !rt.afterRefused.Load() {
				t.Fatalf("source reads %d->%d, bytes=%d after-release bytes=%d refused=%v, want the source never read again, the remainder delivered and the next read refused with nothing", readsAtBlock, body.reads.Load(), rt.bytes.Load(), rt.afterBytes.Load(), rt.afterRefused.Load())
			}
			if rt.inCourseFailed.Load() != (tc.late != nil) {
				t.Fatalf("the read in course reported failure=%v, want %v", rt.inCourseFailed.Load(), tc.late != nil)
			}
		})
	}
}

// TestDriveTransferRefusesA200WithFewerBytesThanAnnounced: the response
// arrives with no read in course, but the COMPLETED reads delivered less
// than the remainder the adapter announced — Drive answered before the body
// was read to its end. Success is not accepted either.
func TestDriveTransferRefusesA200WithFewerBytesThanAnnounced(t *testing.T) {
	const size = 64
	content := bytes.Repeat([]byte("z"), size)
	body := &slowSource{data: content} // one byte per read, never blocking
	rt := &early200RT{t: t, reads: 1}
	provider := &Provider{Client: &http.Client{Transport: rt}, Token: "fixture-token"}
	meta, consumed, err := provider.transfer(context.Background(), provider.Client, "https://drive.invalid/upload", "https://drive.invalid/upload/session/opaque", "pregenerated-file-id", size, body)
	if !errors.Is(err, ErrSourceUnsettled) || !consumed || meta.ID != "" {
		t.Fatalf("meta=%+v consumed=%v err=%v, want ErrSourceUnsettled, consumed and no meta", meta, consumed, err)
	}
	if rt.puts != 1 || rt.bytes != 1 {
		t.Fatalf("puts=%d bytes=%d, want one data PUT that read one byte before answering 200", rt.puts, rt.bytes)
	}
	// The clean control: the same transport reading the WHOLE remainder
	// before answering is a success.
	rt = &early200RT{t: t, reads: size - driveAcknowledge}
	provider.Client = &http.Client{Transport: rt}
	meta, consumed, err = provider.transfer(context.Background(), provider.Client, "https://drive.invalid/upload", "https://drive.invalid/upload/session/opaque", "pregenerated-file-id", size, &slowSource{data: content})
	if err != nil || !consumed || meta.ID != "pregenerated-file-id" {
		t.Fatalf("clean control: meta=%+v consumed=%v err=%v, want success", meta, consumed, err)
	}
}

// blockingSource serves the acknowledged prefix, then on the data PUT's
// first read takes every remaining byte, signals `blocked` and does not
// return until `release` is closed — a source whose Read is in course.
type blockingSource struct {
	data    []byte
	off     int64
	late    error
	blocked chan struct{}
	release chan struct{}
	reads   atomic.Int64
	once    sync.Once
	free    sync.Once
	ctx     context.Context // optional cooperative cancellation
}

func newBlockingSource(data []byte) *blockingSource {
	return &blockingSource{data: data, blocked: make(chan struct{}), release: make(chan struct{})}
}

func (b *blockingSource) unblock() { b.free.Do(func() { close(b.release) }) }

func (b *blockingSource) Read(p []byte) (int, error) {
	b.reads.Add(1)
	if b.off >= int64(len(b.data)) {
		return 0, io.EOF
	}
	n := copy(p, b.data[b.off:])
	b.off += int64(n)
	if b.off == int64(len(b.data)) {
		b.once.Do(func() { close(b.blocked) })
		if b.ctx == nil {
			<-b.release
		} else {
			select {
			case <-b.release:
			case <-b.ctx.Done():
				return 0, b.ctx.Err()
			}
		}
		return n, b.late
	}
	return n, nil
}

// async200RT reads the data PUT on its own goroutine (as net/http's write
// loop does) and answers 200 once that read is blocked inside the source,
// without waiting for it. The goroutine reads until the body reports an
// end (bytes/inCourseFailed: what it delivered, and whether the read in
// course returned a failure) and then tries ONE more read, which the
// adapter must have forbidden (afterBytes/afterRefused).
type async200RT struct {
	t              *testing.T
	body           *blockingSource
	probes         int32
	puts           int32
	bytes          atomic.Int64
	inCourseFailed atomic.Bool
	afterBytes     atomic.Int64
	afterRefused   atomic.Bool
	finished       chan struct{}
	requestDone    <-chan struct{}
}

func newAsync200RT(t *testing.T, body *blockingSource) *async200RT {
	return &async200RT{t: t, body: body, finished: make(chan struct{})}
}

func (rt *async200RT) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Authorization") != "Bearer fixture-token" {
		rt.t.Errorf("auth header absent")
	}
	if req.Body == nil {
		atomic.AddInt32(&rt.probes, 1)
		return &http.Response{StatusCode: 308, Header: http.Header{"Range": {"bytes=0-" + strconv.Itoa(driveAcknowledge-1)}}, Body: http.NoBody, Request: req}, nil
	}
	atomic.AddInt32(&rt.puts, 1)
	rt.requestDone = req.Context().Done()
	go func() {
		defer close(rt.finished)
		defer req.Body.Close()
		buf := make([]byte, 32)
		for {
			n, err := req.Body.Read(buf) // the last one blocks inside the source until released
			rt.bytes.Add(int64(n))
			if err != nil {
				rt.inCourseFailed.Store(err != io.EOF) // EOF is the body's clean end, not a failure
				break
			}
		}
		n, err := req.Body.Read(buf) // after the body's end: must not reach the source
		rt.afterBytes.Store(int64(n))
		rt.afterRefused.Store(err != nil)
	}()
	select {
	case <-rt.body.blocked: // the read is in course inside the source
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"pregenerated-file-id","size":"` + strconv.Itoa(len(rt.body.data)) + `","headRevisionId":"` + driveRevision + `"}`)), Request: req}, nil
}

// slowSource delivers one byte per read and never blocks.
type slowSource struct {
	data []byte
	off  int64
}

func (b *slowSource) Read(p []byte) (int, error) {
	if b.off >= int64(len(b.data)) {
		return 0, io.EOF
	}
	p[0] = b.data[b.off]
	b.off++
	return 1, nil
}

// early200RT answers the probe with 308 and the data PUT with 200 after
// exactly `reads` reads of its body.
type early200RT struct {
	t      *testing.T
	reads  int
	probes int32
	puts   int32
	bytes  int64
}

func (rt *early200RT) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body == nil {
		atomic.AddInt32(&rt.probes, 1)
		return &http.Response{StatusCode: 308, Header: http.Header{"Range": {"bytes=0-" + strconv.Itoa(driveAcknowledge-1)}}, Body: http.NoBody, Request: req}, nil
	}
	atomic.AddInt32(&rt.puts, 1)
	buf := make([]byte, 4)
	for i := 0; i < rt.reads; i++ {
		n, err := req.Body.Read(buf)
		rt.bytes += int64(n)
		if err != nil {
			break
		}
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"pregenerated-file-id","size":"` + "64" + `","headRevisionId":"` + driveRevision + `"}`)), Request: req}, nil
}

// sequentialBlockingBody deliberately does not support concurrent Read and Close.
type sequentialBlockingBody struct {
	*blockingSource
	origin         publicationintent.OriginIdentity
	closed         chan struct{}
	active         atomic.Bool
	overlap        atomic.Bool
	completedReads int // intentionally non-atomic; serialized by ownership, checked by -race
}

func (b *sequentialBlockingBody) Read(p []byte) (int, error) {
	b.active.Store(true)
	defer b.active.Store(false)
	n, err := b.blockingSource.Read(p)
	b.completedReads++
	return n, err
}
func (b *sequentialBlockingBody) Origin() publicationintent.OriginIdentity { return b.origin }
func (b *sequentialBlockingBody) Observed(int64) (string, bool) {
	panic("an upload with an unsettled source must not ask for its digest")
}
func (b *sequentialBlockingBody) SourceError() error {
	if b.active.Load() {
		panic("source inspected while Read was active")
	}
	return nil
}
func (b *sequentialBlockingBody) Close() error {
	b.overlap.Store(b.active.Load())
	b.completedReads = 0
	close(b.closed)
	return nil
}

type openObservedFunc func(context.Context) (publicationintent.ProvenBody, error)

func (f openObservedFunc) OpenProvenBody(ctx context.Context, _, _, _, _ string) (publicationintent.ProvenBody, error) {
	return f(ctx)
}

type observedRoundTripFunc func(*http.Request) (*http.Response, error)

func (f observedRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestUploadObservedWithDriveClosesAnUnsettledSourceOnlyAfterRead(t *testing.T) {
	for _, cooperative := range []bool{true, false} {
		t.Run(fmt.Sprintf("cooperative=%t", cooperative), func(t *testing.T) {
			content := bytes.Repeat([]byte("y"), 64)
			req := driveObservedRequest(int64(len(content)))
			state := &memoryState{}
			provider, _, _ := newFakeDriveProvider(t, content, state)
			// The transport below is a custom RoundTripper: boundedClient only
			// accepts such a client when it bounds ITSELF (an overall Timeout).
			provider.Client.Timeout = time.Minute
			body := &sequentialBlockingBody{blockingSource: newBlockingSource(content), origin: req.Origin, closed: make(chan struct{})}
			t.Cleanup(body.unblock)
			rt := newAsync200RT(t, body.blockingSource)
			provider.Client.Transport = observedRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/session/opaque" {
					return rt.RoundTrip(r)
				}
				return http.DefaultTransport.RoundTrip(r)
			})
			var opens int
			stager := openObservedFunc(func(ctx context.Context) (publicationintent.ProvenBody, error) {
				opens++
				if cooperative {
					body.ctx = ctx
				}
				return body, nil
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			obs, err := publicationintent.UploadObserved(ctx, provider, stager, req, nil, 1)
			if !errors.Is(err, ErrSourceUnsettled) || obs.Pass().Complete() || obs.Remote().ObjectID != "" || state.state.RevisionID != "" || opens != 1 {
				t.Errorf("observation=%+v revision=%q opens=%d err=%v, want uncertain with no evidence, journal or retry", obs, state.state.RevisionID, opens, err)
			}
			if !cooperative {
				select {
				case <-body.closed:
					t.Error("source closed while Read was deliberately blocked")
				default:
				}
				body.unblock()
			}
			select {
			case <-body.closed:
			case <-time.After(time.Second):
				t.Fatal("source was not canceled and closed")
			}
			if body.overlap.Load() {
				t.Error("source Close overlapped Read")
			}
			select {
			case <-rt.finished:
			case <-time.After(time.Second):
				t.Fatal("request writer did not stop")
			}
			select {
			case <-rt.requestDone:
			case <-time.After(time.Second):
				t.Error("request context was not canceled")
			}
		})
	}
}

// rangeProbeRT answers the status probe with a 308 carrying `header`
// verbatim and counts what comes after: a data PUT must only ever follow a
// Range header the adapter accepts.
type rangeProbeRT struct {
	t      *testing.T
	header string
	probes int
	puts   int
}

func (rt *rangeProbeRT) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Authorization") != "Bearer fixture-token" {
		rt.t.Errorf("auth header absent")
	}
	if req.Method != http.MethodPut || req.URL.Path != "/upload/session/opaque" {
		rt.t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
		return nil, errors.New("unexpected request")
	}
	if req.Body == nil {
		rt.probes++
		return &http.Response{StatusCode: 308, Header: http.Header{"Range": {rt.header}}, Body: http.NoBody, Request: req}, nil
	}
	rt.puts++
	_, _ = io.Copy(io.Discard, req.Body)
	_ = req.Body.Close()
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"pregenerated-file-id","size":"64","headRevisionId":"` + driveRevision + `"}`)), Request: req}, nil
}

// TestDriveTransferParsesTheResumableRangeExplicitly pins the three refusal
// paths of the probe's Range parse — no "bytes=0-" prefix (strings.Cut
// misses), an end strconv.ParseInt refuses, and an end outside [0, size) —
// each refused with "invalid Drive resumable offset" BEFORE any body byte is
// read, with NO data PUT attempt. The control is the shape Drive sends.
func TestDriveTransferParsesTheResumableRangeExplicitly(t *testing.T) {
	const size = 64
	content := bytes.Repeat([]byte("r"), size)
	for _, tc := range []struct {
		name    string
		header  string
		valid   bool
		wantPUT int
	}{
		{"valid prefix puts once", "bytes=0-31", true, 1},
		{"prefix missing", "bytes=5-9", false, 0},
		{"prefix without an end", "bytes=0-", false, 0},
		{"end is not a number", "bytes=0-abc", false, 0},
		{"end is the whole size", "bytes=0-64", false, 0},
		{"negative end", "bytes=0--1", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &rangeProbeRT{t: t, header: tc.header}
			provider := &Provider{Client: &http.Client{Transport: rt}, Token: "fixture-token"}
			meta, consumed, err := provider.transfer(context.Background(), provider.Client, "https://drive.invalid/upload", "https://drive.invalid/upload/session/opaque", "pregenerated-file-id", size, &slowSource{data: content})
			if !tc.valid {
				if err == nil || err.Error() != "invalid Drive resumable offset" {
					t.Fatalf("header=%q err=%v, want invalid Drive resumable offset", tc.header, err)
				}
				if consumed || meta.ID != "" {
					t.Fatalf("consumed=%v meta=%+v, want nothing consumed for a malformed Range", consumed, meta)
				}
			} else if err != nil || !consumed || meta.ID != "pregenerated-file-id" {
				t.Fatalf("header=%q meta=%+v consumed=%v err=%v, want the upload accepted", tc.header, meta, consumed, err)
			}
			if rt.probes != 1 || rt.puts != tc.wantPUT {
				t.Fatalf("probes=%d puts=%d, want one probe and %d data PUT(s)", rt.probes, rt.puts, tc.wantPUT)
			}
		})
	}
}
