package publicationintent

// READBACK EXPECTATION DERIVATION + EPHEMERAL VERDICT — the consumer the
// observed-digest journal (observed_journal.go) was built for. The
// expectation an exact-revision readback is held to is derived ONLY from
// durable, journaled evidence: the highest-attempt ObservedPass recorded
// for one origin under the intent's lease, bound to the revision the Drive
// upload journal (0013) pins for the intent's identity. Nothing here asks
// the provider what the object is; the provider is only ever ASKED to prove
// the derived expectation, through a read-only publicationverify.Provider
// the caller supplies (in production, publicationdrive.ReadOnlyVerify).
//
// The verdict is EPHEMERAL by construction: VerifyReadback opens no
// transaction, takes no lock, and writes nothing — the intent's state,
// revision and lease, the upload journal and the digest journal are
// untouched whether the readback passes or fails (proved by
// TestVerifyReadbackEphemeralVerdictWithoutStateTransition and
// TestVerifyReadbackMismatchLeavesStateUntouched). A failed readback is a
// fact to reconcile against, never a state transition: a journal row or an
// intent mutation from a verification the provider may legitimately fail
// (transient transport, revoked folder) would convert an observation into a
// decision, and this slice deliberately does not.
//
// Callers after fatia 3/3: the pieces Executor calls ReadbackExpectation
// (internal/publicationintent/executor.go, executeObserved) to derive WHAT
// to read back, proves the expectation through an authorized publicationverify
// verifier, and closes the intent durably via Store.RecordObservedVerification —
// which re-derives the evidence from the journal inside its own lease CAS and
// checks the caller's verdict against it field by field. VerifyReadback itself
// still has NO production caller: the executor verifies through
// publicationverify.Verify with its authorized verifier (which re-authorizes
// every effect), not through this helper — VerifyReadback
// remains an ephemeral, read-only test/reconciliation instrument, and nothing
// in the server or worker consumes it. A passing readback alone still marks
// nothing verified: only RecordObservedVerification, with lease and journal
// agreement, does.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// ReadbackExpectation derives the exact-revision readback expectation for
// one journaled observed digest: the highest-attempt pass (Latest) of the
// origin, resolved to the Drive identity the intent and the upload journal
// pin. Read-only: no lock, no transaction, no write.
//
// WHY no lock and no transaction is safe: the three reads (digest journal,
// intent row, upload journal) run as independent autocommit statements with
// NO cross-statement snapshot, so a concurrent write between them is visible
// to one read and not another — and that is acceptable because every
// possible skew FAILS CLOSED, never mis-verifies: a Drive revision is
// immutable, so (a) a vanished upload-journal identity row → ErrConflict
// below, and a head re-pointed at ANOTHER object → ErrConflict below (an
// advanced head on the SAME object does not conflict HERE: the upload
// journal's revision is deliberately not compared with the digest's); (b) an
// intent re-pointed at another object → ErrConflict below; (c) a head that
// moved (before or after derivation) → the verifier's metadata check fails
// at Verify time: with the Drive adapter, ErrVersionMismatch whenever the
// new head is retained and Drive reports consistent file/revision sizes
// (whatever that size is), otherwise the adapter's own Lookup error (head
// not retained, or revision size differing from the file's). Either way the expectation
// stays bound to the journaled revision and nothing closes. There is no read
// for which a stale view yields a PASSING verdict on different bytes.
//
// The identity is resolved fail-closed: the intent must exist (ErrNotFound)
// and its target account, destination and idempotency key must select
// EXACTLY ONE Drive upload row (ErrConflict when missing — the digest names
// an identity the upload journal never pinned or no longer keeps) whose
// drive_file_id is the object the intent itself pins (ErrConflict when it
// diverged — the digest must never be verified against another object). The
// row's CURRENT revision (the head) is deliberately NOT compared with the
// digest's journaled revision: the expectation is always the journaled
// revision. That does NOT make an advanced head closeable end to end — the
// Drive adapter's Lookup is head-based, so the Executor's readback fails
// closed (see (c) above): before reading any byte when the head moved before
// Verify's first Lookup, or after the full read, at its final Lookup, when
// the head moved in between.
//
// ErrInvalid for a nil store, nil context, blank intent or an origin that is
// not a valid identity, before any database activity; ErrNotFound when
// nothing is journaled for the origin.
func (s *ObservedDigestStore) ReadbackExpectation(ctx context.Context, intentID string, origin OriginIdentity) (publicationverify.Expectation, error) {
	if !s.valid() || ctx == nil || strings.TrimSpace(intentID) == "" || !origin.valid() {
		return publicationverify.Expectation{}, ErrInvalid
	}
	j, found, err := s.Latest(ctx, intentID, origin)
	if err != nil {
		return publicationverify.Expectation{}, err
	}
	if !found {
		return publicationverify.Expectation{}, ErrNotFound
	}
	in, err := scanIntent(s.db.QueryRowContext(ctx, `SELECT `+intentColumns+` FROM publication_intents WHERE id=$1`, intentID))
	if err != nil {
		return publicationverify.Expectation{}, err
	}
	var objectID string
	// The upload journal is keyed by the CANONICAL provider operation key —
	// the key the executor passed to Upload — not the intent's client request
	// key; that is the key the Drive adapter's SQL state store journals the
	// revision under.
	err = s.db.QueryRowContext(ctx, `SELECT drive_file_id FROM publication_drive_uploads
	 WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3`,
		in.TargetAccountID, in.DestinationID, providerOperationKey(in)).Scan(&objectID)
	if errors.Is(err, sql.ErrNoRows) {
		return publicationverify.Expectation{}, fmt.Errorf("%w: the upload journal pins no revision for the digest's identity", ErrConflict)
	}
	if err != nil {
		return publicationverify.Expectation{}, err
	}
	// The upload journal's revision_id is deliberately NOT compared with the
	// digest's: the expectation stays bound to j.DriveRevisionID. Whether an
	// advanced head of the SAME object can then be verified is up to the
	// verifier: with the Drive adapter (head-based Lookup) the metadata check
	// fails (ErrVersionMismatch, or a Lookup error when the new head is not
	// retained or its revision size differs from the file's), so in the composed cycle an advanced head
	// blocks closing (fail closed) rather than closing on the journaled
	// revision. What conflicts here: a vanished identity row
	// (above) and a row naming ANOTHER object (below).
	// Cross-check the resolved drive_file_id against the remote identity the
	// intent itself pins: the upload journal binds the DIGEST's object, the
	// intent row binds what the publication recorded as created. A divergence
	// (the intent re-pointed after the pass was journaled) is a conflict — the
	// journaled digest must never be verified against another object.
	if in.Remote == nil || in.Remote.ObjectID != objectID {
		return publicationverify.Expectation{}, fmt.Errorf("%w: the intent pins remote object %q, the upload journal binds %q", ErrConflict, remoteOrNone(in.Remote), objectID)
	}
	return publicationverify.Expectation{
		AccountID: in.TargetAccountID,
		ObjectID:  objectID,
		Version:   j.DriveRevisionID,
		Size:      j.Pass.Size(),
		SHA256:    j.Pass.SHA256(),
	}, nil
}

