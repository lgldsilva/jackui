package publicationintent

import (
	"context"
	"database/sql"
	"errors"

	"github.com/lgldsilva/jackui/internal/publicationpieces"
)

// ResumeCheckpointsKept is how many checkpoints are kept per origin: the
// most recent ones, so the latest pass's checkpoints survive even when an
// older pass had reached further.
const ResumeCheckpointsKept = 8

// ResumeCheckpointStore persists the resume checkpoints of
// torrent_v1_pieces passes (migration 0030) by origin identity. It is a
// cache: a checkpoint seeds a resumed pass's observed digest, which is still
// held to the exact readback before an intent closes (observed_resume.go).
type ResumeCheckpointStore struct{ db *sql.DB }

// NewResumeCheckpointStore wraps db; nil is ErrInvalid.
func NewResumeCheckpointStore(db *sql.DB) (*ResumeCheckpointStore, error) {
	if db == nil {
		return nil, ErrInvalid
	}
	return &ResumeCheckpointStore{db: db}, nil
}

func validCheckpoint(origin OriginIdentity, cp publicationpieces.Checkpoint) bool {
	return origin.valid() && cp.Offset > 0 && cp.Offset < origin.Length && len(cp.State) > 0
}

// Save records cp for origin (an identical one is kept as is) and prunes the
// origin's checkpoints to the ResumeCheckpointsKept most recent.
func (s *ResumeCheckpointStore) Save(ctx context.Context, origin OriginIdentity, cp publicationpieces.Checkpoint) error {
	if s == nil || ctx == nil || !validCheckpoint(origin, cp) {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO publication_resume_checkpoints
	 (info_hash, file_index, file_offset, file_length, byte_offset, sha256_state) VALUES ($1,$2,$3,$4,$5,$6)
	 ON CONFLICT (info_hash, file_index, file_offset, file_length, byte_offset)
	 DO UPDATE SET sha256_state=EXCLUDED.sha256_state, created_at=clock_timestamp()`,
		origin.InfoHash, origin.FileIndex, origin.Offset, origin.Length, cp.Offset, cp.State); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM publication_resume_checkpoints
	 WHERE info_hash=$1 AND file_index=$2 AND file_offset=$3 AND file_length=$4 AND byte_offset NOT IN (
	  SELECT byte_offset FROM publication_resume_checkpoints
	  WHERE info_hash=$1 AND file_index=$2 AND file_offset=$3 AND file_length=$4
	  ORDER BY created_at DESC, byte_offset DESC LIMIT $5)`,
		origin.InfoHash, origin.FileIndex, origin.Offset, origin.Length, ResumeCheckpointsKept); err != nil {
		return err
	}
	return tx.Commit()
}

// Latest is the origin's checkpoint with the greatest offset at or before
// atMost; ok=false when there is none.
func (s *ResumeCheckpointStore) Latest(ctx context.Context, origin OriginIdentity, atMost int64) (publicationpieces.Checkpoint, bool, error) {
	if s == nil || ctx == nil || !origin.valid() {
		return publicationpieces.Checkpoint{}, false, ErrInvalid
	}
	var cp publicationpieces.Checkpoint
	err := s.db.QueryRowContext(ctx, `SELECT byte_offset, sha256_state FROM publication_resume_checkpoints
	 WHERE info_hash=$1 AND file_index=$2 AND file_offset=$3 AND file_length=$4 AND byte_offset<=$5
	 ORDER BY byte_offset DESC LIMIT 1`, origin.InfoHash, origin.FileIndex, origin.Offset, origin.Length, atMost).Scan(&cp.Offset, &cp.State)
	if errors.Is(err, sql.ErrNoRows) {
		return publicationpieces.Checkpoint{}, false, nil
	}
	if err != nil {
		return publicationpieces.Checkpoint{}, false, err
	}
	return cp, true, nil
}

// Forget drops every checkpoint of origin (its pass completed).
func (s *ResumeCheckpointStore) Forget(ctx context.Context, origin OriginIdentity) error {
	if s == nil || ctx == nil || !origin.valid() {
		return ErrInvalid
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM publication_resume_checkpoints
	 WHERE info_hash=$1 AND file_index=$2 AND file_offset=$3 AND file_length=$4`, origin.InfoHash, origin.FileIndex, origin.Offset, origin.Length)
	return err
}
