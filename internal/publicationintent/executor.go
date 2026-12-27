package publicationintent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationfence"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

var (
	ErrUnauthorized       = errors.New("publication principal is not authorized for destination")
	ErrProviderCapability = errors.New("provider lacks required publication guarantees")
	ErrSourceMismatch     = errors.New("staged source does not match immutable intent manifest")
	ErrUnsupportedDigest  = errors.New("executor requires SHA-256 source evidence")
	ErrResponseLost       = errors.New("provider response was lost after remote side effect")
	// ErrProtectedSource: the source torrent is private or of a protected
	// tracker, so it is never read from this node's own client. Terminal.
	ErrProtectedSource = errors.New("the source torrent is private or of a protected tracker")
	// ErrAuthorizationRefused is an Authorizer's DEFINITIVE refusal (no
	// grant, inactive principal, disabled destination). Authorizers wrap it
	// so callers can tell a refusal from an authorizer that could not answer
	// (an outage): both reach the caller under ErrUnauthorized, with the
	// authorizer's own error kept in the chain.
	ErrAuthorizationRefused = errors.New("publication authorizer refused the principal")
	// ErrAccountMismatch: the provider's authenticated account is not the
	// intent's destination account (the Drive adapter's checkAccount, or a
	// readback whose metadata names another account). Retrying under the
	// same credentials can never succeed, so the executor fails the intent
	// terminally instead of leaving the worker to back off forever (#350).
	ErrAccountMismatch = errors.New("provider authenticated account does not match the intent destination account")
)

// Capabilities are promises made by an adapter, not facts proven by this
// package. Production remains blocked until a real adapter's claims are tested.
type Capabilities struct {
	IdempotentCreateByKey bool
	ExactVersionRead      bool
}

// UploadProvider must scope idempotency lookup and create to the requested
// authenticated account/destination. Create must atomically deduplicate retries
// for one key; LookupByIdempotencyKey must recover a completed create after a
// lost response. These semantics are mandatory for executor use.
//
// Upload must consume at most `size` bytes of body (io.LimitReader(body, size)).
// The body is a validated immutable snapshot of the staged source, so a later
// mutation of the staging file cannot change the bytes sent.
//
// If the provider cannot continue from the body position it already consumed
// (for example an expired resumable session), Upload must return an error
// implementing RestartRequired instead of re-reading the partially consumed
// body; the executor then restarts once from byte zero of the same snapshot.
type UploadProvider interface {
	publicationverify.Provider
	Capabilities(context.Context, string) (Capabilities, error)
	LookupByIdempotencyKey(ctx context.Context, accountID, destinationID, key string) (RemoteObject, bool, error)
	Upload(ctx context.Context, accountID, destinationID, key string, size int64, body io.Reader) (RemoteObject, error)
}

// RestartRequired marks a provider error whose operation may be repeated from
// the start of the source with a fresh provider session.
type RestartRequired interface {
	RestartFromSource() bool
}

type Stager interface {
	// Open returns the exact local asset-version bytes read-only. Implementations
	// must enforce mount/user path resolution and preserve the staged source.
	Open(ctx context.Context, nodeID, sourcePath, assetID, assetVersion string) (io.ReadCloser, error)
}

// Authorization is the single binding every executor operation is checked
// against: the principal, the provider account that will hold the object and
// the logical destination. The adapter additionally binds the logical
// destination to its physical folder/drive in its persisted upload session.
type Authorization struct {
	PrincipalID   int64
	DestinationID string
	AccountID     string
}

// Authorizer rechecks the principal's current permission to publish to the
// logical destination through the provider account. It must not trust the
// intent's stored owner alone.
type Authorizer interface {
	Authorize(ctx context.Context, bind Authorization) error
}

