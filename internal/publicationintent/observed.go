package publicationintent

// OBSERVED EVIDENCE (torrent_v1_pieces), VERSION 1 — the upload-boundary
// evidence of the Executor's observed cycle (fatia 2/3).
//
// WHAT IS NOW PROVEN when this evidence flows through the cycle
// (Executor.executeObserved): the pass is journaled (ObservedDigestStore.
// Record, migration 0015) inside ONE CAS transaction under the intent's
// live lease — worker, fencing token, revision and unexpired expiry — and
// every commit rebinds the leaseKeeper to the revision it advanced; the
// digest is bound to a revision the Drive journal (0013) actually pins,
// looked up by the canonical provider operation key; and the intent STOPS
// at remote_created. A pass whose attempt did not end cleanly is journaled
// nowhere; a lost lease journals nothing. FATIA 3/3 CLOSES the cycle: the
// journaled digest is the ONLY source of the readback expectation
// (ReadbackExpectation), a passing readback of the exact revision is
// recorded durably by RecordObservedVerification (migration 0017) under the
// lease CAS, and the intent then ends at remote_verified.
//
// WHAT REMAINS UNPROVEN — the evidence itself still does NOT carry:
//
//   - a lease claim: a pass is only a body's report; the lease proof lives
//     in the journaling transaction, not in the pass. The fencing token a
//     context may carry is an integer, not a proof, and is deliberately not
//     recorded in the evidence.
//   - independence from the source: the digest attests only what one body
//     delivered, never what any receiver stored. The readback of the exact
//     revision (publicationverify.Verify, driven by ReadbackExpectation) is
//     what decides whether the receiver stored them, and only a PASSING
//     readback may be recorded durably (RecordObservedVerification), whose
//     recorded digest is re-derived from the journal inside its own lease
//     CAS transaction.
//
// What the contract does prove is narrower and real: which bytes the admitted
// Body handed to the provider in ONE attempt — the body's origin, checked
// against the request before anything is read or sent, and again on every
// restart — and the SHA-256 of exactly those bytes. That is all it attests.
// UploadObserved takes the provider's success as reported, does not read the
// remote object and does not authenticate the stager: the digest speaks for
// what was DELIVERED through the body a trusted stager supplied, never for
// what any receiver stored (that is decided by a readback of the exact
// revision, which this package neither performs nor derives). On a resume
// the digest includes the acknowledged prefix, which in that attempt was
// re-read from the body, not re-sent. Fail closed throughout: an attempt
// that did not end cleanly — the body unread, short, failed, its Close
// failed, the context canceled — yields no evidence, only the error and,
// when one exists, the remote reference for reconciliation.
//
// The executor (executeObserved) journals each complete pass under the
// intent's live lease and closes remote_verified only through
// RecordObservedVerification, which re-derives the evidence from this
// journal inside its own transaction.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"syscall"

	"github.com/lgldsilva/jackui/internal/publicationpieces"
	"github.com/lgldsilva/jackui/internal/publicationsource"
)

// Evidence modes (v1) of a publication: which kind of digest the exact
// readback of the remote revision is held to. The modes are explicit and
// never fall back to each other.
//
//   - manifest_sha256: a digest from a trusted manifest INDEPENDENT of the
//     source. The existing path (StreamRequest.Digest, StreamingBody.Verify,
//     Intent.ContentDigest); unchanged by this file.
//   - torrent_v1_pieces: the source has NO prior digest. The approved v1
//     metainfo is the only evidence about the source (every byte of the pass
//     came out of a whole piece that hashed to it), and the SHA-256 is
//     OBSERVED over the bytes of one complete pass. It attests which bytes
//     the admitted body delivered to the provider, under a stager the caller
//     trusts; whether the receiver stored them is a separate question,
//     decided only by a readback of the exact revision. It is NOT an
//     independent digest of the source and never occupies the place of a
//     manifest digest.
const (
	EvidenceManifestSHA256  = "manifest_sha256"
	EvidenceTorrentV1Pieces = "torrent_v1_pieces"
	// EvidenceAlgorithmSHA256 is the only algorithm the observed mode produces.
	EvidenceAlgorithmSHA256 = "sha256"
	// EvidenceObservedFullReadV1 is the verification method that closes a
	// torrent_v1_pieces intent: one full read of the exact pinned revision,
	// whose digest is held to the JOURNALED observed digest (never to the
	// metainfo's). A distinct method from the manifest's exact_version_full_read
	// so the two modes' closings can never be confused — SQL enforces the same
	// distinction in publication_intents_close_check (0017).
	EvidenceObservedFullReadV1 = "observed_sha256_full_read_v1"
	// EvidenceVersion is the layout version of an ObservedPass.
	EvidenceVersion = 1
)

