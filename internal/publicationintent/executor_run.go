package publicationintent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// loadAuthorized reads the intent and checks the principal against it. Every
// refusal here returns Intent{} to the caller of Execute.
func (e *Executor) loadAuthorized(ctx context.Context, principalID int64, intentID, workerID string) (Intent, error) {
	if e == nil || e.Store == nil || e.Provider == nil || e.Stager == nil || e.Authorizer == nil || ctx == nil || intentID == "" || workerID == "" {
		return Intent{}, ErrInvalid
	}
	in, err := e.Store.Get(ctx, intentID)
	if err != nil {
		return Intent{}, err
	}
	if in.OwnerID != principalID {
		return Intent{}, ErrUnauthorized
	}
	if err = e.authorize(ctx, principalID, in); err != nil {
		return Intent{}, err
	}
	return in, nil
}

// preflight runs every check that must pass before the claim: the node, the
// digest algorithm, the evidence executor and the provider's capabilities.
func (e *Executor) preflight(ctx context.Context, in Intent) (Capabilities, error) {
	// After authorization (a denied principal gets Intent{}, not a node
	// error) and the terminal reads, but before any provider call.
	if err := e.checkNode(in); err != nil {
		return Capabilities{}, err
	}
	// publicationverify currently proves a full SHA-256 read of an exact
	// provider version. Do not upload content for which this verifier cannot
	// produce the required evidence.
	if in.DigestAlgorithm != "sha256" {
		return Capabilities{}, ErrUnsupportedDigest
	}
	// Observed-evidence execution runs the pieces cycle ONLY when the
	// executor was built for it (proven stager AND journal store). Running
	// the manifest rule on a pieces intent would hash the staged source
	// against the METAINFO digest (an admission artifact) and terminally fail
	// the intent, and on the streaming path the bytes would reach the
	// provider before the mismatch surfaced — so half a pieces executor is
	// refused exactly like no pieces executor, before the claim, before any
	// provider call, before any byte is read or sent.
	if in.EvidenceMode == EvidenceTorrentV1Pieces && (e.ObservedStager == nil || e.ObservedDigests == nil) {
		return Capabilities{}, ErrVerificationBlocked
	}
	caps, err := e.Provider.Capabilities(ctx, in.TargetAccountID)
	if err != nil {
		return Capabilities{}, err
	}
	if !caps.ExactVersionRead || (in.State == Staged && !caps.IdempotentCreateByKey) {
		return Capabilities{}, ErrProviderCapability
	}
	return caps, nil
}

// leaseTTL returns the effective intent lease TTL.
func (e *Executor) leaseTTL() time.Duration {
	if e.LeaseTTL == 0 {
		return 45 * time.Second
	}
	return e.LeaseTTL
}

// finishExecute stops the keeper, releases the lease and decides what Execute
// returns: Intent{} on an authorization denial, otherwise the latest persisted
// intent when it can be read, otherwise result unchanged.
func (e *Executor) finishExecute(keeper *leaseKeeper, intentID string, result Intent, err error) Intent {
	lease, _ := keeper.stop()
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = e.Store.Release(cleanupCtx, lease)
	if errors.Is(err, ErrUnauthorized) {
		return Intent{}
	}
	if latest, getErr := e.Store.Get(cleanupCtx, intentID); getErr == nil {
		return latest
	}
	return result
}

// executeManifest runs the manifest (exact-version full read) cycle under k's
// lease: publish or recover the remote, pin its revision, read it back in
// full and record the verification.
func (e *Executor) executeManifest(k *leaseKeeper, principalID int64, in Intent, caps Capabilities) (Intent, error) {
	in, err := e.startPublishingIfStaged(k, in)
	if err != nil {
		return in, err
	}
	if in.State == Publishing {
		in, err = e.publishManifestRemote(k, principalID, in, caps)
		if err != nil {
			return in, err
		}
	}
	in, err = e.requirePinnedRemote(k, principalID, in, false)
	if err != nil {
		return in, err
	}
	verifier := authorizedVerifier{principalID: principalID, intent: in, authorizer: e.Authorizer, provider: e.Provider}
	expected := publicationverify.Expectation{AccountID: in.TargetAccountID, ObjectID: in.Remote.ObjectID, Version: in.Remote.Version, Size: in.ContentSize, SHA256: in.ContentDigest}
	verified, err := publicationverify.Verify(k.fenced(), verifier, expected)
	if err != nil {
		return e.failReadback(k, in, err)
	}
	if verified.AccountID != in.TargetAccountID || verified.ObjectID != in.Remote.ObjectID || verified.Version != in.Remote.Version || verified.Size != in.ContentSize {
		return in, ErrVerificationBlocked
	}
	proof := Verification{Method: EvidenceExactVersionFullRead, Algorithm: "sha256", Digest: verified.SHA256, VerifiedAt: time.Now().UTC()}
	in, err = k.commit(func(l Lease) (Intent, error) { return e.Store.RecordVerification(k.ctx, l, proof) })
	if err != nil {
		return in, err
	}
	return in, nil
}

