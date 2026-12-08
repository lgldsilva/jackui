package publicationintent

import (
	"database/sql"
	"strings"
)

// intentNullables holds the nullable columns of a publication_intents row
// while scanIntent reads it.
type intentNullables struct {
	ra, ro, rv, rca, rc      sql.NullString
	vm, va, vd, failure      sql.NullString
	verifiedAt, leaseExpires sql.NullTime
	leaseOwner               sql.NullString
	oa, od, odr              sql.NullString
	observedAt               sql.NullTime
	seedDownload             sql.NullInt64
}

// apply rebuilds the optional parts of the intent from the nullable columns,
// failing closed (ErrInvalid) on a row that half-reports any of them.
func (n *intentNullables) apply(in *Intent) error {
	if err := n.applyRemote(in); err != nil {
		return err
	}
	if err := n.applyVerification(in); err != nil {
		return err
	}
	if err := n.applyObserved(in); err != nil {
		return err
	}
	if err := n.applyLease(in); err != nil {
		return err
	}
	if n.failure.Valid {
		in.Failure = n.failure.String
	}
	if n.seedDownload.Valid {
		id := n.seedDownload.Int64
		in.SeedDownloadID = &id
	}
	return nil
}

func (n *intentNullables) applyRemote(in *Intent) error {
	if !n.ra.Valid {
		return nil
	}
	if !n.ro.Valid {
		return ErrInvalid
	}
	in.Remote = &RemoteObject{AccountID: n.ra.String, ObjectID: n.ro.String}
	if n.rv.Valid {
		in.Remote.Version = n.rv.String
	}
	if n.rca.Valid {
		in.Remote.ChecksumAlgorithm = n.rca.String
		in.Remote.Checksum = n.rc.String
	}
	return nil
}

func (n *intentNullables) applyVerification(in *Intent) error {
	if !n.vm.Valid {
		return nil
	}
	if !n.va.Valid || !n.vd.Valid || !n.verifiedAt.Valid {
		return ErrInvalid
	}
	in.Verification = &Verification{Method: n.vm.String, Algorithm: n.va.String, Digest: n.vd.String, VerifiedAt: n.verifiedAt.Time}
	return nil
}

func (n *intentNullables) applyObserved(in *Intent) error {
	if !n.od.Valid {
		return nil
	}
	// The four observed_* columns are NULL together or set together
	// (0017's parity CHECK); a row that half-reports them is corrupt.
	if !n.oa.Valid || !n.odr.Valid || !n.observedAt.Valid {
		return ErrInvalid
	}
	in.Observed = &ObservedEvidence{Algorithm: n.oa.String, Digest: n.od.String, DriveRevisionID: n.odr.String, VerifiedAt: n.observedAt.Time}
	return nil
}

func (n *intentNullables) applyLease(in *Intent) error {
	if !n.leaseOwner.Valid {
		return nil
	}
	if !n.leaseExpires.Valid {
		return ErrInvalid
	}
	in.Lease = &Lease{IntentID: in.ID, WorkerID: n.leaseOwner.String, FencingToken: in.FencingToken, Revision: in.Revision, ExpiresAt: n.leaseExpires.Time}
	return nil
}

// validVisibilityStatus reports whether status is one of the three
// visibility statuses.
func validVisibilityStatus(status string) bool {
	return status == VisibilityVisible || status == VisibilityUnavailable || status == VisibilityStale
}

// visibilityColumns are the remote and evidence columns of a visibility row:
// all nil (SQL NULL) unless the observation is 'visible'.
type visibilityColumns struct {
	account, object, version, method, algorithm, digest any
}

// visibleColumns checks a 'visible' observation against the verified intent
// and returns the columns it records.
func visibleColumns(in Intent, obs VisibilityObservation) (visibilityColumns, error) {
	if obs.Remote == nil || obs.Evidence == nil || in.Remote == nil || in.Remote.Version == "" ||
		obs.Remote.AccountID != in.Remote.AccountID || obs.Remote.ObjectID != in.Remote.ObjectID || obs.Remote.Version != in.Remote.Version {
		return visibilityColumns{}, ErrInvalid
	}
	wantMethod, wantAlgorithm, wantDigest, err := wantedVisibilityEvidence(in)
	if err != nil {
		return visibilityColumns{}, err
	}
	if obs.Evidence.Method != wantMethod || !strings.EqualFold(obs.Evidence.Algorithm, wantAlgorithm) || !strings.EqualFold(obs.Evidence.Digest, wantDigest) {
		return visibilityColumns{}, ErrInvalid
	}
	return visibilityColumns{
		account: obs.Remote.AccountID, object: obs.Remote.ObjectID, version: obs.Remote.Version,
		method: obs.Evidence.Method, algorithm: strings.ToLower(obs.Evidence.Algorithm), digest: strings.ToLower(obs.Evidence.Digest),
	}, nil
}

// wantedVisibilityEvidence is the evidence a 'visible' observation is held to,
// by the intent's evidence mode.
func wantedVisibilityEvidence(in Intent) (method, algorithm, digest string, err error) {
	if in.EvidenceMode != EvidenceTorrentV1Pieces {
		return EvidenceExactVersionFullRead, in.DigestAlgorithm, in.ContentDigest, nil
	}
	if in.Observed == nil {
		return "", "", "", ErrInvalid
	}
	// The observed mode's OWN method and digest: an observation is held to
	// the journaled OBSERVED digest that closed the intent, never to the
	// metainfo's digest in ContentDigest, and never to the manifest rule's
	// exact_version_full_read method.
	return EvidenceObservedFullReadV1, in.Observed.Algorithm, in.Observed.Digest, nil
}
