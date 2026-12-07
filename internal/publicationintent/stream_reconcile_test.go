package publicationintent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// Regressions for the lost final acknowledgement at the executor/StreamUpload
// contract level, with a provider fixture that reports the reconciliation
// explicitly (ErrCompletionReconciled) instead of a Drive session.

// fixtureStreamBody is a StreamingBody over fixed bytes that counts Verify
// calls, so a test can prove the body's pass was NOT judged on reconciliation.
type fixtureStreamBody struct {
	data        []byte
	off         int64
	closed      bool
	verifyCalls int
}

func (b *fixtureStreamBody) Read(p []byte) (int, error) {
	if b.off >= int64(len(b.data)) {
		return 0, io.EOF
	}
	n := copy(p, b.data[b.off:])
	b.off += int64(n)
	return n, nil
}
func (b *fixtureStreamBody) Close() error { b.closed = true; return nil }
func (b *fixtureStreamBody) Verify(size int64, digest string) error {
	b.verifyCalls++
	if b.off != size {
		return ErrIncompleteStream
	}
	sum := sha256.Sum256(b.data)
	if hex.EncodeToString(sum[:]) != strings.ToLower(digest) {
		return ErrSourceMismatch
	}
	return nil
}

type fixtureStreamStager struct {
	content []byte
	opens   int
	last    *fixtureStreamBody
}

func (s *fixtureStreamStager) OpenBody(context.Context, string, string, string, string) (StreamingBody, error) {
	s.opens++
	s.last = &fixtureStreamBody{data: s.content}
	return s.last, nil
}

// failingCloseBody is a StreamingBody whose Close fails with closeErr: the
// stream must carry that failure next to the provider's result.
type failingCloseBody struct {
	fixtureStreamBody
	closeErr error
}

func (b *failingCloseBody) Close() error { b.closed = true; return b.closeErr }

type failingCloseStager struct {
	content  []byte
	closeErr error
	opens    int
	last     *failingCloseBody
}

func (s *failingCloseStager) OpenBody(context.Context, string, string, string, string) (StreamingBody, error) {
	s.opens++
	s.last = &failingCloseBody{fixtureStreamBody: fixtureStreamBody{data: s.content}, closeErr: s.closeErr}
	return s.last, nil
}

// isError is a wrapper that classifies itself as `as` through Is while
// unwrapping to `inner`: errors.Is sees the classification, a plain Unwrap
// walk does not.
type isError struct{ inner, as error }

func (e *isError) Error() string   { return "adapter: " + e.inner.Error() }
func (e *isError) Unwrap() error   { return e.inner }
func (e *isError) Is(t error) bool { return t == e.as }

// refusingStager proves the snapshot path is never taken for a streaming intent.
type refusingStager struct{}

func (refusingStager) Open(context.Context, string, string, string, string) (io.ReadCloser, error) {
	return nil, errors.New("snapshot Stager must not be used")
}

// armReconciled makes the provider's next Upload answer like a Drive adapter
// that found its session complete: it stores `data` under `version` and
// returns the remote object WITHOUT reading the body. silent=true drops the
// ErrCompletionReconciled marker, modelling an adapter that reports plain
// success for a body it did not consume.
func (p *fixturePublisher) armReconciled(data []byte, version string, silent bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reconcileNext, p.reconcileSilent = true, silent
	p.reconcileData, p.reconcileVersion = append([]byte(nil), data...), version
}

// armReconciledWith is armReconciled with a caller-supplied reconciliation error
// (errors.Join compositions), consumed by the next Upload like armReconciled.
func (p *fixturePublisher) armReconciledWith(data []byte, version string, err error) {
	p.armReconciled(data, version, false)
	p.mu.Lock()
	p.reconcileErr = err
	p.mu.Unlock()
}

func streamExecutorFixture(t *testing.T, content []byte) (*Store, *Executor, *fixturePublisher, *fixtureStreamStager, *fixtureAuthorizer, Intent) {
	t.Helper()
	store, executor, provider, _, authz, created := executorFixture(t, content)
	stager := &fixtureStreamStager{content: content}
	executor.Stager = refusingStager{}
	executor.StreamStager = stager
	return store, executor, provider, stager, authz, created
}

func TestStreamUploadRelaysReconciledCompletionWithoutJudgingTheBody(t *testing.T) {
	content := []byte("streamed content whose final acknowledgement is lost")
	provider := newFixturePublisher()
	stager := &fixtureStreamStager{content: content}
	req := StreamRequest{NodeID: "node", SourcePath: "/staging/x", AssetID: "asset", AssetVersion: "v1",
		AccountID: "acct", DestinationID: "dest", Key: "publication-intent:r", Size: int64(len(content)), Digest: sha256Hex(content)}

	provider.armReconciled(content, "generation-9", false)
	remote, err := StreamUpload(context.Background(), provider, stager, req, nil, DefaultStreamRestarts)
	if !errors.Is(err, ErrCompletionReconciled) {
		t.Fatalf("err=%v, want ErrCompletionReconciled", err)
	}
	if errors.Is(err, ErrIncompleteStream) || errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("reconciled completion reported as a pass disagreement: %v", err)
	}
	if remote.AccountID != "acct" || remote.ObjectID == "" || remote.Version != "generation-9" {
		t.Fatalf("remote=%+v", remote)
	}
	body := stager.last
	if body.off != 0 || !body.closed || body.verifyCalls != 0 {
		t.Fatalf("body off=%d closed=%v verifyCalls=%d, want unread, closed and never judged", body.off, body.closed, body.verifyCalls)
	}
	if stager.opens != 1 {
		t.Fatalf("opens=%d, want one body (no restart)", stager.opens)
	}

	// Not relaxed: a provider that reports plain success without consuming the
	// body is still an incomplete stream, never a reconciled completion.
	provider.armReconciled(content, "generation-10", true)
	_, err = StreamUpload(context.Background(), provider, stager, req, nil, DefaultStreamRestarts)
	if !errors.Is(err, ErrIncompleteStream) || errors.Is(err, ErrCompletionReconciled) {
		t.Fatalf("silent unread success err=%v, want ErrIncompleteStream", err)
	}
}

func TestExecutorStreamReconciledCompletionIsPublishedOnlyAfterExactReadback(t *testing.T) {
	content := []byte("reconciled bytes, read back in full before publication")
	_, executor, provider, stager, _, created := streamExecutorFixture(t, content)
	provider.armReconciled(content, "generation-9", false)

	in, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if in.State != RemoteVerified || in.Verification == nil || in.Verification.Digest != sha256Hex(content) || in.Remote == nil || in.Remote.Version != "generation-9" {
		t.Fatalf("in=%+v verification=%+v", in, in.Verification)
	}
	if stager.opens != 1 || stager.last.verifyCalls != 0 {
		t.Fatalf("opens=%d verifyCalls=%d, want one unread body that was never judged as a pass", stager.opens, stager.last.verifyCalls)
	}
	uploads, _, reads := provider.counts()
	if uploads != 0 || reads == 0 {
		t.Fatalf("uploads=%d reads=%d, want no upload of the body and an exact-version read", uploads, reads)
	}
}

func TestExecutorStreamReconciledCompletionWithoutPinnedVersionIsInconclusive(t *testing.T) {
	content := []byte("reconciled bytes without revision evidence")
	_, executor, provider, stager, _, created := streamExecutorFixture(t, content)
	// No version: accepting it would mean resolving the current head, which
	// is exactly what a lost acknowledgement must never do.
	provider.armReconciled(content, "", false)

	in, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
	if err == nil || !errors.Is(err, ErrCompletionReconciled) {
		t.Fatalf("Execute err=%v, want the inconclusive reconciled result", err)
	}
	if in.State != Publishing || in.Failure != "" || in.Remote != nil || in.Verification != nil {
		t.Fatalf("state=%s failure=%q remote=%+v verification=%+v, want publishing with nothing recorded", in.State, in.Failure, in.Remote, in.Verification)
	}
	if _, _, reads := provider.counts(); reads != 0 {
		t.Fatalf("reads=%d, want no head lookup for an unproven version", reads)
	}
	if stager.last.verifyCalls != 0 {
		t.Fatalf("verifyCalls=%d, want the unread body not judged as a pass", stager.last.verifyCalls)
	}
}

