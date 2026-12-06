package publicationintent

// OBSERVED-DIGEST JOURNAL (migration 0015) — the durable persistence of
// ObservedPass evidence, closing the gap named in observed.go's file doc:
// "persisting it under a leased SQL transaction, bound to the authorized
// intent and the journaled revision". Every row is bound to ONE exact Drive
// revision: before the insert, the same transaction verifies against
// publication_drive_uploads (0013) that the submitted remote identity
// (account, destination, idempotency key, file id) EXISTS and its revision_id
// EQUALS the submitted revision. The journal is append-only IN SQL: a
// trigger refuses UPDATE and DELETE for any role other than the table
// owner (it is not a guarantee against the schema owner, who can disable
// the trigger); Record only ever INSERTs. TRUNCATE is
// deliberately not refused (owner-only, no production path issues it, and
// the disposable-DB harness truncates tables between tests — see the
// migration comment).
//
// The write happens inside one transaction that locks the intent row and
// CAS-checks the lease (worker id, fencing token, revision) and the intent's
// revision after the row lock is taken — mirroring Store.leasedUpdate, so a
// worker that lost its lease can write nothing, even after waiting on the
// lock past the lease's expiry. Recording is only accepted in the states
// where evidence can still bind to a revision being published
// ('publishing', 'remote_created'); a staged, verified or failed intent
// journals nothing.
//
// Who calls this store: the Executor's observed cycle
// (executeObserved — Record, under the live lease), RecordObservedVerification
// (which re-derives the closing evidence FROM this journal inside its own
// lease CAS, migration 0017) and the tests. Nothing in the server or the
// worker references it directly. ReadbackExpectation derives the readback
// expectation from this journal alone; VerifyReadback runs it ephemerally.
//
// KEY SEMANTICS (do not confuse the two idempotency keys): this journal's
// OWN idempotency_key column stores the intent's CLIENT request key
// (Intent.IdempotencyKey) — an identity binding for the row, checked on
// re-record. The revision PIN is verified against publication_drive_uploads
// (0013), whose rows are keyed by the CANONICAL PROVIDER OPERATION KEY
// (providerOperationKey(intent)) — the key the executor passed to Upload.
// The two keys are different on purpose; see Record.
//
// Ordering never trusts clocks: rows are keyed and ordered by the pass's
// own attempt counter (0 = observation pass, n = upload attempt n), so a
// skewed clock can neither reorder nor overwrite evidence. An identical
// re-record is an idempotent no-op; a different digest for the same attempt
// fails closed with ErrConflict.

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// JournaledDigest is one durable journal row: the pass and the intent/Drive
// identity it is bound to.
type JournaledDigest struct {
	Pass            ObservedPass
	DestinationID   string
	IdempotencyKey  string
	DriveRevisionID string
}

// ObservedDigestStore persists ObservedPass evidence in
// publication_observed_digests under the intent's lease. It shares the
// isolated publication schema with Store and performs no provider I/O.
type ObservedDigestStore struct{ db *sql.DB }

func NewObservedDigestStore(db *sql.DB) (*ObservedDigestStore, error) {
	if db == nil {
		return nil, ErrInvalid
	}
	return &ObservedDigestStore{db: db}, nil
}

const observedDigestColumns = `intent_id, owner_id, destination_id, idempotency_key, drive_revision_id,
 info_hash, file_index, file_offset, file_length, evidence_version, digest_algorithm, digest, attempt`

// scanObservedDigest reconstructs one journal row. A row was written only
// through Record, which accepts only a complete pass, so a row that decodes
// incomplete is an inconsistent journal and fails closed.
func scanObservedDigest(row interface{ Scan(...any) error }) (JournaledDigest, error) {
	var j JournaledDigest
	var intentID, algorithm, digest string
	var ownerID int64
	var origin OriginIdentity
	var version, attempt int
	err := row.Scan(&intentID, &ownerID, &j.DestinationID, &j.IdempotencyKey, &j.DriveRevisionID,
		&origin.InfoHash, &origin.FileIndex, &origin.Offset, &origin.Length,
		&version, &algorithm, &digest, &attempt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return JournaledDigest{}, ErrNotFound
		}
		return JournaledDigest{}, err
	}
	j.Pass = ObservedPass{version: version, mode: EvidenceTorrentV1Pieces, algorithm: algorithm,
		ownerID: ownerID, intentID: intentID, origin: origin, size: origin.Length, sha256: digest, attempt: attempt}
	if !j.Pass.Complete() || j.DestinationID == "" || j.IdempotencyKey == "" || j.DriveRevisionID == "" {
		return JournaledDigest{}, ErrInvalid
	}
	return j, nil
}