type Executor struct {
	Store      *Store
	Provider   UploadProvider
	Stager     Stager
	Authorizer Authorizer
	// SourceGuard, when set, is asked after the Authorizer wherever an intent
	// is authorized (taking it from the queue, and before each step): may this
	// intent's SOURCE still be published by its owner. The Authorizer knows
	// the principal and the destination only. Its error is reported under
	// ErrUnauthorized like the Authorizer's: wrap ErrAuthorizationRefused for
	// a definitive refusal, anything else is "could not tell".
	SourceGuard func(ctx context.Context, in Intent) error
	LeaseTTL    time.Duration
	// Node is this process's live lease of its node identity. Execute refuses
	// an intent whose source is another node before any provider call, and
	// every leased write (the Drive upload journal included) is fenced on this
	// lease (migration 0019): a takeover of the node fences this executor's
	// commits even while its intent lease looks valid. Whoever renews Node
	// must do it early (≤ ttl/3): leased writes share-lock the node row, and a
	// node Renew held off past expiry fences every intent on the node at once.
	Node nodelease.Lease
	// SnapshotDir is where the validated immutable source snapshot is written
	// before any byte is uploaded. Empty means os.TempDir(). It must hold at
	// least ContentSize bytes per active publication; snapshots are removed when
	// the operation ends and never touch the staged source.
	SnapshotDir string
	// StreamStager, when non-nil, replaces the snapshot path for every intent:
	// bodies are streamed sequentially from the source (bounded local cache)
	// and the manifest digest is proven after the pass instead of before it.
	// Nil (the default) keeps the snapshot behaviour unchanged. A proven
	// mismatch after the bytes were sent is terminal and the remote object is
	// journaled before the intent fails.
	StreamStager StreamingStager
	// StreamRestarts bounds restarts from byte zero for streaming bodies
	// (RestartRequired). Zero means DefaultStreamRestarts. Ignored without
	// StreamStager.
	StreamRestarts int
	// ObservedStager, when non-nil together with ObservedDigests, enables the
	// torrent_v1_pieces observed cycle: bodies are proven sequential passes
	// (every byte out of a whole piece that hashed to the approved metainfo)
	// and the SHA-256 the body OBSERVED is what the attempt delivered. A
	// pieces intent with either half nil is refused before the claim and any
	// I/O (ErrVerificationBlocked) — the executor never guesses evidence.
	ObservedStager ProvenStager
	// ObservedDigests persists the observed evidence under the intent's live
	// lease (migration 0015). It must be non-nil whenever ObservedStager is:
	// an observed pass that is not journaled is not durable evidence.
	ObservedDigests *ObservedDigestStore
	// ObservedRestarts bounds restarts from byte zero for proven bodies
	// (RestartRequired). Zero means DefaultStreamRestarts.
	ObservedRestarts int
}

// streamRestarts returns the effective streaming restart budget.
func (e *Executor) streamRestarts() int {
	if e.StreamRestarts > 0 {
		return e.StreamRestarts
	}
	return DefaultStreamRestarts
}

// observedRestarts returns the effective restart budget for proven bodies.
func (e *Executor) observedRestarts() int {
	if e.ObservedRestarts > 0 {
		return e.ObservedRestarts
	}
	return DefaultStreamRestarts
}

// Execute is deliberately opt-in: constructing an Executor starts no worker.
// It requires a real principal on every invocation and never removes staged
// source data. Errors after an uncertain provider call leave a resumable intent.
//
// Every authorization denial returns Intent{} to the caller; the persisted
// journal is read separately by an authorized path.
func (e *Executor) Execute(ctx context.Context, principalID int64, intentID, workerID string) (result Intent, err error) {
	in, err := e.loadAuthorized(ctx, principalID, intentID, workerID)
	if err != nil {
		return Intent{}, err
	}
	if in.State == RemoteVerified {
		return in, nil
	}
	if in.State == Failed {
		return in, ErrInvalid
	}
	caps, err := e.preflight(ctx, in)
	if err != nil {
		return in, err
	}
	ttl := e.leaseTTL()
	claimed, err := e.Store.Claim(ctx, intentID, e.Node, workerID, ttl)
	if err != nil {
		return in, err
	}
	in = claimed
	// The lease covers the whole operation: the keeper confirms the lease with
	// an immediate renewal before any I/O, then renews it while provider calls
	// run, and cancels their context as soon as the lease is lost or taken over.
	bind := Authorization{PrincipalID: principalID, DestinationID: in.DestinationID, AccountID: in.TargetAccountID}
	keeper, err := startLeaseHeartbeat(ctx, e.Store, leaseFromIntent(in), ttl, func(opCtx context.Context) error {
		return e.Authorizer.Authorize(opCtx, bind)
	})
	if err != nil {
		return in, err
	}
	defer func() { result = e.finishExecute(keeper, intentID, result, err) }()

	// torrent_v1_pieces runs the observed cycle: upload → identity → the
	// journaled observed digest → the readback of the exact revision → the
	// durable observed verification, all under this lease; the intent ends at
	// remote_verified only through RecordObservedVerification, whose evidence
	// is derived from the journal, never from the caller.
	if in.EvidenceMode == EvidenceTorrentV1Pieces {
		result, err = e.executeObserved(keeper, principalID, in)
	} else {
		result, err = e.executeManifest(keeper, principalID, in, caps)
	}
	// An account mismatch can never succeed under the same credentials: fail
	// the intent terminally (under the live lease) instead of leaving it
	// resumable for the worker to back off on forever.
	if err != nil && keeper.err() == nil && isAccountMismatch(err) {
		if failed, failErr := e.failAccountMismatch(keeper, err); failErr == nil {
			return failed, err
		}
	}
	return result, err
}