func TestExecutorStreamReconciledCompletionWithForeignBytesIsNeverPublished(t *testing.T) {
	content := []byte("the manifest bytes, sent before the acknowledgement was lost")
	_, executor, provider, _, _, created := streamExecutorFixture(t, content)
	foreign := bytes.Repeat([]byte{0x5a}, len(content))
	provider.armReconciled(foreign, "generation-foreign", false)

	in, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
	if err == nil || !errors.Is(err, publicationverify.ErrDigestMismatch) {
		t.Fatalf("Execute err=%v, want the exact readback digest mismatch", err)
	}
	// Terminal, never verified, with the remote journaled for reconciliation:
	// the pinned revision is immutable, so a retry could only disagree again.
	if in.State != Failed || in.Failure != readbackMismatchReason || in.Verification != nil || in.Remote == nil || in.Remote.Version != "generation-foreign" {
		t.Fatalf("state=%s failure=%q remote=%+v verification=%+v", in.State, in.Failure, in.Remote, in.Verification)
	}
	_, _, reads := provider.counts()
	// The next attempt is refused before any provider I/O.
	again, err := executor.Execute(context.Background(), 0, created.ID, "worker-2")
	if err == nil || again.State != Failed || again.Verification != nil {
		t.Fatalf("second Execute: state=%s verification=%+v err=%v", again.State, again.Verification, err)
	}
	if uploads, _, r := provider.counts(); uploads != 0 || r != reads {
		t.Fatalf("uploads=%d reads %d→%d, want the body never uploaded nor read again", uploads, reads, r)
	}
}

// TestEffectAuthorizationIsCarriedOnTheContext: providers consult it before
// each remote mutation; an absent authorizer means the caller checks itself.
func TestEffectAuthorizationIsCarriedOnTheContext(t *testing.T) {
	if err := AuthorizeEffect(context.Background()); err != nil {
		t.Fatalf("no authorizer: %v", err)
	}
	calls := 0
	denied := errors.New("revoked")
	ctx := WithEffectAuthorization(context.Background(), func(context.Context) error { calls++; return denied })
	if err := AuthorizeEffect(ctx); !errors.Is(err, denied) || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

// TestExecutorStreamReconciledCompletionRevokedBeforeCommitRecordsNothing: the
// provider has answered the reconciliation when the principal is revoked. The
// executor must re-check before committing RemoteCreated: the intent stays
// publishing with no remote identity, and no head lookup happens.
func TestExecutorStreamReconciledCompletionRevokedBeforeCommitRecordsNothing(t *testing.T) {
	content := []byte("reconciled bytes, revoked before the commit")
	store, executor, provider, stager, authz, created := streamExecutorFixture(t, content)
	provider.afterReconcile = func() { authz.setDenied(true) }
	provider.armReconciled(content, "generation-9", false)

	// An authorization denial returns Intent{} to the caller by design; the
	// journal is read separately.
	returned, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
	if err == nil || !errors.Is(err, ErrUnauthorized) || returned != (Intent{}) {
		t.Fatalf("Execute err=%v result=%+v, want ErrUnauthorized and no intent returned", err, returned)
	}
	in, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != Publishing || in.Remote != nil || in.Failure != "" {
		t.Fatalf("state=%s remote=%+v failure=%q, want publishing with nothing recorded", in.State, in.Remote, in.Failure)
	}
	if stager.last.verifyCalls != 0 {
		t.Fatalf("verifyCalls=%d, want the unread body never judged as a pass", stager.last.verifyCalls)
	}
	// With authorization restored the same intent completes through the
	// explicit reconciliation and the exact readback.
	authz.setDenied(false)
	if _, _, reads := provider.counts(); reads != 0 {
		t.Fatalf("reads=%d, want no head lookup for an unproven version", reads)
	}
	done, err := executor.Execute(context.Background(), 0, created.ID, "worker-2")
	if err != nil || done.State != RemoteVerified || done.Remote == nil || done.Remote.Version != "generation-9" {
		t.Fatalf("second Execute: state=%s remote=%+v err=%v", done.State, done.Remote, err)
	}
}

// TestExecutorCompositeReconciliationNeverOutranksAnyOtherCause: the adapter
// answers the explicit reconciliation TOGETHER with another cause — an
// authorization refusal, a cancellation, a deadline or a transport failure
// (errors.Join) — identity and version included. The common RemoteCreated path
// must not zero such an error on the strength of the marker: the other cause
// is preserved as publishStream already does for refusal/cancel, nothing
// remote is journaled, no head lookup happens and an authorization refusal
// returns Intent{} even though the executor's own re-check would pass. Both
// sources are covered (snapshot and StreamStager).
func TestExecutorCompositeReconciliationNeverOutranksAnyOtherCause(t *testing.T) {
	content := []byte("reconciled bytes reported together with a refusal or a cancel")
	for _, source := range []struct {
		name   string
		stream bool
	}{
		{"snapshot", false},
		{"stream", true},
	} {
		for _, refusal := range []struct {
			name  string
			err   error
			empty bool // an authorization refusal returns Intent{} to the caller
		}{
			{"unauthorized", ErrUnauthorized, true},
			{"canceled", context.Canceled, false},
			{"deadline", context.DeadlineExceeded, false},
			// No precedence rule names this cause: it is simply preserved.
			{"transport", errors.New("provider transport failed while reporting the reconciliation"), false},
			// Classified by the wrapper's own Is, not by its Unwrap chain.
			{"custom Is unauthorized", &isError{ErrCompletionReconciled, ErrUnauthorized}, true},
			{"custom Is canceled", &isError{ErrCompletionReconciled, context.Canceled}, false},
		} {
			t.Run(source.name+"/"+refusal.name, func(t *testing.T) {
				store, executor, provider, snapshotStager, authz, created := executorFixture(t, content)
				var stream *fixtureStreamStager
				if source.stream {
					stream = &fixtureStreamStager{content: content}
					executor.Stager = refusingStager{}
					executor.StreamStager = stream
				}
				joined := errors.Join(ErrCompletionReconciled, refusal.err)
				provider.armReconciledWith(content, "generation-joined", joined)

				returned, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
				if !errors.Is(err, refusal.err) || !errors.Is(err, ErrCompletionReconciled) {
					t.Fatalf("Execute err=%v result.state=%s remote=%+v, want the composite %T kept as is and nothing remote", err, returned.State, returned.Remote, refusal.err)
				}
				if refusal.empty && returned != (Intent{}) {
					t.Fatalf("authorization refusal returned intent %+v, want Intent{}", returned)
				}
				if !refusal.empty && (returned.State != Publishing || returned.Remote != nil) {
					t.Fatalf("returned state=%s remote=%+v, want publishing with nothing recorded", returned.State, returned.Remote)
				}
				in, err := store.Get(context.Background(), created.ID)
				if err != nil {
					t.Fatal(err)
				}
				if in.State != Publishing || in.Remote != nil || in.Failure != "" || in.Verification != nil {
					t.Fatalf("journal state=%s remote=%+v failure=%q verification=%+v, want publishing with nothing recorded", in.State, in.Remote, in.Failure, in.Verification)
				}
				if uploads, keyLookups, reads := provider.counts(); uploads != 0 || keyLookups != 1 || reads != 0 {
					t.Fatalf("uploads=%d keyLookups=%d reads=%d, want one lookup, no upload and no head lookup", uploads, keyLookups, reads)
				}
				if source.stream {
					if stream.opens != 1 || stream.last.off != 0 || stream.last.verifyCalls != 0 {
						t.Fatalf("stream opens=%d off=%d verifyCalls=%d, want one unread body never judged", stream.opens, stream.last.off, stream.last.verifyCalls)
					}
				} else if snapshotStager.count() != 1 {
					t.Fatalf("snapshot stager opened %d times", snapshotStager.count())
				}

				// The refusal never came from the executor's authorizer (it is still
				// allowed): the intent is resumable, and the provider's own journal
				// already holds the reconciled object, so the next attempt's lookup
				// finds it and completes through the exact readback.
				authz.setDenied(false)
				done, err := executor.Execute(context.Background(), 0, created.ID, "worker-2")
				if err != nil || done.State != RemoteVerified || done.Remote == nil || done.Remote.Version != "generation-joined" {
					t.Fatalf("second Execute: state=%s remote=%+v err=%v", done.State, done.Remote, err)
				}
			})
		}
	}
}

// TestReconciliationOnlyAcceptsTheMarkerAlone pins the predicate the common
// RemoteCreated path relies on: the marker alone, with any depth of linear,
// contextual wrapping (including the close-source annotation StreamUpload
// adds with %v) and a single-child errors.Join, is accepted; any tree that
// carries another cause next to the marker — errors.Join, fmt.Errorf with two
// %w, or a wrap around such a combination — is not.
func TestReconciliationOnlyAcceptsTheMarkerAlone(t *testing.T) {
	transport := errors.New("provider transport failed")
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"unrelated error", transport, false},
		{"bare marker", ErrCompletionReconciled, true},
		{"contextual wrap", fmt.Errorf("Drive file %q already exists: %w", "file", ErrCompletionReconciled), true},
		{"nested contextual wrap", fmt.Errorf("upload: %w", fmt.Errorf("inner: %w", ErrCompletionReconciled)), true},
		{"context text only (%v)", fmt.Errorf("%w (close source: %v)", ErrCompletionReconciled, errors.New("close failed")), true},
		{"StreamUpload shape: join marker + close failure", errors.Join(ErrCompletionReconciled, errors.New("close source failed")), false},
		{"join marker + close ErrUnauthorized", errors.Join(ErrCompletionReconciled, fmt.Errorf("%w: close", ErrUnauthorized)), false},
		{"single-child join", errors.Join(ErrCompletionReconciled), true},
		{"join marker + marker", errors.Join(ErrCompletionReconciled, fmt.Errorf("a: %w", ErrCompletionReconciled)), true},
		{"join marker + transport", errors.Join(ErrCompletionReconciled, transport), false},
		{"join transport + marker", errors.Join(transport, ErrCompletionReconciled), false},
		{"join marker + refusal", errors.Join(ErrCompletionReconciled, ErrUnauthorized), false},
		{"join marker + cancel", errors.Join(ErrCompletionReconciled, context.Canceled), false},
		{"two %w", fmt.Errorf("%w: %w", ErrCompletionReconciled, transport), false},
		{"wrap around a join", fmt.Errorf("adapter: %w", errors.Join(ErrCompletionReconciled, transport)), false},
		// A wrapper may classify itself through Is; errors.Is honours it, an
		// Unwrap walk does not. Refusal/cancel/deadline must be honoured before
		// the marker is consumed; a classification for the marker alone is fine.
		{"custom Is: refusal around marker", &isError{ErrCompletionReconciled, ErrUnauthorized}, false},
		{"custom Is: canceled around marker", &isError{ErrCompletionReconciled, context.Canceled}, false},
		{"custom Is: deadline around marker", &isError{ErrCompletionReconciled, context.DeadlineExceeded}, false},
		{"custom Is: refusal around wrapped marker", &isError{fmt.Errorf("ctx: %w", ErrCompletionReconciled), ErrUnauthorized}, false},
		{"custom Is: marker around marker", &isError{ErrCompletionReconciled, ErrCompletionReconciled}, true},
	} {
		if got := reconciliationOnly(tc.err); got != tc.want {
			t.Errorf("%s: reconciliationOnly(%v)=%t, want %t", tc.name, tc.err, got, tc.want)
		}
	}
}

