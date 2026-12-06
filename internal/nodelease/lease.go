// Package nodelease is the node-identity lease for a multi-node deployment:
// at most ONE live process instance may act as a given node_id, and every
// acquisition advances a per-node epoch that node-scoped writes can fence
// on. EXPERIMENTAL and not wired: publicationintent (0019) and nodedownloads
// (0020) fence their writes on it and publicationworker renews one it is
// given, but nothing in cmd/ or the workers acquires one.
//
// What it proves: two processes configured with the same node_id cannot both
// hold the lease while it is live (the second gets ErrNodeBusy); a holder
// whose lease expired or was taken over is refused on Renew/Release/Fence
// (ErrLeaseLost); every acquisition gets a fresh random instance id, so a
// (node, instance, epoch) triple is never reused; the epoch only grows —
// writers outside this package included (0018 guards UPDATE, DELETE and
// TRUNCATE). Expiry is judged by the DATABASE clock (clock_timestamp()), never
// a node's.
//
// What it does NOT prove: that a lost holder stopped its external effects
// (torrent peers, file moves, Drive calls) — the lease fences database
// commits only; that the epoch survives a database restore from an older
// snapshot (it regresses with it: a separate, fenced recovery operation);
// that raw SQL cannot break EXCLUSION (the guards protect epoch
// monotonicity, not lease_expires_at) or that a schema owner cannot disable
// them; or that a node_id names the machine it claims to.
package nodelease

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"time"
)

var (
	ErrInvalid   = errors.New("nodelease: invalid argument")
	ErrNodeBusy  = errors.New("nodelease: node identity held by a live instance")
	ErrLeaseLost = errors.New("nodelease: lease lost")
)

// Lease is one instance's hold on a node identity. ExpiresAt is on the
// DATABASE clock: comparing it with the local time.Now() adds clock skew, so
// a holder should treat (call start + ttl) as its local deadline instead.
type Lease struct {
	NodeID     string
	InstanceID string
	Epoch      int64
	ExpiresAt  time.Time
}

// Store persists node leases in PostgreSQL (migration 0018, node_instances).
type Store struct{ db *sql.DB }

func New(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, ErrInvalid
	}
	return &Store{db: db}, nil
}

// MinTTL and MaxTTL bound the TTL Acquire and Renew accept.
const (
	MinTTL = time.Second
	MaxTTL = 10 * time.Minute
)

var nodeIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidNodeID reports whether id is an acceptable node identity: lowercase
// ASCII letters, digits and '-', starting with a letter or digit, at most 63
// characters (the same rule the 0018 CHECK enforces).
func ValidNodeID(id string) bool { return nodeIDPattern.MatchString(id) }

func validTTL(ttl time.Duration) bool { return ttl >= MinTTL && ttl <= MaxTTL }

func validLease(l Lease) bool {
	return ValidNodeID(l.NodeID) && strings.TrimSpace(l.InstanceID) != "" && l.Epoch > 0
}

// Valid reports whether l is well-formed (valid node id, an instance id, a
// positive epoch). It says nothing about whether l is still live.
func (l Lease) Valid() bool { return validLease(l) }

func (s *Store) valid() bool { return s != nil && s.db != nil }

const leaseColumns = `node_id, instance_id, epoch, lease_expires_at`

func scanLease(row *sql.Row) (Lease, error) {
	var l Lease
	err := row.Scan(&l.NodeID, &l.InstanceID, &l.Epoch, &l.ExpiresAt)
	return l, err
}

// Acquire takes the node identity under a freshly generated instance id. A
// fresh node starts at epoch 1; a node whose lease expired (or was released)
// is taken over with epoch+1. A live lease — even one held by this same
// process — is ErrNodeBusy: a holder extends its lease with Renew, never
// Acquire.
//
// Expiry is judged with clock_timestamp() AFTER any row-lock wait (ON
// CONFLICT DO UPDATE re-evaluates its WHERE on the latest row version), so a
// takeover that waited behind a fenced commit judges the lease at the time
// it actually gets the row.
func (s *Store) Acquire(ctx context.Context, nodeID string, ttl time.Duration) (Lease, error) {
	if !s.valid() || ctx == nil || !ValidNodeID(nodeID) || !validTTL(ttl) {
		return Lease{}, ErrInvalid
	}
	instanceID, err := newInstanceID()
	if err != nil {
		return Lease{}, err
	}
	l, err := scanLease(s.db.QueryRowContext(ctx, `INSERT INTO node_instances
	 (node_id, instance_id, epoch, lease_expires_at, acquired_at, renewed_at)
	 VALUES ($1, $2, 1, clock_timestamp() + ($3 * interval '1 second'), clock_timestamp(), clock_timestamp())
	 ON CONFLICT (node_id) DO UPDATE SET instance_id = EXCLUDED.instance_id, epoch = node_instances.epoch + 1,
	  lease_expires_at = clock_timestamp() + ($3 * interval '1 second'),
	  acquired_at = clock_timestamp(), renewed_at = clock_timestamp()
	 WHERE node_instances.lease_expires_at <= clock_timestamp()
	 RETURNING `+leaseColumns, nodeID, instanceID, ttl.Seconds()))
	if errors.Is(err, sql.ErrNoRows) {
		return Lease{}, ErrNodeBusy
	}
	return l, err
}

