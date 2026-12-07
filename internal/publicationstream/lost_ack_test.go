package publicationstream

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// This file holds the regressions for the LOST FINAL ACKNOWLEDGEMENT and for
// resuming AFTER the revision was journaled.
//
// The contract under test:
//
//   - an upload whose body the provider CONSUMED is a different result from a
//     completion the provider RECONCILED (status probe 200/201, or the 409 of
//     a re-initiation) without reading the body: the latter is reported as
//     ErrCompletionReconciled, never as ErrIncompleteStream, and never turns
//     into a terminal failure;
//   - the ONLY revision a reconciliation may use is the one already journaled
//     for this operation. A lost acknowledgement leaves no such evidence: the
//     probe's head is never written to the journal, adopted or pinned; the
//     body is streamed again into an UPDATE session of the same file and the
//     revision that completion reports is the one journaled and pinned (a
//     completion without a revision stays ErrRevisionUnproven);
//   - a head swapped after the original revision was journaled is refused
//     before any pin: the foreign revision is neither adopted nor pinned, and
//     the journaled revision is left untouched;
//   - the intent is only marked verified after the exact pinned revision is
//     read back and its SHA-256 equals the manifest;
//   - authorization revoked while the uploader waits on the probe prevents
//     the keepForever pin and the RemoteCreated commit.
//
// Every test runs against loopback only.

// lostAckSpecs is a small fixture (one unaligned file below the cache
// capacity) so each lost-ACK scenario streams a few MiB, not the full one.
var lostAckSpecs = []fixtureSpec{
	{Path: "video/part-a.bin", Length: 3*miB + 12345},
	{Path: "extras/credits.bin", Length: 2*miB + 54321},
}

// recordingStager keeps every body StreamUpload opened, so a test can prove
// which body was consumed and which was left at byte zero.
type recordingStager struct {
	*boundStager
	mu     sync.Mutex
	bodies []*Body
}

func (r *recordingStager) OpenBody(ctx context.Context, node, path, asset, version string) (publicationintent.StreamingBody, error) {
	b, err := r.boundStager.OpenBody(ctx, node, path, asset, version)
	if err != nil {
		return nil, err
	}
	body := b.(*Body)
	r.mu.Lock()
	r.bodies = append(r.bodies, body)
	r.mu.Unlock()
	return b, nil
}

func (r *recordingStager) opened() []*Body {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*Body(nil), r.bodies...)
}

func (h *harness) recordingStager(s *Source, index int) *recordingStager {
	return &recordingStager{boundStager: h.stager(s, index)}
}

// loseFinalACK arms the receiver: the next completed upload is stored but its
// final response is dropped.
func (d *fakeDrive) armLostFinalACK() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.loseFinalACK = true
}

func journalRevision(t *testing.T, st publicationdrive.StateStore, destination, key string) string {
	t.Helper()
	state, err := st.Load(context.Background(), driveAcct, destination, key)
	if err != nil {
		t.Fatalf("journal load: %v", err)
	}
	return state.RevisionID
}

func offsetsOf(bodies []*Body) []int64 {
	out := make([]int64, len(bodies))
	for i, b := range bodies {
		out[i] = b.Offset()
	}
	return out
}

func inconclusive(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("inconclusive recovery completed")
	}
	if errors.Is(err, publicationintent.ErrCompletionReconciled) || errors.Is(err, publicationintent.ErrIncompleteStream) || errors.Is(err, publicationintent.ErrSourceMismatch) || errors.Is(err, publicationintent.ErrStreamSource) {
		t.Fatalf("err=%v: an inconclusive recovery must not be reported as reconciled or as a source/manifest disagreement", err)
	}
}