// isAccountMismatch reports the terminal account classification, from either
// the provider contract above (upload-side checkAccount) or the readback
// verifier's own identity sentinel (metadata naming another account).
func isAccountMismatch(err error) bool {
	return errors.Is(err, ErrAccountMismatch) || errors.Is(err, publicationverify.ErrAccountMismatch)
}

// accountMismatchReason is the stored failure of an intent failed for an
// account mismatch: fixed text, so the journal never carries provider
// account identifiers beyond the intent's own target column.
const accountMismatchReason = "provider account mismatch: the authenticated account differs from the intent's destination account; re-authenticate with the destination account or retarget the publication"

func (e *Executor) failAccountMismatch(k *leaseKeeper, err error) (Intent, error) {
	failed, failErr := k.commit(func(l Lease) (Intent, error) { return e.Store.Fail(k.ctx, l, accountMismatchReason) })
	if failErr != nil {
		return Intent{}, fmt.Errorf("%w (failed to persist terminal state: %w)", err, failErr)
	}
	return failed, nil
}

func (e *Executor) authorize(ctx context.Context, principalID int64, in Intent) error {
	if principalID != in.OwnerID {
		return ErrUnauthorized
	}
	if err := e.Authorizer.Authorize(ctx, Authorization{PrincipalID: principalID, DestinationID: in.DestinationID, AccountID: in.TargetAccountID}); err != nil {
		return fmt.Errorf("%w: %w", ErrUnauthorized, err)
	}
	if e.SourceGuard != nil {
		if err := e.SourceGuard(ctx, in); err != nil {
			return fmt.Errorf("%w: %w", ErrUnauthorized, err)
		}
	}
	return ctx.Err()
}

// reconciliationOnly reports whether err is the provider's explicit
// reconciliation marker and NOTHING else: the marker alone, with any depth
// of linear, contextual wrapping (fmt.Errorf("...: %w") chains). Any error
// tree that carries another cause next to the marker — errors.Join (which
// StreamUpload uses for a failed Close), fmt.Errorf with two %w, or a wrap
// around such a combination — is preserved: an authorization refusal, a
// cancellation, a deadline or a transport failure reported with the marker is
// that failure, exactly as publishStream already decides before handing the
// result up. The caller can therefore neither commit RemoteCreated nor
// return an intent on the strength of a marker that arrived together with
// another cause.
//
// Refusal, cancellation and deadline are checked with errors.Is FIRST, so a
// wrapper that classifies itself through a custom Is is honoured even though
// the Unwrap walk below cannot see it; only then is the tree required to be
// the marker alone.
func reconciliationOnly(err error) bool {
	if err == nil || !errors.Is(err, ErrCompletionReconciled) {
		return false
	}
	if errors.Is(err, ErrUnauthorized) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return markerOnly(err)
}

// markerOnly walks the error tree: every leaf must be the marker itself. A
// wrapper that unwraps to nothing (nil, or an empty list) has no cause and is
// therefore a leaf carrying only its own message — it is accepted only when it
// IS the marker (identity or its own Is classification), never by virtue of
// being wrapper-shaped.
func markerOnly(err error) bool {
	if err == nil {
		return true
	}
	switch x := err.(type) {
	case interface{ Unwrap() []error }:
		if children := x.Unwrap(); len(children) > 0 {
			for _, child := range children {
				if !markerOnly(child) {
					return false
				}
			}
			return true
		}
	case interface{ Unwrap() error }:
		if inner := x.Unwrap(); inner != nil {
			return markerOnly(inner)
		}
	}
	return errors.Is(err, ErrCompletionReconciled)
}

func providerOperationKey(in Intent) string { return "publication-intent:" + in.ID }

// authorizerReadGuard is the ReadGuard the executor installs between the
// provider and a proven body: it re-checks the principal before every read
// and cannot transform, drop or add a byte. Its refusal keeps
// ErrUnauthorized's classification so the attempt ends without evidence, as
// every unclean attempt does.
type authorizerReadGuard struct {
	authorizer Authorizer
	bind       Authorization
}