// OriginIdentity binds a torrent_v1_pieces source BEFORE any I/O: the
// approved v1 infohash (40 lowercase hex characters), the file's index in
// the metainfo, its offset in the concatenation of the torrent's files and
// its declared length. Index, offset and length are derived from the
// approved metainfo; the file NAME is not part of the identity.
type OriginIdentity struct {
	InfoHash  string
	FileIndex int
	Offset    int64
	Length    int64
}

func (o OriginIdentity) valid() bool {
	if o.FileIndex < 0 || o.Offset < 0 || o.Length < 0 || o.Length == int64(^uint64(0)>>1) || len(o.InfoHash) != 40 || o.InfoHash != strings.ToLower(o.InfoHash) {
		return false
	}
	_, err := hex.DecodeString(o.InfoHash)
	return err == nil
}

// ObservedPass is the v1 evidence of ONE complete pass over a
// torrent_v1_pieces source: the SHA-256 observed over exactly Size bytes
// that the BODY delivered at the upload boundary from byte zero to the
// declared length with no terminal error, every byte out of a whole piece
// that hashed to the approved metainfo — all of it as the ProvenBody
// REPORTS: the contract verifies no piece itself and authenticates no
// stager, so the evidence is as trustworthy as the stager that supplied the
// body. It is produced only after such a
// pass — a partial, failed, cancelled or closed-short pass yields none — and
// it names the origin the body serves (equal to the request's), the owner
// and intent the REQUEST declared (not verified here) and the attempt.
// Attempt 0 denotes an observation pass that sent nothing.
//
// Its fields are unexported so that only UploadObserved and ObservePass
// produce a complete value: a caller cannot assemble one. It is NOT a
// manifest digest and must not be stored where Intent.ContentDigest is
// expected. See the file doc for what it does NOT prove (lease, journal,
// pinning): it is not integrable evidence and nothing may publish on it.
type ObservedPass struct {
	version   int
	mode      string
	algorithm string
	ownerID   int64
	intentID  string
	origin    OriginIdentity
	size      int64
	sha256    string
	attempt   int
}

// Complete reports whether the pass was produced by a complete attempt.
func (p ObservedPass) Complete() bool {
	return p.version == EvidenceVersion && p.mode == EvidenceTorrentV1Pieces && p.algorithm == EvidenceAlgorithmSHA256 &&
		p.ownerID >= 0 && strings.TrimSpace(p.intentID) != "" && p.origin.valid() && p.size == p.origin.Length &&
		validDigest(p.algorithm, p.sha256) && p.attempt >= 0
}

func (p ObservedPass) Mode() string           { return p.mode }
func (p ObservedPass) Algorithm() string      { return p.algorithm }
func (p ObservedPass) OwnerID() int64         { return p.ownerID }
func (p ObservedPass) IntentID() string       { return p.intentID }
func (p ObservedPass) Origin() OriginIdentity { return p.origin }
func (p ObservedPass) Size() int64            { return p.size }
func (p ObservedPass) SHA256() string         { return p.sha256 }
func (p ObservedPass) Attempt() int           { return p.attempt }

func newPass(req ObservedRequest, size int64, digest string, attempt int) ObservedPass {
	return ObservedPass{version: EvidenceVersion, mode: EvidenceTorrentV1Pieces, algorithm: EvidenceAlgorithmSHA256,
		ownerID: req.OwnerID, intentID: req.IntentID, origin: req.Origin, size: size, sha256: strings.ToLower(digest), attempt: attempt}
}

// Observation is what an attempt left behind: the remote object the provider
// reported (present only when the provider answered with an identity) and
// the pass, complete only after an attempt that ended cleanly with a
// complete pass. Constructed only by UploadObserved.
type Observation struct {
	remote RemoteObject
	pass   ObservedPass
}