// TestStreamUploadLostFinalACKIsRecoveredByANewRevision: the acknowledgement
// is lost, so the journal holds no revision. On the next attempt the head the
// receiver reports is never adopted: the body is streamed again, in full,
// into an UPDATE session of the same file, and the revision its completion
// reports is the one journaled and pinned — whether the completed session
// reports its head, the session expired (409), or someone rewrote the head
// with the same size. A completion that omits the revision stays unproven
// (nothing journaled or pinned), and an object of ANOTHER size is refused
// before anything is sent.
func TestStreamUploadLostFinalACKIsRecoveredByANewRevision(t *testing.T) {
	const (
		recovers = iota
		unproven
		refused
	)
	cases := []struct {
		name    string
		after   func(t *testing.T, d *fakeDrive, key string, size int64, original []byte)
		outcome int
	}{
		{"completed session reports its head", func(*testing.T, *fakeDrive, string, int64, []byte) {}, recovers},
		{"completed session omits the revision", func(_ *testing.T, d *fakeDrive, _ string, _ int64, _ []byte) { d.setOmitRevision(true) }, unproven},
		{"session expired", func(_ *testing.T, d *fakeDrive, key string, _ int64, _ []byte) { d.dropSession(key) }, recovers},
		{"head rewritten with the same size", func(_ *testing.T, d *fakeDrive, key string, _ int64, original []byte) {
			d.swapHead(key, tampered(original))
		}, recovers},
		{"head rewritten with another size", func(_ *testing.T, d *fakeDrive, key string, size int64, original []byte) {
			d.swapHead(key, original[:size-1])
		}, refused},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, lostAckSpecs)
			seed := startSeeder(t, h.fx)
			s := h.source(t, seed.addr, nil)
			h.drive.armLostFinalACK()
			p := h.drive.provider(h.state, idleStream)
			st := h.recordingStager(s, 0)
			key := "publication-intent:lost-ack"
			_, err := publicationintent.StreamUpload(context.Background(), p, st, streamRequest(st.boundStager, key), nil, publicationintent.DefaultStreamRestarts)
			assertLostACK(t, err)
			obj := h.drive.object(key)
			if obj == nil || int64(len(obj.bytes())) != st.Size {
				t.Fatalf("receiver must hold the complete object after the lost ACK: %+v", obj)
			}
			if rev := journalRevision(t, h.state, "folder-id", key); rev != "" {
				t.Fatalf("journal recorded revision %q from a response that never arrived", rev)
			}
			tc.after(t, h.drive, key, st.Size, obj.bytes())
			prior := h.drive.object(key).head

			remote, err := publicationintent.StreamUpload(context.Background(), p, st, streamRequest(st.boundStager, key), nil, publicationintent.DefaultStreamRestarts)
			_, _, dataPuts, _, _, bodyBytes := h.drive.counters()
			updates, _ := h.drive.updateCounters()
			bodies := st.opened()
			if tc.outcome != recovers {
				inconclusive(t, err)
				if tc.outcome == unproven && !errors.Is(err, publicationdrive.ErrRevisionUnproven) {
					t.Fatalf("err=%v, want ErrRevisionUnproven", err)
				}
				if remote != (publicationintent.RemoteObject{}) || journalRevision(t, h.state, "folder-id", key) != "" || len(h.drive.pinned()) != 0 {
					t.Fatalf("remote=%+v journal=%q pinned=%v, want nothing adopted, journaled or pinned", remote, journalRevision(t, h.state, "folder-id", key), h.drive.pinned())
				}
				if tc.outcome == refused && (updates != 0 || dataPuts != 1 || bodyBytes != st.Size || bodies[1].Offset() != 0) {
					t.Fatalf("updates=%d dataPuts=%d bodyBytes=%d offsets=%v, want nothing re-sent", updates, dataPuts, bodyBytes, offsetsOf(bodies))
				}
				return
			}
			if err != nil {
				t.Fatalf("err=%v, want the recovered upload", err)
			}
			head := h.drive.object(key).head
			if remote.ObjectID != obj.id || remote.Version != head || head == prior {
				t.Fatalf("remote=%+v head=%s prior=%s, want the NEW revision, never the prior head", remote, head, prior)
			}
			if rev := journalRevision(t, h.state, "folder-id", key); rev != head {
				t.Fatalf("journal revision=%q want %q", rev, head)
			}
			if pinned := h.drive.pinned(); len(pinned) != 1 || pinned[0] != obj.id+"/"+head {
				t.Fatalf("pinned=%v, want only the new revision", pinned)
			}
			if len(bodies) != 2 || bodies[1].Offset() != st.Size || updates != 1 || dataPuts != 2 || bodyBytes != 2*st.Size {
				t.Fatalf("bodies=%d offsets=%v updates=%d dataPuts=%d bodyBytes=%d, want the body streamed again once, in full", len(bodies), offsetsOf(bodies), updates, dataPuts, bodyBytes)
			}
			if got := h.drive.object(key).revision(head); got == nil || !bytes.Equal(got.data, obj.revision(obj.order[0]).data) {
				t.Fatal("the new revision does not hold the file's bytes")
			}
		})
	}
}