func (g authorizerReadGuard) AuthorizeRead(ctx context.Context) error {
	if err := g.authorizer.Authorize(ctx, g.bind); err != nil {
		return fmt.Errorf("%w: %w", ErrUnauthorized, err)
	}
	return ctx.Err()
}

// publish validates an immutable snapshot of the staged source against the
// manifest (size and SHA-256, EOF proven) BEFORE the provider is allowed to
// read anything, and uploads from that same snapshot. A proven mismatch is
// terminal; an authorization denial is not evidence of a changed source and
// leaves the intent resumable.
func (e *Executor) publish(k *leaseKeeper, principalID int64, in Intent) (RemoteObject, error) {
	if e.StreamStager != nil {
		return e.publishStream(k, principalID, in)
	}
	snapshot, err := e.validatedSnapshot(k, principalID, in)
	if err != nil {
		return RemoteObject{}, err
	}
	defer snapshot.close()
	bind := Authorization{PrincipalID: principalID, DestinationID: in.DestinationID, AccountID: in.TargetAccountID}
	const maxStarts = 2
	for attempt := 1; ; attempt++ {
		body, err := snapshot.reader()
		if err != nil {
			return RemoteObject{}, err
		}
		remote, err := e.Provider.Upload(withPlacement(k.fenced(), in), in.TargetAccountID, in.DestinationID, providerOperationKey(in), in.ContentSize, io.LimitReader(authorizedReadCloser{ctx: k.fenced(), reader: body, authorizer: e.Authorizer, bind: bind}, in.ContentSize))
		if err == nil {
			return remote, nil
		}
		if errors.Is(err, ErrCompletionReconciled) {
			// Documented 409 for a file whose revision is journaled: the
			// provider read nothing from the snapshot. Hand the explicit
			// reconciliation (with the remote) to the caller; it is not a
			// restart and the snapshot stays validated and untouched.
			return remote, k.cause(err)
		}
		var restart RestartRequired
		if attempt < maxStarts && errors.As(err, &restart) && restart.RestartFromSource() && k.err() == nil && !errors.Is(err, ErrUnauthorized) {
			// The provider lost its session after consuming body bytes. Only a
			// restart from byte zero of the same validated snapshot is safe;
			// re-reading a partially consumed body would send the wrong bytes.
			continue
		}
		return RemoteObject{}, k.cause(err)
	}
}

// validatedSnapshot opens the staged source and captures an immutable
// snapshot proven against the manifest. A proven mismatch is terminal; an
// authorization denial, a cancellation or a deadline leaves the intent
// resumable.
func (e *Executor) validatedSnapshot(k *leaseKeeper, principalID int64, in Intent) (*sourceSnapshot, error) {
	source, openErr := e.Stager.Open(k.fenced(), in.SourceNodeID, in.SourcePath, in.AssetID, in.AssetVersion)
	if openErr != nil {
		return nil, k.cause(openErr)
	}
	snapshot, snapErr := captureSnapshot(e.SnapshotDir, authorizedReadCloser{ctx: k.fenced(), reader: source, authorizer: e.Authorizer, bind: Authorization{PrincipalID: principalID, DestinationID: in.DestinationID, AccountID: in.TargetAccountID}}, in.ContentSize, in.ContentDigest)
	closeErr := source.Close()
	if snapErr == nil {
		return snapshot, nil
	}
	if errors.Is(snapErr, ErrUnauthorized) || errors.Is(snapErr, context.Canceled) || errors.Is(snapErr, context.DeadlineExceeded) {
		return nil, k.cause(snapErr)
	}
	if !errors.Is(snapErr, ErrSourceMismatch) {
		return nil, fmt.Errorf("read staged source: %w (close: %v)", snapErr, closeErr)
	}
	if _, failErr := k.commit(func(l Lease) (Intent, error) { return e.Store.Fail(k.ctx, l, sourceMismatchReason) }); failErr != nil {
		return nil, fmt.Errorf("%w (failed to persist terminal state: %w)", ErrSourceMismatch, failErr)
	}
	return nil, ErrSourceMismatch
}