// TestExecutorAcceptsContextuallyWrappedReconciliation: the opposite side of
// the rule. A marker that only carries context (no other cause) is still
// accepted on both sources and finishes through the exact readback.
func TestExecutorAcceptsContextuallyWrappedReconciliation(t *testing.T) {
	content := []byte("reconciled bytes, marker reported with context only")
	for _, source := range []struct {
		name   string
		stream bool
	}{{"snapshot", false}, {"stream", true}} {
		t.Run(source.name, func(t *testing.T) {
			_, executor, provider, _, _, created := executorFixture(t, content)
			if source.stream {
				executor.Stager = refusingStager{}
				executor.StreamStager = &fixtureStreamStager{content: content}
			}
			provider.armReconciledWith(content, "generation-wrapped",
				fmt.Errorf("Drive file %q already exists: %w (close source: %v)", "file", fmt.Errorf("revision pinned: %w", ErrCompletionReconciled), errors.New("close failed")))

			in, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
			if err != nil || in.State != RemoteVerified || in.Remote == nil || in.Remote.Version != "generation-wrapped" || in.Verification == nil {
				t.Fatalf("Execute: state=%s remote=%+v verification=%+v err=%v, want the wrapped marker accepted and read back", in.State, in.Remote, in.Verification, err)
			}
			if uploads, _, reads := provider.counts(); uploads != 0 || reads == 0 {
				t.Fatalf("uploads=%d reads=%d, want no body upload and an exact-version read", uploads, reads)
			}
		})
	}
}

// TestStreamUploadKeepsTheCloseFailureNextToTheMarker: the provider reports
// the explicit reconciliation and the body's Close fails. StreamUpload must
// keep BOTH in the error tree: the marker (so the caller recognises the
// shape) and the close failure (so it is never mistaken for a marker-only
// reconciliation); a close that fails with ErrUnauthorized stays visible to
// errors.Is.
func TestStreamUploadKeepsTheCloseFailureNextToTheMarker(t *testing.T) {
	content := []byte("reconciled stream whose source fails to close")
	for _, tc := range []struct {
		name     string
		closeErr error
	}{
		{"close failure", errors.New("close source failed")},
		{"close refused", fmt.Errorf("%w: revoked at close", ErrUnauthorized)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := newFixturePublisher()
			stager := &failingCloseStager{content: content, closeErr: tc.closeErr}
			req := StreamRequest{NodeID: "node", SourcePath: "/staging/x", AssetID: "asset", AssetVersion: "v1",
				AccountID: "acct", DestinationID: "dest", Key: "publication-intent:r", Size: int64(len(content)), Digest: sha256Hex(content)}
			provider.armReconciled(content, "generation-9", false)

			remote, err := StreamUpload(context.Background(), provider, stager, req, nil, DefaultStreamRestarts)
			if !errors.Is(err, ErrCompletionReconciled) || !errors.Is(err, tc.closeErr) {
				t.Fatalf("err=%v, want the marker AND the close failure %v in the tree", err, tc.closeErr)
			}
			if reconciliationOnly(err) {
				t.Fatalf("marker + close failure accepted as a marker-only reconciliation: %v", err)
			}
			if remote.ObjectID == "" || stager.opens != 1 || !stager.last.closed || stager.last.verifyCalls != 0 {
				t.Fatalf("remote=%+v opens=%d closed=%t verifyCalls=%d", remote, stager.opens, stager.last.closed, stager.last.verifyCalls)
			}
		})
	}
}