// assertLostACK fails unless err is the sanitized transport failure of a data
// PUT whose response never arrived: no HTTP status, and nothing reconciled.
func assertLostACK(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, publicationdrive.ErrTransport) {
		t.Fatalf("err=%v, want the lost acknowledgement as publicationdrive.ErrTransport", err)
	}
	if _, isHTTP := publicationdrive.HTTPStatus(err); isHTTP || errors.Is(err, publicationintent.ErrCompletionReconciled) {
		t.Fatalf("err=%v: a lost acknowledgement must carry no HTTP status and no reconciliation", err)
	}
}

// assertTransient503 fails unless err is the sanitized 503 of the metadata
// read that follows the journal write (an apiError carrying only the status).
func assertTransient503(t *testing.T, err error) {
	t.Helper()
	status, isHTTP := publicationdrive.HTTPStatus(err)
	if !isHTTP || status != 503 {
		t.Fatalf("err=%v, want the sanitized HTTP 503 of the metadata read", err)
	}
	if errors.Is(err, publicationintent.ErrCompletionReconciled) || errors.Is(err, publicationdrive.ErrTransport) {
		t.Fatalf("err=%v: a 503 is neither a reconciliation nor a transport failure", err)
	}
}

// deliverACKThenFailMetadata makes the next completed upload's acknowledgement
// reach the uploader (so the revision is journaled) and the file metadata read
// that follows fail once with 503, like a crash between the journal write and
// the pin.
func deliverACKThenFailMetadata(d *fakeDrive) { d.setFaults(0, 1, 0) }