// Remote is the object the provider reported for the attempt — a reference
// for reconciliation, NOT a proven identity (see the file doc).
func (o Observation) Remote() RemoteObject { return o.remote }

// Pass is the attempt's evidence; Complete() false when the attempt yielded none.
func (o Observation) Pass() ObservedPass { return o.pass }

// ProvenBody is one sequential pass over a source that has no prior digest
// and proves itself: each byte it delivers comes from a whole piece that
// hashed to the approved metainfo (the publicationpieces contract). The
// pass starts at byte zero and is never rewound; a restart is a new body.
//
// Origin is the identity of the admitted file the body serves, derived from
// the trusted admission — never from the request. Both flows compare it
// with the request's origin and refuse the body before anything is read or
// sent when they differ.
//
// Observed returns the SHA-256 (lowercase hex) observed over exactly size
// bytes and true ONLY when this body delivered exactly size bytes from byte
// zero THROUGH ITS OWN Read, all proven, with no terminal error — counted
// by the body at its boundary, so bytes drained by any other path never
// count. It also answers after Close, and however many times it is asked,
// from a state captured as the pass progressed. A body that delivers fewer
// or more bytes, fails, stalls, is cancelled or is closed short answers
// ("", false); there is no partial digest. The digest is computed by the
// body over the bytes it DELIVERED, never taken from the provider, and it
// attests nothing beyond them: what the receiver stored is not observed
// here.
//
// A resumable provider that resumes from an acknowledged offset RE-READS the
// acknowledged prefix from the body instead of re-sending it (the Drive
// adapter does); the prefix therefore still flows through the pass and is
// hashed, so the digest covers the whole file — including that prefix,
// which in this attempt was re-read, NOT re-sent. A provider that would skip
// the prefix WITHOUT reading it leaves the pass incomplete, and the attempt
// yields no evidence — unless the body is a ResumableBody and the provider
// asked it to resume (ResumableReader, observed_resume.go): the body then
// starts from a checkpoint of an earlier pass over the same origin and
// counts that prefix as delivered.
type ProvenBody interface {
	io.ReadCloser
	Origin() OriginIdentity
	Observed(size int64) (sha256 string, complete bool)
}

// ProvenStager supplies upload bodies read sequentially from a
// torrent_v1_pieces source. Implementations bind the node/path/asset/version
// tuple to one immutable, admitted source and reject any other binding
// before any I/O; the admitted source's identity is what the body's Origin
// reports. Each attempt has its own context; a body must observe its
// cancellation in blocking Reads. Source methods are sequential: Close is
// called once, only after any Read returns, and must finish promptly then.
// If a provider returns with a Read still active, UploadObserved seals the
// reader, cancels the attempt, and returns no evidence or retry without
// waiting. The active reader retains ownership of cleanup; ignoring
// cancellation can retain that read and the source's resources indefinitely.
type ProvenStager interface {
	OpenProvenBody(ctx context.Context, nodeID, sourcePath, assetID, assetVersion string) (ProvenBody, error)
}

// ReadGuard re-checks the principal's authorization immediately before each
// read of the body. It is the only hook between the provider and the body:
// it cannot transform, drop or add a byte, so what the provider reads is
// exactly what the body delivers at the boundary. Its error ends the read it
// refused; its supported classifications survive without the original cause.
// A blocking guard must observe cancellation of its context.
type ReadGuard interface {
	AuthorizeRead(ctx context.Context) error
}

// ReadGuardFunc adapts a function to ReadGuard.
type ReadGuardFunc func(ctx context.Context) error

func (f ReadGuardFunc) AuthorizeRead(ctx context.Context) error { return f(ctx) }

// ObservedRequest names one file of one intent to upload without a prior
// digest. Size is Origin.Length: the declared length of the file in the
// approved metainfo, fixed before any I/O. OwnerID and IntentID are what
// the caller declares; they are recorded in the evidence and verified
// against nothing here (see the file doc).
type ObservedRequest struct {
	OwnerID       int64
	IntentID      string
	NodeID        string
	SourcePath    string
	AssetID       string
	AssetVersion  string
	AccountID     string
	DestinationID string
	Key           string
	Origin        OriginIdentity
}

type sourceOwnerKey struct{}

// SourceOwner returns the owner of the observed request on this stager call.
// Both upload attempts and re-observations must check the same owner's sources.
func SourceOwner(ctx context.Context) int64 {
	owner, _ := ctx.Value(sourceOwnerKey{}).(int64)
	return owner
}

