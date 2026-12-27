package publicationintent

// OBSERVED-EVIDENCE VERIFICATION TRANSITION (migration 0017) — fatia 3/3:
// the durable remote_created → remote_verified transition for
// torrent_v1_pieces intents. The manifest door (RecordVerification) stays
// closed for pieces intents: in that mode ContentDigest is the METAINFO's
// digest, an admission artifact, and can never close a publication. What
// closes one instead is THIS transition, and its evidence is derived ONLY
// from the journaled record:
//
//   - the observed digest read here is whatever
//     ObservedDigestStore/Record (migration 0015) durably journaled for the
//     intent's single admitted origin — a caller can neither supply nor
//     influence it;
//   - the journaled digest must be bound to the revision the intent
//     currently pins (DriveRevisionID == Remote.Version): a digest bound to
//     another revision is ErrConflict and never closes the intent;
//   - the Drive upload journal (0013) row for the intent's canonical
//     provider operation key must still exist and name the intent's remote
//     OBJECT, re-checked in the same transaction. Its revision_id is NOT
//     compared: an advanced head on the same object does not conflict here
//     (see the composed behaviour below);
//   - the SQL layer independently refuses anything this method would get
//     wrong: publication_intents_close_check (0017) demands the recorded
//     verification equal the observed evidence and the observed evidence be
//     bound to remote_version, and the
//     trg_publication_intents_pieces_verified_journal trigger demands a
//     0015 journal row for the intent's origin whose digest, algorithm and
//     drive_revision_id are exactly the recorded evidence.
//
// The commit is a lease CAS exactly like every other leased write (worker
// id, fencing token, revision after the FOR UPDATE lock, expiry against
// clock_timestamp() so a lock wait past the expiry loses the lease), and it
// advances the revision exactly once. The caller must have proven the
// readback first — in production the Executor does it through
// publicationverify.Verify with its authorized verifier (VerifyReadback has
// no production caller). The verdict is only compared here, never recorded:
// the readback decides WHETHER to record, the journal decides WHAT.
//
// Composed behaviour of an advanced head (decision "the journaled revision
// closes, not the head"): THIS method accepts it, but the Drive adapter's
// Lookup reports the HEAD revision (and requires it retained), and
// publicationverify requires it to equal the journaled one, so the
// Executor's readback fails closed — before reading any byte if the head
// moved before Verify's first Lookup, at its final Lookup if it moved during
// the read — with ErrVersionMismatch
// when the new head is retained with consistent file/revision sizes, a Lookup
// error when it is not retained or the sizes disagree — and the intent stays
// at remote_created
// (TestExecutorPiecesCycleHeadAdvancedOnSameObjectFailsClosed).
// Closing an intent whose head moved needs a revision-exact Lookup first.

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"github.com/lgldsilva/jackui/internal/publicationverify"
	"github.com/lgldsilva/jackui/internal/seedgoal"
)