// TestStreamUploadResumesFromJournaledRevisionThroughTheProbeWithoutConsumingTheBody:
// the revision was journaled before the failure; on the retry the probe finds
// the completed session and the adapter reconciles exactly that revision.
func TestStreamUploadResumesFromJournaledRevisionThroughTheProbeWithoutConsumingTheBody(t *testing.T) {
	h := newHarness(t, lostAckSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	deliverACKThenFailMetadata(h.drive)
	p := h.drive.provider(h.state, idleStream)
	st := h.recordingStager(s, 0)
	key := "publication-intent:journaled"

	_, err := publicationintent.StreamUpload(context.Background(), p, st, streamRequest(st.boundStager, key), nil, publicationintent.DefaultStreamRestarts)
	assertTransient503(t, err)
	obj := h.drive.object(key)
	if rev := journalRevision(t, h.state, "folder-id", key); rev != obj.head || rev == "" {
		t.Fatalf("journal revision=%q want the created %q", rev, obj.head)
	}
	if pinned := h.drive.pinned(); len(pinned) != 0 {
		t.Fatalf("attempt 1 pinned=%v, want nothing pinned before the metadata read", pinned)
	}

	remote, err := publicationintent.StreamUpload(context.Background(), p, st, streamRequest(st.boundStager, key), nil, publicationintent.DefaultStreamRestarts)
	if !errors.Is(err, publicationintent.ErrCompletionReconciled) || errors.Is(err, publicationintent.ErrIncompleteStream) {
		t.Fatalf("attempt 2 err=%v, want ErrCompletionReconciled", err)
	}
	if remote.ObjectID != obj.id || remote.Version != obj.head {
		t.Fatalf("remote=%+v want %s at the journaled revision %s", remote, obj.id, obj.head)
	}
	if bodies := st.opened(); len(bodies) != 2 || bodies[1].Offset() != 0 {
		t.Fatalf("bodies=%d offsets=%v, want the second body untouched", len(bodies), offsetsOf(bodies))
	}
	bodies := st.opened()
	if verr := bodies[1].Verify(st.Size, st.digest); !errors.Is(verr, publicationintent.ErrIncompleteStream) {
		t.Fatalf("second body Verify=%v, want ErrIncompleteStream (only the explicit reconciled path accepts it)", verr)
	}
	if pinned := h.drive.pinned(); len(pinned) != 1 || pinned[0] != obj.id+"/"+obj.head {
		t.Fatalf("pinned=%v want exactly the journaled revision", pinned)
	}
	if _, probes, dataPuts, _, _, bodyBytes := h.drive.counters(); dataPuts != 1 || probes != 2 || bodyBytes != st.Size {
		t.Fatalf("probes=%d dataPuts=%d bodyBytes=%d, want 2 probes, 1 data PUT, one file (%d) sent", probes, dataPuts, bodyBytes, st.Size)
	}
	verifyRemote(t, p, remote, st.Size, st.digest)
}

// TestStreamUploadJournaledRevisionWithHeadSwappedBeforeRetryIsNeitherAdoptedNorPinned:
// the revision was journaled, then the file was rewritten by someone else
// before the retry. The probe reports the foreign head; the adapter must
// refuse before any effect: the foreign revision is not adopted and not
// pinned, the journaled revision is untouched, and nothing is re-sent.
func TestStreamUploadJournaledRevisionWithHeadSwappedBeforeRetryIsNeitherAdoptedNorPinned(t *testing.T) {
	h := newHarness(t, lostAckSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	deliverACKThenFailMetadata(h.drive)
	p := h.drive.provider(h.state, idleStream)
	st := h.recordingStager(s, 0)
	key := "publication-intent:swapped"
	if _, err := publicationintent.StreamUpload(context.Background(), p, st, streamRequest(st.boundStager, key), nil, publicationintent.DefaultStreamRestarts); err == nil {
		t.Fatal("attempt 1 must fail with the transient metadata failure")
	} else {
		assertTransient503(t, err)
	}
	obj := h.drive.object(key)
	original := obj.head
	foreign := h.drive.swapHead(key, tampered(obj.bytes()))

	remote, err := publicationintent.StreamUpload(context.Background(), p, st, streamRequest(st.boundStager, key), nil, publicationintent.DefaultStreamRestarts)
	inconclusive(t, err)
	if errors.Is(err, publicationdrive.ErrRevisionUnproven) {
		t.Fatalf("err=%v: the journaled revision is proven; the refusal is about the changed head", err)
	}
	if remote != (publicationintent.RemoteObject{}) {
		t.Fatalf("remote=%+v: the foreign head must not be adopted", remote)
	}
	if rev := journalRevision(t, h.state, "folder-id", key); rev != original {
		t.Fatalf("journal revision=%q want the original %q untouched", rev, original)
	}
	if pinned := h.drive.pinned(); len(pinned) != 0 {
		t.Fatalf("pinned=%v, want neither %s nor %s pinned", pinned, original, foreign)
	}
	if bodies := st.opened(); len(bodies) != 2 || bodies[1].Offset() != 0 {
		t.Fatalf("bodies=%d offsets=%v, want the second body unread", len(bodies), offsetsOf(bodies))
	}
	if _, _, dataPuts, _, _, bodyBytes := h.drive.counters(); dataPuts != 1 || bodyBytes != st.Size {
		t.Fatalf("dataPuts=%d bodyBytes=%d, want nothing re-sent", dataPuts, bodyBytes)
	}
}

// ---- executor end to end: PostgreSQL journal, fenced Drive state store ----

// unusedStager proves the snapshot path is not touched by a streaming intent.
type unusedStager struct{}

func (unusedStager) Open(context.Context, string, string, string, string) (io.ReadCloser, error) {
	return nil, errors.New("the snapshot Stager must not be used for a streaming intent")
}

// revocableAuthorizer allows everything until revoke; a test revokes it while
// the uploader is blocked on the probe (fakeDrive.onProbe barrier).
type revocableAuthorizer struct {
	mu     sync.Mutex
	denied bool
	calls  int
}

func (a *revocableAuthorizer) Authorize(_ context.Context, _ publicationintent.Authorization) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	if a.denied {
		return errors.New("principal revoked")
	}
	return nil
}
func (a *revocableAuthorizer) revoke() { a.mu.Lock(); a.denied = true; a.mu.Unlock() }
func (a *revocableAuthorizer) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

type lostAckE2E struct {
	db      *sql.DB
	store   *publicationintent.Store
	exec    *publicationintent.Executor
	st      *recordingStager
	authz   *revocableAuthorizer
	p       *publicationdrive.Provider
	dest    string
	key     string
	created publicationintent.Intent
}

const e2eDestination = "drive-lost-ack"

// lostAckGuard binds the executor's logical destination to the receiver's
// folder; the StreamUpload-level tests use "folder-id" directly.
type lostAckGuard struct{}

func (lostAckGuard) ResolveDriveDestination(_ context.Context, account, logical string) (publicationdrive.DriveDestination, error) {
	if account == "" || logical != e2eDestination {
		return publicationdrive.DriveDestination{}, publicationdrive.ErrUnsupported
	}
	return publicationdrive.DriveDestination{FolderID: "folder-id"}, nil
}

// newLostAckE2E wires the real Executor with the real Drive adapter over the
// fake receiver, the fenced SQLStateStore and an isolated PostgreSQL schema.
func newLostAckE2E(t *testing.T, index int) (*harness, *lostAckE2E) {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	store, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	driveState, err := publicationdrive.NewSQLStateStore(db, bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, lostAckSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	st := h.recordingStager(s, index)
	legacy := &unusedStager{}
	authz := &revocableAuthorizer{}
	e := &lostAckE2E{db: db, store: store, st: st, authz: authz, dest: e2eDestination, p: h.drive.provider(driveState, idleStream)}
	e.p.DestinationGuard = lostAckGuard{}
	e.key = "publication-intent:lost-ack-intent" // providerOperationKey(created)
	e.exec = &publicationintent.Executor{Store: store, Provider: e.p, Stager: legacy, Authorizer: authz, LeaseTTL: time.Minute, StreamStager: st, StreamRestarts: publicationintent.DefaultStreamRestarts, Node: nodeLeaseOf(t, db, st.NodeID)}
	created, err := store.Create(context.Background(), publicationintent.Intent{
		ID: "lost-ack-intent", IdempotencyKey: "lost-ack-request", OwnerID: 0,
		SourceNodeID: st.NodeID, SourcePath: st.SourcePath, AssetID: st.AssetID, AssetVersion: st.AssetVersion,
		DestinationID: e2eDestination, TargetAccountID: driveAcct,
		ContentSize: st.Size, DigestAlgorithm: "sha256", ContentDigest: st.digest,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.created = created
	return h, e
}

func (e *lostAckE2E) current(t *testing.T) publicationintent.Intent {
	t.Helper()
	in, err := e.store.Get(context.Background(), e.created.ID)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func (e *lostAckE2E) journalRevision(t *testing.T) string {
	t.Helper()
	return journalRevision(t, e.p.State, e2eDestination, e.key)
}

// execute runs one executor attempt with the given worker id.
func (e *lostAckE2E) execute(worker string) (publicationintent.Intent, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	return e.exec.Execute(ctx, 0, e.created.ID, worker)
}

// assertResumable: nothing terminal, nothing claimed.
func assertResumable(t *testing.T, in publicationintent.Intent, want publicationintent.State) {
	t.Helper()
	if in.State != want {
		t.Fatalf("state=%s (failure=%q) want %s", in.State, in.Failure, want)
	}
	if in.Failure != "" || in.Verification != nil {
		t.Fatalf("failure=%q verification=%+v: an unproven result was recorded as failed or verified", in.Failure, in.Verification)
	}
	if in.Lease != nil {
		t.Fatalf("lease=%+v still held after the attempt", in.Lease)
	}
}

// TestExecutorResumesJournaledRevisionThroughProbeAndProvesByReadback: the
// first attempt journals the revision and fails on the metadata read; the
// second (lookup 404 transient, then the completed session's probe)
// reconciles exactly that revision, without reading the body, and the intent
// is verified only through the exact-version readback.
func TestExecutorResumesJournaledRevisionThroughProbeAndProvesByReadback(t *testing.T) {
	h, e := newLostAckE2E(t, 0)
	deliverACKThenFailMetadata(h.drive)
	if _, err := e.execute("worker-1"); err == nil {
		t.Fatal("first Execute must fail with the transient metadata fault")
	} else {
		assertTransient503(t, err)
	}
	assertResumable(t, e.current(t), publicationintent.Publishing)
	obj := h.drive.object(e.key)
	if rev := e.journalRevision(t); rev != obj.head || rev == "" {
		t.Fatalf("journal revision=%q want the created %q", rev, obj.head)
	}
	h.drive.setFaults(1, 0, 0) // the lookup's metadata read fails once: the resume goes through Upload's probe

	verified, err := e.execute("worker-2")
	if err != nil {
		t.Fatalf("second Execute: %v", err)
	}
	if verified.State != publicationintent.RemoteVerified || verified.Verification == nil || verified.Verification.Digest != e.st.digest || verified.Remote == nil || verified.Remote.Version != obj.head {
		t.Fatalf("state=%s verification=%+v remote=%+v want remote_verified at %s with the manifest digest", verified.State, verified.Verification, verified.Remote, obj.head)
	}
	bodies := e.st.opened()
	if len(bodies) != 2 || bodies[0].Offset() != e.st.Size || bodies[1].Offset() != 0 {
		t.Fatalf("bodies=%d offsets=%v, want the first consumed and the reconciliation body untouched", len(bodies), offsetsOf(bodies))
	}
	// Attempt 1 probed its live session (308) and sent the file; attempt 2
	// probed the completed session (200) and read nothing.
	if _, probes, dataPuts, _, _, bodyBytes := h.drive.counters(); dataPuts != 1 || probes != 2 || bodyBytes != e.st.Size {
		t.Fatalf("probes=%d dataPuts=%d bodyBytes=%d, want 2 probes, 1 data PUT and the file sent once (%d)", probes, dataPuts, bodyBytes, e.st.Size)
	}
	if pinned := h.drive.pinned(); len(pinned) != 1 || pinned[0] != obj.id+"/"+obj.head {
		t.Fatalf("pinned=%v want exactly the journaled revision", pinned)
	}
	if rev := e.journalRevision(t); rev != obj.head {
		t.Fatalf("journal revision=%q want %q", rev, obj.head)
	}
	var journalRev string
	if err := e.db.QueryRow(`SELECT revision_id FROM publication_drive_uploads WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3`, driveAcct, e2eDestination, e.key).Scan(&journalRev); err != nil {
		t.Fatal(err)
	}
	if journalRev != obj.head {
		t.Fatalf("SQL journal revision=%q want %q", journalRev, obj.head)
	}
	got, err := publicationverify.Verify(context.Background(), e.p, publicationverify.Expectation{AccountID: driveAcct, ObjectID: obj.id, Version: obj.head, Size: e.st.Size, SHA256: e.st.digest})
	if err != nil || got.SHA256 != e.st.digest {
		t.Fatalf("independent readback: %+v %v", got, err)
	}
}

// TestExecutorLostFinalACKRecoversWithANewRevisionAndNeverAdoptsTheHead:
// without a journaled revision, and with the file rewritten before the retry,
// the executor streams the body again into an update session and closes
// remote_verified on the revision that update created — the rewritten head is
// neither journaled, adopted nor pinned, and the readback attests the
// manifest's bytes.
func TestExecutorLostFinalACKRecoversWithANewRevisionAndNeverAdoptsTheHead(t *testing.T) {
	h, e := newLostAckE2E(t, 1)
	h.drive.armLostFinalACK()
	if _, err := e.execute("worker-1"); err == nil {
		t.Fatal("first Execute must fail with the lost acknowledgement")
	} else {
		assertLostACK(t, err)
	}
	assertResumable(t, e.current(t), publicationintent.Publishing)
	obj := h.drive.object(e.key)
	foreign := h.drive.swapHead(e.key, tampered(obj.bytes())) // someone rewrites the file before the retry

	in, err := e.execute("worker-2")
	if err != nil {
		t.Fatalf("second Execute: %v", err)
	}
	head := h.drive.object(e.key).head
	if in.State != publicationintent.RemoteVerified || in.Remote == nil || in.Remote.Version != head || head == foreign {
		t.Fatalf("state=%s remote=%+v head=%s foreign=%s, want remote_verified at the new revision", in.State, in.Remote, head, foreign)
	}
	if in.Verification == nil || in.Verification.Digest != e.st.digest {
		t.Fatalf("verification=%+v, want the manifest digest read back", in.Verification)
	}
	if rev := e.journalRevision(t); rev != head {
		t.Fatalf("journal revision=%q want %q", rev, head)
	}
	if pinned := h.drive.pinned(); len(pinned) != 1 || pinned[0] != obj.id+"/"+head {
		t.Fatalf("pinned=%v, want only the new revision (never %s)", pinned, foreign)
	}
	bodies := e.st.opened()
	if updates, _ := h.drive.updateCounters(); len(bodies) != 2 || bodies[1].Offset() != e.st.Size || updates != 1 {
		t.Fatalf("bodies=%d offsets=%v updates=%d, want the second body streamed in full into one update", len(bodies), offsetsOf(bodies), updates)
	}
}

// TestExecutorJournaledRevisionWithHeadSwappedIsNeitherAdoptedNorPinned: the
// revision is journaled, the file is rewritten before the retry. Every later
// attempt refuses before any effect; the intent stays resumable.
func TestExecutorJournaledRevisionWithHeadSwappedIsNeitherAdoptedNorPinned(t *testing.T) {
	h, e := newLostAckE2E(t, 0)
	deliverACKThenFailMetadata(h.drive)
	if _, err := e.execute("worker-1"); err == nil {
		t.Fatal("first Execute must fail with the transient metadata fault")
	} else {
		assertTransient503(t, err)
	}
	obj := h.drive.object(e.key)
	original := obj.head
	h.drive.swapHead(e.key, tampered(obj.bytes()))
	for _, worker := range []string{"worker-2", "worker-3"} {
		_, err := e.execute(worker)
		inconclusive(t, err)
		if errors.Is(err, publicationdrive.ErrRevisionUnproven) {
			t.Fatalf("%s err=%v: the revision is journaled; the refusal is about the changed head", worker, err)
		}
		in := e.current(t)
		assertResumable(t, in, publicationintent.Publishing)
		if in.Remote != nil {
			t.Fatalf("%s remote=%+v: the foreign head must not be recorded", worker, in.Remote)
		}
		if rev := e.journalRevision(t); rev != original {
			t.Fatalf("%s journal revision=%q want the original %q", worker, rev, original)
		}
		if pinned := h.drive.pinned(); len(pinned) != 0 {
			t.Fatalf("%s pinned=%v, want neither revision pinned", worker, pinned)
		}
	}
	if _, _, dataPuts, _, _, bodyBytes := h.drive.counters(); dataPuts != 1 || bodyBytes != e.st.Size {
		t.Fatalf("dataPuts=%d bodyBytes=%d, want the file sent exactly once", dataPuts, bodyBytes)
	}
}

// TestExecutorRevokedAuthorizationDuringProbePreventsPinAndRemoteCreated: the
// uploader is blocked on the status probe when the principal is revoked. The
// probe reads no body, so the per-read check cannot see it; the effect check
// must refuse the keepForever pin and the executor must not commit
// RemoteCreated. The intent stays publishing and nothing is pinned.
func TestExecutorRevokedAuthorizationDuringProbePreventsPinAndRemoteCreated(t *testing.T) {
	h, e := newLostAckE2E(t, 0)
	deliverACKThenFailMetadata(h.drive)
	if _, err := e.execute("worker-1"); err == nil {
		t.Fatal("first Execute must fail with the transient metadata fault")
	} else {
		assertTransient503(t, err)
	}
	obj := h.drive.object(e.key)
	h.drive.setFaults(1, 0, 0) // lookup 404 → Upload → probe
	probeHit, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.drive.setOnProbe(func() {
		once.Do(func() {
			close(probeHit)
			<-resume
		})
	})
	type outcome struct {
		in  publicationintent.Intent
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		in, err := e.execute("worker-2")
		done <- outcome{in, err}
	}()
	select {
	case <-probeHit:
	case <-time.After(30 * time.Second):
		t.Fatal("the resume never reached the status probe")
	}
	e.authz.revoke()
	before := e.authz.callCount()
	close(resume)
	var out outcome
	select {
	case out = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Execute did not return after the probe was answered")
	}
	if out.err == nil || !errors.Is(out.err, publicationintent.ErrUnauthorized) {
		t.Fatalf("Execute err=%v, want ErrUnauthorized after revocation", out.err)
	}
	if e.authz.callCount() <= before {
		t.Fatal("authorization was never re-checked after the probe was answered")
	}
	in := e.current(t)
	assertResumable(t, in, publicationintent.Publishing)
	if in.Remote != nil {
		t.Fatalf("remote=%+v committed after revocation", in.Remote)
	}
	if pinned := h.drive.pinned(); len(pinned) != 0 {
		t.Fatalf("pinned=%v: keepForever must not be set after revocation", pinned)
	}
	if rev := e.journalRevision(t); rev != obj.head {
		t.Fatalf("journal revision=%q want the original %q untouched", rev, obj.head)
	}
	if bodies := e.st.opened(); len(bodies) != 2 || bodies[1].Offset() != 0 {
		t.Fatalf("bodies=%d offsets=%v, want the second body unread", len(bodies), offsetsOf(bodies))
	}
}

// tampered returns different bytes of the same length.
func tampered(b []byte) []byte {
	out := append([]byte(nil), b...)
	for i := range out {
		out[i] ^= 0xff
	}
	return out
}