// TestExecutorStreamReconciliationWithFailingCloseIsNotAccepted: the executor
// composition of the rule above on the streaming source. A generic close
// failure leaves the intent publishing with nothing recorded and the error
// returned; a close refused with ErrUnauthorized additionally returns
// Intent{} to the caller.
func TestExecutorStreamReconciliationWithFailingCloseIsNotAccepted(t *testing.T) {
	content := []byte("reconciled stream, executor sees the close failure")
	for _, tc := range []struct {
		name     string
		closeErr error
		empty    bool
	}{
		{"close failure", errors.New("close source failed"), false},
		{"close refused", fmt.Errorf("%w: revoked at close", ErrUnauthorized), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, executor, provider, _, _, created := executorFixture(t, content)
			stager := &failingCloseStager{content: content, closeErr: tc.closeErr}
			executor.Stager = refusingStager{}
			executor.StreamStager = stager
			provider.armReconciled(content, "generation-close", false)

			returned, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
			if !errors.Is(err, ErrCompletionReconciled) || !errors.Is(err, tc.closeErr) {
				t.Fatalf("Execute err=%v, want marker and close failure preserved", err)
			}
			if tc.empty && returned != (Intent{}) {
				t.Fatalf("refused close returned intent %+v, want Intent{}", returned)
			}
			in, err := store.Get(context.Background(), created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if in.State != Publishing || in.Remote != nil || in.Failure != "" || in.Verification != nil || returned.Remote != nil {
				t.Fatalf("journal state=%s remote=%+v failure=%q verification=%+v returned.remote=%+v, want publishing with nothing recorded", in.State, in.Remote, in.Failure, in.Verification, returned.Remote)
			}
			if uploads, _, reads := provider.counts(); uploads != 0 || reads != 0 {
				t.Fatalf("uploads=%d reads=%d, want no upload and no readback", uploads, reads)
			}
		})
	}
}

// ---- common RemoteCreated path: lookup hit and snapshot 409 reconciliation ----

// TestExecutorLookupHitRevalidatesBeforeRemoteCreated: the lookup finds the
// object and its revision is already retained (no PATCH on the provider), so
// nothing on the provider side re-checks authorization. A revocation during
// the lookup must still prevent the RemoteCreated commit.
func TestExecutorLookupHitRevalidatesBeforeRemoteCreated(t *testing.T) {
	content := []byte("lookup hit, revoked during the lookup")
	store, executor, provider, _, authz, created := executorFixture(t, content)
	// Seed the provider's journal for this operation: a previous attempt
	// created the object; its revision is retained (the fixture never PATCHes).
	provider.mu.Lock()
	k := providerKey(created.TargetAccountID, created.DestinationID, providerOperationKey(created))
	provider.byKey[k] = RemoteObject{AccountID: created.TargetAccountID, ObjectID: "fixture-object-retained", Version: "generation-retained"}
	provider.byObject[created.TargetAccountID+"\x00fixture-object-retained"] = fixtureRemote{metadata: publicationverify.Metadata{AccountID: created.TargetAccountID, ObjectID: "fixture-object-retained", Version: "generation-retained", Size: int64(len(content))}, data: append([]byte(nil), content...)}
	provider.mu.Unlock()
	provider.afterLookup = func() { authz.setDenied(true) }

	returned, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
	if err == nil || !errors.Is(err, ErrUnauthorized) || returned != (Intent{}) {
		t.Fatalf("Execute err=%v result=%+v, want ErrUnauthorized and no intent", err, returned)
	}
	in, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != Publishing || in.Remote != nil || in.Failure != "" || in.Lease != nil {
		t.Fatalf("state=%s remote=%+v failure=%q lease=%+v, want publishing with no remote recorded", in.State, in.Remote, in.Failure, in.Lease)
	}
	// Restored authorization: the same lookup hit is committed and verified.
	authz.setDenied(false)
	done, err := executor.Execute(context.Background(), 0, created.ID, "worker-2")
	if err != nil || done.State != RemoteVerified || done.Remote == nil || done.Remote.Version != "generation-retained" {
		t.Fatalf("second Execute: state=%s remote=%+v err=%v", done.State, done.Remote, err)
	}
}

// TestExecutorSnapshot409WithJournaledRevisionReconcilesThroughReadback: no
// StreamStager. The lookup misses once (transient 404) and the snapshot upload
// is answered like Drive's documented 409 with the revision already journaled:
// the provider reports an explicit reconciliation. The executor must accept it
// (identity and pinned version present) and finish through the exact readback,
// without sending the body.
func TestExecutorSnapshot409WithJournaledRevisionReconcilesThroughReadback(t *testing.T) {
	content := []byte("snapshot upload, 409 with the revision journaled")
	_, executor, provider, stager, _, created := executorFixture(t, content)
	provider.lookupMissOnce = true
	provider.armReconciled(content, "generation-409", false)

	in, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if in.State != RemoteVerified || in.Remote == nil || in.Remote.Version != "generation-409" || in.Verification == nil || in.Verification.Digest != sha256Hex(content) {
		t.Fatalf("state=%s remote=%+v verification=%+v", in.State, in.Remote, in.Verification)
	}
	// The snapshot was validated (the source is opened once) but its bytes
	// were never uploaded: the object already existed.
	if stager.count() != 1 {
		t.Fatalf("stager opened %d times", stager.count())
	}
	if uploads, _, reads := provider.counts(); uploads != 0 || reads == 0 {
		t.Fatalf("uploads=%d reads=%d, want no body upload and an exact-version read", uploads, reads)
	}
}

// TestExecutorSnapshotReconciliationWithoutPinnedVersionIsInconclusive: the
// snapshot path must not accept a reconciliation without identity and a pinned
// version either; nothing is recorded and the intent stays resumable.
func TestExecutorSnapshotReconciliationWithoutPinnedVersionIsInconclusive(t *testing.T) {
	content := []byte("snapshot upload, reconciliation without version")
	store, executor, provider, _, _, created := executorFixture(t, content)
	provider.lookupMissOnce = true
	provider.armReconciled(content, "", false)

	returned, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
	if err == nil || !errors.Is(err, ErrCompletionReconciled) || errors.Is(err, ErrIncompleteStream) {
		t.Fatalf("Execute err=%v, want the inconclusive reconciled result", err)
	}
	in, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if returned.State != Publishing || in.State != Publishing || in.Remote != nil || in.Failure != "" {
		t.Fatalf("returned=%s journal=%s remote=%+v failure=%q, want publishing with nothing recorded", returned.State, in.State, in.Remote, in.Failure)
	}
	if _, _, reads := provider.counts(); reads != 0 {
		t.Fatalf("reads=%d, want no head lookup for an unproven version", reads)
	}
}

// ---- regression round 3: close failure on a SUCCESSFUL upload, childless wrappers ----

// childlessMultiError / nilUnwrapError are wrapper-shaped errors WITHOUT a
// cause: Unwrap answers nil or an empty list. They are leaves carrying only
// their own message, never "the marker alone".
type childlessMultiError struct{ msg string }

func (e *childlessMultiError) Error() string   { return e.msg }
func (e *childlessMultiError) Unwrap() []error { return nil }

type emptyMultiError struct{ msg string }

func (e *emptyMultiError) Error() string   { return e.msg }
func (e *emptyMultiError) Unwrap() []error { return []error{} }

type nilUnwrapError struct{ msg string }

func (e *nilUnwrapError) Error() string { return e.msg }
func (e *nilUnwrapError) Unwrap() error { return nil }

