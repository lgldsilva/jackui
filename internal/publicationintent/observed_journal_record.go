package publicationintent

import (
	"context"
	"database/sql"
	"errors"
)

// observedRecord carries one ObservedDigestStore.Record transaction: the
// submitted lease, pass and remote, and the intent row locked by lockIntent.
type observedRecord struct {
	ctx    context.Context
	tx     *sql.Tx
	lease  Lease
	pass   ObservedPass
	remote RemoteObject
	in     Intent
}

// lockIntent takes the intent row lock, CAS-checks the lease against the
// locked row, checks the intent's owner, state and target account, and binds
// the digest to the JOURNALED revision: the Drive upload journal (0013) must
// pin exactly (account, destination, idempotency key, file id) with
// revision_id equal to the submitted revision.
func (r *observedRecord) lockIntent() error {
	in, err := scanIntent(r.tx.QueryRowContext(r.ctx, `SELECT `+intentColumns+` FROM publication_intents WHERE id=$1 FOR UPDATE`, r.lease.IntentID))
	if err != nil {
		return err
	}
	if in.Lease == nil || in.Lease.WorkerID != r.lease.WorkerID || in.Lease.FencingToken != r.lease.FencingToken || in.Revision != r.lease.Revision {
		return ErrLeaseLost
	}
	if in.OwnerID != r.pass.OwnerID() {
		return ErrInvalid
	}
	if in.State != Publishing && in.State != RemoteCreated {
		return ErrInvalid
	}
	if r.remote.AccountID != in.TargetAccountID {
		return ErrInvalid
	}
	r.in = in
	var journaledRevision string
	err = r.tx.QueryRowContext(r.ctx, `SELECT revision_id FROM publication_drive_uploads
	 WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3 AND drive_file_id=$4`,
		r.remote.AccountID, in.DestinationID, providerOperationKey(in), r.remote.ObjectID).Scan(&journaledRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if journaledRevision != r.remote.Version {
		return ErrConflict
	}
	return nil
}

// insert appends the pass. An attempt that already has a row is an
// idempotent no-op only for identical evidence and identity (created=false);
// any divergence is ErrConflict.
func (r *observedRecord) insert() (bool, error) {
	o := r.pass.Origin()
	res, err := r.tx.ExecContext(r.ctx, `INSERT INTO publication_observed_digests
	 (intent_id, owner_id, destination_id, idempotency_key, drive_revision_id, info_hash, file_index, file_offset, file_length, evidence_version, digest_algorithm, digest, attempt)
	 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
	 ON CONFLICT (intent_id, info_hash, file_index, attempt) DO NOTHING`,
		r.lease.IntentID, r.pass.OwnerID(), r.in.DestinationID, r.in.IdempotencyKey, r.remote.Version,
		o.InfoHash, o.FileIndex, o.Offset, o.Length,
		EvidenceVersion, EvidenceAlgorithmSHA256, r.pass.SHA256(), r.pass.Attempt())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 0 {
		return true, nil
	}
	return false, r.matchExisting(o)
}

// matchExisting compares the attempt's existing row with the submission.
func (r *observedRecord) matchExisting(o OriginIdentity) error {
	existing, err := scanObservedDigest(r.tx.QueryRowContext(r.ctx, `SELECT `+observedDigestColumns+` FROM publication_observed_digests
	 WHERE intent_id=$1 AND info_hash=$2 AND file_index=$3 AND attempt=$4`,
		r.lease.IntentID, o.InfoHash, o.FileIndex, r.pass.Attempt()))
	if err != nil {
		return err
	}
	if existing.Pass.SHA256() != r.pass.SHA256() || existing.Pass.Size() != r.pass.Size() || existing.Pass.Origin() != o ||
		existing.Pass.OwnerID() != r.pass.OwnerID() || existing.Pass.IntentID() != r.lease.IntentID ||
		existing.DestinationID != r.in.DestinationID || existing.IdempotencyKey != r.in.IdempotencyKey ||
		existing.DriveRevisionID != r.remote.Version {
		return ErrConflict
	}
	return nil
}

// advanceLease is the CAS commit of the lease: only the lease's exact
// revision, worker, fencing token and an unexpired expiry (clock_timestamp(),
// not now(), after the lock wait) may advance the intent alongside the
// insert. It returns the refreshed lease.
func (r *observedRecord) advanceLease() (Lease, error) {
	upd, err := r.tx.ExecContext(r.ctx, `UPDATE publication_intents SET revision=revision+1, updated_at=clock_timestamp()
	 WHERE id=$1 AND revision=$2 AND lease_owner=$3 AND fencing_token=$4 AND lease_expires_at>clock_timestamp()`,
		r.lease.IntentID, r.lease.Revision, r.lease.WorkerID, r.lease.FencingToken)
	if err != nil {
		return Lease{}, NodeFenced(err)
	}
	if n, err := upd.RowsAffected(); err != nil {
		return Lease{}, err
	} else if n != 1 {
		return Lease{}, ErrLeaseLost
	}
	out, err := scanIntent(r.tx.QueryRowContext(r.ctx, `SELECT `+intentColumns+` FROM publication_intents WHERE id=$1`, r.lease.IntentID))
	if err != nil {
		return Lease{}, err
	}
	if out.Lease == nil || out.Lease.WorkerID != r.lease.WorkerID || out.Lease.FencingToken != r.lease.FencingToken {
		return Lease{}, ErrLeaseLost
	}
	return *out.Lease, nil
}
