package publicationintent

import (
	"errors"
	"fmt"
	"strings"

	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// executeObserved runs the torrent_v1_pieces cycle under k's lease: the
// upload is a sequence of PROVEN bodies (UploadObserved), the identity is
// recorded, and the pass's OBSERVED digest is journaled (migration 0015)
// through the same lease, each commit rebinding the keeper to the revision
// it advanced. Fatia 3/3 CLOSES the cycle: the readback expectation is
// derived ONLY from the journaled record (ReadbackExpectation), the exact
// revision is read back in full (publicationverify.Verify through the
// authorized verifier), and a passing readback is recorded durably by
// RecordObservedVerification (migration 0017) — the recorded evidence is
// read back FROM the journal inside that transaction, so the executor's
// verdict decides WHETHER to close, the journal decides WHAT. The intent
// then ends at remote_verified, closed in SQL by
// publication_intents_close_check and the pieces journal trigger.
//
// Failure semantics mirror the streaming path: an authorization refusal,
// cancellation, deadline, transport or source failure leaves the intent
// resumable with no evidence; a proven origin mismatch is terminal — on the
// upload AND on the attempt-0 re-observation pass of a remote_created intent
// (failReobservation; the remote identity stays journaled); a
// provider success whose pass is not complete (ErrIncompleteStream) is
// terminal after the remote identity is journaled for reconciliation; and a
// reconciled completion (the provider read nothing) is accepted only with a
// revision its own Drive journal pins — the digest then comes from a fresh
// observation pass (attempt 0), never from the untouched attempt. The
// readback then decides whether the intent closes: a readback expectation
// that conflicts with the upload journal (ErrConflict — identity row gone or
// naming another object), a readback that fails (e.g. ErrDigestMismatch, or
// a metadata failure when the Drive head advanced past the journaled
// revision) or a verdict that differs from the expectation all fail closed:
// the intent is never verified nor re-derived from a live observation alone.
// It stays remote_created, except for a digest mismatch at the exact pinned
// revision, which is terminal (failReadback).
func (e *Executor) executeObserved(k *leaseKeeper, principalID int64, in Intent) (Intent, error) {
	in, err := e.withOrigin(k, in)
	if err != nil {
		return in, err
	}
	origin := *in.Origin
	run := &observedRun{e: e, k: k, principalID: principalID, origin: origin,
		req: ObservedRequest{OwnerID: in.OwnerID, IntentID: in.ID,
			NodeID: in.SourceNodeID, SourcePath: in.SourcePath, AssetID: in.AssetID, AssetVersion: in.AssetVersion,
			AccountID: in.TargetAccountID, DestinationID: in.DestinationID, Key: providerOperationKey(in), Origin: *in.Origin},
		guard: authorizerReadGuard{authorizer: e.Authorizer, bind: Authorization{PrincipalID: principalID, DestinationID: in.DestinationID, AccountID: in.TargetAccountID}},
	}

	in, err = e.startPublishingIfStaged(k, in)
	if err != nil {
		return in, err
	}
	if in.State == Publishing {
		in, err = run.publish(in)
		if err != nil {
			return in, err
		}
	}
	in, err = e.requirePinnedRemote(k, principalID, in, true)
	if err != nil {
		return in, err
	}
	if err := run.journal(in); err != nil {
		return in, err
	}
	in.Origin = &origin
	return run.verify(in)
}

// withOrigin captures the admitted origin ONCE: it is immutable, Claimed
// intents do not carry it (only Get reconstructs it) and every commit of the
// observed cycle reassigns the intent from a store row that omits it.
func (e *Executor) withOrigin(k *leaseKeeper, in Intent) (Intent, error) {
	if in.Origin != nil {
		return in, nil
	}
	full, err := e.Store.Get(k.ctx, in.ID)
	if err != nil {
		return in, err
	}
	if full.Origin == nil {
		return in, ErrInvalid
	}
	in.Origin = full.Origin
	return in, nil
}

// observedRun carries the state one executeObserved call shares between its
// steps. pass carries the evidence of the attempt whose pass completed in
// THIS call; an attempt that did not end cleanly yields none.
type observedRun struct {
	e           *Executor
	k           *leaseKeeper
	principalID int64
	origin      OriginIdentity
	req         ObservedRequest
	guard       ReadGuard
	pass        ObservedPass
	hasPass     bool
}

// publish recovers the remote by idempotency key or uploads proven bodies,
// then commits the remote identity through the common path (identity, then
// authorization — the lookup may have run entirely without a provider-side
// check — then the commit).
func (r *observedRun) publish(in Intent) (Intent, error) {
	if err := r.e.authorize(r.k.ctx, r.principalID, in); err != nil {
		return in, err
	}
	remote, found, lookupErr := r.e.Provider.LookupByIdempotencyKey(r.k.fenced(), in.TargetAccountID, in.DestinationID, providerOperationKey(in))
	if lookupErr != nil {
		return in, r.k.cause(lookupErr)
	}
	if !found {
		var err error
		if remote, err = r.upload(in); err != nil {
			return in, err
		}
	}
	return r.e.commitRemoteIdentity(r.k, r.principalID, in, remote)
}

// upload runs UploadObserved and classifies its result.
func (r *observedRun) upload(in Intent) (RemoteObject, error) {
	obs, uploadErr := UploadObserved(WithIntentID(withPlacement(r.k.fenced(), in), in.ID), r.e.Provider, r.e.ObservedStager, r.req, r.guard, r.e.observedRestarts())
	remote := obs.Remote()
	if reconciliationOnly(uploadErr) {
		// The provider read nothing from the body and reports an
		// explicit reconciliation: accepted only with identity AND a
		// pinned version, exactly like the streaming path.
		if !pinnedReconciliation(in, remote) {
			return remote, fmt.Errorf("%w: no pinned version for the remote object; left for reconciliation", uploadErr)
		}
		return remote, nil
	}
	if uploadErr != nil {
		return remote, r.failUpload(in, remote, uploadErr)
	}
	if obs.Pass().Complete() {
		r.pass, r.hasPass = obs.Pass(), true
	}
	return remote, nil
}

// failUpload handles a failed upload. A proven mismatch or a protected source is terminal; an
// incomplete pass behind a provider success is terminal too, but the
// identity the provider reported is journaled first so reconciliation can
// find the object (nothing is ever deleted here). Anything else stays
// resumable.
func (r *observedRun) failUpload(in Intent, remote RemoteObject, uploadErr error) error {
	if !errors.Is(uploadErr, ErrSourceMismatch) && !errors.Is(uploadErr, ErrIncompleteStream) && !errors.Is(uploadErr, ErrProtectedSource) {
		return r.k.cause(uploadErr)
	}
	if remote.AccountID == in.TargetAccountID && strings.TrimSpace(remote.ObjectID) != "" {
		if _, recErr := r.k.commit(func(l Lease) (Intent, error) { return r.e.Store.RecordRemoteCreated(r.k.ctx, l, remote) }); recErr != nil {
			return recErr
		}
	}
	reason := terminalSourceReason(uploadErr)
	if _, failErr := r.k.commit(func(l Lease) (Intent, error) { return r.e.Store.Fail(r.k.ctx, l, reason) }); failErr != nil {
		return fmt.Errorf("%w (failed to persist terminal state: %w)", uploadErr, failErr)
	}
	return r.k.cause(uploadErr)
}

// journal records the observed evidence for the intent's single origin.
// Evidence already durable wins: an identical re-record is a no-op, so on
// resume with evidence journaled there is nothing left to observe or upload —
// the cycle goes straight to the readback.
//
// SLICE 3/3: nothing journaled here means "re-observe" (a fresh attempt-0
// pass, journaled under this lease) — exactly the ErrNotFound case
// ReadbackExpectation would answer. From this state on, the readback
// expectation is derived ONLY from the journaled record, and ErrConflict (the
// upload journal's identity row vanished or names another object) fails
// closed — never re-derived from a live observation.
func (r *observedRun) journal(in Intent) error {
	_, journaled, err := r.e.ObservedDigests.Latest(r.k.ctx, in.ID, r.origin)
	if err != nil {
		return err
	}
	if journaled {
		return nil
	}
	if !r.hasPass {
		// No pass in this call: the identity came from a reconciliation or a
		// recovery, or a previous worker crashed between the identity commit
		// and the journal commit. Re-read the source in full — the digest of
		// that fresh pass (attempt 0) is the evidence. A proven mismatch
		// here is terminal (failReobservation), as on the upload path.
		p, observeErr := ObservePass(r.k.fenced(), r.e.ObservedStager, r.req, r.guard)
		if observeErr != nil {
			return r.e.failReobservation(r.k, observeErr)
		}
		r.pass = p
	}
	remote := RemoteObject{AccountID: in.TargetAccountID, ObjectID: in.Remote.ObjectID, Version: in.Remote.Version}
	return r.k.commitLease(func(l Lease) (Lease, error) {
		_, next, err := r.e.ObservedDigests.Record(r.k.ctx, l, r.pass, remote)
		return next, err
	})
}

// verify reads the exact revision back against the expectation derived ONLY
// from the journal — never from a live observation. ErrConflict is
// deliberate (the journaled digest must never be verified against another
// object; see ReadbackExpectation); ErrNotFound cannot follow the journal
// step but is still refused rather than substituted with anything.
func (r *observedRun) verify(in Intent) (Intent, error) {
	expected, err := r.e.ObservedDigests.ReadbackExpectation(r.k.ctx, in.ID, r.origin)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return in, ErrVerificationBlocked
		}
		return in, err
	}
	verifier := authorizedVerifier{principalID: r.principalID, intent: in, authorizer: r.e.Authorizer, provider: r.e.Provider}
	verified, err := publicationverify.Verify(r.k.fenced(), verifier, expected)
	if err != nil {
		return r.e.failReadback(r.k, in, err)
	}
	if verified.AccountID != expected.AccountID || verified.ObjectID != expected.ObjectID || verified.Version != expected.Version || verified.Size != expected.Size {
		return in, ErrVerificationBlocked
	}
	// Durable close: RecordObservedVerification re-derives the evidence from
	// the journal inside its own lease CAS, so the readback verdict above
	// decided only WHETHER to close. The SQL guards (0017) re-check the
	// recorded shape independently.
	in, err = r.k.commit(func(l Lease) (Intent, error) { return r.e.Store.RecordObservedVerification(r.k.ctx, l, verified) })
	if err != nil {
		return in, err
	}
	if in.State != RemoteVerified {
		return in, ErrInvalid
	}
	return in, nil
}