// TestMarkerOnlyTreatsChildlessWrappersAsLeaves: a wrapper that unwraps to
// nothing is a leaf with its own message. Next to the marker it is another
// cause (the close failure of errors.Join(marker, closeErr) in StreamUpload,
// when Close returns such a wrapper), so the tree is NOT a marker-only
// reconciliation; alone it is not the marker either. A childless wrapper that
// classifies itself as the marker through Is remains acceptable.
func TestMarkerOnlyTreatsChildlessWrappersAsLeaves(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"join marker + childless multi wrapper", errors.Join(ErrCompletionReconciled, &childlessMultiError{msg: "close source failed"}), false},
		{"join marker + empty-list wrapper", errors.Join(ErrCompletionReconciled, &emptyMultiError{msg: "close source failed"}), false},
		{"join marker + nil Unwrap wrapper", errors.Join(ErrCompletionReconciled, &nilUnwrapError{msg: "close source failed"}), false},
		{"join marker + wrapped childless wrapper", errors.Join(ErrCompletionReconciled, fmt.Errorf("close: %w", &nilUnwrapError{msg: "close source failed"})), false},
		{"childless multi wrapper alone", &childlessMultiError{msg: "close source failed"}, false},
		{"empty-list wrapper alone", &emptyMultiError{msg: "close source failed"}, false},
		{"nil Unwrap wrapper alone", &nilUnwrapError{msg: "close source failed"}, false},
		{"join marker + nil child", errors.Join(ErrCompletionReconciled, nil), true},
		{"join marker + childless wrapper classified as marker by Is", errors.Join(ErrCompletionReconciled, &isError{inner: nil, as: ErrCompletionReconciled}), true},
	} {
		if got := reconciliationOnly(tc.err); got != tc.want {
			t.Errorf("%s: reconciliationOnly(%v)=%t, want %t", tc.name, tc.err, got, tc.want)
		}
		if markerOnly(tc.err) != tc.want && tc.want == true {
			t.Errorf("%s: markerOnly(%v)=false, want true", tc.name, tc.err)
		}
	}
}

// TestStreamUploadSuccessDoesNotDiscardTheCloseFailure: Upload returned nil
// and Verify agreed with the manifest, but Close failed. The success branch
// must still return the close failure (errors.Is sees it) together with the
// remote object, instead of a bare nil that would let the executor commit
// RemoteCreated; a Close refused with ErrUnauthorized stays an authorization
// denial. The body is judged (verifyCalls == 1) and never reopened.
func TestStreamUploadSuccessDoesNotDiscardTheCloseFailure(t *testing.T) {
	content := []byte("streamed content whose source fails to close after a complete pass")
	for _, tc := range []struct {
		name     string
		closeErr error
	}{
		{"close failure", errors.New("close source failed")},
		{"close refused", fmt.Errorf("%w: revoked at close", ErrUnauthorized)},
		{"close refused, childless wrapper", &childlessMultiError{msg: "close source failed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := newFixturePublisher()
			stager := &failingCloseStager{content: content, closeErr: tc.closeErr}
			req := StreamRequest{NodeID: "node", SourcePath: "/staging/x", AssetID: "asset", AssetVersion: "v1",
				AccountID: "acct", DestinationID: "dest", Key: "publication-intent:r", Size: int64(len(content)), Digest: sha256Hex(content)}

			remote, err := StreamUpload(context.Background(), provider, stager, req, nil, DefaultStreamRestarts)
			if err == nil || !errors.Is(err, tc.closeErr) {
				t.Fatalf("err=%v, want the close failure %v preserved after a successful upload", err, tc.closeErr)
			}
			if errors.Is(err, ErrCompletionReconciled) || errors.Is(err, ErrSourceMismatch) || errors.Is(err, ErrIncompleteStream) || errors.Is(err, ErrStreamSource) {
				t.Fatalf("close failure reported as another verdict: %v", err)
			}
			if remote.AccountID != "acct" || remote.ObjectID == "" || remote.Version == "" {
				t.Fatalf("remote=%+v, want the uploaded object returned next to the failure", remote)
			}
			if stager.opens != 1 || !stager.last.closed || stager.last.verifyCalls != 1 || stager.last.off != int64(len(content)) {
				t.Fatalf("opens=%d closed=%t verifyCalls=%d off=%d, want one complete, judged, closed body", stager.opens, stager.last.closed, stager.last.verifyCalls, stager.last.off)
			}
			if uploads, _, _ := provider.counts(); uploads != 1 {
				t.Fatalf("uploads=%d, want exactly one upload (no restart after a verified pass)", uploads)
			}
		})
	}
}

// TestExecutorStreamSuccessWithFailingCloseRecordsNothingUntilResumed: the
// executor composition of the rule above. Upload succeeded and the pass was
// verified, but Close failed: RemoteCreated is NOT committed on that attempt.
// A close refused with ErrUnauthorized returns Intent{} to the caller like
// every authorization denial; a generic close failure returns the publishing
// intent. Nothing is pinned by the executor, no readback happens, and the
// next attempt completes through the idempotency lookup hit (the provider
// already holds the object) without reopening the source.
func TestExecutorStreamSuccessWithFailingCloseRecordsNothingUntilResumed(t *testing.T) {
	content := []byte("verified stream whose source fails to close, executor composition")
	for _, tc := range []struct {
		name     string
		closeErr error
		empty    bool
	}{
		{"close failure", errors.New("close source failed"), false},
		{"close refused", fmt.Errorf("%w: revoked at close", ErrUnauthorized), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, executor, provider, _, _, created := executorFixture(t, content)
			stager := &failingCloseStager{content: content, closeErr: tc.closeErr}
			executor.Stager = refusingStager{}
			executor.StreamStager = stager

			returned, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
			if err == nil || !errors.Is(err, tc.closeErr) || returned.State == RemoteVerified || returned.Verification != nil {
				t.Fatalf("Execute err=%v state=%s verification=%+v, want the close failure preserved and nothing verified", err, returned.State, returned.Verification)
			}
			if tc.empty {
				if !errors.Is(err, ErrUnauthorized) || returned != (Intent{}) {
					t.Fatalf("refused close: err=%v result=%+v, want ErrUnauthorized and Intent{}", err, returned)
				}
			} else if returned.State != Publishing || returned.Remote != nil {
				t.Fatalf("returned state=%s remote=%+v, want publishing with nothing recorded", returned.State, returned.Remote)
			}
			in, err := store.Get(context.Background(), created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if in.State != Publishing || in.Remote != nil || in.Failure != "" || in.Verification != nil || in.Lease != nil {
				t.Fatalf("journal state=%s remote=%+v failure=%q verification=%+v lease=%+v, want publishing and resumable with nothing recorded", in.State, in.Remote, in.Failure, in.Verification, in.Lease)
			}
			if uploads, _, reads := provider.counts(); uploads != 1 || reads != 0 {
				t.Fatalf("uploads=%d reads=%d, want the body uploaded once and no readback on this attempt", uploads, reads)
			}

			// Resumable: the provider holds the object under the operation key,
			// so the next attempt's lookup hit is committed and verified without
			// touching the source again.
			done, err := executor.Execute(context.Background(), 0, created.ID, "worker-2")
			if err != nil || done.State != RemoteVerified || done.Verification == nil || done.Verification.Digest != sha256Hex(content) {
				t.Fatalf("second Execute: state=%s verification=%+v err=%v, want the resumed publication verified", done.State, done.Verification, err)
			}
			if stager.opens != 1 {
				t.Fatalf("opens=%d, want the source reopened by no attempt other than the first", stager.opens)
			}
		})
	}
}

// ---- regression round 4: close refusal next to a FAILED content verdict ----

// verdictCloseBody is a StreamingBody whose Verify returns a fixed verdict and
// whose Close returns closeErr: the model of a pass that disagreed with the
// manifest (or could not be proven) AND whose source refused to close.
type verdictCloseBody struct {
	fixtureStreamBody
	verifyErr error
	closeErr  error
}

func (b *verdictCloseBody) Close() error { b.closed = true; return b.closeErr }
func (b *verdictCloseBody) Verify(int64, string) error {
	b.verifyCalls++
	return b.verifyErr
}

type verdictCloseStager struct {
	content   []byte
	verifyErr error
	closeErr  error
	opens     int
	last      *verdictCloseBody
}

func (s *verdictCloseStager) OpenBody(context.Context, string, string, string, string) (StreamingBody, error) {
	s.opens++
	s.last = &verdictCloseBody{fixtureStreamBody: fixtureStreamBody{data: s.content}, verifyErr: s.verifyErr, closeErr: s.closeErr}
	return s.last, nil
}