// publishStream uploads through StreamingStager bodies.The source is proven
// against the manifest only after the bytes were sent: a disagreement is
// terminal, and the remote object the provider created is journaled first so
// reconciliation can find it (nothing is ever deleted here). An authorization
// denial or a source/transport failure leaves the intent resumable.
//
// A RECONCILED completion (ErrCompletionReconciled) is a different result:
// the provider did not read the body, so there is no pass to judge. It is
// journaled as the remote identity only with a pinned version and is then
// held to the exact-version readback every RemoteCreated intent goes through;
// the current head is never looked up in its place. Without a pinned version
// the evidence is inconclusive and the intent stays publishing — neither
// failed nor published.
func (e *Executor) publishStream(k *leaseKeeper, principalID int64, in Intent) (RemoteObject, error) {
	bind := Authorization{PrincipalID: principalID, DestinationID: in.DestinationID, AccountID: in.TargetAccountID}
	authorize := func(body io.Reader) io.Reader {
		return authorizedReadCloser{ctx: k.fenced(), reader: body, authorizer: e.Authorizer, bind: bind}
	}
	req := StreamRequest{NodeID: in.SourceNodeID, SourcePath: in.SourcePath, AssetID: in.AssetID, AssetVersion: in.AssetVersion,
		AccountID: in.TargetAccountID, DestinationID: in.DestinationID, Key: providerOperationKey(in), Size: in.ContentSize, Digest: in.ContentDigest}
	remote, err := StreamUpload(k.fenced(), e.Provider, e.StreamStager, req, authorize, e.streamRestarts())
	if err == nil || k.err() != nil || errors.Is(err, ErrUnauthorized) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return remote, k.cause(err)
	}
	if errors.Is(err, ErrCompletionReconciled) {
		// Not a pass over the source and not a disagreement: hand the explicit
		// reconciliation (remote and marker) to the caller, which owns the
		// identity/version validation, the authorization re-check, the
		// RemoteCreated transition and the exact-version readback.
		return remote, k.cause(err)
	}
	if !errors.Is(err, ErrSourceMismatch) && !errors.Is(err, ErrIncompleteStream) {
		return remote, k.cause(err)
	}
	if remote.AccountID != "" && remote.ObjectID != "" {
		if _, recErr := k.commit(func(l Lease) (Intent, error) { return e.Store.RecordRemoteCreated(k.ctx, l, remote) }); recErr != nil {
			return remote, recErr
		}
	}
	reason := terminalSourceReason(err)
	if _, failErr := k.commit(func(l Lease) (Intent, error) { return e.Store.Fail(k.ctx, l, reason) }); failErr != nil {
		return remote, fmt.Errorf("%w (failed to persist terminal state: %w)", err, failErr)
	}
	return remote, err
}

// leaseKeeper owns the operation context. Store commits and lease renewals are
// serialized through it, so every commit uses the current renewed revision and
// a renewal can never race a commit's CAS.
type leaseKeeper struct {
	store *Store
	ttl   time.Duration
	ctx   context.Context
	// op serializes renewals with commits; mu guards lease/err.
	op       sync.Mutex
	mu       sync.Mutex
	lease    Lease
	leaseErr error

	cancel context.CancelFunc
	stopCh chan struct{}
	done   chan struct{}
	// effectAuth re-validates the principal before a provider side effect; it
	// is installed on every context handed to the provider (fenced).
	effectAuth func(context.Context) error
	// deadline is the LOCAL end of the lease: the start of the last confirmed
	// renewal + ttl (the database's expiry, set later by that renewal, can
	// only follow it). watch fails the keeper at the deadline, independently
	// of a renewal still blocked (or waiting behind a commit): the provider
	// cannot check a fencing token, so this is the fence on its effects.
	// It assumes this host's monotonic clock runs with the database's: a
	// host suspended or paused (the monotonic clock stops) wakes with a
	// deadline later than the real expiry.
	deadline time.Time
	watch    *time.Timer
}

// errLocalDeadline: no renewal was confirmed before the local deadline.
var errLocalDeadline = fmt.Errorf("publication lease: no renewal confirmed before the local deadline: %w", ErrLeaseLost)

// startLeaseHeartbeat renews the lease once synchronously (proving it is still
// valid right before I/O) and then keeps renewing it until stop.
func startLeaseHeartbeat(ctx context.Context, store *Store, lease Lease, ttl time.Duration, bind func(context.Context) error) (*leaseKeeper, error) {
	opCtx, cancel := context.WithCancel(ctx)
	k := &leaseKeeper{store: store, ttl: ttl, ctx: opCtx, lease: lease, cancel: cancel, stopCh: make(chan struct{}), done: make(chan struct{}), effectAuth: bind}
	if err := k.renewOnce(ctx); err != nil {
		cancel()
		return k, err
	}
	go k.run()
	return k, nil
}

