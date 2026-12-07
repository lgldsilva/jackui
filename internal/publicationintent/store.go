// Package publicationintent persists publication intents, their leases and the
// observed-digest and verification journals (tables of the shared schema,
// among migrations 0012-0024, applied by appdb.Migrate when a primary boots),
// and its Executor runs one intent's provider effects (upload, readback) under
// the intent lease and the node lease; those effects end at the intent
// lease's LOCAL deadline (start of the last confirmed renewal + TTL). It never
// deletes or mutates staged source files.
//
// EXPERIMENTAL and not wired: nothing in cmd/ constructs a Store or an
// Executor; publicationworker.Run is the Executor's only caller and is itself
// uncalled.
package publicationintent

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

var (
	ErrNotFound            = errors.New("publication intent not found")
	ErrConflict            = errors.New("publication intent conflict")
	ErrInvalid             = errors.New("invalid publication intent or transition")
	ErrLeaseUnavailable    = errors.New("publication intent lease unavailable")
	ErrLeaseLost           = errors.New("publication intent lease lost or fencing token stale")
	ErrVerificationBlocked = errors.New("exact immutable remote version verification unavailable")
	// ErrNodeMismatch: the claimer's node lease names a node other than the
	// intent's source node; only the source node may publish its bytes.
	ErrNodeMismatch = errors.New("publication intent belongs to another source node")
)

// ErrNodeLeaseLost is ErrLeaseLost because the claiming NODE instance lost
// its node lease (expired, released or taken over): it matches both
// ErrLeaseLost and nodelease.ErrLeaseLost.
var ErrNodeLeaseLost = fmt.Errorf("%w: %w", ErrLeaseLost, nodelease.ErrLeaseLost)

const (
	// nodeFenceSQLState is raised by the 0019 trigger when a write keeps an
	// intent lease without a live lease of the intent's source node.
	nodeFenceSQLState = "JKN01"
	// sourceBoundSQLState is raised by the 0021 guard when a source tuple is
	// already bound to another admitted origin.
	sourceBoundSQLState = "JKS01"
)

// sourceBound maps 0021's refusal of a second origin for one source tuple.
func sourceBound(err error) error {
	var coded interface{ SQLState() string }
	if errors.As(err, &coded) && coded.SQLState() == sourceBoundSQLState {
		return fmt.Errorf("%w: the source is already bound to another admitted origin", ErrSourceMismatch)
	}
	return err
}

// NodeFenced maps the 0019 fence refusal to ErrNodeLeaseLost (other errors
// pass through). It matches the driver error by its SQLSTATE method, so
// callers stay driver-agnostic; stores outside this package that write under
// an intent lease (the Drive upload journal) use it too.
func NodeFenced(err error) error {
	var coded interface{ SQLState() string }
	if errors.As(err, &coded) && coded.SQLState() == nodeFenceSQLState {
		return ErrNodeLeaseLost
	}
	return err
}

type State string

const (
	Staged         State = "staged"
	Publishing     State = "publishing"
	RemoteCreated  State = "remote_created"
	RemoteVerified State = "remote_verified"
	Failed         State = "failed"
)

const (
	EvidenceExactVersionFullRead = "exact_version_full_read"
	VisibilityVisible            = "visible"
	VisibilityUnavailable        = "unavailable"
	VisibilityStale              = "stale"
)

