package publicationintent

import (
	"context"
	"errors"
	"strings"
)

var (
	// ErrNotSwarmSource: only a direct publication (source "swarm/...")
	// can be seeded from Drive; a completed download already seeds locally.
	ErrNotSwarmSource = errors.New("seeding from Drive is only available for direct publications")
	// ErrNotSeedable: the intent's destination has no seed_path, i.e. its
	// Drive folder is not mounted on the primary.
	ErrNotSeedable = errors.New("the publication's destination cannot be seeded from")
)

// swarmSourcePrefix mirrors publicationrequest's marker of a direct
// publication (that package imports this one).
const swarmSourcePrefix = "swarm/"

const (
	// qRequestSeed asks the primary to keep seeding the owner's direct
	// publication from its Drive copy. The flag is seed metadata, not a
	// publication transition: revision and lease are left alone.
	qRequestSeed = `UPDATE publication_intents i SET seed_requested=true, seed_error=''
	 WHERE i.id=$1 AND i.owner_id=$2 AND i.source_path LIKE 'swarm/%' AND i.state <> 'failed'
	 AND EXISTS (SELECT 1 FROM publication_drive_destinations d
	   WHERE d.account_id = i.target_account_id AND d.logical_id = i.destination_id AND d.seed_path <> '')
	 RETURNING ` + intentColumns
	// qStopSeed withdraws the request; the primary's reconciler then drops
	// the seed and unlinks seed_download_id.
	qStopSeed = `UPDATE publication_intents SET seed_requested=false, seed_error=''
	 WHERE id=$1 AND owner_id=$2 RETURNING ` + intentColumns
)

// RequestSeed marks the owner's direct publication to be seeded from its
// Drive copy once verified. ErrNotFound when the owner has no such intent,
// ErrNotSwarmSource for a publication of a completed download, ErrConflict
// for a failed publication, ErrNotSeedable when its destination has no
// seed_path. Idempotent.
func (s *Store) RequestSeed(ctx context.Context, owner int64, id string) (Intent, error) {
	if !s.valid() || ctx == nil || owner <= 0 || id == "" {
		return Intent{}, ErrInvalid
	}
	out, err := scanIntent(s.db.QueryRowContext(ctx, qRequestSeed, id, owner))
	if !errors.Is(err, ErrNotFound) {
		return out, NodeFenced(err)
	}
	return Intent{}, s.whyNotSeedable(ctx, owner, id)
}

// StopSeed withdraws the owner's seed request. ErrNotFound when the owner
// has no such intent. Idempotent.
func (s *Store) StopSeed(ctx context.Context, owner int64, id string) (Intent, error) {
	if !s.valid() || ctx == nil || owner <= 0 || id == "" {
		return Intent{}, ErrInvalid
	}
	out, err := scanIntent(s.db.QueryRowContext(ctx, qStopSeed, id, owner))
	return out, NodeFenced(err)
}

// whyNotSeedable explains a RequestSeed that matched no row.
func (s *Store) whyNotSeedable(ctx context.Context, owner int64, id string) error {
	in, err := scanIntent(s.db.QueryRowContext(ctx, qIntentByID, id))
	switch {
	case errors.Is(err, ErrNotFound) || (err == nil && in.OwnerID != owner):
		return ErrNotFound
	case err != nil:
		return err
	case !strings.HasPrefix(in.SourcePath, swarmSourcePrefix):
		return ErrNotSwarmSource
	case in.State == Failed:
		return ErrConflict
	}
	return ErrNotSeedable
}