// renewalFailure classifies a failed renewal. Past the local deadline the
// lease is lost whatever the renewal said, and the renewal's own error stays
// in the chain: a node fence (ErrNodeLeaseLost) must keep reading as
// nodelease.ErrLeaseLost, so the worker stops instead of skipping the
// intent. Before the deadline the renewal's error is the cause.
func renewalFailure(err error, pastDeadline bool) error {
	if pastDeadline {
		return fmt.Errorf("%w (%w)", errLocalDeadline, err)
	}
	return fmt.Errorf("publication lease renewal failed: %w", err)
}

func (k *leaseKeeper) renewOnce(ctx context.Context) error {
	k.op.Lock()
	defer k.op.Unlock()
	k.mu.Lock()
	lease, err := k.lease, k.leaseErr
	k.mu.Unlock()
	if err != nil {
		return err
	}
	start := time.Now()
	k.mu.Lock()
	deadline := k.deadline
	k.mu.Unlock()
	if deadline.IsZero() {
		deadline = start.Add(k.ttl) // the first renewal: bounded by one TTL
	}
	renewCtx, cancel := context.WithDeadline(ctx, deadline)
	renewed, err := k.store.Renew(renewCtx, lease, k.ttl)
	cancel()
	if err != nil {
		err = renewalFailure(err, !time.Now().Before(deadline))
		k.fail(err)
		return err
	}
	k.mu.Lock()
	k.lease = renewed
	k.deadline = start.Add(k.ttl)
	if k.watch == nil {
		k.watch = time.AfterFunc(time.Until(k.deadline), k.expire)
	} else {
		k.watch.Reset(time.Until(k.deadline))
	}
	k.mu.Unlock()
	return nil
}

// expire fails the keeper once the local deadline has passed (a re-armed
// timer that fires early, racing a renewal, finds a later deadline and
// does nothing — the check only matters in that microsecond race).
// Renewals are also bounded by the deadline, which the watchdog makes
// redundant after the first renewal.
func (k *leaseKeeper) expire() {
	k.mu.Lock()
	passed := !time.Now().Before(k.deadline)
	k.mu.Unlock()
	if passed {
		k.fail(errLocalDeadline)
	}
}

func (k *leaseKeeper) run() {
	defer close(k.done)
	interval := k.ttl / 3
	if interval < 250*time.Millisecond {
		interval = 250 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-k.stopCh:
			return
		case <-k.ctx.Done():
			return
		case <-ticker.C:
			if k.renewOnce(k.ctx) != nil {
				return
			}
		}
	}
}

// fail records the first failure and ends the effects: a later failure,
// such as the cancelled renewal the deadline caused, never replaces it.
func (k *leaseKeeper) fail(err error) {
	k.mu.Lock()
	if k.leaseErr == nil {
		k.leaseErr = err
	}
	k.mu.Unlock()
	k.cancel()
}

func (k *leaseKeeper) current() (Lease, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.lease, k.leaseErr
}

// fenced returns the operation context carrying the lease fencing token. Once
// the lease is lost it is canceled, so provider calls fail immediately.
func (k *leaseKeeper) fenced() context.Context {
	k.mu.Lock()
	token, check := k.lease.FencingToken, k.effectAuth
	k.mu.Unlock()
	ctx := publicationfence.WithToken(k.ctx, token)
	if check != nil {
		ctx = WithEffectAuthorization(ctx, check)
	}
	return ctx
}

func (k *leaseKeeper) err() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.leaseErr
}

// cause prefers the lease failure over the provider error it caused.
func (k *leaseKeeper) cause(err error) error {
	if kErr := k.err(); kErr != nil && !errors.Is(err, ErrUnauthorized) {
		return kErr
	}
	return err
}

// commit runs a leased store update serialized with renewals and rebinds the
// lease to the returned revision.
func (k *leaseKeeper) commit(fn func(Lease) (Intent, error)) (Intent, error) {
	k.op.Lock()
	defer k.op.Unlock()
	lease, err := k.current()
	if err != nil {
		return Intent{}, err
	}
	in, err := fn(lease)
	if err != nil {
		if errors.Is(err, ErrLeaseLost) {
			k.fail(err)
		}
		// A commit cut off by the lost lease (the deadline cancelled it)
		// reports the loss, not the cancellation it caused.
		return in, k.cause(err)
	}
	k.mu.Lock()
	k.lease = leaseFromIntent(in)
	k.mu.Unlock()
	return in, nil
}