type Intent struct {
	ID              string
	IdempotencyKey  string
	OwnerID         int64
	SourceNodeID    string
	SourcePath      string
	AssetID         string
	AssetVersion    string
	DestinationID   string
	TargetAccountID string
	ContentSize     int64
	DigestAlgorithm string
	ContentDigest   string
	// EvidenceMode names the evidence the publication is held to
	// (EvidenceManifestSHA256 or EvidenceTorrentV1Pieces). Legacy rows written
	// before migration 0016 read back as manifest_sha256, the only mode that
	// existed. The mode never gates a state transition.
	EvidenceMode string
	// Origin is the admitted torrent_v1_pieces source identity, persisted in
	// publication_intent_origins before any I/O. NIL for manifest intents AND
	// for intents returned by Claim/leasedUpdate even in pieces mode — only
	// Get and Create hydrate it; the pieces executor captures Origin once
	// (from Get) and restores it on return; Origin is immutable (0016,
	// guarded by 0021), so it is not hydrated under lease.
	Origin       *OriginIdentity
	State        State
	Revision     int64
	FencingToken int64
	Remote       *RemoteObject
	Verification *Verification
	// Observed is the journaled observed evidence that closed remote_verified
	// in the pieces mode. Hydrated by every read (scanIntent); nil elsewhere.
	Observed  *ObservedEvidence
	Lease     *Lease
	Failure   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type RemoteObject struct {
	AccountID         string
	ObjectID          string
	Version           string // May be absent until provider capabilities are established.
	ChecksumAlgorithm string
	Checksum          string
}

type Verification struct {
	Method     string
	Algorithm  string
	Digest     string
	VerifiedAt time.Time
}

// ObservedEvidence is the durable observed evidence (torrent_v1_pieces
// only) that closed the intent: the JOURNALED observed digest (migration
// 0015) bound to the Drive revision it was journaled against, recorded by
// RecordObservedVerification — never by a caller-supplied digest. NIL for
// manifest intents and for any pieces intent not yet remote_verified.
type ObservedEvidence struct {
	Algorithm       string
	Digest          string
	DriveRevisionID string
	VerifiedAt      time.Time
}

type VisibilityObservation struct {
	IntentID       string
	NodeID         string
	Status         string
	Remote         *RemoteObject
	Evidence       *Verification
	ObservationSeq int64     // per-(intent,node) monotonic sequence; orders observations without trusting clocks
	ObservedAt     time.Time // informational timestamp; required, but never used for ordering
}

type Lease struct {
	IntentID     string
	WorkerID     string
	FencingToken int64
	Revision     int64
	ExpiresAt    time.Time
}

type Store struct{ db *sql.DB }

func NewPostgresStore(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, ErrInvalid
	}
	return &Store{db: db}, nil
}

const intentColumns = `id, idempotency_key, owner_id, source_node_id, source_path, asset_id, asset_version,
 destination_id, target_account_id, content_size, content_digest_algorithm, content_digest, evidence_mode, state, revision,
 remote_account_id, remote_object_id, remote_version, remote_checksum_algorithm, remote_checksum,
 verification_method, verification_algorithm, verification_digest, verified_at,
 observed_digest_algorithm, observed_digest, observed_drive_revision_id, observed_at,
 lease_owner, lease_expires_at, fencing_token, failure, created_at, updated_at`