func (req ObservedRequest) openBody(ctx context.Context, stager ProvenStager) (ProvenBody, error) {
	ctx = context.WithValue(ctx, sourceOwnerKey{}, req.OwnerID)
	return stager.OpenProvenBody(ctx, req.NodeID, req.SourcePath, req.AssetID, req.AssetVersion)
}

func validObservedRequest(ctx context.Context, stager ProvenStager, req ObservedRequest) error {
	if ctx == nil || stager == nil || req.OwnerID < 0 || strings.TrimSpace(req.IntentID) == "" ||
		req.AccountID == "" || req.DestinationID == "" || req.Key == "" || !req.Origin.valid() {
		return ErrInvalid
	}
	return ctx.Err()
}

// refuseOtherOrigin fails closed before any byte is read or sent: the body
// must serve exactly the origin the request names. A body over another file
// — even one of the same size, correctly proven by ITS pieces — is another
// file, and its bytes must never be published under this request's identity.
func refuseOtherOrigin(body ProvenBody, want OriginIdentity) error {
	got := body.Origin()
	if got != want {
		return fmt.Errorf("%w: the body serves origin %+v, the request names %+v", ErrSourceMismatch, got, want)
	}
	return nil
}

// sourceFailure is an error projection, not a wrapper. It holds only fixed
// text and known safe sentinel identities. In particular it cannot expose
// source-specific concrete errors, paths or credentials through Unwrap/As.
type sourceFailure struct {
	kind    string
	classes []error
}

func (e *sourceFailure) Error() string { return "streaming body " + e.kind }
func (e *sourceFailure) Is(target error) bool {
	for _, class := range e.classes {
		if class == target {
			return true
		}
	}
	return false
}

func sanitizeSourceFailure(err error) error {
	if err == nil {
		return nil
	}
	if safe, ok := err.(*sourceFailure); ok {
		return safe
	}
	safe := &sourceFailure{kind: "failed"}
	for _, class := range [...]error{
		ErrUnauthorized, ErrAuthorizationRefused, context.Canceled, context.DeadlineExceeded,
		ErrInvalid, ErrSourceMismatch, ErrProtectedSource, ErrIncompleteStream, ErrStreamSource,
		io.EOF, io.ErrUnexpectedEOF, io.ErrClosedPipe, io.ErrNoProgress,
		publicationpieces.ErrInvalid, publicationpieces.ErrAdmission, publicationpieces.ErrPassClosed,
		publicationpieces.ErrPieceUnavailable, publicationpieces.ErrPieceMismatch,
		publicationsource.ErrAdmission, publicationsource.ErrClosed, publicationsource.ErrBusy,
		publicationsource.ErrStalled, publicationsource.ErrReadFailed, publicationsource.ErrRebuildExhausted,
		publicationsource.ErrInvalid, publicationsource.ErrStreamPolicy, publicationsource.ErrPiecesPolicy,
		publicationsource.ErrBinding, publicationsource.ErrBudget, publicationsource.ErrStorage,
		syscall.ENOSPC, syscall.EDQUOT,
	} {
		if errors.Is(err, class) {
			safe.classes = append(safe.classes, class)
		}
	}
	switch {
	case safe.Is(ErrUnauthorized):
		safe.kind = "refused"
	case safe.Is(context.Canceled):
		safe.kind = "canceled"
	case safe.Is(context.DeadlineExceeded):
		safe.kind = "exceeded its deadline"
	}
	return safe
}

// ErrObservedSourceUnsettled means the provider returned while the attempt's
// source was still being read (or issued overlapping Reads). No evidence or
// safe retry can be inferred. It says nothing about remote persistence.
var ErrObservedSourceUnsettled = errors.New("observed upload source did not settle")

// observedUploadReader owns the only provider-facing path to a sequential
// ProvenBody and its size limit. A provider may keep its reader after Upload
// returns (net/http can finish request-body reads asynchronously).
type observedUploadReader struct {
	ctx    context.Context
	cancel context.CancelFunc
	body   ProvenBody
	guard  ReadGuard

	mu                      sync.Mutex
	size                    int64 // the declared length; remaining starts here
	remaining               int64
	active, sealed, overlap bool
	readErr                 error // only sanitized classifications; first failure is terminal
}