// RecordObservedVerification closes a torrent_v1_pieces intent as
// remote_verified from its JOURNALED observed digest. The intent must exist
// (ErrNotFound) and be a pieces intent at remote_created with a pinned
// remote version — a manifest intent is ErrInvalid (RecordVerification owns
// that mode), a missing or unpinned version is ErrVerificationBlocked, and
// a staged, publishing, verified or failed intent is ErrInvalid.
//
// Nothing journaled for the intent's origin is ErrVerificationBlocked: the
// executor re-observes (a fresh pass) and journals before calling this — an
// empty journal must never close an intent. A journaled digest bound to a
// revision other than the pinned one, a verdict that differs from the
// journal in any field, or an upload-journal identity row that vanished or
// names another object, is ErrConflict (fail closed).
//
// Like every other leased write, a successful call advances the intent's
// revision, so the caller's lease copy goes stale; the returned Intent
// carries the refreshed lease and the recorded Verification (method
// observed_sha256_full_read_v1) and Observed evidence.
func (s *Store) RecordObservedVerification(ctx context.Context, lease Lease, readback publicationverify.Result) (Intent, error) {
	// The caller must bring the readback verdict it PROVED (the ephemeral
	// publicationverify.Result of a full read of the exact revision). An
	// absent verdict — the zero value — is refused BEFORE any transaction: a
	// journaled digest alone is evidence that bytes were DELIVERED, never
	// that any receiver stored them, and closing without a readback is
	// exactly what this slice exists to prevent. The verdict's CONTENT is
	// then checked against the journal inside the transaction (below), so a
	// fabricated or foreign verdict fails there — and since the verdict is
	// only ever COMPARED, never recorded from, the caller still cannot
	// choose what closes the intent.
	if !s.valid() || ctx == nil || !validLease(lease) || !provenReadbackShape(readback) {
		return Intent{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Intent{}, err
	}
	defer func() { _ = tx.Rollback() }()
	in, err := lockObservedVerifiable(ctx, tx, lease)
	if err != nil {
		return Intent{}, err
	}
	observed, err := journaledEvidenceFor(ctx, tx, lease, in, readback)
	if err != nil {
		return Intent{}, err
	}
	if err := checkUploadIdentity(ctx, tx, in); err != nil {
		return Intent{}, err
	}
	out, err := closeObservedVerified(ctx, tx, lease, observed)
	if err != nil {
		return Intent{}, err
	}
	if err := recordVerifiedGoal(ctx, tx, out); err != nil {
		return Intent{}, err
	}
	if err := tx.Commit(); err != nil {
		return Intent{}, err
	}
	return out, nil
}

// provenReadbackShape reports whether a readback verdict is present: an
// account, object, version, positive size and a SHA-256 digest.
func provenReadbackShape(readback publicationverify.Result) bool {
	return strings.TrimSpace(readback.AccountID) != "" && strings.TrimSpace(readback.ObjectID) != "" &&
		strings.TrimSpace(readback.Version) != "" && readback.Size > 0 &&
		validDigest(EvidenceAlgorithmSHA256, readback.SHA256)
}

// lockObservedVerifiable locks the intent row, CAS-checks the lease and
// requires a pieces intent at remote_created with a pinned remote version.
func lockObservedVerifiable(ctx context.Context, tx *sql.Tx, lease Lease) (Intent, error) {
	in, err := scanIntent(tx.QueryRowContext(ctx, qIntentByIDForUpdate, lease.IntentID))
	if err != nil {
		return Intent{}, err
	}
	// Lease CAS after the row lock, mirroring leasedUpdate: a worker that
	// lost its lease (stale revision, stale fencing token, other owner)
	// writes nothing, even after waiting on the lock past the expiry.
	if in.Lease == nil || in.Lease.WorkerID != lease.WorkerID || in.Lease.FencingToken != lease.FencingToken || in.Revision != lease.Revision {
		return Intent{}, ErrLeaseLost
	}
	// The mode owns the door: the manifest transition is RecordVerification,
	// and this method never closes a manifest intent from journal evidence.
	// A terminal intent (verified, failed) is a caller bug, ErrInvalid; a
	// live intent without a closable identity is ErrVerificationBlocked.
	if in.EvidenceMode != EvidenceTorrentV1Pieces || in.State == RemoteVerified || in.State == Failed {
		return Intent{}, ErrInvalid
	}
	if in.State != RemoteCreated || in.Remote == nil || in.Remote.Version == "" {
		return Intent{}, ErrVerificationBlocked
	}
	return in, nil
}

// journaledEvidenceFor derives the evidence from the journal ONLY: the
// highest-attempt pass for the intent's single admitted origin. The origin is
// joined through publication_intent_origins so a journal row over another
// origin can never close this intent.
func journaledEvidenceFor(ctx context.Context, tx *sql.Tx, lease Lease, in Intent, readback publicationverify.Result) (JournaledDigest, error) {
	observed, found, err := latestJournaledForOrigin(ctx, tx, lease.IntentID)
	if err != nil {
		return JournaledDigest{}, err
	}
	if !found {
		return JournaledDigest{}, ErrVerificationBlocked
	}
	if observed.DriveRevisionID != in.Remote.Version {
		return JournaledDigest{}, ErrConflict
	}
	// The caller's verdict must describe EXACTLY the journaled pass — same
	// revision, same size, same digest — over the identity the intent pins.
	// A verdict over anything else is refused before any write: what closes
	// the intent is the intersection of what the caller read and what the
	// journal attests.
	if readback.Version != observed.DriveRevisionID || readback.Size != observed.Pass.Size() ||
		!strings.EqualFold(readback.SHA256, observed.Pass.SHA256()) ||
		readback.AccountID != in.TargetAccountID || readback.ObjectID != in.Remote.ObjectID {
		return JournaledDigest{}, ErrConflict
	}
	return observed, nil
}

// checkUploadIdentity re-checks the Drive upload journal's identity row for
// the intent's canonical provider operation key.
func checkUploadIdentity(ctx context.Context, tx *sql.Tx, in Intent) error {
	// The upload journal must still pin the digest's IDENTITY for the
	// intent's canonical provider operation key. The head REVISION may have
	// advanced (a later edit created a newer generation of the same object):
	// at THIS level the journaled revision closes, not the head — the intent
	// records remote_version = the journaled revision and every consumer
	// (visibility, playback) pins exact versions. In the composed cycle the
	// Executor's readback refuses a head that advanced BEFORE its final
	// Lookup (see the file header). A head that moves after that Lookup and
	// before this commit is still accepted here — harmless, since the
	// journaled revision's bytes were the ones verified. Only a vanished
	// identity row or a row naming ANOTHER object is a conflict here.
	var headObject string
	err := tx.QueryRowContext(ctx, `SELECT drive_file_id FROM publication_drive_uploads
	 WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3`,
		in.TargetAccountID, in.DestinationID, providerOperationKey(in)).Scan(&headObject)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if headObject != in.Remote.ObjectID {
		return ErrConflict
	}
	return nil
}

// closeObservedVerified is the lease CAS that records the journaled evidence
// and moves the intent to remote_verified; it returns the refreshed intent.
func closeObservedVerified(ctx context.Context, tx *sql.Tx, lease Lease, observed JournaledDigest) (Intent, error) {
	res, err := tx.ExecContext(ctx, `UPDATE publication_intents SET state='remote_verified',
	 verification_method=$2, verification_algorithm=$3, verification_digest=$4, verified_at=now(),
	 observed_digest_algorithm=$3, observed_digest=$4, observed_drive_revision_id=$5, observed_at=now(),
	 revision=revision+1, updated_at=clock_timestamp()
	 WHERE id=$1 AND revision=$6 AND lease_owner=$7 AND fencing_token=$8 AND lease_expires_at>clock_timestamp()`,
		lease.IntentID, EvidenceObservedFullReadV1, observed.Pass.Algorithm(), observed.Pass.SHA256(), observed.DriveRevisionID,
		lease.Revision, lease.WorkerID, lease.FencingToken)
	if err != nil {
		return Intent{}, NodeFenced(err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return Intent{}, err
	} else if n != 1 {
		return Intent{}, ErrLeaseLost
	}
	out, err := scanIntent(tx.QueryRowContext(ctx, qIntentByID, lease.IntentID))
	if err != nil {
		return Intent{}, err
	}
	if out.Lease == nil || out.Lease.WorkerID != lease.WorkerID || out.Lease.FencingToken != lease.FencingToken {
		return Intent{}, ErrLeaseLost
	}
	return out, nil
}

// latestJournaledForOrigin reads the highest-attempt journaled pass for one
// intent's single admitted origin inside an open transaction, joining the
// origin table so only a row over the intent's OWN origin can come back.
// found=false when nothing is journaled (ErrNotFound projected to a boolean,
// mirroring Latest).
func latestJournaledForOrigin(ctx context.Context, tx *sql.Tx, intentID string) (JournaledDigest, bool, error) {
	j, err := scanObservedDigest(tx.QueryRowContext(ctx, `SELECT d.intent_id, d.owner_id, d.destination_id, d.idempotency_key, d.drive_revision_id,
	 d.info_hash, d.file_index, d.file_offset, d.file_length, d.evidence_version, d.digest_algorithm, d.digest, d.attempt FROM publication_observed_digests d
	 JOIN publication_intent_origins o ON o.intent_id=d.intent_id AND o.owner_id=d.owner_id
	  AND o.info_hash=d.info_hash AND o.file_index=d.file_index AND o.file_offset=d.file_offset AND o.file_length=d.file_length
	 WHERE d.intent_id=$1
	 ORDER BY d.attempt DESC LIMIT 1`, intentID))
	if errors.Is(err, ErrNotFound) {
		return JournaledDigest{}, false, nil
	}
	if err != nil {
		return JournaledDigest{}, false, err
	}
	return j, true, nil
}

func recordVerifiedGoal(ctx context.Context, tx *sql.Tx, in Intent) error {
	path, ok := strings.CutPrefix(in.SourcePath, swarmSourcePrefix)
	if !ok {
		return nil
	}
	hash, index, _ := strings.Cut(path, "/")
	i, err := strconv.Atoi(index)
	if err != nil {
		return nil
	}
	return seedgoal.VerifyDrive(ctx, tx, seedgoal.Source{
		Key: seedgoal.Key{Owner: in.OwnerID, Hash: hash}, Index: i,
		Drive: true, Done: true, Requested: in.SeedRequested, Completed: &in.Verification.VerifiedAt,
	})
}