// Record journals one complete ObservedPass under the intent's CURRENT,
// UNEXPIRED lease, bound to the journaled Drive revision the caller submits
// in remote. The pass must be Complete and name the leased intent; remote
// must carry a non-empty account, object id and revision — anything else is
// ErrInvalid BEFORE any transaction is opened (a closed pool proves it: an
// invalid submission fails with ErrInvalid, not with the pool error). The
// intent row must exist (ErrNotFound) and be in 'publishing' or
// 'remote_created'; a staged, remote_verified or failed intent is ErrInvalid.
//
// Inside the transaction — after the intent row lock is taken — the lease is
// CAS-checked (worker id, fencing token, revision against the locked row)
// and remote.AccountID must equal the intent's target account. The Drive
// upload journal is then read: the row for (remote.AccountID,
// intent.DestinationID, providerOperationKey(intent), remote.ObjectID) must
// EXIST and its revision_id must EQUAL remote.Version — a missing row or a
// divergent revision is ErrConflict, so a digest can never be journaled for
// a revision the Drive journal does not pin (including a revision_id the
// upload journal never captured). The pin is looked up by the CANONICAL
// PROVIDER OPERATION KEY — the same key the executor passed to Upload and
// the idempotency lookup — because that is the key the Drive adapter's SQL
// state store journals the revision under, not the intent's client request
// key. The journal's own idempotency_key column keeps the intent's client
// request key: it binds the row to the intent's identity, it is not a
// lookup key. Like every other leased write, a
// successful Record advances the intent's revision, so the caller's lease
// copy goes stale: the refreshed Lease is returned as `next` and is what the
// following Record of the same worker must pass (a re-claim would hand the
// intent to another claimant and must not be needed to journal consecutive
// attempts).
//
// The insert is append-only: recording the IDENTICAL pass again (same
// origin, attempt, digest, size and journal identity) is an idempotent
// no-op returning created=false; the same origin and attempt with a
// DIFFERENT digest or a different journal identity is ErrConflict — a
// journaled pass is never mutated. Both paths advance the revision exactly
// once (CAS on the lease's revision), so a concurrent lease transition
// between the read and the write fails the whole transaction with
// ErrLeaseLost and leaves no journal row.
//
// AMBIGUOUS COMMIT: a Record whose commit reached the database but whose
// reply was lost (network, crash) looks identical to a rejected one — the
// retry with the caller's old lease copy returns ErrLeaseLost, and re-claim
// by the same worker is refused with ErrLeaseUnavailable until the lease
// expires. An operator may therefore see "lease lost" for a record that WAS
// written. Recovery is deliberate: re-claim with a fresh fencing token and
// re-Record the IDENTICAL pass — the idempotent path recognizes the existing
// row and returns created=false without a second row.
func (s *ObservedDigestStore) Record(ctx context.Context, lease Lease, pass ObservedPass, remote RemoteObject) (bool, Lease, error) {
	// Fail closed BEFORE any database activity: an incomplete pass, foreign
	// intent or absent revision never opens a transaction. owner and length
	// are re-checked against the schema's own floor (owner_id > 0,
	// file_length > 0) because Complete() only requires non-negative values:
	// without this, a Complete() pass over a zero-length file or an owner-0
	// intent would open a transaction and surface a raw SQLSTATE from the
	// INSERT instead of ErrInvalid.
	if !s.valid() || ctx == nil || !validLease(lease) || !pass.Complete() || pass.IntentID() != lease.IntentID ||
		pass.OwnerID() <= 0 || pass.Origin().Length <= 0 ||
		strings.TrimSpace(remote.AccountID) == "" || strings.TrimSpace(remote.ObjectID) == "" || strings.TrimSpace(remote.Version) == "" {
		return false, Lease{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, Lease{}, err
	}
	defer func() { _ = tx.Rollback() }()
	in, err := scanIntent(tx.QueryRowContext(ctx, `SELECT `+intentColumns+` FROM publication_intents WHERE id=$1 FOR UPDATE`, lease.IntentID))
	if err != nil {
		return false, Lease{}, err
	}
	if in.Lease == nil || in.Lease.WorkerID != lease.WorkerID || in.Lease.FencingToken != lease.FencingToken || in.Revision != lease.Revision {
		return false, Lease{}, ErrLeaseLost
	}
	if in.OwnerID != pass.OwnerID() {
		return false, Lease{}, ErrInvalid
	}
	if in.State != Publishing && in.State != RemoteCreated {
		return false, Lease{}, ErrInvalid
	}
	if remote.AccountID != in.TargetAccountID {
		return false, Lease{}, ErrInvalid
	}
	// Bind the digest to the JOURNALED revision: the Drive upload journal
	// (0013) must pin exactly (account, destination, idempotency key, file
	// id) with revision_id equal to the submitted revision.
	var journaledRevision string
	err = tx.QueryRowContext(ctx, `SELECT revision_id FROM publication_drive_uploads
	 WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3 AND drive_file_id=$4`,
		remote.AccountID, in.DestinationID, providerOperationKey(in), remote.ObjectID).Scan(&journaledRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return false, Lease{}, ErrConflict
	}
	if err != nil {
		return false, Lease{}, err
	}
	if journaledRevision != remote.Version {
		return false, Lease{}, ErrConflict
	}
	o := pass.Origin()
	res, err := tx.ExecContext(ctx, `INSERT INTO publication_observed_digests
	 (intent_id, owner_id, destination_id, idempotency_key, drive_revision_id, info_hash, file_index, file_offset, file_length, evidence_version, digest_algorithm, digest, attempt)
	 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
	 ON CONFLICT (intent_id, info_hash, file_index, attempt) DO NOTHING`,
		lease.IntentID, pass.OwnerID(), in.DestinationID, in.IdempotencyKey, remote.Version,
		o.InfoHash, o.FileIndex, o.Offset, o.Length,
		EvidenceVersion, EvidenceAlgorithmSHA256, pass.SHA256(), pass.Attempt())
	if err != nil {
		return false, Lease{}, err
	}
	created := false
	if n, err := res.RowsAffected(); err != nil {
		return false, Lease{}, err
	} else if n == 0 {
		// The attempt already has a row: identical evidence and identity is an
		// idempotent no-op; any divergence is a conflict.
		existing, err := scanObservedDigest(tx.QueryRowContext(ctx, `SELECT `+observedDigestColumns+` FROM publication_observed_digests
		 WHERE intent_id=$1 AND info_hash=$2 AND file_index=$3 AND attempt=$4`,
			lease.IntentID, o.InfoHash, o.FileIndex, pass.Attempt()))
		if err != nil {
			return false, Lease{}, err
		}
		if existing.Pass.SHA256() != pass.SHA256() || existing.Pass.Size() != pass.Size() || existing.Pass.Origin() != o ||
			existing.Pass.OwnerID() != pass.OwnerID() || existing.Pass.IntentID() != lease.IntentID ||
			existing.DestinationID != in.DestinationID || existing.IdempotencyKey != in.IdempotencyKey ||
			existing.DriveRevisionID != remote.Version {
			return false, Lease{}, ErrConflict
		}
	} else {
		created = true
	}
	// CAS commit of the lease: only the lease's exact revision, worker,
	// fencing token and an unexpired expiry (clock_timestamp(), not now(),
	// after the lock wait) may advance the intent alongside the insert.
	upd, err := tx.ExecContext(ctx, `UPDATE publication_intents SET revision=revision+1, updated_at=clock_timestamp()
	 WHERE id=$1 AND revision=$2 AND lease_owner=$3 AND fencing_token=$4 AND lease_expires_at>clock_timestamp()`,
		lease.IntentID, lease.Revision, lease.WorkerID, lease.FencingToken)
	if err != nil {
		return false, Lease{}, NodeFenced(err)
	}
	if n, err := upd.RowsAffected(); err != nil {
		return false, Lease{}, err
	} else if n != 1 {
		return false, Lease{}, ErrLeaseLost
	}
	out, err := scanIntent(tx.QueryRowContext(ctx, `SELECT `+intentColumns+` FROM publication_intents WHERE id=$1`, lease.IntentID))
	if err != nil {
		return false, Lease{}, err
	}
	if out.Lease == nil || out.Lease.WorkerID != lease.WorkerID || out.Lease.FencingToken != lease.FencingToken {
		return false, Lease{}, ErrLeaseLost
	}
	if err := tx.Commit(); err != nil {
		return false, Lease{}, err
	}
	return created, *out.Lease, nil
}

// ForIntent returns every journaled pass of the intent's origins, ordered by
// (file index, attempt): the durable record, not a live observation. An
// intent with no journal yields an empty slice, not an error.
func (s *ObservedDigestStore) ForIntent(ctx context.Context, intentID string) ([]JournaledDigest, error) {
	if !s.valid() || ctx == nil || intentID == "" {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+observedDigestColumns+` FROM publication_observed_digests
	 WHERE intent_id=$1 ORDER BY file_index, attempt`, intentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []JournaledDigest{}
	for rows.Next() {
		j, err := scanObservedDigest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// Latest returns the highest-attempt journaled pass for one full origin —
// the durable observed digest a readback expectation may be derived from —
// or found=false when nothing is journaled for that origin.
func (s *ObservedDigestStore) Latest(ctx context.Context, intentID string, origin OriginIdentity) (JournaledDigest, bool, error) {
	if !s.valid() || ctx == nil || intentID == "" || !origin.valid() {
		return JournaledDigest{}, false, ErrInvalid
	}
	j, err := scanObservedDigest(s.db.QueryRowContext(ctx, `SELECT `+observedDigestColumns+` FROM publication_observed_digests
	 WHERE intent_id=$1 AND info_hash=$2 AND file_index=$3 AND file_offset=$4 AND file_length=$5
	 ORDER BY attempt DESC LIMIT 1`,
		intentID, origin.InfoHash, origin.FileIndex, origin.Offset, origin.Length))
	if errors.Is(err, ErrNotFound) {
		return JournaledDigest{}, false, nil
	}
	if err != nil {
		return JournaledDigest{}, false, err
	}
	return j, true, nil
}

func (s *ObservedDigestStore) valid() bool { return s != nil && s.db != nil }
