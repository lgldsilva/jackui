// Package nodedownloads is the node-owned download queue (migration 0020):
// every job belongs to exactly one node, only a live instance of that node
// can claim it, and every write under a claim is fenced in the database on
// that instance's node lease (internal/nodelease). EXPERIMENTAL and not
// wired: the legacy downloads queue and worker are unchanged.
//
// What it proves: a node never sees or claims another node's jobs; two
// workers of one instance never claim the same job; a restarted instance
// (newer epoch) re-claims its predecessor's active jobs with a higher fencing
// token, and the predecessor's commits are refused (ErrLeaseLost) — also
// when its node lease merely expired. In the database, also for raw SQL: a
// job never changes id, node, user, torrent, file or queue position; a claim
// can only name the node's current live instance, is never dropped, and only
// moves to a newer epoch with a higher token; the token changes only with a
// claim; a finished job's state, claim and token are final; an active job
// cannot be deleted or truncated away (nor changed at all while its holder
// is dead, until the node's next instance re-claims it).
//
// What it does NOT prove: who the writer is — anyone with write access can
// copy the live (instance_id, epoch) from node_instances and act under it
// (the guards keep ownership monotonic, not secret); that a fenced instance
// stopped its external effects (torrent I/O, file moves) — the fence covers
// database commits only, so callers check the fencing token on their own side
// effects; or a database restore that rolls node_instances back (nodelease).
// There is no cancel-while-queued or graceful hand-back yet.
package nodedownloads

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

var (
	ErrInvalid  = errors.New("nodedownloads: invalid argument or transition")
	ErrNoJob    = errors.New("nodedownloads: no claimable job")
	ErrConflict = errors.New("nodedownloads: job already queued or active")
	// ErrNotHeld: the job is not held by the caller (missing, on another node,
	// not claimed yet). Unlike ErrLeaseLost it says nothing about the
	// caller's node lease, so a worker must not give up its node over it.
	ErrNotHeld = errors.New("nodedownloads: job not held by this instance")
	// ErrLeaseLost: the caller's node instance lost the job (a newer instance
	// of its node claimed it) or its node lease is not live.
	ErrLeaseLost = fmt.Errorf("nodedownloads: job claim lost: %w", nodelease.ErrLeaseLost)
)

type State string

const (
	Queued    State = "queued"
	Active    State = "active"
	Completed State = "completed"
	Failed    State = "failed"
	Cancelled State = "cancelled"
)

// Job is one node-owned download. FileIndex uses the legacy queue's
// sentinels: -1 best file, -2 whole torrent.
type Job struct {
	ID            int64
	NodeID        string
	UserID        int64
	InfoHash      string
	FileIndex     int
	State         State
	FencingToken  int64
	ClaimInstance string
	ClaimEpoch    int64
}

type Store struct{ db *sql.DB }

func New(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, ErrInvalid
	}
	return &Store{db: db}, nil
}

var infoHashPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

const (
	jobColumns = `id, node_id, user_id, info_hash, file_index, state, fencing_token,
	 COALESCE(claim_instance, ''), COALESCE(claim_epoch, 0)`
	nodeFenceSQLState = "JKN01"
	uniqueSQLState    = "23505"
)

type scanner interface{ Scan(...any) error }

func scanJob(row scanner) (Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.NodeID, &j.UserID, &j.InfoHash, &j.FileIndex, &j.State, &j.FencingToken, &j.ClaimInstance, &j.ClaimEpoch)
	return j, err
}

// sqlState returns the driver error's SQLSTATE without importing a driver.
func sqlState(err error) string {
	var coded interface{ SQLState() string }
	if errors.As(err, &coded) {
		return coded.SQLState()
	}
	return ""
}

func fenced(err error) error {
	if sqlState(err) == nodeFenceSQLState {
		return ErrLeaseLost
	}
	return err
}