// TestStreamUploadDisagreementKeepsTheCloseRefusal: Upload returned nil but
// Verify disagreed with the manifest (ErrSourceMismatch, ErrIncompleteStream or
// another verdict) and Close failed. The precedence is fixed:
//   - a Close refused with ErrUnauthorized, or canceled / past its deadline
//     (context.Canceled, context.DeadlineExceeded), outranks the content
//     verdict: the error carries that sentinel alone (no longer a
//     mismatch/incomplete), no remote identity is handed back and the close
//     error's own text is not echoed; nothing may be journaled on the
//     strength of a pass whose source did not close cleanly.
//   - a generic close failure NEVER replaces the content verdict: the error is
//     still the mismatch/incomplete with the remote object, and the close
//     error's text is not carried into the reason the executor persists.
func TestStreamUploadDisagreementKeepsTheCloseRefusal(t *testing.T) {
	content := []byte("streamed bytes that disagree with the manifest, source refuses to close")
	transport := errors.New("close source failed: /staging/x: device busy")
	for _, verdict := range []struct {
		name string
		err  error
	}{
		{"source mismatch", ErrSourceMismatch},
		{"incomplete stream", ErrIncompleteStream},
		{"other verify error", errors.New("digest evidence unavailable")},
	} {
		for _, close := range []struct {
			name     string
			closeErr error
			// sentinel is the class the result must carry alone (nil: the
			// content verdict must be kept); it is never the close instance.
			sentinel error
			// leaks are texts carried by the close error (each cause's own,
			// when several are joined) that the result must not echo.
			leaks []string
		}{
			{"close refused", fmt.Errorf("%w: revoked at close", ErrUnauthorized), ErrUnauthorized, nil},
			{"close canceled", fmt.Errorf("%w: /staging/x: close interrupted", context.Canceled), context.Canceled, nil},
			{"close deadline", fmt.Errorf("%w: /staging/x: close timed out", context.DeadlineExceeded), context.DeadlineExceeded, nil},
			// The three resumable causes arrive together (a Close that was
			// refused while its context also ended): authorization outranks the
			// cancellation causes exactly as it outranks each alone, and the
			// result carries neither of them.
			{"close joined refused+canceled+deadline", errors.Join(
				fmt.Errorf("%w: revoked at close", ErrUnauthorized),
				fmt.Errorf("%w: /staging/x: close interrupted", context.Canceled),
				fmt.Errorf("%w: /staging/x: close timed out", context.DeadlineExceeded)),
				ErrUnauthorized, []string{"revoked at close", "/staging/x: close interrupted", "/staging/x: close timed out"}},
			{"close failure", transport, nil, nil},
		} {
			t.Run(verdict.name+"/"+close.name, func(t *testing.T) {
				provider := newFixturePublisher()
				stager := &verdictCloseStager{content: content, verifyErr: verdict.err, closeErr: close.closeErr}
				req := StreamRequest{NodeID: "node", SourcePath: "/staging/x", AssetID: "asset", AssetVersion: "v1",
					AccountID: "acct", DestinationID: "dest", Key: "publication-intent:r", Size: int64(len(content)), Digest: sha256Hex(content)}

				remote, err := StreamUpload(context.Background(), provider, stager, req, nil, DefaultStreamRestarts)
				if err == nil {
					t.Fatalf("err=nil, want the failed verdict or the refusal")
				}
				// Sanitization is checked against THIS variant's own detail: a
				// regression that echoed "revoked at close", the cancel path or
				// the generic close text must fail its own variant.
				for _, leak := range close.leaks {
					if strings.Contains(err.Error(), leak) {
						t.Fatalf("err=%q echoes the joined close cause's detail %q", err, leak)
					}
				}
				if strings.Contains(err.Error(), close.closeErr.Error()) || strings.Contains(err.Error(), "/staging/x") {
					t.Fatalf("err=%q echoes the close error's detail %q", err, close.closeErr)
				}
				if close.sentinel != nil {
					if !errors.Is(err, close.sentinel) || errors.Is(err, ErrSourceMismatch) || errors.Is(err, ErrIncompleteStream) {
						t.Fatalf("err=%v, want the resumable sentinel %v alone (it outranks the content verdict)", err, close.sentinel)
					}
					// Alone means alone among the resumable causes too: when several
					// arrived joined, only the one with priority is carried.
					for _, other := range []error{ErrUnauthorized, context.Canceled, context.DeadlineExceeded} {
						if other != close.sentinel && errors.Is(err, other) {
							t.Fatalf("err=%v, want %v without the lower-priority cause %v", err, close.sentinel, other)
						}
					}
					if remote != (RemoteObject{}) {
						t.Fatalf("remote=%+v, want no identity handed back with a refusal", remote)
					}
				} else {
					if !errors.Is(err, verdict.err) {
						t.Fatalf("err=%v, want the content verdict %v kept (a generic close failure never replaces it)", err, verdict.err)
					}
					if remote.AccountID != "acct" || remote.ObjectID == "" {
						t.Fatalf("remote=%+v, want the object returned for reconciliation", remote)
					}
				}
				if stager.opens != 1 || !stager.last.closed || stager.last.verifyCalls != 1 {
					t.Fatalf("opens=%d closed=%t verifyCalls=%d, want one judged, closed body", stager.opens, stager.last.closed, stager.last.verifyCalls)
				}
			})
		}
	}
}