// startPublishingIfStaged moves a staged intent to publishing under k's lease.
func (e *Executor) startPublishingIfStaged(k *leaseKeeper, in Intent) (Intent, error) {
	if in.State != Staged {
		return in, nil
	}
	return k.commit(func(l Lease) (Intent, error) { return e.Store.StartPublishing(k.ctx, l) })
}

// publishManifestRemote recovers the remote by idempotency key or creates it,
// then commits its identity.
func (e *Executor) publishManifestRemote(k *leaseKeeper, principalID int64, in Intent, caps Capabilities) (Intent, error) {
	if err := e.authorize(k.ctx, principalID, in); err != nil {
		return in, err
	}
	remote, found, lookupErr := e.Provider.LookupByIdempotencyKey(k.fenced(), in.TargetAccountID, in.DestinationID, providerOperationKey(in))
	if lookupErr != nil {
		return in, k.cause(lookupErr)
	}
	if !found {
		var err error
		if remote, err = e.createManifestRemote(k, principalID, in, caps); err != nil {
			return in, err
		}
	}
	return e.commitRemoteIdentity(k, principalID, in, remote)
}

// createManifestRemote uploads the source. A reconciled completion is
// accepted only with identity AND a pinned version.
func (e *Executor) createManifestRemote(k *leaseKeeper, principalID int64, in Intent, caps Capabilities) (RemoteObject, error) {
	if !caps.IdempotentCreateByKey {
		return RemoteObject{}, ErrProviderCapability
	}
	if err := e.authorize(k.ctx, principalID, in); err != nil {
		return RemoteObject{}, err
	}
	remote, err := e.publish(k, principalID, in)
	if reconciliationOnly(err) {
		// The provider read nothing from the body (completed-session
		// probe or documented 409) and reports an explicit reconciliation
		// for snapshot and streaming sources alike. It is accepted only
		// with identity AND a pinned version: an absent version would be
		// resolved from the current head below, which a reconciliation
		// must never do.
		if !pinnedReconciliation(in, remote) {
			return remote, fmt.Errorf("%w: no pinned version for the remote object; left for reconciliation", err)
		}
		err = nil
	}
	return remote, err
}

// pinnedReconciliation reports whether a reconciled remote carries the
// intent's account, an object id and a pinned version.
func pinnedReconciliation(in Intent, remote RemoteObject) bool {
	return remote.AccountID == in.TargetAccountID && strings.TrimSpace(remote.ObjectID) != "" && strings.TrimSpace(remote.Version) != ""
}

// commitRemoteIdentity is the one common path for a remote the provider
// created now, reconciled now, or found by the lookup: identity, then
// authorization (the lookup may have run entirely without a provider-side
// check, e.g. with an already retained revision), then the commit that
// persists the remote identity (including the revision the adapter captured
// for the bytes it created) before anything else.
func (e *Executor) commitRemoteIdentity(k *leaseKeeper, principalID int64, in Intent, remote RemoteObject) (Intent, error) {
	if remote.AccountID != in.TargetAccountID || strings.TrimSpace(remote.ObjectID) == "" {
		return in, ErrProviderCapability
	}
	if err := e.authorize(k.ctx, principalID, in); err != nil {
		return in, err
	}
	return k.commit(func(l Lease) (Intent, error) { return e.Store.RecordRemoteCreated(k.ctx, l, remote) })
}

// requirePinnedRemote requires a remote_created intent with a remote identity
// and pins its revision from the provider's metadata when none was captured.
// lookupByTarget selects the account the metadata lookup uses: the intent's
// target account (observed cycle) or the recorded remote's (manifest cycle).
func (e *Executor) requirePinnedRemote(k *leaseKeeper, principalID int64, in Intent, lookupByTarget bool) (Intent, error) {
	if in.State != RemoteCreated {
		return in, ErrInvalid
	}
	if err := e.authorize(k.ctx, principalID, in); err != nil {
		return in, err
	}
	if in.Remote == nil {
		return in, ErrVerificationBlocked
	}
	if in.Remote.Version != "" {
		return in, nil
	}
	accountID := in.Remote.AccountID
	if lookupByTarget {
		accountID = in.TargetAccountID
	}
	metadata, lookupErr := e.Provider.Lookup(k.fenced(), accountID, in.Remote.ObjectID)
	if lookupErr != nil {
		return in, k.cause(lookupErr)
	}
	if metadata.AccountID != in.TargetAccountID || metadata.ObjectID != in.Remote.ObjectID || metadata.Version == "" || metadata.Size != in.ContentSize {
		return in, ErrVerificationBlocked
	}
	return k.commit(func(l Lease) (Intent, error) {
		return e.Store.RecordRemoteCreated(k.ctx, l, RemoteObject{AccountID: metadata.AccountID, ObjectID: metadata.ObjectID, Version: metadata.Version})
	})
}