// Enqueue adds a queued, unclaimed job for j.NodeID. A second live job for
// the same (node, user, torrent, file) is ErrConflict.
func (s *Store) Enqueue(ctx context.Context, j Job) (Job, error) {
	if s == nil || ctx == nil || !nodelease.ValidNodeID(j.NodeID) || j.UserID < 0 || !infoHashPattern.MatchString(j.InfoHash) ||
		j.FileIndex < -2 || (j.State != "" && j.State != Queued) || j.ClaimInstance != "" || j.ClaimEpoch != 0 || j.FencingToken != 0 {
		return Job{}, ErrInvalid
	}
	out, err := scanJob(s.db.QueryRowContext(ctx, `INSERT INTO node_downloads (node_id, user_id, info_hash, file_index, state)
	 VALUES ($1, $2, $3, $4, 'queued') RETURNING `+jobColumns, j.NodeID, j.UserID, j.InfoHash, j.FileIndex))
	if sqlState(err) == uniqueSQLState {
		return Job{}, ErrConflict
	}
	return out, err
}

// ClaimNext claims the oldest job of l's node that is queued or still active
// under an OLDER instance of the node, for l's instance, with a new fencing
// token. ErrNoJob when there is none; ErrLeaseLost when l is not the node's
// live lease (the database fence decides).
func (s *Store) ClaimNext(ctx context.Context, l nodelease.Lease) (Job, error) {
	if s == nil || ctx == nil || !l.Valid() {
		return Job{}, ErrInvalid
	}
	j, err := scanJob(s.db.QueryRowContext(ctx, `UPDATE node_downloads
	 SET state = 'active', claim_instance = $2, claim_epoch = $3, fencing_token = fencing_token + 1, updated_at = clock_timestamp()
	 WHERE id = (SELECT id FROM node_downloads
	  WHERE node_id = $1 AND (state = 'queued' OR (state = 'active' AND claim_epoch < $3))
	  ORDER BY created_at, id LIMIT 1 FOR UPDATE SKIP LOCKED)
	 RETURNING `+jobColumns, l.NodeID, l.InstanceID, l.Epoch))
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, s.noJobOrLost(ctx, l)
	}
	return j, fenced(err)
}

// noJobOrLost tells "nothing to claim" from "l is not the node's live
// lease": a dead lease must not look like an idle queue.
func (s *Store) noJobOrLost(ctx context.Context, l nodelease.Lease) error {
	var live bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM node_instances
	 WHERE node_id = $1 AND instance_id = $2 AND epoch = $3 AND lease_expires_at > clock_timestamp())`,
		l.NodeID, l.InstanceID, l.Epoch).Scan(&live)
	if err != nil {
		return err
	}
	if !live {
		return ErrLeaseLost
	}
	return ErrNoJob
}

// SetState finishes an active job held by l: completed, failed or cancelled.
func (s *Store) SetState(ctx context.Context, l nodelease.Lease, id int64, to State) (Job, error) {
	if s == nil || ctx == nil || !l.Valid() || id <= 0 || (to != Completed && to != Failed && to != Cancelled) {
		return Job{}, ErrInvalid
	}
	j, err := scanJob(s.db.QueryRowContext(ctx, `UPDATE node_downloads SET state = $5, updated_at = clock_timestamp()
	 WHERE id = $1 AND node_id = $2 AND claim_instance = $3 AND claim_epoch = $4 AND state = 'active'
	 RETURNING `+jobColumns, id, l.NodeID, l.InstanceID, l.Epoch, string(to)))
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, s.whyNotHeld(ctx, l, id)
	}
	return j, fenced(err)
}

// whyNotHeld classifies a SetState that matched no row: a missing job is
// ErrNoJob; one this instance finished, ErrInvalid; one a NEWER instance of
// the caller's node claimed, ErrLeaseLost; anything else (another node, not
// claimed yet, an older claim), ErrNotHeld.
func (s *Store) whyNotHeld(ctx context.Context, l nodelease.Lease, id int64) error {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM node_downloads WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoJob
	}
	if err != nil {
		return err
	}
	switch {
	case j.NodeID != l.NodeID:
		return ErrNotHeld
	case j.ClaimInstance == l.InstanceID && j.ClaimEpoch == l.Epoch:
		return ErrInvalid // held by l, but no longer active
	case j.ClaimEpoch > l.Epoch:
		return ErrLeaseLost
	default:
		return ErrNotHeld
	}
}

// ForNode lists one node's jobs, oldest first.
func (s *Store) ForNode(ctx context.Context, nodeID string) ([]Job, error) {
	if s == nil || ctx == nil || !nodelease.ValidNodeID(nodeID) {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobColumns+` FROM node_downloads WHERE node_id = $1 ORDER BY created_at, id`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}