// commitLease runs a store update that returns the REFRESHED lease directly
// (the observed-digest journal's Record advances the revision and hands back
// the next lease instead of an Intent) and rebinds the keeper to it. Like
// commit, it is serialized with renewals: a renewal can never race the
// journal's CAS, and a worker that lost its lease can write nothing.
func (k *leaseKeeper) commitLease(fn func(Lease) (Lease, error)) error {
	k.op.Lock()
	defer k.op.Unlock()
	lease, err := k.current()
	if err != nil {
		return err
	}
	next, err := fn(lease)
	if err != nil {
		if errors.Is(err, ErrLeaseLost) {
			k.fail(err)
		}
		return k.cause(err)
	}
	k.mu.Lock()
	k.lease = next
	k.mu.Unlock()
	return nil
}

// stop ends the heartbeat and returns the final lease (for Release).
func (k *leaseKeeper) stop() (Lease, error) {
	close(k.stopCh)
	<-k.done
	k.mu.Lock()
	if k.watch != nil {
		k.watch.Stop()
	}
	k.mu.Unlock()
	k.cancel()
	return k.current()
}

// readbackMismatchReason is the stored failure of an intent whose exact
// pinned revision holds other bytes than the evidence: fixed text, so the
// journal never carries what the provider served.
const readbackMismatchReason = "readback of the pinned revision does not match the expected content"

// sourceMismatchReason and incompleteStreamReason are the stored failures of
// the two terminal source verdicts. Fixed text: the error that carried the
// verdict may be the sanitized source projection ("streaming body failed"),
// or name an origin, a staging path or the provider's object id — none of
// which belongs in the journal (the remote identity, when known, is
// journaled on its own columns).
const (
	sourceMismatchReason = "source mismatch: the staged source does not match the intent's immutable source"
	// ProtectedSourceReason is the fixed reason stored for a refused local publication.
	ProtectedSourceReason  = "private tracker: a finished download from a private tracker is not published to Drive, because reading it would count as false upload on the tracker"
	incompleteStreamReason = "incomplete stream: the source pass did not deliver exactly the declared size; the remote object is left for reconciliation"
)

// terminalSourceReason maps a terminal source verdict to its fixed reason; a
// mismatch outranks an incomplete pass reported with it.
func terminalSourceReason(err error) string {
	if errors.Is(err, ErrProtectedSource) {
		return ProtectedSourceReason
	}
	if errors.Is(err, ErrSourceMismatch) {
		return sourceMismatchReason
	}
	return incompleteStreamReason
}

// failReobservation classifies a failed re-observation pass of a
// remote_created intent. A PROVEN source mismatch or a protected source is
// terminal, exactly as on the upload path: the intent fails with the fixed reason and its remote
// identity stays journaled for reconciliation (nothing is deleted). A lost
// lease, a refusal, a cancellation or a deadline — even reported next to the
// mismatch — and every other failure stay resumable.
func (e *Executor) failReobservation(k *leaseKeeper, err error) error {
	terminal := errors.Is(err, ErrSourceMismatch) || errors.Is(err, ErrProtectedSource)
	if k.err() != nil || !terminal || errors.Is(err, ErrUnauthorized) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return k.cause(err)
	}
	reason := terminalSourceReason(err)
	if _, failErr := k.commit(func(l Lease) (Intent, error) { return e.Store.Fail(k.ctx, l, reason) }); failErr != nil {
		return fmt.Errorf("%w (failed to persist terminal state: %w)", err, failErr)
	}
	return err
}

// NodeLease is the node lease the executor claims and fences with (the zero
// Lease for a nil Executor).
func (e *Executor) NodeLease() nodelease.Lease {
	if e == nil {
		return nodelease.Lease{}
	}
	return e.Node
}

// failReadback classifies a failed readback. Bytes that hash to another
// digest at the exact pinned revision are terminal: that revision is
// immutable, so every retry would download the whole object to disagree
// again. The intent fails with a fixed reason; its remote identity stays
// journaled for reconciliation and nothing is deleted. Anything else (a
// metadata or version disagreement, a transport error, a lost lease) leaves
// the intent remote_created and resumable.
func (e *Executor) failReadback(k *leaseKeeper, in Intent, err error) (Intent, error) {
	if k.err() != nil || !errors.Is(err, publicationverify.ErrDigestMismatch) {
		return in, k.cause(err)
	}
	failed, failErr := k.commit(func(l Lease) (Intent, error) { return e.Store.Fail(k.ctx, l, readbackMismatchReason) })
	if failErr != nil {
		return in, fmt.Errorf("%w (failed to persist terminal state: %w)", err, failErr)
	}
	return failed, err
}