// TestExecutorStreamDisagreementWithRefusedCloseRecordsNothing: the executor
// composition. The streamed bytes disagree with the manifest and the source
// refused to close (ErrUnauthorized). The authorization denial outranks the
// content verdict: Execute returns Intent{} and ErrUnauthorized, the journal
// stays publishing with NO remote identity, no failure reason and no
// verification, and nothing is read back. The intent is resumable: with the
// source closing again the next attempt re-judges the pass.
func TestExecutorStreamDisagreementWithRefusedCloseRecordsNothing(t *testing.T) {
	content := []byte("disagreeing stream whose source is refused at close")
	for _, verdict := range []struct {
		name string
		err  error
	}{{"source mismatch", ErrSourceMismatch}, {"incomplete stream", ErrIncompleteStream}} {
		t.Run(verdict.name, func(t *testing.T) {
			store, executor, provider, _, _, created := executorFixture(t, content)
			stager := &verdictCloseStager{content: content, verifyErr: verdict.err, closeErr: fmt.Errorf("%w: revoked at close", ErrUnauthorized)}
			executor.Stager = refusingStager{}
			executor.StreamStager = stager

			returned, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
			if !errors.Is(err, ErrUnauthorized) || errors.Is(err, verdict.err) {
				t.Fatalf("Execute err=%v, want the authorization refusal alone", err)
			}
			if returned != (Intent{}) {
				t.Fatalf("refused close returned intent %+v, want Intent{}", returned)
			}
			in, err := store.Get(context.Background(), created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if in.State != Publishing || in.Remote != nil || in.Failure != "" || in.Verification != nil || in.Lease != nil {
				t.Fatalf("journal state=%s remote=%+v failure=%q verification=%+v lease=%+v, want publishing with nothing recorded", in.State, in.Remote, in.Failure, in.Verification, in.Lease)
			}
			if uploads, _, reads := provider.counts(); uploads != 1 || reads != 0 {
				t.Fatalf("uploads=%d reads=%d, want the body sent once and no readback", uploads, reads)
			}

			// Resumable: the provider holds the object under the operation key, so
			// the next attempt resumes through the lookup hit and the exact-version
			// readback (which decides from the remote bytes, not from the pass):
			// the source is never reopened and the body never resent.
			again, err := executor.Execute(context.Background(), 0, created.ID, "worker-2")
			if err != nil || again.State != RemoteVerified || again.Remote == nil || again.Verification == nil {
				t.Fatalf("second Execute: state=%s remote=%+v verification=%+v err=%v, want the intent resumed through the lookup hit and the readback", again.State, again.Remote, again.Verification, err)
			}
			if uploads, _, reads := provider.counts(); uploads != 1 || reads == 0 || stager.opens != 1 {
				t.Fatalf("uploads=%d reads=%d opens=%d, want no resend, one readback and the source never reopened", uploads, reads, stager.opens)
			}
		})
	}
}

// TestExecutorStreamDisagreementWithJoinedRefusedCloseIsTheRefusal: the Close
// error carries all three resumable causes at once (an ErrUnauthorized joined
// with context.Canceled and context.DeadlineExceeded). The executor sees
// exactly what it sees for a refusal alone: Intent{} and ErrUnauthorized —
// never the cancellation causes — a journal still publishing with nothing
// recorded, no readback, and a next attempt that resumes without resending.
func TestExecutorStreamDisagreementWithJoinedRefusedCloseIsTheRefusal(t *testing.T) {
	content := []byte("disagreeing stream whose source is refused, canceled and late at close")
	joined := errors.Join(
		fmt.Errorf("%w: revoked at close", ErrUnauthorized),
		fmt.Errorf("%w: /staging/x: close interrupted", context.Canceled),
		fmt.Errorf("%w: /staging/x: close timed out", context.DeadlineExceeded))
	store, executor, provider, _, _, created := executorFixture(t, content)
	stager := &verdictCloseStager{content: content, verifyErr: ErrSourceMismatch, closeErr: joined}
	executor.Stager = refusingStager{}
	executor.StreamStager = stager

	returned, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
	if !errors.Is(err, ErrUnauthorized) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("Execute err=%v, want the authorization refusal alone (it outranks the cancellation causes joined with it)", err)
	}
	for _, leak := range []string{"revoked at close", "/staging/x"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("err=%q echoes the close error's detail %q", err, leak)
		}
	}
	if returned != (Intent{}) {
		t.Fatalf("refused close returned intent %+v, want Intent{}", returned)
	}
	in, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != Publishing || in.Remote != nil || in.Failure != "" || in.Verification != nil || in.Lease != nil {
		t.Fatalf("journal state=%s remote=%+v failure=%q verification=%+v lease=%+v, want publishing with nothing recorded", in.State, in.Remote, in.Failure, in.Verification, in.Lease)
	}
	if uploads, _, reads := provider.counts(); uploads != 1 || reads != 0 {
		t.Fatalf("uploads=%d reads=%d, want the body sent once and no readback", uploads, reads)
	}
	again, err := executor.Execute(context.Background(), 0, created.ID, "worker-2")
	if err != nil || again.State != RemoteVerified || again.Remote == nil || again.Verification == nil {
		t.Fatalf("second Execute: state=%s remote=%+v verification=%+v err=%v, want the intent resumed through the lookup hit and the readback", again.State, again.Remote, again.Verification, err)
	}
	if uploads, _, reads := provider.counts(); uploads != 1 || reads == 0 || stager.opens != 1 {
		t.Fatalf("uploads=%d reads=%d opens=%d, want no resend, one readback and the source never reopened", uploads, reads, stager.opens)
	}
}

// TestExecutorStreamDisagreementWithGenericCloseKeepsTheContentVerdict: a
// generic close failure next to a disagreement is not an authorization matter
// and does not outrank the content verdict: the remote identity is journaled
// and the intent fails terminally with the content verdict as the reason, which
// must not carry the close error's detail.
func TestExecutorStreamDisagreementWithGenericCloseKeepsTheContentVerdict(t *testing.T) {
	content := []byte("disagreeing stream whose source merely fails to close")
	detail := "close source failed: /staging/x: device busy"
	store, executor, provider, _, _, created := executorFixture(t, content)
	stager := &verdictCloseStager{content: content, verifyErr: ErrSourceMismatch, closeErr: errors.New(detail)}
	executor.Stager = refusingStager{}
	executor.StreamStager = stager

	returned, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
	if !errors.Is(err, ErrSourceMismatch) || errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Execute err=%v, want the content verdict (a generic close failure never replaces it and is not a refusal)", err)
	}
	if returned.State != Failed || returned.Remote == nil || returned.Verification != nil {
		t.Fatalf("returned state=%s remote=%+v verification=%+v, want failed with the remote journaled", returned.State, returned.Remote, returned.Verification)
	}
	if strings.Contains(err.Error(), detail) {
		t.Fatalf("err=%q carries the close error's detail", err)
	}
	in, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != Failed || in.Remote == nil || !strings.Contains(in.Failure, ErrSourceMismatch.Error()) || strings.Contains(in.Failure, detail) {
		t.Fatalf("journal state=%s remote=%+v failure=%q, want failed with the content verdict as reason and no close detail", in.State, in.Remote, in.Failure)
	}
	if uploads, _, reads := provider.counts(); uploads != 1 || reads != 0 {
		t.Fatalf("uploads=%d reads=%d, want the body sent once and no readback", uploads, reads)
	}
}

// TestExecutorStreamDisagreementWithCanceledCloseIsResumable: a Close that
// reports context.Canceled or context.DeadlineExceeded after a failed pass is
// resumable exactly like a refusal in what it leaves behind: the journal stays
// publishing with no remote identity, failure or verification, and nothing is
// read back. Unlike a refusal it is not an authorization matter, so the
// publishing intent is returned to the caller (not Intent{}), and the error
// carries the sentinel without the close detail.
func TestExecutorStreamDisagreementWithCanceledCloseIsResumable(t *testing.T) {
	content := []byte("disagreeing stream whose source is canceled at close")
	for _, verdict := range []struct {
		name string
		err  error
	}{{"source mismatch", ErrSourceMismatch}, {"incomplete stream", ErrIncompleteStream}} {
		for _, close := range []struct {
			name     string
			closeErr error
		}{{"canceled", context.Canceled}, {"deadline", context.DeadlineExceeded}} {
			t.Run(verdict.name+"/"+close.name, func(t *testing.T) {
				store, executor, provider, _, _, created := executorFixture(t, content)
				stager := &verdictCloseStager{content: content, verifyErr: verdict.err, closeErr: close.closeErr}
				executor.Stager = refusingStager{}
				executor.StreamStager = stager

				returned, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
				if !errors.Is(err, close.closeErr) || errors.Is(err, verdict.err) || errors.Is(err, ErrUnauthorized) {
					t.Fatalf("Execute err=%v, want the sentinel %v alone", err, close.closeErr)
				}
				if returned.State != Publishing || returned.Remote != nil || returned.Verification != nil {
					t.Fatalf("returned state=%s remote=%+v verification=%+v, want the resumable publishing intent", returned.State, returned.Remote, returned.Verification)
				}
				in, err := store.Get(context.Background(), created.ID)
				if err != nil {
					t.Fatal(err)
				}
				if in.State != Publishing || in.Remote != nil || in.Failure != "" || in.Verification != nil || in.Lease != nil {
					t.Fatalf("journal state=%s remote=%+v failure=%q verification=%+v lease=%+v, want publishing with nothing recorded", in.State, in.Remote, in.Failure, in.Verification, in.Lease)
				}
				if uploads, _, reads := provider.counts(); uploads != 1 || reads != 0 {
					t.Fatalf("uploads=%d reads=%d, want the body sent once and no readback", uploads, reads)
				}
			})
		}
	}
}