func (r *observedUploadReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	switch {
	case r.sealed:
		r.mu.Unlock()
		return 0, ErrObservedSourceUnsettled
	case r.active:
		r.overlap = true
		r.mu.Unlock()
		return 0, ErrObservedSourceUnsettled
	case r.readErr != nil:
		err := r.readErr
		r.mu.Unlock()
		return 0, err
	case r.remaining == 0:
		r.mu.Unlock()
		return 0, io.EOF
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	r.active = true
	r.mu.Unlock()

	var n int
	var err error
	if r.guard != nil {
		err = r.guard.AuthorizeRead(r.ctx)
	}
	if err != nil {
		// Even a guard that returns io.EOF is refusing, not ending cleanly.
		err = sanitizeSourceFailure(err)
	} else {
		n, err = r.body.Read(p)
		if err != io.EOF {
			err = sanitizeSourceFailure(err)
		}
	}
	r.mu.Lock()
	r.active = false
	sealed := r.sealed
	if !sealed {
		r.remaining -= int64(n)
		if err != io.EOF && err != nil {
			r.readErr = err
		}
	}
	r.mu.Unlock()
	if sealed {
		// finish transferred cleanup to us. Read (including any guard) is
		// done touching the source, so Close is sequential even on a body
		// with no concurrent-method guarantees. Late bytes are not returned.
		_ = r.body.Close()
		return 0, ErrObservedSourceUnsettled
	}
	return n, err
}

// finish freezes the state and assigns Close to exactly one owner. The
// caller never waits for an active read (and cannot inspect that source).
func (r *observedUploadReader) finish() (active, overlap bool, readErr error) {
	r.mu.Lock()
	r.sealed = true
	active, overlap, readErr = r.active, r.overlap, r.readErr
	r.mu.Unlock()
	if active {
		r.cancel()
	}
	return
}

func uploadObservedAttempt(ctx context.Context, provider UploadProvider, stager ProvenStager, req ObservedRequest, guard ReadGuard, attempt int, mayRestart bool) (Observation, bool, error) {
	attemptCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	body, err := req.openBody(attemptCtx, stager)
	if err != nil {
		return Observation{}, false, sanitizeSourceFailure(err)
	}
	if body == nil {
		return Observation{}, false, ErrInvalid
	}
	if err := refuseOtherOrigin(body, req.Origin); err != nil {
		_ = body.Close()
		return Observation{}, false, err
	}
	size := req.Origin.Length
	r := &observedUploadReader{ctx: attemptCtx, cancel: cancel, body: body, guard: guard, size: size, remaining: size}
	remote, uploadErr := provider.Upload(attemptCtx, req.AccountID, req.DestinationID, req.Key, size, r)
	obs := Observation{remote: remote}
	active, overlap, readErr := r.finish()
	if active {
		return obs, false, errors.Join(uploadErr, ErrObservedSourceUnsettled, ctx.Err())
	}
	closeErr := sanitizeSourceFailure(body.Close())
	if overlap {
		return obs, false, errors.Join(uploadErr, ErrObservedSourceUnsettled, closeErr, ctx.Err())
	}

	// The provider's own decision is authoritative only on a clean source.
	// Keep it distinct from read, source and close verdicts, all vetoes.
	a := observedAttempt{ctx: ctx, req: req, attempt: attempt, size: size, body: body, obs: obs,
		uploadErr: uploadErr, readErr: readErr, closeErr: closeErr,
		reconciled: errors.Is(uploadErr, ErrCompletionReconciled)}
	if !a.reconciled {
		if src, ok := body.(sourceErrorer); ok {
			a.srcErr = sanitizeSourceFailure(src.SourceError())
		}
	}
	if uploadErr != nil {
		if a.restartable(mayRestart) {
			return Observation{}, true, nil
		}
		return obs, false, a.failure()
	}
	obs, err = a.success()
	return obs, false, err
}

// observedAttempt carries the verdicts of one settled upload attempt: the
// provider's result and the read, source and close verdicts of its body.
type observedAttempt struct {
	ctx        context.Context
	req        ObservedRequest
	attempt    int
	size       int64
	body       ProvenBody
	obs        Observation
	uploadErr  error
	readErr    error
	srcErr     error
	closeErr   error
	reconciled bool
}

// restartable reports whether a failed attempt may restart from byte zero:
// only a clean source, a live context and a provider asking for a restart.
func (a observedAttempt) restartable(mayRestart bool) bool {
	if !mayRestart || a.reconciled || a.readErr != nil || a.srcErr != nil || a.closeErr != nil || a.ctx.Err() != nil {
		return false
	}
	if errors.Is(a.uploadErr, ErrUnauthorized) || errors.Is(a.uploadErr, context.Canceled) || errors.Is(a.uploadErr, context.DeadlineExceeded) {
		return false
	}
	var restart RestartRequired
	return errors.As(a.uploadErr, &restart) && restart.RestartFromSource() && a.ctx.Err() == nil
}

// failure is the error of an attempt the provider failed.
func (a observedAttempt) failure() error {
	uploadErr := a.uploadErr
	if a.closeErr != nil {
		uploadErr = errors.Join(uploadErr, fmt.Errorf("%w: %w", ErrStreamSource, a.closeErr))
	}
	// A provider that already attests the source verdict (ErrStreamSource)
	// is relaying the failure of THIS body it witnessed itself — its
	// single-line, sanitized result is the verdict, and repeating it here
	// would join a second line and bury the provider's own classification.
	if errors.Is(uploadErr, ErrUnauthorized) || errors.Is(uploadErr, ErrStreamSource) {
		return uploadErr
	}
	switch {
	case a.srcErr != nil:
		uploadErr = errors.Join(uploadErr, fmt.Errorf("%w: %w", ErrStreamSource, a.srcErr))
	case a.readErr != nil:
		uploadErr = errors.Join(uploadErr, fmt.Errorf("%w: %w", ErrStreamSource, a.readErr))
	}
	return uploadErr
}

// success judges an attempt the provider answered with success: evidence is
// emitted only for a live context, a clean close and source, and a complete
// pass.
func (a observedAttempt) success() (Observation, error) {
	obs := a.obs
	if err := a.ctx.Err(); err != nil {
		return obs, err
	}
	if a.closeErr != nil {
		return obs, fmt.Errorf("%w: closed with a failure (%w) after the provider's success", ErrStreamSource, a.closeErr)
	}
	if a.srcErr != nil || a.readErr != nil {
		return obs, fmt.Errorf("%w: the source %w (remote object %q is left unproven)", ErrStreamSource, errors.Join(a.srcErr, a.readErr), obs.remote.ObjectID)
	}
	digest, complete := a.body.Observed(a.size)
	if !complete || !validDigest(EvidenceAlgorithmSHA256, digest) {
		return obs, fmt.Errorf("%w: the pass did not deliver exactly %d bytes; remote object %q is left for reconciliation", ErrIncompleteStream, a.size, obs.remote.ObjectID)
	}
	if err := a.ctx.Err(); err != nil {
		return obs, err
	}
	obs.pass = newPass(a.req, a.size, digest, a.attempt)
	return obs, nil
}

// guardedBody applies the ReadGuard before every read of the body and
// returns the body's bytes untouched: an internal type, so no caller can
// substitute a transforming reader for the body.
type guardedBody struct {
	ctx   context.Context
	body  ProvenBody
	guard ReadGuard
}

func (g *guardedBody) Read(p []byte) (int, error) {
	if err := g.guard.AuthorizeRead(g.ctx); err != nil {
		return 0, err
	}
	return g.body.Read(p)
}

func guarded(ctx context.Context, body ProvenBody, guard ReadGuard) io.Reader {
	if guard == nil {
		return body
	}
	return &guardedBody{ctx: ctx, body: body, guard: guard}
}

// UploadObserved uploads one ProvenBody per attempt through provider.Upload,
// bounded by Origin.Length bytes and by maxRestarts restarts from byte zero,
// and returns the evidence of the attempt whose pass completed — or an
// error and no evidence. Before the provider is called, on every attempt,
// the body's origin must equal the request's (ErrSourceMismatch, the body
// closed unread). guard, when non-nil, is consulted before each read.
//
// Evidence is emitted ONLY when all of these hold: the provider answered
// success; the context is still live; the body's Close succeeded; and the
// body's own pass is complete (Observed, with the declared size). A pass
// that is not complete behind a provider success is ErrIncompleteStream with
// the remote object (left for reconciliation); a body that failed on its own
// (sourceErrorer) is ErrStreamSource with its reason. A failed Close or a
// cancelled context after a complete pass yields the error and the remote
// reference, and NO pass: the evidence of an attempt that did not end
// cleanly is not reusable.
//
// A provider that reports ErrCompletionReconciled read nothing from the
// body: there is no pass to take — the body is not judged — and the remote
// is returned with the provider's error, without evidence. The caller
// reconciles it with ObservePass (a fresh complete pass); see the file doc
// for why that still is not a publication.
func UploadObserved(ctx context.Context, provider UploadProvider, stager ProvenStager, req ObservedRequest, guard ReadGuard, maxRestarts int) (Observation, error) {
	if provider == nil {
		return Observation{}, ErrInvalid
	}
	if err := validObservedRequest(ctx, stager, req); err != nil {
		return Observation{}, err
	}
	if maxRestarts < 0 {
		maxRestarts = 0
	}
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return Observation{}, err
		}
		obs, retry, err := uploadObservedAttempt(ctx, provider, stager, req, guard, attempt, attempt <= maxRestarts)
		if !retry {
			return obs, err
		}
	}
}

