package publicationintent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// secretSourceDetail stands for what a source error may carry (a staging
// path): the stored failure must never echo it.
const secretSourceDetail = "/secret/staging/part-b.bin"

// A proven source mismatch surfaced through the sanitized source projection
// ("streaming body failed") is stored under the fixed, informative reason —
// never the projection's uninformative text nor the source's detail.
func TestExecutePiecesModeSourceMismatchStoresFixedReason(t *testing.T) {
	content := []byte("disposable pieces-mode mismatch reported by the stager")
	store, executor, _, stager, _, created := piecesFixture(t, content, "executor-pieces-mismatch-reason")
	stager.err = fmt.Errorf("%w: %s", ErrSourceMismatch, secretSourceDetail)

	if _, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-1"); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("err=%v, want ErrSourceMismatch", err)
	}
	in, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != Failed || in.Failure != sourceMismatchReason {
		t.Fatalf("state=%s failure=%q, want failed with %q", in.State, in.Failure, sourceMismatchReason)
	}
}

// An incomplete pass behind a provider success is stored under its fixed
// reason: the remote object's identity is journaled on the row, never
// repeated in the failure text.
func TestExecutePiecesModeIncompleteStreamStoresFixedReason(t *testing.T) {
	content := []byte("disposable pieces-mode provider that stops reading early")
	store, executor, provider, _, _, created := piecesFixture(t, content, "executor-pieces-incomplete-reason")
	provider.UploadProvider = &partialProvider{fixturePublisher: newFixturePublisher(), n: 4}

	if _, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-1"); !errors.Is(err, ErrIncompleteStream) {
		t.Fatalf("err=%v, want ErrIncompleteStream", err)
	}
	in, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != Failed || in.Remote == nil || in.Failure != incompleteStreamReason {
		t.Fatalf("state=%s remote=%+v failure=%q, want failed with the remote journaled and %q", in.State, in.Remote, in.Failure, incompleteStreamReason)
	}
	if strings.Contains(in.Failure, in.Remote.ObjectID) {
		t.Fatalf("failure %q echoes the provider's object id", in.Failure)
	}
}

// remoteCreatedPiecesFixture leaves a pieces intent at remote_created with no
// journaled observed digest (a worker died between the identity commit and
// the journal commit), so the next Execute runs the re-observation pass.
func remoteCreatedPiecesFixture(t *testing.T, content []byte, id string, stager *provenFixtureStager) (*Store, *Executor, *piecesDriveFake, Intent) {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	origin := fixtureOrigin(int64(len(content)))
	in := torrentFixture(id)
	in.ContentSize = int64(len(content))
	in.Origin = &origin
	created, err := store.Create(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(context.Background(), created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-crashed", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(context.Background(), leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	seedPiecesDriveRow(t, db, in, journalObjectFor(in), journalRevision)
	withRemote, err := store.RecordRemoteCreated(context.Background(), leaseFor(t, started), remoteFor(in))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Release(context.Background(), leaseFor(t, withRemote)); err != nil {
		t.Fatal(err)
	}
	provider := &piecesDriveFake{UploadProvider: newFixturePublisher(), db: db}
	executor := &Executor{Store: store, Node: nodeLeaseForIntent(t, store.db, created.ID), Provider: provider, Stager: &fixtureStager{path: "/disposable/never-opened.bin"},
		ObservedStager: stager, ObservedDigests: journal, Authorizer: &piecesAuthorizer{}, LeaseTTL: time.Minute}
	return store, executor, provider, created
}

// A proven source mismatch in the RE-OBSERVATION pass is terminal exactly
// like on the upload path: the intent fails with the fixed reason, the remote
// identity stays journaled for reconciliation, nothing is journaled as
// evidence, and a later Execute does no I/O at all.
func TestExecutePiecesModeReobservationSourceMismatchIsTerminal(t *testing.T) {
	content := []byte("disposable pieces-mode re-observation over another origin")
	other := fixtureOrigin(int64(len(content)))
	other.FileIndex++
	stager := &provenFixtureStager{open: func(int) *provenFixtureBody { return &provenFixtureBody{data: content, origin: other} }}
	store, executor, provider, created := remoteCreatedPiecesFixture(t, content, "executor-pieces-reobserve-mismatch", stager)

	if _, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-1"); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("err=%v, want ErrSourceMismatch", err)
	}
	in, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != Failed || in.Failure != sourceMismatchReason || in.Remote == nil || in.Remote.ObjectID != journalObjectFor(created) {
		t.Fatalf("state=%s failure=%q remote=%+v, want failed with %q and the remote kept", in.State, in.Failure, in.Remote, sourceMismatchReason)
	}
	if rows := piecesJournalsFor(t, executor.ObservedDigests, created.ID); len(rows) != 0 {
		t.Fatalf("journal rows=%d, want none", len(rows))
	}
	opens := len(stager.bodies)
	if again, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-2"); err == nil || again.State != Failed {
		t.Fatalf("second Execute state=%s err=%v, want the failed intent refused", again.State, err)
	}
	if uploads, _, reads := provider.counts(); uploads != 0 || reads != 0 || len(stager.bodies) != opens {
		t.Fatalf("uploads=%d reads=%d opens %d→%d, want no I/O after the terminal failure", uploads, reads, opens, len(stager.bodies))
	}
}

// A mismatch that arrives together with a cancellation is the cancellation:
// the re-observation pass stays resumable (remote_created, no failure).
func TestExecutePiecesModeReobservationCanceledMismatchStaysResumable(t *testing.T) {
	content := []byte("disposable pieces-mode re-observation canceled")
	stager := &provenFixtureStager{err: errors.Join(ErrSourceMismatch, context.Canceled)}
	store, executor, _, created := remoteCreatedPiecesFixture(t, content, "executor-pieces-reobserve-canceled", stager)

	if _, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v, want the cancellation", err)
	}
	in, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != RemoteCreated || in.Failure != "" || in.Remote == nil {
		t.Fatalf("state=%s failure=%q remote=%+v, want the resumable remote_created intent", in.State, in.Failure, in.Remote)
	}
}

func TestProtectedLocalSourceIsTerminalBeforeUploadAndOnReobservation(t *testing.T) {
	for _, remote := range []bool{false, true} {
		t.Run(fmt.Sprintf("remote=%t", remote), func(t *testing.T) {
			ctx := t.Context()
			content := []byte("no loopback")
			var store *Store
			var executor *Executor
			var provider *piecesDriveFake
			var in Intent
			stager := &provenFixtureStager{}
			if remote {
				store, executor, provider, in = remoteCreatedPiecesFixture(t, content, "protected-remote", stager)
			} else {
				store, executor, provider, stager, _, in = piecesFixture(t, content, "protected-local")
			}
			stager.err = fmt.Errorf("%w: %s", ErrProtectedSource, secretSourceDetail)
			if _, err := executor.Execute(ctx, in.OwnerID, in.ID, "worker"); !errors.Is(err, ErrProtectedSource) {
				t.Fatalf("err=%v, want protected source", err)
			}
			got, err := store.Get(ctx, in.ID)
			if err != nil || got.State != Failed || got.Failure != ProtectedSourceReason || (got.Remote != nil) != remote {
				t.Fatalf("state=%s failure=%q hasRemote=%t err=%v", got.State, got.Failure, got.Remote != nil, err)
			}
			if uploads, _, reads := provider.counts(); uploads != 0 || reads != 0 || len(stager.bodies) != 0 {
				t.Fatalf("uploads=%d reads=%d bodies=%d, want zero", uploads, reads, len(stager.bodies))
			}
		})
	}
}