func (s *Store) Create(ctx context.Context, in Intent) (Intent, error) {
	if !s.valid() || ctx == nil || !validInitial(in) {
		return Intent{}, ErrInvalid
	}
	// Empty EvidenceMode selects the manifest default — the only evidence the
	// pre-0016 path ever had — so existing callers keep their behavior
	// unchanged. Anything else is validated verbatim: an unknown or
	// wrong-case mode fails closed before any I/O.
	mode := in.EvidenceMode
	if mode == "" {
		mode = EvidenceManifestSHA256
	}
	// One transaction: the intent row and, for the observed mode, its admitted
	// origin are committed together or not at all — a torrent intent can never
	// exist without its origin, and a conflicting duplicate never leaves an
	// origin row behind.
	// READ COMMITTED explicitly: 0021's source-binding guard needs a fresh
	// snapshot after its advisory lock, whatever the server's default.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return Intent{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := `INSERT INTO publication_intents
	(id,idempotency_key,owner_id,source_node_id,source_path,asset_id,asset_version,destination_id,target_account_id,
	 content_size,content_digest_algorithm,content_digest,evidence_mode,state,revision)
	VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'staged',1)
	ON CONFLICT DO NOTHING RETURNING ` + intentColumns
	out, err := scanIntent(tx.QueryRowContext(ctx, q, in.ID, in.IdempotencyKey, in.OwnerID, in.SourceNodeID, in.SourcePath,
		in.AssetID, in.AssetVersion, in.DestinationID, in.TargetAccountID, in.ContentSize, strings.ToLower(in.DigestAlgorithm), strings.ToLower(in.ContentDigest), mode))
	if errors.Is(err, ErrNotFound) {
		return Intent{}, ErrConflict
	}
	if err != nil {
		return Intent{}, err
	}
	if mode == EvidenceTorrentV1Pieces {
		if _, err := tx.ExecContext(ctx, `INSERT INTO publication_intent_origins
		 (intent_id, owner_id, info_hash, file_index, file_offset, file_length)
		 VALUES ($1,$2,$3,$4,$5,$6)`,
			in.ID, in.OwnerID, in.Origin.InfoHash, in.Origin.FileIndex, in.Origin.Offset, in.Origin.Length); err != nil {
			return Intent{}, sourceBound(err)
		}
		out.Origin = &OriginIdentity{InfoHash: in.Origin.InfoHash, FileIndex: in.Origin.FileIndex, Offset: in.Origin.Offset, Length: in.Origin.Length}
	}
	if err := tx.Commit(); err != nil {
		return Intent{}, err
	}
	return out, nil
}

func (s *Store) Get(ctx context.Context, id string) (Intent, error) {
	if !s.valid() || ctx == nil || id == "" {
		return Intent{}, ErrInvalid
	}
	in, err := scanIntent(s.db.QueryRowContext(ctx, `SELECT `+intentColumns+` FROM publication_intents WHERE id=$1`, id))
	if err != nil {
		return Intent{}, err
	}
	// A torrent_v1_pieces intent always has exactly one admitted origin (the
	// composite PK in publication_intent_origins guarantees it): a mode that
	// says torrent without the row is a corrupt read and fails closed.
	if in.EvidenceMode == EvidenceTorrentV1Pieces {
		origin, err := scanOrigin(s.db.QueryRowContext(ctx, `SELECT intent_id, owner_id, info_hash, file_index, file_offset, file_length
		 FROM publication_intent_origins WHERE intent_id=$1`, id))
		if err != nil {
			return Intent{}, err
		}
		in.Origin = &origin
	}
	return in, nil
}

// Claim acquires a database lease and increments the fencing token. WorkerID
// must identify one worker process, not merely a node shared by several workers.
// node is the caller's live lease of its node identity: only the intent's
// SOURCE node may claim it (ErrNodeMismatch otherwise), the claim records the
// node lease on the row, and from then on the 0019 trigger fences every
// leased write on that node lease (ErrNodeLeaseLost once it is lost).
//
// Expiry is compared with clock_timestamp(), not now(): now() is frozen at the
// start of the statement, so a statement that waited on a row lock would
// otherwise judge the lease by the time it started waiting.
//
// Five parameters (over the ≤4 rule) on purpose: node and workerID are two
// distinct identities a caller must state explicitly, and every caller already
// passes them positionally; a request struct would hide a missing node behind
// a zero value that only fails at run time anyway.
func (s *Store) Claim(ctx context.Context, id string, node nodelease.Lease, workerID string, ttl time.Duration) (Intent, error) {
	if !s.valid() || ctx == nil || id == "" || !node.Valid() || strings.TrimSpace(workerID) == "" || !validTTL(ttl) {
		return Intent{}, ErrInvalid
	}
	// source_node_id is immutable (0019), so this read cannot go stale.
	var source string
	err := s.db.QueryRowContext(ctx, `SELECT source_node_id FROM publication_intents WHERE id=$1`, id).Scan(&source)
	if errors.Is(err, sql.ErrNoRows) {
		return Intent{}, ErrLeaseUnavailable
	}
	if err != nil {
		return Intent{}, err
	}
	if source != node.NodeID {
		return Intent{}, ErrNodeMismatch
	}
	q := `UPDATE publication_intents SET lease_owner=$2, lease_expires_at=clock_timestamp()+($3 * interval '1 second'),
	 lease_node_instance=$5, lease_node_epoch=$6,
	 fencing_token=fencing_token+1, revision=revision+1, updated_at=clock_timestamp()
	 WHERE id=$1 AND source_node_id=$4 AND state IN ('staged','publishing','remote_created')
	 AND (lease_expires_at IS NULL OR lease_expires_at<=clock_timestamp()) RETURNING ` + intentColumns
	in, err := scanIntent(s.db.QueryRowContext(ctx, q, id, workerID, ttl.Seconds(), node.NodeID, node.InstanceID, node.Epoch))
	if errors.Is(err, ErrNotFound) {
		return Intent{}, ErrLeaseUnavailable
	}
	return in, NodeFenced(err)
}

func (s *Store) Renew(ctx context.Context, lease Lease, ttl time.Duration) (Lease, error) {
	if !s.valid() || ctx == nil || !validLease(lease) || !validTTL(ttl) {
		return Lease{}, ErrInvalid
	}
	var out Lease
	err := s.db.QueryRowContext(ctx, `UPDATE publication_intents