// ObservePass runs ONE complete pass over the source and returns its
// evidence, sending nothing: the way to reconcile a remote revision that a
// journal proved when no observed digest is durable for it — the source is
// re-read in full, and the digest of that pass is what a readback would be
// held to (by the caller; see the file doc). The body's origin must equal
// the request's before anything is read. guard, when non-nil, is consulted
// before each read. The pass has attempt 0: it is not an upload. A pass
// that fails, stops short, is cancelled or whose Close fails yields no
// evidence; nothing is retried.
func ObservePass(ctx context.Context, stager ProvenStager, req ObservedRequest, guard ReadGuard) (ObservedPass, error) {
	if err := validObservedRequest(ctx, stager, req); err != nil {
		return ObservedPass{}, err
	}
	body, err := req.openBody(ctx, stager)
	if err != nil {
		return ObservedPass{}, sanitizeSourceFailure(err)
	}
	if body == nil {
		return ObservedPass{}, ErrInvalid
	}
	if err := refuseOtherOrigin(body, req.Origin); err != nil {
		_ = body.Close()
		return ObservedPass{}, err
	}
	// size+1: a body that delivers MORE than the declared length is not the
	// file either, and must be refused rather than truncated into a proof.
	n, readErr := io.Copy(io.Discard, io.LimitReader(guarded(ctx, body, guard), req.Origin.Length+1))
	closeErr := body.Close()
	if err := ctx.Err(); err != nil {
		return ObservedPass{}, err
	}
	digest, complete := body.Observed(req.Origin.Length)
	if readErr == nil && n == req.Origin.Length && closeErr == nil && complete && validDigest(EvidenceAlgorithmSHA256, digest) {
		// Observed is the body's call: a cancellation may have landed inside
		// it, after the check above. Nothing leaves as evidence on a dead
		// context.
		if err := ctx.Err(); err != nil {
			return ObservedPass{}, err
		}
		return newPass(req, req.Origin.Length, digest, 0), nil
	}
	switch {
	case errors.Is(readErr, ErrUnauthorized):
		return ObservedPass{}, fmt.Errorf("%w: streaming body refused to read during the observation pass", ErrUnauthorized)
	case readErr != nil:
		// The read's own error, the guard's refusal included, under the
		// source's verdict: nothing is claimed about any remote object, and
		// none of the read's own text is published.
		return ObservedPass{}, fmt.Errorf("%w: observation pass read: %w", ErrStreamSource, sanitizeSourceFailure(readErr))
	case closeErr != nil:
		return ObservedPass{}, fmt.Errorf("%w: closed with a failure (%w) after the observation pass", ErrStreamSource, sanitizeSourceFailure(closeErr))
	}
	if src, ok := body.(sourceErrorer); ok {
		if srcErr := src.SourceError(); srcErr != nil {
			return ObservedPass{}, fmt.Errorf("%w: the source %w after the observation pass", ErrStreamSource, sanitizeSourceFailure(srcErr))
		}
	}
	return ObservedPass{}, fmt.Errorf("%w: the observation pass delivered %d of %d bytes", ErrIncompleteStream, n, req.Origin.Length)
}