// checkNode refuses, before any provider call, an executor without a
// well-formed node lease or an intent whose bytes live on another node. Claim
// re-checks both (and liveness) in the database.
func (e *Executor) checkNode(in Intent) error {
	if !e.Node.Valid() {
		return ErrInvalid
	}
	if in.SourceNodeID != e.Node.NodeID {
		return ErrNodeMismatch
	}
	return nil
}

func leaseFromIntent(in Intent) Lease {
	if in.Lease == nil {
		return Lease{}
	}
	return *in.Lease
}

// sourceSnapshot is a private, validated copy of the staged bytes.
type sourceSnapshot struct {
	file *os.File
}

func (s *sourceSnapshot) reader() (io.Reader, error) {
	if _, err := s.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return s.file, nil
}

func (s *sourceSnapshot) close() {
	name := s.file.Name()
	_ = s.file.Close()
	_ = os.Remove(name)
}

// captureSnapshot copies at most size+1 bytes of the staged source into a
// private 0600 temp file while hashing them. It returns ErrSourceMismatch only
// for a proven disagreement (size or digest) with the immutable manifest; read
// errors (including authorization denials) are returned as is. Nothing is
// uploaded until this succeeds.
func captureSnapshot(dir string, r io.Reader, size int64, digest string) (*sourceSnapshot, error) {
	if r == nil || size < 0 || size == math.MaxInt64 {
		return nil, ErrSourceMismatch
	}
	f, err := os.CreateTemp(dir, "jackui-publication-snapshot-*.bin")
	if err != nil {
		return nil, err
	}
	snapshot := &sourceSnapshot{file: f}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, size+1))
	if copyErr != nil {
		snapshot.close()
		return nil, copyErr
	}
	if n != size || !digestMatches(h, size, digest) {
		snapshot.close()
		return nil, ErrSourceMismatch
	}
	return snapshot, nil
}

func digestMatches(h hash.Hash, size int64, digest string) bool {
	return hex.EncodeToString(h.Sum(nil)) == strings.ToLower(digest)
}

type authorizedReadCloser struct {
	ctx        context.Context
	reader     io.Reader
	authorizer Authorizer
	bind       Authorization
}

func (r authorizedReadCloser) Close() error {
	if c, ok := r.reader.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

func (r authorizedReadCloser) Read(p []byte) (int, error) {
	if err := r.authorizer.Authorize(r.ctx, r.bind); err != nil {
		return 0, fmt.Errorf("%w: %w", ErrUnauthorized, err)
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

type authorizedVerifier struct {
	principalID int64
	intent      Intent
	authorizer  Authorizer
	provider    publicationverify.Provider
}

func (v authorizedVerifier) bind() Authorization {
	return Authorization{PrincipalID: v.principalID, DestinationID: v.intent.DestinationID, AccountID: v.intent.TargetAccountID}
}

func (v authorizedVerifier) Lookup(ctx context.Context, accountID, objectID string) (publicationverify.Metadata, error) {
	if err := v.authorizer.Authorize(ctx, v.bind()); err != nil {
		return publicationverify.Metadata{}, fmt.Errorf("%w: %w", ErrUnauthorized, err)
	}
	if v.intent.Remote == nil || accountID != v.intent.TargetAccountID || objectID != v.intent.Remote.ObjectID {
		return publicationverify.Metadata{}, ErrVerificationBlocked
	}
	return v.provider.Lookup(ctx, accountID, objectID)
}
func (v authorizedVerifier) OpenVersion(ctx context.Context, accountID, objectID, version string) (io.ReadCloser, error) {
	if err := v.authorizer.Authorize(ctx, v.bind()); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnauthorized, err)
	}
	if accountID != v.intent.TargetAccountID || v.intent.Remote == nil || objectID != v.intent.Remote.ObjectID || version != v.intent.Remote.Version {
		return nil, ErrVerificationBlocked
	}
	body, err := v.provider.OpenVersion(ctx, accountID, objectID, version)
	if err != nil {
		return nil, err
	}
	return authorizedReadCloser{ctx: ctx, reader: body, authorizer: v.authorizer, bind: v.bind()}, nil
}