SET lease_expires_at=clock_timestamp()+($5 * interval '1 second'), revision=revision+1, updated_at=clock_timestamp()
WHERE id=$1 AND lease_owner=$2 AND fencing_token=$3 AND revision=$4 AND lease_expires_at>clock_timestamp()
	 RETURNING id, lease_owner, fencing_token, revision, lease_expires_at`, lease.IntentID, lease.WorkerID, lease.FencingToken, lease.Revision, ttl.Seconds()).
		Scan(&out.IntentID, &out.WorkerID, &out.FencingToken, &out.Revision, &out.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Lease{}, ErrLeaseLost
	}
	return out, NodeFenced(err)
}

func (s *Store) Release(ctx context.Context, lease Lease) error {
	if !s.valid() || ctx == nil || !validLease(lease) {
		return ErrInvalid
	}
	result, err := s.db.ExecContext(ctx, `UPDATE publication_intents SET lease_owner=NULL, lease_expires_at=NULL,
	 revision=revision+1, updated_at=now() WHERE id=$1 AND lease_owner=$2 AND fencing_token=$3 AND revision=$4`,
		lease.IntentID, lease.WorkerID, lease.FencingToken, lease.Revision)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrLeaseLost
	}
	return nil
}

// StartPublishing advances a staged intent only under its current, unexpired
// DB lease. The lease fences DB commits; it cannot cancel provider I/O already
// started by a worker that later loses the lease.
func (s *Store) StartPublishing(ctx context.Context, lease Lease) (Intent, error) {
	if !s.valid() || ctx == nil || !validLease(lease) {
		return Intent{}, ErrInvalid
	}
	return s.leasedUpdate(ctx, lease, `state='publishing'`, nil, func(in Intent) error {
		if in.State != Staged {
			return ErrInvalid
		}
		return nil
	})
}

// RecordRemoteCreated stores provider-assigned identity only after an upload
// response or later account-scoped metadata lookup has supplied it. It
// intentionally permits an absent immutable version; such an object cannot
// advance to RemoteVerified.
func (s *Store) RecordRemoteCreated(ctx context.Context, lease Lease, remote RemoteObject) (Intent, error) {
	if !s.valid() || ctx == nil || !validLease(lease) || strings.TrimSpace(remote.AccountID) == "" || strings.TrimSpace(remote.ObjectID) == "" {
		return Intent{}, ErrInvalid
	}
	if (remote.ChecksumAlgorithm == "") != (remote.Checksum == "") {
		return Intent{}, ErrInvalid
	}
	if remote.ChecksumAlgorithm != "" && !validDigest(remote.ChecksumAlgorithm, remote.Checksum) {
		return Intent{}, ErrInvalid
	}
	set := `state='remote_created', remote_account_id=$5, remote_object_id=$6, remote_version=$7,
	 remote_checksum_algorithm=COALESCE($8,remote_checksum_algorithm), remote_checksum=COALESCE($9,remote_checksum)`
	args := []any{remote.AccountID, remote.ObjectID, nullable(remote.Version), nullable(strings.ToLower(remote.ChecksumAlgorithm)), nullableDigest(remote.ChecksumAlgorithm, remote.Checksum)}
	return s.leasedUpdate(ctx, lease, set, args, func(in Intent) error {
		if remote.AccountID != in.TargetAccountID {
			return ErrInvalid
		}
		if in.State == Publishing {
			return nil
		}
		if in.State != RemoteCreated || in.Remote == nil || in.Remote.AccountID != remote.AccountID || in.Remote.ObjectID != remote.ObjectID {
			return ErrInvalid
		}
		if in.Remote.Version != "" && in.Remote.Version != remote.Version {
			return ErrConflict
		}
		return nil
	})
}

// RecordVerification accepts only an explicit complete read of the exact
// immutable remote version and a digest using the same named algorithm as the
// staged source. It records a claim supplied by the caller; this package does
// not itself talk to or authenticate a provider.
func (s *Store) RecordVerification(ctx context.Context, lease Lease, evidence Verification) (Intent, error) {
	if !s.valid() || ctx == nil || !validLease(lease) || evidence.Method != EvidenceExactVersionFullRead || !validDigest(evidence.Algorithm, evidence.Digest) {
		return Intent{}, ErrInvalid
	}
	args := []any{evidence.Method, strings.ToLower(evidence.Algorithm), strings.ToLower(evidence.Digest)}
	return s.leasedUpdate(ctx, lease, `state='remote_verified', verification_method=$5, verification_algorithm=$6,
	 verification_digest=$7, verified_at=now()`, args, func(in Intent) error {
		if in.EvidenceMode == EvidenceTorrentV1Pieces {
			// The manifest rule would compare ContentDigest, which in the
			// observed mode is the METAINFO's digest (an admission artifact),
			// not the published content's. This door stays closed PERMANENTLY:
			// since fatia 3/3 the observed-evidence transition exists
			// (RecordObservedVerification, from the journaled digest plus a
			// checked readback verdict), and the manifest rule never closes a
			// pieces intent — the intent stays remote_created, its revision
			// untouched.
			return ErrVerificationBlocked
		}
		if in.State != RemoteCreated || in.Remote == nil || in.Remote.Version == "" {
			return ErrVerificationBlocked
		}
		if !strings.EqualFold(evidence.Algorithm, in.DigestAlgorithm) || !strings.EqualFold(evidence.Digest, in.ContentDigest) {
			return ErrInvalid
		}
		return nil
	})
}

func (s *Store) Fail(ctx context.Context, lease Lease, reason string) (Intent, error) {
	if !s.valid() || ctx == nil || !validLease(lease) || strings.TrimSpace(reason) == "" {
		return Intent{}, ErrInvalid
	}
	return s.leasedUpdate(ctx, lease, `state='failed', failure=$5`, []any{reason}, func(in Intent) error {
		if in.State == RemoteVerified || in.State == Failed {
			return ErrInvalid
		}
		return nil
	})
}

// RecordVisibility stores one node's independent observation. Ordering relies on
// ObservationSeq, a monotonic per-(intent,node) counter supplied by the observing
// node: a late-delivered older observation loses to a newer sequence regardless
// of arrival order, and a node with a skewed clock can neither overwrite newer
// observations nor block valid ones. A missing sequence or timestamp is rejected
// rather than substituted with the receipt time.
//
// MODE BRANCH: what a 'visible' observation is held to depends on the
// intent's evidence mode. A manifest intent compares the observation's
// evidence digest with the manifest digest (ContentDigest). A
// torrent_v1_pieces intent compares it with the JOURNALED OBSERVED digest
// recorded on the row (Observed — migration 0017): its ContentDigest is the
// METAINFO's digest, an admission artifact, and must never close an
// observation. A pieces intent whose row carries no observed evidence
// (not remote_verified through RecordObservedVerification) refuses every
// visible observation.
func (s *Store) RecordVisibility(ctx context.Context, obs VisibilityObservation) error {
	if !s.valid() || ctx == nil || obs.IntentID == "" || strings.TrimSpace(obs.NodeID) == "" || obs.ObservationSeq <= 0 || obs.ObservedAt.IsZero() || (obs.Status != VisibilityVisible && obs.Status != VisibilityUnavailable && obs.Status != VisibilityStale) {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	in, err := scanIntent(tx.QueryRowContext(ctx, `SELECT `+intentColumns+` FROM publication_intents WHERE id=$1 FOR SHARE`, obs.IntentID))
	if err != nil {
		return err
	}
	if in.State != RemoteVerified || in.Remote == nil {
		return ErrInvalid
	}
	var account, object, version, method, algorithm, digest any
	if obs.Status == VisibilityVisible {
		if obs.Remote == nil || obs.Evidence == nil || in.Remote == nil || in.Remote.Version == "" ||
			obs.Remote.AccountID != in.Remote.AccountID || obs.Remote.ObjectID != in.Remote.ObjectID || obs.Remote.Version != in.Remote.Version {
			return ErrInvalid
		}
		var wantMethod, wantAlgorithm, wantDigest string
		if in.EvidenceMode == EvidenceTorrentV1Pieces {
			if in.Observed == nil {
				return ErrInvalid
			}
			// The observed mode's OWN method and digest: an observation is held to
			// the journaled OBSERVED digest that closed the intent, never to the
			// metainfo's digest in ContentDigest, and never to the manifest rule's
			// exact_version_full_read method.
			wantMethod, wantAlgorithm, wantDigest = EvidenceObservedFullReadV1, in.Observed.Algorithm, in.Observed.Digest
		} else {
			wantMethod, wantAlgorithm, wantDigest = EvidenceExactVersionFullRead, in.DigestAlgorithm, in.ContentDigest
		}
		if obs.Evidence.Method != wantMethod || !strings.EqualFold(obs.Evidence.Algorithm, wantAlgorithm) || !strings.EqualFold(obs.Evidence.Digest, wantDigest) {
			return ErrInvalid
		}
		account, object, version = obs.Remote.AccountID, obs.Remote.ObjectID, obs.Remote.Version
		method, algorithm, digest = obs.Evidence.Method, strings.ToLower(obs.Evidence.Algorithm), strings.ToLower(obs.Evidence.Digest)
	}
	observedAt := obs.ObservedAt.UTC()
	result, err := tx.ExecContext(ctx, `INSERT INTO publication_visibility
	 (intent_id,node_id,status,remote_account_id,remote_object_id,remote_version,evidence_method,evidence_algorithm,evidence_digest,observation_seq,observed_at)
	 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
	 ON CONFLICT (intent_id,node_id) DO UPDATE SET status=EXCLUDED.status, remote_account_id=EXCLUDED.remote_account_id,
	 remote_object_id=EXCLUDED.remote_object_id, remote_version=EXCLUDED.remote_version, evidence_method=EXCLUDED.evidence_method,
	 evidence_algorithm=EXCLUDED.evidence_algorithm, evidence_digest=EXCLUDED.evidence_digest, observation_seq=EXCLUDED.observation_seq, observed_at=EXCLUDED.observed_at
	 WHERE publication_visibility.observation_seq < EXCLUDED.observation_seq`,
		obs.IntentID, obs.NodeID, obs.Status, account, object, version, method, algorithm, digest, obs.ObservationSeq, observedAt)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return tx.Commit()
}

func (s *Store) Visibilities(ctx context.Context, id string) ([]VisibilityObservation, error) {
	if !s.valid() || ctx == nil || id == "" {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT intent_id,node_id,status,remote_account_id,remote_object_id,remote_version,
	 evidence_method,evidence_algorithm,evidence_digest,observation_seq,observed_at FROM publication_visibility WHERE intent_id=$1 ORDER BY node_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VisibilityObservation{}
	for rows.Next() {
		var o VisibilityObservation
		var account, object, version, method, algorithm, digest sql.NullString
		if err := rows.Scan(&o.IntentID, &o.NodeID, &o.Status, &account, &object, &version, &method, &algorithm, &digest, &o.ObservationSeq, &o.ObservedAt); err != nil {
			return nil, err
		}
		if account.Valid {
			o.Remote = &RemoteObject{AccountID: account.String, ObjectID: object.String, Version: version.String}
		}
		if method.Valid {
			o.Evidence = &Verification{Method: method.String, Algorithm: algorithm.String, Digest: digest.String}
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// leasedUpdate runs a CAS commit under the lease. The expiry check uses
// clock_timestamp() after the FOR UPDATE row lock has been acquired: the lease
// may have expired while this transaction waited for the lock, and now() would
// still report the time the wait started.
func (s *Store) leasedUpdate(ctx context.Context, lease Lease, set string, args []any, validate func(Intent) error) (Intent, error) {
	if ctx == nil || !validLease(lease) {
		return Intent{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Intent{}, err
	}
	defer func() { _ = tx.Rollback() }()
	in, err := scanIntent(tx.QueryRowContext(ctx, `SELECT `+intentColumns+` FROM publication_intents WHERE id=$1 FOR UPDATE`, lease.IntentID))
	if err != nil {
		return Intent{}, err
	}
	if in.Lease == nil || in.Lease.WorkerID != lease.WorkerID || in.Lease.FencingToken != lease.FencingToken || in.Revision != lease.Revision {
		return Intent{}, ErrLeaseLost
	}
	if err := validate(in); err != nil {
		return Intent{}, err
	}
	query := `UPDATE publication_intents SET ` + set + `, revision=revision+1, updated_at=now() WHERE id=$1 AND revision=$2 AND lease_owner=$3 AND fencing_token=$4 AND lease_expires_at>clock_timestamp()`
	params := []any{lease.IntentID, lease.Revision, lease.WorkerID, lease.FencingToken}
	params = append(params, args...)
	res, err := tx.ExecContext(ctx, query, params...)
	if err != nil {
		return Intent{}, NodeFenced(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Intent{}, err
	}
	if n != 1 {
		return Intent{}, ErrLeaseLost
	}
	out, err := scanIntent(tx.QueryRowContext(ctx, `SELECT `+intentColumns+` FROM publication_intents WHERE id=$1`, lease.IntentID))
	if err != nil {
		return Intent{}, err
	}
	if err := tx.Commit(); err != nil {
		return Intent{}, err
	}
	return out, nil
}

func scanIntent(row interface{ Scan(...any) error }) (Intent, error) {
	var in Intent
	var ra, ro, rv, rca, rc sql.NullString
	var vm, va, vd, failure sql.NullString
	var verifiedAt, leaseExpires sql.NullTime
	var leaseOwner sql.NullString
	var oa, od, odr sql.NullString
	var observedAt sql.NullTime
	err := row.Scan(&in.ID, &in.IdempotencyKey, &in.OwnerID, &in.SourceNodeID, &in.SourcePath, &in.AssetID, &in.AssetVersion, &in.DestinationID,
		&in.TargetAccountID, &in.ContentSize, &in.DigestAlgorithm, &in.ContentDigest, &in.EvidenceMode, &in.State, &in.Revision, &ra, &ro, &rv, &rca, &rc, &vm, &va, &vd, &verifiedAt, &oa, &od, &odr, &observedAt, &leaseOwner, &leaseExpires, &in.FencingToken, &failure, &in.CreatedAt, &in.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Intent{}, ErrNotFound
		}
		return Intent{}, err
	}
	// Fail closed on an unknown persisted mode instead of silently degrading
	// the read to another evidence kind.
	if !knownEvidenceMode(in.EvidenceMode) {
		return Intent{}, ErrInvalid
	}
	if ra.Valid {
		if !ro.Valid {
			return Intent{}, ErrInvalid
		}
		in.Remote = &RemoteObject{AccountID: ra.String, ObjectID: ro.String}
		if rv.Valid {
			in.Remote.Version = rv.String
		}
		if rca.Valid {
			in.Remote.ChecksumAlgorithm = rca.String
			in.Remote.Checksum = rc.String
		}
	}
	if vm.Valid {
		if !va.Valid || !vd.Valid || !verifiedAt.Valid {
			return Intent{}, ErrInvalid
		}
		in.Verification = &Verification{Method: vm.String, Algorithm: va.String, Digest: vd.String, VerifiedAt: verifiedAt.Time}
	}
	if od.Valid {
		// The four observed_* columns are NULL together or set together
		// (0017's parity CHECK); a row that half-reports them is corrupt.
		if !oa.Valid || !odr.Valid || !observedAt.Valid {
			return Intent{}, ErrInvalid
		}
		in.Observed = &ObservedEvidence{Algorithm: oa.String, Digest: od.String, DriveRevisionID: odr.String, VerifiedAt: observedAt.Time}
	}
	if leaseOwner.Valid {
		if !leaseExpires.Valid {
			return Intent{}, ErrInvalid
		}
		in.Lease = &Lease{IntentID: in.ID, WorkerID: leaseOwner.String, FencingToken: in.FencingToken, Revision: in.Revision, ExpiresAt: leaseExpires.Time}
	}
	if failure.Valid {
		in.Failure = failure.String
	}
	in.DigestAlgorithm = strings.ToLower(in.DigestAlgorithm)
	in.ContentDigest = strings.ToLower(in.ContentDigest)
	return in, nil
}

func validEvidenceMode(mode string, origin *OriginIdentity) bool {
	switch mode {
	case EvidenceManifestSHA256:
		// A manifest intent's digest is independent of any source identity: an
		// origin attached to it is a contradiction, not a decoration.
		return origin == nil
	case EvidenceTorrentV1Pieces:
		// The schema floor (file_length > 0) is stricter than OriginIdentity
		// itself; a zero-length origin would only fail at INSERT, after the
		// transaction opened, so it is rejected here first.
		return origin != nil && origin.valid() && origin.Length > 0
	default:
		return false
	}
}

// knownEvidenceMode is the read-side floor: the mode alone must be one of the
// two v1 modes, regardless of origin (the origin is joined separately on the
// torrent path). Anything else is a corrupt row.
func knownEvidenceMode(mode string) bool {
	return mode == EvidenceManifestSHA256 || mode == EvidenceTorrentV1Pieces
}

func (s *Store) valid() bool { return s != nil && s.db != nil }
func validInitial(i Intent) bool {
	mode := i.EvidenceMode
	if mode == "" {
		mode = EvidenceManifestSHA256
	}
	return i.ID != "" && i.IdempotencyKey != "" && i.OwnerID >= 0 && nodelease.ValidNodeID(i.SourceNodeID) && i.SourcePath != "" && i.AssetID != "" && i.AssetVersion != "" && i.DestinationID != "" && i.TargetAccountID != "" && i.ContentSize >= 0 && validDigest(i.DigestAlgorithm, i.ContentDigest) &&
		validEvidenceMode(mode, i.Origin) &&
		// The observed-digest journal (0015) floors the pass owner at > 0;
		// refusing owner 0 in the pieces mode at admission is more honest
		// than failing later, mid-publish, at the journal.
		(mode != EvidenceTorrentV1Pieces || validPiecesInitial(i))
}

// validPiecesInitial is the pieces-mode admission floor beyond the origin
// itself. Execute refuses a non-SHA-256 intent before the claim and the
// published bytes are exactly the origin's, so an intent failing either rule
// could never be claimed (nor failed) or never pass the readback's size
// check: admitting it would leave the worker retrying it forever.
func validPiecesInitial(i Intent) bool {
	return i.OwnerID > 0 && strings.ToLower(i.DigestAlgorithm) == "sha256" && i.Origin != nil && i.ContentSize == i.Origin.Length
}

// scanOrigin reconstructs one persisted OriginIdentity. A row that no longer
// satisfies the identity's own floor is a corrupt journal and fails closed.
func scanOrigin(row interface{ Scan(...any) error }) (OriginIdentity, error) {
	var o OriginIdentity
	var intentID string
	var ownerID int64
	if err := row.Scan(&intentID, &ownerID, &o.InfoHash, &o.FileIndex, &o.Offset, &o.Length); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return OriginIdentity{}, ErrNotFound
		}
		return OriginIdentity{}, err
	}
	if intentID == "" || ownerID < 0 || !o.valid() || o.Length <= 0 {
		return OriginIdentity{}, ErrInvalid
	}
	return o, nil
}
func validDigest(algorithm, digest string) bool {
	want := 0
	switch strings.ToLower(algorithm) {
	case "md5":
		want = 16
	case "sha1":
		want = 20
	case "sha256":
		want = 32
	default:
		return false
	}
	b, err := hex.DecodeString(digest)
	return err == nil && len(b) == want
}
func validTTL(ttl time.Duration) bool {
	return ttl >= time.Second && ttl <= time.Hour && ttl%time.Second == 0
}
func validLease(l Lease) bool {
	return l.IntentID != "" && l.WorkerID != "" && l.FencingToken > 0 && l.Revision > 0
}
func nullable(v string) any {
	if v == "" {
		return nil
	}
	return v
}
func nullableDigest(algorithm, value string) any {
	if algorithm == "" {
		return nil
	}
	return strings.ToLower(value)
}