// remoteOrNone keeps the conflict message total: a nil Remote prints as
// "" rather than dereferencing.
func remoteOrNone(r *RemoteObject) string {
	if r == nil {
		return ""
	}
	return r.ObjectID
}

// VerifyReadback derives the readback expectation from the journal ONCE and
// runs ONE ephemeral publicationverify.Verify of it. bind receives the SINGLE
// derived expectation and must return the read-only provider bound to exactly
// that identity (in production, publicationdrive.NewReadOnlyVerify over a
// Provider) — so the expectation verified and the expectation the provider is
// fenced to are the same value by construction, with no second derivation and
// no divergence window. It is a read-only composition end to end: derivation
// opens no transaction and verification transitions no state — a pass or a
// failure changes nothing durable; the caller alone decides what the verdict
// means. A nil bind is ErrInvalid before any I/O at all; a bind result that is
// nil is ErrInvalid before any I/O on the PROVIDER (the three derivation
// reads have already run by then). EnableWrites:false on the bound provider
// is a production-read PROFILE signal, not a latch: pinRevision (PATCH) is
// gated by authorizeEffect alone, so read-only-ness rests on Lookup/OpenVersion
// never reaching pinRevision and on the fake's non-GET tally failing the test.
func VerifyReadback(ctx context.Context, journal *ObservedDigestStore, intentID string, origin OriginIdentity, bind func(publicationverify.Expectation) (publicationverify.Provider, error)) (publicationverify.Result, error) {
	if journal == nil || journal.db == nil || ctx == nil || bind == nil {
		return publicationverify.Result{}, ErrInvalid
	}
	expected, err := journal.ReadbackExpectation(ctx, intentID, origin)
	if err != nil {
		return publicationverify.Result{}, err
	}
	provider, err := bind(expected)
	if err != nil {
		return publicationverify.Result{}, err
	}
	if provider == nil {
		return publicationverify.Result{}, ErrInvalid
	}
	return publicationverify.Verify(ctx, provider, expected)
}