// TestExecutorStreamDivergentBytesWithUncleanCloseResumeRejectsThemOnRetry: the
// streamed bytes REALLY diverge from the manifest (same size, different
// digest: the body's own Verify refuses them) and the source did not close
// cleanly (refusal, cancel or deadline). The first attempt records nothing.
// On the retry the idempotency lookup finds the object the provider holds
// under the operation key; its identity is journaled for reconciliation, the
// exact-version readback rejects the bytes with ErrDigestMismatch, the intent
// fails terminally (never RemoteVerified) and the body is never resent nor
// read again — on this attempt or the next.
func TestExecutorStreamDivergentBytesWithUncleanCloseResumeRejectsThemOnRetry(t *testing.T) {
	manifest := []byte("the manifest bytes, which the source did not deliver")
	foreign := bytes.Repeat([]byte{0xa5}, len(manifest))
	if len(foreign) != len(manifest) || sha256Hex(foreign) == sha256Hex(manifest) {
		t.Fatal("fixture needs same-size divergent bytes")
	}
	for _, close := range []struct {
		name     string
		closeErr error
		sentinel error
		// detail is the close error's own text, which the result must not echo.
		detail string
		empty  bool
	}{
		{"close refused", fmt.Errorf("%w: revoked at close", ErrUnauthorized), ErrUnauthorized, "revoked at close", true},
		{"close canceled", fmt.Errorf("%w: /staging/x: close interrupted", context.Canceled), context.Canceled, "/staging/x: close interrupted", false},
		{"close deadline", fmt.Errorf("%w: /staging/x: close timed out", context.DeadlineExceeded), context.DeadlineExceeded, "/staging/x: close timed out", false},
	} {
		t.Run(close.name, func(t *testing.T) {
			store, executor, provider, _, _, created := executorFixture(t, manifest)
			// The body carries foreign bytes; its real Verify refuses them.
			stager := &failingCloseStager{content: foreign, closeErr: close.closeErr}
			executor.Stager = refusingStager{}
			executor.StreamStager = stager

			returned, err := executor.Execute(context.Background(), 0, created.ID, "worker-1")
			if !errors.Is(err, close.sentinel) || errors.Is(err, ErrSourceMismatch) || strings.Contains(err.Error(), close.detail) {
				t.Fatalf("first Execute err=%v, want the resumable sentinel %v alone without the close detail %q", err, close.sentinel, close.detail)
			}
			if close.empty && returned != (Intent{}) {
				t.Fatalf("refused close returned intent %+v, want Intent{}", returned)
			}
			if !close.empty && (returned.State != Publishing || returned.Remote != nil) {
				t.Fatalf("returned state=%s remote=%+v, want publishing with nothing recorded", returned.State, returned.Remote)
			}
			in, err := store.Get(context.Background(), created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if in.State != Publishing || in.Remote != nil || in.Failure != "" || in.Verification != nil {
				t.Fatalf("journal state=%s remote=%+v failure=%q verification=%+v, want publishing with nothing recorded", in.State, in.Remote, in.Failure, in.Verification)
			}
			if stager.last.verifyCalls != 1 {
				t.Fatalf("verifyCalls=%d, want the divergent pass judged", stager.last.verifyCalls)
			}

			// Retry: the lookup finds the object holding the divergent bytes.
			if _, keyLookups, _ := provider.counts(); keyLookups != 1 {
				t.Fatalf("keyLookups=%d after the first attempt, want one", keyLookups)
			}
			again, err := executor.Execute(context.Background(), 0, created.ID, "worker-2")
			if !errors.Is(err, publicationverify.ErrDigestMismatch) || again.State == RemoteVerified || again.Verification != nil {
				t.Fatalf("second Execute: state=%s verification=%+v err=%v, want ErrDigestMismatch and never verified", again.State, again.Verification, err)
			}
			if again.State != Failed || again.Remote == nil || again.Remote.Version == "" {
				t.Fatalf("second Execute: state=%s remote=%+v, want failed with the remote identity journaled for reconciliation", again.State, again.Remote)
			}
			in, err = store.Get(context.Background(), created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if in.State != Failed || in.Remote == nil || in.Verification != nil || in.Failure != readbackMismatchReason {
				t.Fatalf("journal state=%s remote=%+v failure=%q verification=%+v, want failed, unverified, remote kept", in.State, in.Remote, in.Failure, in.Verification)
			}
			if uploads, keyLookups, reads := provider.counts(); uploads != 1 || keyLookups != 2 || reads == 0 {
				t.Fatalf("uploads=%d keyLookups=%d reads=%d, want the lookup hit, the readback and NO resend", uploads, keyLookups, reads)
			}
			if opens := stager.opens; opens != 1 {
				t.Fatalf("opens=%d, want the source never reopened", opens)
			}

			// A third attempt is refused before any provider I/O.
			_, _, reads := provider.counts()
			third, err := executor.Execute(context.Background(), 0, created.ID, "worker-3")
			if err == nil || third.State != Failed || third.Verification != nil {
				t.Fatalf("third Execute: state=%s verification=%+v err=%v", third.State, third.Verification, err)
			}
			if uploads, _, r := provider.counts(); uploads != 1 || stager.opens != 1 || r != reads {
				t.Fatalf("uploads=%d opens=%d reads %d→%d, want the body never resent nor read again", uploads, stager.opens, reads, r)
			}
		})
	}
}

// sourceFailedBody is a StreamingBody whose pass failed on its own: its
// SourceError is a fixed verdict (the sourceErrorer contract).
type sourceFailedBody struct {
	fixtureStreamBody
	srcErr error
}

func (b *sourceFailedBody) SourceError() error { return b.srcErr }

type sourceFailedStager struct {
	content []byte
	srcErr  error
	opens   int
	last    *sourceFailedBody
}

func (s *sourceFailedStager) OpenBody(context.Context, string, string, string, string) (StreamingBody, error) {
	s.opens++
	s.last = &sourceFailedBody{fixtureStreamBody: fixtureStreamBody{data: s.content}, srcErr: s.srcErr}
	return s.last, nil
}

// TestStreamUploadSourceAndCloseVerdictsVetoTheRestart aligns the
// manifest_sha256 path with uploadObservedAttempt: the body's own verdicts —
// its SourceError and a failed Close — VETO a restart from byte zero and
// never authorize one. A provider error that satisfies RestartRequired (a
// lost session) on top of a failed source or close leaves the remote result
// of THIS attempt uncertain: one body, no second pass, the body's verdict
// returned (the source verdict under ErrStreamSource; the close failure kept
// in the provider's tree).
func TestStreamUploadSourceAndCloseVerdictsVetoTheRestart(t *testing.T) {
	content := []byte("a streaming pass whose own verdict vetoes the restart")
	for _, tc := range []struct {
		name     string
		srcErr   error
		closeErr error
	}{
		{"source verdict vetoes", errors.New("pass failed: peers absent"), nil},
		{"close verdict vetoes", nil, errors.New("close refused")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := newFixturePublisher()
			provider.restartFirstUpload = true // the provider WOULD authorize a restart
			req := StreamRequest{NodeID: "node", SourcePath: "/staging/x", AssetID: "asset", AssetVersion: "v1",
				AccountID: "acct", DestinationID: "dest", Key: "publication-intent:veto-r", Size: int64(len(content)), Digest: sha256Hex(content)}
			var err error
			var opens *int
			if tc.srcErr != nil {
				stager := &sourceFailedStager{content: content, srcErr: tc.srcErr}
				_, err = StreamUpload(context.Background(), provider, stager, req, nil, DefaultStreamRestarts)
				opens = &stager.opens
				if !errors.Is(err, ErrStreamSource) || !errors.Is(err, tc.srcErr) {
					t.Fatalf("err=%v, want ErrStreamSource wrapping the body's verdict %v", err, tc.srcErr)
				}
			} else {
				stager := &failingCloseStager{content: content, closeErr: tc.closeErr}
				_, err = StreamUpload(context.Background(), provider, stager, req, nil, DefaultStreamRestarts)
				opens = &stager.opens
				if err == nil || !errors.Is(err, tc.closeErr) {
					t.Fatalf("err=%v, want the close failure %v kept in the chain", err, tc.closeErr)
				}
				if !errors.Is(err, &restartableError{}) {
					t.Fatalf("err=%v, want the provider's own restartable verdict kept beside the close failure", err)
				}
			}
			if *opens != 1 {
				t.Fatalf("opens=%d, want one body: the source/close verdict vetoed the restart", *opens)
			}
		})
	}
}