// newInstanceID returns 128 random bits, hex-encoded.
func newInstanceID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// Renew extends the caller's live lease. An expired lease is lost even if
// nobody took it over yet: another instance may be acquiring it right now.
// Expiry is judged AFTER the row lock is obtained (withLiveRow), so a Renew
// that waited behind the holder's own Fence past the expiry is refused
// instead of resurrecting the lease.
func (s *Store) Renew(ctx context.Context, l Lease, ttl time.Duration) (Lease, error) {
	if !s.valid() || ctx == nil || !validLease(l) || !validTTL(ttl) {
		return Lease{}, ErrInvalid
	}
	var out Lease
	err := s.withLiveRow(ctx, l, func(tx *sql.Tx) error {
		var err error
		out, err = scanLease(tx.QueryRowContext(ctx, `UPDATE node_instances
		 SET lease_expires_at = clock_timestamp() + ($2 * interval '1 second'), renewed_at = clock_timestamp()
		 WHERE node_id = $1 RETURNING `+leaseColumns, l.NodeID, ttl.Seconds()))
		return err
	})
	return out, err
}

// Release frees the identity now. The row (and its epoch) is kept, so the
// next holder still advances the epoch past everything this one fenced.
// Like Renew, it judges expiry after the row lock: an already-expired lease
// is ErrLeaseLost.
func (s *Store) Release(ctx context.Context, l Lease) error {
	if !s.valid() || ctx == nil || !validLease(l) {
		return ErrInvalid
	}
	return s.withLiveRow(ctx, l, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE node_instances SET lease_expires_at = clock_timestamp() WHERE node_id = $1`, l.NodeID)
		return err
	})
}

// withLiveRow runs fn in a transaction that first locks l's row and only
// THEN checks, with clock_timestamp(), that l still holds a live lease.
// Putting the expiry test in the locking statement's WHERE is not enough:
// when the statement waits behind a share lock (a Fence) whose transaction
// commits WITHOUT changing the row, PostgreSQL does not re-evaluate the
// WHERE, so a lease that expired during the wait would still match.
func (s *Store) withLiveRow(ctx context.Context, l Lease, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var live bool
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM node_instances
	 WHERE node_id = $1 AND instance_id = $2 AND epoch = $3 FOR NO KEY UPDATE`, l.NodeID, l.InstanceID, l.Epoch).Scan(new(int))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrLeaseLost
	}
	if err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT lease_expires_at > clock_timestamp() FROM node_instances WHERE node_id = $1`,
		l.NodeID).Scan(&live); err != nil {
		return err
	}
	if !live {
		return ErrLeaseLost
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Fence proves, inside the caller's transaction, that l is still the live
// holder, and keeps the node row share-locked until that transaction ends: a
// takeover (Acquire) waits for the fenced commit instead of interleaving with
// it. The check happens at Fence time; a lease that expires while the
// transaction is still open does not abort it.
//
// The share lock holds off, for as long as the transaction lives, both a
// takeover and the holder's OWN Renew/Release (which then judge expiry when
// they finally get the row). Never call Renew/Release from the goroutine that
// still has its own fenced transaction open: that call waits on a lock only
// its own caller can release, PostgreSQL cannot see it as a deadlock (the
// other connection is idle in transaction), and it hangs until ctx ends.
// Callers bound fenced transactions well inside the TTL (e.g. SET LOCAL
// lock_timeout and a context deadline) because nothing here does.
func (s *Store) Fence(ctx context.Context, tx *sql.Tx, l Lease) error {
	if !s.valid() || ctx == nil || tx == nil || !validLease(l) {
		return ErrInvalid
	}
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM node_instances
	 WHERE node_id = $1 AND instance_id = $2 AND epoch = $3 AND lease_expires_at > clock_timestamp()
	 FOR SHARE`, l.NodeID, l.InstanceID, l.Epoch).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrLeaseLost
	}
	return err
}
